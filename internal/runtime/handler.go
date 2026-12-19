package runtime

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/validation"
)

const maxRequestBody = 10 << 20

type handler struct{ holder *Holder }

type Response struct {
	Status            int
	Headers           http.Header
	Body              []byte
	Problem           *validation.Problem
	Err               error
	AppliedPreference generator.Preference
}

func (h handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	snapshot, release, ok := h.holder.Acquire()
	if !ok {
		writeResponse(w, Response{Problem: validation.ServiceUnavailableProblem()})
		return
	}
	defer release()

	match := snapshot.contract.MatchRequest(r.Method, r.URL.EscapedPath())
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
			writeResponse(w, Response{Problem: problem})
			return
		}
	}

	response := snapshot.evaluate(r, match, body, parsePrefer(r.Header.Values("Prefer")))
	// A standalone informational status cannot finish an HTTP exchange.
	if response.Err != nil || (response.Problem == nil && (response.Status < 200 || response.Status > 599)) {
		response = Response{Problem: validation.GenerationFailureProblem(match.Operation, nil)}
	}
	writeResponse(w, response)
}

func writeResponse(w http.ResponseWriter, response Response) {
	for name, values := range response.Headers {
		w.Header()[name] = values
	}
	w.Header().Del("Preference-Applied")
	if response.Problem != nil {
		w.Header().Set("Content-Type", validation.ProblemMediaType)
		w.WriteHeader(response.Problem.Status)
		_ = json.NewEncoder(w).Encode(response.Problem)
		return
	}
	if preference := preferenceApplied(response.AppliedPreference); preference != "" {
		w.Header().Set("Preference-Applied", preference)
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header()["Content-Type"] = nil
	}
	w.WriteHeader(response.Status)
	if len(response.Body) != 0 {
		_, _ = w.Write(response.Body)
	}
}
