# First v1.8.0 runtime batch

The Go runtime at `7800d67503b357d499b7747a9861c58aa64328d7` aligns the cases below with upstream `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The new or revised Go checks ran against unchanged runtime code before implementation. They exposed 21 failing subcases across the three focused baseline runs. All six affected Go packages then passed twice with shuffle seed 42. The generated Go model catalogs are unchanged.

## Source crosswalk

The upstream columns refer to the pinned release. Each row describes the selected assertions; a passing original file does not establish a native port of its other cases.

| Pinned source | Native witness | Verified contract |
| --- | --- | --- |
| `packages/codemode/test/sandbox.test.ts:97–123` | `TestGuestLocalBindings` | `const` and `let` may shadow `tools` and `console`; `globalThis` still reaches the tool and console. Exact return, output ordering, and two successful calls. Go tests the embedded engine; the original Worker and remote modes also passed. |
| `packages/ai/test/retry.test.ts:135,260,267–288` | `TestRetryProviderMessageClassification` | Retry upstream SSE failure wording, Bedrock token and request throttling, and Gemini `MALFORMED_RESPONSE`; preserve the message-start boundary and non-retryable safety/function-call stops. |
| `packages/ai/test/overflow.test.ts:47–54` | `TestOverflowOpenCodeGoDecodedBodyLimit` | The exact HTTP 400 decoded body cap is context overflow, even though its prefix is also transient retry wording. |
| `packages/ai/test/openai-completions-raw-stop-reason.test.ts:125–175` | `TestSourceV161CompletionsRawStopReason` | Completions SSE retains native stop telemetry. Reasoning-only and whitespace-only `MALFORMED_RESPONSE` are retryable; other empty stops end quietly. |
| `packages/ai/test/google-raw-stop-reason.test.ts:177–185` | `TestUpstreamMainGoogleRawStopErrors` | Both public Gemini and Vertex streams retain the exact raw reason, produce an error, and retry only `MALFORMED_RESPONSE` in this case set. |
| `packages/ai/test/openai-completions-reasoning-details.test.ts:256–373` | `TestStreamedReasoningDetailSignaturesAndIndexes` | Late signatures, null or missing text normalization, and distinct indexes survive the response and the next request's actual JSON. An additional source-derived summary-index test and malformed-delta guard pass. |
| `packages/ai/test/oauth-callback-server.test.ts:176–201` | `TestOAuthCallbackClosesBrowserPreconnect` | Sends the full success page, closes an accepted but unused TCP connection, then reaches a new-state callback on the same local port. |
| `packages/ai/test/google-shared-gemini3-unsigned-tool-call.test.ts:142–152` | `TestGoogleSharedGemini3UnsignedToolCallsPreservesValidThoughtSignatureForSameProviderAndModel` | Preserves URL-safe base64, including both URL-safe characters. A model change still strips the signature. |
| `packages/ai/src/api/openai-codex-responses.ts:1445–1457` | `TestCodexWebSocketCachedOutputCapChange` | Source-derived #12444 regression: real local WebSocket request includes the new output cap and continued response ID while sending only the new input. The upstream release adds no direct case for this change. |

## Reproduction

Run original tests from the pinned checkout after the locked dependency install and package builds described in the [release inventory](README.md). Place the 43 manifest-verified provider JSON payloads from the pinned npm archive in the ignored `packages/ai/src/providers/data/` directory, alongside their manifest. No tracked TypeScript files or tests were changed.

```sh
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE
unshare -Urn sh -ec '
  ip link set lo up
  cd "$1/packages/codemode"
  node ../../node_modules/vitest/vitest.mjs run --maxWorkers=1 test/sandbox.test.ts -t "allows a local"
  cd ../ai
  node ../../node_modules/vitest/vitest.mjs run --maxWorkers=1 \
    test/overflow.test.ts test/retry.test.ts test/openai-completions-raw-stop-reason.test.ts \
    test/google-raw-stop-reason.test.ts test/openai-completions-reasoning-details.test.ts \
    test/oauth-callback-server.test.ts test/google-shared-gemini3-unsigned-tool-call.test.ts \
    test/openai-codex-stream.test.ts
' sh "$PI_ORACLE"
```

Node 26.13.0 and Vitest 4.1.12 passed **245 original cases** (12 Codemode and 233 AI); the Codemode selector filtered 156 unrelated cases. Test and tracked source bytes match the pinned Git object. The first unhydrated Google test invocation failed during import; the result above uses the verified published payloads.

The native checks use Go 1.27.3, `CGO_ENABLED=0`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, and `GOFLAGS=-p=1`. All Go and original test runs used a loopback-only namespace and the shared `/tmp/go-ai/v170-focused-verify.lock`.

## Combined Go gate

The full offline Go suite passed on `7800d67503b357d499b7747a9861c58aa64328d7` with shuffle seed 42. Durable took 812.492 seconds, Durable Tools 28.009 seconds and QuickJS 32.827 seconds. Vet and Staticcheck v0.8.2 passed using the local module cache.

```sh
source scripts/project-env.sh
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1
export GOPROXY="file://$GOMODCACHE/cache/download" GOSUMDB=off
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec '
  ip link set lo up
  make test TEST_FLAGS="-count=1 -shuffle=42 -timeout=90m"
  make vet staticcheck
'
```

The full suite also covers existing Go SQLite and Durable recovery behaviour. It does not establish conformance to the new v1.8.0 storage format.
