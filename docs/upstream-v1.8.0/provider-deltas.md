# Provider and dependency changes

Go `b13d3ff0ce4c19bfad9089017c2d4db6a21e0e89` uses pi 1.8.0 for the default client identity and resolves `BASETEN_API_KEY` and `OPENCODE_API_KEY` for the published System One endpoints. Explicit keys take precedence. Environment credentials are limited to the exact bundled service endpoints; custom URLs require an explicit key. Resolving a key leaves caller options unchanged. The Go client still reports its own runtime fields in the user agent.

## Native witnesses

On unchanged `1e8da4f4`, the two new classifier rows reached their expected endpoints with an explicit key but returned `no API key for provider` with the provider environment alone. The public identity helpers and Codex SSE header still advertised 1.7.0. The other new request controls passed on that baseline.

| Pinned source under `packages/ai` | Native witness | Scope |
| --- | --- | --- |
| `src/utils/version.ts`; `test/identity.test.ts` | `TestOfficial180DefaultIdentityVersion`, `TestIdentityPublicHelpersUpstream`, `TestV0842CodexUserAgentMatchesPiShape` | Default version and user agent, explicit identity override and actual Codex header construction. No Go module tag change. |
| `test/classifier-models.test.ts:131–168`; `src/providers/{baseten,opencode-go}.ts` | `TestV180ProviderClassifierSystemOne` | Loads exact v1.8.0 classifier rows through a fixture provider. Asserts operation separation, full endpoint, bearer, model and state, boolean result, environment fallback and explicit-key precedence. Also checks custom hosts and caller options. Built-in lookup of these rows awaits catalog regeneration. |
| `test/openai-completions-tool-choice.test.ts:284–355` | `TestV180ProviderToolChoiceFromReleasedCompat` | The released DeepSeek row sends `strict:true` with both parameters required. The released Groq row omits `strict` and keeps only the declared required parameter. The bundled chat snapshot still uses v1.7.0 metadata. |
| `test/fetch-option.test.ts:168–203` | `TestSourceV160FetchOption/image-generation` | Both image calls use their request-local client (two calls); no ambient request, fallback dial or default client replacement. |
| `test/provider-error-body-passthrough.test.ts` | `TestV180ProviderOpenRouterChatImageErrorBody` | A real loopback 403 keeps the gateway reason and never collapses to the opaque status string. |
| `test/anthropic-thinking-disable.test.ts:113–117` | `TestV180AnthropicHaiku45ThinkingDisabled` | Haiku 4.5 sends `thinking.type=disabled` and omits `output_config` when thinking is off. The credential-gated run is separate. |
| `test/supports-xhigh.test.ts:81–85` | `TestV180AnthropicHaiku45DoesNotSupportXHighOrMax` | The bundled Haiku 4.5 model excludes both levels. |

The fixture at `tests/testdata/provider-v180-records.json` extracts two chat and two classifier records from the verified npm provider data. It does not replace the bundled catalog or supply a second classifier engine. Both new routes use the existing `typesafe-system-one` implementation. `ClassifierOptions.SessionID` and `ImagesOptions.SessionID` already exist in Go; the Pi Decision and Pi Image adapters already handle those correlations.

## Other changed AI test paths

These dispositions are for `b13d3ff0`. [Native catalog regeneration](native-catalogs.md) records the later checks of the bundled v1.8.0 metadata and default built-in classifier lookups.

| Changed path or group, relative to `packages/ai/test` | Disposition of the v1.8.0 change |
| --- | --- |
| `google-raw-stop-reason`, `google-shared-gemini3-unsigned-tool-call`, `oauth-callback-server`, `openai-completions-raw-stop-reason`, `openai-completions-reasoning-details`, `overflow`, `retry` | Exact changed assertions and named witnesses are in [first runtime batch](first-runtime-batch.md). These files ran again in the pinned oracle. Existing native replay and retry suites also ran; the earlier mapping is limited to the assertions listed there. |
| `openrouter-chat-images`, `openrouter-images`, `images-models`, `image-model-data` | See [image routes](openrouter-image-routes.md) for wire witnesses, the 75 full records, and partial cases. Endpoint discovery from raw OpenRouter listings is separate from loading the published selectors. |
| `model-data-validation` | The changed case uses a synthetic chat and image pair with one ID. Go's published-record comparator retains operation type and the new selector; the synthetic TypeScript hydration fixture is not a native mapping. |
| `openrouter-user-models` | The image fixture changes selector; the chat filtering algorithm is unchanged. Go's `TestOpenRouter120CredentialCatalogRegionalLimitsPricesAndIsolation` and `TestOpenRouter120FallbackMalformedEmptyAndCancelled` exercises chat-only filtering independently. The whole mixed-operation original does not have a new native witness. |
| `baseten-models` | The source tests the retained GLM 5.2 text-only row; the fast row leaves that fixture and the released catalog. The Baseten request dialect is already covered by `baseten_models_v170_test.go`. Built-in membership changes belong to the catalog step. |
| `providers`, `qwen-token-plan-models`, `zai-coding-plan-models` | Catalog-dependent checks: DeepSeek mid-conversation system-message flags, dated Qwen thinking-level entries, and Zai China Coding Plan IDs and prices. The Go bundled chat records still use v1.7.0; these changes are not counted as mapped. |
| `classifier-images-live` | New OpenCode Zen classifier cases require network credentials. The System One transport fixtures above do not establish live image support. |
| `context-overflow`, `google-thinking-disable`, `image-tool-result`, `openai-responses-reasoning-replay-e2e`, `openrouter-cache-write-repro`, `responseid`, `total-tokens` | Model substitutions or a removed live Vertex case. All seven files skipped without credentials. Go simulated response ID, total-token, cache usage, replay, image and overflow tests are offline controls; they do not establish identical live provider behaviour. |

## Dependency inputs

The four npm archives matched their pinned SHA-256 and npm integrity. Their Git manifests and the root npm lock matched [inputs.json](inputs.json). The AI manifest changes the `pi-schema` and `pi-telemetry` pins from 1.7.0 to 1.8.0. It keeps existing external SDK ranges, including Anthropic, Bedrock, Google GenAI, and OpenAI. Codemode, Schema and Telemetry introduce no new direct external dependency in their Git manifests. Durable advances the first-party pins and adds `@earendil-works/pi-images` 0.1.1; the Go [image preparation](image-preparation.md) and [lifetime](image-lifetime.md) checks cover the native path and document its resource boundary. Go `go.mod`, `go.sum`, and the three generated catalogs are unchanged in this slice.

## Verification

Node 22.23.5 and Vitest 4.1.12 ran all 31 changed AI test paths unchanged after byte checks: 539 passed and 155 skipped. The separate pinned identity file passed 11 tests. A supplemental Bun 1.4.4 probe against the pinned source used both real catalog lookups and stubbed transport to confirm explicit-key precedence and environment fallback for Baseten and OpenCode Go. Go passed five targeted rounds and 247 broader top-level tests, with one credential-gated replay skip. Offline HTTP tests used loopback-only isolation and a scrubbed environment; tests with full published URLs used non-dialling transports.

The full shuffled offline suite (seed 42, Durable 475.955 s), vet and Staticcheck passed on `b13d3ff0` with Go 1.27.3. No live credentials were used.
