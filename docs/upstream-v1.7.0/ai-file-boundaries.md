# AI file-boundary inventory receipt

This isolated lane is on `port/parity-file-boundaries` at native base `a4d3e43cb6985d72041e4c39e02b212878cba1de`, resolved from `a4d3e43c` in `/work/go-ai`. Its only accounting changes are the v1.7.0 assertion validator, crosswalk and byte-pinned file ledger. The tested tooling/evidence commit is `784af669af06bec234c549abdc84e3f6f2568d75`.

The upstream target remains `fb0fe823539f6d04850f6e34748c01f01f212e1f`. The detached checkout `/work/port-lanes/.schema-equal-v170-source` supplied exact source bytes and its pinned Git mirror. This lane inspected the 13 owned files but did not rerun their live-provider matrices and made no credential claim.

## Disposition

Each row in `assertions/ai-file-boundaries.jsonl` records the exact SHA-256, zero directly scoped assertion sites, helper/case cause, related native control where one exists, and the live/JavaScript/helper boundary. The file rows remain separate from the 8,475 mapped/partial/unmatched source assertion sites.

| File | Representation | Helper-only cause | Related native control |
| --- | --- | --- | --- |
| `abort.test.ts` | gap | 43 cases call three helpers containing nine expect sites | immediate abort and transcript replacement |
| `classifier-images-live.test.ts` | gap | three provider cases call `expectColors` | classifier image payload/request boundary |
| `empty.test.ts` | gap | 124 cases call four helpers containing 17 expect sites | OpenAI production-path empty/blank/assistant transcript control |
| `google-thinking-disable.test.ts` | supplemental | nine cases call one E2E helper containing six expect sites | Gemini 2.5 disabled-thinking request shaping |
| `image-tool-result.test.ts` | supplemental | 42 cases call two helpers containing 17 expect sites | public image/mixed tool-result transform and JSON |
| `images.test.ts` | supplemental | two cases call two helpers containing six expect sites | public text-plus-image transport and response |
| `interleaved-thinking.test.ts` | supplemental | four cases call one helper containing seven expect sites | public Anthropic signed-thinking/tool replay |
| `openai-responses-tool-result-images.test.ts` | supplemental | four cases call one helper containing 14 expect sites | Responses `function_call_output` placement |
| `pre-generation-error.test.ts` | supplemental | one case calls `expectMissingAuthThrows`; its toThrow is in the helper | public pre-dispatch missing-auth error |
| `responseid.test.ts` | gap | eleven cases call one helper containing three expect sites | simulated native response-ID retention |
| `tokens.test.ts` | gap | 32 cases call one abort-token helper containing eleven expect sites | simulated early-usage retention on abort |
| `tool-call-without-result.test.ts` | supplemental | 31 cases call one helper containing five expect sites | production orphan tool-call transcript projection |
| `unicode-surrogate.test.ts` | supplemental | 93 cases call three helpers containing nine expect sites | exact text and lossless WTF-8/native serialization boundary |

The native controls are related evidence only. They do not turn helper assertions into direct case sites, and do not establish live-provider acceptance for the credential-gated matrices.

## Accounting and verification

All commands used `scripts/project-env.sh`, `CGO_ENABLED=0`, Go 1.27.3, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1`, and the shared `/work/port-lanes/.v170-focused-verify.lock` where execution required serialization.

- `inventory.ts ... --check`: 1,400 changed paths; 324 pinned test files; 23 changed test-file paths.
- `assertions/validate.ts <oracle> <pinned-git-mirror>`: 8,475 scoped assertion locators across 311 directly scoped paths. All 324 inventory paths were explicitly represented; 13 file rows have zero direct assertions. Exact Oracle and Git bytes matched.
- `test-crosswalk.ts --check`: the same 8,475 sites and 311/324 split; no file-level row was relabeled as `mapped`.
- Focused evidence anchors for all related native controls passed twice across the root, `./tests`, Anthropic, Google and OpenAI Responses packages, with no skipped focused tests.
- Scoped `go vet` passed for those five packages; pinned Staticcheck v0.8.2 passed for the same package set.
- `git diff --check` passed before the tooling/evidence commit.

This is an inventory-accounting and evidence-boundary receipt, not full acceptance, acceptance profiling, a live-credential run, a hosted gate or release authorization. No push was performed.
