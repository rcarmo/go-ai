# v1.10.0 native assertion register

The [release inventory](README.md) pins the source and archives. The rows below record completed native slices and open contracts. They do not count assertions in unchanged files.

## AI

| Pinned case | Native result |
| --- | --- |
| Published catalogue, GPT-6.3 Astra, and Qwen Token Plan | The old generator refused the new structure hash. The updated Go generator and public comparator matched all 1,885 records. Astra checks cover thinking ranges, pricing and cache metadata. `TestV1100QwenThinkingToggleAndBudget` passed against regenerated models without an adapter change: toggle off, 8,192-token budget for medium toggle-only thinking, no budget alongside effort, and no off level for the specified GLM models. |
| `anthropic-claude-code-tool-names.test.ts` | `TestV1100AnthropicClaudeCodeToolNames` was compile-red before the option and factory. Local HTTP/SSE verifies the default, provider and request opt-outs, explicit request precedence, unchanged API-key naming, tool history and reply mapping, and independent OAuth system identity. |
| `src/utils/version.ts` and release manifest | `TestOfficial1100DefaultIdentityVersion` and `TestIdentityPublicHelpersUpstream` failed with the old version and passed after the update. Explicit application identities and Codex session headers retain their existing behaviour. |
| `memory-helpers.ts` and the changed streaming teardown | JavaScript garbage-collection helper. It does not change the pinned streaming wire format or Go's cleanup contract. |

AI receipts are under `/persistent/go-ai/evidence/pi-v1100-ai/` and `/persistent/go-ai/evidence/pi-v1100-catalogue/`. The provider-focused shuffled suite ran with network access limited to loopback. Live Anthropic OAuth and provider requests did not run.

## Open contracts

- Codemode: pending namespace dispatch and captured discovery, deterministic replay, longest namespace prefix, and tool precedence over a namespace.
- Durable: selected extension namespace declarations, late tool binding, persisted waiting and restart, `pi.tool` v5 and nested structured results.
- Schema: fresh Go corpus run against the 254 byte-identical inputs.
