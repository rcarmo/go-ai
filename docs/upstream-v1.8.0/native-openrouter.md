# Native OpenRouter catalog parity

The Go API-key and OpenRouter OAuth runtime views now return distinct chat, image and classifier lists. Only chat rows are filtered by `/models/user`. The typed result and credential-scoped cache retain the other rows, with copies detached from callers and the built-in registry. `PersonalizeOpenRouterModelEntry` and `ResolveOpenRouterModelEntry` take a `ModelsStoreEntry`; existing chat-only functions still work.

`BuildOpenRouterCatalog` takes three raw JSON listing arrays (default/chat, images, decisions). It selects the dedicated image API only when `/api/v1/images` is listed without `/api/v1/chat/completions`. Otherwise it selects chat images. The builder neither fetches listings nor replaces built-ins. The [1,845 published records](native-catalogs.md) still match.

## Assertion register: personalisation

The target is pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. Source and test bytes matched. Prior pinned receipts record four passing originals in `openrouter-user-models.test.ts` and six in `image-model-data.test.ts`. This slice did not start Node, run a live provider request, or add another backend.

| Pinned case | Native witness and credited assertion |
| --- | --- |
| `openrouter-user-models.test.ts:64–95`, allowed and blocked chat IDs | `TestV180NativeOpenRouterPersonalizeTyped/200`: listed rows remain in chat input order; blocked chat is removed. The request uses the configured base, `/models/user`, and the bearer. |
| Same case, limits and pricing | `/200`: top-provider limits win; absent/null/zero limits keep the catalog values; a reported negative rate is zero; output and cache rates match the fixture. |
| Same case, non-chat rows | `/200`: image and classifier rows keep their IDs, types, metadata and selectors. Go groups by operation and returns detached values; it does not preserve JavaScript object identity or arbitrary interleaving between operation types. |
| `openrouter-user-models.test.ts:99–110`, denied or missing list endpoint | `/401`, `/403`, `/404`: unfiltered catalog values are returned as detached copies. |
| Native cache compatibility | `TestV180NativeOpenRouterTypedCache` checks key/endpoint isolation, zero HTTP requests in cache-only reads, old chat-only entries and writes, and preservation of the last good record after a 500. `TestV180NativeOpenRouterExplicitEmptyTypedCache` distinguishes explicit empty typed lists from absent legacy lists. |
| Public credential views | `TestOpenRouter120RuntimePerKeyIsolationAndClassifierPreservation` checks both image and classifier lists alongside API-key filtering and OAuth cold/cache-only reads using stub credentials. No live OAuth exchange. |
| Native ownership and parser boundaries | `TestV180NativeOpenRouterChatMetadataDetached` checks a thinking map, nested routing and OpenAI/Anthropic compatibility flags across baseline, result and cache. `TestV180NativeOpenRouterChatIgnoresImageOnlyPricingMetadata` verifies that unknown image pricing cannot drop a valid chat row. |

## Assertion register: discovery

| Pinned case in `image-model-data.test.ts` | Native witness in `TestV180NativeOpenRouterBuildCatalog` |
| --- | --- |
| 47–54, independent image price | `separate image output rate`: input 0.5, output 3, image output 60 per million tokens, with zero cache rates. |
| 56–69, absent endpoints | `no endpoint defaults to chat`: image kind and distinct selector, input/output modalities, and exact prices. |
| 71–84, endpoint selection | `only the images-only endpoint uses direct`: both endpoints and chat-only select chat images; dedicated-only selects direct images. |
| 86–94, one ID with two operations | `same identity separate typed operations`: both rows survive with separate operation types and the expected modality order. |
| 96–105, unqualified rows | `skip unqualified listings`: no tool-less chat row and no image/decision rows without their respective output modalities. |
| 107–126, decisions | `deduplicate decision models with exact routing metadata`: one System One record after repeated rows, exact endpoint metadata, text input, price, context and image request compatibility. |

`TestV180NativeOpenRouterCatalogAliasesLimitsAndValidation` checks source-derived Anthropic alias/batch routing, thinking metadata and fallback limits. It also checks native malformed and oversized listing refusal without returning a partial catalog. This does not verify how a live service supplies or updates its listings.

## Verification

On unchanged `c9400f35`, the new typed and discovery calls did not compile because the APIs were absent. The legacy ownership witness compiled and showed mutation reaching both the caller's baseline and the stored catalog. `e08d1a69` adds typed support and clone isolation. The first implementation let malformed image pricing make a valid chat row disappear; the regression ran red there and `96e6a99e` restores the independent chat and image pricing paths. The final targeted tests passed five rounds. The broader pass ran 150 tests, and generated-file and full-record checks matched the published catalogs.

The full shuffled offline Go suite (seed 42, Durable 498.380s), vet and Staticcheck passed on `96e6a99e` with Go 1.27.3.
