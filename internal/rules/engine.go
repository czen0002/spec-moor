package rules

import (
	"bytes"
	"cmp"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/inputs"
)

// Engine owns the compiled Rules of one candidate Snapshot.
type Engine struct {
	rules       []*Rule
	byOperation map[contract.Operation][]*Rule
	warnings    []MatcherWarning
}

// MatcherWarning identifies Rules with the same priority and match conditions.
type MatcherWarning struct {
	OperationAnchor string    `json:"operationAnchor"`
	RuleIDs         [2]string `json:"ruleIds"`
	Priority        int       `json:"priority"`
}

// Rule contains the compiled behavior for one configured response.
type Rule struct {
	id               string
	enabled          bool
	configuredAnchor string
	operation        *contract.Operation
	priority         int
	filename         string
	fixturePath      string
	index            int
	mode             config.ValidationMode
	predicates       []predicate
	response         compiledResponse
}

func (r *Rule) ID() string { return r.id }

func (r *Rule) Enabled() bool { return r.enabled }

func (r *Rule) Priority() int { return r.priority }

// Filename is the name of the file in the Service's rules directory.
func (r *Rule) Filename() string { return filepath.Base(r.filename) }

// FixturePath is the configured path relative to the Fixture root, if present.
func (r *Rule) FixturePath() string { return r.fixturePath }

func (r *Rule) ValidationMode() config.ValidationMode { return r.mode }

// ConfiguredAnchor is the Rule's original ID or normalized method/path anchor.
func (r *Rule) ConfiguredAnchor() string { return r.configuredAnchor }

// Operation returns the binding, if the Contract contains the configured Operation.
func (r *Rule) Operation() (contract.Operation, bool) {
	if r.operation == nil {
		return contract.Operation{}, false
	}
	return *r.operation, true
}

// MatcherDescriptions reports predicate locations and operators. Body locations
// omit the JSONPath expression because it can contain values in a filter.
func (r *Rule) MatcherDescriptions() []string {
	descriptions := make([]string, 0, len(r.predicates))
	for _, predicate := range r.predicates {
		descriptions = append(descriptions, predicate.DiagnosticLocation()+" "+string(predicate.Operator))
	}
	return descriptions
}

// Load compiles all Rule files for the given Contract.
func Load(directory string, c *contract.Contract) (*Engine, error) {
	return LoadInputs(directory, c, nil)
}

func LoadInputs(directory string, c *contract.Contract, capture *inputs.Capture) (*Engine, error) {
	definitions, err := config.LoadRuleInputs(directory, capture)
	if err != nil {
		return nil, err
	}
	return Compile(directory, c, definitions, capture)
}

// Compile builds an immutable engine from decoded Rule definitions in declaration order.
func Compile(directory string, c *contract.Contract, defs []config.Rule, capture *inputs.Capture) (*Engine, error) {
	fixtures := fixtureLoader{directory: directory, capture: capture}
	defer fixtures.close()
	return compileRules(c, defs, &fixtures)
}

// CompileStarter compiles one decoded candidate. Its only possible Fixture
// reference is already pinned in memory, so no disk lookup is necessary.
func CompileStarter(c *contract.Contract, def config.Rule, fixture []byte) (*Rule, error) {
	var fixtures fixtureLoader
	if path := def.Response.Fixture; path != "" {
		fixtures.byPath = map[string]fixtureLookup{path: {data: bytes.Clone(fixture)}}
	}
	engine, err := compileRules(c, []config.Rule{def}, &fixtures)
	if err != nil {
		return nil, err
	}
	return engine.rules[0], nil
}

func compileRules(c *contract.Contract, defs []config.Rule, fixtures *fixtureLoader) (*Engine, error) {
	engine := &Engine{byOperation: make(map[contract.Operation][]*Rule)}
	ids := make(map[string]struct{}, len(defs))
	for _, definition := range defs {
		if _, exists := ids[definition.ID]; exists {
			return nil, fmt.Errorf("duplicate Rule ID %q", definition.ID)
		}
		ids[definition.ID] = struct{}{}
		predicates, err := compilePredicates(definition.Predicates)
		if err != nil {
			return nil, fmt.Errorf("%s: Rule %q: %w", definition.Filename, definition.ID, err)
		}
		response, err := compileResponse(definition.Response, definition.Enabled, fixtures)
		if err != nil {
			return nil, fmt.Errorf("%s: Rule %q: %w", definition.Filename, definition.ID, err)
		}
		anchor := definition.OperationID
		if anchor == "" {
			anchor = definition.Method + " " + definition.Path
		}
		rule := &Rule{
			id: definition.ID, enabled: definition.Enabled, configuredAnchor: anchor, priority: definition.Priority, filename: definition.Filename,
			fixturePath: definition.Response.Fixture, index: definition.Index, mode: definition.ValidationMode, predicates: predicates, response: response,
		}
		engine.rules = append(engine.rules, rule)
		op, bound := resolveOperation(c, definition)
		if !bound {
			continue
		}
		rule.operation = &op
		if !rule.enabled {
			continue
		}
		for _, earlier := range engine.byOperation[op] {
			if rule.priority == earlier.priority && slices.EqualFunc(rule.predicates, earlier.predicates, samePredicate) {
				engine.warnings = append(engine.warnings, MatcherWarning{
					OperationAnchor: op.Anchor(), RuleIDs: [2]string{earlier.id, rule.id}, Priority: rule.priority,
				})
				break
			}
		}
		engine.byOperation[op] = append(engine.byOperation[op], rule)
	}
	for _, bound := range engine.byOperation {
		slices.SortFunc(bound, compareRules)
	}
	return engine, nil
}

func resolveOperation(c *contract.Contract, definition config.Rule) (contract.Operation, bool) {
	if definition.OperationID != "" {
		return c.OperationByID(definition.OperationID)
	}
	return c.OperationByMethodPath(definition.Method, definition.Path)
}

func compareRules(a, b *Rule) int {
	return cmp.Or(cmp.Compare(b.priority, a.priority), cmp.Compare(len(b.predicates), len(a.predicates)),
		cmp.Compare(a.filename, b.filename), cmp.Compare(a.index, b.index))
}

// Rules returns copies of the compiled Rules in file and declaration order,
// including Orphaned Rules.
func (e *Engine) Rules() []*Rule {
	rules := slices.Clone(e.rules)
	for i, rule := range rules {
		detached := *rule
		rules[i] = &detached
	}
	return rules
}

// Warnings returns advisory diagnostics for duplicate matchers.
func (e *Engine) Warnings() []string {
	var messages []string
	for _, warning := range e.warnings {
		messages = append(messages, fmt.Sprintf("Rules %q and %q have identical matchers at priority %d for Operation %q",
			warning.RuleIDs[0], warning.RuleIDs[1], warning.Priority, warning.OperationAnchor))
	}
	return messages
}

func (e *Engine) MatcherWarnings() []MatcherWarning {
	return append([]MatcherWarning{}, e.warnings...)
}

// Match returns a copy of the first matching Rule for the selected Operation, if any.
func (e *Engine) Match(match contract.RequestMatch, request *Request) *Rule {
	if match.Operation == nil {
		return nil
	}
	for _, rule := range e.byOperation[*match.Operation] {
		if rule.matches(match.PathParameters, request) {
			detached := *rule
			return &detached
		}
	}
	return nil
}
