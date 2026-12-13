package libopenapi

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/jsonschema/v6"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/content"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type compiledPathParameter struct {
	schema          *base.Schema
	validateContent func(string) (any, error)
	compiledParameterSchema
}

type compiledParameterSchema struct {
	validate             func(any) error
	kinds                []string
	collection           *jsonschema.Schema
	literals             []any
	namedFormAlternative bool
}

func compileParameterSchema(schema *base.Schema, opts *options.ValidationOptions, version float32, implyObject bool) compiledParameterSchema {
	compiled, err := schema_validation.CompileSchemaForValidation(
		schema, schema_validation.SchemaValidationPurposeGeneric, opts, version)
	if err != nil || compiled == nil || compiled.CompiledSchema == nil {
		return compiledParameterSchema{}
	}
	comp := compiled.CompiledSchema
	kinds := pathParameterKinds(comp)
	if implyObject && !slices.Contains(kinds, helpers.Object) {
		kinds = append(kinds, helpers.Object)
	}
	result := compiledParameterSchema{validate: comp.Validate, kinds: kinds}
	if slices.Contains(kinds, helpers.Object) {
		result.namedFormAlternative = slices.ContainsFunc(kinds, func(kind string) bool {
			return kind != helpers.Object && kind != "null"
		})
	}
	// Branch types inform decoding. The compiled schema decides which branches match.
	if !slices.Contains(kinds, helpers.String) {
		result.kinds = append(kinds, helpers.String)
	}
	if slices.Contains(kinds, helpers.Array) || slices.Contains(kinds, helpers.Object) {
		// Request direction changes required properties on collections.
		directional, err := schema_validation.CompileSchemaForValidation(
			schema, schema_validation.SchemaValidationPurposeRequestBody, opts, version)
		if err != nil || directional == nil || directional.CompiledSchema == nil {
			return compiledParameterSchema{}
		}
		result.validate = directional.CompiledSchema.Validate
		result.collection = comp
		result.literals = requiredPathLiterals(comp, make(map[*jsonschema.Schema]bool))
	}
	return result
}

// The pin validates parts of a path parameter in isolation. Compile the whole
// schema before serving so constraints also apply to the decoded collection.
func compilePathParameters(paths *v3.Paths, version float32) map[*v3.Parameter]compiledPathParameter {
	result := make(map[*v3.Parameter]compiledPathParameter)
	if paths == nil {
		return result
	}
	opts := options.NewValidationOptions(options.WithFormatAssertions())
	defer opts.Release()
	decoders := content.NewRegistry(content.StandardDecoderRegistrations(), nil)
	compile := func(parameters []*v3.Parameter) {
		for _, p := range parameters {
			if p.In != helpers.Path {
				continue
			}
			if _, exists := result[p]; exists {
				continue
			}
			entry := compiledPathParameter{schema: p.Schema.Schema()}
			if p.Schema == nil {
				entry.schema, entry.validateContent = compileParameterContent(p, decoders, opts, version)
				if entry.validateContent == nil {
					continue
				}
			} else {
				entry.compiledParameterSchema = compileParameterSchema(entry.schema, opts, version, false)
			}
			result[p] = entry
		}
	}
	for _, path := range paths.PathItems.FromOldest() {
		compile(path.Parameters)
		for _, op := range path.GetOperations().FromOldest() {
			compile(op.Parameters)
		}
	}
	return result
}

var errInvalidParameterContent = errors.New("invalid parameter content")

func compileParameterContent(parameter *v3.Parameter, registry *content.Registry, opts *options.ValidationOptions, version float32) (*base.Schema, func(string) (any, error)) {
	media := parameter.Content.First()
	if media == nil || media.Value() == nil {
		return nil, nil
	}
	decoder, mediaType, parameters := registry.Decoder(media.Key())
	schema := media.Value().Schema.Schema()
	var validate func(any) error
	compiled, err := schema_validation.CompileSchemaForValidation(
		schema, schema_validation.SchemaValidationPurposeRequestBody, opts, version)
	if err == nil && compiled != nil && compiled.CompiledSchema != nil {
		validate = compiled.CompiledSchema.Validate
	}
	return schema, func(raw string) (any, error) {
		if decoder == nil {
			return nil, errInvalidParameterContent
		}
		if (mediaType == helpers.JSONContentType || strings.HasSuffix(mediaType, "+json")) && strings.TrimSpace(raw) == "" {
			return nil, errInvalidParameterContent
		}
		value, err := decoder.Decode(&content.DecodeInput{
			Body: strings.NewReader(raw), MediaType: mediaType,
			Parameters: parameters, Schema: schema, Encoding: media.Value().Encoding,
		})
		if err != nil || media.Value().Schema == nil {
			return nil, err
		}
		if validate == nil {
			return nil, errInvalidParameterContent
		}
		return value, validate(value)
	}
}

func (v *requestValidator) validatePathParameters(ctx context.Context, match contract.RequestMatch, params []*v3.Parameter) []validation.Violation {
	var findings []validation.Violation
	for _, parameter := range params {
		if ctx.Err() != nil {
			return nil
		}
		entry, known := v.pathParameters[parameter]
		if !known {
			continue
		}
		raw, captured := match.EscapedPathParameter(parameter.Name)
		if !captured && (parameter.Required == nil || !*parameter.Required) {
			continue
		}
		switch {
		case captured && entry.validateContent != nil:
			value, err := entry.validateContent(unescapePathToken(raw))
			findings = v.appendContentParameterViolations(findings, parameter, entry.schema, value, err)
		default:
			var finding, collectionFinding validation.Violation
			checks := v.parameterChecks(parameter, entry.schema, &finding, &collectionFinding)
			if !captured || !entry.accepts(ctx, parameter, raw, checks) {
				findings = append(findings, v.parameterSchemaViolation(parameter, entry.schema, nil, finding, collectionFinding))
			}
		}
		if ctx.Err() != nil {
			return nil
		}
	}
	return findings
}

func (v *requestValidator) appendContentParameterViolations(violations []validation.Violation, parameter *v3.Parameter, schema *base.Schema, value any, err error) []validation.Violation {
	if err != nil {
		violations = append(violations, v.contentParameterViolation(parameter, schema, value, err))
	}
	if value != nil {
		if item, invalid := v.readOnlyParameterViolation(parameter, schema, value); invalid {
			violations = append(violations, item)
		}
	}
	return violations
}

func (p compiledPathParameter) accepts(ctx context.Context, parameter *v3.Parameter, raw string, checks parameterChecks) bool {
	if p.validate == nil {
		return false
	}
	for _, kind := range p.kinds {
		if ctx.Err() != nil {
			return false
		}
		if p.acceptsStyle(ctx, parameter, kind, raw, checks) {
			return true
		}
	}
	return false
}

func pathParameterKinds(schemas ...*jsonschema.Schema) []string {
	var kinds []string
	add := func(kind string) {
		if kind != "" && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	visited := make(map[*jsonschema.Schema]bool)
	for _, schema := range schemas {
		visitParameterSchemas(schema, visited, false, func(schema *jsonschema.Schema) bool {
			if schema.Types != nil {
				for _, kind := range schema.Types.ToStrings() {
					add(kind)
				}
				return false
			}
			for _, literal := range pathCollectionLiterals(schema) {
				add(pathLiteralKind(literal))
			}
			return true
		})
	}
	return kinds
}

func visitParameterSchemas(schema *jsonschema.Schema, visited map[*jsonschema.Schema]bool, includeObjectApplicators bool, descend func(*jsonschema.Schema) bool) {
	if schema == nil || visited[schema] {
		return
	}
	visited[schema] = true
	if !descend(schema) {
		return
	}
	visitParameterSchemas(schema.Ref, visited, includeObjectApplicators, descend)
	for _, alternatives := range [][]*jsonschema.Schema{schema.AllOf, schema.AnyOf, schema.OneOf} {
		for _, alternative := range alternatives {
			visitParameterSchemas(alternative, visited, includeObjectApplicators, descend)
		}
	}
	if includeObjectApplicators {
		visitParameterSchemas(schema.Then, visited, true, descend)
		visitParameterSchemas(schema.Else, visited, true, descend)
		for _, dependency := range schema.DependentSchemas {
			visitParameterSchemas(dependency, visited, true, descend)
		}
	}
}

func (p compiledParameterSchema) queryObjectMemberMatcher() func(string) bool {
	names := make(map[string]bool)
	var patterns []jsonschema.Regexp
	visitParameterSchemas(p.collection, make(map[*jsonschema.Schema]bool), true, func(schema *jsonschema.Schema) bool {
		if schema.Types != nil && !slices.Contains(schema.Types.ToStrings(), helpers.Object) {
			return false
		}
		for name := range schema.Properties {
			names[name] = true
		}
		for pattern := range schema.PatternProperties {
			patterns = append(patterns, pattern)
		}
		return true
	})
	return func(name string) bool {
		return names[name] || slices.ContainsFunc(patterns, func(pattern jsonschema.Regexp) bool {
			return pattern.MatchString(name)
		})
	}
}

func pathLiteralKind(value any) string {
	switch value.(type) {
	case string:
		return helpers.String
	case bool:
		return helpers.Boolean
	case json.Number, float32, float64, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return helpers.Number
	case []any:
		return helpers.Array
	case map[string]any:
		return helpers.Object
	default:
		return ""
	}
}

// Visit one combination of collection branches at a time, with Ref and AllOf
// contributing mandatory constraints. The yielded slice is borrowed.
func pathCollectionShapes(ctx context.Context, root *jsonschema.Schema, kind string) iter.Seq[[]*jsonschema.Schema] {
	type step struct {
		choices []*jsonschema.Schema
		next    *step
	}
	return func(yield func([]*jsonschema.Schema) bool) {
		var shape []*jsonschema.Schema
		visiting := make(map[*jsonschema.Schema]bool)
		var visit func(*step) bool
		visit = func(current *step) bool {
			if current == nil {
				return yield(shape)
			}
			for _, schema := range current.choices {
				if ctx.Err() != nil {
					return false
				}
				if visiting[schema] {
					if !visit(current.next) {
						return false
					}
					continue
				}
				if schema.Types != nil && !slices.Contains(schema.Types.ToStrings(), kind) {
					continue
				}
				next := current.next
				for _, choices := range [][]*jsonschema.Schema{schema.OneOf, schema.AnyOf} {
					if len(choices) != 0 {
						next = &step{choices, next}
					}
				}
				for i := len(schema.AllOf) - 1; i >= 0; i-- {
					next = &step{schema.AllOf[i : i+1], next}
				}
				if schema.Ref != nil {
					next = &step{[]*jsonschema.Schema{schema.Ref}, next}
				}
				visiting[schema] = true
				shape = append(shape, schema)
				keepGoing := visit(next)
				shape = shape[:len(shape)-1]
				delete(visiting, schema)
				if !keepGoing {
					return false
				}
			}
			return true
		}
		visit(&step{choices: []*jsonschema.Schema{root}})
	}
}

type pathCollectionToken struct {
	name  string
	value string
}

type pathScalarChoice struct {
	value any
	key   any // JSON scalar equality, including across numeric spellings
	kind  string
}

type pathNumberKey string

type pathContainsConstraint struct {
	schema  *jsonschema.Schema
	minimum int
}

func (p compiledPathParameter) acceptsStyle(ctx context.Context, parameter *v3.Parameter, kind, raw string, checks parameterChecks) bool {
	style, explode := parameter.EffectiveStyle(), parameter.IsExploded()
	delimiter := ","
	switch style {
	case helpers.LabelStyle:
		value, ok := strings.CutPrefix(raw, ".")
		if !ok {
			return false
		}
		raw = value
		if explode {
			delimiter = "."
		}
	case helpers.MatrixStyle:
		value, ok := strings.CutPrefix(raw, ";")
		if !ok {
			return false
		}
		raw = value
		switch {
		case explode && (kind == helpers.Array || kind == helpers.Object):
			delimiter = ";"
		default:
			if strings.Contains(raw, ";") {
				return false
			}
			name, value, _ := strings.Cut(raw, "=")
			if unescapePathToken(name) != parameter.Name {
				return false
			}
			raw = value
		}
	}

	switch kind {
	case helpers.Array:
		parts := strings.Split(raw, delimiter)
		tokens := make([]pathCollectionToken, len(parts))
		for i, token := range parts {
			if explode && style == helpers.MatrixStyle {
				name, value, _ := strings.Cut(token, "=")
				if unescapePathToken(name) != parameter.Name {
					return false
				}
				token = value
			}
			tokens[i].value = unescapePathToken(token)
		}
		return p.acceptsCollection(ctx, kind, tokens, checks)
	case helpers.Object:
		tokens, ok := objectTokens(strings.Split(raw, delimiter), explode, style == helpers.MatrixStyle, unescapePathToken)
		return ok && p.acceptsCollection(ctx, kind, tokens, checks)
	default:
		choice, ok := pathScalar(unescapePathToken(raw), kind)
		return ok && p.validate(choice.value) == nil
	}
}

func (p compiledParameterSchema) acceptsCollection(ctx context.Context, kind string, tokens []pathCollectionToken, checks parameterChecks) bool {
	if p.collection == nil {
		return false
	}
	values := make([]any, len(tokens))
	var instance any = values
	var object map[string]any
	if kind == helpers.Object {
		object = make(map[string]any, len(tokens))
		instance = object
	}
	var validated bool
	valid := func() bool {
		if object != nil {
			for i, token := range tokens {
				object[token.name] = values[i]
			}
		}
		err := p.validate(instance)
		if err != nil && !validated && checks.collectionFailure != nil {
			checks.collectionFailure(instance, err)
		}
		validated = true
		return err == nil && (checks.collectionCandidate == nil || checks.collectionCandidate(instance))
	}
	tryLiterals := func(literals []any) bool {
		for _, literal := range literals {
			if ctx.Err() != nil {
				return false
			}
			if decodePathCollectionLiteral(literal, kind, tokens, values) && valid() {
				return true
			}
		}
		return false
	}
	if p.literals != nil {
		if tryLiterals(p.literals) {
			return checks.direction == nil || checks.direction(instance)
		}
	} else {
		for shape := range pathCollectionShapes(ctx, p.collection, kind) {
			literals := pathCollectionLiterals(shape...)
			if literals != nil && tryLiterals(literals) || literals == nil && acceptsPathChoices(ctx, kind, tokens, shape, values, valid) {
				return checks.direction == nil || checks.direction(instance)
			}
		}
	}
	// Pruning can reject every interpretation before whole-schema validation.
	// Check one representative decoding for source locations in that case.
	if !validated && checks.collectionFailure != nil && ctx.Err() == nil {
		for shape := range pathCollectionShapes(ctx, p.collection, kind) {
			for i, token := range tokens {
				if ctx.Err() != nil {
					return false
				}
				constraints := pathMemberSchemas(kind, shape, token.name, i)
				choices, value := pathScalarChoices(token.value, constraints)
				if len(choices) != 0 {
					value = choices[0].value
				}
				values[i] = value
			}
			if ctx.Err() == nil {
				valid()
			}
			break
		}
	}
	return false
}

// Const and enum provide a finite set of value types and collection layouts.
func pathCollectionLiterals(shape ...*jsonschema.Schema) []any {
	for _, schema := range shape {
		if schema.Const != nil {
			return []any{*schema.Const}
		}
		if schema.Enum != nil {
			return schema.Enum.Values
		}
	}
	return nil
}

func requiredPathLiterals(schema *jsonschema.Schema, visited map[*jsonschema.Schema]bool) []any {
	if schema == nil || visited[schema] {
		return nil
	}
	visited[schema] = true
	if literals := pathCollectionLiterals(schema); literals != nil {
		return literals
	}
	if literals := requiredPathLiterals(schema.Ref, visited); literals != nil {
		return literals
	}
	for _, conjunct := range schema.AllOf {
		if literals := requiredPathLiterals(conjunct, visited); literals != nil {
			return literals
		}
	}
	return nil
}

func decodePathCollectionLiteral(literal any, kind string, tokens []pathCollectionToken, values []any) bool {
	array, _ := literal.([]any)
	object, _ := literal.(map[string]any)
	if kind == helpers.Array && len(array) != len(tokens) || kind == helpers.Object && len(object) != len(tokens) {
		return false
	}
	for i, token := range tokens {
		var hint any
		if kind == helpers.Array {
			hint = array[i]
		} else {
			hint = object[token.name]
		}
		switch hint := hint.(type) {
		case string:
			if token.value != hint {
				return false
			}
			values[i] = hint
		case bool:
			value, err := strconv.ParseBool(token.value)
			if err != nil || value != hint {
				return false
			}
			values[i] = value
		default:
			choice, ok := pathScalar(token.value, pathLiteralKind(hint))
			if !ok {
				return false
			}
			values[i] = choice.value
		}
	}
	return true
}

func acceptsPathChoices(ctx context.Context, kind string, tokens []pathCollectionToken, shape []*jsonschema.Schema, values []any, valid func() bool) bool {
	var uniqueItems bool
	var contains []pathContainsConstraint
	for _, schema := range shape {
		minimum, maximum := schema.MinItems, schema.MaxItems
		if kind == helpers.Object {
			minimum, maximum = schema.MinProperties, schema.MaxProperties
		}
		uniqueItems = uniqueItems || schema.UniqueItems
		if minimum != nil && len(tokens) < *minimum || maximum != nil && len(tokens) > *maximum {
			return false
		}
		if kind == helpers.Array && schema.Contains != nil {
			count := 1
			if schema.MinContains != nil {
				count = *schema.MinContains
			}
			if count > len(tokens) {
				return false
			}
			contains = append(contains, pathContainsConstraint{schema.Contains, count})
		}
	}
	var distinctChoices [][]pathScalarChoice
	if kind == helpers.Array && uniqueItems && len(tokens) > 1 {
		distinctChoices = make([][]pathScalarChoice, len(tokens))
	}
	type ambiguity struct {
		index   int
		choices []pathScalarChoice
		next    int
	}
	var ambiguous []ambiguity
	for i, token := range tokens {
		if ctx.Err() != nil {
			return false
		}
		constraints := pathMemberSchemas(kind, shape, token.name, i)
		for _, clause := range contains {
			if clause.minimum == len(tokens) {
				constraints = append(constraints, clause.schema)
			}
		}
		choices, _ := pathScalarChoices(token.value, constraints)
		if len(choices) == 0 {
			return false
		}
		if distinctChoices != nil {
			distinctChoices[i] = choices
		} else if len(choices) > 1 {
			ambiguous = append(ambiguous, ambiguity{index: i, choices: choices})
		}
		values[i] = choices[0].value
	}
	if distinctChoices != nil {
		for _, clause := range contains {
			if !clause.prioritizeDistinctMatches(ctx, distinctChoices) {
				return false
			}
		}
		return acceptsDistinctPathChoices(ctx, distinctChoices, values, valid)
	}
	for ctx.Err() == nil {
		if valid() {
			return true
		}
		position := len(ambiguous) - 1
		for ; position >= 0; position-- {
			item := &ambiguous[position]
			item.next = (item.next + 1) % len(item.choices)
			values[item.index] = item.choices[item.next].value
			if item.next != 0 {
				break
			}
		}
		if position < 0 {
			break
		}
	}
	return false
}

func acceptsDistinctPathChoices(ctx context.Context, choices [][]pathScalarChoice, values []any, valid func() bool) bool {
	if !assignDistinctPathChoices(ctx, choices, values) || ctx.Err() != nil {
		return false
	}
	if valid() {
		return true
	}
	used := make(map[any]bool, len(choices))
	for _, position := range choices {
		if len(position) == 1 {
			used[position[0].key] = true
		}
	}
	if len(used) == len(choices) {
		return false
	}
	var search func(int) bool
	search = func(index int) bool {
		if ctx.Err() != nil {
			return false
		}
		for index < len(choices) && len(choices[index]) == 1 {
			index++
		}
		if index == len(choices) {
			return valid()
		}
		for _, choice := range choices[index] {
			if used[choice.key] {
				continue
			}
			used[choice.key] = true
			values[index] = choice.value
			if search(index + 1) {
				return true
			}
			delete(used, choice.key)
		}
		return false
	}
	return search(0)
}

// Direct constraints bound the number of distinct matches and guide the search.
// The full validation still evaluates Contains in its original reference scope.
func (c pathContainsConstraint) prioritizeDistinctMatches(ctx context.Context, choices [][]pathScalarChoice) bool {
	if c.minimum <= 0 || c.minimum == len(choices) {
		return true
	}
	var kinds []string
	if c.schema.Types != nil {
		kinds = c.schema.Types.ToStrings()
	}
	matching := make(map[any]struct{})
	for _, position := range choices {
		if ctx.Err() != nil {
			return false
		}
		preferred := false
		for i, choice := range position {
			if len(kinds) != 0 && !slices.Contains(kinds, choice.kind) &&
				!(choice.kind == helpers.Integer && slices.Contains(kinds, helpers.Number)) {
				continue
			}
			if !satisfiesPathNumericBounds(choice.value, c.schema) {
				continue
			}
			matching[choice.key] = struct{}{}
			if !preferred {
				position[0], position[i] = choice, position[0]
				preferred = true
			}
		}
	}
	return len(matching) >= c.minimum
}

func satisfiesPathNumericBounds(value any, schema *jsonschema.Schema) bool {
	if schema.Minimum == nil && schema.Maximum == nil && schema.ExclusiveMinimum == nil && schema.ExclusiveMaximum == nil {
		return true
	}
	var number big.Rat
	switch value := value.(type) {
	case int64:
		number.SetInt64(value)
	case json.Number:
		if _, ok := number.SetString(value.String()); !ok {
			return true
		}
	default:
		return true
	}
	return (schema.Minimum == nil || number.Cmp(schema.Minimum) >= 0) &&
		(schema.Maximum == nil || number.Cmp(schema.Maximum) <= 0) &&
		(schema.ExclusiveMinimum == nil || number.Cmp(schema.ExclusiveMinimum) > 0) &&
		(schema.ExclusiveMaximum == nil || number.Cmp(schema.ExclusiveMaximum) < 0)
}

// Reassign earlier tokens to find a distinct JSON scalar for every token.
func assignDistinctPathChoices(ctx context.Context, choices [][]pathScalarChoice, values []any) bool {
	owners := make(map[any]int, len(choices))
	visited := make(map[any]int, len(choices))
	var assign func(int, int) bool
	assign = func(index, round int) bool {
		if ctx.Err() != nil {
			return false
		}
		for _, choice := range choices[index] {
			if visited[choice.key] == round {
				continue
			}
			visited[choice.key] = round
			owner, occupied := owners[choice.key]
			if !occupied || assign(owner, round) {
				owners[choice.key] = index
				values[index] = choice.value
				return true
			}
		}
		return false
	}
	for i := range choices {
		if !assign(i, i+1) {
			return false
		}
	}
	return true
}

func pathItemSchema(schema *jsonschema.Schema, index int) *jsonschema.Schema {
	if index < len(schema.PrefixItems) {
		return schema.PrefixItems[index]
	}
	if schema.Items2020 != nil {
		return schema.Items2020
	}
	switch items := schema.Items.(type) {
	case *jsonschema.Schema:
		return items
	case []*jsonschema.Schema:
		if index < len(items) {
			return items[index]
		}
		additional, _ := schema.AdditionalItems.(*jsonschema.Schema)
		return additional
	}
	return nil
}

func objectTokens(parts []string, explode, matrix bool, decode func(string) string) ([]pathCollectionToken, bool) {
	var tokens []pathCollectionToken
	seen := make(map[string]bool)
	for i := 0; i < len(parts); i++ {
		key := parts[i]
		var value string
		if explode {
			var hasValue bool
			key, value, hasValue = strings.Cut(key, "=")
			if !hasValue && !matrix {
				return nil, false
			}
		} else {
			i++
			if i == len(parts) {
				return nil, false
			}
			value = parts[i]
		}
		if decode != nil {
			key, value = decode(key), decode(value)
		}
		if seen[key] {
			return nil, false
		}
		seen[key] = true
		tokens = append(tokens, pathCollectionToken{key, value})
	}
	return tokens, true
}

func appendPathPropertySchemas(schemas []*jsonschema.Schema, parent *jsonschema.Schema, name string) []*jsonschema.Schema {
	before := len(schemas)
	if property := parent.Properties[name]; property != nil {
		schemas = append(schemas, property)
	}
	for pattern, property := range parent.PatternProperties {
		if pattern.MatchString(name) {
			schemas = append(schemas, property)
		}
	}
	if len(schemas) == before {
		if additional, ok := parent.AdditionalProperties.(*jsonschema.Schema); ok {
			schemas = append(schemas, additional)
		}
	}
	return schemas
}

func pathMemberSchemas(kind string, shape []*jsonschema.Schema, name string, index int) []*jsonschema.Schema {
	var constraints []*jsonschema.Schema
	for _, schema := range shape {
		if kind == helpers.Object {
			constraints = appendPathPropertySchemas(constraints, schema, name)
		} else if item := pathItemSchema(schema, index); item != nil {
			constraints = append(constraints, item)
		}
	}
	return constraints
}

// Split style delimiters first, then decode each value in its own wire position.
func unescapePathToken(raw string) string {
	value, _ := url.PathUnescape(raw) // the matcher has already checked the escape sequences
	return value
}

func pathScalarChoices(value string, schemas []*jsonschema.Schema) ([]pathScalarChoice, any) {
	// Collection-wide constraints can require a type absent from the member schema.
	kinds := pathParameterKinds(schemas...)
	for _, kind := range []string{helpers.String, helpers.Boolean, helpers.Number} {
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	var choices []pathScalarChoice
	var first any
	for _, kind := range kinds {
		candidate, ok := pathScalar(value, kind)
		if !ok {
			continue
		}
		if first == nil {
			first = candidate.value
		}
		if !slices.ContainsFunc(choices, func(choice pathScalarChoice) bool {
			return choice.key == candidate.key
		}) && !slices.ContainsFunc(schemas, func(schema *jsonschema.Schema) bool {
			return schema.Validate(candidate.value) != nil
		}) {
			choices = append(choices, candidate)
		}
	}
	return choices, first
}

func pathScalar(value, kind string) (pathScalarChoice, bool) {
	switch kind {
	case helpers.String:
		return pathScalarChoice{value, value, kind}, true
	case helpers.Integer, helpers.Number:
		return pathNumber(value, kind == helpers.Integer)
	case helpers.Boolean:
		b, err := strconv.ParseBool(value)
		return pathScalarChoice{b, b, kind}, err == nil
	default:
		return pathScalarChoice{}, false
	}
}

func pathNumber(value string, integer bool) (pathScalarChoice, bool) {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return pathScalarChoice{n, n, helpers.Integer}, true
	}
	// Check the decimal syntax, then use the same exact representation
	// and exponent limits as the compiled schema validator.
	if _, err := helpers.ParseNumber(value); err != nil && !errors.Is(err, strconv.ErrRange) {
		return pathScalarChoice{}, false
	}
	exact, ok := new(big.Rat).SetString(value)
	if !ok {
		return pathScalarChoice{}, false
	}
	kind := helpers.Number
	if exact.IsInt() {
		kind = helpers.Integer
		if exact.Num().IsInt64() {
			n := exact.Num().Int64()
			return pathScalarChoice{n, n, helpers.Integer}, true
		}
	} else if integer {
		return pathScalarChoice{}, false
	}
	return pathScalarChoice{json.Number(value), pathNumberKey(exact.RatString()), kind}, true
}
