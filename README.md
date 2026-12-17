# SpecMoor

SpecMoor is a local-first, contract-driven API mocking and simulation platform.

## Development

Use Go 1.27.0 and Make. From the repository root, run `make check` for the zero-CGO tests and build, native race tests, and CGO audit of production and test dependencies. The race run requires CGO enabled on the native host and a C compiler available to Go.

Phase 0 passed `make check` on macOS 27.2.1 (26B131), `darwin/arm64`, using Go 1.27.0, GNU Make 3.81, `CGO_ENABLED=1` for the race run, and Apple clang 21.0.0 from the Xcode Command Line Tools.

Run `sh scripts/test-verify-nocgo-files.sh` to check how the audit handles failed listings and disallowed packages.

Phase 0 records checksums for the planned dependencies ahead of their first imports. The module declares Cobra v1.10.2 to match the version the module graph already selected through oasdiff v1.42.0.
