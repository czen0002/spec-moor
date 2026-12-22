#!/bin/sh
set -eu
export LC_ALL=C GOWORK=off GOFLAGS='-buildvcs=false -mod=readonly'

version=$(cat VERSION)
case "$version" in
    ''|*[!0-9A-Za-z.+-]*) printf 'Invalid release version in VERSION\n' >&2; exit 1 ;;
esac

mkdir -p dist
stage=$(mktemp -d dist/.release.XXXXXX)
trap 'rm -rf "$stage"' EXIT
log=dist/release-build.log
: > "$log"

record() {
    printf '%s\n' "$*" | tee -a "$log"
}

check() {
    step=$1
    shift
    if "$@" > "$stage/check.log" 2>&1; then
        record "target=$target $step PASS"
    else
        status=$?
        tee -a "$log" < "$stage/check.log" >&2
        record "target=$target $step FAIL (exit $status)"
        exit "$status"
    fi
}

list_modules() {
    go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/specmoor >> "$stage/module-list"
}

toolchain=$(go version)
host_os=$(go env GOHOSTOS)
host_arch=$(go env GOHOSTARCH)
record "SpecMoor=$version"
record "$toolchain"
record "host=$host_os/$host_arch"
record "audit: go list -test -deps ./... with CGO_ENABLED=0 and 1"
record "build: CGO_ENABLED=0 go build -trimpath -ldflags '-X main.version=$version' ./cmd/specmoor"

for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64; do
    GOOS=${target%/*}
    GOARCH=${target#*/}
    export GOOS GOARCH CGO_ENABLED=0
    artifact=specmoor-$GOOS-$GOARCH
    if [ "$GOOS" = windows ]; then artifact=$artifact.exe; fi

    check verify-nocgo-files sh scripts/verify-nocgo-files.sh
    check build go build -trimpath -ldflags "-X main.version=$version" -o "$stage/$artifact" ./cmd/specmoor
    check build-info go version -m "$stage/$artifact"
    cat "$stage/check.log" >> "$log"
    check module-list list_modules
done

target=all
check licenses sh scripts/bundle-release-notices.sh "$stage"
mv "$stage"/specmoor-* "$stage/LICENSE" "$stage/THIRD_PARTY_NOTICES.md" dist/
# This directory contains only generated release notices. Replace the previous inventory.
rm -rf dist/licenses
mv "$stage/licenses" dist/
record 'Release binaries and license materials ready in dist/'
