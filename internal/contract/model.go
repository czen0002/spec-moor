package contract

import "slices"

// Contract is an immutable index of Operations and the source files they were loaded from.
type Contract struct {
	title           string
	sources         SourceBundle
	byID            map[string]Operation
	byMethodPath    map[string]Operation
	paths           []operationPath
	securitySchemes []SecurityScheme
}

// OperationDefinition is the information used to index a Contract Operation.
type OperationDefinition struct {
	ID                string
	Method            string
	Path              string
	Security          [][]SecurityScheme
	RequestMediaTypes []string
	Responses         []ResponseDeclaration
}

type Operation struct {
	id, method, path  string
	security          *[][]SecurityScheme
	requestMediaTypes *[]string
	responses         *map[string]ResponseDeclaration
}

func (o Operation) ID() string     { return o.id }
func (o Operation) Method() string { return o.method }
func (o Operation) Path() string   { return o.path }

// Anchor prefers the Operation ID when one is supplied.
func (o Operation) Anchor() string {
	return OperationAnchor(o.id, o.method, o.path)
}

// OperationAnchor returns the ID or the canonical method/path fallback.
func OperationAnchor(id, method, path string) string {
	if id != "" {
		return id
	}
	return methodPath(method, path)
}

func (c *Contract) Title() string { return c.title }

func (c *Contract) Sources() SourceBundle { return c.sources }

// SecurityScheme identifies a request credential declared by the Contract.
type SecurityScheme struct {
	Type   string
	Scheme string
	In     string
	Name   string
}

// Security returns the effective security alternatives for the Operation.
func (o Operation) Security() [][]SecurityScheme {
	if o.security == nil {
		return nil
	}
	return cloneSecurity(*o.security)
}

// RequestMediaTypes returns the declared request body media types in Contract order.
func (o Operation) RequestMediaTypes() []string {
	if o.requestMediaTypes == nil {
		return nil
	}
	return slices.Clone(*o.requestMediaTypes)
}

// ResponseKeys returns the declared response keys in lexicographic order.
func (o Operation) ResponseKeys() []string {
	if o.responses == nil {
		return nil
	}
	keys := make([]string, 0, len(*o.responses))
	for _, response := range *o.responses {
		keys = append(keys, response.Key)
	}
	slices.Sort(keys)
	return keys
}

func cloneSecurity(security [][]SecurityScheme) [][]SecurityScheme {
	alternatives := slices.Clone(security)
	for i := range alternatives {
		alternatives[i] = slices.Clone(alternatives[i])
	}
	return alternatives
}

func cloneResponseDeclaration(declaration ResponseDeclaration) ResponseDeclaration {
	declaration.MediaTypes = slices.Clone(declaration.MediaTypes)
	return declaration
}
