// Package libopenapi loads Contracts using the pinned OpenAPI adapter.
package libopenapi

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"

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
	config.SpecFilePath = indexPath(root)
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
	sources.anchors = strings.HasPrefix(doc.GetVersion(), "3.1.")
	rootFile := sources.files[root]
	rootFile.node = rootNode
	if err := sources.prepare(rootFile); err != nil {
		return nil, err
	}
	if err := sources.normalizeReferences(root, rootNode); err != nil {
		return nil, err
	}
	model, err := doc.BuildV3Model()
	sources.restoreLiteralKeys()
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
		// Indexes borrow the Rolodex, and the root index borrows the document's SpecInfo.
		for _, child := range rolodex.GetIndexes() {
			child.SetRolodex(nil)
			child.Release()
		}
		if root := rolodex.GetRootIndex(); root != nil {
			root.SetRolodex(nil)
			root.GetConfig().SpecInfo = nil
			root.Release()
		}
		rolodex.Release()
	}
	doc.Release()
}
