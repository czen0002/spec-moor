package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/czen/specmoor/internal/inputs"
	"go.yaml.in/yaml/v3"
)

// Rule carries the configuration for one Rule and its file and declaration order.
type Rule struct {
	ID             string
	Enabled        bool
	OperationID    string
	Method         string
	Path           string
	Priority       int
	ValidationMode ValidationMode
	Predicates     []RulePredicate
	Response       RuleResponse
	Filename       string
	Index          int
}

type RuleResponse struct {
	Status   int
	Headers  map[string]string
	Body     *InlineBody
	Fixture  string
	Template *string
}

// InlineBody keeps the JSON encoding and, for a YAML string, its raw text.
type InlineBody struct {
	JSON []byte
	Text *string
}

type RulePredicate struct {
	Location PredicateLocation
	Key      string
	Operator PredicateOperator
	Value    string
}

// DiagnosticLocation identifies a predicate without exposing a body expression.
func (p RulePredicate) DiagnosticLocation() string {
	if p.Location == MatchBody {
		return "match.body"
	}
	return fmt.Sprintf("match.%s[%q]", p.Location, p.Key)
}

type PredicateLocation string

const (
	MatchPath   PredicateLocation = "path"
	MatchQuery  PredicateLocation = "query"
	MatchHeader PredicateLocation = "header"
	MatchBody   PredicateLocation = "body"
)

type PredicateOperator string

const (
	Exact  PredicateOperator = "exact"
	Regex  PredicateOperator = "regex"
	Exists PredicateOperator = "exists"
)

type ruleFile struct {
	Version yaml.Node  `yaml:"version"`
	Rules   []ruleYAML `yaml:"rules"`
}

type ruleYAML struct {
	ID             yaml.Node    `yaml:"id"`
	Enabled        yaml.Node    `yaml:"enabled"`
	OperationID    yaml.Node    `yaml:"operationId"`
	Method         yaml.Node    `yaml:"method"`
	Path           yaml.Node    `yaml:"path"`
	Priority       yaml.Node    `yaml:"priority"`
	ValidationMode yaml.Node    `yaml:"validationMode"`
	Match          matchYAML    `yaml:"match"`
	Response       responseYAML `yaml:"response"`
}

type responseYAML struct {
	Status   yaml.Node            `yaml:"status"`
	Headers  map[string]yaml.Node `yaml:"headers"`
	Body     yaml.Node            `yaml:"body"`
	Fixture  yaml.Node            `yaml:"fixture"`
	Template yaml.Node            `yaml:"template"`
}

type matchYAML struct {
	Path    map[string]predicateYAML `yaml:"path"`
	Query   map[string]predicateYAML `yaml:"query"`
	Headers map[string]predicateYAML `yaml:"headers"`
	Body    []bodyPredicateYAML      `yaml:"body"`
}

type predicateYAML struct {
	Exact  yaml.Node `yaml:"exact"`
	Regex  yaml.Node `yaml:"regex"`
	Exists yaml.Node `yaml:"exists"`
}

type bodyPredicateYAML struct {
	Path          yaml.Node `yaml:"path"`
	predicateYAML `yaml:",inline"`
}

// LoadRules reads rules/*.yaml in lexical order from the Service directory.
func LoadRules(directory string) ([]Rule, error) {
	return LoadRuleInputs(directory, nil)
}

func LoadRuleInputs(directory string, capture *inputs.Capture) ([]Rule, error) {
	dir := filepath.Join(directory, "rules")
	names, err := ruleNames(dir)
	capture.Record(inputs.Path{Name: dir, Suffix: ".yaml"}, []byte(strings.Join(names, "\x00")), err, func() ([]byte, error) {
		names, err := ruleNames(dir)
		return []byte(strings.Join(names, "\x00")), err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var rules []Rule
	ids := make(map[string]string)
	for _, name := range names {
		path := filepath.Join(dir, name)
		data, err := capture.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("load Rules %q: %w", path, err)
		}
		fileRules, err := readRules(path, data)
		if err != nil {
			return nil, fmt.Errorf("load Rules %q: %w", path, err)
		}
		for _, rule := range fileRules {
			if previous, exists := ids[rule.ID]; exists {
				return nil, fmt.Errorf("duplicate Rule ID %q in %q and %q", rule.ID, previous, path)
			}
			ids[rule.ID] = path
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

func ruleNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && filepath.Ext(name) == ".yaml" && !strings.HasPrefix(name, ".#") {
			names = append(names, name)
		}
	}
	return names, nil
}

func readRules(path string, data []byte) ([]Rule, error) {
	var file ruleFile
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		return nil, configurationYAMLError(err, "Rule")
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, configurationYAMLError(err, "Rule")
		}
		return nil, errors.New("expected one YAML document")
	}
	version, err := ruleInteger("version", &file.Version)
	if err != nil {
		return nil, err
	}
	if err := ValidateVersion(version); err != nil {
		return nil, err
	}

	rules := make([]Rule, 0, len(file.Rules))
	for index, source := range file.Rules {
		rule, err := decodeRule(source, path, index)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

func configurationYAMLError(err error, subject string) error {
	// yaml.v3 includes source values in type errors. Keep the location and
	// category without propagating values such as a misplaced response body.
	var typeError *yaml.TypeError
	if errors.As(err, &typeError) && len(typeError.Errors) > 0 {
		var line int
		issue := typeError.Errors[0]
		if _, err := fmt.Sscanf(issue, "line %d:", &line); err == nil {
			_, detail, _ := strings.Cut(issue, ": ")
			switch {
			case strings.HasPrefix(detail, "field "):
				return fmt.Errorf("line %d: unknown configuration field", line)
			case strings.HasPrefix(detail, "mapping key "):
				return fmt.Errorf("line %d: duplicate mapping key", line)
			default:
				return fmt.Errorf("line %d: invalid %s configuration value", line, subject)
			}
		}
	}
	var line int
	if _, err := fmt.Sscanf(err.Error(), "yaml: line %d:", &line); err == nil {
		return fmt.Errorf("line %d: invalid %s YAML", line, subject)
	}
	return fmt.Errorf("invalid %s YAML", subject)
}

func decodeRule(source ruleYAML, path string, index int) (Rule, error) {
	id, err := ruleString("id", &source.ID)
	if err != nil {
		return Rule{}, err
	}
	if strings.TrimSpace(id) == "" {
		return Rule{}, fmt.Errorf("Rule %d requires an ID", index+1)
	}
	rule := Rule{ID: id, Filename: path, Index: index}
	if err := source.populate(&rule); err != nil {
		return Rule{}, fmt.Errorf("Rule %q: %w", id, err)
	}
	return rule, nil
}

func (source ruleYAML) populate(rule *Rule) error {
	enabled := resolveAlias(&source.Enabled)
	quoted := enabled.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0
	if enabled.Kind != yaml.ScalarNode || enabled.Tag != "!!bool" || quoted || enabled.Decode(&rule.Enabled) != nil {
		return errors.New("enabled must be an explicit YAML boolean")
	}
	var err error
	rule.OperationID, err = ruleString("operationId", &source.OperationID)
	if err != nil {
		return err
	}
	rule.Method, err = ruleString("method", &source.Method)
	if err != nil {
		return err
	}
	rule.Path, err = ruleString("path", &source.Path)
	if err != nil {
		return err
	}
	if source.OperationID.Kind != 0 && source.Method.Kind == 0 && source.Path.Kind == 0 {
		if rule.OperationID == "" || strings.ContainsFunc(rule.OperationID, unicode.IsSpace) {
			return errors.New("operationId must be non-empty and contain no whitespace")
		}
	} else if source.OperationID.Kind == 0 && source.Method.Kind != 0 && source.Path.Kind != 0 {
		if !httpToken(rule.Method) || !strings.HasPrefix(rule.Path, "/") {
			return errors.New("method must be an HTTP token and path must start with /")
		}
		rule.Method = strings.ToUpper(rule.Method)
	} else {
		return errors.New("specify either operationId or method and path")
	}
	rule.Priority, err = ruleInteger("priority", &source.Priority)
	if err != nil {
		return err
	}
	mode, err := ruleString("validationMode", &source.ValidationMode)
	if err != nil {
		return err
	}
	rule.ValidationMode = ValidationMode(mode)
	if source.ValidationMode.Kind != 0 && !rule.ValidationMode.Valid() {
		return fmt.Errorf("invalid validationMode %q", mode)
	}
	rule.Predicates, err = source.Match.predicates()
	if err != nil {
		return err
	}
	rule.Response, err = source.Response.response()
	return err
}

func (source responseYAML) response() (RuleResponse, error) {
	status, err := ruleInteger("response.status", &source.Status)
	if err != nil {
		return RuleResponse{}, err
	}
	if status < 100 || status > 599 {
		return RuleResponse{}, errors.New("response.status must be in 100–599")
	}
	response := RuleResponse{Status: status}
	if len(source.Headers) != 0 {
		response.Headers = make(map[string]string, len(source.Headers))
	}
	for _, name := range slices.Sorted(maps.Keys(source.Headers)) {
		node := source.Headers[name]
		if !httpToken(name) {
			return RuleResponse{}, fmt.Errorf("invalid response header name %q", name)
		}
		key := textproto.CanonicalMIMEHeaderKey(name)
		if _, exists := response.Headers[key]; exists {
			return RuleResponse{}, fmt.Errorf("duplicate response header %q", key)
		}
		value, err := ruleString("response header "+key, &node)
		if err != nil {
			return RuleResponse{}, err
		}
		if strings.ContainsFunc(value, func(r rune) bool { return r < ' ' && r != '	' || r == 127 }) {
			return RuleResponse{}, fmt.Errorf("invalid value for response header %q", key)
		}
		response.Headers[key] = value
	}
	if presentNodes(&source.Body, &source.Fixture, &source.Template) > 1 {
		return RuleResponse{}, errors.New("response allows at most one of body, fixture or template")
	}
	switch {
	case source.Body.Kind != 0:
		response.Body, err = compileInlineBody(&source.Body)
	case source.Fixture.Kind != 0:
		response.Fixture, err = ruleString("response.fixture", &source.Fixture)
		if err == nil && strings.TrimSpace(response.Fixture) == "" {
			err = errors.New("response.fixture must be non-empty")
		}
	case source.Template.Kind != 0:
		var template string
		template, err = ruleString("response.template", &source.Template)
		response.Template = &template
	}
	return response, err
}

func (m matchYAML) predicates() ([]RulePredicate, error) {
	var result []RulePredicate
	for _, group := range []struct {
		location PredicateLocation
		values   map[string]predicateYAML
	}{
		{MatchPath, m.Path},
		{MatchQuery, m.Query},
		{MatchHeader, m.Headers},
	} {
		for _, key := range slices.Sorted(maps.Keys(group.values)) {
			if group.location == MatchHeader && !httpToken(key) {
				return nil, fmt.Errorf("invalid match header name %q", key)
			}
			p, err := group.values[key].predicate(group.location, key)
			if err != nil {
				return nil, err
			}
			result = append(result, p)
		}
	}
	for _, body := range m.Body {
		path, err := ruleString("match.body.path", &body.Path)
		if err != nil {
			return nil, err
		}
		if path == "" {
			return nil, errors.New("match.body.path is required")
		}
		p, err := body.predicate(MatchBody, path)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, nil
}

func (p predicateYAML) predicate(location PredicateLocation, key string) (RulePredicate, error) {
	result := RulePredicate{Location: location, Key: key}
	field := result.DiagnosticLocation()
	if presentNodes(&p.Exact, &p.Regex, &p.Exists) != 1 {
		return RulePredicate{}, fmt.Errorf("%s requires exactly one of exact, regex or exists", field)
	}
	var err error
	switch {
	case p.Exact.Kind != 0:
		result.Operator = Exact
		result.Value, err = ruleString(field+".exact", &p.Exact)
	case p.Regex.Kind != 0:
		result.Operator = Regex
		result.Value, err = ruleString(field+".regex", &p.Regex)
	default:
		result.Operator = Exists
		node := resolveAlias(&p.Exists)
		var value bool
		if node.Tag != "!!bool" || node.Decode(&value) != nil {
			return RulePredicate{}, fmt.Errorf("%s.exists: expected a boolean", field)
		}
		result.Value = strconv.FormatBool(value)
	}
	return result, err
}

func presentNodes(nodes ...*yaml.Node) int {
	count := 0
	for _, node := range nodes {
		if node.Kind != 0 {
			count++
		}
	}
	return count
}

func ruleInteger(field string, node *yaml.Node) (int, error) {
	if node.Kind == 0 {
		return 0, nil
	}
	node = resolveAlias(node)
	if node.Tag != "!!int" {
		return 0, fmt.Errorf("%s: expected an integer", field)
	}
	var value int
	if err := node.Decode(&value); err != nil {
		return 0, fmt.Errorf("%s: integer is out of range", field)
	}
	return value, nil
}

func ruleString(field string, node *yaml.Node) (string, error) {
	if node.Kind == 0 {
		return "", nil
	}
	node = resolveAlias(node)
	if node.Tag != "!!str" {
		return "", fmt.Errorf("%s: expected a string", field)
	}
	return node.Value, nil
}

func resolveAlias(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

func httpToken(value string) bool {
	return value != "" && !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
			r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-.^`_|~", r))
	})
}

func compileInlineBody(node *yaml.Node) (*InlineBody, error) {
	var value any
	if err := node.Decode(&value); err != nil {
		return nil, errors.New("invalid inline body")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("inline body must be JSON-compatible")
	}
	body := &InlineBody{JSON: encoded}
	if text, ok := value.(string); ok {
		body.Text = &text
	}
	return body, nil
}
