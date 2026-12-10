package contract

import (
	"fmt"
	"strings"
	"unicode"
)

func New(sources SourceBundle, definitions []OperationDefinition) (*Contract, error) {
	c := &Contract{
		sources:      sources,
		byID:         make(map[string]Operation),
		byMethodPath: make(map[string]Operation, len(definitions)),
	}
	for _, definition := range definitions {
		definition.Method = strings.ToUpper(definition.Method)
		key := methodPath(definition.Method, definition.Path)
		if _, exists := c.byMethodPath[key]; exists {
			return nil, fmt.Errorf("duplicate Operation %q", key)
		}
		c.byMethodPath[key] = Operation{definition: definition}
	}
	for _, definition := range definitions {
		id := definition.ID
		if id == "" {
			continue
		}
		key := methodPath(definition.Method, definition.Path)
		if other, exists := c.byMethodPath[id]; exists && other != c.byMethodPath[key] {
			return nil, fmt.Errorf("operationId %q for %s collides with an Operation method/path anchor", id, key)
		}
		if strings.ContainsFunc(id, unicode.IsSpace) {
			return nil, fmt.Errorf("operationId %q for %s contains whitespace", id, key)
		}
		if previous, exists := c.byID[id]; exists {
			return nil, fmt.Errorf("duplicate operationId %q for %s and %s", id, methodPath(previous.Method(), previous.Path()), key)
		}
		c.byID[id] = c.byMethodPath[key]
	}
	return c, nil
}

func (c *Contract) OperationByID(id string) (Operation, bool) {
	op, ok := c.byID[id]
	return op, ok
}

func (c *Contract) OperationByMethodPath(method, path string) (Operation, bool) {
	op, ok := c.byMethodPath[methodPath(method, path)]
	return op, ok
}

// ResolveOperation accepts an ID or a serialized method/path anchor.
func (c *Contract) ResolveOperation(anchor string) (Operation, bool) {
	if method, path, ok := strings.Cut(anchor, " "); ok {
		return c.OperationByMethodPath(method, path)
	}
	return c.OperationByID(anchor)
}

func methodPath(method, path string) string {
	return strings.ToUpper(method) + " " + path
}
