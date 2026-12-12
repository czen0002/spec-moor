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
		if schema.UnevaluatedProperties != nil && schema.UnevaluatedProperties.IsA() {
			visit(schema.UnevaluatedProperties.A.Schema())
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
// Return the property names or array indexes evaluated by this schema so an
// enclosing applicator can apply unevaluated constraints to the remainder.
func (c *readOnlyCollector) walk(schema *base.Schema, data any, location readOnlyLocation, visited map[*base.Schema]bool) map[string]bool {
	if schema == nil || visited[schema] {
		return nil
	}
	visited[schema] = true
	defer delete(visited, schema)

	if location.property && schema.ReadOnly != nil && *schema.ReadOnly {
		finding := readOnlyFinding{location.pointer, schema}
		if !c.seen[finding] {
			c.seen[finding] = true
			item := newViolation(validation.BodyViolation, "The request contains a read-only property.")
			item.Pointer = &finding.pointer
			c.validator.locations.set(&item, followNode(schemaNode(schema), []string{"readOnly"}))
			c.findings = append(c.findings, item)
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
		if candidate := branch.Schema(); c.validator.matchesBranch(candidate, data) {
			walkBranch(candidate)
		}
	}
	var selected *base.Schema
	for _, branch := range schema.OneOf {
		candidate := branch.Schema()
		if !c.validator.matchesBranch(candidate, data) {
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
		if c.validator.matchesBranch(condition, data) {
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

func (c *readOnlyCollector) walkArray(schema *base.Schema, array []any, location readOnlyLocation, evaluated map[string]bool) {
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
		if c.validator.matchesBranch(contains, item) {
			evaluated[index] = true
			c.walk(contains, item, child, make(map[*base.Schema]bool))
		}
		if !evaluated[index] && schema.UnevaluatedItems != nil {
			evaluated[index] = true
			c.walk(schema.UnevaluatedItems.Schema(), item, child, make(map[*base.Schema]bool))
		}
	}
}

func (c *readOnlyCollector) walkObject(schema *base.Schema, object map[string]any, location readOnlyLocation, evaluated map[string]bool) {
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

func (v *requestValidator) matchesBranch(schema *base.Schema, data any) bool {
	match := v.branchMatchers[schema]
	return match != nil && match(data)
}
