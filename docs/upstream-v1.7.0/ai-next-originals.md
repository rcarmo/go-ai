# Unchanged AI originals: next packet

## Original and native checks

The lane starts exactly at native `07097a65a427a597577dc914624dc6818da8bbdb` and ports five unchanged official pi v1.7.0 originals at `fb0fe823539f6d04850f6e34748c01f01f212e1f`:

| Source | Git blob | SHA-256 |
| --- | --- | --- |
| `packages/ai/test/baseten-models.test.ts` | `483fc70502009dd3cb39aa16b46e85aabd828ada` | `c5ff72a087fcc46f9401051091a2887eeaf640d1501e5f3d6c772d325f60ac01` |
| `packages/ai/test/classifier-models.test.ts` | `bf90933fa73867a84b8b2702062b01db30d6671f` | `56334a82e5263cd74cebb8bfe17f095f68f6d191f0d0c78b5869fb3c565fa13c` |
| `packages/ai/test/faux-provider.test.ts` | `afdf685b6daf17777c2f71496c9c20f6234e085c` | `1b38e24d86d4f25fa0e43ab821be2254daa3125682f024bb23822537ef984975` |
| `packages/ai/test/fetch-option.test.ts` | `6c34a3ae27501d7cba468a5212cf27ec7aff4907` | `3dccef1cbc1a84d1299a6b2aae290e04f782b0df28bf31d85c9325146b1bd578` |
| `packages/ai/test/retry.test.ts` | `340dd14d69bc0daefe73bee7c7561e2a8f5879e1` | `a92997dd5e863f29e6e2594f64a27c6d16b7ccd7d15cadc24c83deb9aa0d9a8f` |

All five checked-out source files compared byte-for-byte with their pinned Git objects before native work. Vitest 4.1.12 on Node 26.13.0 ran those unchanged files under `/tmp/go-ai/v170-focused-verify.lock` with `NODE_OPTIONS=--max-old-space-size=650`: **5 passed files, 119 passed tests, 0 failures, 0 skips**. No source file changed.

The initial public native controls established the following implementation failures against that unchanged baseline:

- Faux queue exhaustion synthesized a successful message instead of returning the pinned error; a pending response emitted `done`; thinking and tool-call streams did not observe cancellation. The provider also lacked model-aware response factories, configurable token chunks, partial tool-call deltas and registration-scoped unregister.
- `Classify` looked up the API provider before rejecting image input, so a text-only model with an unregistered classifier API did not return the pinned validation message.
- Retry classification missed the pinned temporary provider/gateway, rate-increase, queue-admission, request-completion and 525 SSL-handshake wording.

The production fixes are limited to those demonstrated contracts in runtime commit `97b15aeb` (plus its later evidence/docs descendants): public classifier validation precedes transport lookup; faux registration now follows the pinned queue, cancellation, token chunk, terminal, factory and unregister semantics; and assistant retry adds only the demonstrated wording. Baseten and request-local fetch originals already passed unchanged native controls, so they received no production change.

The bounded native selectors use the public `goai`, classifier transport, faux registration and request-transport paths in:

- `inference/provider/openai/baseten_models_v170_test.go`
- `inference/provider/faux/v170_unchanged_original_test.go`
- `tests/classifier_models_v170_unchanged_test.go`
- `tests/fetch_option_v160_test.go`
- `tests/retry_v170_unchanged_original_test.go`
- `oauth/classifier_availability_110_test.go`
- `oauth/public_oauth_upstream_test.go`

## Limits and credential boundaries

The selected originals contain no live credential requirement. Their requests are intercepted by in-process transports, loopback fixtures or generated catalog controls. The GitHub and OpenAI classifier credential cases use synthetic stored credentials and no external provider call. No live-only provider case, secret, subscription account or external network behavior is claimed by this packet.

JavaScript promise-returning faux factories are represented by synchronous native response factories with the same context, state and model contract; this is a language adaptation, not an unrepresented behavioral gap. The native stream emits the same public start/delta/end/terminal event order and rejects an unregistered API through the production registry.

## Focused verification

```sh
source scripts/project-env.sh
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1 GOTOOLCHAIN=go1.27.3
flock -w 300 /tmp/go-ai/v170-focused-verify.lock go test \
  ./inference/provider/openai ./inference/provider/faux ./tests ./oauth \
  -run '^(TestV170BasetenModelsUnchangedOriginal|TestV170FauxUnchangedOriginalPublicPaths|TestV170ClassifierModelsUnchangedOriginal|TestV170RetryUnchangedOriginalClassification|TestV170RetryUnchangedOriginalCalls|TestSourceV160FetchOption|TestOpenAI110ClassifierAvailabilityRequiresAPIKey|TestGitHubCopilotAuthDetailsAndClassifierCatalogUpstream)$' \
  -count=2 -timeout=120s
flock -w 300 /tmp/go-ai/v170-focused-verify.lock go vet \
  ./inference/provider/openai ./inference/provider/faux ./tests ./oauth
flock -w 300 /tmp/go-ai/v170-focused-verify.lock \
  go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 \
  ./inference/provider/openai ./inference/provider/faux ./tests ./oauth
```

The exact assertion manifest is `docs/upstream-v1.7.0/assertions/ai-next-originals.jsonl`; the existing v1.7 validator checks its source byte fingerprints, locators and native anchors. It contains the five selected source fingerprints, 82 case records and 246 direct assertion sites (245 mapped, one language-adaptation partial), plus two supplemental records for helper-delegated fetch cases that the validator's direct-`expect` locator grammar cannot represent as case records. The crosswalk covers all 80 directly locatable cases and assertions, and the supplemental public controls preserve the two delegated custom-fetch assertions.

Final bounded validation at runtime commit `97b15aeb` with later receipt-only commits passed under Go 1.27.3, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2`, `GOFLAGS=-p=1` and the shared focused lock:

- the focused selector passed across `inference/provider/openai`, `inference/provider/faux`, `tests` and `oauth` with `-count=2`;
- `go vet` passed for those four packages;
- Staticcheck v0.8.2 passed for those four packages;
- the assertion validator reported **3,669** locators against both the Oracle files and pinned Git bytes;
- the crosswalk checker reported **3,669** scoped sites across **149 of 324** inventoried paths;
- `git diff --check` passed and the lane ended clean.

No full acceptance, profiling gate, hosted CI or push is part of this receipt.
