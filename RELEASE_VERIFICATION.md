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

`make check` passed on the build host, including `go test -race -count=1 ./...`.
The race tests required CGO and a host C compiler. `go env CGO_ENABLED CC`
reported `1` and `clang` (Apple clang 21.0.0, `clang-2100.5.3.3`).

`sh scripts/test-cross-build.sh` verified target and CGO metadata, found the
version string bytes in all five binaries, and checked the notices bundle.
On the build host, it asserted the exact `--version` output only for
`darwin/arm64`. Separate manual `--version` checks on local arm64 OrbStack
returned `specmoor version 1.13.0` for both `linux/arm64` running natively and
`linux/amd64` running under translation.

## Native smoke tests

All runs used Go 1.27.0 with `CGO_ENABLED=0`.

| Native host | Watcher | SQLite WAL |
| --- | --- | --- |
| macOS 27.3 (26C62), arm64 | Pass (0.50s) | Pass (0.02s) |
| Ubuntu 24.04, amd64 | Pass (0.46s) | Pass (0.02s) |
| Linux 7.2.12 (OrbStack, Alpine user space), arm64 (supplementary) | Pass (0.48s) | Pass (0.02s) |
| Windows Server 2025, amd64 | Pass (0.44s) | Pass (0.12s) |

The Ubuntu and Windows results came from the `ubuntu-24.04` and `windows-2025`
jobs at commit `646fa59`. [GitHub Actions run](https://github.com/czen0002/spec-moor/actions/runs/51006013272)
· [Ubuntu job](https://github.com/czen0002/spec-moor/actions/runs/51006013272/job/157470295788)
· [Windows job](https://github.com/czen0002/spec-moor/actions/runs/51006013272/job/157470296529)

The macOS run used `make native-smoke`. The Linux arm64 run used test executables
built on macOS with `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c` for
`./internal/application` and `./internal/persistence`. Both executables ran
natively on the arm64 Linux kernel against a local tmpfs, with
`-test.count=1 -test.v` and a filter selecting the named smoke test.

The macOS and Linux runs used `TestStartTracksFixtureTargetAfterItsDirectoryIsReplaced`
for the watcher check. The Windows run used
`TestStartReloadsAfterReconciliationRejectsChangedFixture`, which exercises
replacement of watched files without requiring permission to create symlinks.
All runs used `TestHistoryPrunesBeforeReadinessAndOnCommit` for the WAL check.
