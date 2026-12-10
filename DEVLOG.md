# Development log

## 1.0.0 (2026-12-10)

Completed Milestone 1 ticket 01, Bootstrap Go and the zero-CGO gate (`62464be`).

- Bootstrapped the Go 1.27.0 module with the planned dependency declarations and checksums.
- Added the configuration schema version check and copied all 16 OpenAPI 3.0.3 and 3.1.0 test Contract files byte for byte from the spike.
- Added `make check` for zero-CGO tests and build, native race tests, and the production and test dependency audit. The audit regression covers failed listings with empty output and disallowed CGO packages in both modes.

Verification passed on macOS 27.2.1 (`darwin/arm64`) with Go 1.27.0. The native race test used CGO and Apple clang 21.0.0 from the Xcode Command Line Tools.
