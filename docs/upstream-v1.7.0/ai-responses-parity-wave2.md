# v1.7.0 AI Responses parity, wave 2

## Pinned originals

The isolated pi source was official v1.7.0 at `fb0fe823539f6d04850f6e34748c01f01f212e1f`. The native comparison began at clean `95aade7f165b40dd1830c2bdc4515fc5138bcfe4` on `port/parity-wave2-ai-responses1`.

All 13 owned tests matched their pinned Git blobs and the SHA-256 values below before execution. Vitest 4.1.12 on Node 26.13.0 ran the unchanged originals: 10 files passed, 3 were explicitly credential-gated, with 73 tests passed and 7 skipped. No credential variable was synthesized and no live request was made in that run.

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `openai-reasoning-replay-e2e.test.ts` | `2b5aca2642af07e7d1d3ca1d00731af55f57550f` | `6c5fa812f8e2940830590e3a78796ed08f2437101c49a5c3434fdb96eb27cf14` |
| `openai-responses-cache-affinity-e2e.test.ts` | `a2f1197e0da668b03b5ff218c9bef776379b7b0d` | `6e3abfbf6c720a80e801357dfbd1cef776aa874c9692bfeab0c265a01a8f751c` |
| `openai-responses-chatgpt-sign-in.test.ts` | `f99f1a37f807d60c30ad214a7d9c22997d6e4157` | `7463c606b87e0a159d68ab9decfe02e66df92a0437a009bb494100d4c7c2c7c7` |
| `openai-responses-compat.test.ts` | `cf8484058dbe8242160956964860ba721bc04829` | `1cc17c87778c7b81af57a58bd909b4027f470e912db52fc18a55fe13fee51b26` |
| `openai-responses-empty-tool-result.test.ts` | `e1bee472e397e84dc9b01cd194c0ba3c0d01d5e8` | `b55b55355b157f38441d62789e2e33d82770b4876d3ffadaa7a654ac9f5ac38d` |
| `openai-responses-foreign-toolcall-id.test.ts` | `65d705515193554590b07a315b44ee038ece6e71` | `c0746deaa05658dacdb420532a51d525d5c012189dfd9eba60b58dbd068d6333` |
| `openai-responses-input-transformations.test.ts` | `e4ba94ee4a5e3d47c34c4b2adf44334bb67754b1` | `a19b3be047e2026bdeca361093e3c8e37f28add1fba1de08fc6a373112564222` |
| `openai-responses-message-id.test.ts` | `587c0053bf331a6afb5553a3c882c7bbec0d7406` | `76220ca221f945877fa012cda488a05ebf37a59e1cf4abdc7125efe6ce6cc2dc` |
| `openai-responses-mid-convo-effort.test.ts` | `d6ef68d4c7642478fba10c5c8b1c61792a1d02c8` | `8e249b7ea5bd70ad866fb9e901bed35ae33b1dc3b159afb66e23eac5183c0820` |
| `openai-responses-namespace.test.ts` | `2e431221f01325c5516943d048a8450e46adff09` | `5b034afbc87c779e384e309f2fd1ea5c54938599c4e3b1acc4a88bfb2eaa96e9` |
| `openai-responses-partial-json-cleanup.test.ts` | `e0b83283c5d4e0c080c09ca54e310c6b436002b1` | `ad44bf0cb7726e895b13b64e59070579a2a42ab84df0c6cc6117376bcf7ad7e9` |
| `openai-responses-prompt-cache.test.ts` | `c8722c4abbbb504f1f9746a2a1730325f6de8861` | `17de0ec9bf7c1fabd7882e6a0522684c785142c811c040111e3eb06243164827` |
| `openai-responses-reasoning-replay-e2e.test.ts` | `4c77b65393046f6a00933fdaa8aeae9b9864499c` | `e5a87d77f58331ffb529d17d1715b01305b44e79435408df3b6a8ffde3a21ee7` |

## Baseline and proven differences

The unchanged native OpenAI Responses provider package passed. A baseline full Codex provider run reached the existing unrelated idle-timeout ordering failure; this packet therefore records it as outside scope. The new public-transport Responses checks passed before production edits.

Two new public Codex transport assertions failed against the exact base implementation:

- A foreign GitHub Copilot `call|item` identifier was replayed with its raw, slash/base64 item suffix. The pinned Codex input is `fc_<shortHash(item)>`, bounded to the safe Responses item-ID shape.
- Two foreign assistant text blocks with no signatures produced no message IDs. The pinned source assigns `msg_pi_<message-index>` and a per-turn suffixed ID for the second block.

Temporarily restoring the base `codex.go` reproduced both failures. Restoring the scoped fix made the exact selector pass. No production edit was made for already-passing OpenAI Responses controls.

## Native path and credential gates

`tests/openai_responses_parity_wave2_test.go` uses the registered public `goai.Stream` API, captured HTTP/SSE transports, production Codex payload compression, and terminal event parsing. It covers request policy, affinity, strict tools, tool choice, off reasoning, service-tier pricing, tool-result output, replay IDs, input transformations, namespace replay, malformed tool arguments, and mid-conversation effort.

Live cases are explicit and inert by default. `PI_PARITY_WAVE2_LIVE=1` activates them; OpenAI cases then require `OPENAI_API_KEY`, Anthropic handoff requires `ANTHROPIC_API_KEY`, and Codex cases require `PI_OPENAI_CODEX_TOKEN`. The native harness exercises direct Responses and both Codex SSE/WebSocket public modes. Without the gate, credential tests are skipped and do not make network calls.

## Validation and evidence

Runtime commit `108dc50c47e82e584021c670b81dffccf8dec975` contains the two demonstrated Codex fixes, the public transport regressions and this original-run receipt; rollback is the exact base `95aade7f165b40dd1830c2bdc4515fc5138bcfe4`.

Under the shared `/work/port-lanes/.v170-focused-verify.lock`, Go 1.27.3, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2`, `GOGC=60` and `GOFLAGS=-p=1`, the complete `TestOpenAIResponsesParityWave2` selector passed twice. The live gate was explicitly off, so the credential E2E cases were skipped without network requests. `make vet` and pinned Staticcheck v0.8.2 passed.

The assertion ledger validates 49 cases and 131 direct assertion sites for these 13 originals: 111 mapped to native public-transport paths, 20 credential-gated sites unmatched, plus two helper-gap notes. The exact oracle and pinned Git mirror validator checked 7,332 scoped sites overall. `test-crosswalk.ts --check` passed for 255 of 324 inventoried paths, and `git diff --check` passed. This packet did not run full acceptance, profiling, hosted CI, or publication gates.
