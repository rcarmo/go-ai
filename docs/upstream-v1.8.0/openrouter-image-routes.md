# OpenRouter image routes

Go `c60497cd9678f099b6c3992f2f0ac69dd2e48d0b` routes `openrouter-chat-images` to `POST /api/v1/chat/completions` and `openrouter-images` to `POST /api/v1/images`. The selector determines the endpoint even when the model emits images only. Both routes use the same Go request lifecycle, including API-key resolution, per-request HTTP client, header precedence, payload and response hooks, cancellation and explicit retries. They do not retry by default.

Callers with a hand-defined model that uses the old selector for chat completions should set `images.ImagesApiOpenRouterChat` (`goai.ImageApiOpenRouterChat` in typed model records). Direct calls to `openrouter.GenerateImagesOpenRouter` now use the dedicated route; `openrouter.GenerateImagesOpenRouterChat` uses chat completions. Built-in records already carry the right selector.

## Wire witnesses

The oracle is pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The nine chat, three direct and 19 related catalog/model originals passed unchanged on Node 22.23.5 and Vitest 4.1.12 after byte checks. The Go witnesses call the public entry point and send real requests to loopback servers. On unchanged `032ca99b`, chat returned `no image provider registered` and the dedicated selector posted to `/api/v1/chat/completions`. The manifest witness also failed on the exact v1.8.0 structure hash, and built-in lookups returned the old Gemini selector and no legacy FLUX 3 image row.

| Upstream case | Native witness in `tests/openrouter_images_v180_test.go` |
| --- | --- |
| `openrouter-chat-images.test.ts:53` text and image | `TestV180OpenRouterChatImages/text-and-image`: endpoint, method, model, ordered modalities, user message, `stream: false`, response ID and ordered output. |
| `:88` abort | `…/abort`: pre-abort diagnostic, cancellation of an admitted request and server-side context cancellation. Go can short-circuit before the peer sees an already-cancelled call; it does not expose JavaScript signal object identity. |
| `:117` final result for an image-only model | `…/image-only`: receives an image and sends only the `image` modality with no `image_config`. |
| `:141` aspect ratio and size | `…/image-config`: nested `aspect_ratio` and `image_size`. |
| `:171` finish error and billed zero | `…/error-and-zero-cost`: exact diagnostic, empty output, response ID, explicit provider cost and numeric zero. |
| `:218` missing choice and choice errors | `…/missing-choice-and-choice-errors`: exact no-choice, blank-choice/top-level fallback and `IMAGE_SAFETY` diagnostics. |
| `:284` billed cost on success | `…/reported-cost`: billed `0.042`, reasoning zero, omitted image-token split. |
| `:328` completion token subsets | `…/token-subsets`: reasoning and image tokens are subsets of completion tokens; separate image/text rates and a false provider-cost flag. |
| `:371` retry default | `…/does-not-retry-by-default`: one request on a 500. |
| `openrouter-images.test.ts:18` direct request and response | `TestV180OpenRouterDirectImages/request-and-result`: exact `prompt`, `response_format`, `input_references`, `aspect_ratio`, `resolution` and hook mutation; inline PNG and usage, including direct billed cost without `is_byok`. |
| `:78` abort | `…/abort`: the same native transport cancellation controls on the dedicated endpoint. |
| `:97` refusals | `…/refusals`: 500 status and body, one attempt, exact no-image and missing-media-type diagnostics. |

Existing Go chat fixtures now name the chat route explicitly. The retained controls cover HTTP error bodies, request-local transport, identity headers, explicit retries and hook errors. The transport still returns Go's established HTTP diagnostic formatting; a match on the status and detail does not establish JS formatting parity.

## Image catalog

The Go generator consumed the byte-verified `pi-ai-1.8.0.tgz` schema-v6 catalog. It checks the exact released manifest and provider hashes. Full-record comparison passed on all 75 public typed image records: 12 OpenRouter chat-image records, 56 OpenRouter direct-image records and seven Radius `pi-image` records. The compatibility registry uses a detached copy of the same bundled snapshot, replacing its older 55-row file. `TestV180OpenRouterImageCatalogRoutes` checks both public lookups and sends Gemini chat-image and FLUX 3 direct-image requests. `TestV180BuiltinImageCatalogSnapshotIsDetached` checks Radius routing metadata, per-image prices and ownership; it does not exercise a live Radius request or change billing calculation.

- `images-models.test.ts:389`: the new selectors and provider membership are covered by the full image-record comparison and loopback lookup witness. The full JavaScript provider/auth fixture has no single equivalent Go mapping.
- `image-model-data.test.ts:56,71,86`: published selector values and separate operation records are retained. The synthetic `buildOpenRouterCatalog` cases classify raw endpoint lists; the Go generator hydrates published rows and does not implement that discovery algorithm. These cases are partial.
- Chat (1,701) and classifier (83) still use their v1.7.0 snapshots. The comparator verifies them separately and rejects drift in any of the three generated files. The v1.8.0 chat and classifier refresh, live provider checks and other changed AI tests are open.

## Verification

Five targeted rounds and 110 broader Go tests passed with loopback only. The regeneration comparator byte-matched the generated files, compared every full record against its pinned input and rejected the three metadata mutations in its negative self-test. No credentials were used.

The full shuffled offline suite (seed 42, Durable 493.072 s) and vet passed on `c60497cd`. Staticcheck flagged the capitalised missing-prompt error. `0c9d29fa` adds a line-specific exception for the pinned diagnostic and strengthens the HTTP failure, cost presence and missing-prompt assertions without changing executable provider code. The strengthened tests passed five rounds; vet and Staticcheck passed on `0c9d29fa`.

To reproduce the mixed-snapshot check at `c60497cd`, use the two pre-extracted offline package inputs below. The [current verifier](native-catalogs.md) uses only v1.8.0:

```sh
PI_AI_MODELS_GENERATED_JS=/path/to/pi-ai-1.7.0/package/dist/models.generated.js \
PI_AI_IMAGE_MODELS_GENERATED_JS=/path/to/pi-ai-1.8.0/package/dist/models.generated.js \
CGO_ENABLED=0 GOPROXY=off GOSUMDB=off \
make check-model-regeneration check-model-regeneration-self-test
```
