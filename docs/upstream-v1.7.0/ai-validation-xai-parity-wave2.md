# pi v1.7 AI validation and xAI parity, wave 2

## Scope, base and original bytes

This bounded packet owns only the ten `packages/ai/test/` originals below. Work starts from exact native base `95aade7f165b40dd1830c2bdc4515fc5138bcfe4` on `port/parity-wave2-ai-validation-xai`; it is not a full pi v1.7.0 acceptance claim. The upstream checkout was clean at official pin `fb0fe823539f6d04850f6e34748c01f01f212e1f`. Every original matched its pinned Git blob and SHA-256 before execution, and the checkout remained clean afterwards.

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `uuid.test.ts` | `6100104ceeca5520cd3b44485463de785ba664e3` | `f08afe6d4d1343bf676709cf089172700806ce3ad4f8ccc35e3f033eaca11548` |
| `validation-probes.test.ts` | `1a3edd0ba9aede65d635ac117e19058eeb9bf547` | `31b1574150d953cb607d5657d9f2da49f0d4e5503c5db684a2f26d0cf34926cb` |
| `validation.test.ts` | `474d0b6cf5f78c5f65f990b9e2f35cc6ca94a9db` | `9b358cdd5390c16cca0299532ee66df592b49badc3a77edf5e2c2bd260af98c2` |
| `xai-oauth.test.ts` | `08843f87f4240cb5e61cf3aa046a90b183a272df` | `a586d75d51ed09c41bdf0f84a91147c0adcd13f922bb603f49d042995cc310d7` |
| `xai-responses.test.ts` | `ca5084866388d0b82a168b6920d102e6d27d483b` | `4500dc249f04766b3b014f5d0d4b91bd3afb4f2002c8fec8f2e9bcb22e6f547a` |
| `xhigh.test.ts` | `0803c3757afd25025ef97dbb9eac77def7d00094` | `bff409de7c2374a433fb6e701f258cf9e98e001943201196c37f27fb9e1d0df3` |
| `xiaomi-models.test.ts` | `3d569596634abd8e12e8ec557b9f60976ff85ebb` | `2b199ebf2c06da0283b7772efe39126c2f1c389fdb64932fb69430a1c615a923` |
| `xiaomi-token-plan-ams-anthropic-empty-signature-smoke.test.ts` | `7b7db322a6e761db8e720a12364e5b5ea174db45` | `f949b73ed50c193a985dc5164411b2b059f948cde2640d3340e243aa1ccd5823` |
| `zai-coding-plan-models.test.ts` | `065bcf416ddcc3d2f842fcb90eb2480d5f04669c` | `83da2c842a55a5671cc9a0221342cddcdc70dcaf980a6dc0cdec58f603f490c2` |
| `zen.test.ts` | `0f731b46928ef75d83a2dfffb13c514d0451cc94` | `0e2d865917f5644ed326e5763eded26fb63700a41f8eeb1007dc4bb4fbb25f9a` |

Vitest 4.1.12 on Node 26.13.0 ran all ten files unchanged with provider-key variables explicitly absent: **228 passed, 118 skipped, 0 failed** across **7 passed and 3 skipped files**. The skipped files are `xhigh.test.ts`, `xiaomi-token-plan-ams-anthropic-empty-signature-smoke.test.ts`, and `zen.test.ts`. No live OAuth, OpenAI, Xiaomi or OpenCode request was attempted.

The standard [packet crosswalk](ai-validation-xai-parity-wave2-crosswalk.tsv) and [assertion ledger](assertions/ai-validation-xai-wave2.jsonl) record 54 cases and 118 direct assertion locators. They distinguish mapped, partial and credential-bound behavior rather than treating the original-file run count as native coverage.

## Baseline and demonstrated gaps

The unchanged native implementation already covered the Responses routing, catalog metadata, Xiaomi and ZAI controls, malformed-argument diagnostics, and most validation behavior. Four source assertions reproduced concrete gaps:

- `UUIDv7` seeded and encoded a 32-bit sequence from bytes 6-9 rather than the v1.7 41-bit sequence from bytes 1-5. Ordinary clock rollback and follower timestamps also need to preserve the exact source layout. The native implementation now uses the 41-bit seed/increment, 81 random tail bits, and sequence-exhaustion panic.
- Tool validation did not enable TypeBox-compatible native coercion for serialized `bigint` and `undefined` schemas. The v1.7 probe expectations changed from rejection to `1n`/`12n` conversion and an omitted undefined member. Native validation now enables those conversions only on the tool-input path while standalone raw-JSON coercion remains unchanged.
- xAI OAuth ignored `verification_uri_complete` for the displayed URL, omitted user code/interval/expiry from public auth metadata, and lacked a public context-aware login path. Native OAuth now validates and prefers the complete HTTPS URI, publishes all device fields, and exposes `ContextLoginProvider.LoginContext` for first-poll cancellation.
- Anthropic request blocks used `omitempty` on an empty string signature, so an allowed empty signature disappeared from JSON. The wire struct now distinguishes absent from explicitly empty signatures with a string pointer.

The original `xai-responses.test.ts` delta from `session_id` to `session-id` already passed at the exact base. The generated xAI, Xiaomi and ZAI catalogs also passed without catalog edits. No production changes were made for those already-passing controls.

## Native paths and explicit boundaries

`TestSourceV170*` and the scoped existing suites use public registry, `ValidateToolArguments`, `goai.Stream`, OAuth provider, captured HTTP/SSE and Anthropic/OpenAI request serialization paths. The 166 validation fixtures run through public `ValidateToolArguments`; TypeBox constructors are represented by their emitted JSON schema. JavaScript-native `Function` sabotage is not reproducible in Go, but the public validator's no-code-generation path is exercised. JavaScript-only fractional, `NaN` and infinity UUID timestamps are outside Go's `int64` API; signed 48-bit endpoints and invalid integral bounds are covered. JavaScript BigInt/undefined JSON rendering uses an explicit probe adapter only at the assertion-output boundary.

The packet makes no live OpenAI/xhigh, Xiaomi Token Plan or OpenCode Zen semantic claim. `xhigh.test.ts` can be covered deterministically through catalog/payload controls, but completion content and provider rejection require an `OPENAI_API_KEY`. The Xiaomi smoke requires `XIAOMI_TOKEN_PLAN_AMS_API_KEY` to observe a provider-generated empty signature; native replay is covered deterministically. The 109 generated OpenCode Zen smoke variants require `OPENCODE_API_KEY` and are recorded as credential-bound, not skipped native behavior.

## Focused validation

All focused runs used pure-Go 1.27.3, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2`, `GOGC=60`, `GOFLAGS=-p=1`, and the shared `/work/port-lanes/.v170-focused-verify.lock`. The exact six-package selector passed twice: root, `oauth`, `tests`, Anthropic, OpenAI Completions and OpenAI Responses. `make vet`, pinned Staticcheck v0.8.2 and `git diff --check` passed. A broad unrelated baseline diagnostic still contains pre-existing retired OpenCode fixtures, a Durable/Codemode consumer case, Azure retry callbacks and stale v1.5 identity expectations; those do not belong to this lane and no scoped fix was made for them.
