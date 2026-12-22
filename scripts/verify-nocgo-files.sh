#!/bin/sh
set -eu

packages=$(CGO_ENABLED=0 go list -test -deps -f '{{if .CgoFiles}}{{.ImportPath}}{{end}}' ./...)
if [ -n "$packages" ]; then
    printf '%s\n' "$packages" >&2
    exit 1
fi

packages=$(CGO_ENABLED=1 go list -test -deps -f '{{if not .Standard}}{{if .CgoFiles}}{{.ImportPath}}{{end}}{{end}}' ./...)
if [ -n "$packages" ]; then
    printf '%s\n' "$packages" >&2
    exit 1
fi
