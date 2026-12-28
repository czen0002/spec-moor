package config

import (
	"encoding/json"
	"errors"

	"go.yaml.in/yaml/v3"
)

// DecodeRuleFile uses the same strict decoder as Rule loading on disk.
func DecodeRuleFile(name string, data []byte) ([]Rule, error) {
	return readRules(name, data)
}

// The starter format deliberately excludes predicates, templates and mode
// overrides. Keep zero values for enabled and priority visible to the editor.
type starterRule struct {
	ID          string `yaml:"id"`
	Enabled     bool   `yaml:"enabled"`
	OperationID string `yaml:"operationId,omitempty"`
	Method      string `yaml:"method,omitempty"`
	Path        string `yaml:"path,omitempty"`
	Priority    int    `yaml:"priority"`
	Response    struct {
		Status  int               `yaml:"status"`
		Headers map[string]string `yaml:"headers,omitempty"`
		Body    *yaml.Node        `yaml:"body,omitempty"`
		Fixture string            `yaml:"fixture,omitempty"`
	} `yaml:"response"`
}

// EncodeStarterRule serializes one disabled Rule for subsequent compilation.
func EncodeStarterRule(rule Rule) ([]byte, error) {
	if rule.Enabled || rule.Priority != 0 || len(rule.Predicates) != 0 || rule.ValidationMode != "" || rule.Response.Template != nil {
		return nil, errors.New("expected a disabled starter Rule without overrides")
	}
	out := starterRule{ID: rule.ID, OperationID: rule.OperationID, Method: rule.Method, Path: rule.Path}
	out.Response.Status = rule.Response.Status
	out.Response.Headers = rule.Response.Headers
	out.Response.Fixture = rule.Response.Fixture
	if body := rule.Response.Body; body != nil {
		if body.Text != nil {
			out.Response.Body = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: *body.Text}
		} else {
			// Parsing the JSON as YAML nodes preserves scalar types, including
			// null, without passing integer values through float64.
			var doc yaml.Node
			if !json.Valid(body.JSON) || yaml.Unmarshal(body.JSON, &doc) != nil || len(doc.Content) != 1 {
				return nil, errors.New("invalid inline JSON response")
			}
			out.Response.Body = doc.Content[0]
		}
	}
	return yaml.Marshal(struct {
		Version int           `yaml:"version"`
		Rules   []starterRule `yaml:"rules"`
	}{1, []starterRule{out}})
}
