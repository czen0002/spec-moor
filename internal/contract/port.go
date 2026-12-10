package contract

import "fmt"

// Loader loads a read-only Contract from a local file.
type Loader interface {
	Load(path string) (*Contract, error)
}

// LoadError identifies the Contract and any attempted files that were missing.
type LoadError struct {
	Path         string
	MissingPaths []string
	Err          error
}

func (e *LoadError) Error() string { return fmt.Sprintf("load Contract %q: %v", e.Path, e.Err) }

func (e *LoadError) Unwrap() error { return e.Err }
