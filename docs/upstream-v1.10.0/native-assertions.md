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

## Codemode

`TestV1100PendingNamespaceHostDispatch` began compile-red. It now checks direct and deterministic QuickJS dispatch, the longest declared namespace, segment-wise case and punctuation matching, precedence for a captured tool, unchanged flat enumeration, and refusal outside the declared namespaces. `TestV1100CodemodePendingStart` and `TestV1100CodemodePendingDiscovery` verify the standalone Go worker's serial and parallel delivery, the connecting note, search coverage and named namespaces from a captured start. The QuickJS regression suite and the Durable v1.9.1 compatibility selectors passed.

The QuickJS runtime fingerprint advances with the guest and host change. The existing identity fence still refuses to replay a saved run under different guest semantics. A standalone host can pass pending namespaces; the harness's automatic late binding is a separate slice.

## Open contracts

- Schema: fresh Go corpus run against the 254 byte-identical inputs.

## Durable pending tool tasks

The harness captures extension namespace declarations in Codemode starts. Missing calls can reach only a declared pending prefix; resumed tasks resolve exact or unique aliases among currently callable tools under that prefix. An intent records the resolved tool name before effects. The first wait saves its 60-second deadline in the task memo, and registry publication wakes the task without extending the deadline. `pi.tool` v5 records whether an executed nested tool declared structured output, so a tool arriving after script start can still return a structured value.
