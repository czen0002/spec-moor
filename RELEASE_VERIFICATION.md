# SpecMoor release verification

## 1.15.0 · 2026-12-25

All five zero-CGO builds and dependency audits passed at commit
[`249ba2b`](https://github.com/czen0002/spec-moor/commit/249ba2bc38c547a1d8edf0c8dacd3bda1cf040cf).
The native watcher and SQLite WAL tests passed on macOS arm64, Linux amd64
and Windows amd64.

The host ran macOS 27.3.1 (26C91), `darwin/arm64`, with Go 1.27.0.
`make check` passed, including the zero-CGO tests and build, the CLI
subprocess tests, the dependency audit and the native race suite. The race
run used `CGO_ENABLED=1` and Apple clang 21.0.0 (`clang-2100.5.3.3`).
`go vet ./...` and `sh scripts/test-verify-nocgo-files.sh` also passed.

### Release builds

`sh scripts/test-cross-build.sh` ran `make cross-build` in a clean export of
`249ba2b` and again in the working copy. All five binaries in `dist/` matched
the corresponding exported builds byte for byte. The audit inspected production
and test dependencies with CGO disabled and enabled for each target. The script checked binary
metadata and the version string for all five targets, then verified the
exact output `specmoor version 1.15.0` on macOS arm64.

| Target | Binary | Zero-CGO build | Dependency audit |
| --- | --- | --- | --- |
| darwin/arm64 | `specmoor-darwin-arm64` | Pass | Pass |
| darwin/amd64 | `specmoor-darwin-amd64` | Pass | Pass |
| linux/amd64 | `specmoor-linux-amd64` | Pass | Pass |
| linux/arm64 | `specmoor-linux-arm64` | Pass | Pass |
| windows/amd64 | `specmoor-windows-amd64.exe` | Pass | Pass |

The release bundle passed the [license and notice checks](THIRD_PARTY_NOTICES.md)
for the MIT license, Go and 41 dependency modules. The local archive under
`dist/evidence/1.15.0/` includes the build log and SHA-256 checksums. From
the repository root, `shasum -a 256 -c dist/evidence/1.15.0/SHA256SUMS`
verified all five binaries.

### Native smoke tests for 1.15.0

| Host | Watcher | SQLite WAL |
| --- | --- | --- |
| macOS 27.3.1 arm64 (local) | Pass (0.50s) | Pass (0.02s) |
| [macOS 15 arm64](https://github.com/czen0002/spec-moor/actions/runs/51723990019/job/159903397897) | Pass (0.49s) | Pass (0.04s) |
| [Ubuntu 24.04 amd64](https://github.com/czen0002/spec-moor/actions/runs/51723990019/job/159897146672) | Pass (0.50s) | Pass (0.05s) |
| [Windows Server 2025 amd64](https://github.com/czen0002/spec-moor/actions/runs/51723990019/job/159897146856) | Pass (0.67s) | Pass (0.36s) |

The local `make native-smoke` run and [GitHub Actions run 51723990019](https://github.com/czen0002/spec-moor/actions/runs/51723990019)
used the [same script](scripts/native-smoke.sh) with Go 1.27.0 and
`CGO_ENABLED=0`. macOS and Linux exercised Fixture directory replacement.
Windows exercised reload after a rejected Fixture edit. All hosts checked
WAL reader isolation and history pruning before readiness and after commit.

All three GitHub Actions jobs passed. The first macOS job could not acquire
a runner. Retrying that job on the same commit succeeded. The downloaded
logs are in `dist/evidence/1.15.0/completed-jobs/` on the build host.

## 1.14.0

All five builds and dependency audits passed. The macOS arm64 watcher and
SQLite WAL checks also passed. See the [ticket 15 record](DEVLOG.md#1140-2026-12-22).

## 1.13.0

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

### 1.13.0 native smoke tests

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
