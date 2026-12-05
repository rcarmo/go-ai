# Native v1.8.0 catalogs

Go `860110b28fcc5c191dc911270355cda2dc4154fe` bundles all 1,845 public model records from the pinned pi v1.8.0 package. The Go generator wrote the chat and classifier catalogs. Generating the 75 image rows again produced the existing file byte for byte.

| Kind | v1.7.0 records | v1.8.0 records | Added | Removed | Changed | v1.8.0 providers / API selectors |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Chat | 1,701 | 1,666 | 42 | 77 | 155 | 42 / 10 |
| Image | 74 | 75 | 7 | 6 | 12 | 2 / 3 |
| Classifier | 83 | 104 | 23 | 2 | 6 | 10 / 4 |

The full-record comparator checks the public registries against the published provider data, including missing and extra records, provider and operation identity, API selector, limits, rates and compatibility metadata. It reprojects Go's separately typed chat `*Compat` fields to the source key `compat` and treats omitted default chat type as `chat`. There are no unmatched records in the published snapshot. The checker uses one v1.8.0 schema-v6 manifest, its 43 provider hashes, and exact generated Go bytes. The old manifest readers remain available for historical fixtures.

## Lookup and routing

| Contract | Native witness |
| --- | --- |
| Baseten and OpenCode Go classifiers are visible through default typed lookup without colliding with chat entries. | `TestV180ProviderClassifierSystemOne` compares the actual built-in rows to the pinned fixtures. It checks `/v1/systemone` on the published Baseten host and `/inference/go/systemone/v1/systemone` on OpenCode Go, JSON state and model, environment keys and explicit-key precedence. Both use the existing System One engine. |
| Model metadata controls strict tools and mid-conversation system messages. | `TestV180ProviderToolChoiceFromReleasedCompat` uses the real built-in DeepSeek and Groq rows: `strict:true` with both parameters required on DeepSeek, omitted `strict` and one required parameter on Groq. `TestV180NativeCatalogCapabilitiesAndReferencePrices` checks `deepseek-flash` support and omission on DeepSeek V4 Pro and Claude Sonnet 4.6. |
| Zai Coding Plan pricing and Qwen reasoning map. | The same catalog witness checks China GLM 5.3 Flash and the two GLM reference prices on the API and China Coding Plan catalogs. `TestQwenTokenPlanReasoning` checks the dated low-effort entries and retains explicit null on the undated alias. |
| The catalog preserves retained aliases and does not restore retired records. | `TestV180NativeCatalogAliasesAndRemovals` checks both Haiku 4.5 IDs separately and rejects retired Anthropic, OpenCode Go, Zai China and Baseten rows. `TestV170BasetenModelsUnchangedOriginal` retains the GLM 5.2 text-only and request-dialect checks. Historical wire and capability tests decode pinned v1.7.0 fixtures for retired records. |
| Radius classifier metadata survives lookup without sharing mutable state. | `TestV180NativeClassifierCatalogMetadataIsDetached` checks `pi-decision`, `enabled`, `lab` and `providers` for Radius Jev and mutates the returned metadata before checking a fresh copy. The generator's Radius records exposed the missing `ClassifierModel` metadata fields; the patch adds them and clones their mutable values. |
| Published OpenRouter image selectors survive routing and lookup. | The [OpenRouter image routes](openrouter-image-routes.md) witnesses still pass for both endpoints. The compiler of the raw OpenRouter endpoint lists (`buildOpenRouterCatalog`) has no Go runtime equivalent. Published selector equality is not a mapping of its synthetic discovery tests. |

On unchanged `13435988`, the v1.8.0 full-record comparison failed, the two new classifier lookups were absent, and the released Groq capability did not match the Go built-in. The first generated candidate also failed to compile because Radius classifier metadata had no native fields. The next candidate matched full records; 20 existing top-level tests still had stale catalog assumptions. Updated checks use the new published values, assert removals, or keep testing historical wire behaviour through archive fixtures. The package archives and historical fixtures passed byte and full-value checks.

## Reproduction

All four v1.8.0 npm archives matched the SHA-256 and npm integrity in [inputs.json](inputs.json). The pinned Git manifests and package lock matched as well. Node 22.23.5 and Vitest 4.1.12 passed 327 unchanged original tests in ten byte-verified AI files.

Run the verifier from a clean clone against a local copy of the exact `pi-ai-1.8.0.tgz` archive. The verifier checks the archive and manifest before regenerating and comparing all three files. The negative self-test corrupts a non-ID field in each generated file and checks that regeneration rejects it.

```sh
PI_AI_NPM_TARBALL_URL=file:///path/to/pi-ai-1.8.0.tgz \
CGO_ENABLED=0 GOPROXY=off GOSUMDB=off \
make check-model-regeneration check-model-regeneration-self-test
```

The full shuffled offline suite (seed 42, Durable 481.648 s), vet and Staticcheck passed on `860110b2` with Go 1.27.3. No live credentials were used.
