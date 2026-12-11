# pi v1.9.1 native parity evidence

Target pin: `85d8aa1104042064da11f68c1f77cbd931dbb769` (tag `v1.9.1`), a descendant of v1.8.0 (`867444aa64f64a5dd69efe74a620530fa5fd37ea`). Scope: native Linux Go AI, Codemode, Durable and Schema behaviour. The [clean-checkout gate](verification.md) passed on `4b785726`. See the [deep-ownership follow-up](deep-ownership.md) for large SQLite task batches.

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
No `src` or `test` changes. The [Schema check](check-schema.sh) compares all 254 inputs with the pin before rerunning the conformance driver.

### Codemode (packages/codemode)
Changed test files: `declarations`, `sandbox` (M); `discovery`, `ranking` (A).
New source: `src/discovery.ts`, `src/ranking.ts`; `src/declarations`, `src/index`, `src/runtime/prelude-source` changed.

## Evidence and scope

The v1.8.0 Go implementation and receipts are the baseline. A byte comparison found 396 unchanged files under the AI, Durable and Codemode test directories (including fixtures), 321 unchanged `src` files and 254 byte-identical Schema source and test files. Matching bytes allow reuse of the source and prior original-run evidence. They do not prove that the current Go runtime passes the new pin. Changed dependencies and behaviour exercised through unchanged tests remain in scope.

The [assertion register](native-assertions.md) records the release delta, native witnesses and source-only evidence. Windows, Node-only APIs and worker lifecycle, Chord, JSONL, Cloudflare and Workerd fall outside the Linux Go scope. Credential-gated provider calls run separately.

## Published catalog

The [catalog regeneration check](../../scripts/check-model-regeneration.sh) accepts the exact v1.9.1 archive. Its SHA-256 is `83a9c4503dc4f46e427513bc80be7b63d00f4c1f7f465fbd9d307c6253745d75`. The schema-v6 manifest describes 44 provider files and has SHA-256 `df1839016573039a13b4d2500cbeab5bd4ae5771c85fa301407e892df6476840`. All four npm archives matched their registry SHA-512 integrity values and package name/version.

The offline comparator matched all 1,896 public records: 1,703 chat, 89 image, and 104 classifier. The three generated Go files matched exactly. The negative controls detected changes to Bedrock compatibility, image-output pricing and classifier names. Radius publishes `deepseek-v4.1-flash` in place of `balanced`; the Qwen Team catalog no longer lists `MiniMax-M2.5`, `glm-5` or `kimi-k2.5`. The four `google-ai-ultra` rows use the Go Interactions adapter. OAuth requires the host application's approved Google Desktop client; no client credentials ship with the port.
