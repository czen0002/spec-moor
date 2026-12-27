package contract

import (
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
	"unicode"
)

func New(sources SourceBundle, definitions []OperationDefinition, declaredPaths ...string) (*Contract, error) {
	return NewWithMetadata(sources, definitions, declaredPaths, nil, "")
}

func NewWithMetadata(sources SourceBundle, definitions []OperationDefinition, declaredPaths []string, schemes []SecurityScheme, title string) (*Contract, error) {
	c := &Contract{
		title:           title,
		securitySchemes: slices.Clone(schemes),
		sources:         sources,
		byID:            make(map[string]Operation),
		byMethodPath:    make(map[string]Operation, len(definitions)),
	}
	paths := make(map[string][]string, len(declaredPaths))
	for _, path := range declaredPaths {
		paths[path] = nil
	}
	for _, definition := range definitions {
		definition.Method = strings.ToUpper(definition.Method)
		key := methodPath(definition.Method, definition.Path)
		if _, exists := c.byMethodPath[key]; exists {
			return nil, fmt.Errorf("duplicate Operation %q", key)
		}
		op := Operation{id: definition.ID, method: definition.Method, path: definition.Path}
		if len(definition.Security) != 0 {
			security := cloneSecurity(definition.Security)
			op.security = &security
		}
		if len(definition.RequestMediaTypes) != 0 {
			mediaTypes := slices.Clone(definition.RequestMediaTypes)
			op.requestMediaTypes = &mediaTypes
		}
		if len(definition.Responses) != 0 {
			responses := make(map[string]ResponseDeclaration, len(definition.Responses))
			for _, declaration := range definition.Responses {
				responses[responseKey(declaration.Key)] = cloneResponseDeclaration(declaration)
			}
			op.responses = &responses
		}
		c.byMethodPath[key] = op
		paths[definition.Path] = append(paths[definition.Path], definition.Method)
	}
	for _, definition := range definitions {
		id := definition.ID
		if id == "" {
			continue
		}
		key := methodPath(definition.Method, definition.Path)
		if _, exists := c.byMethodPath[id]; exists && id != key {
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
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		c.paths = append(c.paths, newOperationPath(path, paths[path]))
	}
	slices.SortStableFunc(c.paths, compareOperationPaths)
	return c, nil
}

// IsCredentialField checks all declared API keys, including those unused by an Operation.
func (c *Contract) IsCredentialField(location, name string) bool {
	for _, scheme := range c.securitySchemes {
		if scheme.Type == "apiKey" && scheme.In == location &&
			(scheme.Name == name || (location == "header" && strings.EqualFold(scheme.Name, name))) {
			return true
		}
	}
	return false
}

// Operations iterates over every Operation in unspecified order.
func (c *Contract) Operations() iter.Seq[Operation] { return maps.Values(c.byMethodPath) }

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
