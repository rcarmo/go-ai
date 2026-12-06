# Native parity decision at pi v1.8.0

Tested commit: `05fefa369cee08f2edad8bdf4023b44b3525f4c6` on `main`. Target pin: pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`.

## Verified in-scope native contracts

The native Linux Go stack is verified against the pin for the public behaviours listed below. Each carries a passing witness (documented in the packets referenced) and the final integration gate.

- **AI — OpenRouter typed runtime.** API-key and OAuth catalog views preserve image/classifier rows across chat personalisation; legacy cache refreshes do not erase typed rows; typed results and credential-scoped caches are detached. [`native-openrouter.md`](native-openrouter.md).
- **AI — OpenRouter raw listing parsing.** `BuildOpenRouterCatalog` maps absent, chat-only, direct-only and dual endpoint lists, decision metadata, separate image pricing, aliases and malformed/oversize refusal without fetching or replacing built-ins.
- **AI — OpenRouter image routes and shared cost/wire helpers.** Route split (`openrouter-chat-images`/`openrouter-images`), `finiteNonNegative`, `parseOpenRouterError`, `applyOpenRouterReportedCost` (non-BYOK, BYOK total, component fallback, incomplete accounting) and `isOpenRouterModel` are pinned by native tests (`TestReportedCostMainContract`, `TestModelAndCatalogueProvenanceMain`). [`native-assertions.md`](native-assertions.md).
- **AI — Published catalog integrity.** All 1,845 public records (1,666 chat, 75 image, 104 classifier) match the pinned archive and regenerate deterministically; negative controls pass.
- **Durable — identities and scans.** Blank task kinds execute and persist as SQLite `TEXT`; keyless standalone documents are distinct from family members; NUL/lone-surrogate refusal and family-key normalization; cursor continuation across read-only reopen with order/limit changes. [`native-durable-identities.md`](native-durable-identities.md).
- **Durable — SQLite v3 migration.** Plain-text index migration, rollback for encoded NUL/lone surrogate, full sync, legacy and read-only/frame-only compatibility. [`sqlite-v3.md`](sqlite-v3.md), [`native-assertions.md`](native-assertions.md).
- **Durable — observability.** Synchronous task-graph observer (publish/end/failure/queued-cancellation/release), view observer lifetime, detach-only retention, absent-conversation refusal.
- **Durable — image processor.** Bounded 12-megapixel Lanczos fit within the unchanged 64 MiB scratch cap, cancellation, malformed-input burst isolation and returned-byte ownership. [`native-resource.md`](native-resource.md).
- **Durable — environment.** Directory flush, same-handle open/fsync/close, pre-abort, and nonblocking file/missing/FIFO refusal; POSIX long/multiline shell control.
- **Codemode.** Embedded engine local lexical shadowing (`TestGuestLocalBindings`), truncation, replay, tool revocation and coverage of all five flagged truncation files. [`native-gortex.md`](native-gortex.md).
- **Schema.** All eight test files byte-checked unchanged; 208 named native witnesses and 4,213 corpus vectors revalidated with `Check`/`Explain` agreement and no unexpected differences. [`native-schema.md`](native-schema.md).

## Excluded (not native parity claims)

Windows; Node/`node:sqlite`-specific behaviour (statement prepare-counts, worker/process lifecycle); Chord store; JSONL storage; Cloudflare/Workerd adapter execution and WASM instance/trap/idle lifetime; exact external codec byte identity; per-provider JavaScript method identity, object identity, `WeakRef` collection and TypeScript-only static inference.

## Residual gaps (explicit, not claimed)

- The 20,000-deep one-commit ownership workload is refused atomically by the native write bound at the 257th task write; it is recorded as an explicit non-verified workload, not a successful mapping.
- The broader 329-file assertion register remains open; the changed-path register and Schema corpus are complete within scope.
- The Gortex independent graph gate still reports `BLOCK` from its own file-risk rules; the coverage import parsed 25,204 profile segments but enriched zero symbols, and the pasted-diff `APPROVE` was explicitly stale. No new line-level finding; the graph gate is a tool limitation, not a runtime defect.
- The credential-gated live native Go provider matrix (OAuth, provider caches, live thinking events/characters, live listing retrieval) has not run: no credentials are configured. These remain separate, opt-in and redacted.

## Acceptance evidence

- Full shuffled offline suite (seed 42), `make vet` and Staticcheck v0.8.2: `full=0 vet=0 staticcheck=0` on `05fefa36`. Receipts: `pi-v180-final-gate/{go-full,vet,staticcheck,gate-result}.log`.
- Clean-clone verification on `05fefa36`: 307 focused passes, 40 opt-in skips, 0 failures; pin/crosswalk checks and all 1,845 catalog records match and regenerate. Receipt: `pi-v180-final-gate/fresh-runtime.log`.
- This decision does not claim cross-backend parity. Merge/push/release are governed by the repository workflow and were performed only as explicitly requested.
