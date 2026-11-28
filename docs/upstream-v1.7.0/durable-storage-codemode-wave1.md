# Durable storage/Codemode originals, SQLite parity and foreign boundaries

Scope: the 17 pi v1.7.0 Durable and Codemode-facing originals owned by the `parity-wave1-durable-storage` lane, pinned at `fb0fe823539f6d04850f6e34748c01f01f212e1f`. The native baseline is `cf4520bda26f70ca68648a697ca5ee96fa5b4012`.

## Original byte verification and execution

The source checkout at `/work/port-lanes/.schema-equal-v170-source` remained detached at the exact tag and clean. Every owned test matched its selected Git blob and the SHA-256 values in `durable-storage-codemode-wave1.jsonl`.

Node 26.13.0 and Vitest 4.1.12 ran the unchanged originals. The 15 normal Durable files passed 361 tests; `provider-session-cache-e2e.test.ts` and `system-order-cache-e2e.test.ts` each skipped their one credential-gated E2E case. The two Worker files passed 38 tests. The runs used `NODE_OPTIONS=--max-old-space-size=650` and the shared `/work/port-lanes/.v170-focused-verify.lock`.

The first combined command used the repository root as Vitest's working directory and failed in setup because the Durable config resolved `test/setup-document-retention.ts` below the root. The rerun from `packages/durable` used the package configuration without copying or editing any original. The two Worker files used `test-workers/vitest.config.ts` and the same byte-verified checkout.

## Native SQLite comparison

The [assertion ledger](assertions/durable-storage-codemode-wave1.jsonl) records 137 cases and 501 direct assertion sites across all 17 originals. The Session, checkpoint, migration, historical snapshot, table ownership, retention, publication and wake assertions map through the production SQLite storage path. Native tests keep commit/publication cancellation, strict JSON ownership, task-conversation ownership, terminal settlement, reopen, retention and read-after-write fences. Alternate IndexedDB, JSONL, MemoryStorage and Cloudflare Durable Object implementations remain foreign supplemental observations. Their original runs are retained as evidence about upstream; they do not establish native parity.

`TestV170SearchUnicodeTokens` and `TestV170SearchUnicodeRanking` translated the portable assertions from `search.test.ts`. The unchanged native tokenizer failed every non-ASCII vector before the fix. `search.go` now normalises to NFC, segments Unicode letters and combining marks by script, and applies the pinned CJK and Thai boundaries. The exact original vectors pass without a JavaScript runtime, ICU or CGO dependency. English BM25 weighting, singular forms, stop words and identifier ranking stay on the existing path.

The pinned image-fitting assertions already had native production-path coverage in `durable/tools`: fitting, omission, byte and dimension caps, EXIF orientation, format conversion, declared MIME correction, ownership and the fit-images extension. The Photon `WebAssembly.Module` constructor shape and JavaScript extension import remain foreign host boundaries.

## Focused native result

Go 1.27.3, `CGO_ENABLED=0`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, and `GOFLAGS=-p=1` ran the focused SQLite, document, search, image, table, retention, wake and Codemode selectors. The final pre-commit selector passed in 13.262 seconds. The broad exploratory selector found two pre-existing fixture failures (`task record input is absent`) outside the new source change; they are not relabelled as parity and are excluded from the focused evidence until the fixture contract is reconciled separately.

The receipt establishes scoped comparison evidence only. It is not full package acceptance, live-provider replay, acceptance profiling, hosted CI or publishing authority.

## Engine and host boundaries

- IndexedDB, JSONL and MemoryStorage test their own engines, recovery journals and browser or file primitives. They are `supplemental` foreign boundaries, not native backends.
- Durable Object SQLite tests exercise `workerd` schema-prefix and eviction/alarm host hooks. Equivalent persistent SQLite, migration, reopen and wake semantics use native paths; Worker API identity is `partial` or `unmatched`.
- Codemode's WASM-module argument and lazy JavaScript package import are host/module-loader boundaries. Native QuickJS execution and durable settlement remain covered separately.
- TypeBox's compile-time inference is a TypeScript projection. Native runtime schema validation and detached argument ownership cover the executable contract.
- Provider-session and system-order E2E cases skipped without credentials in the original run. The lane adds no fabricated live result.
