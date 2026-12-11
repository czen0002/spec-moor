package libopenapi

import (
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel/high/base"
)

type sourceLocations struct {
	files   map[string]*yaml.Node
	origins map[*yaml.Node]string
}

func newSourceLocations(sources *sourceReader) sourceLocations {
	locations := sourceLocations{files: make(map[string]*yaml.Node), origins: make(map[*yaml.Node]string)}
	for path, file := range sources.files {
		relative, err := filepath.Rel(sources.base, path)
		if err != nil {
			continue
		}
		locations.files[indexPath(path)] = file.node
		locations.index(file.node, filepath.ToSlash(relative))
	}
	return locations
}

func (l sourceLocations) index(node *yaml.Node, file string) {
	l.origins[node] = file
	for _, child := range node.Content {
		l.index(child, file)
	}
}

func (l sourceLocations) set(violation *validation.Violation, node *yaml.Node) {
	if file, ok := l.origins[node]; ok && node.Line > 0 && node.Column > 0 {
		violation.SpecFile = file
		violation.SpecLine = node.Line
		violation.SpecColumn = node.Column
	}
}

func (l sourceLocations) keyword(uri string, relative []string) *yaml.Node {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" || parsed.Host != "" ||
		(parsed.Fragment != "" && !strings.HasPrefix(parsed.Fragment, "/")) {
		return nil
	}
	path := filepath.FromSlash(parsed.Path)
	if volume := filepath.VolumeName(strings.TrimPrefix(path, string(filepath.Separator))); volume != "" {
		path = strings.TrimPrefix(path, string(filepath.Separator))
	}
	node := l.files[path]
	node = followNode(node, pointerSegments(parsed.Fragment))
	return followNode(node, relative)
}

var pointerUnescapes = strings.NewReplacer("~1", "/", "~0", "~")

func pointerSegments(pointer string) []string {
	if !strings.HasPrefix(pointer, "/") {
		return nil
	}
	segments := strings.Split(pointer[1:], "/")
	for i, segment := range segments {
		segments[i] = pointerUnescapes.Replace(segment)
	}
	return segments
}

func followNode(node *yaml.Node, segments []string) *yaml.Node {
	if node != nil && node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		node = node.Content[0]
	}
	for _, segment := range segments {
		if node == nil {
			return nil
		}
		switch node.Kind {
		case yaml.MappingNode:
			var match *yaml.Node
			for i := 0; i+1 < len(node.Content); i += 2 {
				if node.Content[i].Value == segment {
					match = node.Content[i+1]
					break
				}
			}
			node = match
		case yaml.SequenceNode:
			position, err := strconv.Atoi(segment)
			if err != nil || position < 0 || position >= len(node.Content) {
				return nil
			}
			node = node.Content[position]
		default:
			return nil
		}
	}
	return node
}

func schemaNode(schema *base.Schema) *yaml.Node {
	if schema != nil && schema.GoLow() != nil {
		return schema.GoLow().GetRootNode()
	}
	return nil
}
