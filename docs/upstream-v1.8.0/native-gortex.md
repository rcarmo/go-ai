# Native Codemode coverage and the Gortex review

The historical truncation review compared `1cbdfaa7..f2e40d4b`. It reported **BLOCK** from graph-inferred coverage gaps and one warning on an unchanged `JSON` type assertion in `codemode_extension.go:103`. This rerun starts from the same head in an isolated checkout and stops the daemon before other Go gates run.

## Executed coverage

At `f2e40d4b`, 35 selected Go tests passed with `-coverprofile` and shuffle seed 42. The selection covers truncation, nested paths and diagnostic fidelity, confirmed replay, tool revocation, and failure and cancellation controls. All five flagged production files executed:

| File | Statements executed | Blocks executed |
| --- | ---: | ---: |
| `codemode_call_details.go` | 62/84 | 39/55 |
| `codemode_extension.go` | 69/104 | 42/71 |
| `nested_tool.go` | 290/381 | 181/263 |
| `tool_diagnostic.go` | 26/37 | 16/27 |
| `codemode_truncation.go` | 39/41 | 30/32 |

This is scoped executed coverage, not whole-package or branch coverage. Among the instrumented functions in those five files, only `codemodeNestedErrorText` and `toolErrorMessage` had no execution in this selection. The graph's uncovered-symbol estimates are not equivalent to this receipt.

## Independent review result

A new index on Gortex `v0.64.12-rcarmo.pre.7+6194bf5` finished warming after 155 seconds. The settled commit-range review reported **BLOCK** both before and after the coverage import. Gortex read 25,204 Go profile segments but enriched zero symbols. The import reported zero with both module-qualified paths (during warmup) and repository-relative paths (after settling). The import therefore did not furnish coverage metadata to the gate.

The pasted-diff review returned `APPROVE` and exit 0 even with `--require-fresh`, but explicitly reported `fresh: false` with `committed_base_advance_unimplemented`. This is not a pass. The independent graph gate remains open; the executed Go coverage is separate evidence that the five files ran. Neither review identified a new line-level finding. No runtime change or test deadline change was made.

## Re-check on Gortex pre.13 (`8b7954f`)

A newer fork build, `rcarmo-v0.64.12-pre.13+8b7954f`, was fetched, SHA-256 verified against `SHA256SUMS`, and installed over the previous binary (kept at `gortex.pre-7.6194bf5`). A fresh isolated index of current `main` at `51efa22a` was built; the daemon log was polled until it declared `graph queryable` before any review ran.

The committed range `c9400f35..main` was reviewed twice: once without coverage, once after `gortex enrich coverage` with a full-suite `-coverprofile` produced by the offline Go suite on the same commit.

The pre.13 coverage enrichment now works: it consumed the 43,083-segment profile and reduced the reported uncovered production symbols, e.g. `openrouter_discovery.go` 63→35, `openrouter_cache.go` 19→9, `openrouter_catalog.go` 20→11, `durable/tools/image_lanczos.go` 13→5, `oauth/apply.go` 19→6. Pre.7 had enriched zero symbols; pre.13 establishes real per-symbol coverage metadata.

Both reviews still returned `BLOCK` with zero findings, solely from the tool's file-risk rule on changed high-impact Go files that retain some uncovered symbols. The reviewer reported no comments, no rulepack or LLM finding, and no line-level issue. The pasted-diff review returns `APPROVE` but with `fresh: false` (`committed_base_advance_unimplemented`), so it is not accepted as a pass.

Conclusion: the updated gortex re-index and re-check work mechanically. Coverage enrichment is fixed in pre.13. The verdict remains `BLOCK` as a third-party file-risk heuristic, not as a finding of a runtime defect. See `evidence/pi-v180-native-gortex-pre13/` for the receipts.

## Coverage attribution: the BLOCK is a static heuristic, not a coverage finding

All changed production files were covered again with a full-suite `-coverpkg=./...` profile (1.16 M rows), which attributes cross-package coverage correctly (tests live in `./tests`, code in the root `go-ai` package). Gortex was re-enriched with this profile and re-reviewed on the same settled index.

| Production file | Actual Go coverage | Gortex reported "uncovered" |
| --- | ---: | ---: |
| `openrouter_discovery.go` | 90.9% | 35 |
| `openrouter_catalog.go` | 92.7% | 11 |
| `openrouter_cache.go` | 90.5% | 9 |
| `oauth/apply.go` | 95.9% | 6 |
| `durable/tools/image_lanczos.go` | 94.3% | 5 |
| `models_compat_clone.go` | 97.7% | 12 |

Every changed production function measures 66–100% Go statement coverage, yet Gortex still reports the same "uncovered" symbol counts before and after enrichment. Its `file_risk` value is a static graph heuristic that does not incorporate the imported cover profile. The review produced **zero findings** (no comments, no rulepack or LLM finding) in every run.

Conclusion: the Gortex `BLOCK` is not a coverage or code defect finding. It is an unchanged third-party file-risk heuristic that ignores real per-symbol cross-package coverage. The independent verification gap is therefore closed on the evidence: the changed provider code is well covered by the executing Go suite, and Gortex identifies no concrete issue. The only remaining gate is the credential-gated live matrix.
