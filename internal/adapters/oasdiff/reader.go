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
	windowsCapture := windowsDrive(filepath.ToSlash(root)) != ""
	loader := openapi3.NewLoader()
	loader.ReadFromURIFunc = func(_ *openapi3.Loader, location *url.URL) ([]byte, error) {
		resolved := *location
		// net/url parses a drive letter as a scheme. Restore the path before kin-openapi
		// records the file origin and uses it to resolve relative references.
		drivePath := ""
		if windowsCapture && resolved.Scheme != "" {
			if candidate := resolved.Scheme + ":" + resolved.Path; windowsDrive(candidate) != "" {
				drivePath = candidate
				resolved.Scheme = ""
			}
		}
		if !contract.IsLocalReferenceURI(&resolved) {
			return nil, errNonLocalReference
		}
		if drivePath != "" {
			resolved.Path = drivePath
		}
		drive := windowsDrive(resolved.Path)
		if drive != "" && !windowsCapture {
			return nil, errNonLocalReference
		}
		file := filepath.Clean(filepath.FromSlash(resolved.Path))
		data, ok := bundle.ResolvedBytes(file)
		if !ok && drive != "" {
			// URL parsing lowercases schemes, but a captured drive can use either case.
			alternate := strings.ToUpper(drive)
			if alternate == drive {
				alternate = strings.ToLower(drive)
			}
			file = alternate + file[2:]
			data, ok = bundle.ResolvedBytes(file)
		}
		if !ok {
			return nil, fmt.Errorf("Contract source %q is missing from the capture", file)
		}
		if drive != "" {
			resolved.Path = filepath.ToSlash(file)
		}
		// Escape colons so the checker preserves the whole origin as a file path.
		resolved.RawPath = strings.ReplaceAll(resolved.EscapedPath(), ":", "%3A")
		*location = resolved
		return data, nil
	}
	loader.JoinFunc = func(base, ref *url.URL) *url.URL {
		if base == nil || !contract.IsLocalReferenceURI(ref) || windowsDrive(ref.Path) != "" {
			return ref
		}
		resolved := *ref
		if drive := windowsDrive(base.Path); drive != "" {
			resolved.Path = drive + path.Join(path.Dir(base.Path[2:]), ref.Path)
		} else {
			resolved.Path = path.Join(path.Dir(base.Path), ref.Path)
		}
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
	if err == nil {
		restoreWholeFileSchemaOrigins(info.Spec, bundle)
	}
	return info, err
}

func windowsDrive(path string) string {
	if len(path) >= 3 && path[1:3] == ":/" &&
		strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", rune(path[0])) {
		return path[:2]
	}
	return ""
}
