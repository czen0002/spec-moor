package application

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/validation"
)

// Message carries the supplied HTTP message. Path is the escaped request path.
// Method, Path and Query apply only to requests.
type Message struct {
	Method, Path string
	Query        url.Values
	Header       http.Header
	Body         []byte
}

// CheckReport carries the outcome of strict offline Contract validation.
type CheckReport struct {
	Warnings        []string               `json:"-"`
	Passed          bool                   `json:"passed"`
	OperationAnchor string                 `json:"operationAnchor,omitempty"`
	Violations      []validation.Violation `json:"violations"`
	Problem         *validation.Problem    `json:"problem,omitempty"`
}

// CheckRequest matches and validates a request without evaluating any response.
func CheckRequest(in Input, msg Message, skipSecurity bool) (CheckReport, error) {
	var body io.Reader
	if msg.Body != nil {
		body = bytes.NewReader(msg.Body)
	}
	request, err := http.NewRequest(msg.Method, msg.Path, body)
	if err != nil {
		return CheckReport{}, errors.New("invalid request method or path")
	}
	request.Header = msg.Header.Clone()
	request.URL.RawQuery = msg.Query.Encode()

	c, err := openContract(in)
	if err != nil {
		return CheckReport{}, err
	}
	defer c.Close()

	settings := config.Validation{Mode: config.Strict, Security: "presence"}
	if skipSecurity {
		settings.Security = "off"
	}
	result := validation.Inbound(c.Contract, c.validator, request, nil, "", settings)
	if result.Err != nil {
		return CheckReport{}, result.Err
	}
	var anchor string
	if result.Match.Operation != nil {
		anchor = result.Match.Operation.Anchor()
	}
	return newCheckReport(c.Warnings, anchor, result.Violations, result.Problem), nil
}

// CheckResponse validates the supplied status, headers and body for one Operation.
func CheckResponse(in Input, anchor string, status int, msg Message) (CheckReport, error) {
	if status < 100 || status > 599 {
		return CheckReport{}, errors.New("response status must be an HTTP status from 100 to 599")
	}
	c, err := openContract(in)
	if err != nil {
		return CheckReport{}, err
	}
	defer c.Close()

	op, ok := c.Contract.ResolveOperation(anchor)
	if !ok {
		return CheckReport{}, errors.New("unknown Operation anchor")
	}
	result := validation.Outbound(c.validator, &op, status, msg.Header, msg.Body, config.Strict)
	if result.Err != nil {
		return CheckReport{}, result.Err
	}
	return newCheckReport(c.Warnings, op.Anchor(), result.Violations, result.Problem), nil
}

func newCheckReport(warnings []string, anchor string, violations []validation.Violation, problem *validation.Problem) CheckReport {
	if violations == nil {
		violations = []validation.Violation{}
	}
	return CheckReport{
		Warnings: warnings, Passed: problem == nil, OperationAnchor: anchor, Violations: violations, Problem: problem,
	}
}
