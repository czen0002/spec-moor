package rules

import (
	"encoding/json"
	"slices"
	"strings"
	"text/template"
)

func compileTemplate(source string) (*template.Template, error) {
	return template.New("response").Funcs(template.FuncMap{
		"toJson": func(value any) (string, error) {
			encoded, err := json.Marshal(value)
			return string(encoded), err
		},
		"jsonEscape": func(value string) string {
			encoded, _ := json.Marshal(value)
			return string(encoded[1 : len(encoded)-1])
		},
	}).Parse(source)
}

func (r *Request) Method() string { return r.method }
func (r *Request) Path() string   { return r.path }
func (r *Request) Body() any      { return r.decodeBody().value }

func (r *Request) Header(name string) string {
	values := r.headers[strings.ToLower(name)]
	if len(values) != 0 {
		return values[0]
	}
	return ""
}

func (r *Request) Headers(name string) []string {
	return slices.Clone(r.headers[strings.ToLower(name)])
}

func (r *Request) Query(name string) string { return r.query.Get(name) }

func (r *Request) QueryAll(name string) []string { return slices.Clone(r.query[name]) }
