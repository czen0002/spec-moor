package libopenapi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/index"
)

func (s *sourceReader) prepare(file *capturedFile) error {
	if len(file.node.Content) == 0 {
		return fmt.Errorf("Contract source %q is empty", file.path)
	}
	if err := expandYAMLAliases(file.node); err != nil {
		return fmt.Errorf("expand aliases in %q: %w", file.path, err)
	}
	if s.anchors {
		file.collectSchemaAnchors(s.targets[file.path])
	}
	return nil
}

func (s *sourceReader) normalizeReferences(file *capturedFile) error {
	path, node := file.path, file.node
	targets := s.targets[path]
	role := referenceRootRole(node.Content[0], targets)
	var seenPath []string
	if role == namedEntries {
		// Give the extractor a name slot for entries called "example" or "examples".
		seenPath = []string{"properties"}
	}
	literalStart := len(s.literals)
	probeNode := s.referenceProbeNode(node.Content[0], role, targets)
	// Reuse the parser's reference walk without supplying any filesystem to the probe.
	config := index.CreateClosedAPIIndexConfig()
	config.SpecAbsolutePath = sourceURIPath(path)
	config.SkipMetadataCollection = true
	config.Logger = slog.New(slog.DiscardHandler)
	probe := index.NewSpecIndexWithConfig(nil, config)
	defer probe.Release()
	probe.ExtractRefs(context.Background(), probeNode, node, seenPath, 0, false, "")
	if err := errors.Join(probe.GetReferenceIndexErrors()...); err != nil {
		return err
	}
	references := probe.GetRawReferencesSequenced()
	var originals, resolved map[*yaml.Node]string
	if s.anchors {
		originals = make(map[*yaml.Node]string, len(references))
		resolved = make(map[*yaml.Node]string)
	}
	for _, ref := range references {
		if originals != nil {
			originals[ref.KeyNode] = ref.KeyNode.Value
		}
		if err := s.normalizeReference(path, ref, role, probe, resolved); err != nil {
			return err
		}
		for _, segment := range ref.SourcePath {
			if strings.HasPrefix(segment, pointerProbePrefix) {
				file.pointerReferences = append(file.pointerReferences, ref.KeyNode.Value)
				break
			}
		}
	}
	if len(resolved) != 0 {
		for node, value := range resolved {
			originals[node] = value
		}
		for _, key := range s.literals[literalStart:] {
			originals[key.node] = key.name
		}
		return file.buildResolvedSource(originals)
	}
	return nil
}

func (s *sourceReader) normalizeReference(source string, ref *index.Reference, role fieldRole, probe *index.SpecIndex, resolved map[*yaml.Node]string) error {
	if ref.RawRef == "" {
		return nil
	}
	node := ref.KeyNode
	file, fragment, _ := strings.Cut(ref.RawRef, "#")
	anchor, hasAnchor := url.PathUnescape(fragment)
	plainName := s.anchors && hasAnchor == nil && anchor != "" && !strings.HasPrefix(anchor, "/")
	if file == "" {
		if plainName {
			pointer, err := s.localSchemaAnchor(source, ref.SchemaIdBase, anchor)
			if err != nil {
				return err
			}
			s.recordPointerTarget(source, pointer)
			node.Value = "#" + pointer
			resolved[node] = resolvedURI(source, pointer)
			if ref.SchemaIdBase != "" {
				// The pointer is relative to the file, including when $id changes the base.
				node.Value = s.referencePath(source)
				if pointer != "" {
					node.Value += "#" + pointer
				}
			}
		} else {
			if s.anchors && ref.SchemaIdBase != "" {
				if resource := probe.GetSchemaById(ref.SchemaIdBase); resource != nil {
					fragment = schemaResourcePointer(resource.DefinitionPath, role, fragment)
					resolved[node] = resolvedURI(source, fragment)
				}
			}
			s.recordPointerTarget(source, fragment)
		}
		return nil
	}
	uri, err := localPathURI(file)
	if err != nil {
		return fmt.Errorf("invalid Contract reference at %s:%d:%d", source, node.Line, node.Column)
	}
	if !isLocalPathURI(uri) {
		return fmt.Errorf("non-local Contract reference at %s:%d:%d", source, node.Line, node.Column)
	}
	originalPath, originalFragment := physicalReferencePath(source, uri), fragment
	if ref.SchemaIdBase != "" && !filepath.IsAbs(filepath.FromSlash(uri.Path)) {
		base, err := localPathURI(ref.SchemaIdBase)
		if err != nil || !isLocalPathURI(base) {
			return fmt.Errorf("non-local Contract reference base at %s:%d:%d", source, node.Line, node.Column)
		}
		uri = base.ResolveReference(uri)
	}

	path := physicalReferencePath(source, uri)
	if s.anchors {
		id := sourceURIPath(path)
		if resource := probe.GetSchemaById(id); resource != nil {
			// An embedded resource shares the source file even when its $id looks like a filename.
			if plainName {
				fragment, err = s.localSchemaAnchor(source, id, anchor)
				if err != nil {
					return err
				}
			} else {
				fragment = schemaResourcePointer(resource.DefinitionPath, role, fragment)
			}
			path, plainName = source, false
		}
	}
	if plainName {
		pointer, err := s.localSchemaAnchor(path, "", anchor)
		if err == nil {
			fragment = pointer
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if resolved != nil && (path != originalPath || fragment != originalFragment) {
		resolved[node] = resolvedURI(path, fragment)
	}
	// Supply an absolute path to bypass the resolver's root fallback and directory overlap heuristic.
	node.Value = s.referencePath(path)
	if fragment != "" {
		s.recordPointerTarget(path, fragment)
		node.Value += "#" + fragment
	}
	return nil
}

func physicalReferencePath(source string, uri *url.URL) string {
	path := filepath.FromSlash(uri.Path)
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(source), path)
	}
	return filepath.Clean(path)
}

func resolvedURI(path, fragment string) string {
	uri := sourceURIPath(path)
	if fragment != "" {
		uri += "#" + fragment
	}
	return uri
}

func (s *sourceReader) referencePath(path string) string {
	key := indexPath(path)
	s.references[key] = path
	return key
}

func schemaResourcePointer(definition string, role fieldRole, fragment string) string {
	pointer := strings.TrimPrefix(definition, "#")
	if role == namedEntries {
		pointer = strings.TrimPrefix(pointer, "/properties")
	}
	pointer = strings.ReplaceAll(pointer, "/"+pointerProbePrefix, "/")
	return (&url.URL{Fragment: pointer}).EscapedFragment() + fragment
}

type referenceTargets map[string]referenceTargets

func (s *sourceReader) recordPointerTarget(path, fragment string) {
	pointer, err := url.PathUnescape(fragment)
	if err != nil || !strings.HasPrefix(pointer, "/") {
		return
	}
	if s.targets[path] == nil {
		s.targets[path] = make(referenceTargets)
	}
	target := s.targets[path]
	escapes := strings.NewReplacer("~1", "/", "~0", "~")
	for segment := range strings.SplitSeq(pointer[1:], "/") {
		key := escapes.Replace(segment)
		if target[key] == nil {
			target[key] = make(referenceTargets)
			if s.files[path] != nil || s.parsed[path] != nil {
				s.retry = true
			}
		}
		target = target[key]
	}
}

func indexPath(path string) string {
	if filepath.Ext(path) == "" {
		// libopenapi treats extensionless paths as in-document references.
		path += "\x00.yaml"
	}
	return indexLocation(path)
}

func indexLocation(path string) string {
	// The parser uses native paths, then the validator re-encodes them as URIs.
	// Use a URI-safe private path so both agree on the resource identity.
	// Escape literal tildes before using them as the escape marker.
	escaped := sourceURIPath(strings.ReplaceAll(path, "~", "~0"))
	return filepath.FromSlash(strings.ReplaceAll(escaped, "%", "~1"))
}

// Use an escaped path when resolving authored $id and $ref URI references.
func sourceURIPath(path string) string {
	return (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()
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
		!strings.ContainsRune(uri.Path, '\x00') &&
		!strings.HasPrefix(strings.ReplaceAll(uri.Path, "\\", "/"), "//") && !strings.HasPrefix(uri.Path, "\\")
}
