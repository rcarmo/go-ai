# v1.9.1 native assertion register

Pin: `85d8aa1104042064da11f68c1f77cbd931dbb769`. Carry-forward base: all unchanged v1.8 native witnesses (396 test + 321 src + 254 schema files byte-identical). This register maps the changed in-scope paths.

## AI

| Pinned case | Native disposition |
| --- | --- |
| `google-interactions.test.ts` (new): step/thought/function_call SSE stream → one message; reasoning summary + signature; tool-call reassembly; usage split (input/cacheRead/output/reasoning); premature close → error; stateless request body (thinking_level, no temperature) | **New native provider needed** (`google-interactions` API). Red-to-green. |
| `google-interactions-replay.test.ts` (new): replay the model's own signed thought before its function call; `skip_thought_signature_validator` for foreign-model calls | **New native replay contract**. Red-to-green. |
| `google-interactions-errors.test.ts` (new): `classifyGoogleInteractionsError` — allowance text, quota violation, sanitized text, long/short Retry-After, reset formatting, final/retryable classification | **New native error classifier**. Red-to-green. |
| `google-ai-ultra-oauth.test.ts` (new): sign-in state mismatch refusal; code exchange with client id/secret; DPoP proof with nonce + local-clock-ahead retry; Unpaid Services notice | **New native OAuth (DPoP)**. Red-to-green. |
| `radius-provider.test.ts` / `providers.test.ts` / `qwen-token-plan-models.test.ts` (M): radius default model `balanced`→`deepseek-v4.1-flash`; catalog assertions | **Catalog regeneration** (v1.9.1 archive) + existing radius native tests follow. |
| `fetch-option.test.ts` (M): reject custom fetch for Bedrock with exact message, no fallback call | Verify existing `TestSourceV160FetchOption` covers; add Bedrock rejection witness if absent. |
| `context-overflow.test.ts`, `openai-completions-tool-choice.test.ts` (M): minor edits | Confirm existing v1.8 witnesses still satisfy. |

## Codemode

| Pinned case | Native disposition |
| --- | --- |
| `discovery.test.ts` (new): `discover`, `codemodeSection`, `offeredToolsLine`, catalog/tool types | **New native discovery contract.** Red-to-green. |
| `ranking.test.ts` (new): `rankDocuments` term relevance + limit | **New native ranking.** Red-to-green. |
| `declarations.test.ts`, `sandbox.test.ts` (M) | Re-evaluate against embedded QuickJS engine. |

## Durable

| Pinned case | Native disposition |
| --- | --- |
| `harness-compaction`, `harness-generation-recovery`, `harness-prompt`, `harness-registry`, `harness-restart-failure`, `harness-input-entries`, `codemode`, `codemode-describe` (M) | Re-evaluate each against native harness/scheduler. |
| `examples/21-subagent-foreground.ts` (M) | Example fixture; check native equivalence. |
| `search.test.ts` (D) | Removed; ensure Go has no dangling search dependency. |

## Schema

0 `src`/`test` changes → all v1.8 schema witnesses carry forward unchanged.

## Catalog regeneration prerequisite

The v1.9.1 pi-ai archive uses schemaVersion 6 with a new structureHash `fffdd46708195f34f74be45d3caf696839100600c13cb194c66622d9896f4165` and 44 files. The generator in `cmd/generate-models/main.go` must accept this manifest (currently only up to v1.8.0) before regeneration can run.
