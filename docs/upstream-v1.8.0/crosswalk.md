# v1.8.0 changed-path crosswalk

The [crosswalk](crosswalk.tsv) accounts for all 59 changed upstream test paths, 54 runtime source paths and 11 catalog inputs at pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The native checkpoint is `649600f6c9628cdaf32f2b595edd9953823a1d07`. The ledger closes the review of this delta; the listed gaps remain.

| Role | Paths | Mapped | Partial | Unmatched | Out of scope |
| --- | ---: | ---: | ---: | ---: | ---: |
| Changed test | 59 | 22 | 13 | 2 | 22 |
| Runtime source | 54 | 23 | 13 | 0 | 18 |
| Catalog input | 11 | 8 | 3 | 0 | 0 |

These are path counts. A mapped row credits only the assertions in `verified_scope`, with named Go witnesses and a packet that explains the upstream cases. A partial row credits its `verified_scope` and gives the omitted boundary. An unmatched row has no exact witness for the changed case. Out-of-scope rows include test-runner-only changes, live provider cases and source-specific engines or adapters; porting those was outside the native gate. Neither an upstream pass nor a passing Go package counts as a mapping by itself. Unchanged paths and the historical v1.7.0 assertion ledger contribute no counts here.

The checked [inventory](test-inventory.tsv) pins 329 test files and distinguishes changed paths from unchanged ones. The full [path disposition](upstream-disposition.tsv) also lists documentation, package support, test support, dependencies and paths outside the four-package comparison. [Pinned inputs](inputs.json) and the [dependency packet](provider-deltas.md) tie the version and lock comparison to the four published archives. The [catalog audit](native-catalogs.md) verifies all 1,845 public records, independent of live provider listings.

## Remaining verification boundaries

These dispositions describe `649600f6`. The later [native OpenRouter packet](native-openrouter.md) records the new typed personalisation and raw-list mapping evidence without changing the historical counts.

- The two unmatched changed tests are `openrouter-user-models.test.ts` (its mixed typed personalisation fixture) and `sqlite-storage.test.ts` (Node's statement compile-count assertion). The source driver test skipped on Node 22; a prior Node 26 run observed four recompiles. Native scans read adopted state and do not use that prepare-count path.
- JSONL, Chord Store, Cloudflare adapters, WASM and Node worker lifecycle, and native Windows shell transport are outside the verified Go implementation. Local Workerd and Linux-hosted originals establish only their own behaviour. The exact 12-megapixel Workerd image exceeds Go's existing resample scratch cap.
- Native task names remain nonempty, and the 20,000-deep one-commit ownership case exceeds the Go write scope. The native tests preserve indexed identity checks, SQLite rollback and `synchronous=FULL` without changing those limits.
- OpenRouter's raw endpoint discovery is separate from the published selectors and exact request routes. Live OAuth, cache, provider and image-classification cases, hosted CI and release gates did not run. The separate Gortex graph-risk block from the Codemode packet has not been cleared by these tests.

## Check the ledger

```sh
bun run docs/upstream-v1.8.0/inventory.ts "$PI_ORACLE" --check
bun run docs/upstream-v1.8.0/check-crosswalk.ts
bun run docs/upstream-v1.8.0/catalog-diff.ts "$PI_AI_170_ARCHIVE" "$PI_AI_180_ARCHIVE" --check
PI_AI_NPM_TARBALL_URL="file://$PI_AI_180_ARCHIVE" make check-model-regeneration
```

The crosswalk checker verifies the exact path sets, required boundaries, evidence links and witness names. It does not execute the witnesses. Packet links record the original runs and scope; test-only descriptions are separate from receipts of executed native checks.
