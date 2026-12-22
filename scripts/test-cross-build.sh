#!/bin/sh
set -eu

fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
mkdir "$fixture/bin" "$fixture/scripts"
cp Makefile VERSION "$fixture/"
cp scripts/cross-build.sh scripts/verify-nocgo-files.sh "$fixture/scripts/"
cat > "$fixture/bin/go" <<'GO'
#!/bin/sh
case "$*" in
    "env GOHOSTOS") echo darwin ;;
    "env GOHOSTARCH") echo arm64 ;;
    version) echo "go version fixture darwin/arm64" ;;
    list\ -test\ -deps*) exit 17 ;;
    *) exit 2 ;;
esac
GO
chmod +x "$fixture/bin/go"
if PATH="$fixture/bin:$PATH" make -C "$fixture" cross-build; then
    printf 'cross-build accepted a failed dependency listing
' >&2
    exit 1
fi
grep -Fx 'target=darwin/arm64 verify-nocgo-files FAIL (exit 17)' "$fixture/dist/release-build.log"
test ! -e "$fixture/dist/specmoor-darwin-arm64"

make cross-build
version=$(cat VERSION)
for artifact in specmoor-darwin-arm64 specmoor-darwin-amd64 specmoor-linux-amd64 specmoor-linux-arm64 specmoor-windows-amd64.exe; do
    info=$(go version -m "dist/$artifact")
    tuple=${artifact#specmoor-}
    tuple=${tuple%.exe}
    printf '%s\n' "$info" | grep -F "CGO_ENABLED=0"
    printf '%s\n' "$info" | grep -F "GOOS=${tuple%-*}"
    printf '%s\n' "$info" | grep -F "GOARCH=${tuple#*-}"
    grep -Fx "target=${tuple%-*}/${tuple#*-} verify-nocgo-files PASS" dist/release-build.log
    # shortcut: a coincidental version string can match, run --version on each target when runners are available.
    if ! LC_ALL=C grep -aFq -- "$version" "dist/$artifact"; then
        printf 'Missing version %s in %s\n' "$version" "$artifact" >&2
        exit 1
    fi
done

native=dist/specmoor-$(go env GOHOSTOS)-$(go env GOHOSTARCH)
if [ "$(go env GOHOSTOS)" = windows ]; then native=$native.exe; fi
if [ -f "$native" ]; then
    test "$("$native" --version)" = "specmoor version $version"
fi

cmp LICENSE dist/LICENSE
cmp THIRD_PARTY_NOTICES.md dist/THIRD_PARTY_NOTICES.md
test -s dist/licenses/github.com/oasdiff/oasdiff/LICENSE
test -s dist/licenses/github.com/inconshreveable/mousetrap/LICENSE
test -s dist/licenses/github.com/pb33f/libopenapi-validator/schema_validation/OPENLINT-OPENAPI-LICENSE
test -s dist/licenses/go/LICENSE
test -s dist/licenses/modernc.org/sqlite/LICENSE-3RD-PARTY.md
