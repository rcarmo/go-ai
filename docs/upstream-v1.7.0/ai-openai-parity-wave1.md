# v1.7.0 AI OpenAI parity, wave 1

## Pinned originals and original execution

The isolated pi source was the official v1.7.0 checkout `fb0fe823539f6d04850f6e34748c01f01f212e1f`. Every owned test below matched both its pinned Git blob and SHA-256 before execution. The native comparison began at clean `cf4520bda26f70ca68648a697ca5ee96fa5b4012` on `port/parity-wave1-ai-openai`.

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `github-copilot-anthropic.test.ts` | `ed843ffe125d0896fc9fbfa71ab487f12924ff82` | `3de14b93eab2b7f948c5baeead2702dd0def290e536784cf31f212ddbc7b75cd` |
| `github-copilot-request-size-overflow.test.ts` | `500331bb7eb3ab095f2a5a7c1155da501193e845` | `d69bb071c12aec23a5a70e9ee4c5ffc14ce125996ce3c445e54edbd73f1a36a7` |
| `openai-codex-cache-affinity-e2e.test.ts` | `7e55c7a8ee4345a742c63cf607415a4fe62143ed` | `ce22f73c19dceac13dd38a35d635c341fe882cb3f27128c5aa14fe100941663d` |
| `openai-codex-stream.test.ts` | `3b46bbfe9905e5fa4cd97719319347fac976842d` | `cd8a382e23197b5b0baaeddc1950ccb3c675ac72d5f73ce0160d14d64f01eb5f` |
| `openai-completions-cache-control-format.test.ts` | `63add84476229eb521f940f76fe9ae114f98dbf5` | `fa9cf13c76fc50736273d05bb2f23671b2fcdef4ef0b0ee154f9f24758b165d3` |
| `openai-completions-non-null-assistant-content.test.ts` | `1ed264a5d452ea4c545456417f8bea20e8e43fc2` | `dcd62e004d994185e3e6d0b8ece7a0859465973072eea06685b7d15839a84455` |
| `openai-completions-prompt-cache.test.ts` | `98ad31c7988643f0b4159d22f3757c68125dff00` | `276535dc7e725b031e734fd3595cb644e1728a7e12520e0bf0aa8274c7fe8a01` |
| `openai-completions-provider-stream-event.test.ts` | `bc7415f4a4f47c94cf5663cd1995fc1a145d5d89` | `758b563c74ec4f529a5a3c897da4c0b951d33d92da3a3a349778474b80b23c44` |
| `openai-completions-raw-stop-reason.test.ts` | `1095780fdc80a5ed2f6f51505b1d8a38b5717a60` | `203aa3e315a647e33f50286025ef0fd0b7c4aa82e65e1776ba21f723edd6acfc` |
| `openai-completions-reasoning-details.test.ts` | `7dd3c8f9f443d33007f65a347ec32abe6cc0d50b` | `aed54c62e1745582ecc69d994bbdc4d7adf12f574ecbd5f053e256464a6fda7e` |
| `openai-completions-response-model.test.ts` | `5139bd54d2e7d035f315c6de9c90aa987abcd0c2` | `9657044e00ef3a46bf1c60b69afc876ad6b88827c3d1cb278cd3db2fc5ae214b` |
| `openai-completions-retry.test.ts` | `b4b34637eb7e7a8c84d7315ec8c9fb459b2fdf55` | `dbbc87cd0f014b25f511f5d0912436e2320e311544b37b3ba034153ee11f5b4d` |
| `openai-completions-thinking-as-text.test.ts` | `e203175f209e5ef88b7073b4df522a2f3a485be1` | `2d8a28901775fd509435e7051cb0074e8cd8cbc6955ed56f235e95f62e5fdd8a` |
| `openai-completions-thinking-token-budget.test.ts` | `3f5cfa4ea5dc743f55b76d264c1667768b548352` | `8e01f02a1ea71d8f658924f4c6aa32cde9fc1205dcc2d9a4d693490cba9fac92` |
| `openai-completions-tool-result-images.test.ts` | `aa5ccc698dc9e01321f3f850cc964f78856df4d0` | `aa61195696e59371a53959022431c60ae10def46b033da70990236c14ed6164b` |
| `openai-completions-vllm-priority.test.ts` | `56db3432dcec1cec05dfb76164f5f9eee70c7bd5` | `9d00326b56828a0f230940872bcb5831005aedd609e081d2889a6b96807580e1` |
| `openai-decisions.test.ts` | `44de696540c2ba325dba1f9a3a621c9f0db6337c` | `7eb9b37c560e925ccc6e8aafeaa78478aec9f7c18cf8648e776bbfb953bac4ca` |

Vitest 4.1.12 on Node 26.13.0 ran the 17 files unchanged: **158 passed and one explicitly skipped**. The skipped case is the OpenAI Codex cache-affinity end-to-end test; no `openai-codex` credential was available, no skip suppression was used, and no live request was made. The remaining originals used deterministic mocks or local transport controls.

## Baseline and demonstrated differences

Before production edits, the unchanged native Anthropic, OpenAI Responses, OpenAI Completions and Codex provider packages passed, as did the focused OpenAI Decisions suite. Existing `./tests` coverage also has unrelated baseline failures for the retained v1.5.0 identity, retired OpenCode fixtures and a Durable/Codemode result shape; they are outside this lane.

The pinned scenarios then exposed three concrete differences through native public or production serialization paths:

- A Copilot Responses HTTP 413/400 failure emitted an `ErrorEvent` without the assistant error result. The baseline returned no provider, stop, usage or overflow-classifiable result; native now attaches that empty-usage terminal message and the exact provider/body diagnostic.
- Anthropic cache markers searched backwards only for a `user` role. With tool history the marker stayed on the earlier user turn instead of moving to the terminal `tool` message; native now considers both roles.
- Consecutive tool results with images produced one follow-up image user turn per tool result. The baseline roles were `user, assistant, tool, user, tool, user`; the pinned contract requires `user, assistant, tool, tool, user`, with both images batched in the final user turn.

The image batching regression was rechecked by temporarily restoring the base `openai.go`: the exact new test failed with the six-role sequence, then passed after restoring the scoped fix. No production changes were made for already-passing Copilot catalogue, Codex transport, retry, prompt-affinity, usage, stop-reason, response-model, thinking-budget or classifier behavior.

## Native path and limits

The added comparisons use `goai.Stream`, catalog lookups, captured HTTP/SSE transports and the production OpenAI request serializer. Reasoning-detail replay checks normalize JSON member order because the Go signature is a JSON string rather than a JavaScript object-preserving string. All detail values, sequence, merge behavior and replay fields remain exact. OpenAI Codex WebSocket/SDK object identity is represented through the existing Go transport and observer tests, not through a JavaScript SDK mock.

Focused native verification used pure Go 1.27.3, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2`, `GOGC=60`, `GOFLAGS=-p=1`, and the shared `/work/port-lanes/.v170-focused-verify.lock`. The scoped selector passed twice across the Anthropic, Responses, Completions, Codex and Decisions packages. The complete four provider packages also passed after the fixes; `make vet`, pinned Staticcheck v0.8.2, all 4,526 assertion-locator checks, the crosswalk check and `git diff --check` passed. The lane makes no live Codex, OpenAI or GitHub Copilot parity claim for the credential-gated end-to-end case.
