# SpecMoor

**[Current version](VERSION)** · [Development log](DEVLOG.md) · [1.24.1 verification](RELEASE_VERIFICATION.md#1241-2026-12-29)

SpecMoor runs one local mock HTTP **Service** from an OpenAPI 3.0 or 3.1 **Contract**. Use the Go CLI to try a client before the backend is ready, reproduce a response with a fixed seed, or check whether a Contract change breaks your **Rules**.

## User guides

From a fresh clone, [build the CLI](#build-from-source), [try the Flight Booking Service](#try-the-flight-booking-service), or [use your own Contract](#use-your-own-contract).

If you have the separate `docs/guides/` directory, it contains these longer guides.

| Guide | English | 简体中文 |
| --- | --- | --- |
| [Run the sample](#quickstart), [configure a Service](#configuration-reference) and [check changes in CI](#specmoor-diff) | `cli.md` | 命令行使用指南 · `cli.zh-CN.md` |
| [Understand how SpecMoor selects and validates responses](#request-pipeline-and-validation) | `engine.md` | 核心引擎功能指南 · `engine.zh-CN.md` |

## Key Capabilities

- **Read-only Contracts.** Load OpenAPI 3.0.x and 3.1.x with local YAML and JSON `$ref` files. SpecMoor rejects Swagger 2.0 and remote references.
- **Offline discovery and validation.** List and inspect Operations and Rules, strictly validate a single request or response, or generate a validated response from an example or schema.
- **Rule creation and simulation.** Create a disabled Rule with an inline response or a separate Fixture, or generate a Fixture on its own. [Preview a new Rule offline](#preview-a-new-rule-offline) with `simulate --enable-rule` without changing the Service or its history.
- **Request and response validation.** Choose `strict`, `warning` or `disabled` for each Service or Operation. HTTP errors use RFC 9457 Problem Details and omit raw payloads and credentials.
- **Rules and Fixtures.** Match path parameters, query parameters, headers or JSONPath values. Return an inline body, a Fixture or a Go `text/template` response.
- **Fallback responses.** When no Rule matches, SpecMoor uses a Contract example or generates data from the schema. Set a nonzero seed to reproduce generated responses across restarts.
- **Reconciliation and diff.** Check Rules offline, find Orphaned Rules and compare the Contract against a Git ref or file to identify breaking changes and affected Rules.
- **Hot reload.** SpecMoor watches the Contract and its local references, `service.yaml`, Rules and Fixtures. If loading or Reconciliation fails, the active **Snapshot** keeps serving requests.
- **Local history.** Inspect requests and Contract Violations in a bounded SQLite database. By default, SpecMoor masks known credential fields and omits request and response bodies.

## Local Setup

### Prerequisites

Use **Go 1.27.0** as declared in [`go.mod`](go.mod) to build a standalone binary with CGO disabled. The examples use Git to clone the repository and `curl` to send requests. The CLI needs Git only for comparisons against Git refs. Development checks also require Make and a native C compiler for race tests.

### Build from Source

In a POSIX shell, build the binary and add it to the current shell's `PATH`.

```sh
git clone https://github.com/czen0002/spec-moor.git
cd spec-moor

CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$(cat VERSION)" -o bin/specmoor ./cmd/specmoor
export PATH="$PWD/bin:$PATH"
specmoor --version
```

The linker flag embeds [`VERSION`](VERSION) from the checked-out revision. For the 1.24.1 candidate, expect `specmoor version 1.24.1`. Without the flag, the CLI reports `dev`. To install into your Go bin directory instead, run the following from the repository root with that directory on your `PATH`.

```sh
CGO_ENABLED=0 go install -trimpath -ldflags "-X main.version=$(cat VERSION)" ./cmd/specmoor
specmoor --version
```

To build release binaries for all supported platforms into `dist/`, run `make cross-build` (see [Release](#release)).

## Quickstart

### Try the Flight Booking Service

The [sample Service](testdata/e2e/flight-service) includes a multi-file OpenAPI 3.0.3 Contract, an enabled Rule and a Fixture. From the repository root, run the following commands. Keep the sample's local history under `.specmoor/.local/` out of version control.

```sh
./bin/specmoor validate --config testdata/e2e/flight-service/.specmoor --format json
./bin/specmoor start --config testdata/e2e/flight-service/.specmoor
```

Look for `"passed":true` and `"conflictCount":0` in the validation report. When the server is ready, it writes this event to `stderr`.

```json
{"type":"listener-ready","address":"127.0.0.1:8080","generationSeed":42}
```

If port 8080 is busy, add `--port 0` to the start command and use the reported address below. In a second terminal, run these commands from the repository root.

```sh
base=http://127.0.0.1:8080
curl -i "$base/status"
curl -i "$base/bookings?api_key=demo" \
  -H 'Content-Type: application/json' -d '{"flight":"SM101"}'
curl -i "$base/bookings?api_key=demo" \
  -H 'Content-Type: application/json' -d '{}'
./bin/specmoor logs --config testdata/e2e/flight-service/.specmoor \
  --operation createBooking --format json
```

| Request | Expected response | How SpecMoor selects it |
| --- | --- | --- |
| `GET /status` | `200` with the JSON string `"ready"` | The sample skips examples and generates a value with seed `42`. |
| Booking with `flight` | `200` with `{"status":"confirmed"}` | The `booking-confirmed` Rule serves a Fixture. |
| Booking with `{}` | `400` with `application/problem+json` | The `createBooking` Operation overrides the Service's `warning` mode with `strict`. The missing `flight` field fails inbound validation before Rule matching. |

The JSON log shows the matched Rule for the successful booking and the inbound Contract Violation for the failed one. The query value appears as `api_key=[REDACTED]`. Stop the server with Ctrl+C.

### Preview a new Rule offline

Build the CLI and put it on your `PATH`. From the repository root, copy just the Flight Booking Contract to a temporary directory so the bundled Rule cannot win the preview.

```sh
demo=$(mktemp -d)
cp -R testdata/e2e/flight-service/openapi "$demo/"
cd "$demo"

specmoor operations --contract openapi/api.yaml
specmoor inspect 'POST /bookings' --contract openapi/api.yaml
specmoor validate-request POST /bookings --contract openapi/api.yaml \
  --query api_key=demo --header 'Content-Type: application/json' --body '{"flight":"SM101"}'
specmoor validate-response createBooking --contract openapi/api.yaml --status 200 \
  --header 'Content-Type: application/json' --body '{"status":"confirmed"}'
specmoor generate createBooking --contract openapi/api.yaml --source schema --seed 42 --format json

specmoor init --contract openapi/api.yaml
specmoor rules init createBooking --status 200 --with-fixture --seed 42 --format json
specmoor rules list
specmoor rules inspect create-booking-200
specmoor simulate POST /bookings --enable-rule create-booking-200 \
  --query api_key=demo --header 'Content-Type: application/json' --body '{"flight":"SM101"}'
specmoor fixtures generate getStatus --source example
```

The booking Rule starts disabled. Edit `.specmoor/fixtures/create-booking-200.json` to contain `{"status":"waitlisted"}` and repeat the simulation. Look for `Winning Rule: create-booking-200`. To activate it, change `enabled: false` to `enabled: true` in `.specmoor/rules/create-booking-200.yaml` and run `specmoor validate`. When a Service is watching, wait for `reload-accepted`. The separate `getStatus` Fixture is available for later use.

### Use your own Contract

With `specmoor` on your `PATH`, run these commands from the directory containing your `openapi/` folder. Substitute the path to your Contract.

```sh
specmoor init --contract ./openapi/api.yaml
specmoor validate
specmoor start
```

`init` reads the Contract and creates `service.yaml`, `rules/`, `fixtures/` and `.gitignore` under `.specmoor/`. The first start uses `.local/` for history. On macOS, creating a Rule or Fixture can create that directory earlier.

```text
.specmoor/
├── .gitignore      # ignores .local/
├── service.yaml    # points to ../openapi/api.yaml
├── rules/          # optional Rule YAML files
├── fixtures/       # optional Fixture payload files
└── .local/         # SQLite history and retained copies on macOS
```

Send requests to the address in `listener-ready` using paths from your Contract's `paths` section. SpecMoor uses those paths directly, without a prefix from `servers`. Inspect history from the Service directory during or after the run.

```sh
specmoor logs
specmoor logs --violations-only --limit 20
```

## CLI Reference

### Global Flags and Exit Codes

- `--config <dir>` selects a Service configuration directory. For `init`, it sets the destination (default `./.specmoor`). Commands that use a Service search upward for `.specmoor/service.yaml` when the flag is omitted. Use `--contract` without `--config` for standalone Operation discovery, message validation, response generation and simulation.
- `specmoor --version` or `specmoor -v` prints the CLI version.
- `--help` or `-h` shows help for any command.

| Exit Code | Meaning |
| --- | --- |
| `0` | Success (including completed HTTP error simulations and graceful shutdown of `start` on `SIGINT`/`SIGTERM`) |
| `1` | Report failure (offline message validation, unsatisfied generation, `validate`, `simulate` or `start` Reconciliation conflicts, or `diff` with `--fail-on-conflict` / `--fail-on-breaking`) |
| `2` | Operational, configuration, Contract loading, or usage error |

Command results go to `stdout`. Warnings, runtime events and error diagnostics go to `stderr`. Offline reports accept `--format text` (default) or `--format json`. For `generate`, choose `raw` (default) or `json`. Treat generated and simulated bodies as potentially sensitive.

### Commands

#### `specmoor init`

Initialize a starter `.specmoor/` directory from a read-only Contract.

| Flag | Default | Description |
| --- | --- | --- |
| `--contract <path>` | *(required)* | Path to the OpenAPI 3.0 or 3.1 Contract |
| `--force` | `false` | Replace an existing `service.yaml` |

#### `specmoor operations` and `specmoor inspect <anchor>`

List Operations by path and method, or inspect an Operation's security requirements, request body media types, and response keys. Use an Operation ID or quote the method and path template as a single argument.

From the Flight Booking sample directory, run these commands with the standalone Contract.

```sh
specmoor operations --contract openapi/api.yaml
specmoor inspect createBooking --contract openapi/api.yaml
specmoor inspect 'POST /bookings' --contract openapi/api.yaml --format json
```

Omit `--contract` to discover an initialized Service, or select its directory with `--config`. Service counts include enabled and disabled Rules bound to each Operation. When Rule definitions cannot be loaded, the command still reports Contract information and prints a warning to stderr. JSON uses `null` for an unavailable `ruleCount` and omits the field for a standalone Contract. Use `--format json` for structured output.

JSON lists `operations[]` with `anchor`, optional `id`, `method`, `path` and Service `ruleCount`. Inspection returns one Operation with `security`, `requestMediaTypes` and `responseKeys`.

#### `specmoor rules list` and `specmoor rules inspect <id>`

List configured Rules in filename and declaration order, including disabled and Orphaned Rules. Inspect a Rule by ID to see whether its Operation is bound, its file and Fixture reference, its matcher locations and operators, and its Reconciliation findings.

From the Flight Booking sample directory, run these commands with its Service.

```sh
specmoor rules list
specmoor rules inspect booking-confirmed
specmoor --config .specmoor rules inspect booking-confirmed --format json
```

Use Service discovery or `--config` to select the Service. Inspection exits `0` for a known Rule even if it reports conflicts, and `2` when the ID is unknown or the Service cannot load. Use `specmoor validate` to check for blocking Reconciliation conflicts.

In JSON, `rules[]` contains `id`, `enabled`, `anchor`, `priority`, `source` and `status`. Inspection adds `bound`, `filename`, optional `fixture`, `matchers` and `findings`.

#### `specmoor validate-request <method> <path>` and `specmoor validate-response <anchor>`

Check one HTTP message against its Contract. Both commands enforce strict validation in every Service mode. Request validation checks credential presence and stops before `Accept` negotiation. Use `--skip-security` to skip credential presence while keeping required parameters and other checks in force.

From the Flight Booking sample directory, run these commands with the standalone Contract.

```sh
specmoor validate-request POST /bookings --contract openapi/api.yaml \
  --query api_key=demo --header 'Content-Type: application/json' --body '{"flight":"SM101"}'
specmoor validate-response createBooking --contract openapi/api.yaml --status 200 \
  --header 'Content-Type: application/json' --body '{"status":"confirmed"}'
```

Omit `--contract` for Service discovery, or use `--config <dir>`. Both commands load only the Service settings and Contract. Use a concrete escaped request path and supply query parameters separately with `--query key=value`. Repeat `--query` and `--header 'Name: value'` to supply multiple values. For a response, use an Operation ID or a quoted method and path template such as `'POST /bookings'`, and supply `--status`.

Request methods are case-sensitive, just as in `simulate` and live HTTP. Use `GET` for a GET Operation. Sending `get` to that path produces a 405 Problem and exits 1. Operation lookup by a method and path template still normalizes the method. Both checks print unresolved Service Operation override warnings once on stderr, even when validation fails.

A declared JSON request body must contain one complete UTF-8 JSON value, even when the Contract omits its schema. Invalid JSON fails strict validation with a body violation. In `simulate` and live HTTP, warning mode reports the violation and continues, and disabled mode skips validation.

Supply `--body` once with literal text, `@file`, or `-` to read stdin. For a literal dash or a body beginning with `@`, pipe the bytes into `--body -`. The limit is 10 MiB. Include a `Content-Type` header when the Contract requires one. Use `--format json` for `passed`, `violations`, the matched `operationAnchor` and any `problem`.

#### `specmoor generate <anchor>`

Generate one strictly validated response for an Operation. Pass its ID or a quoted method and path template. Use `--contract` for a standalone Contract, `--config` to select a Service directory, or omit both for Service discovery. Generation needs only the Contract and, for a Service, its settings.

From the Flight Booking sample directory, run these commands.

```sh
specmoor generate getStatus --contract openapi/api.yaml
specmoor generate 'POST /bookings' --contract openapi/api.yaml --source schema --seed 42 --format json
```

An explicit `--status` must be between 200 and 599 and match an exact, ranged, or default response declaration. With the flag omitted, generation chooses the lowest declared 2xx, then uses 200 for `2XX` or `default`, then tries the lowest remaining concrete final status.

`--source auto` prefers the singular example or the first named example in lexical order. It uses the schema when no example is available or the Service ignores examples, and warns on stderr before falling back from an invalid example. `--source example` requires a valid example even if the Service ignores examples. `--source schema` uses the schema directly. For synthesis, `--seed` overrides the Service seed. A zero seed uses a nonzero process seed.

The default `--format raw` writes the exact body bytes. `--format json` reports `operationAnchor`, `status`, `contentType`, `source`, and `body`, plus the effective `seed` for schema synthesis. The report preserves JSON values, represents text as a string, and encodes binary data with `"bodyEncoding":"base64"`. A bodyless response reports `"source":"empty"` and a null body.

Exit `1` indicates unsatisfied generation, such as a missing required example or a required response header the generator cannot supply. Exit `2` indicates invalid arguments, an unknown Operation, or an operational error such as a Contract load or validator failure. Both exits leave stdout empty when generation fails.

#### `specmoor rules init <anchor>` and `specmoor fixtures generate <anchor>`

Use Service discovery or `--config <dir>`. Both commands support the same `--status`, `--source auto|schema|example` and `--seed` options as `generate`. Choose an Operation ID or quoted method and path template. The canonical anchor and selected status determine the filename and Rule ID, so `createBooking` and `'POST /bookings'` target the same files.

- `rules init` creates a version 1 Rule with `enabled: false`, priority zero, no predicates and an inline JSON value or text string. A bodyless status produces an empty response. Add `--with-fixture` to store the payload separately. Use this option for binary data or if inline YAML would change the generated bytes.
- `fixtures generate` creates just the payload and skips Rule loading. JSON uses `.json`, text uses `.txt` and other bytes use `.bin`. A bodyless response cannot supply a Fixture.

Both commands keep the selected Service directory open from discovery through publication. A detected directory substitution fails with exit 2. They now read `service.yaml` through that directory handle. If you use a symlink for this file, use a relative link that stays inside the configuration directory. An absolute link or one pointing outside the directory fails with exit 2. Contract paths can still point outside the configuration directory.

Both commands default to text. With `--format json`, paths are relative to the configuration directory in creation order. Only Rule creation includes `ruleId`.

```json
{"ruleId":"create-booking-200","paths":["fixtures/create-booking-200.json","rules/create-booking-200.yaml"]}
```

**Troubleshooting.** Missing required response headers or an unsatisfied source selection stop generation with exit 1. Check the selected status and Contract. Duplicate Rule IDs, existing destinations and unsafe paths fail with exit 2. Inspect existing files before retrying. Rule creation also refuses a Fixture that would supply a known missing dependency of an enabled Rule. Neither command prompts or overwrites.

Publication makes each complete file visible in one step. If the filesystem lacks the required support, the command exits 2 without overwriting an existing destination.

- On Linux, the destination filesystem must support anonymous temporary files (`O_TMPFILE`) and exclusive hard links. If the kernel does not allow linking from the descriptor with `AT_EMPTY_PATH`, SpecMoor needs procfs at `/proc/self/fd`. If staging reports `operation not supported` on a shared mount, try a copy of the Service on a native Linux filesystem that supports both operations. Changing `TMPDIR` alone leaves the destination filesystem unchanged.
- On macOS, the Service directory, its `.local/` directory and each destination directory must be on the same APFS volume. SpecMoor creates `.local/` if needed and refuses symlinks at that location. It clones each verified file from its open descriptor with `fclonefileat`, then checks the new file’s contents and tracks its separate identity.
- On Windows, the filesystem must support an atomic rename by handle without replacement. This consumes the temporary name in the same operation.

On macOS, each successful publication retains a private copy of the generated data under `.local/.#specmoor-*.tmp`. The command prints each Service-relative staging path to stderr. Success still exits 0 and JSON stdout lists only the published files. These copies can contain response data. Keep `.local/` out of version control and inspect the reported copies before removing them when no writer is active.

A pair publishes the Fixture first and the Rule second. On failure, check stderr for relative paths of retained files. These can include a published Fixture and, on systems using named stages, hidden `.#specmoor-*.tmp` files, even when they appear unchanged. A second writer could replace a file between inspection and deletion, so SpecMoor leaves those entries for you to inspect before retrying. Rule discovery ignores temporary files.

Use a Service directory you trust. Replacing a staging name cannot redirect publication to the replacement. Other processes with write access can still modify the open file’s contents or replace a destination after publication. On macOS, tracking the clone’s identity starts when SpecMoor first inspects it after creation. An identical replacement before that inspection can be indistinguishable from the clone.

#### `specmoor simulate <method> <path>`

Preview one HTTP response with the same routing, validation, Rule selection and response generation used by `start`. From the Flight Booking sample directory, try a standalone request or use the Service's configured Rules and Fixtures.

```sh
specmoor simulate GET /status --contract openapi/api.yaml
specmoor simulate POST /bookings --query api_key=demo \
  --header 'Content-Type: application/json' --body '{"flight":"SM101"}' --format json
```

To preview a disabled Rule, append `--enable-rule <id>` to the Service command. The candidate includes every other enabled Rule, so a higher-priority Rule can win. Each invocation reconciles the files currently on disk and leaves the running Service, configuration and history untouched.

Repeat `--header` or `--query` for additional values. Use HTTP `Prefer` headers to request a declared status or named example. Supply a body inline, with `@file` or with `-` for stdin (10 MiB maximum). The report includes the winning Rule or fallback source, validation outcomes, HTTP status, masked response headers and response body. A completed simulation exits 0 even for an HTTP error such as 401 or 500. Blocking Reconciliation exits 1. Usage and loading errors exit 2.

Simulation JSON reports `operationAnchor`, `enabledRuleId` and `ruleId` when applicable. Compare `source`, `inboundMode`, `outboundMode`, `inboundOutcome`, `outboundOutcome`, `violations`, `status`, `headers` and `body`. Unreached modes are omitted. Binary responses include `bodyEncoding`. Blocked candidates return the Reconciliation report instead.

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

Run offline **Reconciliation** of Rules and referenced Fixtures against the candidate Contract. SpecMoor compiles templates and checks their static response metadata here. It validates rendered bodies when a request supplies the template inputs.

For enabled Rules, an unresolved Operation or an ambiguous response media type blocks startup and reload in every validation mode. If the selected response declares several media types, set `response.headers.Content-Type` on a Rule that supplies a body.

| Flag | Default | Description |
| --- | --- | --- |
| `--mode <mode>` | from `service.yaml` | Override the Service validation mode (`strict`, `warning`, or `disabled`) |
| `--format <fmt>` | `text` | Output format (`text` or `json`) |

#### `specmoor diff`

Compare the candidate **Contract** against a baseline Git ref or file and report breaking changes, impacted **Rules**, and **Reconciliation** results.

```sh
specmoor diff
specmoor diff --base main --fail-on-conflict --fail-on-breaking --format json
specmoor diff --base ./baseline/api.yaml
```

By default, a completed comparison exits `0` even when it finds breaking changes or Reconciliation conflicts. Use both failure flags in CI to catch either condition. A Contract change can invalidate a Rule even when the diff reports no breaking changes.

An existing file takes precedence over a Git ref of the same name. For a file baseline, keep its local references alongside it in their original layout. A Git baseline reads the Contract and its references from the same commit.

| Flag | Default | Description |
| --- | --- | --- |
| `--base <ref-or-file>` | `HEAD` | Baseline Git ref or existing Contract file path |
| `--format <fmt>` | `text` | Output format (`text` or `json`) |
| `--fail-on-conflict` | `false` | Exit `1` when Reconciliation finds conflicts |
| `--fail-on-breaking` | `false` | Exit `1` when the diff finds breaking changes |

#### `specmoor logs`

Read local request history and recorded **Contract Violations** from `.specmoor/.local/history.db`, newest first. Use `--format json` to see the response source, matched Rule, headers and violation locations. Before the database exists, JSON output is `{"entries":[]}`.

| Flag | Default | Description |
| --- | --- | --- |
| `--violations-only` | `false` | Show only requests with Contract Violations |
| `--operation <anchor>` | *(all)* | Filter by Operation anchor (`operationId` or `METHOD /path`) |
| `--limit <n>` | `50` | Maximum number of entries to return (must be positive) |
| `--format <fmt>` | `text` | Output format (`text` or `json`) |

## Configuration Reference

### `service.yaml`

Only `version` and `contract` are required. Relative Contract paths resolve from the directory containing `service.yaml`. The example shows the defaults for `server`, `validation`, `generation` and `history`, plus an optional name and two Operation overrides.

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

Restart the Service to apply changes to `server.*` or `history.*`. With watching enabled, SpecMoor warns about these changes during reload.

Body capture and credential masking are independent. If you enable `captureBodies`, captured payloads can include credentials even when `redactSensitive` masks them in headers and query parameters.

### Rules (`rules/*.yaml`)

SpecMoor loads `*.yaml` files in `.specmoor/rules/` in lexical filename order. Each file requires `version: 1` and a `rules` list with globally unique Rule `id` values. Every Rule must declare an unquoted YAML boolean `enabled`. To migrate an existing Rule, add `enabled: true` to preserve its behavior or `enabled: false` to keep it inactive. Edit the Rule files yourself and run `specmoor validate` to check the migration.

Only enabled Rules compete for requests. Reconciliation checks disabled Rules even in relaxed validation modes. A missing Operation, a missing Fixture at a confined path, or an incompatible response produces an advisory. The watcher rechecks a missing Fixture when you create it. Invalid syntax, unsafe Fixture paths and unreadable files still prevent loading.

For example, add this Rule in `.specmoor/rules/waitlist.yaml` alongside the sample's `bookings.yaml`. Its higher priority selects `waitlisted` for flight `SM202`. Other valid bookings still use the original Fixture.

```yaml
version: 1
rules:
  - id: waitlist-sm202
    enabled: true
    operationId: createBooking
    priority: 10
    match:
      body:
        - path: "$.flight"
          exact: "SM202"
    response:
      status: 200
      body:
        status: waitlisted
```

Each response requires a `status` from 100 to 599. Supply at most one of `body`, `fixture` or `template`. Omit all three for an empty body.

#### Rule Matching, Precedence, Fixtures & Templates

- **Anchoring**: Specify either `operationId` or both `method` and `path`. If an **Operation** gains an `operationId` later, method/path bindings keep working and `specmoor validate` emits a migration hint.
- **Matching** requires all specified predicates to pass. Each `path`, `query`, `headers` or `body` (JSONPath) predicate uses exactly one of `exact` (string), `regex` (Go regexp) or `exists` (boolean). Omit `match` to match every request for the Operation.
- **Precedence**: Matching Rules on the same Operation are ordered by:
  1. Higher `priority` (default `0`)
  2. Higher count of normalized predicates
  3. Lexical filename in `rules/`
  4. Declaration order within the file
- **Fixtures**: Referenced relative to `.specmoor/fixtures/` and strictly confined inside that directory (including symlink resolution). Fixture bytes are pinned into each immutable **Snapshot**.
- **Templates**: `response.template` uses Go `text/template` with `.Request` helpers:
  - `.Request.Method`, `.Request.Path`, `.Request.Body`
  - `.Request.Header "Name"`, `.Request.Headers "Name"`
  - `.Request.Query "key"`, `.Request.QueryAll "key"`
  - Template functions: `toJson`, `jsonEscape`

### Request Pipeline and Validation

1. **Match the Operation.** Literal path segments take precedence over templates. An unknown path returns `404`. An unsupported method returns `405` with an `Allow` header.
2. **Validate the request.** SpecMoor limits the request body to 10 MiB in every mode (`413` if exceeded). Inbound checks cover parameters, media type, body schema and credential presence. SpecMoor does not verify credential authenticity.
3. **Select the response.** The highest-ranked matching Rule wins. Otherwise SpecMoor selects a Contract example or generates a response. The inbound mode governs `Accept` negotiation for the selected response.
4. **Validate the response.** SpecMoor checks the status, headers, media type and body against the Operation. A Rule's `validationMode` applies only to its response and static Reconciliation.
5. **Record history.** SpecMoor writes the response and releases the Snapshot lease before persisting the history entry.

When no Rule matches, use `Prefer: code=200, example=ready` to request a status and a named example from a Contract that defines them. `Preference-Applied` reports honored preferences. The bundled `GET /status` has a single unnamed example. Start the sample with `--ignore-examples=false` to see `"example"` instead of the generated `"ready"`.

For requests and Contract examples, an Operation override takes precedence over an explicit `--mode`, followed by the Service's `validation.mode`. For Rule responses and static Reconciliation, the Rule override takes highest precedence.

| Mode | Inbound Contract Violation | Rule or example response violation |
| --- | --- | --- |
| `strict` | Reject with `400`, `401`, `406` or `415` | Return `500` |
| `warning` | Record a warning and continue | Record a warning and serve the response |
| `disabled` | Skip Contract checks | Skip Contract checks |

Generated responses must pass validation in every mode. SpecMoor can synthesize JSON and scalar `text/plain` responses. Unsupported synthesis returns `501`. If all `1 + generation.maxRetries` attempts fail, SpecMoor returns `500` with `response-generation-failed`.

## Project Structure & Documentation

```text
cmd/specmoor/          # Cobra CLI for offline commands and HTTP serving
internal/
├── application/       # Service commands, Operation discovery, and reload coordination
├── config/            # service.yaml and rules/*.yaml loading, validation, upward discovery
├── inputs/            # Capture Service inputs and detect changes before activation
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
```

### Further reading

- [`DEVLOG.md`](DEVLOG.md) — Development history and verification log
- [`RELEASE_VERIFICATION.md`](RELEASE_VERIFICATION.md) — Recorded cross-build and native smoke test results

Separate local documentation, when available, includes `docs/spike/go-spike-report.md` for library behavior and benchmarks, `docs/GLOSSARY.md`, `docs/milestone-1-architecture-and-plan-3.0.md` and the decision records under `docs/adr/`.

### Roadmap

- **Milestone 1 (complete)** — Go Core Engine and CLI for a single **Service**.
- **Milestone 1.1 (complete)** — Offline Operation and Rule discovery, strict message validation, response generation, simulation, and creation of disabled Rules and independent Fixtures.
- **Milestone 1.5 (planned)** — Lightweight Go MCP server over `internal/application`.
- **Milestone 2 (planned)** — Local desktop GUI and multi-Service **Workspaces**.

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

Use a clean checkout of the revision you want to verify and the Go version in [`go.mod`](go.mod). From its root, run `make cross-build` to audit production and test dependencies and build five zero-CGO binaries stamped with [`VERSION`](VERSION). This replaces the generated binaries, notices and build log in `dist/`.

| Target | Binary in `dist/` |
| --- | --- |
| macOS arm64 | `specmoor-darwin-arm64` |
| macOS amd64 | `specmoor-darwin-amd64` |
| Linux amd64 | `specmoor-linux-amd64` |
| Linux arm64 | `specmoor-linux-arm64` |
| Windows amd64 | `specmoor-windows-amd64.exe` |

`dist/release-build.log` records the toolchain, build host, per-target checks, and binary build metadata. Ship the files and directory listed in [Third-party notices](THIRD_PARTY_NOTICES.md) with every binary. When upgrading Go or a dependency, review its current notice material and update `scripts/go-release-notices.txt` or `scripts/release-notices.txt` as applicable.

Run `sh scripts/test-cross-build.sh` to check failure handling and rebuild all five targets. The deliberate exit `17` tests a failed dependency listing. Check that the real build passes and the script exits `0`. Record SHA-256 checksums of the final binaries and check `--version` on matching hosts.

### Before each milestone release

Run [Release smoke tests](https://github.com/czen0002/spec-moor/actions/workflows/release-smoke.yml) on the exact commit you plan to tag. A push triggers this [workflow](.github/workflows/release-smoke.yml) only when the workflow file or [native smoke script](scripts/native-smoke.sh) changes.

1. Record the candidate SHA with `git rev-parse HEAD` in the clean checkout used for the build. Confirm the remote branch points to that SHA.
2. If there is no run for that commit, select **Run workflow** in GitHub Actions and choose the candidate branch. For a candidate on `main`, you can also use GitHub CLI.

   ```sh
   gh workflow run release-smoke.yml --repo czen0002/spec-moor --ref main
   ```

3. Match the run's head SHA to the candidate. Wait for macOS, Ubuntu and Windows to pass. Download each `native-smoke-*` artifact and check its `native-smoke.log` for both the file watcher and SQLite WAL test results.
4. Record the SHA, run and job links, and results in [RELEASE_VERIFICATION.md](RELEASE_VERIFICATION.md). Keep the logs with the build evidence. Hold tagging and publication until all three jobs pass on the candidate SHA.

To reproduce a job locally, run `make native-smoke` on macOS or Linux, or `sh scripts/native-smoke.sh` in Git Bash on Windows. The log is `dist/native-smoke.log`. Verify Rule and Fixture creation separately on each platform.

See [1.24.1 verification](RELEASE_VERIFICATION.md#1241-2026-12-29) for checksums, platform results and outstanding checks.

## License

SpecMoor is licensed under the [MIT License](LICENSE). Third-party dependency notices are listed in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).
