# SpecMoor release verification

## 1.24.1 (2026-12-29)

**Hold for native Windows verification.** The candidate is
`28b50b3ec38f604ef3b2485946c6778098728775`, including the review fixes
in `9130c84` and `3522d50`. The builds below are local release candidates.
No tag or release was published.

### Candidate checks

A clean, detached Git checkout on macOS 27.3.1 (26C91), arm64, used Go 1.27.0.
The race suite used `CGO_ENABLED=1` and Apple clang 21.0.0 (clang-2100.5.3.3).
All commands in this table exited 0. The Git range check ran in the original checkout.

| Command | Result |
| --- | --- |
| `make check` | Passed `CGO_ENABLED=0 go test -count=1 ./...`, `CGO_ENABLED=0 go build ./...`, `go test -race -count=1 ./...` and `verify-nocgo-files`. |
| `go vet ./...` | No findings. |
| `sh scripts/test-verify-nocgo-files.sh` | Rejected failed listings and disallowed CGO sources in both audit modes. |
| `make cross-build` | All five targets passed the build, metadata and module checks. Notices bundled. |
| `sh scripts/test-cross-build.sh` | The injected listing failure exited 17 as expected. The real rebuild produced five byte-identical binaries. |
| `make native-smoke` | Both macOS tests ran and passed. |
| `git diff --check 1eb78c816d9fd4e90e666a75a3b0c3eea8c68935..28b50b3ec38f604ef3b2485946c6778098728775` | No whitespace errors. |

The [Flight Booking examples](README.md#try-the-flight-booking-service) ran
in a disposable checkout. Both source build and install reported 1.24.1.
HTTP requests returned 200, 200 and 400 with the API key masked in history.
Offline discovery, strict checks, generation, disabled Rule preview, explicit
activation, Fixture creation and Git and file comparisons passed.

### Binaries and notices

For each target, the audit checked production and test graphs with CGO off
and again with CGO on to detect optional non-standard CGO sources.
`go version -m` confirmed Go 1.27.0, the target and `CGO_ENABLED=0`.
The linked `main.version` string was `1.24.1` in every binary. Each successful
`--version` run printed exactly `specmoor version 1.24.1`.

| Target | Build / audit | Execution | SHA-256 |
| --- | --- | --- | --- |
| darwin/arm64 | Pass / pass | Native pass | `efdab0f530fc91c0ce3dd0c5703d64eeab08c1a3fb8e0da99f65410e5941642a` |
| darwin/amd64 | Pass / pass | Cross-compiled only | `1e0127f14902d58caa9b21bca3b7a791aa2bff09b4114a1c744329f6fc6098d5` |
| linux/amd64 | Pass / pass | Version passed under translation on arm64 | `4f53763c9338c8673b4b50ae05063eab4618345ccd9cc6070a516c21fc8b385b` |
| linux/arm64 | Pass / pass | Native pass | `11601c9a9cd3ef19c341bfda31734f4073f3ef1eed990184b205130b347a847c` |
| windows/amd64 | Pass / pass | Cross-compiled only | `ac03f293c44a20c2941c495ee611c18b70530f1c7d0a99b49b5263694c05d413` |

The arm64 Mac rejected the Intel executable before launch (`bad CPU type`,
shell exit 127). Native amd64 execution remains unverified on all three OSes.

The MIT `LICENSE` and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
matched the checkout. The union of the binaries' dependencies matched all 41
module versions in `licenses/modules.txt` and [the manifest](scripts/release-notices.txt).
All 73 files under `licenses/` were accounted for. The texts matched their
sources, including oasdiff's Apache-2.0 license, embedded third-party notices,
Go's license and patents, vendored texts and [Go source notices](scripts/go-release-notices.txt).
Distribute both top-level files and the complete directory with each binary.

### Native watcher and SQLite WAL

Both local hosts used the candidate above, Go 1.27.0 and `CGO_ENABLED=0`.
Linux ran [`sh scripts/native-smoke.sh`](scripts/native-smoke.sh) from a Git
archive of that commit in an unprivileged OrbStack container. The Go tools
were built from the installed Go 1.27.0 sources for native Linux arm64 execution.

| Host | Watcher | WAL | Local log |
| --- | --- | --- | --- |
| macOS 27.3.1 arm64 | Pass (0.48 s) | Pass (0.02 s) | `native-smoke.log` |
| Linux 7.3.7-orbstack arm64, Alpine 3.23.3 | Pass (0.48 s) | Pass (0.03 s) | `linux-native-smoke.log` |
| Windows amd64 | Pending | Pending | No matching runner or log |

Both logs show `TestStartTracksFixtureTargetAfterItsDirectoryIsReplaced`
and `TestHistoryPrunesBeforeReadinessAndOnCommit` running and passing.
Windows uses `TestStartReloadsAfterReconciliationRejectsChangedFixture`
and the same WAL test.

### Rule and Fixture creation

These checks ran separately from the smoke script on macOS and Linux.
Both commands exited 0 on each host.

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^TestPublishCreateOnly' ./internal/inputs
CGO_ENABLED=0 go test -count=1 -v -run '^TestScaffold' ./internal/application ./cmd/specmoor/commands
```

On disposable Flight Booking copies, both native release binaries ran
`rules init getStatus --with-fixture --format json` successfully (exit 0).
The JSON listed `fixtures/get-status-200.json` before `rules/get-status-200.yaml`.
The Fixture contained `"ready"` and the Rule had `enabled: false`. Retrying
exited 2 and left both files byte-for-byte unchanged.

- **Linux, supported filesystem.** UID 10001 used a Linux tmpfs with
  `O_TMPFILE`, exclusive hard links and `/proc/self/fd` available.
  `TestPublishCreateOnlyAnonymousStage` and `TestPublishCreateOnlyPromotionSource`
  ran and passed for both destinations. Checks covered complete bytes, no
  visible anonymous stage, preservation of competing entries, exclusive
  creation and safe failure reports. The CLI left no named stages.
  Only the APFS-specific `TestScaffoldMacOS` skipped.
- **Linux, shared mount.** On writable OrbStack virtiofs the same creation
  command exited 2 at staging with a relative Fixture path and
  `operation not supported`. Stdout was empty. Existing files were unchanged
  and no new destination or stage appeared.
- **macOS.** Same-volume APFS clones had distinct identities and identical
  initial bytes. Editing a destination left the private copy intact.
  Each retained `0600` copy under `.local/` produced a relative stderr notice
  without changing JSON stdout. A `.local` symlink was rejected with exit 2.
  Non-APFS, cross-volume and inaccessible-volume cases used simulated
  filesystem metadata. No physical second volume was tested.
- **Windows.** Handle-based publication and scaffolding are pending.
  No Windows tests ran, so there are no observed Windows skips to report.

### Evidence and next steps

The local archive is `dist/evidence/1.24.1/28b50b3-20261229T114115Z/`.
It holds the five [release binaries](README.md#release), notices, `SHA256SUMS`,
`commands.log`, `release-build.log`, `artifacts.log`, both smoke logs,
`mac-publication.log`, `linux-tests.log`, CLI logs and `readme.log`.
From that directory, `shasum -a 256 -c SHA256SUMS` verified all five files.

At verification time GitHub's `main` was 34 commits behind at `18e9caa`.
The candidate was unavailable there and no matching CI run was found.
Neither [workflow trigger path](.github/workflows/release-smoke.yml) changed.
With separate push and dispatch approvals, push a testing branch and
verify that its head matches the candidate before dispatching the workflow.
Check all three job results and logs against its head SHA. Alternatively,
run `sh scripts/native-smoke.sh` in Git Bash on a native Windows checkout
of the candidate. Run the publication commands separately on Windows,
record any skips and check the Windows binary's version. Reverify affected
checks if the proposed release commit or artifacts change.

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
