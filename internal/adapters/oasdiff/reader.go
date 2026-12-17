package oasdiff

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"github.com/czen/specmoor/internal/contract"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oasdiff/oasdiff/load"
)

var errNonLocalReference = errors.New("non-local Contract reference")

func loadBundle(bundle contract.SourceBundle) (*load.SpecInfo, error) {
	root := bundle.Root()
	loader := openapi3.NewLoader()
	loader.ReadFromURIFunc = func(_ *openapi3.Loader, location *url.URL) ([]byte, error) {
		if !localReference(location) {
			return nil, errNonLocalReference
		}
		file := filepath.Clean(filepath.FromSlash(location.Path))
		if data, ok := bundle.ResolvedBytes(file); ok {
			return data, nil
		}
		return nil, fmt.Errorf("Contract source %q is missing from the capture", file)
	}
	loader.JoinFunc = func(base, ref *url.URL) *url.URL {
		if base == nil || !localReference(ref) {
			return ref
		}
		resolved := *ref
		resolved.Path = path.Join(path.Dir(base.Path), ref.Path)
		resolved.RawPath = ""
		return &resolved
	}
	info, err := load.NewSpecInfo(loader, load.NewFileSource(root))
	// The parser wraps reference errors with the authored URI, which may contain credentials.
	if errors.Is(err, errNonLocalReference) {
		return nil, errNonLocalReference
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return nil, errors.New("invalid Contract reference URI")
	}
	return info, err
}

func localReference(location *url.URL) bool {
	return location.Scheme == "" && location.Host == "" && location.User == nil &&
		location.Opaque == "" && !location.ForceQuery && location.RawQuery == "" &&
		!strings.ContainsRune(location.Path, '\x00') && !strings.HasPrefix(location.Path, "\\") &&
		!strings.HasPrefix(strings.ReplaceAll(location.Path, "\\", "/"), "//")
}
