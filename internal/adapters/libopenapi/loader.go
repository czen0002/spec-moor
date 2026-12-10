// Package libopenapi loads Contracts using the pinned OpenAPI adapter.
package libopenapi

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"

	"github.com/czen/specmoor/internal/contract"
	parser "github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel"
)

type Loader struct{}

var _ contract.Loader = Loader{}

var supportedVersion = regexp.MustCompile(`^3\.[01]\.[0-9]+$`)

func (Loader) Load(path string) (*contract.Contract, error) {
	root, err := filepath.Abs(path)
	if err != nil {
		return nil, &contract.LoadError{Path: path, Err: err}
	}
	sources := newSourceReader(root)
	c, err := load(root, sources)
	if err != nil {
		return nil, &contract.LoadError{Path: root, MissingPaths: sources.missingPaths(), Err: err}
	}
	return c, nil
}

func load(root string, sources *sourceReader) (*contract.Contract, error) {
	data, info, err := readSource(root)
	if err != nil {
		sources.readErrors[root] = err
		return nil, err
	}
	sources.files[root] = &capturedFile{data: data, FileInfo: info, path: root}
	config := datamodel.NewDocumentConfiguration()
	config.SpecFilePath = root
	config.BasePath = sources.base
	config.LocalFS = sources
	config.AllowFileReferences = true
	config.AllowRemoteReferences = false
	config.ResolveNestedRefsWithDocumentContext = true
	config.ExtractRefsSequentially = true
	config.Logger = slog.New(slog.DiscardHandler)

	doc, err := parser.NewDocumentWithConfiguration(data, config)
	if err != nil {
		return nil, err
	}
	defer releaseDocument(doc)
	if !supportedVersion.MatchString(doc.GetVersion()) {
		return nil, fmt.Errorf("unsupported Contract version %q, expected OpenAPI 3.0.x or 3.1.x", doc.GetVersion())
	}
	rootNode := doc.GetSpecInfo().RootNode
	sources.files[root].node = rootNode
	if err := sources.normalizeReferences(root, rootNode); err != nil {
		return nil, err
	}
	model, err := doc.BuildV3Model()
	if readErr := sources.errors(); readErr != nil {
		return nil, readErr
	}
	if err != nil {
		return nil, err
	}

	var definitions []contract.OperationDefinition
	if model.Model.Paths != nil {
		for path, item := range model.Model.Paths.PathItems.FromOldest() {
			for method, op := range item.GetOperations().FromOldest() {
				definitions = append(definitions, contract.OperationDefinition{ID: op.OperationId, Method: method, Path: path})
			}
		}
	}
	return contract.New(sources.bundle(root), definitions)
}

func releaseDocument(doc parser.Document) {
	if rolodex := doc.GetRolodex(); rolodex != nil {
		root := rolodex.GetRootIndex()
		for _, child := range rolodex.GetIndexes() {
			child.Release()
		}
		root.Release()
	}
	doc.Release()
}
