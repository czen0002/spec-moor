package libopenapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/czen/specmoor/internal/contract"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/index"
)

type sourceReader struct {
	base    string
	anchors bool
	rolodex *index.Rolodex

	mu         sync.Mutex
	readFile   sourceReadFunc
	reads      map[string]sourceRead
	references map[string]string
	targets    map[string]referenceTargets
	retry      bool
	files      map[string]*capturedFile
	parsed     map[string]*capturedFile
	readErrors map[string]error
	literals   []literalKey
}

var (
	_ index.RolodexFS            = (*sourceReader)(nil)
	_ index.Rolodexable          = (*sourceReader)(nil)
	_ index.RolodexFSWithContext = (*sourceReader)(nil)
)

type sourceReadFunc func(string) ([]byte, fs.FileInfo, error)

func newSourceReader(root string, readFile sourceReadFunc, reads map[string]sourceRead, targets map[string]referenceTargets) *sourceReader {
	return &sourceReader{
		base:       filepath.Dir(root),
		readFile:   readFile,
		reads:      reads,
		references: make(map[string]string),
		targets:    targets,
		files:      make(map[string]*capturedFile),
		parsed:     make(map[string]*capturedFile),
		readErrors: make(map[string]error),
	}
}

func (s *sourceReader) SetRolodex(r *index.Rolodex)            { s.rolodex = r }
func (s *sourceReader) SetLogger(*slog.Logger)                 {}
func (s *sourceReader) GetFiles() map[string]index.RolodexFile { return nil }

func (s *sourceReader) Open(name string) (fs.File, error) {
	return s.OpenWithContext(context.Background(), name)
}

func (s *sourceReader) OpenWithContext(ctx context.Context, name string) (fs.File, error) {
	path := filepath.FromSlash(name)
	if !filepath.IsAbs(path) {
		path = filepath.Join(indexLocation(s.base), path)
	}
	path = filepath.Clean(path)
	file, first, err := s.capture(path)
	if err != nil {
		return nil, err
	}
	if first {
		// Publish the parsed file before indexing it so recursive local references can inspect its nodes.
		config := *s.rolodex.GetConfig()
		config.SpecAbsolutePath = indexPath(file.path)
		config.SpecInfo = nil
		config.AvoidBuildIndex = true
		idx := index.NewSpecIndexWithConfigAndContext(ctx, file.node, &config)
		index.NewResolver(idx)
		idx.BuildIndex()
		file.idx.Store(idx)
		s.rolodex.AddIndex(idx)
		if err := file.resolvePointerReferences(ctx, idx); err != nil {
			s.mu.Lock()
			s.readErrors[file.path] = err
			s.mu.Unlock()
			return nil, err
		}
	}
	return &sourceHandle{Reader: bytes.NewReader(file.data), capturedFile: file}, nil
}

func (s *sourceReader) capture(path string) (*capturedFile, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	resolved, ok := s.references[path]
	if !ok {
		return nil, false, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	path = resolved
	if file := s.files[path]; file != nil {
		return file, false, nil
	}
	file, err := s.parse(path)
	if err == nil {
		err = s.normalizeReferences(file)
	}
	if err != nil {
		s.readErrors[path] = err
		return nil, false, err
	}
	s.files[path] = file
	return file, true, nil
}

func (s *sourceReader) parse(path string) (*capturedFile, error) {
	if err := s.readErrors[path]; err != nil {
		return nil, err
	}
	if file := s.files[path]; file != nil {
		return file, nil
	}
	if file := s.parsed[path]; file != nil {
		return file, nil
	}
	file, err := s.read(path)
	if err == nil {
		file.node = new(yaml.Node)
		err = yaml.Unmarshal(file.data, file.node)
		if err != nil {
			err = fmt.Errorf("parse referenced file %q: %w", path, err)
		} else {
			err = s.prepare(file)
		}
	}
	if err != nil {
		s.readErrors[path] = err
		return nil, err
	}
	s.parsed[path] = file
	return file, nil
}

func (s *sourceReader) bundle(root string) contract.SourceBundle {
	data := make(map[string][]byte, len(s.files))
	resolved := make(map[string]contract.ResolvedSource)
	for path, file := range s.files {
		data[path] = file.data
		if file.resolved.Data != nil {
			resolved[path] = file.resolved
		}
	}
	return contract.NewSourceBundle(root, data).WithResolvedSources(resolved)
}

func (s *sourceReader) missingPaths() []string {
	var missing []string
	for _, path := range slices.Sorted(maps.Keys(s.readErrors)) {
		if missingFile, ok := s.readErrors[path].(*fs.PathError); ok && missingFile.Path == path && errors.Is(missingFile, fs.ErrNotExist) {
			missing = append(missing, path)
		}
	}
	return missing
}

func (s *sourceReader) errors() error {
	var errs []error
	for _, path := range slices.Sorted(maps.Keys(s.readErrors)) {
		errs = append(errs, s.readErrors[path])
	}
	return errors.Join(errs...)
}

type sourceRead struct {
	data []byte
	info fs.FileInfo
	err  error
}

func (s *sourceReader) read(path string) (*capturedFile, error) {
	read, ok := s.reads[path]
	if !ok {
		read.data, read.info, read.err = s.readFile(path)
		s.reads[path] = read
	}
	if read.err != nil {
		return nil, read.err
	}
	return &capturedFile{path: path, data: read.data, FileInfo: read.info}, nil
}

func readSource(path string) ([]byte, fs.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("Contract source %q must be a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("Contract source %q must be a regular file", path)
	}
	data, err := io.ReadAll(file)
	return data, info, err
}

type capturedFile struct {
	fs.FileInfo
	path              string
	data              []byte
	resolved          contract.ResolvedSource
	node              *yaml.Node
	schemaAnchors     map[schemaAnchor]string
	rootSchemaBase    string
	pointerReferences []string
	idx               atomic.Pointer[index.SpecIndex]
}

func (f *capturedFile) resolvePointerReferences(ctx context.Context, idx *index.SpecIndex) error {
	// The vendor's normal walk skips these explicitly referenced example-named entries.
	var unresolved []error
	for _, ref := range f.pointerReferences {
		if idx.FindComponent(ctx, ref) == nil {
			unresolved = append(unresolved, fmt.Errorf("reference %q not found from %q", ref, f.path))
		}
	}
	return errors.Join(unresolved...)
}

func (f *capturedFile) GetContent() string { return string(f.data) }
func (f *capturedFile) GetFileExtension() index.FileExtension {
	return index.ExtractFileType(indexPath(f.path))
}
func (f *capturedFile) GetFullPath() string                       { return indexPath(f.path) }
func (f *capturedFile) GetErrors() []error                        { return nil }
func (f *capturedFile) GetContentAsYAMLNode() (*yaml.Node, error) { return f.node, nil }
func (f *capturedFile) GetIndex() *index.SpecIndex                { return f.idx.Load() }
func (f *capturedFile) WaitForIndexing()                          {}

type sourceHandle struct {
	*bytes.Reader
	*capturedFile
}

func (f *sourceHandle) Stat() (fs.FileInfo, error) { return f.FileInfo, nil }
func (f *sourceHandle) Close() error               { return nil }

type capturedSourceInfo struct {
	name string
	size int64
}

func (f capturedSourceInfo) Name() string       { return f.name }
func (f capturedSourceInfo) Size() int64        { return f.size }
func (f capturedSourceInfo) Mode() fs.FileMode  { return 0o444 }
func (f capturedSourceInfo) ModTime() time.Time { return time.Time{} }
func (f capturedSourceInfo) IsDir() bool        { return false }
func (f capturedSourceInfo) Sys() any           { return nil }
