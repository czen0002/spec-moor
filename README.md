# SpecMoor

SpecMoor is a local-first, contract-driven API mocking and simulation platform.

## Development

Use Go 1.27.0 and Make. From the repository root, run `make check` for the zero-CGO tests and build, native race tests, and CGO audit of production and test dependencies. The race run requires CGO enabled on the native host and a C compiler available to Go.

Phase 0 passed `make check` on macOS 27.2.1 (26B131), `darwin/arm64`, using Go 1.27.0, GNU Make 3.81, `CGO_ENABLED=1` for the race run, and Apple clang 21.0.0 from the Xcode Command Line Tools.

Run `sh scripts/test-verify-nocgo-files.sh` to check how the audit handles failed listings and disallowed packages.

Phase 0 records checksums for the planned dependencies ahead of their first imports. The module declares Cobra v1.10.2 to match the version the module graph already selected through oasdiff v1.42.0.

## Release

Run `make cross-build` from the repository root with the Go version in
`go.mod`. This builds the CLI with the version in `VERSION` and runs the
production and test dependency audit for each target.

| Target | Binary in `dist/` |
| --- | --- |
| macOS arm64 | `specmoor-darwin-arm64` |
| macOS amd64 | `specmoor-darwin-amd64` |
| Linux amd64 | `specmoor-linux-amd64` |
| Linux arm64 | `specmoor-linux-arm64` |
| Windows amd64 | `specmoor-windows-amd64.exe` |

`dist/release-build.log` records the toolchain, build host, per-target checks
and binary build metadata. Ship the files and directory listed in
[Third-party notices](THIRD_PARTY_NOTICES.md) with every binary. When upgrading
Go or a dependency, review its current notice material and update
`scripts/go-release-notices.txt` or `scripts/release-notices.txt` as applicable.

Run `make native-smoke` on macOS, Linux and Windows to verify the native file
watcher and SQLite WAL. On Windows with Git Bash, run
`sh scripts/native-smoke.sh`. Save `dist/native-smoke.log` from each host or run
the [Release smoke tests workflow](.github/workflows/release-smoke.yml) and
download its three logs. The logs identify the architecture tested on each OS.

Run `sh scripts/test-cross-build.sh` to build and verify the release's version,
targets, zero-CGO metadata, and bundled license material.

See [release verification](RELEASE_VERIFICATION.md) for recorded results.
