package application

import (
	"errors"
	"slices"

	"github.com/czen/specmoor/internal/generator"
)

// GenerationOptions selects a response from an Operation. A zero Status
// selects automatically. A non-nil Seed overrides the configured seed.
type GenerationOptions struct {
	Anchor string
	Source string
	Status int
	Seed   *int64
}

// Generated contains the selected response and safe generation warnings.
type Generated struct {
	OperationAnchor string
	Source          string
	ContentType     string
	Status          int
	Seed            *int64
	Body            []byte
	Warnings        []string
}

// GenerationFailure indicates that generation completed without a valid response.
type GenerationFailure = generator.GenerationFailure

// Generate produces one strictly validated response from the selected
// Contract or Service settings without loading Rules or Fixtures.
func Generate(in Input, opt GenerationOptions) (Generated, error) {
	compiled, err := openContract(in)
	if err != nil {
		return Generated{}, err
	}
	defer compiled.Close()
	return compiled.generate(opt)
}

func (c *compiledContract) generate(opt GenerationOptions) (Generated, error) {
	op, ok := c.Contract.ResolveOperation(opt.Anchor)
	if !ok {
		return Generated{}, errors.New("unknown Operation anchor")
	}
	g := c.generator
	if opt.Seed != nil {
		g = g.WithSeed(*opt.Seed)
	}
	response, warnings, err := g.Generate(&op, opt.Status, opt.Source)
	result := Generated{Warnings: slices.Concat(c.Warnings, warnings)}
	if err != nil {
		return result, err
	}
	result.OperationAnchor = op.Anchor()
	result.Source = string(response.Source)
	result.ContentType = response.Headers.Get("Content-Type")
	result.Status = response.Status
	result.Body = response.Body
	if response.Source == generator.SchemaResponse {
		seed := g.Seed()
		result.Seed = &seed
	}
	return result, nil
}
