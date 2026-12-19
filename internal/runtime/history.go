package runtime

import (
	"net/http"
	"sync"
	"time"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/persistence"
	"github.com/czen/specmoor/internal/validation"
)

const (
	historyBypassed = "bypassed"
	historyPassed   = "passed"
	historyWarned   = "warned"
	historyFailed   = "failed"
)

type History struct {
	users         sync.RWMutex
	Store         *persistence.Store
	Policy        config.History
	ReportFailure func()
}

// Close waits for handlers started before the Holder closed.
func (h *History) Close() error {
	h.users.Lock()
	defer h.users.Unlock()
	return h.Store.Close()
}

func (h *History) entry(c *contract.Contract, request *http.Request, body []byte, match contract.RequestMatch, response Response, started time.Time) persistence.Entry {
	entry := persistence.Entry{
		Timestamp: started, Method: request.Method, Path: request.URL.EscapedPath(), Query: request.URL.RawQuery,
		MatchedRuleID: response.RuleID, ResponseSource: response.Source, StatusCode: response.Status,
		DurationMS: time.Since(started).Milliseconds(), ValidationStatus: historyBypassed,
		RequestHeaders: request.Header.Clone(), ResponseHeaders: response.Headers.Clone(),
	}
	if request.Host != "" {
		if entry.RequestHeaders == nil {
			entry.RequestHeaders = make(http.Header)
		}
		entry.RequestHeaders.Set("Host", request.Host)
	}
	if h.Policy.CaptureBodies {
		entry.RequestBody = persistence.CaptureBody(body, request.Header.Get("Content-Type"))
		if request.Method != http.MethodHead && contract.StatusAllowsResponseBody(response.Status) {
			entry.ResponseBody = persistence.CaptureBody(response.Body, response.Headers.Get("Content-Type"))
		}
	}
	entry.ClassifyCredentials(c)
	if h.Policy.RedactSensitive {
		entry.MaskCredentials(c)
	}
	if match.Operation != nil {
		entry.OperationAnchor = match.Operation.Anchor()
	}
	if response.InboundMode != "" {
		entry.InboundMode = &response.InboundMode
	}
	if response.OutboundMode != "" {
		entry.OutboundMode = &response.OutboundMode
	}
	if checked(response.InboundMode) || checked(response.OutboundMode) {
		entry.ValidationStatus = historyPassed
	}
	for _, v := range response.Violations {
		finding := persistence.Violation{
			Direction: v.Direction, Reason: v.Reason, Pointer: v.Pointer, ParameterName: v.ParameterName, ParameterLocation: v.ParameterLocation,
			SpecFile: v.SpecFile, SpecLine: v.SpecLine, SpecColumn: v.SpecColumn,
		}
		entry.Violations = append(entry.Violations, finding)
		mode := response.OutboundMode
		if v.Direction == validation.InboundDirection {
			mode = response.InboundMode
		}
		switch {
		case mode == config.Strict:
			entry.ValidationStatus = historyFailed
		case mode == config.Warning && entry.ValidationStatus != historyFailed:
			entry.ValidationStatus = historyWarned
		}
	}
	return entry
}

func checked(mode config.ValidationMode) bool { return mode == config.Strict || mode == config.Warning }
