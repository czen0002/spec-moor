# SpecMoor Go focused technical spike

## Executive verdict

| Check | Verdict | Evidence |
| --- | --- | --- |
| Bidirectional validation | **Go with adapter work** | The HTTP validator enforced the tested request and response constraints, status codes, and bearer/API-key presence in both versions. SpecMoor must negotiate `Accept` and normalize Contract Violation diagnostics. |
| Schema and semantic generation | **Go with validation and fallback** | Seeded output was byte-identical across processes. Three attempts still left two exclusive-bound failures per version. A bounded integer fallback recovered all four. The renderer also needs direction-aware filtering. |
| Semantic diff | **Go with oasdiff** | Oasdiff detected all fixture edits in the structural diff and attributed the shared change to both affected Operations. What Changed surfaced the path additions and removals while omitting the external schema edits. |
| Pure-Go runtime plumbing | **Go on the tested host** | The zero-CGO suite and build passed. SQLite allowed a write during an open read snapshot. A parent-directory watch detected a write, a file replacement, and a subsequent write. |

## Original evidence archive

The archive commit preserves the standalone spike module and all sixteen source Contract files. Its 23 blobs match the original files byte for byte. The GitHub links resolve once the commit is published to origin. From a checkout containing the commit, inspect a file or extract all evidence to a temporary directory. [Archive commit](https://github.com/czen0002/spec-moor/commit/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846) · [Archived files](https://github.com/czen0002/spec-moor/tree/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike)

```sh
archive=3efb61cdb9d6fd3448f5252e8e62a735d1f1b846
git show "$archive:spike/validation_test.go"
archive_dir=$(mktemp -d)
git archive "$archive" spike | tar -x -C "$archive_dir"
```

## Environment and pinned versions

Go `go1.27.0 darwin/arm64` on macOS 27.2.1 (26B131), Apple M5. The tests used a standalone module with `GOWORK=off` and Go caches under a writable temporary directory. Pinned module versions below come from [go.mod](https://github.com/czen0002/spec-moor/blob/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike/go.mod). License names come from the downloaded versions' license and notice files.

| Direct module | Version | License |
| --- | --- | --- |
| `github.com/pb33f/libopenapi` | `v0.43.2` | MIT |
| `github.com/pb33f/libopenapi-validator` | `v0.16.5` | MIT |
| `github.com/oasdiff/oasdiff` | `v1.42.0` | Apache-2.0 |
| `github.com/getkin/kin-openapi` | `v0.153.0` | MIT |
| `github.com/brianvoe/gofakeit/v7` | `v7.18.11` | MIT |
| `github.com/fsnotify/fsnotify` | `v1.10.1` | BSD-3-Clause |
| `modernc.org/sqlite` | `v1.64.0` | BSD-3-Clause, with upstream SQLite public-domain code and bundled third-party notices |

| Indirect license | Pins |
| --- | --- |
| MIT | `github.com/basgys/goxml2json v1.1.1-0.20231018121955-e66ee54ceaad`, `github.com/buger/jsonparser v1.6.1`, `github.com/dustin/go-humanize v1.1.0`, `github.com/lucasjones/reggen v0.0.0-20200904144131-37ba4fa293bb`, `github.com/mattn/go-isatty v0.0.24`, `github.com/ncruces/go-strftime v1.1.0`, `github.com/tidwall/gjson v1.20.6`, `github.com/tidwall/match v1.2.0`, `github.com/tidwall/pretty v1.3.1`, `github.com/tidwall/sjson v1.2.11`, `github.com/wI2L/jsondiff v0.7.2`, `github.com/yargevad/filepathx v1.0.0` |
| Apache-2.0 | `cloud.google.com/go v0.123.0`, `github.com/go-openapi/jsonpointer v1.0.2`, `github.com/pb33f/go-yaml v0.2.0`, `github.com/pb33f/jsonpath v0.8.5`, `github.com/pb33f/jsonschema/v6 v6.0.3`, `github.com/pb33f/ordered-map/v2 v2.3.2`, `github.com/santhosh-tekuri/jsonschema/v6 v6.0.3`, `go.yaml.in/yaml/v3 v3.0.6`, `go.yaml.in/yaml/v4 v4.0.0`. The YAML packages carry additional upstream libyaml notices. |
| BSD-3-Clause | `github.com/bahlo/generic-list-go v0.2.0`, `github.com/google/uuid v1.6.0`, `github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec`, `golang.org/x/net v0.62.0`, `golang.org/x/sync v0.25.0`, `golang.org/x/sys v0.49.0`, `golang.org/x/text v0.44.0`, `modernc.org/libc v1.80.1`, `modernc.org/mathutil v1.7.1`, `modernc.org/memory v1.12.1`. The modernc libraries ship additional upstream notices. |

The oasdiff pin is Apache-2.0, which corrects the MIT license description in ADR-0001. The pinned diff libraries have permissive licenses. Redistributing the oasdiff-backed binary entails preserving applicable Apache-2.0 license and notice material alongside other dependency notices.

Run from `spike/`:

```sh
export GOWORK=off
go version
CGO_ENABLED=0 go test -v ./...
CGO_ENABLED=0 go test -count=1 -v -timeout=2m ./...
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go test -run '^$' -bench BenchmarkContract -benchtime=200ms -count=3 ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o /tmp/specmoor-spike-linux-amd64.test
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -c -o /tmp/specmoor-spike-windows-amd64.test.exe
```

All four Contracts under [testdata](https://github.com/czen0002/spec-moor/tree/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike/testdata) built with libopenapi. Each version has a v1 and v2 root YAML Contract, separate parameter and response YAML files, and a JSON schema file with relative references. The recursive `Node` is tested through a finite nested HTTP response and through rendering.

## 1. Bidirectional validation and error locations

[TestValidation](https://github.com/czen0002/spec-moor/blob/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike/validation_test.go) sends real `http.Request` and `http.Response` objects through the library with format assertions enabled. Outcomes matched in 3.0.3 and 3.1.0.

| Direction | Input or policy | Observed in both |
| --- | --- | --- |
| Request | Valid JSON, including `note: null`, repeated `tags` query keys with `form/explode`, UUID header, cookie, and both credentials | Accepted |
| Request | Missing `label` or `secret`, wrong body type, invalid enum or regex | Rejected |
| Request | Invalid path integer, query array enum item, header UUID, or cookie pattern | Rejected |
| Request | Valid body labeled `Content-Type: text/plain` | Rejected as `requestBody/contentType` |
| Request | `Accept: application/xml` when only JSON is declared | Accepted by validator. SpecMoor needs a negotiation check. |
| Request | Missing bearer or API key in an AND requirement | Rejected by default and with the tested presence callback. Accepted with `WithoutSecurityValidation()`. |
| Request | Valid value for a `readOnly` property | Default accepts it. Strict mode with `WithStrictRejectReadOnly()` rejects it. |
| Response | Valid 200, omitting the required-on-request `writeOnly` property | Accepted |
| Response | Wrong field type, missing required field including required `readOnly` field, or undeclared 201 | Rejected |
| Response | Valid value for a `writeOnly` property | Default accepts it. Strict mode with `WithStrictRejectWriteOnly()` rejects it. |
| Response | Positive and negative controls for recursive children, numeric bounds, length, array size, nullability, `oneOf` with and without discriminator, `anyOf`, `allOf`, and email/UUID/date-time | Valid instances accepted and invalid instances rejected |

Verbatim 3.0.3 request Contract Violation for an undeclared media type from the verbose test:

```json
{"message":"PUT operation request content type 'text/plain' does not exist","reason":"The content type 'text/plain' of the PUT request submitted has not been defined, it's an unknown type","validationType":"requestBody","validationSubType":"contentType","specLine":17,"specColumn":9,"howToFix":"The content type is invalid, Use one of the 1 supported types for this operation: application/json","requestPath":"/members/7","specPath":"/members/{id}","requestMethod":"PUT"}
```

The return type is `(bool, []*errors.ValidationError)`. The pinned [validator Go API](https://pkg.go.dev/github.com/pb33f/libopenapi-validator@v0.16.5/errors) exposes these fields:

| Struct | Fields and observed fidelity |
| --- | --- |
| `ValidationError` | `Message`, `Reason`, `ValidationType`, `ValidationSubType`, `SpecLine`, `SpecCol`, `HowToFix`, `RequestPath`, `SpecPath`, `RequestMethod`, `ParameterName`, `SchemaValidationErrors`, `Context`. Error samples identify the method and matched path template. The adapter can attach `operationId` from the matched Operation. There is no structured filename field. |
| `SchemaValidationFailure` | `Reason`, `InstancePath`, `FieldName`, `FieldPath`, `KeywordLocation`, `Line`, `Column`, `ReferenceSchema`, `ReferenceObject`, `ReferenceExample`, `OriginalJsonSchemaError`, `Context`. The response type error included `["display"]`, `$.display`, `/properties/display/type`, and `got number, want string`. The nested array case included `["children","0","name"]`. Missing required fields reported the parent instance and the property in the reason. Query enum failure used a synthetic `[item]` segment. Header and cookie failures omitted instance segments. |
| `OriginalJsonSchemaError` | `SchemaURL`, `InstanceLocation`, `ErrorKind`, `Causes`. The external response type error exposed a `file:` URI ending in `/schemas.json#/Member`. Its outer coordinates were 42:5 and its failure coordinates were empty. Walking the schema context to the `display` type node and looking up its origin in the libopenapi index resolved `schemas.json:52:17` in both versions. |

For RFC 9457, map real body `InstancePath` segments to escaped JSON Pointers. Keep parameter name and location as separate fields. Carry a safe reason and attach the Operation from the route match. Use resolved source nodes for the optional Contract filename, line and column. The raw error also carries submitted values and schema text, so build a safe projection for Problem Details. Test output shows synthesized parameter pointers and absent coordinates, so those fields need case-specific handling. [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457.html)

## 2. Generation validity and determinism

[TestGeneration](https://github.com/czen0002/spec-moor/blob/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike/generation_test.go) used example-free schemas, one initial renderer seed per trial (1–20), up to three attempts on that seeded renderer, canonical Go JSON encoding, and HTTP response validation for every candidate. Each cell gives first-attempt passes → passes by the third attempt, out of 20 trials.

| Construct | 3.0.3 | 3.1.0 |
| --- | ---: | ---: |
| Regex with exact length | 20 → 20 | 20 → 20 |
| Integer min/max and exclusive minimum | 16 → 18 | 8 → 18 |
| String min/max length | 20 → 20 | 20 → 20 |
| Array min/max items and item enum | 20 → 20 | 20 → 20 |
| Enum | 20 → 20 | 20 → 20 |
| Email, UUID, date-time formats | 20 → 20 | 20 → 20 |
| Nullable string / string-and-null type array | 20 → 20 | 20 → 20 |
| `oneOf` without discriminator | 20 → 20 | 20 → 20 |
| `oneOf` with discriminator | 20 → 20 | 20 → 20 |
| `anyOf` | 20 → 20 | 20 → 20 |
| `allOf` | 20 → 20 | 20 → 20 |
| Recursive Node with optional children included | 20 → 20 | 20 → 20 |
| Semantic object before enrichment | 20 → 20 | 20 → 20 |
| External Member schema, default validator | 20 → 20 | 20 → 20 |
| External Mirror schema, default validator | 20 → 20 | 20 → 20 |

- The renderer emitted `2`, failing `exclusiveMinimum`, in both versions. Bounds took 26 attempts in 3.0.3 and 39 in 3.1.0, including six and nineteen retries respectively. Emitting `3` after the third rejection recovered 2/2 in each version, yielding 20/20. The fallback only implements the fixture's small integer range.
- Seed 1 rendered the recursive case as `{"children":[],"name":"Coluber"}`. Nullable generation emitted strings in all 20 trials per version. Independent validator controls verified that `null` is accepted.
- All 20 raw Member candidates in each version contained the `writeOnly` property `secret` and failed the strict direction check. Removing it yielded 20/20 strict-valid candidates per version.
- Seeded gofakeit enrichment used a length-checked email, a pattern- and length-checked first name, a phone number constructed to match the Australian pattern, and a choice from the allowed currency enum. Enriched responses passed 20/20 per version. Seed 1 yielded:

```json
{"currency":"AUD","email":"antoniotowne@wang.biz","firstName":"Zachary","phoneNumber":"+61815239340"}
```

[TestSeedAcrossProcesses](https://github.com/czen0002/spec-moor/blob/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike/generation_test.go) launched four fresh processes with identical Contracts and seed 42. All 96 comparisons matched byte for byte against process one, including 90 renderer and 6 enriched comparisons. The test uses `SchemaRenderer.SetSeed` and `gofakeit.New(seed)` on local instances. Seed 1 also rendered a date-time of `2025-01-01T12:00:00Z`. Determinism is established for these fixtures, module pins, and the tested platform.

## 3. Semantic diff and Reconciliation

[TestSemanticDiff](https://github.com/czen0002/spec-moor/blob/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike/diff_test.go) passed the same v1/v2 files per version to `libopenapi.CompareDocuments` and to `load.NewSpecInfo` with kin-openapi origin tracking, then `diff.GetWithOperationsSourcesMap` and `checker.CheckBackwardCompatibility`. Both versions gave the same semantic results. The oasdiff Go integration guide describes its resolved-reference input. [Oasdiff Go integration guide](https://github.com/oasdiff/oasdiff/blob/main/docs/GO.md)

| Fixture change | What Changed | Oasdiff |
| --- | --- | --- |
| Add `GET /health`, remove `GET /legacy` | Path added and removed. Removal marked breaking. | Path added and removed. Removal has a breaking checker finding with method and `readLegacy`. |
| Move `/listing` → `/directory` with stable `listMembers` | Removal plus addition. | Removal plus addition. Removal is breaking for HTTP clients and retains `listMembers`. |
| Move `/summary` → `/overview` without an ID | Removal plus addition. | Removal plus addition. Removal is breaking and has an empty `OperationId`. |
| Response `display` string → integer | Omitted. | Structural change and breaking checker finding for `updateMember`. |
| Response enum drops `archived` | Omitted. | Structural enum deletion. The checker emitted no breaking finding for this response restriction. A previously configured Rule returning `archived` still needs revalidation. |
| Add required request `region` | Omitted. | Structural change and breaking `new-required-request-property` finding. |
| Shared external `Badge.value` string → integer | Zero modified path items and zero component changes. | Breaking findings on `shared/value` for `readMirror` and `updateMember`. Both have original and revised JSON source locations. Sorting by Operation anchor yields a stable list. |
| Breaking total | 3 path removals. | 7 findings, comprising 3 path removals, 3 response type changes, and 1 required request property. |

Verbatim What Changed record and oasdiff checker record from the 3.0.3 run:

```json
{"breaking":true,"change":4,"changeText":"object_removed","context":{"originalLine":33,"originalColumn":3},"original":"/listing","property":"/listing"}
{"BaseSource":{"file":"testdata/3.0.3/v1/schemas.json","line":95,"column":9},"RevisionSource":{"file":"testdata/3.0.3/v2/schemas.json","line":98,"column":9},"Attributes":null,"Id":"response-property-type-changed","Args":["shared/value","type","string","integer","200"],"Comment":"","Disclaimers":null,"Details":"","Level":3,"Operation":"GET","OperationId":"readMirror","Path":"/mirror"}
```

What Changed reuses the libopenapi model and has a one-call API. Oasdiff adds a second parser and a separate checker pass. `go list -deps` counted 7 distinct non-standard-library modules for the libopenapi package and 14 for the oasdiff `load`, `diff`, and `checker` packages, including each backend's own module. These are package dependency counts for the compared APIs. Choose **oasdiff** for its cross-file detection, source locations, and Operation attribution.

[TestReconciliation](https://github.com/czen0002/spec-moor/blob/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike/diff_test.go) indexed Operations by `operationId`, with method plus path as fallback. The `listMembers` Rule followed the stable ID to `/directory`. The `readLegacy` Rule and the Rule bound to `GET /summary` became Orphaned Rules. Existing `readMirror` and `updateMember` Rule payloads failed validation against v2. Preserve stable ID bindings independently of wire compatibility. Require explicit rebind for Orphaned Rules and validate affected Rule payloads against the candidate Contract before activating a snapshot.

## 4. Pure-Go build, runtime and timing

[TestWAL and TestWatch](https://github.com/czen0002/spec-moor/blob/3efb61cdb9d6fd3448f5252e8e62a735d1f1b846/spike/runtime_test.go) ran natively with `CGO_ENABLED=0`. The on-disk database returned `wal` and a concurrent writer committed while a reader held a snapshot. The open reader saw 0 rows before and after the write. A fresh read saw 1. The parent-directory watch saw `WRITE`, then `REMOVE` + `CREATE` on the target during the atomic replacement, then another `WRITE` on the replacement. The test also verified the bytes after replacement.

| Check | Result |
| --- | --- |
| `CGO_ENABLED=0 go test`, verbose and uncached runs | Passed on Darwin arm64. The worker test runs inside the subprocess test. |
| `CGO_ENABLED=0 go build ./...` | Passed on Darwin arm64. The spike package imports the libraries and the test binary exercises them. |
| `go test -c` with zero CGO | Compiled Linux amd64 and Windows amd64 test binaries. Runtime tests ran on the native Darwin build. |
| `BenchmarkContract/cold-parse-index-3.1` | Three 200 ms samples at 6.27, 20.71, and 15.49 ms/op. Each operation rereads the root, creates a document, builds the index and model, and releases it. OS filesystem cache is shared. |
| `BenchmarkContract/warm-request-3.1` | 577, 367, and 330 µs/op. Includes synthetic request construction with a reused validator. |

The package and test dependency list reported no `.CgoFiles` with CGO disabled. These are local sanity timings. Runtime watch event sequences, SQLite behavior, and timing were observed on macOS.

## Milestone 1 adapter implications

| Adapter | Implication |
| --- | --- |
| `internal/contract` | Build the libopenapi model with the root location and resolve local files as part of the read-only Contract. Retain source nodes and a stable Operation index for diagnostics and Reconciliation. Build candidate snapshots independently so a failed parse or reconciliation can preserve the Last-Known-Good snapshot. |
| `internal/validation` | Reuse a validator per Contract snapshot. Set format, direction, and security options deliberately, and apply SpecMoor's response negotiation policy for `Accept`. Normalize diagnostics and attach matched Operation and resolved source context before constructing strict-mode Problem Details. |
| `internal/specdiff` | Keep oasdiff and kin-openapi private to the adapter. Consume structural changes alongside checker severity. Sort affected Operation anchors and apply SpecMoor's Rule rebinding policy separately. |
| `internal/generator` | Follow response precedence and use local seeded instances for the schema renderer and semantic faker. Filter directionally, validate every candidate, bound retries, and normalize exclusive numeric bounds for fallback. Surface a generation failure if no candidate passes. |
| `internal/persistence` | Use on-disk SQLite WAL with a bounded busy timeout and short read transactions. Watch the parent directory and reload from the replaced Contract path after filesystem events. |

The spike exercised synthetic Contracts, one WAL writer and one reader, and local filesystem changes. It leaves sustained load, full release-platform runtime coverage, and end-to-end snapshot activation to Milestone 1.

## Phase 4 production parity and retirement

The production checks ran with Go 1.27.0 on macOS 27.3 (26C62), `darwin/arm64`, Apple M5 with 10 logical CPUs and 24 GiB of RAM. The sixteen migrated files match the original archive files byte for byte. The production adapter tests load and compare all four migrated Contracts with their local references. [Migrated Contracts](../testdata/contracts)

| Check | Production evidence |
| --- | --- |
| Validation | `TestInboundSafeContractViolations` and `TestResponsePortChecksWireStatusHeadersAndBody` verify directional rejection, permitted extra headers and properties, escaped pointers, named parameter locations, and external `schemas.json` origins in both OpenAPI versions. `TestMigratedRequestSchemaCanReferenceTheRootContract` verifies the original PUT workload, a wrong type at `/note`, and inbound rejection at `/auditID`. |
| Negotiation | `TestNegotiateSelectedResponse` verifies that `q=0` excludes the representation, media offered for another status is unavailable, and bodyless 204 and 304 responses skip negotiation. |
| Generation | `TestFallbackGenerationRegressionAcrossTwentySeeds` ran seeds 1–20 for each of Pattern, Bounds, Length, Items, Enum, Formats, Nullable, OneOf, Discriminator, AnyOf, AllOf, Node, Semantic, Member, and Mirror. In each version every schema passed 20/20 on the first attempt and 20/20 overall. Bounds outputs were integers strictly above 2 and at most 6. Member outputs omitted `secret`. `TestFixedSeedFallbackMatchesAcrossCallsAndProcesses` verified byte equality for seed 42 across 32 concurrent calls and three fresh processes. |
| Diff and Reconciliation | `TestCompareCapturedSharedSchemaChanges` verifies shared attribution and exact external source coordinates in both versions. `TestCompareMigratedContractRevisions` verifies the migrated Operation changes and seven breaking changes in each revision pair. `TestDiffReconcilesTheCapturedCandidateAfterAnIsolatedEnumNarrowing` verifies the `archived` Rule conflicts and the `active` Rule validates with zero breaking classifications. |
| Rule binding | `TestDiffRetainsRuleBindingWhenAnOperationGainsAnID` verifies that the old method/path binding remains valid and reports a migration hint. `TestReconcileMigratedContractBindings` verifies that `listMembers` remains valid after the move to `/directory`, and `GET /summary` produces an Orphaned Rule with ranked suggestions in both versions. |
| Snapshot leases and reload | `TestHolderKeepsDisplacedSnapshotUntilLastLease` verifies release after the last lease. `TestStartReloadsAfterReconciliationRejectsChangedFixture` serves the previous Snapshot after a strict conflict, activates a repaired candidate, and lets the in-flight request finish on its original Snapshot. `TestReloadRechecksNewInputsAndCoalescesPendingWork` verifies the candidate recheck and reload coalescing. |
| Watcher and WAL | `TestStartTracksFixtureTargetAfterItsDirectoryIsReplaced` verifies reload after atomic replacement and a subsequent direct write to the replacement. `TestWatcherRequestsRescanAfterOverflow` verifies full rescan after overflow. `TestHistoryPrunesBeforeReadinessAndOnCommit` verifies WAL mode and observes the old view on an open reader while a writer commits. A fresh reader sees the committed row. |

The warm benchmark exposed a cross-file reference that returned to the root Contract. The external index could map that reference before the root index existed. The adapter now supplies the root index on those mapped references so the schema compiler can use the captured Contract.

From the repository root, run the production verification gates, log per-schema counts, and reproduce the benchmarks.

```sh
make check
CGO_ENABLED=0 go test -count=1 -v -run '^TestFallbackGenerationRegressionAcrossTwentySeeds$' ./internal/adapters/libopenapi
CGO_ENABLED=0 go test -run '^$' -bench 'BenchmarkContract/(cold-parse-index-3.1|warm-request-3.1)$' -benchmem -benchtime=200ms -count=3 ./internal/adapters/libopenapi
```

The cold case compiles the migrated OpenAPI 3.1 v1 Contract, including its Operation index and Validator, and releases all compiled resources each iteration. The operating system file cache is shared. The warm case compiles once and times synthetic request construction, Operation matching and adapter validation with the reused Validator.

| Benchmark | Sample | Iterations | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: |
| `cold-parse-index-3.1` | 1 | 33 | 6,900,981 | 7,794,121 | 97,713 |
| `cold-parse-index-3.1` | 2 | 36 | 6,539,006 | 7,785,550 | 97,683 |
| `cold-parse-index-3.1` | 3 | 36 | 6,582,656 | 7,781,111 | 97,696 |
| `warm-request-3.1` | 1 | 23,464 | 10,222 | 21,398 | 258 |
| `warm-request-3.1` | 2 | 23,325 | 10,268 | 21,405 | 258 |
| `warm-request-3.1` | 3 | 23,571 | 10,179 | 21,425 | 258 |

The archive's links were verified against local Git objects before retiring the 23 live spike files. The extracted archive passed `GOWORK=off CGO_ENABLED=0 go test -mod=readonly -count=1 -timeout=2m ./...` from its `spike/` directory.

After retirement, `make check` passed the uncached zero-CGO suite, zero-CGO build, uncached race suite, and dependency audit. All sixteen migrated Contract files were verified again after the spike directory was removed.
