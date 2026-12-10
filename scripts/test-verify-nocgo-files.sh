#!/bin/sh
set -eu

tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT
export PATH="$tmp_dir:$PATH"

cat > "$tmp_dir/go" <<'GO'
#!/bin/sh
if [ "$1" != list ] || [ "$2" != -test ] || [ "$3" != -deps ]; then
    exit 2
fi

case "$CGO_ENABLED:$AUDIT_SCENARIO" in
    0:zero-cgo-error|1:cgo-enabled-error) exit 17 ;;
    0:zero-cgo-package|1:cgo-enabled-package) echo example.com/cgo ;;
esac
GO
chmod +x "$tmp_dir/go"

AUDIT_SCENARIO=clean make verify-nocgo-files
for scenario in zero-cgo-error cgo-enabled-error zero-cgo-package cgo-enabled-package; do
    if AUDIT_SCENARIO=$scenario make verify-nocgo-files > "$tmp_dir/output" 2>&1; then
        printf 'verify-nocgo-files accepted %s\n' "$scenario" >&2
        exit 1
    fi
done
