#!/bin/sh
set -eu
export LC_ALL=C GOWORK=off GOFLAGS='-buildvcs=false -mod=readonly' CGO_ENABLED=0
GOOS=$(go env GOHOSTOS)
GOARCH=$(go env GOHOSTARCH)
export GOOS GOARCH

watcher=TestStartTracksFixtureTargetAfterItsDirectoryIsReplaced
if [ "$GOOS" = windows ]; then
    # The replacement test below also exercises fsnotify without symlink privileges.
    watcher=TestStartReloadsAfterReconciliationRejectsChangedFixture
fi
wal=TestHistoryPrunesBeforeReadinessAndOnCommit
filter="^($watcher|$wal)\$"

mkdir -p dist
log=dist/native-smoke.log
toolchain=$(go version)
{
    printf 'SpecMoor=%s\n%s\nhost=%s/%s target=%s/%s CGO_ENABLED=%s\n' "$(cat VERSION)" "$toolchain" "$GOOS" "$GOARCH" "$GOOS" "$GOARCH" "$CGO_ENABLED"
    printf "go test -count=1 -v -run '%s' ./internal/application ./internal/persistence\n" "$filter"
} > "$log"
if go test -count=1 -v -run "$filter" ./internal/application ./internal/persistence >> "$log" 2>&1 &&
    grep -q "^--- PASS: $watcher " "$log" &&
    grep -q "^--- PASS: $wal " "$log"; then
    printf 'Native watcher and WAL smoke tests PASS\n' >> "$log"
    cat "$log"
else
    printf 'Native watcher and WAL smoke tests FAIL\n' >> "$log"
    cat "$log" >&2
    exit 1
fi
