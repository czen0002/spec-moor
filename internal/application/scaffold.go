package application

import (
	"bytes"
	"errors"
	"fmt"
	"mime"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/rules"
)

// Created lists paths relative to the Service configuration directory, in
// publication order. Only a Rule creation sets RuleID.
type Created struct {
	RuleID          string
	Paths, Warnings []string
}

// ErrUnrepresentableResponse means that strict generation succeeded but the
// chosen starter format cannot preserve the selected response.
var ErrUnrepresentableResponse = errors.New("cannot represent the generated response")

// ScaffoldRule creates a disabled Rule, optionally paired with a new Fixture.
func ScaffoldRule(in Input, opt GenerationOptions, withFixture bool) (Created, error) {
	return createFiles(in, opt, true, withFixture, openSelectedContract)
}

// GenerateFixture publishes one response without loading any Rules.
func GenerateFixture(in Input, opt GenerationOptions) (Created, error) {
	return createFiles(in, opt, false, true, openSelectedContract)
}

type loadSelectedContract func(*inputs.ServiceDirectory, *inputs.Capture) (*compiledContract, error)

func createFiles(in Input, opt GenerationOptions, withRule, withFixture bool, load loadSelectedContract) (Created, error) {
	if in.ContractPath != "" {
		return Created{}, errors.New("creating Rules and Fixtures requires a Service")
	}
	directory, err := config.SelectServiceDirectory(in.StartDir, in.ConfigDir)
	if err != nil {
		return Created{}, err
	}
	defer directory.Close()
	// Once selected, never repeat discovery or fall back to an ancestor.
	var capture inputs.Capture
	c, err := load(directory, &capture)
	if err != nil {
		return Created{}, err
	}
	defer c.Close()
	if !directory.Current() {
		return Created{}, errors.New("Service directory changed while loading")
	}
	g, err := c.generate(opt)
	result := Created{Warnings: g.Warnings}
	if err != nil {
		return result, err
	}

	id := starterID(g.OperationAnchor, g.Status)
	var files []inputs.NewFile
	var fixture string
	if withFixture {
		if g.Source == string(generator.EmptyResponse) {
			return result, fmt.Errorf("%w: a bodyless response has no Fixture", ErrUnrepresentableResponse)
		}
		fixture = id + fixtureExtension(g.ContentType)
		files = append(files, inputs.NewFile{Directory: "fixtures", Name: fixture, Data: g.Body})
	}
	if withRule {
		file, err := c.starterFile(g, id, fixture, &capture)
		if err != nil {
			return result, err
		}
		files = append(files, file)
	}
	if !capture.Current() {
		return result, errors.New("Service inputs changed before publication")
	}
	retained, err := directory.Publish(files)
	for _, path := range retained {
		result.Warnings = append(result.Warnings, "retained private staging copy "+path)
	}
	if err != nil {
		return result, err
	}
	if withRule {
		result.RuleID = id
	}
	for _, file := range files {
		result.Paths = append(result.Paths, file.Directory+"/"+file.Name)
	}
	return result, nil
}

var (
	acronymBoundary = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
	camelBoundary   = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	stemSeparator   = regexp.MustCompile(`[^a-zA-Z0-9]+`)
)

func starterID(anchor string, status int) string {
	stem := acronymBoundary.ReplaceAllString(anchor, "$1-$2")
	stem = camelBoundary.ReplaceAllString(stem, "$1-$2")
	stem = strings.Trim(stemSeparator.ReplaceAllString(stem, "-"), "-")
	if stem == "" {
		stem = "operation"
	}
	// The status suffix also prevents Windows device names such as CON.
	return strings.ToLower(stem) + "-" + strconv.Itoa(status)
}

func fixtureExtension(contentType string) string {
	media, _, _ := mime.ParseMediaType(contentType)
	switch {
	case media == "application/json" || strings.HasSuffix(media, "+json"):
		return ".json"
	case strings.HasPrefix(media, "text/"):
		return ".txt"
	default:
		return ".bin"
	}
}

func (c *compiledContract) starterFile(g Generated, id, fixture string, capture *inputs.Capture) (inputs.NewFile, error) {
	defs, err := config.LoadRuleInputs(c.Config.Directory, capture)
	if err != nil {
		return inputs.NewFile{}, err
	}
	for _, def := range defs {
		if def.ID == id {
			return inputs.NewFile{}, fmt.Errorf("duplicate Rule ID %q", id)
		}
	}
	if fixture != "" {
		if err := rules.CheckFixtureDestination(c.Config.Directory, fixture, defs); err != nil {
			return inputs.NewFile{}, err
		}
	}

	op, ok := c.Contract.ResolveOperation(g.OperationAnchor)
	if !ok {
		return inputs.NewFile{}, errors.New("unknown Operation anchor")
	}
	def := config.Rule{ID: id, OperationID: op.ID(), Response: config.RuleResponse{Status: g.Status, Fixture: fixture}}
	if def.OperationID == "" {
		def.Method, def.Path = op.Method(), op.Path()
	}
	if g.Source != string(generator.EmptyResponse) {
		def.Response.Headers = map[string]string{"Content-Type": g.ContentType}
		if fixture == "" {
			def.Response.Body, err = starterBody(g)
			if err != nil {
				return inputs.NewFile{}, err
			}
		}
	}
	file := inputs.NewFile{Directory: "rules", Name: id + ".yaml"}
	file.Data, err = config.EncodeStarterRule(def)
	if err != nil {
		return inputs.NewFile{}, err
	}
	if err := c.verifyStarter(file, def, op, g); err != nil {
		return inputs.NewFile{}, err
	}
	return file, nil
}

func starterBody(g Generated) (*config.InlineBody, error) {
	switch fixtureExtension(g.ContentType) {
	case ".json":
		return &config.InlineBody{JSON: g.Body}, nil
	case ".txt":
		if utf8.Valid(g.Body) {
			text := string(g.Body)
			return &config.InlineBody{Text: &text}, nil
		}
	}
	return nil, fmt.Errorf("%w: use a Fixture for binary data", ErrUnrepresentableResponse)
}

// Reparse and render the exact bytes about to be published. YAML decoding
// can round a number even when the resulting response still validates.
func (c *compiledContract) verifyStarter(file inputs.NewFile, def config.Rule, op contract.Operation, g Generated) error {
	decoded, err := config.DecodeRuleFile(file.Name, file.Data)
	if err != nil {
		return err
	}
	if len(decoded) != 1 || decoded[0].ID != def.ID || decoded[0].Enabled || decoded[0].Response.Fixture != def.Response.Fixture {
		return ErrUnrepresentableResponse
	}
	rule, err := rules.CompileStarter(c.Contract, decoded[0], g.Body)
	if err != nil {
		return err
	}
	bound, ok := rule.Operation()
	if !ok || bound != op || rule.Status() != g.Status ||
		rule.MediaType() != g.ContentType || rule.HasBody() != (g.Source != string(generator.EmptyResponse)) {
		return ErrUnrepresentableResponse
	}
	headers, body, err := rule.Render(nil, rule.MediaType())
	if err != nil || !bytes.Equal(body, g.Body) {
		return fmt.Errorf("%w: inline YAML would change the payload, use a Fixture", ErrUnrepresentableResponse)
	}
	violations, err := c.ValidateResponse(&op, rule.Status(), headers, body)
	if err != nil {
		return err
	}
	if len(violations) != 0 {
		return ErrUnrepresentableResponse
	}
	return nil
}
