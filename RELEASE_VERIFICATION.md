# SpecMoor release verification

## 1.24.1 (2026-12-29)

**The [release smoke tests on main](#release-smoke-tests-on-main-2026-12-30)
passed on macOS, Linux and Windows at `9a6141e`.** All five binaries match
the [integrated candidate](#integrated-candidate-2026-12-30) at `7b4e7bc`
and the [Windows fix](#windows-fix-follow-up-2026-12-30) at `561ee37`.
Both Windows regressions passed 50 times each on the fix commit.
No tag or release was published.

The original candidate was
`28b50b3ec38f604ef3b2485946c6778098728775`, including the review fixes
in `9130c84` and `3522d50`. **Do not distribute those binaries.**
They failed a [Windows publication test](#windows-publication-failure).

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
| windows/amd64 | Pass / pass | Native version and CLI pass, publication test failed | `ac03f293c44a20c2941c495ee611c18b70530f1c7d0a99b49b5263694c05d413` |

The arm64 Mac rejected the Intel executable before launch (`bad CPU type`,
shell exit 127). The Linux amd64 smoke job ran Go tests only. The Windows
runner rebuilt the executable from the pinned candidate and verified that
its SHA-256 matched the archived binary.

The MIT `LICENSE` and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
matched the checkout. The union of the binaries' dependencies matched all 41
module versions in `licenses/modules.txt` and [the manifest](scripts/release-notices.txt).
All 73 files under `licenses/` were accounted for. The texts matched their
sources, including oasdiff's Apache-2.0 license, embedded third-party notices,
Go's license and patents, vendored texts and [Go source notices](scripts/go-release-notices.txt).
Distribute both top-level files and the complete directory with each binary.

### Native watcher and SQLite WAL

The local checks and [Release smoke tests run 52515354076](https://github.com/czen0002/spec-moor/actions/runs/52515354076)
used the candidate above, Go 1.27.0 and `CGO_ENABLED=0`. The run's head SHA
matched the candidate on `verify/1.24.1-28b50b3`. All three jobs passed.
Each downloaded log confirmed both named tests ran and passed.

Local Linux ran [`sh scripts/native-smoke.sh`](scripts/native-smoke.sh) from a Git
archive of that commit in an unprivileged OrbStack container. The Go tools
were built from the installed Go 1.27.0 sources for native Linux arm64 execution.

| Host | Watcher | WAL | Local log |
| --- | --- | --- | --- |
| macOS 27.3.1 arm64 | Pass (0.48 s) | Pass (0.02 s) | `native-smoke.log` |
| Linux 7.3.7-orbstack arm64, Alpine 3.23.3 | Pass (0.48 s) | Pass (0.03 s) | `linux-native-smoke.log` |
| [macOS 15 arm64](https://github.com/czen0002/spec-moor/actions/runs/52515354076/job/162471077908) | Pass (0.49 s) | Pass (0.04 s) | `smoke/native-smoke-macos-15/native-smoke.log` |
| [Ubuntu 24.04 amd64](https://github.com/czen0002/spec-moor/actions/runs/52515354076/job/162471077699) | Pass (0.47 s) | Pass (0.02 s) | `smoke/native-smoke-ubuntu-24.04/native-smoke.log` |
| [Windows Server 2025 amd64](https://github.com/czen0002/spec-moor/actions/runs/52515354076/job/162471078032) | Pass (0.40 s) | Pass (0.25 s) | `smoke/native-smoke-windows-2025/native-smoke.log` |

The macOS and Linux watcher test was `TestStartTracksFixtureTargetAfterItsDirectoryIsReplaced`.
Windows ran `TestStartReloadsAfterReconciliationRejectsChangedFixture`.
All three platforms ran `TestHistoryPrunesBeforeReadinessAndOnCommit` for WAL.
The smoke workflow does not test Rule or Fixture creation.

### Rule and Fixture creation

These checks ran separately from the smoke script. Both commands exited 0
on macOS and Linux. On Windows the first exited 1 and the second exited 0.

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^TestPublishCreateOnly' ./internal/inputs
CGO_ENABLED=0 go test -count=1 -v -run '^TestScaffold' ./internal/application ./cmd/specmoor/commands
```

On disposable Flight Booking copies, the macOS, Linux and Windows binaries ran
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

#### Windows publication failure

The [Windows verification run](https://github.com/czen0002/spec-moor/actions/runs/52515498519)
used workflow-only commit `71f1730f8734f14f90573837d87b14d0a618eb11`
on `verify/windows-1.24.1-28b50b3`. The [Windows Server 2025 job](https://github.com/czen0002/spec-moor/actions/runs/52515498519/job/162471562189)
checked out and exported candidate `28b50b3`. Its host log confirmed the
full candidate SHA, Go 1.27.0, `windows/amd64` and `CGO_ENABLED=0`.

The first command above failed in [`TestPublishCreateOnlyVisibleBytes`](internal/inputs/publish_test.go#L89).
While publication was in progress, a reader opening `fixtures/ok.json`
received a Windows sharing violation. The test reported zero bytes because
the open failed. The log does not establish that the file was empty or
partially written. The separate competing-writer test passed.

The publication suite skipped four POSIX FIFO cases and four cases where
Windows prevented moving an open directory. The scaffolding suite passed
with 18 cases skipped because Windows prevented moving the open Service
directory. It also skipped the macOS-only APFS test. The
executable passed the version, creation, retry, checksum and validation
checks. No named stages remained in the disposable Service.

### Original candidate evidence

The local archive is `dist/evidence/1.24.1/28b50b3-20261229T114115Z/`.
It holds the five [release binaries](README.md#release), notices, `SHA256SUMS`,
`commands.log`, `release-build.log`, `artifacts.log`, both smoke logs,
`mac-publication.log`, `linux-tests.log`, CLI logs and `readme.log`.
From that directory, `shasum -a 256 -c SHA256SUMS` verified all five files.

Hosted run metadata and downloaded logs are under `hosted-52515354076/`
in that archive. See `smoke/` for the hosted smoke logs and
`windows/windows-1241-verification/` for `host.log`, `publication.log`,
`scaffold.log` and `cli.log`.

### Windows fix follow-up (2026-12-30)

A [controlled Windows run](https://github.com/czen0002/spec-moor/actions/runs/52520274775/job/162487672584)
added a regression test to the original `28b50b3` sources. With a handle
holding the same access rights as the publisher, the confined Fixture
reader succeeded and the Rule reader failed with a sharing violation.
The original visibility test used an ordinary file read for both files.
[Windows can expose the new name before the rename handle closes](https://devblogs.microsoft.com/oldnewthing/20211022-00/?p=105822/).

Fix commit `561ee37fca6e0fc0a5d850a925522e6f0288c1b0` uses a directory
handle to read a Windows input after a sharing violation. The visibility
test now uses the Service's read paths and still checks complete bytes
and Fixture-before-Rule ordering. External readers that deny delete
sharing can still encounter this Windows behavior during a rename.

The same macOS host and toolchain passed `make check`, `go vet ./...`,
both script self-tests, `make cross-build` and `make native-smoke` on
the fix commit. The [publication and scaffolding commands](#rule-and-fixture-creation)
and CLI creation and retry checks passed on macOS arm64 and on Linux
arm64 as UID 10001 on tmpfs. Both Linux anonymous staging tests ran.
The concurrent visibility test also passed 50 consecutive runs on macOS.

#### Rebuilt binaries at `561ee37`

Both builds produced identical SHA-256 values for each target. All five
passed dependency audits and contained `main.version=1.24.1` with Go 1.27.0
and `CGO_ENABLED=0`. The 41-module inventory, both top-level notice files
and all 73 files under `licenses/` matched the original archive.

| Target | Executable check | SHA-256 |
| --- | --- | --- |
| darwin/arm64 | Native pass | `dcc259123ffbc54efef7656ef0e0786d2316307b391b31a1553e3e5f31ba8b7f` |
| darwin/amd64 | Cross-compiled only | `ded9224dcc41a5051bcfb8f6e4bf616772cd53ec6a892e2df7448a33557bb005` |
| linux/amd64 | Version passed under translation on arm64 | `ca9ffee9fd64d1c2a50f0aaa1b4904c5666126e5bcef9b807f07e2db77e3d868` |
| linux/arm64 | Native pass | `630c719c89f06f6e1658f78202bd6d2e83069998bde773b2c7e284de285a559d` |
| windows/amd64 | Native pass | `0b63f4300212b9bc12ce51043af357dcb062ab69a7118637d164b8c33fe7e5ca` |

#### Hosted watcher and SQLite WAL

The [hosted smoke rerun](https://github.com/czen0002/spec-moor/actions/runs/52625559533)
targeted `verify/windows-readers-561ee37`. Its head SHA matched the full
fix commit above. All three jobs passed. The [first macOS job](https://github.com/czen0002/spec-moor/actions/runs/52625559533/job/162850653856)
was cancelled in the queue before any steps ran. Only that job needed a
retry. All three downloaded logs confirm Go 1.27.0 and `CGO_ENABLED=0`.

| Hosted runner | Watcher | SQLite WAL |
| --- | --- | --- |
| [macOS 15 arm64](https://github.com/czen0002/spec-moor/actions/runs/52625559533/job/162859210899) | Pass (0.48 s) | Pass (0.03 s) |
| [Ubuntu 24.04 amd64](https://github.com/czen0002/spec-moor/actions/runs/52625559533/job/162850654484) | Pass (0.47 s) | Pass (0.02 s) |
| [Windows Server 2025 amd64](https://github.com/czen0002/spec-moor/actions/runs/52625559533/job/162850654452) | Pass (1.31 s) | Pass (0.11 s) |

#### Native Windows publication and CLI

The [separate verification run](https://github.com/czen0002/spec-moor/actions/runs/52633133121)
used workflow-only commit `bd6e64e8e4b0931db72a47891817e7bb939e2bf9`
on `verify/windows-1.24.1-28b50b3`. The [Windows Server 2025 job](https://github.com/czen0002/spec-moor/actions/runs/52633133121/job/162876232607)
confirmed the full fix SHA and tree `a5ed0fe66e95fa693992310a52894a47c766e365`
before exporting the sources. It ran Go 1.27.0 on `windows/amd64` with
`CGO_ENABLED=0`.

Both publication and scaffolding commands exited 0. Windows skipped
four POSIX FIFO cases, four open-directory moves, 18 open Service
replacement cases and the macOS-only APFS check. The separate regression
command passed all 50 runs of each test with no skips, including both
Rule and Fixture reads while the rename handle remained open.

```sh
CGO_ENABLED=0 go test -count=50 -v -run '^TestPublishCreateOnly(ReadDuringRename|VisibleBytes)$' ./internal/inputs
```

The native executable matched the rebuilt Windows SHA-256 above and
printed exactly `specmoor version 1.24.1`. On a disposable Flight Booking
Service, `rules init getStatus --with-fixture --format json` exited 0
and listed the Fixture before the disabled Rule. A retry exited 2 with
empty stdout and both files unchanged. No named stages remained, and
`validate --format json` passed.

#### Fix evidence

The fix archive is `dist/evidence/1.24.1/windows-fix-20261229T122422Z/`.
See `results.log`, `bundle/SHA256SUMS`, `bundle-checks.log`, `smoke/`
and `windows/windows-1241-verification/`.

### Integrated candidate (2026-12-30)

Local `main` merged the fix at `7b4e7bc5d884574b463e5467e21d8dcaef1c31c2`.
Only `README.md` and `RELEASE_VERIFICATION.md` differed from `561ee37`.
The hosted runs and native Windows results above apply to `561ee37`.
No remote workflow ran on the merge commit.

A clean, detached checkout passed `make check`, `go vet ./...`, both
script self-tests, `make cross-build` and `make native-smoke` on the same
macOS arm64 host with Go 1.27.0. The injected exit 17 was expected.
Both real builds matched all five SHA-256 values in the fix table.
The inventory and license files also matched. The Git whitespace check
from `1eb78c8` through `7b4e7bc` passed.

Native macOS and Linux arm64 both passed the watcher, WAL, publication,
scaffolding and CLI creation and retry checks. Linux used an offline
Alpine 3.23.3 container on Linux 7.3.7-orbstack as UID 10001 with tmpfs
and `/proc/self/fd`. Both anonymous staging tests passed. Only the
macOS APFS check skipped on Linux. The Linux amd64 version check ran
under translation. The Intel macOS binary remains cross-compiled only.

The integrated archive is `dist/evidence/1.24.1/7b4e7bc-20261229T231254Z/`.
See `merge.log`, `results.log`, `native.log`, `linux.log`, `mac-cli.log`,
`linux-cli.log` and `bundle-checks.log`. From its `bundle/` directory,
`shasum -a 256 -c SHA256SUMS` verifies all five binaries. Include
`LICENSE`, `THIRD_PARTY_NOTICES.md` and the full `licenses/` directory
with each binary.

### Release smoke tests on main (2026-12-30)

The [manual run on `main`](https://github.com/czen0002/spec-moor/actions/runs/52635741010)
targeted `9a6141e91b26bd4cc9dd8aab4a966230495d3584`. Only this verification
record changed after `7b4e7bc`. A clean rebuild on `9a6141e` reproduced all
five binaries and license files byte for byte. The local macOS smoke tests
passed. See `final.log` and `final-native.log` in the integrated archive.

| Hosted runner | Watcher | SQLite WAL |
| --- | --- | --- |
| [macOS 15 arm64](https://github.com/czen0002/spec-moor/actions/runs/52635741010/job/162884928809) | Pass (0.49 s) | Pass (0.03 s) |
| [Ubuntu 24.04 amd64](https://github.com/czen0002/spec-moor/actions/runs/52635741010/job/162884929347) | Pass (0.49 s) | Pass (0.03 s) |
| [Windows Server 2025 amd64](https://github.com/czen0002/spec-moor/actions/runs/52635741010/job/162884929076) | Pass (0.40 s) | Pass (0.11 s) |

All three jobs passed on the first attempt. Each downloaded log confirmed
Go 1.27.0, `CGO_ENABLED=0` and both tests passing without skips.
The workflow covers the watcher and SQLite WAL. The separate publication
and scaffolding checks are recorded above. Run metadata and logs are in
`dist/evidence/1.24.1/9a6141e-52635741010/` under `smoke.json` and `smoke/`.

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
