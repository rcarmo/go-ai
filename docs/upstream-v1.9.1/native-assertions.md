# v1.9.1 native assertion register

Pin: `85d8aa1104042064da11f68c1f77cbd931dbb769`. Unchanged v1.8 source and original-run evidence can inform the new audit. Rows without passing native witnesses remain open.

## AI

| Pinned case | Native disposition |
| --- | --- |
| `google-interactions.test.ts`: SSE thought, text and tool steps; usage; premature EOF; stateless payload; header-only timeout | `TestV191Interactions{Steps,PrematureClose,PayloadAndReplay,HeaderDeadline}` failed on `06440958` with missing API dispatch and no transport calls. The registered native adapter passes each witness. |
| `google-interactions-replay.test.ts`: same-model signed thought and foreign-model signature sentinel | Both `TestV191InteractionsPayloadAndReplay` variants pass. The witness checks ordered wire steps and the attached function result. |
| `google-interactions-errors.test.ts:36–148`: allowance text, quota violations, reset formatting, plan/auth hints and SSE error bodies | `TestV191ClassifyInteractionsError` could not compile against `147d3111` (no classifier). All 20 native cases now pass, including malformed inputs. |
| `google-interactions-errors.test.ts:150–205`: final allowance and zero quota; retry per-minute quota | `TestV191InteractionsRequestRetry` failed on `06440958` before any HTTP request. The adapter now makes one request for either final limit and two for a per-minute 429 followed by success. |
| `src/utils/retry.ts`: do not retry an exhausted Ultra allowance or a model outside the plan | `TestV191RetryGoogleUltraPlanLimits` failed for all four final messages on `147d3111`. All four now stop agent retries; the ordinary 429 control still retries. |
| `google-ai-ultra-oauth.test.ts`: state mismatch, decoded code exchange, consent notice, DPoP nonce and clock retries, final login errors | `TestV191Ultra{ManualLogin,Refresh,RuntimeAuthorization}` could not compile against `06845e75` (no native Ultra OAuth or notice API). All cases pass with the native provider. The tests verify ES256 proof signatures, fresh refresh proof IDs, and the code-hash proof ID at exchange. |
| `radius-provider.test.ts` / `providers.test.ts` / `qwen-token-plan-models.test.ts` (M): Radius row replacement and Qwen catalog/effort updates | The pinned archive matched all 1,896 public records. `TestV0870MetaAndRadiusCatalogs`, `TestQwenTokenPlanModelsExposeCurrentCatalogAndOmitRetiredModels` and `TestQwenTokenPlanReasoning` passed on the updated catalog. |
| `fetch-option.test.ts:205–216`: refuse custom Bedrock fetch before either transport runs | `TestV191BedrockRejectsCustomTransport` observed an SDK request on unchanged Go `708783d3`. With the fix, the native `HTTPTransport` option yields the pinned error and makes no custom or SDK request. A request without an override still reaches the SDK handler. |
| `context-overflow.test.ts:576–585`: OpenRouter Mistral Large 2512 overflow | `TestV191CompletionsMistralOverflowFixture` received a 400 without an assistant message on `4d3db3e6`. The Completions adapter now returns an assistant error that `IsContextOverflow` recognises. The native fixture checks the changed wire model ID; OpenRouter's live limit and error wording are unverified. |
| `openai-completions-tool-choice.test.ts:1714–1760`: Copilot Gemini 4 Carbon usage and effort | `TestV191CompletionsCopilotCarbon` passed on unchanged `4d3db3e6`: reasoning 30, output 40, low/high effort. Historical Argon tests now use the v1.8 catalogue row from `b7d30259` as a fixed fixture because v1.9.1 removes it. |
| `providers.test.ts`: retired Copilot Kimi and OpenCode Sonnet replacement | `TestV191BuiltinCatalogProviderReplacements` checks the removed Kimi row and the Sonnet 4.6 system-message capability against the v1.9.1 catalogue. |
| `src/providers/faux.ts` and `src/auth/types.ts`: optional presentation metadata | Faux rank and label and the Ultra subscription labels lacked native fields or methods on `4d3db3e6`. `TestV191FauxModelRankLabel` and `TestV191UltraLoginLabels` pass. Chat models preserve an explicit rank of zero; omitted metadata stays omitted. Node/Bun lazy OAuth loading has no native counterpart. |

The Google witnesses use byte-checked v1.9.1 inputs. No upstream or live Google tests ran for these slices. Native lifecycle controls exercise cancellation on a stalled body, redaction of reflected credentials, missing credentials, a real loopback stream and refusal of a cross-origin redirect. Import `github.com/rcarmo/go-ai/inference/provider/googleinteractions` to register the adapter, as with other native providers. Register `oauth.NewGoogleAIUltraProvider` with the host application's approved Google Desktop client. The runtime exposes only the Ultra models and uses Bearer auth for inference. Native OAuth controls cover loopback state refusal, ID-token nonce and scope checks, credential round-trip, five-minute proactive refresh, prompt cancellation and redaction. Receipts: `pi-v191-google-retry/{source-bytes,baseline-red,classifier-compile-red,green}.log`, `pi-v191-google-interactions/{source-bytes,baseline,green}.log`, and `pi-v191-google-oauth/{source-bytes,compile-red,green}.log`.

Remaining AI receipts: `pi-v191-ai-remaining/{source-bytes,baseline,broad-red,overflow-baseline-inputs,labels-compile-red,green}.log`.

## Codemode

| Pinned case | Native disposition |
| --- | --- |
| `discovery.test.ts:10–258`: `api`, search, legacy discovery methods, catalogue layout | `TestV191CodemodeAPIDiscovery` and `TestV191CodemodeDiscoverySection` were compile-red on `6ceceff5`. The native helpers now pass; a QuickJS + SQLite witness resolves the captured namespace alias without calling the tool. A zero budget still lists names. Namespaces use bounded descriptions; small answers show signatures and large answers show indexes. Published `CodemodeSection` retains its older text format for Go callers; the built-in prompt uses the v1.9.1 renderer. |
| `discovery.test.ts:261–290`, `declarations.test.ts:251–277`: offered-tool output descriptions | `TestV191Codemode{DescribeOutput,OfferedToolsLine}` was compile-red on `fede4f6e`; `TestV191CodemodeOfferedToolsInPrompt` ran against the unchanged prompt renderer and did not find the line. The native helpers and actual model-facing prompt now pass. Text results are omitted, equal result shapes share an entry, and the prompt lists only model-offered, script-callable tools. Native descriptions sort Go-map property names. |
| `ranking.test.ts`: tokenisation, BM25 ranking, limits and schema references | `TestV191CodemodeRankDocuments` and the existing Unicode and ranker controls passed on `d700e487`; the existing Go ranker covers these fixtures. `TestV191CodemodeRankingSchemaRefs` exposed repeated root/self and aliased references and blank descriptions. The fix tracks resolved schema identity and passes the new packet. Native Go-map traversal sorts keys; the internal search text may order terms differently from JavaScript object insertion order. |
| `sandbox.test.ts:423–508`: aliases, ambiguity, discovery hints, namespace views and shadowed globals | `TestV191SandboxToolAndNamespaceResolution` recorded nine failing and five passing cases on `5dc62c8e`. All fourteen now pass on embedded QuickJS. Aliases reuse captured tool closures; ambiguous names still fail; virtual namespaces do not appear in flat membership or enumeration. The built-in `api()` now receives diagnostic guidance. |

Codemode inputs were byte-checked at the pin. Receipts: `pi-v191-codemode/{source-bytes,ranking-baseline,ranking-green,output-compile-red,offered-prompt-baseline,output-green,sandbox-baseline,sandbox-green,api-compile-red,section-compile-red,api-section-green}.log`. The upstream tests were not run for these slices.

## Durable

| Pinned case | Native disposition |
| --- | --- |
| `harness-compaction`, `harness-generation-recovery`, `harness-restart-failure`: retry start and LiveDoc v4 | The SQLite generation, interrupted request, interrupted poll, compaction and legacy read witnesses failed on `37898964`: due times were intact, but `from` was absent. The native commit uses one clock sample for `from` and `at`, migrates an older retry to `from = at` and preserves an existing start. The v3 SQLite read witness leaves the sequence unchanged; an authorised write persists v4. Receipts: `pi-v191-durable/{source-bytes,retry-baseline,retry-green}.log`. |
| `harness-prompt`, `harness-registry`: minimal positional updates and untagged keys | `TestV191SystemPromptMinimalPositionalChanges` and `TestV191UntaggedPromptFileKey` failed on `45f06abf`. The planner emits no patch for order-only changes, combines section and declaration changes in one entry, and restores desired order at the next head baseline. Untagged file keys render without tags; empty and invalid tagged keys still fail. Receipts: `pi-v191-durable/{prompt-baseline,prompt-green}.log`. |
| `harness-input-entries`: custom `pi.` input kinds | `TestV191InputCustomPiKind` failed on `7bdf1ed7` and now settles the typed `pi.harness.input` user entry with its original data. The Go adapter still refuses built-in control kinds and enforces the native kind grammar. |
| `harness/generation.ts`: hook task admission | `TestV191HookCustomPiTaskKind` rejected the custom `pi.application` name before the fix. Hooks now guard actual built-in task identities. The native nested-task and reporter identities remain protected. |
| `codemode-describe`: per-tool namespace | `TestV191ToolNamespaceOverridesExtension` was compile-red on `7bdf1ed7`. It now verifies three separate memberships and provider-owned alias copies in an actual prompt and QuickJS call. |
| `codemode.test.ts`: guest `api()` alongside existing discovery | Native SQLite + QuickJS guest reads a captured namespace alias in `TestV191CodemodeAPIGuestReadsPinnedCatalog`; existing discovery and restart controls passed. |
| `examples/21-subagent-foreground.ts` | `TestV191ForegroundChildInheritsSelectedExtensionsAndAPIPrimer` runs four scripted Go turns over SQLite. The child sees the API primer and the prime tool without the delegation tool; the parent receives the answer. |
| `search.test.ts` (D), `src/tool-search/tool-search.ts` | The upstream ranker moved to Codemode; the Go `tool_search` and discovery share the native stateless ranker. `TestToolSearchReferencesOnlyReachableSchema` distinguishes reachable from dormant definitions, checks result text and verifies tool admission on the next call. The native public ranker remains available. |
| `src/env/index.ts`: optional `openFileSearch` contract | Native hosts can implement `FileSearcher` without modifying `FileSystem`. Source-only interface port; upstream did not add an index implementation in Durable. |

Durable receipts: `pi-v191-durable/{input-hooks-baseline,namespace-compile-red,tool-search-baseline,final-focused}.log`. The upstream tests were not run for these slices.

The unchanged `harness-ownership.test.ts:315–336` case also has a [native scale witness](deep-ownership.md#full-host-phase-run). With explicit SQLite limits, `TestSQLiteDeepOwnershipHostPhases` checks one creation commit, the top hold before the leaf gate opens and completed outcomes for every real phase. The default write-limit and reopen witnesses remain separate.

## Schema

No `src` or `test` changes. The clean v1.9.1 gate on `4b785726` byte-checked 254 inputs and passed all 208 named native witnesses. The corpus driver checked 4,213 vectors: 4,212 matched upstream validity, all 4,213 agreed between `Check` and `Explain`, and there were no unexpected differences. The [verification decision](verification.md) records the expected-failure dispositions and receipts.

## Release identity

The pinned `packages/ai/package.json` and `src/utils/version.ts` set `1.9.1`. `TestOfficial191DefaultIdentityVersion` and `TestIdentityPublicHelpersUpstream` failed with the old version on `708783d3` and passed with the updated `PiAIVersion`. Default Go and Codex user agents report `pi/1.9.1`; caller overrides remain effective. Bedrock and identity inputs were byte-checked at the pin; these are source-derived native witnesses. The upstream tests were not run for this slice.
