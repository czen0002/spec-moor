package contract

// Contract is an immutable index of Operations and the source files they were loaded from.
type Contract struct {
	sources      SourceBundle
	byID         map[string]Operation
	byMethodPath map[string]Operation
}

// OperationDefinition is the information used to index a Contract Operation.
type OperationDefinition struct {
	ID     string
	Method string
	Path   string
}

type Operation struct {
	definition OperationDefinition
}

func (o Operation) ID() string     { return o.definition.ID }
func (o Operation) Method() string { return o.definition.Method }
func (o Operation) Path() string   { return o.definition.Path }

// Anchor prefers the Operation ID when one is supplied.
func (o Operation) Anchor() string {
	if o.ID() != "" {
		return o.ID()
	}
	return methodPath(o.Method(), o.Path())
}

func (c *Contract) Sources() SourceBundle { return c.sources }
