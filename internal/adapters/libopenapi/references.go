package libopenapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/index"
)

func (s *sourceReader) normalizeReferences(path string, node *yaml.Node) error {
	if len(node.Content) == 0 {
		return fmt.Errorf("Contract source %q is empty", path)
	}
	// Reuse the parser's reference walk without supplying any filesystem to the probe.
	config := index.CreateClosedAPIIndexConfig()
	config.SpecAbsolutePath = path
	config.SkipMetadataCollection = true
	config.Logger = slog.New(slog.DiscardHandler)
	probe := index.NewSpecIndexWithConfig(nil, config)
	defer probe.Release()
	probe.ExtractRefs(context.Background(), node.Content[0], node, nil, 0, false, "")
	if err := errors.Join(probe.GetReferenceIndexErrors()...); err != nil {
		return err
	}
	for _, ref := range probe.GetRawReferencesSequenced() {
		if err := s.normalizeReference(path, ref); err != nil {
			return err
		}
	}
	return nil
}

func (s *sourceReader) normalizeReference(source string, ref *index.Reference) error {
	if ref.RawRef == "" || strings.HasPrefix(ref.RawRef, "#") {
		return nil
	}
	node := ref.KeyNode
	file, fragment, hasFragment := strings.Cut(ref.RawRef, "#")
	uri, err := localPathURI(file)
	if err != nil {
		return fmt.Errorf("invalid Contract reference at %s:%d:%d", source, node.Line, node.Column)
	}
	if !isLocalPathURI(uri) {
		return fmt.Errorf("non-local Contract reference at %s:%d:%d", source, node.Line, node.Column)
	}
	if ref.SchemaIdBase != "" && !filepath.IsAbs(filepath.FromSlash(uri.Path)) {
		base, err := localPathURI(ref.SchemaIdBase)
		if err != nil || !isLocalPathURI(base) {
			return fmt.Errorf("non-local Contract reference base at %s:%d:%d", source, node.Line, node.Column)
		}
		uri = base.ResolveReference(uri)
	}

	path := filepath.FromSlash(uri.Path)
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(source), path)
	}
	path = filepath.Clean(path)
	if !yamlOrJSON(path) {
		return fmt.Errorf("Contract reference at %s:%d:%d must point to a YAML or JSON file", source, node.Line, node.Column)
	}
	s.references[path] = true
	// Supply an absolute path to bypass the resolver's root fallback and directory overlap heuristic.
	node.Value = path
	if hasFragment {
		node.Value += "#" + fragment
	}
	return nil
}

func localPathURI(path string) (*url.URL, error) {
	if volume := filepath.VolumeName(path); len(volume) == 2 && volume[1] == ':' && filepath.IsAbs(path) {
		decoded, err := url.PathUnescape(filepath.ToSlash(path))
		return &url.URL{Path: decoded}, err
	}
	return url.Parse(path)
}

func isLocalPathURI(uri *url.URL) bool {
	return uri.Scheme == "" && uri.Host == "" && !uri.ForceQuery && uri.RawQuery == "" &&
		!strings.HasPrefix(strings.ReplaceAll(uri.Path, "\\", "/"), "//") && !strings.HasPrefix(uri.Path, "\\")
}
