# pi v1.9.1 native parity evidence

Target pin: `85d8aa1104042064da11f68c1f77cbd931dbb769` (tag `v1.9.1`), an ancestor-descendant of v1.8.0 (`867444aa64f64a5dd69efe74a620530fa5fd37ea`). Scope: native Linux Go AI, Codemode, Durable and Schema behaviour.

## v1.8.0 → v1.9.1 delta (in-scope)

### Catalog
- pi-ai published catalog: chat 1666→1703, image 75→89, classifier 104→104.
- New provider: Google AI Ultra (`catalog/providers/google-ai-ultra.ts`).

### AI (packages/ai)
Changed test files: `context-overflow`, `fetch-option`, `openai-completions-tool-choice`, `providers`, `qwen-token-plan-models`, `radius-provider` (M); `google-ai-ultra-oauth`, `google-interactions-errors`, `google-interactions-replay`, `google-interactions` (A).
New source: `src/api/google-interactions{,,.lazy}`, `src/api/google-interactions-errors`, `src/providers/google-ai-ultra{,.models}`, `src/auth/oauth/google-ai-ultra`.

### Durable (packages/durable)
Changed test files: `codemode-describe`, `codemode`, `examples/21-subagent-foreground`, `harness-compaction`, `harness-generation-recovery`, `harness-input-entries`, `harness-prompt`, `harness-registry`, `harness-restart-failure` (M); `search` (D).
Source: `src/search.ts` removed; `src/harness/{compaction,generation,live,prompt,registry,submissions,types}`, `src/codemode/{codemode,describe,index}`, `src/env/index`, `src/tool-search/tool-search` changed.

### Schema (packages/schema)
No `src` or `test` changes — only CHANGELOG/package.json. All v1.8 schema native witnesses carry forward unchanged.

### Codemode (packages/codemode)
Changed test files: `declarations`, `sandbox` (M); `discovery`, `ranking` (A).
New source: `src/discovery.ts`, `src/ranking.ts`; `src/declarations`, `src/index`, `src/runtime/prelude-source` changed.

## Methodology
Reuses the v1.8.0 native witness base. Each changed pinned case gets a native witness or an explicit exclusion. Baseline must be red before porting a demonstrated difference; unchanged files inherit the v1.8 evidence after byte-identity verification.

## Native scope carry-forward (verified)

- 396 unchanged AI/durable/codemode test files are byte-identical between v1.8.0 and v1.9.1 → the v1.8 native witness base (8,556-assertion ledger + all v1.8 packets) carries forward for them.
- 321 unchanged AI/durable/codemode `src` files are byte-identical → runtime behaviour unchanged for those paths.
- All 254 Schema `src`/`test` files are byte-identical (0 changed) → every v1.8 schema native witness carries forward.

Therefore the v1.9.1 work is scoped to the changed paths only: the AI Google-interactions/Ultra additions, the Durable search removal + harness/codemode changes, and the Codemode discovery/ranking additions.
