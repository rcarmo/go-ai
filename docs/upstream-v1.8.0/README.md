# pi v1.8.0 native port

The active target is official [pi v1.8.0](https://github.com/earendil-works/pi/releases/tag/v1.8.0), `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The comparison base is official v1.7.0, `fb0fe823539f6d04850f6e34748c01f01f212e1f`, an ancestor of v1.8.0. The previously verified Go baseline is `5399ce5e7019b4fdeffadacd7146d6f23d6568c6`; its [v1.7.0 verification log](../upstream-v1.7.0/README.md) is historical evidence.

## Pinned inputs

The four source manifests and `package-lock.json` match the pinned Git bytes. Each of the four npm archives matched the registry's SHA-512 integrity value; its embedded name and version matched the source manifest. [Input fingerprints](inputs.json) record the exact URLs, SHA-256 values, and registry integrity strings. All four manifests declare version `1.8.0` and Node `>=22.19.0`.

- [Changed paths](upstream-changes.tsv): 2,314 entries, including 1,301 additions, 1,003 modifications, five deletions, and five renames.
- [Changed-path disposition](upstream-disposition.tsv): 54 runtime source and 11 catalog inputs in AI, Codemode, Durable, and Schema, plus tests, package support, and other release changes.
- [Test inventory](test-inventory.tsv): 329 pinned test files; 59 test paths changed. Inventory rows do not inherit v1.7.0 coverage.

```sh
bun run docs/upstream-v1.8.0/inventory.ts "$PI_MIRROR" --check
```

The mirror must contain the official v1.7.0 and v1.8.0 tags at the recorded commits. Use `--write` to regenerate the TSV reports. The command checks data and inventory bytes; it does not run tests.

## Catalog delta

The [full-record delta](catalog-delta.tsv) compares the verified official npm archives. It checks the SHA-256 of every provider payload against its package manifest before comparing complete records grouped by kind, provider and ID. Changes in arrays, nulls and optional field presence are retained. The generated Go catalogs were not changed at this checkpoint.

| Kind | v1.7.0 | v1.8.0 | Added | Removed | Changed |
| --- | ---: | ---: | ---: | ---: | ---: |
| Chat | 1,701 | 1,666 | 42 | 77 | 155 |
| Image | 74 | 75 | 7 | 6 | 12 |
| Classifier | 83 | 104 | 23 | 2 | 6 |

```sh
bun run docs/upstream-v1.8.0/catalog-diff.ts "$PI_AI_170_ARCHIVE" "$PI_AI_180_ARCHIVE" --check
```

The [catalog counts](catalog-counts.json) also record both provider manifest fingerprints. Use `--write` to reproduce both reports.

## First upstream originals

The selected pinned tests ran under Node 26.13.0 and Vitest 4.1.12 with only loopback networking. The Codemode shadowing selection passed 12 tests (four declarations across three backends; 156 other cases filtered). AI `overflow.test.ts` and `retry.test.ts` passed all 120 tests. Oracle dependencies came from the pinned npm lock, with install scripts disabled and explicit Schema, Telemetry and Codemode builds.

The [first runtime batch](first-runtime-batch.md) adds the upstream-to-Go crosswalk and results. Its originals passed 245 cases overall, and the full shuffled Go suite, vet and Staticcheck passed on `7800d675`. The Go catalogs remain unchanged.

## Durable SQLite v3

[SQLite v3](sqlite-v3.md) upgrades source-layout stores to plain-text indexes and preserves FULL sync, read-only legacy projection and native frame-only files. The focused and full offline Go suites, vet and Staticcheck passed on `f6adc1d3`.

## Durable Session identities

[Session identities](session-identities.md) records the verified request-ID, document-key, kind and recoverable-read cases. The full offline suite, vet and Staticcheck passed on `b5c188a8`. The receipt notes the remaining Go kind/filter constraints.

## Durable Codemode nested output warnings

[Truncation and replay](codemode-truncation.md) passed the full shuffled offline Go suite, vet and Staticcheck at `f2e40d4b`. The earlier deadline failures did not reproduce in a focused baseline/candidate comparison or on that full rerun.

## Durable view and observer lifetime

[Observer lifetime](view-observer-lifetime.md) records the conversation and document lifetime fix, absent-conversation diagnostic and last-detach race. The full offline suite, vet and Staticcheck passed on `8214d0c3`.

[Synchronous task-graph observation](task-graph-observer.md) covers the graph arm, including acquisition-only cancellation, shared readonly revisions and registry-only blocked-reason updates. The full offline suite, vet and Staticcheck passed on `1dc15c87`.

## Durable directory flush and shell transport

[Directory flush](environment-flush.md) records the verified directory-handle contract, the Windows cross-build and the shell transport boundary. The full offline suite, vet and Staticcheck passed on `72c4b058`. The Windows Git Bash/MSYS route is not implemented by Go's local environment.

## Durable image preparation and model projection

[Image preparation](image-preparation.md) records declared-MIME re-encoding, the native encode order and the SQLite projection controls. The full offline suite, vet and Staticcheck passed on `d3356bb3`.

[Image processor lifetime](image-lifetime.md) records the verified Node and local Workerd originals, native ownership and cancellation, and the 12-megapixel fixture that exceeds Go's resample scratch budget. The native runtime is unchanged.

## Remaining Durable changes

[Storage and scheduler deltas](durable-deltas.md) records empty document kinds and explicit-empty scans, the fixed-clock sleep control, and the timing-only and backend-specific dispositions. The full offline suite passed on `f112024a`; vet and Staticcheck passed after test-only cleanup at `36a3c7fa`.

## OpenRouter image routing

[OpenRouter image routes](openrouter-image-routes.md) records the route split, 31 pinned originals, loopback witnesses and full-record checks for the 75-model v1.8.0 image catalog. The full offline suite passed on `c60497cd`; the tighter assertions, vet and Staticcheck passed on `0c9d29fa`.

## Provider and dependency changes

[Provider and dependency changes](provider-deltas.md) records the verified identity and classifier auth changes, the remaining AI test dispositions and the pinned dependency comparison. The full offline suite, vet and Staticcheck passed on `b13d3ff0`.

## Native catalogs

[Native catalog regeneration](native-catalogs.md) records the single v1.8.0 snapshot, 1,845 matching public records, built-in classifier routing, the alias and removal audit, and the full offline gate on `860110b2`.

## Changed-path crosswalk

[Changed-path crosswalk](crosswalk.md) lists the evidence and limits for all 59 changed test paths, 54 runtime paths and 11 catalog inputs. Its path counts do not extend the older assertion ledger.

## Native OpenRouter catalog gaps

[Native OpenRouter catalogue parity](native-openrouter.md) records the assertion-level witnesses for mixed typed personalisation and parsing raw endpoint lists, including cache isolation and metadata ownership. The full offline suite, vet and Staticcheck passed on `96e6a99e`.

## Native Durable identities and scans

[Native Durable identities and scans](native-durable-identities.md) records baseline-green empty task kinds, standalone document addresses, and cursor continuation across a read-only reopen. It also measures native scan allocations without equating them to a Node driver's statement cache.

## Native resource boundaries

[Native resource checks](native-resource.md) record the bounded 12-megapixel resize and the atomic refusal of the upstream-sized ownership transaction. The full offline suite, vet and Staticcheck passed on `5df44cef`.

## Native Schema

[Native Schema verification](native-schema.md) records the unchanged pinned inputs, 208 revalidated named witnesses and 4,213 corpus vectors.

## Native assertion register

[Native changed-path assertions](native-assertions.md) revisits all 13 partial and two unmatched paths without changing the historical crosswalk. The rest of the 329-file audit remains open.

## Independent Codemode review

[Native Codemode coverage and the Gortex review](native-gortex.md) records execution of all five flagged production files. The settled graph review still reports BLOCK.

## Native parity decision

[Native parity decision](native-parity-decision.md) records the verified in-scope contracts, explicit exclusions, residual gaps and the acceptance gate on `05fefa36`.

## Broader assertion register

[Broader native assertion register](native-broad-register.md) consolidates the carry-forward evidence for the 270 unchanged pinned files and the v1.8 changed-path witnesses.

## Open release gaps
- **Durable runtime:** the 20,000-deep one-commit ownership workload has not been mapped at upstream scale. Node prepare-count and other backend-specific cases are outside the native gate.
- **AI:** OpenRouter raw listing inputs and the published selectors now have separate native checks. Live retrieval of listings, live authentication and other credential-gated provider cases have not run.

Live credentials, alternate engines, hosted CI, and release gates were not run.
