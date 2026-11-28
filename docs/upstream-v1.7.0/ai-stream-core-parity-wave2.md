# v1.7.0 AI stream/core parity, wave 2

## Pinned originals and original execution

The isolated source was the official pi v1.7.0 checkout `fb0fe823539f6d04850f6e34748c01f01f212e1f`. The native lane began at clean `95aade7f165b40dd1830c2bdc4515fc5138bcfe4` on `port/parity-wave2-ai-stream-core`. Every owned file below matched its Git blob and SHA-256 before any native edit or original execution.

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `pre-generation-error.test.ts` | `66382b1718843b6efd67dcb9e860276cd09bc593` | `420756429c251d015dfe445bf90f5d0ba7065f26c87e2fa0b6777db861cf9b20` |
| `provider-error-body-passthrough.test.ts` | `4ea0f5a8b63f55a5723f26f159c4f700bde7f3f8` | `5e7a73aab3d88709b728ddd338b909f3f4ca306d26d9ec8ac8d2db28521ec137` |
| `provider-error-body-regression.test.ts` | `a96a2a9f79f2f349677c61fdac603449366e90f5` | `3630f6093ae3bc6033d0ca4d879c7439540530823f578ce56c08754137bbd69a` |
| `provider-retry.test.ts` | `e8bbe1fbfaef12fe393826ceb8128514ea517186` | `ab5fd8410c98413ef8869079b302a7425eb23264c22de80441965a820f94f6d4` |
| `radius-oauth.test.ts` | `73b2c0c869232d7cd8215389cf8c572ed517109a` | `9c4e56d403389a49d194c031f9c1ac156c55e7ef21e5ed7be6eccd96bbc8f699` |
| `radius-thinking-replay-e2e.test.ts` | `7f83097b981da52eba1079eee21065d7907e0aee` | `5299cfb8d3b1785378d2dd5973ab6ba40e45a4ecd38ee666dee818519dc99584` |
| `reasoning-options.test.ts` | `135a0b9ec5696e8a24a372e6765ad179400465be` | `5e1d98de596939ba1c28f9f5f6f0165b97a31830e053a5ca3276d603749642fe` |
| `responseid.test.ts` | `188fcc89d4cd4c39bc2c285c5a21e51718f945d9` | `d08a76686d2c72cda93e217bca52b0c7976cea55e2f6cee99e53b24d6b8aee5d` |
| `sampling-options.test.ts` | `a880ee1be2a24beed0560e577894ddb7efb34afb` | `1f596622a3f2a8939eb8295d7c2e8eee195ae2550019138c99d165daf6dcecf3` |
| `sse.test.ts` | `2de41f6a1b29fbfb616445773317d786732040a1` | `336bf77901c942ebc50713371c3160210b4e821329a21dc62007a0aa045c132c` |
| `stream.test.ts` | `bf0edba7349e788586a2be7a0f1a62375d57bda6` | `213184d2d8a487de8a988fd8470520ff0e6a86706c464607d5b59b5d74d431e2` |
| `streaming-json.test.ts` | `e2be9bce025f5ad1282b175131895583eb98b0ac` | `e302b103cd0f32ffcee872b5be5e54208ed7550c2b79ce91e01149a31ebc2542` |
| `streaming-tool-arguments.test.ts` | `5b685e577cfd4501d34e288c078b8d59300e4dca` | `0194c1bf8607ff796be18e03612a57a20f15b6da1e8b9870f7c03918b754d418` |
| `strict-tool-limits.test.ts` | `e8e55e5f56927a87f29d7ff70c559677f4ee4eda` | `ee075cc4c320a63375300b2015274698fa49c4b4b22e42bd69b5c56726ea6436` |

Vitest 4.1.12 on Node 26.13.0 ran the 12 non-OAuth/E2E originals unchanged: 10 files passed, `stream.test.ts` and `responseid.test.ts` were skipped by their credential gates. Across that run, 166 tests passed and 249 were skipped. The OAuth/E2E pair ran separately: all six `radius-oauth.test.ts` cases passed, while all three paid `radius-thinking-replay-e2e.test.ts` cases skipped for missing Radius/Anthropic credentials. No live provider request was made.

## Baseline and demonstrated differences

The unchanged native public stream, provider-error, retry, sampling, SSE, incremental JSON, strict-session and Bedrock stream controls passed. No production change was made for already-passing pre-generation auth, error-body passthrough, sampling precedence, SSE framing, streaming JSON, tool-argument projection or strict-tool limits.

The newly ported native originals exposed two implementation gaps:

- `ProviderRetryOptions` could not observe HTTP error responses. The native retry loop still retried or returned the typed error, but it had no equivalent of `onErrorResponse` for retry attempts and final non-retryable failures. The public `RetryProviderRequest` path now emits a lowercase `ProviderResponse` before retry classification; callback errors stop immediately, statusless transport errors are not reported, and cancellation suppresses reporting.
- Radius OAuth still coupled token refresh/login to dynamic catalog loading, had no browser/device method selection, used discovered token/device endpoints as fallbacks, and did not reject unsafe verification or browser endpoints. The public native OAuth provider now uses direct gateway token/device endpoints, discovers only the browser authorization endpoint, validates `http(s)` URLs, performs PKCE callback exchange before rendering the page, and leaves model-catalog refresh to the Radius model provider.

Both differences failed at runtime on the unchanged production paths before the fixes. Existing Radius catalog tests were updated to exercise model discovery separately from OAuth credential exchange; no model-catalog semantics were removed from `RefreshModelEntry` or the dynamic runtime.

## Native paths and limits

The comparison uses `goai.Stream`, `goai.RetryProviderRequest`, `oauth.NewRadiusProvider`, `CleanupSessionResources`, production HTTP transports, the SSE parser and the incremental JSON/tool-argument stream used by provider adapters. JavaScript-only GC/weak-reference and Node heap assertions remain partial observations. Catalog reasoning controls are represented by generated `ThinkingLevelMap` values rather than a duplicate JavaScript catalog helper.

The credential-gated `responseid.test.ts`, `stream.test.ts` provider matrix, and `radius-thinking-replay-e2e.test.ts` remain explicitly live/unmatched. The Radius deterministic OAuth protocol is covered locally; that is not a claim about real Radius or Anthropic thinking replay.

All focused Go work used Go 1.27.3, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2`, `GOGC=60`, `GOFLAGS=-p=1`, and the shared `/work/port-lanes/.v170-focused-verify.lock`. The JSONL receipt contains 83 directly locatable case records and 212 assertion sites for the 14 owned originals; helper-only and live-gated sites carry narrow supplemental/representation notes.
