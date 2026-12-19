package persistence

import (
	"net/http"
	"time"

	"github.com/czen/specmoor/internal/config"
)

type Entry struct {
	ID               int64                  `json:"id"`
	Timestamp        time.Time              `json:"timestamp"`
	Method           string                 `json:"method"`
	Path             string                 `json:"path"`
	Query            string                 `json:"query"`
	OperationAnchor  string                 `json:"operationAnchor"`
	MatchedRuleID    string                 `json:"matchedRuleId"`
	ResponseSource   string                 `json:"responseSource"`
	StatusCode       int                    `json:"statusCode"`
	DurationMS       int64                  `json:"durationMs"`
	InboundMode      *config.ValidationMode `json:"inboundValidationMode"`
	OutboundMode     *config.ValidationMode `json:"outboundValidationMode"`
	ValidationStatus string                 `json:"validationStatus"`
	RequestHeaders   http.Header            `json:"requestHeaders"`
	RequestBody      *string                `json:"requestBody,omitempty"`
	ResponseHeaders  http.Header            `json:"responseHeaders"`
	ResponseBody     *string                `json:"responseBody,omitempty"`
	Violations       []Violation            `json:"violations"`
	credentials      *credentialFields
}

type Violation struct {
	Direction         string  `json:"direction"`
	Reason            string  `json:"reason"`
	Pointer           *string `json:"pointer,omitempty"`
	ParameterName     string  `json:"parameterName,omitempty"`
	ParameterLocation string  `json:"parameterLocation,omitempty"`
	SpecFile          string  `json:"specFile,omitempty"`
	SpecLine          int     `json:"specLine,omitempty"`
	SpecColumn        int     `json:"specColumn,omitempty"`
}
