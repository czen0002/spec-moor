package application

import (
	"errors"
	"fmt"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/specdiff"
)

// Diagnostic returns an operational message without raw Contract parser errors.
func Diagnostic(err error) string {
	var loadError *contract.LoadError
	if !errors.As(err, &loadError) {
		return err.Error()
	}
	message := fmt.Sprintf("could not load Contract %q", loadError.Path)
	if len(loadError.MissingPaths) > 0 {
		message += " (missing Contract source)"
	}
	var baselineError *specdiff.BaselineError
	if errors.As(err, &baselineError) {
		return baselineError.Context + ": " + message
	}
	return message
}
