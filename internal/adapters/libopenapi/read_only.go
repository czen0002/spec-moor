package libopenapi

import (
	"regexp"
	"strconv"

	"github.com/czen/specmoor/internal/validation"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

// Rendering a branch mutates the pinned parser's schema state. Compile all
// reachable branch matchers before the validator can serve requests.
func compileReadOnlyBranchMatchers(paths *v3.Paths, version float32) map[*base.Schema]func(any) bool {
	matchers := make(map[*base.Schema]func(any) bool)
	if paths == nil {
		return matchers
	}
	opts := options.NewValidationOptions(options.WithFormatAssertions())
	defer opts.Release()
	seen := make(map[*base.Schema]bool)
	compile := func(schema *base.Schema) {
		if _, exists := matchers[schema]; schema == nil || exists {
			return
		}
		matchers[schema] = nil
		compiled, err := schema_validation.CompileSchemaForValidation(
			schema, schema_validation.SchemaValidationPurposeRequestBody, opts, version)
		if err == nil && compiled != nil && compiled.CompiledSchema != nil {
			compiledSchema := compiled.CompiledSchema
			matchers[schema] = func(data any) bool { return compiledSchema.Validate(data) == nil }
		}
	}
	var visit func(*base.Schema)
	visit = func(schema *base.Schema) {
		if schema == nil || seen[schema] {
			return
		}
		seen[schema] = true
		compile(schema.If.Schema())
		for _, branches := range [][]*base.SchemaProxy{schema.AnyOf, schema.OneOf} {
			for _, branch := range branches {
				candidate := branch.Schema()
				compile(candidate)
				visit(candidate)
			}
		}
		for _, children := range [][]*base.SchemaProxy{schema.AllOf, schema.PrefixItems, {schema.Then, schema.Else, schema.UnevaluatedItems}} {
			for _, child := range children {
				visit(child.Schema())
			}
		}
		for _, child := range schema.Properties.FromOldest() {
			visit(child.Schema())
		}
		for _, child := range schema.DependentSchemas.FromOldest() {
			visit(child.Schema())
		}
		for _, child := range schema.PatternProperties.FromOldest() {
			visit(child.Schema())
		}
		if schema.Items != nil && schema.Items.IsA() {
			visit(schema.Items.A.Schema())
		}
		if schema.AdditionalProperties != nil && schema.AdditionalProperties.IsA() {
			visit(schema.AdditionalProperties.A.Schema())
		}
	}
	for _, path := range paths.PathItems.FromOldest() {
		for _, op := range path.GetOperations().FromOldest() {
			if op.RequestBody == nil {
				continue
			}
			for _, media := range op.RequestBody.Content.FromOldest() {
				visit(media.Schema.Schema())
			}
		}
	}
	return matchers
}

type readOnlyLocation struct {
	pointer  string
	private  bool
	property bool
}

func (l readOnlyLocation) child(name string, private, property bool) readOnlyLocation {
	l.private = l.private || private
	l.property = property
	if !l.private {
		l.pointer += "/" + pointerEscapes.Replace(name)
	}
	return l
}

type readOnlyFinding struct {
	pointer string
	schema  *base.Schema
}

type readOnlyCollector struct {
	validator *requestValidator
	findings  []validation.Violation
	seen      map[readOnlyFinding]bool
}

func (v *requestValidator) readOnlyViolations(schema *base.Schema, data any) []validation.Violation {
	collector := readOnlyCollector{validator: v, seen: make(map[readOnlyFinding]bool)}
	collector.walk(schema, data, readOnlyLocation{}, make(map[*base.Schema]bool))
	return collector.findings
}

// Walk the decoded data so branch selection, array indexes, and literal property
// names do not depend on the pinned strict validator's display-path syntax.
func (c *readOnlyCollector) walk(schema *base.Schema, data any, location readOnlyLocation, visited map[*base.Schema]bool) {
	if schema == nil || visited[schema] {
		return
	}
	visited[schema] = true

	if location.property && schema.ReadOnly != nil && *schema.ReadOnly {
		finding := readOnlyFinding{location.pointer, schema}
		if !c.seen[finding] {
			c.seen[finding] = true
			item := newViolation(validation.BodyViolation, "The request contains a read-only property.")
			item.Pointer = &finding.pointer
			c.validator.locations.set(&item, followNode(schemaNode(schema), []string{"readOnly"}))
			c.findings = append(c.findings, item)
		}
		return
	}

	for _, branch := range schema.AllOf {
		c.walk(branch.Schema(), data, location, visited)
	}
	for _, branches := range [][]*base.SchemaProxy{schema.AnyOf, schema.OneOf} {
		for _, branch := range branches {
			if candidate := branch.Schema(); c.validator.matchesBranch(candidate, data) {
				c.walk(candidate, data, location, visited)
			}
		}
	}
	if condition := schema.If.Schema(); condition != nil {
		branch := schema.Else
		if c.validator.matchesBranch(condition, data) {
			branch = schema.Then
		}
		c.walk(branch.Schema(), data, location, visited)
	}

	switch value := data.(type) {
	case map[string]any:
		c.walkObject(schema, value, location, visited)
	case []any:
		// Other applicators can already have evaluated these positions.
		unevaluated := len(schema.AllOf)+len(schema.AnyOf)+len(schema.OneOf) == 0 && schema.If == nil && schema.Contains == nil
		for i, item := range value {
			var proxy *base.SchemaProxy
			switch {
			case i < len(schema.PrefixItems):
				proxy = schema.PrefixItems[i]
			case schema.Items != nil:
				proxy = schema.Items.A
			case unevaluated:
				proxy = schema.UnevaluatedItems
			}
			c.walk(proxy.Schema(), item, location.child(strconv.Itoa(i), false, false), make(map[*base.Schema]bool))
		}
	}
}

func (c *readOnlyCollector) walkObject(schema *base.Schema, object map[string]any, location readOnlyLocation, visited map[*base.Schema]bool) {
	for name, proxy := range schema.Properties.FromOldest() {
		if value, present := object[name]; present {
			c.walk(proxy.Schema(), value, location.child(name, false, true), make(map[*base.Schema]bool))
		}
	}
	for name, proxy := range schema.DependentSchemas.FromOldest() {
		if _, present := object[name]; present {
			c.walk(proxy.Schema(), object, location, visited)
		}
	}
	var patternMatches map[string]bool
	if schema.AdditionalProperties != nil && schema.AdditionalProperties.IsA() {
		patternMatches = make(map[string]bool)
	}
	for pattern, proxy := range schema.PatternProperties.FromOldest() {
		expression, err := regexp.Compile(pattern)
		if err != nil {
			continue
		}
		for name, value := range object {
			if expression.MatchString(name) {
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
				c.walk(additional, value, location.child(name, true, true), make(map[*base.Schema]bool))
			}
		}
	}
}

func (v *requestValidator) matchesBranch(schema *base.Schema, data any) bool {
	match := v.branchMatchers[schema]
	return match != nil && match(data)
}
