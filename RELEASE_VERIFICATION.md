# SpecMoor 1.13.0 release verification

The build host was macOS 27.3 (26C62), `darwin/arm64`, with Go 1.27.0.
`make cross-build` built the following binaries with CGO disabled. The dependency
audit used `go list -test -deps ./...` with CGO disabled and enabled for each
tuple, covering both production and test imports.

| Target | Binary | Zero-CGO build | Dependency audit |
| --- | --- | --- | --- |
| darwin/arm64 | `specmoor-darwin-arm64` | Pass | Pass |
| darwin/amd64 | `specmoor-darwin-amd64` | Pass | Pass |
| linux/amd64 | `specmoor-linux-amd64` | Pass | Pass |
| linux/arm64 | `specmoor-linux-arm64` | Pass | Pass |
| windows/amd64 | `specmoor-windows-amd64.exe` | Pass | Pass |

`make check` passed on the build host, including native Go race tests.
`sh scripts/test-cross-build.sh` verified target and CGO metadata, checked the
embedded version in all five binaries and the native binary's `--version`, and
checked the notices bundle.

## Native smoke tests

| Native host | Watcher | SQLite WAL |
| --- | --- | --- |
| macOS 27.3 (26C62), arm64 | Pass (0.49s) | Pass (0.04s) |
| Linux amd64 | Pending | Pending |
| Linux 7.2.12 (OrbStack, Alpine user space), arm64 (supplementary) | Pass (0.48s) | Pass (0.02s) |
| Windows amd64 | Pending | Pending |

The macOS run used `make native-smoke`. The Linux arm64 run used Go 1.27.0 test
executables built on macOS with `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c`
for `./internal/application` and `./internal/persistence`. Both ran natively on the
arm64 Linux kernel against a local tmpfs, with `-test.count=1 -test.v` and a filter
selecting the named smoke test.

Both hosts ran `TestStartTracksFixtureTargetAfterItsDirectoryIsReplaced` and
`TestHistoryPrunesBeforeReadinessAndOnCommit`. On Windows the workflow uses
`TestStartReloadsAfterReconciliationRejectsChangedFixture`, which exercises
replacement of watched files without requiring permission to create symlinks.
