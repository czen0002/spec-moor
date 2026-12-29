# Development log

## 1.24.1 (2026-12-29)

Resolved Milestone 1.1 final-review findings F01–F05 and the Unix publication race found during re-review (`9130c84`, `3522d50`).

- `rules init` and `fixtures generate` keep the selected Service directory open from discovery through publication. Previously, a replacement directory could receive another Service’s files. Keep `service.yaml` inside the configuration directory. Replace absolute or escaping symlinks with a local file or a relative link that stays inside it.
- Publication uses a verified file descriptor or handle so swapping a staging name cannot redirect a write. The Fixture still appears before the Rule. On failure, SpecMoor preserves files it cannot safely remove because deletion by name could remove another writer’s replacement. Inspect the relative paths on stderr before retrying.
- Strict inbound validation rejects malformed JSON, invalid UTF-8 and multiple JSON values even without a schema. Send one UTF-8 JSON value. `validate-request` now preserves method case, so use `GET` for a Contract that declares GET. Both strict commands report unresolved Operation overrides on stderr without changing JSON stdout.

For creation on macOS, keep the Service, `.local/` and destinations on one APFS volume. SpecMoor clones each file with `fclonefileat`, verifies the clone and retains a private copy under `.local/`. Success exits 0 and reports each retained path on stderr. These copies can contain response data. Keep them out of version control and remove them only after inspection when no writer is active.

Linux requires `O_TMPFILE` and exclusive hard links, with procfs at `/proc/self/fd` when descriptor-only linking is unavailable. Windows requires an exclusive rename by handle. Unsupported filesystems fail with exit 2. Existing Rule and Fixture formats are unchanged. No stored data conversion is required.

`make check`, `go vet ./...`, both audit and cross-build self-tests, and native watcher and SQLite WAL smoke tests passed after integration on macOS arm64 with Go 1.27.0. The native CLI reported `specmoor version 1.24.1`. All five release targets built with CGO disabled. Linux, Windows and macOS amd64 were cross-compiled only.

## 1.24.0 (2026-12-29)

Completed Milestone 1.1 with ticket 09, Scaffold disabled Rules and independent Fixtures (`b00bd74`, `30523e5`). All ten offline commands are now available for Contract discovery, message validation, response generation, simulation and Rule and Fixture management.

- Use `specmoor rules init <anchor>` to create a disabled Rule with an inline response. Add `--with-fixture` to publish a separate Fixture before the Rule. Preview the result with `simulate --enable-rule <id>` and edit the YAML to activate it.
- Use `specmoor fixtures generate <anchor>` to create a Fixture independently, even when existing Rules cannot load.
- Both commands require a Service and share `--status`, `--source` and `--seed` with `generate`. They validate the response strictly, check the selected Service directory and never overwrite existing files. A pair uses two separate writes. Check stderr for any residual file if the second write fails.

Ticket 09 requires no additional migration. When upgrading from before 1.17.0, add an unquoted `enabled: true` to each existing Rule to preserve its behavior, or `enabled: false` to keep it inactive. Run `specmoor validate` after editing.

`make check`, `go vet ./...` and the native watcher and SQLite WAL smoke tests passed on macOS arm64 with Go 1.27.0 after integration. `make cross-build` passed for all five release targets. The native CLI reported `specmoor version 1.24.0`.

## 1.23.0 (2026-12-28)

Completed Milestone 1.1 ticket 08, Publish new Service files without overwriting (`597bd49`, `91c6494`, `0cd79f8`, `a80c0e3`).

- The internal `inputs.Publish` function creates a single Fixture, a single Rule or a Fixture followed by its Rule. It checks both destinations before staging a pair and exposes each file only after writing and closing it.
- Publication uses exclusive hard links in verified Service directories. Existing entries survive competing writes. Publication fails safely if the filesystem lacks the required hard-link support.
- If Rule publication fails, the publisher checks the Fixture’s identity and contents before removing it. When ownership or contents are uncertain, it preserves the file and reports its relative path. The pair is not an atomic transaction.

Existing CLI commands and configuration formats are unchanged. No migration is required. Ticket 09 will add the scaffolding commands.

`make check` and `go vet ./...` passed on macOS arm64 with Go 1.27.0 after integration. The CLI reported `specmoor version 1.23.0`. Before integration, all 14 focused publication tests passed across ten race-detector runs, and the inputs tests compiled with zero CGO for all five release targets.

## 1.22.0 (2026-12-28)

Completed Milestone 1.1 ticket 07, Simulate one request with optional temporary activation (`903ac86`, `1ddb091`, `0941981`, `5ebe799`).

- Use `specmoor simulate <method> <path>` to preview one HTTP response from the Service files on disk. Pass `--contract <file>` to simulate with strict defaults and no Rules.
- Use `--enable-rule <id>` to enable one disabled Rule in memory before Reconciliation. Normal matching precedence applies, so another Rule can win. A preview leaves files, live Snapshots and history unchanged.
- Request a status or named example through the HTTP `Prefer` header. Text and `--format json` reports show the winning Rule or fallback source, validation outcomes, HTTP status, masked response headers and response body.

A completed simulation exits 0 even when the HTTP status is 4xx or 5xx. Blocking Reconciliation exits 1. Usage, loading and operational errors exit 2.

Existing commands and configuration formats are unchanged. No migration is required.

`make check` and `go vet ./...` passed on macOS arm64 with Go 1.27.0 after integration. The CLI reported `specmoor version 1.22.0` and ran both Flight Booking examples without changing the sample. A temporary Rule preview matched actual activation at seed 42. The CLI also distinguished validator failures from validated HTTP 500 responses.

## 1.21.0 (2026-12-28)

Completed Milestone 1.1 ticket 06, Generate one validated response (`f3e18a5`, `6e02949`, `175f35b`).

- Use `specmoor generate <anchor>` with an Operation ID or quoted method and path template. Select a standalone Contract with `--contract` or use Service discovery or `--config`. Generation skips Rules and Fixtures.
- Omit `--status` for automatic selection or request a specific status from 200 to 599. An exact, ranged or default declaration must cover the requested status.
- By default, `--source auto` prefers a Contract example unless the Service ignores examples. An invalid example triggers a warning on stderr and a fallback to schema synthesis. Use `--source example` to require a valid example or `--source schema --seed 42` for reproducible synthesis.
- Redirect the raw response bytes or use `--format json` for the body, Operation anchor, status, content type, actual source and effective seed when used.

Generation strictly validates the response, including required headers, before writing to stdout. Unsatisfied generation exits 1. Usage, loading and validator execution errors exit 2.

HTTP fallback behavior and configuration formats are unchanged. No migration is required.

`make check` and `go vet ./...` passed on macOS arm64 with Go 1.27.0 after integration. The CLI reported `specmoor version 1.21.0` and ran both Flight Booking examples without changing the sample. Repeated runs with seed 42 produced identical bytes, and `validate-response` accepted the generated booking.

## 1.20.0 (2026-12-28)

Completed Milestone 1.1 ticket 05, Validate individual requests and responses (`da49740`, `7b5db4a`).

- Use `specmoor validate-request <method> <path>` to check one request before Rule matching or response negotiation. Credential presence is required when declared by the Operation. `--skip-security` skips only that check.
- Use `specmoor validate-response <anchor> --status N` to check the supplied status, headers, media type and body against an Operation ID or quoted method and path template.
- Both commands enforce strict Contract validation even when the Service uses warning or disabled mode. Select a standalone Contract with `--contract` or use Service discovery or `--config`. Neither command loads Rules or Fixtures.
- Supply up to 10 MiB with `--body` as inline text, `@file` or `-` for stdin. Duplicate or malformed request Content-Type headers fail before the body is read.

Use `--format json` for a structured report. A passing check exits 0, a Contract Violation exits 1, and usage, loading or operational errors exit 2.

Existing commands and configuration formats are unchanged. No migration is required.

`make check` and `go vet ./...` passed on macOS arm64 with Go 1.27.0 after integration. The versioned CLI reported `specmoor version 1.20.0` and validated the Flight Booking request and response in text and JSON without changing the sample.

## 1.19.0 (2026-12-28)

Completed Milestone 1.1 ticket 04, List and inspect Rules (`31c70cf`, `afcda78`, `a6e860c`).

- Use `specmoor rules list` to see all configured Rules in filename and declaration order, including disabled and Orphaned Rules.
- Use `specmoor rules inspect <id>` to check the Operation binding, source file, Fixture reference, matcher locations and operators, and Reconciliation findings. Inspection omits predicate values, template source and payloads.
- Both commands discover a Service or accept `--config <dir>`. Use `--format json` for structured output. Warnings about competing Rules and unresolved Operation overrides go to stderr.

Inspection of a known Rule exits 0 even when it reports conflicts. Use `specmoor validate` to check whether conflicts block activation. Unknown IDs and load failures exit 2 without a partial inventory.

Existing commands and configuration formats are unchanged. No migration is required.

`make check` and `go vet ./...` passed on macOS arm64 with Go 1.27.0 after integration. The versioned CLI reported `specmoor version 1.19.0` and listed and inspected `booking-confirmed` in text and JSON without changing the Flight Booking sample.

## 1.18.0 (2026-12-28)

Completed Milestone 1.1 ticket 03, List and inspect Operations (`0a4f4b1`).

- Use `specmoor operations` to list Operations by path and method. Use `specmoor inspect <anchor>` with an Operation ID or quoted method and path template to see effective security requirements, request body media types and declared response keys.
- Pass `--contract <file>` to explore a read-only Contract and its local references independently of any nearby Service. Otherwise, discover the Service from the working directory or select it with `--config <dir>`.
- Count enabled and disabled Rules bound to each Operation without reading Fixtures. If Rule definitions fail to load, both commands still show Contract information and warn on stderr. With `--format json`, an unavailable Service count is `null`, a known empty count is `0`, and standalone output omits `ruleCount`.

Existing commands and configuration formats are unchanged. No migration is required.

`make check` and `go vet ./...` passed on macOS arm64 with Go 1.27.0 after integration. The versioned CLI reported `specmoor version 1.18.0` and inspected `createBooking` from the standalone Flight Booking Contract.

## 1.17.0 (2026-12-27)

Completed Milestone 1.1 ticket 02, Make activation explicit and keep disabled findings advisory (`31dc5c4`, `b05d58b`).

**Breaking change.** Previously, every Rule was active. Version 1 Rule files now require an explicit, unquoted YAML boolean `enabled` on each Rule. This lets developers keep drafts in a Service and check compatibility before changing live responses.

**Migration.** Add `enabled: true` to each existing Rule to preserve its behavior or `enabled: false` to keep it inactive. Keep `version: 1` and run `specmoor validate` after editing. SpecMoor does not rewrite user files.

- Exclude disabled Rules from matching and competing-matcher warnings. Keep syntax, unique IDs and safe Fixture paths mandatory for every Rule.
- Report disabled Orphaned Rules, missing Fixtures and incompatible responses as advisories in `validate`, `diff`, startup and reload. These findings do not increase the conflict count.
- Pin the first Fixture lookup for each path during compilation, including a missing file. Detect repairs before publishing a Snapshot and keep serving the last accepted Snapshot if reactivation fails.

`make check` and `go vet ./...` passed on macOS arm64 with Go 1.27.0 after integration. The versioned CLI reported `specmoor version 1.17.0`.

## 1.16.0 (2026-12-27)

Completed Milestone 1.1 ticket 01, Extract compiled Contract ownership (`d34a701`).

- Allow the application to load an explicit Contract and its local references even when a nearby Service has invalid configuration.
- Share defaults, Operation overrides, validation and generation between Contract-only loading and full Service loading. Only a full Service loads Rules and pins Fixtures.
- Compile each revision once. Release rejected candidates immediately and keep a displaced Snapshot usable until its last reader finishes.

Existing CLI commands and configuration formats are unchanged. No migration is required.

`make check` and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The versioned CLI reported `specmoor version 1.16.0`.

## 1.15.0 (2026-12-22)

Completed the Milestone 1 ticket 06 follow-up for OpenAPI 3.1 fallback responses (`544bc98`).

- Apply `dependentSchemas` to the containing object when the triggering property is present. Omit `writeOnly` fields before deciding which dependencies apply.
- Generate required array positions from `prefixItems` and use `items` for trailing elements, including nested arrays and constraints declared across `allOf` members.
- Verify repeatable response bytes for a fixed seed and safe `500 response-generation-failed` responses for unsatisfiable schemas in strict, warning and disabled modes.

Both new cases passed 20/20 seeds on the first attempt. The original 600 trials also passed on the first attempt.

`make check`, `go vet ./...` and the zero-CGO audit self-test passed on macOS arm64 with Go 1.27.0. The local CLI build reported version 1.15.0.

On 2026-12-25, [release verification](RELEASE_VERIFICATION.md#native-smoke-tests-for-1150) at `249ba2b` passed for all five zero-CGO builds, dependency audits and bundled notices. The binaries matched a clean build byte for byte. Native watcher and SQLite WAL checks passed on macOS arm64, Linux amd64 and Windows amd64. [GitHub Actions results](https://github.com/czen0002/spec-moor/actions/runs/51723990019)

## 1.14.0 (2026-12-22)

Completed Milestone 1 ticket 15, Build and verify the five release artifacts (`fa2317d`).

- Build versioned zero-CGO binaries for macOS and Linux on arm64 and amd64, and Windows on amd64. Audit production and test dependencies for every target.
- Bundle the MIT license naming Cheng Zeng and the notices for Go and 41 dependency modules.
- Record native watcher and SQLite WAL results in the [release verification report](RELEASE_VERIFICATION.md). The [GitHub Actions run](https://github.com/czen0002/spec-moor/actions/runs/51006013272) passed on macOS arm64, Linux amd64 and Windows amd64 before the version bump.

After the bump, all five 1.14.0 builds and dependency audits passed. `make check`, `go vet ./...`, both release verification scripts and `make native-smoke` passed on macOS arm64 with Go 1.27.0.

## 1.13.0 (2026-12-21)

Completed Milestone 1 ticket 14, Verify the five CLI commands end to end (`14ef2f5`).

- Implement `init`, `start`, `validate`, `diff` and `logs`. Verify the version flag, exit codes, typed JSON output and separation of command results from diagnostics.
- Initialize a Service without modifying the Contract or its referenced files. Preserve explicit startup flags across reloads.
- Verify that narrowing a response enum in a referenced schema leaves the active Snapshot serving requests. A fresh start, validation and diff each report the same Reconciliation conflict.
- Check masked query credentials, default omission of request and response bodies, and history filters. Suggest a file baseline when Git cannot supply a readable Contract.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0.

## 1.12.0 (2026-12-21)

Completed Milestone 1 ticket 13, Verify production parity and retire the spike (`6bb631a`).

- Fix inbound validation when an external schema references the root Contract. The Validator now uses the captured root index.
- Verify validation, generation, semantic diff, Reconciliation, Snapshot leases, reload after file replacement and SQLite WAL isolation. All 15 schemas passed on the first attempt for each of 20 seeds in both OpenAPI baselines.
- Record three 200 ms samples each for cold Contract compilation and warm request validation in the [spike report](docs/go-spike-report.md).
- Archive all 23 original files in `3efb61cdb9d6fd3448f5252e8e62a735d1f1b846` before retiring the spike. All 16 migrated Contract files match the archive byte for byte.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0.

## 1.11.0 (2026-12-20)

Completed Milestone 1 ticket 12, Reload a Service while preserving its active Snapshot (`2e8c9db`).

- Keep serving the active Snapshot and its pinned Fixture bytes when a reload fails. After a successful swap, let in-flight requests finish on their original Snapshot.
- Compare captured Contract revisions and run Reconciliation even when the Contract is unchanged or semantic diff is unavailable.
- Watch active and newly discovered dependencies so repairing a missing file alone can trigger recovery. Recheck inputs before activation, coalesce edits during evaluation and join reload work before shutdown.
- Preserve explicit startup flags, including zero and false. Warn when server or history settings change and apply them on restart.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. Linux and Windows amd64 zero-CGO cross-builds passed. Native Linux and Windows testing remains pending.

## 1.10.0 (2026-12-20)

Completed Milestone 1 ticket 11, Record and read bounded local history (`39923aa`).

- Record requests and Contract Violations in SQLite WAL. Preserve each direction's validation mode and the combined validation status. Read history through `ListLogs` while the Service runs.
- Mask known credentials and omit bodies by default. Opt-in capture keeps up to 64 KiB per direction and uses placeholders for binary payloads. Captured bodies can contain credentials echoed by a Rule.
- Write the HTTP response and release the Snapshot lease before persisting history. Give the write and pruning transaction one 500 ms budget. Roll back on failure and report a safe diagnostic.
- Enforce `history.maxEntries` before the Service starts listening and on every successful write. Remove associated violations when pruning requests.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. Linux and Windows amd64 zero-CGO cross-builds passed. Native Linux and Windows testing remains pending.

## 1.9.0 (2026-12-19)

Completed Milestone 1 ticket 10, Start a Service and serve through a Snapshot (`0a72193`).

- Run Reconciliation before binding the HTTP listener. Reject conflicting candidates and publish the actual bound address in the `listener-ready` event on success.
- Match the Operation before reading the request body. Enforce the 10 MiB limit in every mode and reuse the buffered bytes for inbound validation, Rule matching and template rendering.
- Apply outbound policy to Rule and fallback responses. Validate response headers and acknowledge only honored preferences.
- Keep each request's Snapshot leased until its handler exits. Allow 10 seconds for graceful shutdown, then cancel remaining requests. Release a replaced Snapshot after its last reader finishes.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The Windows amd64 zero-CGO cross-build passed. Native Windows testing remains pending.

## 1.8.0 (2026-12-19)

Completed Milestone 1 ticket 09, Report a Git-baseline diff with Rule impact (`b5c0e6f`).

- Prefer an existing baseline file. Otherwise discover the Git repository from the candidate Contract directory and pin the requested ref or `HEAD` once. Read the root Contract and local references from that commit, keeping symlink targets inside the repository.
- Compare and reconcile the same captured candidate. Link affected Rules to semantic changes and use the baseline Operation's method and path to suggest replacements for Orphaned Rules.
- Report the same conflict count as offline validation. Removing the response enum value `archived` produced zero breaking changes and one conflict. The Rule returning `active` remained valid.

Git baseline reads follow up to 40 symlinks per source. CLI formatting and exit codes remain for ticket 14.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The Windows amd64 zero-CGO cross-build passed. Native Windows testing remains pending.

## 1.7.0 (2026-12-19)

Completed Milestone 1 ticket 08, Compare captured Contract revisions (`2a2279b`).

- Compare captured local Contracts in memory. Skip semantic comparison when the digests match, reject non-local references and keep reports stable after files change on disk.
- Combine structural changes with backward-compatibility findings. Attribute shared schema and enum changes to every affected Operation and sort the report deterministically.
- Report original file, line and column coordinates for each side where the changed element exists. Retain the previous method and path of removed Operations for Orphaned Rule suggestions.

The pinned comparison parser can reject OpenAPI 3.1 references to boolean schemas inside an external file, such as `parts.yaml#/flag` when `flag` is `true`. In that case semantic comparison returns an error.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The Windows amd64 zero-CGO cross-build passed. Native Windows testing remains pending.

## 1.6.0 (2026-12-17)

Completed Milestone 1 ticket 07, Reconcile Rules before activation (`3a33606`).

- Check static Rule status, headers, media type and body offline using the same response validation as the runtime. Include empty bodies and pinned Fixtures.
- Check template syntax and response metadata before activation. Validate rendered bytes when a request supplies the template inputs.
- Count Orphaned Rules, blocking representation issues and strict Contract Violations together. Keep warning findings advisory and report independent status and header violations even when the representation is ambiguous.
- Preserve method/path bindings when an Operation gains an ID and suggest migration to that ID. Keep ID bindings when paths change. Suggest up to three ranked Operations for an Orphaned Rule when its original method and path are known. Rebinding remains manual.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The zero-CGO Windows amd64 cross-build also passed.

## 1.5.0 (2026-12-17)

Completed Milestone 1 ticket 06, Return a reproducible fallback response (`2a6da78`).

- When no Rule matches, choose a valid requested Contract example, then the singular example, then the first named example in lexical order. Record honored preferences and bypass examples when `ignoreExamples` is enabled.
- Generate deterministic JSON and `text/plain` scalar responses. Reuse the process seed across Service loads when the configured seed is zero.
- Strip nested `writeOnly` fields, repair numeric bounds and multiples with exact arithmetic, and enrich eligible string properties while respecting Contract constraints.
- Validate every generated candidate in all modes. Return `500 response-generation-failed` when retries are exhausted and `501 unsupported-response-media-type` for unsupported synthesis.

Some OpenAPI 3.1 schemas using `dependentSchemas` or `prefixItems` can still exhaust the retry budget even when a valid response exists.

All 15 regression schemas passed on the first attempt for 20/20 seeds in both OpenAPI 3.0.3 and 3.1.0. Fixed-seed bytes matched across 32 concurrent calls and three fresh processes.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The zero-CGO Windows amd64 cross-build also passed.

## 1.4.0 (2026-12-13)

Completed Milestone 1 ticket 05, Serve a matched Rule response (`bd03796`).

- Load versioned Rule files and reject duplicate IDs, invalid anchors, conflicting response sources and malformed expressions or templates.
- Match path parameters, repeated query and header values, and JSON body predicates. Rank Rules by priority, normalized predicate count, filename and declaration order. Warn when Rules on the same Operation have equal priority and identical normalized predicates.
- Confine Fixture reads to the Service's Fixture directory and pin the bytes once per file, including when Rules use different paths to the same file.
- Render inline, Fixture, template and empty responses. Keep inbound validation and `Accept` policy independent of Rule overrides. Return safe `500 template-render-failed` Problem Details on template execution errors.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The zero-CGO Windows amd64 cross-build also passed.

## 1.3.0 (2026-12-13)

Completed Milestone 1 ticket 04, Select and validate a response representation (`834a857`).

- Select the wire status separately from its exact, ranged or default Contract declaration. Honor Rule status and applicable status preferences.
- Negotiate `Accept` against the selected response using media specificity, quality weights and exclusions. Bodyless responses skip negotiation and omit `Content-Type`.
- Apply inbound and outbound validation modes independently. Strict mode reports an unacceptable representation as 406 and an outbound Contract Violation as 500.
- Validate status, headers and bytes through one Operation-scoped port for live and offline callers. Enforce outbound `writeOnly` properties and preserve external Contract locations in safe diagnostics.

When alternative schemas declare conflicting mappings for the same XML wire name, the decoder uses the first declaration.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The zero-CGO Windows amd64 cross-build also passed.

## 1.2.0 (2026-12-13)

Completed Milestone 1 ticket 03, Validate an inbound request against its Operation (`72963a5`).

- Match literal path segments before templates and decode each segment once. Return 404 for unmatched paths and 405 with sorted `Allow` methods for unsupported methods.
- Validate parameters, request bodies and credential presence before Rule matching. Apply the Operation override first, then the explicit CLI mode, then the Service default.
- Enforce inbound `readOnly` properties in OpenAPI 3.0 and 3.1 while accepting undeclared headers and schema-permitted extra fields.
- Report 400, 401 and 415 outcomes with safe Problem Details. Include JSON pointers, parameter locations and external Contract coordinates when available. Omit raw payloads and credentials.

`make check`, the zero-CGO audit self-test and `go vet ./...` passed on macOS arm64 with Go 1.27.0. The zero-CGO Windows amd64 cross-build also passed.

## 1.1.0 (2026-12-11)

Completed Milestone 1 ticket 02, Load and index a read-only Contract (`ba9af76`).

- Load OpenAPI 3.0 and 3.1 Contracts with local YAML and JSON references. Capture the exact source bytes and report attempted missing dependency paths through a typed error.
- Resolve Operations by ID or method and path. Preserve method and path bindings when an ID is added, and reject duplicate, whitespace-containing, or colliding IDs.
- Load Service configuration from an explicit directory or through upward discovery. Apply the documented defaults, preserve explicit zero and false values, reject duplicate Operation override aliases, and warn on unresolved overrides.

`make check` and the audit regression passed on macOS arm64 with Go 1.27.0. The zero-CGO Windows amd64 cross-build also passed.

## 1.0.0 (2026-12-10)

Completed Milestone 1 ticket 01, Bootstrap Go and the zero-CGO gate (`62464be`).

- Bootstrapped the Go 1.27.0 module with the planned dependency declarations and checksums.
- Added the configuration schema version check and copied all 16 OpenAPI 3.0.3 and 3.1.0 test Contract files byte for byte from the spike.
- Added `make check` for zero-CGO tests and build, native race tests, and the production and test dependency audit. The audit regression covers failed listings with empty output and disallowed CGO packages in both modes.

Verification passed on macOS 27.2.1 (`darwin/arm64`) with Go 1.27.0. The native race test used CGO and Apple clang 21.0.0 from the Xcode Command Line Tools.
