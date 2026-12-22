package libopenapi

import (
	"maps"
	"regexp"
	"strconv"

	"github.com/czen/specmoor/internal/validation"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type schemaDirection string

const (
	requestDirection  schemaDirection = "readOnly"
	responseDirection schemaDirection = "writeOnly"
)

type directionalSchemas struct {
	matchers map[*base.Schema]func(any) bool
	semantic map[*base.Schema]*base.Schema
}

func semanticSchema(views map[*base.Schema]*base.Schema, schema *base.Schema) *base.Schema {
	if view := views[schema]; view != nil {
		return view
	}
	return schema
}

// Rendering a branch mutates the pinned parser's schema state. Compile all
// reachable branch matchers and semantic views before serving.
func compileDirectionalSchemas(paths *v3.Paths, version float32, direction schemaDirection) directionalSchemas {
	built := directionalSchemas{
		matchers: make(map[*base.Schema]func(any) bool),
		semantic: make(map[*base.Schema]*base.Schema),
	}
	if paths == nil {
		return built
	}
	opts := options.NewValidationOptions(options.WithFormatAssertions())
	defer opts.Release()
	seen := make(map[*base.Schema]bool)
	dependencyParts := make(map[*base.Schema]bool)
	compile := func(schema *base.Schema) {
		if _, exists := built.matchers[schema]; schema == nil || exists {
			return
		}
		built.matchers[schema] = nil
		if direction == responseDirection {
			if compiled := compileResponseSchema(schema, opts, version); compiled != nil {
				built.matchers[schema] = func(data any) bool { return compiled.Validate(data) == nil }
			}
			return
		}
		compiled, err := schema_validation.CompileSchemaForValidation(
			schema, schema_validation.SchemaValidationPurposeRequestBody, opts, version)
		if err == nil && compiled != nil && compiled.CompiledSchema != nil {
			compiledSchema := compiled.CompiledSchema
			built.matchers[schema] = func(data any) bool { return compiledSchema.Validate(data) == nil }
		}
	}
	var visit func(*base.Schema)
	visit = func(schema *base.Schema) {
		if schema == nil || seen[schema] {
			return
		}
		seen[schema] = true
		if direction == responseDirection && schema.ParentProxy.IsTransformedRefWithSiblings() {
			if view, err := schema.ParentProxy.BuildTransformedRefSemanticSchema(schema); err == nil && view != nil {
				built.semantic[schema] = view
				schema = view
			}
		}
		for _, proxy := range []*base.SchemaProxy{schema.If, schema.Contains} {
			candidate := proxy.Schema()
			compile(candidate)
			visit(candidate)
		}
		for _, branches := range [][]*base.SchemaProxy{schema.AnyOf, schema.OneOf} {
			for _, branch := range branches {
				candidate := branch.Schema()
				compile(candidate)
				visit(candidate)
			}
		}
		for _, child := range schema.PrefixItems {
			item := child.Schema()
			if direction == responseDirection {
				compile(item)
			}
			visit(item)
		}
		for _, children := range [][]*base.SchemaProxy{schema.AllOf, {schema.Then, schema.Else, schema.UnevaluatedItems}} {
			for _, child := range children {
				visit(child.Schema())
			}
		}
		for _, child := range schema.Properties.FromOldest() {
			visit(child.Schema())
		}
		for _, child := range schema.DependentSchemas.FromOldest() {
			dependency := child.Schema()
			visit(dependency)
			if direction == responseDirection {
				compileDependentPropertyMatchers(dependency, built.semantic, dependencyParts, compile)
			}
		}
		for _, child := range schema.PatternProperties.FromOldest() {
			visit(child.Schema())
		}
		if schema.Items != nil && schema.Items.IsA() {
			item := schema.Items.A.Schema()
			if direction == responseDirection && hasPrefixItems(schema) {
				compile(item)
			}
			visit(item)
		}
		if schema.AdditionalProperties != nil && schema.AdditionalProperties.IsA() {
			visit(schema.AdditionalProperties.A.Schema())
		}
		if schema.UnevaluatedProperties != nil && schema.UnevaluatedProperties.IsA() {
			visit(schema.UnevaluatedProperties.A.Schema())
		}
	}
	visitParameters := func(parameters []*v3.Parameter) {
		for _, parameter := range parameters {
			if parameter.Schema != nil {
				visit(parameter.Schema.Schema())
			} else if media := parameter.Content.First(); media != nil && media.Value() != nil {
				visit(media.Value().Schema.Schema())
			}
		}
	}
	visitContent := func(media *v3.MediaType) {
		visit(media.Schema.Schema())
	}
	for _, path := range paths.PathItems.FromOldest() {
		if direction == requestDirection {
			visitParameters(path.Parameters)
		}
		for _, op := range path.GetOperations().FromOldest() {
			if direction == responseDirection {
				for _, response := range responseEntries(op.Responses) {
					for _, media := range response.Content.FromOldest() {
						visitContent(media)
					}
					for _, header := range response.Headers.FromOldest() {
						visit(header.Schema.Schema())
						if media := header.Content.First(); media != nil {
							visitContent(media.Value())
						}
					}
				}
				continue
			}
			visitParameters(op.Parameters)
			if op.RequestBody == nil {
				continue
			}
			for _, media := range op.RequestBody.Content.FromOldest() {
				visit(media.Schema.Schema())
			}
		}
	}
	return built
}

// Match the dependent constraints before replacing a rendered property.
func compileDependentPropertyMatchers(schema *base.Schema, semantic map[*base.Schema]*base.Schema, seen map[*base.Schema]bool, compile func(*base.Schema)) {
	schema = semanticSchema(semantic, schema)
	if schema == nil || seen[schema] {
		return
	}
	seen[schema] = true
	for _, property := range schema.Properties.FromOldest() {
		compile(property.Schema())
	}
	for _, property := range schema.PatternProperties.FromOldest() {
		compile(property.Schema())
	}
	if schema.AdditionalProperties != nil && schema.AdditionalProperties.IsA() {
		compile(schema.AdditionalProperties.A.Schema())
	}
	for _, group := range [][]*base.SchemaProxy{schema.AllOf, schema.OneOf, schema.AnyOf} {
		for _, member := range group {
			compileDependentPropertyMatchers(member.Schema(), semantic, seen, compile)
		}
	}
}

type directionalLocation struct {
	pointer  string
	private  bool
	property bool
}

func (l directionalLocation) child(name string, private, property bool) directionalLocation {
	l.private = l.private || private
	l.property = property
	if !l.private {
		l.pointer += "/" + pointerEscapes.Replace(name)
	}
	return l
}

type directionalFinding struct {
	pointer string
	schema  *base.Schema
}

type directionalCollector struct {
	directionalSchemas
	direction schemaDirection
	findings  []directionalFinding
	seen      map[directionalFinding]bool
}

const readOnlyReason = "The request contains a read-only property."

func (v *requestValidator) readOnlyViolations(schema *base.Schema, data any) []validation.Violation {
	var violations []validation.Violation
	for _, finding := range v.findReadOnlyProperties(schema, data) {
		item := newViolation(validation.BodyViolation, readOnlyReason)
		item.Pointer = &finding.pointer
		v.locations.set(&item, followNode(schemaNode(finding.schema), []string{"readOnly"}))
		violations = append(violations, item)
	}
	return violations
}

func (v *requestValidator) readOnlyParameterViolation(parameter *v3.Parameter, schema *base.Schema, data any) (validation.Violation, bool) {
	findings := v.findReadOnlyProperties(schema, data)
	if len(findings) == 0 {
		return validation.Violation{}, false
	}
	item := v.parameterViolation(parameter, schema)
	item.Reason = readOnlyReason
	v.locations.set(&item, followNode(schemaNode(findings[0].schema), []string{"readOnly"}))
	return item, true
}

// A wire value may have several typed interpretations. Report a readOnly
// finding only when no schema-valid interpretation also satisfies direction.
func (v *requestValidator) parameterDirection(parameter *v3.Parameter, schema *base.Schema, finding *validation.Violation) func(any) bool {
	return func(value any) bool {
		if item, invalid := v.readOnlyParameterViolation(parameter, schema, value); invalid {
			if finding.Kind == "" {
				*finding = item
			}
			return false
		}
		return true
	}
}

func (v *requestValidator) findReadOnlyProperties(schema *base.Schema, data any) []directionalFinding {
	return findDirectionalProperties(v.requestSchemas, requestDirection, schema, data)
}

func findDirectionalProperties(schemas directionalSchemas, direction schemaDirection, schema *base.Schema, data any) []directionalFinding {
	collector := directionalCollector{directionalSchemas: schemas, direction: direction, seen: make(map[directionalFinding]bool)}
	collector.walk(schema, data, directionalLocation{}, make(map[*base.Schema]bool))
	return collector.findings
}

// Walk the decoded data so branch selection, array indexes, and literal property
// names do not depend on the pinned strict validator's display-path syntax.
// Return the property names or array indexes evaluated by this schema so an
// enclosing applicator can apply unevaluated constraints to the remainder.
func (c *directionalCollector) walk(schema *base.Schema, data any, location directionalLocation, visited map[*base.Schema]bool) map[string]bool {
	schema = semanticSchema(c.semantic, schema)
	if schema == nil || visited[schema] {
		return nil
	}
	visited[schema] = true
	defer delete(visited, schema)

	annotation := schema.ReadOnly
	if c.direction == responseDirection {
		annotation = schema.WriteOnly
	}
	if location.property && annotation != nil && *annotation {
		finding := directionalFinding{location.pointer, schema}
		if !c.seen[finding] {
			c.seen[finding] = true
			c.findings = append(c.findings, finding)
		}
	}

	evaluated := make(map[string]bool)
	walkBranch := func(branch *base.Schema) {
		maps.Copy(evaluated, c.walk(branch, data, location, visited))
	}
	for _, branch := range schema.AllOf {
		walkBranch(branch.Schema())
	}
	for _, branch := range schema.AnyOf {
		if candidate := branch.Schema(); c.matchesBranch(candidate, data) {
			walkBranch(candidate)
		}
	}
	var selected *base.Schema
	for _, branch := range schema.OneOf {
		candidate := branch.Schema()
		if !c.matchesBranch(candidate, data) {
			continue
		}
		if selected != nil {
			selected = nil
			break
		}
		selected = candidate
	}
	if selected != nil {
		walkBranch(selected)
	}
	if condition := schema.If.Schema(); condition != nil {
		branch := schema.Else
		if c.matchesBranch(condition, data) {
			walkBranch(condition)
			branch = schema.Then
		}
		walkBranch(branch.Schema())
	}

	switch value := data.(type) {
	case map[string]any:
		for name, proxy := range schema.DependentSchemas.FromOldest() {
			if _, present := value[name]; present {
				walkBranch(proxy.Schema())
			}
		}
		c.walkObject(schema, value, location, evaluated)
	case []any:
		c.walkArray(schema, value, location, evaluated)
	}
	return evaluated
}

func (c *directionalCollector) walkArray(schema *base.Schema, array []any, location directionalLocation, evaluated map[string]bool) {
	contains := schema.Contains.Schema()
	for i, item := range array {
		index := strconv.Itoa(i)
		child := location.child(index, false, false)
		switch {
		case i < len(schema.PrefixItems):
			evaluated[index] = true
			c.walk(schema.PrefixItems[i].Schema(), item, child, make(map[*base.Schema]bool))
		case schema.Items != nil:
			evaluated[index] = true
			c.walk(schema.Items.A.Schema(), item, child, make(map[*base.Schema]bool))
		}
		if c.matchesBranch(contains, item) {
			evaluated[index] = true
			c.walk(contains, item, child, make(map[*base.Schema]bool))
		}
		if !evaluated[index] && schema.UnevaluatedItems != nil {
			evaluated[index] = true
			c.walk(schema.UnevaluatedItems.Schema(), item, child, make(map[*base.Schema]bool))
		}
	}
}

func (c *directionalCollector) walkObject(schema *base.Schema, object map[string]any, location directionalLocation, evaluated map[string]bool) {
	for name, proxy := range schema.Properties.FromOldest() {
		if value, present := object[name]; present {
			evaluated[name] = true
			c.walk(proxy.Schema(), value, location.child(name, false, true), make(map[*base.Schema]bool))
		}
	}
	var patternMatches map[string]bool
	if schema.AdditionalProperties != nil {
		patternMatches = make(map[string]bool)
	}
	for pattern, proxy := range schema.PatternProperties.FromOldest() {
		expression, err := regexp.Compile(pattern)
		if err != nil {
			continue
		}
		for name, value := range object {
			if expression.MatchString(name) {
				evaluated[name] = true
				if patternMatches != nil {
					patternMatches[name] = true
				}
				declared := schema.Properties != nil && schema.Properties.GetOrZero(name) != nil
				c.walk(proxy.Schema(), value, location.child(name, !declared, true), make(map[*base.Schema]bool))
			}
		}
	}
	if patternMatches != nil {
		additional := schema.AdditionalProperties.A.Schema()
		for name, value := range object {
			if !patternMatches[name] && (schema.Properties == nil || schema.Properties.GetOrZero(name) == nil) {
				evaluated[name] = true
				c.walk(additional, value, location.child(name, true, true), make(map[*base.Schema]bool))
			}
		}
	}
	if schema.UnevaluatedProperties != nil {
		remaining := schema.UnevaluatedProperties.A.Schema()
		for name, value := range object {
			if !evaluated[name] {
				evaluated[name] = true
				c.walk(remaining, value, location.child(name, true, true), make(map[*base.Schema]bool))
			}
		}
	}
}

func (c *directionalCollector) matchesBranch(schema *base.Schema, data any) bool {
	match := c.matchers[schema]
	return match != nil && match(data)
}
