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

Runtime commit `613c532dbf1bb83278d34f64b509ef9b7ba3a106` contains the two demonstrated Codex fixes, the public transport regressions and this original-run receipt; rollback is the exact base `95aade7f165b40dd1830c2bdc4515fc5138bcfe4`.

Under the shared `/work/port-lanes/.v170-focused-verify.lock`, Go 1.27.3, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2`, `GOGC=60` and `GOFLAGS=-p=1`, the complete `TestOpenAIResponsesParityWave2` selector passed twice. The live gate was explicitly off, so the credential E2E cases were skipped without network requests. `make vet` and pinned Staticcheck v0.8.2 passed.

The assertion ledger validates 49 cases and 131 direct assertion sites for these 13 originals: 111 mapped to native public-transport paths, 20 credential-gated sites unmatched, plus two helper-gap notes. The exact oracle and pinned Git mirror validator checked 7,332 scoped sites overall. `test-crosswalk.ts --check` passed for 255 of 324 inventoried paths, and `git diff --check` passed. This packet did not run full acceptance, profiling, hosted CI, or publication gates.

# Responses router continuation

## Pinned originals and original execution

The bounded packet owns only the 14 unchanged `packages/ai/test/` files below at `fb0fe823539f6d04850f6e34748c01f01f212e1f`. The native comparison starts at exact base `95aade7f165b40dd1830c2bdc4515fc5138bcfe4` on `port/parity-wave2-ai-responses2`.

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `openai-responses-terminal-event.test.ts` | `d9e15c1a43284f32f2b3cc1ef71bd96e134e1bdf` | `4d103cbc865cf661c8c3e47d570548b234aeccead9530d3422ee50649f272dae` |
| `openai-responses-tool-call-replay.test.ts` | `37a7bb78dc114df815daf50bcafb79e36d325916` | `01ebedc24639091d695f41fd4c58ce20195fd5ca434b60092953f14dfdbb38fb` |
| `openai-responses-tool-result-images.test.ts` | `efa3a87fa3f6f5d14dcb9739c0fc232f7b0b96c8` | `70daa9474313f390fba4b1151d8d22f3894bd02fed990d40c346a30927c4c46c` |
| `openai-responses-usage-limit.test.ts` | `2484fbe839b6a5f56090866f3a7663f33df932f3` | `9de03d95b5546b693a0db654792865cf78f27cde62330e960139767222555300` |
| `opencode-model-generation.test.ts` | `6bf861697124952bcc97b40c7346017763eb8548` | `4c5542985e4b2d51c835870c2cf48bce32a209264fad1b8c73d51e102d379100` |
| `opencode-provider-headers.test.ts` | `e3fe0d953c80bb799394deb41db65d340c8816be` | `77ef0553a77f1005d672847e56edead61b2235780ffbe6bbec97bdd5cc3b305f` |
| `openrouter-cache-write-repro.test.ts` | `2292ec91ef5f902ce8d8dd0f31c6ec2f7ef61342` | `aa175f29ec3677e3bd87deeddf49677cfdeca93880adf9733090c1a8d866e616` |
| `openrouter-cost.test.ts` | `dd9bc5069eda33be2d0704f41cb83322ce92074e` | `2e8d0d645dec66ccace0bea254e0965c5d16e53647e60225b444da95260d4a8e` |
| `openrouter-oauth.test.ts` | `c0d3f649113baf26b69b6c9cd8e7e2f0d930f872` | `10420c176e0c095b1a2dc3d9eb1a756ba11d73e8729ce99576493a62561c5183` |
| `openrouter-reasoning-options.test.ts` | `743f58d6c2e24fc3491ae0b424e462f2466172ec` | `75358f2a0014328d3818bad2fa429c32aeddc60ce41a4e236d5a7ecf3902bc2f` |
| `openrouter-user-models.test.ts` | `59537b5beba37276f896529d9c1a270b5c0457d2` | `49d806feb558d5d11240ecfbd9114e1aefa81084898e5732efac52440f7b0b9e` |
| `overflow.test.ts` | `19a394b52038f41584b50bf13a8e4ead1369fefa` | `93ef1d8b722edc3b744263e9c03ca7b186d3affb11d85692bf7b7ad9d31e9b0a` |
| `pi-decision.test.ts` | `7b53999cf45e6a2a7da439b0474fd4281bccec39` | `abd112be868a0522c05394edf6a213a72a04519d8592f5e5fb88e92dfad4a55e` |
| `pi-messages.test.ts` | `796a3d3cb4576cc70688e687735b3155d88e4a79` | `32b5010505812ed8d27fb33319d322d14f720b81de4c384eb98b170047f29125` |

Vitest 4.1.12 on Node 26.13.0 ran all 14 files unchanged: **110 passed and five explicitly skipped**. Four `openai-responses-tool-result-images` live-provider cases and the `openrouter-cache-write-repro` live OpenRouter case were skipped because no OpenAI, Azure, Copilot, Codex or OpenRouter credential was present. No live request was made. The detached checkout remained clean and each working-tree SHA-256 matched its pinned Git blob.

## Baseline failures and native corrections

The unchanged native implementation was first exercised with translated public-path regressions. The baseline did not expose a native `IsRecoverableLength`, `OpenRouterProvider.LoginContext`, loopback OpenRouter PKCE flow, provider-scoped Cerebras 400 handling or LiteLLM `context window exceeded` wording. OpenAI Responses left a commentary-to-final-answer `output_item.done` at `pending` and emitted a generic unfinished-tool diagnostic. OpenCode also generated a second session header when the caller explicitly supplied the header with an empty value.

The scoped corrections are limited to those demonstrated contracts: public recoverable-length overflow detection, Cerebras-only bodyless 400 matching, loopback/manual OpenRouter OAuth with PKCE and one-shot exchange, nested provider OAuth error detail, phase finalisation and exact unfinished-tool terminal errors in Responses, and case-insensitive OpenCode caller-header presence. Existing Responses tool replay, usage guidance, tool-result image serialization, OpenRouter cost/cache/reasoning, user-catalog, Pi Decision and Pi Messages behavior passed without production edits in this lane.

`openai-responses-tool-result-images` remains a deterministic serializer comparison, not a live OpenAI/Azure/Copilot/Codex semantic-image claim. `openrouter-cache-write-repro` remains a deterministic SSE/usage comparison, not a live OpenRouter cache claim. The original Go generator consumes the published `models.generated.js`, so the OpenCode source-preprocessor assertions are partial: generated protocol/base URL metadata is verified, while live models.dev protocol selection and strict rejection are a Node-only preprocessor boundary.

## Focused validation state

The post-correction focused selector passed twice across eight Go packages. It used pure Go 1.27.3, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOMAXPROCS=2`, `GOFLAGS=-p=1` and `/work/port-lanes/.v170-focused-verify.lock`. Both runs passed with no skips or failures.

`make vet` and Staticcheck v0.8.2 passed for `./...`. The assertion validator matched all 7,417 current scoped sites against both pinned Oracle bytes and the pinned Git mirror; this packet contributes 90 case records and 216 assertion sites (197 mapped, 19 partial, zero unmatched). The crosswalk check passed for 255 of 324 inventory paths, and the final scoped diff/check review found no whitespace errors. This packet does not claim full acceptance, acceptance profiling, live-provider evidence or Node-preprocessor parity.
