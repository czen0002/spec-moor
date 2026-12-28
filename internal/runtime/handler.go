package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
)

const maxRequestBody = 10 << 20

type handler struct {
	holder  *Holder
	history *History
}

type Response struct {
	Status       int
	Headers      http.Header
	Body         []byte
	Problem      *validation.Problem
	Err          error
	RuleID       string
	Source       string
	InboundMode  config.ValidationMode
	OutboundMode config.ValidationMode
	Violations   []validation.Violation
}

func (h handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if h.history != nil {
		h.history.users.RLock()
		defer h.history.users.RUnlock()
	}
	snapshot, release, ok := h.holder.Acquire()
	if !ok {
		writeResponse(w, PrepareResponse(Response{Problem: validation.ServiceUnavailableProblem()}, nil))
		return
	}
	defer release()

	match := snapshot.contract.MatchRequest(r.Method, r.URL.EscapedPath())
	evaluated, body := evaluate(w, r, snapshot, match)
	response := PrepareResponse(evaluated, match.Operation)
	if h.history == nil {
		writeResponse(w, response)
		return
	}

	entry := h.history.entry(snapshot.contract, r, body, match, response, started)
	writeResponse(w, response)
	_ = http.NewResponseController(w).Flush()
	release()
	if err := h.history.Store.Record(context.WithoutCancel(r.Context()), entry); err != nil && h.history.ReportFailure != nil {
		h.history.ReportFailure()
	}
}

func evaluate(w http.ResponseWriter, r *http.Request, snapshot *Snapshot, match contract.RequestMatch) (Response, []byte) {
	var body []byte
	if match.Operation != nil {
		var err error
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
		if err != nil {
			var tooLarge *http.MaxBytesError
			problem := validation.RequestBodyReadProblem(match.Operation)
			if errors.As(err, &tooLarge) {
				problem = validation.PayloadTooLargeProblem(match.Operation)
			}
			return Response{Problem: problem}, nil
		}
	}
	return snapshot.evaluate(r, match, body, ParsePrefer(r.Header.Values("Prefer"))), body
}

// PrepareResponse maps an evaluated result to the HTTP status, headers and body.
func PrepareResponse(response Response, operation *contract.Operation) Response {
	// A standalone informational status cannot finish an HTTP exchange.
	if response.Err != nil || (response.Problem == nil && (response.Status < 200 || response.Status > 599)) {
		response.Problem = validation.GenerationFailureProblem(operation, nil)
		response.Headers = nil
	}
	if response.Problem == nil {
		return response
	}
	response.Status = response.Problem.Status
	response.Source = "error"
	response.Headers = response.Headers.Clone()
	if response.Headers == nil {
		response.Headers = make(http.Header)
	}
	response.Headers.Del("Preference-Applied")
	response.Headers.Set("Content-Type", validation.ProblemMediaType)
	encoded, _ := json.Marshal(response.Problem)
	response.Body = append(encoded, '\n')
	response.Headers.Set("Content-Length", strconv.Itoa(len(response.Body)))
	return response
}

func writeResponse(w http.ResponseWriter, response Response) {
	for name, values := range response.Headers {
		w.Header()[name] = values
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header()["Content-Type"] = nil
	}
	w.WriteHeader(response.Status)
	if len(response.Body) != 0 {
		_, _ = w.Write(response.Body)
	}
}
