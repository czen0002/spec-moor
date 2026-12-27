// Package libopenapi loads Contracts using the pinned OpenAPI adapter.
package libopenapi

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/contract"
	parser "github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type Loader struct{}

var _ contract.Loader = Loader{}

var supportedVersion = regexp.MustCompile(`^3\.[01]\.[0-9]+$`)

func (l Loader) Load(path string) (*contract.Contract, error) {
	return l.load(path, readSource, nil)
}

// LoadFrom loads a Contract using the supplied reader for every source path.
func (l Loader) LoadFrom(path string, readFile func(string) ([]byte, error)) (*contract.Contract, error) {
	return l.load(path, func(path string) ([]byte, fs.FileInfo, error) {
		data, err := readFile(path)
		return data, capturedSourceInfo{name: filepath.Base(path), size: int64(len(data))}, err
	}, nil)
}

type compileDocument func(parser.Document, *v3.Document, *sourceReader)

func (Loader) load(path string, readFile sourceReadFunc, compile compileDocument) (*contract.Contract, error) {
	root, err := filepath.Abs(path)
	if err != nil {
		return nil, &contract.LoadError{Path: path, Err: err}
	}
	reads := make(map[string]sourceRead)
	targets := make(map[string]referenceTargets)
	for {
		sources := newSourceReader(root, readFile, reads, targets)
		c, err := load(root, sources, compile)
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

func load(root string, sources *sourceReader, compile compileDocument) (*contract.Contract, error) {
	rootFile, err := sources.read(root)
	if err != nil {
		sources.readErrors[root] = err
		return nil, err
	}
	sources.files[root] = rootFile
	config := datamodel.NewDocumentConfiguration()
	config.SpecFilePath = indexPath(root)
	config.BasePath = indexLocation(sources.base)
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
	retained := false
	defer func() {
		if !retained {
			releaseDocument(doc)
		}
	}()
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
		rootIndex := rolodex.GetRootIndex()
		// A reference mapped while indexing an external file can point to the root
		// before its index exists. The schema compiler needs that index to use the capture.
		for _, external := range rolodex.GetIndexes() {
			for _, ref := range external.GetMappedReferences() {
				if ref.Index == nil && ref.RemoteLocation == rootIndex.GetSpecAbsolutePath() {
					ref.Index = rootIndex
				}
			}
		}
		if refErr := rootFile.resolvePointerReferences(context.Background(), rootIndex); refErr != nil {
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
	var declaredPaths []string
	if model.Model.Paths != nil {
		for path, item := range model.Model.Paths.PathItems.FromOldest() {
			declaredPaths = append(declaredPaths, path)
			for method, op := range item.GetOperations().FromOldest() {
				definition := contract.OperationDefinition{
					ID: op.OperationId, Method: method, Path: path, Security: operationSecurity(&model.Model, op),
					Responses: responseDeclarations(op.Responses),
				}
				if op.RequestBody != nil {
					definition.RequestMediaTypes = slices.Collect(op.RequestBody.Content.KeysFromOldest())
				}
				definitions = append(definitions, definition)
			}
		}
	}
	var schemes []contract.SecurityScheme
	if components := model.Model.Components; components != nil && components.SecuritySchemes != nil {
		for _, scheme := range components.SecuritySchemes.FromOldest() {
			if scheme != nil {
				schemes = append(schemes, securityScheme(scheme))
			}
		}
	}
	var title string
	if model.Model.Info != nil {
		title = model.Model.Info.Title
	}
	c, err := contract.NewWithMetadata(sources.bundle(root), definitions, declaredPaths, schemes, title)
	if err == nil && compile != nil {
		compile(doc, &model.Model, sources)
		retained = true
	}
	return c, err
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

func operationSecurity(model *v3.Document, op *v3.Operation) [][]contract.SecurityScheme {
	requirements := op.Security
	if requirements == nil {
		requirements = model.Security
	}
	var alternatives [][]contract.SecurityScheme
	for _, requirement := range requirements {
		alternatives = append(alternatives, securityAlternative(model, requirement))
	}
	return alternatives
}

func securityAlternative(model *v3.Document, requirement *base.SecurityRequirement) []contract.SecurityScheme {
	var schemes []contract.SecurityScheme
	for name := range requirement.Requirements.FromOldest() {
		var scheme contract.SecurityScheme
		if model.Components != nil && model.Components.SecuritySchemes != nil {
			if defined := model.Components.SecuritySchemes.GetOrZero(name); defined != nil {
				scheme = securityScheme(defined)
			}
		}
		schemes = append(schemes, scheme)
	}
	return schemes
}

func securityScheme(scheme *v3.SecurityScheme) contract.SecurityScheme {
	return contract.SecurityScheme{Type: scheme.Type, Scheme: scheme.Scheme, In: scheme.In, Name: scheme.Name}
}
