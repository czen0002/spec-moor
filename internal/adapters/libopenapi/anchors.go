package libopenapi

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/index"
)

type schemaAnchor struct {
	base string
	name string
}

func (s *sourceReader) localSchemaAnchor(path, base, name string) (string, error) {
	file, err := s.parse(path)
	if err != nil {
		return "", err
	}
	if base == "" {
		base = file.rootSchemaBase
	}
	pointer, ok := file.schemaAnchors[schemaAnchor{base, name}]
	if !ok {
		return "", fmt.Errorf("schema anchor %q not found in %q", name, path)
	}
	return (&url.URL{Fragment: pointer}).EscapedFragment(), nil
}

func (f *capturedFile) collectSchemaAnchors(targets referenceTargets) {
	node := f.node.Content[0]
	f.schemaAnchors = make(map[schemaAnchor]string)
	f.indexSchemaAnchors(node, referenceRootRole(node, targets), targets, sourceURIPath(f.path), "")
}

var pointerEscapes = strings.NewReplacer("~", "~0", "/", "~1")

func (f *capturedFile) indexSchemaAnchors(node *yaml.Node, role fieldRole, targets referenceTargets, base, pointer string) {
	if role == literalFields {
		return
	}
	if node.Kind == yaml.SequenceNode {
		for i, child := range node.Content {
			key := strconv.Itoa(i)
			f.indexSchemaAnchors(child, role, targets[key], base, pointer+"/"+key)
		}
		return
	}
	if node.Kind != yaml.MappingNode {
		return
	}
	if role == objectFields {
		if id := index.FindSchemaIdInNode(node); id != "" {
			if resolved, err := index.ResolveSchemaId(id, base); err == nil {
				base = resolved
			}
		}
	}
	if pointer == "" {
		f.rootSchemaBase = base
	}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		if role == objectFields && key == "$anchor" && value.Tag == "!!str" {
			f.schemaAnchors[schemaAnchor{base, value.Value}] = pointer
		}
		next := targets[key]
		f.indexSchemaAnchors(value, referenceChildRole(role, key, value.Kind, next), next, base, pointer+"/"+pointerEscapes.Replace(key))
	}
}
