// Package libopenapi loads Contracts using the pinned OpenAPI adapter.
package libopenapi

import (
	"context"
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
	reads := make(map[string]sourceRead)
	targets := make(map[string]referenceTargets)
	for {
		sources := newSourceReader(root, reads, targets)
		c, err := load(root, sources)
		// A newly discovered target can change how an earlier source is probed.
		// Rebuild its parser state from the same captured input bytes.
		if sources.retry {
			continue
		}
		if err != nil {
			return nil, &contract.LoadError{Path: root, MissingPaths: sources.missingPaths(), Err: err}
		}
		return c, nil
	}
}

func load(root string, sources *sourceReader) (*contract.Contract, error) {
	rootFile, err := sources.read(root)
	if err != nil {
		sources.readErrors[root] = err
		return nil, err
	}
	sources.files[root] = rootFile
	config := datamodel.NewDocumentConfiguration()
	config.SpecFilePath = indexPath(root)
	config.BasePath = sources.base
	config.LocalFS = sources
	config.AllowFileReferences = true
	config.AllowRemoteReferences = false
	config.ResolveNestedRefsWithDocumentContext = true
	config.ExtractRefsSequentially = true
	config.Logger = slog.New(slog.DiscardHandler)

	doc, err := parser.NewDocumentWithConfiguration(rootFile.data, config)
	if err != nil {
		return nil, err
	}
	defer releaseDocument(doc)
	if !supportedVersion.MatchString(doc.GetVersion()) {
		return nil, fmt.Errorf("unsupported Contract version %q, expected OpenAPI 3.0.x or 3.1.x", doc.GetVersion())
	}
	rootNode := doc.GetSpecInfo().RootNode
	sources.anchors = strings.HasPrefix(doc.GetVersion(), "3.1.")
	rootFile.node = rootNode
	if err := sources.prepare(rootFile); err != nil {
		return nil, err
	}
	if err := sources.normalizeReferences(rootFile); err != nil {
		return nil, err
	}
	if sources.retry {
		return nil, nil
	}
	model, err := doc.BuildV3Model()
	if rolodex := doc.GetRolodex(); rolodex != nil && rolodex.GetRootIndex() != nil {
		if refErr := rootFile.resolvePointerReferences(context.Background(), rolodex.GetRootIndex()); refErr != nil {
			sources.readErrors[root] = refErr
		}
	}
	if sources.retry {
		return nil, nil
	}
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
