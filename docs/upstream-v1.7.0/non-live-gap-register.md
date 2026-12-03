# Non-live pi v1.7.0 gap register

Active source pin: `fb0fe823539f6d04850f6e34748c01f01f212e1f`. Evidence base: `ff2ba3978fad5c24a068605740703f5661c746a7`. The register mirrors the current partial/unmatched assertion rows. Only the Codemode and Schema dispositions changed from the preceding checkpoint.

## Coverage baseline

- Direct scoped assertion sites: **8,556** across **311** files.
- Statuses: **4,352 mapped**, **3,910 partial**, **294 unmatched**.
- Inventory: **324/324 files explicitly represented**.
- Zero-direct live/helper files: **13**.
- Live-provider execution is excluded from this register; deterministic provider HTTP/SSE fixtures remain executable.

## Primary gap classes

| Class | Partial/unmatched rows | Disposition |
| --- | ---: | --- |
| alternate-engine | 1,782 | executable offline or explicitly bounded excluded |
| ai-offline | 960 | executable offline or explicitly bounded excluded |
| durable-sqlite | 521 | executable offline or explicitly bounded excluded |
| host-worker-process | 313 | executable offline or explicitly bounded excluded |
| credential-live | 258 | executable offline or explicitly bounded excluded |
| implementation-adaptation | 160 | executable offline or explicitly bounded excluded |
| schema | 80 | executable offline or explicitly bounded excluded |
| javascript-identity | 75 | executable offline or explicitly bounded excluded |
| codemode | 37 | executable offline or explicitly bounded excluded |
| heap-boundary | 18 | executable offline or explicitly bounded excluded |

## Gortex navigation anchors

- AI: `go-ai/inference/inference.go::Stream`, `go-ai/registry.go::Stream`, provider and transports packages.
- Durable: `go-ai/durable/session.go::Session.Snapshot`, `go-ai/durable/session.go::Session.taskSnapshotView`, `go-ai/durable/task_scheduler.go::taskScheduler.run`, `go-ai/durable/context_read.go::Session.contextView`, `go-ai/durable/session_failure.go::sessionStorage.Snapshot`.
- Codemode: `go-ai/durable/codemode_runtime.go::CodemodeDelivery`, `go-ai/durable/codemode_source.go::ParseCodemodeSource`, `go-ai/durable/codemode_remote.go::RemoteCodemodeSandbox.Start`.
- Schema: `go-ai/schema_validation_compile.go::CompileJSONSchema`, `go-ai/schema_validation_external_resources.go::prepareStandaloneSchemaValue`, `go-ai/schema_validation_formats.go::configuredSchemaFormats`.

## Zero-direct files

- `packages/ai/test/abort.test.ts`
- `packages/ai/test/classifier-images-live.test.ts`
- `packages/ai/test/empty.test.ts`
- `packages/ai/test/google-thinking-disable.test.ts`
- `packages/ai/test/image-tool-result.test.ts`
- `packages/ai/test/images.test.ts`
- `packages/ai/test/interleaved-thinking.test.ts`
- `packages/ai/test/openai-responses-tool-result-images.test.ts`
- `packages/ai/test/pre-generation-error.test.ts`
- `packages/ai/test/responseid.test.ts`
- `packages/ai/test/tokens.test.ts`
- `packages/ai/test/tool-call-without-result.test.ts`
- `packages/ai/test/unicode-surrogate.test.ts`

## Machine-readable register

The exact 4,204 partial/unmatched assertion rows are indexed in [non-live-gap-register.tsv](non-live-gap-register.tsv). Each row retains ledger, source ID, line, status and source-adaptation note. The TSV is an inventory aid, not an assertion pass claim.

## Validation rule

A row may become mapped only after its exact source assertion is represented through a real public or production-adjacent native path, the unchanged native baseline is recorded, and the focused native control passes without weakening the source contract. Live credentials do not upgrade evidence. Explicit implementation or host boundaries remain partial/unmatched until a justified native equivalent exists.
