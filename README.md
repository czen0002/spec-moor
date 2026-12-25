# SpecMoor

SpecMoor is a local-first, contract-driven API mocking and simulation platform in Go that keeps mock behavior anchored to evolving OpenAPI Contracts.

Milestone 1 ships a standalone, zero-CGO Core Engine and CLI (`specmoor`) for running, validating, diffing, and inspecting a local **Service** backed by an OpenAPI 3.0 or 3.1 **Contract**.

## Key Capabilities

- **Read-only Contracts**: Loads OpenAPI 3.0.x and 3.1.x **Contracts** with local YAML and JSON `$ref` resolution (rejects Swagger 2.0 and remote HTTP `$ref`) and never modifies Contract files.
- **Bidirectional Validation & Safe Diagnostics**: Runs `Operation Match → Inbound Validation → Rule Matching → Outbound Validation` with `strict`, `warning`, and `disabled` modes, credential presence checks, and RFC 9457 `application/problem+json` error responses that omit raw payloads and credentials.
- **Custom Rules, Fixtures & Templates**: Overrides individual **Operations** using request matchers (`path`, `query`, `headers`, JSONPath `body`), inline bodies, confined **Fixtures**, or Go `text/template` responses.
- **Deterministic Fallback Generation**: When no **Rule** matches, serves valid Contract examples (honoring `Prefer: code=..., example=...` and `Accept` negotiation) or reproducibly synthesizes schema-compliant responses from a configurable seed.
- **Non-Destructive Reconciliation & Semantic Diff**: Validates **Rules** offline before activation, flags **Orphaned Rules** with ranked replacement suggestions, and compares the candidate **Contract** against a Git ref or baseline file to report breaking changes and impacted Rules.
- **Hot Reload with Immutable Snapshots**: Watches the **Contract** (including referenced local files), `service.yaml`, **Rules**, and **Fixtures**. On strict **Reconciliation** conflicts, the active **Snapshot** keeps serving requests while replaced Snapshots drain in-flight readers before releasing resources.
- **Privacy-First Local History**: Records bounded request logs and **Contract Violations** in SQLite WAL (`.specmoor/.local/history.db`). Request and response bodies are omitted by default, and known credential fields are redacted independently.
- **Zero-CGO Single Binary**: Compiles cleanly with `CGO_ENABLED=0` for macOS, Linux, and Windows.

## Local Setup

### Prerequisites

- **Go `1.27.0`** (as declared in [`go.mod`](go.mod))
- **Git** (optional; used by `specmoor diff` when comparing against a Git baseline ref such as `HEAD`)
- **GNU Make** (optional; used for development verification and cross-build targets)
- **C compiler** (optional; only required to run native race tests via `go test -race`)

### Build from Source

Clone the repository and build the `specmoor` binary with zero CGO:

```sh
git clone https://github.com/czen0002/spec-moor.git
cd spec-moor

CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$(cat VERSION)" -o bin/specmoor ./cmd/specmoor
./bin/specmoor --version
```

Or install `specmoor` into your Go bin directory (`$GOBIN` or `$GOPATH/bin`):

```sh
CGO_ENABLED=0 go install -trimpath -ldflags "-X main.version=$(cat VERSION)" ./cmd/specmoor
specmoor --version
```

To build release binaries for all supported platforms into `dist/`, run `make cross-build` (see [Release](#release)).

## Quickstart

### Option A: Initialize a Service for Your Own Contract

1. **Initialize Service configuration** from an existing OpenAPI 3.0 or 3.1 Contract:

   ```sh
   specmoor init --contract ./openapi/api.yaml
   ```

   This creates a `.specmoor/` directory without touching your Contract:

   ```text
   .specmoor/
   ├── .gitignore      # ignores .local/
   ├── service.yaml    # Service configuration pointing to ../openapi/api.yaml
   ├── rules/          # optional Rule YAML files
   ├── fixtures/       # optional Fixture payload files
   └── .local/         # created on start; holds SQLite WAL history.db
   ```

2. **Reconcile Rules against the Contract** before running:

   ```sh
   specmoor validate
   ```

3. **Start the mock server** (with live reload enabled by default):

   ```sh
   specmoor start
   ```

   SpecMoor validates and reconciles the candidate **Snapshot** before binding the listener, then emits structured JSON lifecycle events on `stderr`, including `listener-ready` with the bound address and effective generation seed:

   ```json
   {"type":"listener-ready","address":"127.0.0.1:8080","generationSeed":42}
   ```

4. **Send requests** to the bound address:

   ```sh
   curl -i http://127.0.0.1:8080/status
   # Request a specific status code or named example from the Contract:
   curl -i -H "Prefer: code=200, example=ready" http://127.0.0.1:8080/status
   ```

5. **Inspect recorded request history** (works both while the Service is running and offline):

   ```sh
   specmoor logs
   specmoor logs --violations-only --limit 20
   ```

6. **Check Contract drift and Rule impact** against Git `HEAD` (or a specific ref / file):

   ```sh
   specmoor diff
   specmoor diff --base main --fail-on-conflict --fail-on-breaking
   specmoor diff --base ./openapi/previous-api.yaml
   ```

### Option B: Try the Bundled Example Service

The repository includes a sample Flight Booking **Service** under [`testdata/e2e/flight-service`](testdata/e2e/flight-service) with a multi-file OpenAPI 3.0.3 **Contract**, a **Rule**, and a **Fixture**:

```sh
# 1. Validate the sample Service
./bin/specmoor validate --config testdata/e2e/flight-service/.specmoor

# 2. Start the server (binds 127.0.0.1:8080 by default; override with --port 0 for an ephemeral port)
./bin/specmoor start --config testdata/e2e/flight-service/.specmoor
```

In another terminal:

```sh
# Deterministic fallback response (seed: 42, ignoreExamples: true)
curl -i http://127.0.0.1:8080/status

# Matched Rule returning .specmoor/fixtures/booking-confirmed.json with strict inbound validation
curl -i -X POST "http://127.0.0.1:8080/bookings?api_key=demo" \
  -H "Content-Type: application/json" \
  -d '{"flight":"SM101"}'

# Inspect local history (api_key is masked automatically)
./bin/specmoor logs --config testdata/e2e/flight-service/.specmoor
```

## CLI Reference

### Global Flags and Exit Codes

- `--config <dir>`: Explicit Service configuration directory. When omitted, SpecMoor searches upward from the current working directory for `.specmoor/service.yaml`.
- `--version`, `-v`: Print the CLI version.
- `--help`, `-h`: Show help for any command.

Exit codes:

| Exit Code | Meaning |
| --- | --- |
| `0` | Success (including graceful shutdown of `start` on `SIGINT`/`SIGTERM`) |
| `1` | Report failure (`validate` or `start` Reconciliation conflicts, or `diff` with `--fail-on-conflict` / `--fail-on-breaking`) |
| `2` | Operational, configuration, Contract loading, or usage error |

Command results are written to `stdout`; warnings, structured runtime events, and error diagnostics are written to `stderr`.

### Commands

#### `specmoor init`

Initialize a starter `.specmoor/` directory from a read-only Contract.

| Flag | Default | Description |
| --- | --- | --- |
| `--contract <path>` | *(required)* | Path to the OpenAPI 3.0 or 3.1 Contract |
| `--force` | `false` | Replace an existing `service.yaml` |

#### `specmoor start`

Reconcile and serve a Service over HTTP, reloading on file changes by default. Explicit startup flags are preserved across reloads.

| Flag | Default | Description |
| --- | --- | --- |
| `--host <addr>` | from `service.yaml` (`127.0.0.1`) | Override the listener host |
| `--port <port>` | from `service.yaml` (`8080`) | Override the listener port (`0` selects an available port) |
| `--seed <int64>` | from `service.yaml` (`0`) | Override the deterministic generation seed |
| `--mode <mode>` | from `service.yaml` (`strict`) | Override the Service validation mode (`strict`, `warning`, or `disabled`) |
| `--ignore-examples` | from `service.yaml` (`false`) | Skip Contract examples and synthesize fallback responses |
| `--watch` | `true` | Watch Service inputs and hot-reload on changes (`--watch=false` disables) |

#### `specmoor validate`

Run offline **Reconciliation** of all **Rules** and **Fixtures** against the candidate **Contract**.

| Flag | Default | Description |
| --- | --- | --- |
| `--mode <mode>` | from `service.yaml` | Override the Service validation mode (`strict`, `warning`, or `disabled`) |
| `--format <fmt>` | `text` | Output format (`text` or `json`) |

#### `specmoor diff`

Compare the candidate **Contract** against a baseline Git ref or file and report breaking changes, impacted **Rules**, and **Reconciliation** results.

| Flag | Default | Description |
| --- | --- | --- |
| `--base <ref-or-file>` | `HEAD` | Baseline Git ref or existing Contract file path |
| `--format <fmt>` | `text` | Output format (`text` or `json`) |
| `--fail-on-conflict` | `false` | Exit `1` when Reconciliation finds conflicts |
| `--fail-on-breaking` | `false` | Exit `1` when the diff finds breaking changes |

#### `specmoor logs`

Read bounded local request history and recorded **Contract Violations** from `.specmoor/.local/history.db`.

| Flag | Default | Description |
| --- | --- | --- |
| `--violations-only` | `false` | Show only requests with Contract Violations |
| `--operation <anchor>` | *(all)* | Filter by Operation anchor (`operationId` or `METHOD /path`) |
| `--limit <n>` | `50` | Maximum number of entries to return (must be positive) |
| `--format <fmt>` | `text` | Output format (`text` or `json`) |

## Configuration Reference

### `service.yaml`

All fields except `version` and `contract` are optional; omitted fields use the defaults shown below:

```yaml
version: 1
name: Flight Booking Service
contract: ../openapi/api.yaml

server:
  host: 127.0.0.1          # default: 127.0.0.1
  port: 8080               # default: 8080 (0–65535; 0 picks an available port)

validation:
  mode: strict             # strict | warning | disabled (default: strict)
  security: presence       # presence | off (default: presence)

generation:
  seed: 0                  # default: 0 (process-scoped random seed; non-zero for repeatable output)
  ignoreExamples: false    # default: false
  maxRetries: 3            # default: 3 (0–10)

history:
  maxEntries: 10000        # default: 10000 (>= 1)
  redactSensitive: true    # default: true (masks known credential fields)
  captureBodies: false     # default: false (opt-in bounded capture up to 64 KiB per direction)

operations:
  # Key by operationId or "METHOD /path"
  createBooking:
    validationMode: strict # strict | warning | disabled
  "GET /status":
    validationMode: warning
```

> **Note:** Changes to `server.*` or `history.*` during a running `specmoor start` emit a warning and take effect on restart.

### Rules (`rules/*.yaml`)

SpecMoor loads all `*.yaml` files in `.specmoor/rules/` in lexical filename order. Each file requires `version: 1` and a `rules` list with globally unique Rule `id` values.

```yaml
version: 1
rules:
  - id: booking-confirmed
    # Anchor by operationId OR by method + path (mutually exclusive)
    operationId: createBooking
    priority: 10                 # optional integer (higher wins; default 0)
    validationMode: strict       # optional: strict | warning | disabled (outbound + Reconciliation only)
    match:                       # optional; all specified predicates must match
      path:
        id:
          regex: "^[0-9]+$"
      query:
        tier:
          exact: "vip"
      headers:
        X-Region:
          exists: true
      body:
        - path: "$.flight"
          exact: "SM101"
    response:
      status: 200                # required (100–599)
      headers:
        X-Mock-Source: "rule"
      # Specify at most one of body, fixture, or template (omit all three for an empty body)
      fixture: booking-confirmed.json
```

#### Rule Matching, Precedence, Fixtures & Templates

- **Anchoring**: Specify either `operationId` or both `method` and `path`. If an **Operation** gains an `operationId` later, method/path bindings keep working and `specmoor validate` emits a migration hint.
- **Predicate operators**: Each `path`, `query`, `headers`, or `body` (JSONPath) predicate uses exactly one of `exact` (string), `regex` (Go regexp), or `exists` (boolean).
- **Precedence**: Matching Rules on the same Operation are ordered by:
  1. Higher `priority`
  2. Higher count of normalized predicates
  3. Lexical filename in `rules/`
  4. Declaration order within the file
- **Fixtures**: Referenced relative to `.specmoor/fixtures/` and strictly confined inside that directory (including symlink resolution). Fixture bytes are pinned into each immutable **Snapshot**.
- **Templates**: `response.template` uses Go `text/template` with `.Request` helpers:
  - `.Request.Method`, `.Request.Path`, `.Request.Body`
  - `.Request.Header "Name"`, `.Request.Headers "Name"`
  - `.Request.Query "key"`, `.Request.QueryAll "key"`
  - Template functions: `toJson`, `jsonEscape`

### Request Pipeline & Validation Precedence

Every HTTP request follows a deterministic pipeline (see [ADR 0003](docs/adr/0003-outbound-only-rule-validation-mode.md)):

1. **Operation Match** (literal segments before path templates; unmatched paths return `404`, unsupported methods return `405` with `Allow`)
2. **Inbound Validation** (10 MiB body limit, parameters, request body, `readOnly` enforcement, and security presence check)
   - Precedence: `service.yaml operations[<anchor>].validationMode` > CLI `--mode` > `service.yaml validation.mode` (default `strict`)
3. **Rule Matching** (or **Fallback Generation** honoring `Prefer: code=..., example=...` and `Accept` negotiation)
4. **Outbound Validation** (status, headers, media type, body schema, `writeOnly` enforcement)
   - Precedence: `Rule.validationMode` > `service.yaml operations[<anchor>].validationMode` > CLI `--mode` > `service.yaml validation.mode` (default `strict`)
5. **Local History** (written after flushing the HTTP response and releasing the Snapshot lease)

## Project Structure & Documentation

```text
cmd/specmoor/          # Cobra CLI entrypoint and subcommands (init, start, validate, diff, logs)
internal/
├── application/       # Transport-agnostic use cases (Init, Start, Validate, Diff, ListLogs, Reload)
├── config/            # service.yaml and rules/*.yaml loading, validation, upward discovery
├── contract/          # Canonical Contract model, Operation indexing, request/response matching
├── rules/             # Rule compilation, matcher engine, Fixture confinement, template rendering
├── validation/        # Inbound/outbound policy enforcement, Accept negotiation, Problem Details
├── generator/         # Example selection, seeded deterministic fallback synthesis
├── reconciliation/    # Static Rule checks, Orphaned Rule suggestions, diff impact mapping
├── specdiff/          # Semantic diff model and Git baseline reader
├── runtime/           # HTTP server, immutable Snapshot holder/leases, Prefer parsing
├── persistence/       # Pure-Go SQLite WAL history store, pruning, credential redaction
├── watch/             # File watcher and reload debouncing/coalescing
└── adapters/          # Isolated third-party wrappers (libopenapi, oasdiff, jsonpath)
testdata/              # OpenAPI 3.0.3 / 3.1.0 Contract fixtures and end-to-end sample Services
scripts/               # Zero-CGO audit, cross-build, notice bundling, and native smoke scripts
docs/                  # Architecture blueprint, ADRs, and empirical library spike reports
```

Key references:

- [`GLOSSARY.md`](GLOSSARY.md) — Canonical domain vocabulary
- [`DEVLOG.md`](DEVLOG.md) — Development history and verification log
- [`docs/milestone-1-architecture-and-plan-3.0.md`](docs/milestone-1-architecture-and-plan-3.0.md) — Milestone 1 architecture and implementation plan
- [`docs/adr/`](docs/adr/) — Architectural Decision Records (Go core & roadmap, `oasdiff` semantic diff, outbound-only Rule validation mode, opt-in history body capture)
- [`docs/go-spike-report.md`](docs/go-spike-report.md) — Empirical library behavior and benchmarks
- [`RELEASE_VERIFICATION.md`](RELEASE_VERIFICATION.md) — Recorded cross-build and native smoke test results

### Roadmap

- **Milestone 1 (Complete)**: Go Core Engine + CLI for a single **Service**.
- **Milestone 1.5 (Planned)**: Lightweight Go MCP server layered over `internal/application`.
- **Milestone 2 (Planned)**: Local Desktop GUI and multi-Service **Workspaces** (see [ADR 0001](docs/adr/0001-go-core-and-deferred-gui.md)).

## Development

Use Go `1.27.0` and Make. From the repository root, run `make check` to execute all verification gates:

```sh
make check
```

Individual targets in [`Makefile`](Makefile):

| Target | Command / Purpose |
| --- | --- |
| `make test` | `CGO_ENABLED=0 go test -count=1 ./...` |
| `make build-nocgo` | `CGO_ENABLED=0 go build ./...` |
| `make test-race` | `go test -race -count=1 ./...` (requires CGO and a native C compiler) |
| `make verify-nocgo-files` | Audits production and test dependency graphs for disallowed CGO files |
| `make native-smoke` | Runs native file watcher and SQLite WAL verification |
| `make cross-build` | Cross-compiles all five release targets and bundles license notices |

Run `sh scripts/test-verify-nocgo-files.sh` to verify how the zero-CGO audit handles failed listings and disallowed packages.

## Release

Run `make cross-build` from the repository root with the Go version in [`go.mod`](go.mod). This builds the CLI with the version in [`VERSION`](VERSION) and runs the production and test dependency audit for each target.

| Target | Binary in `dist/` |
| --- | --- |
| macOS arm64 | `specmoor-darwin-arm64` |
| macOS amd64 | `specmoor-darwin-amd64` |
| Linux amd64 | `specmoor-linux-amd64` |
| Linux arm64 | `specmoor-linux-arm64` |
| Windows amd64 | `specmoor-windows-amd64.exe` |

`dist/release-build.log` records the toolchain, build host, per-target checks, and binary build metadata. Ship the files and directory listed in [Third-party notices](THIRD_PARTY_NOTICES.md) with every binary. When upgrading Go or a dependency, review its current notice material and update `scripts/go-release-notices.txt` or `scripts/release-notices.txt` as applicable.

Run `make native-smoke` on macOS, Linux, and Windows to verify the native file watcher and SQLite WAL. On Windows with Git Bash, run `sh scripts/native-smoke.sh`. Save `dist/native-smoke.log` from each host or run the [Release smoke tests workflow](.github/workflows/release-smoke.yml) and download its three logs. The logs identify the architecture tested on each OS.

Run `sh scripts/test-cross-build.sh` to build and verify the release's version, targets, zero-CGO metadata, and bundled license material.

See [release verification](RELEASE_VERIFICATION.md) for recorded results.

## License

SpecMoor is licensed under the [MIT License](LICENSE). Third-party dependency notices are listed in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).
