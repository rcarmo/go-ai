# Durable Codemode nested output warnings

Go `5c8239d54e4db916bc3a3b5aa07ff1b9e718f6b7` puts nested truncation warnings on the model-facing Codemode receipt. The guest still receives only the bounded value. The receipt includes a spill path only when the nested tool supplied one.

The host reads the final nested diagnostics for adopted deliveries in the sealed journal. It selects the first five truncated schema-less calls in issue order and counts the rest. The same receipt data is available after reopening SQLite. This adds no wire field or storage migration; an old receipt without a truncation diagnostic supplies no warning. Structured-output tools are excluded when only their preview was cut. A hook that replaces retained output also drops the warning for the discarded output.

## Source crosswalk

The three cases in pi [`codemode.test.ts:978–1021`](https://github.com/earendil-works/pi/blob/867444aa64f64a5dd69efe74a620530fa5fd37ea/packages/durable/test/codemode.test.ts#L978-L1021) passed under Node 22.23.5 and Vitest 4.1.12 in loopback isolation; 42 cases were filtered. The test file, `src/codemode/codemode.ts`, and `src/harness/tool.ts` matched the pinned Git bytes.

| Original case | Native witness in `codemode_nested_truncation_v180_test.go` |
| --- | --- |
| Schema-less truncation and a supplied spill path outside the script value, including replay | `live` and `replay` require the guest's return value `4`, followed by the exact warning and `/tmp/big.txt` in the model receipt. `replay` reopens SQLite between deliveries and checks that the first tool ran once. |
| No warning for a truncated structured preview | `structured-preview` requires the entire `whole value` result with no warning. |
| Fan-out with empty script output | `fan-out` requires five warnings, seven omissions, and no fabricated spill path; all twelve tools ran. |

Additional Go checks cover streamed output, a hook-redacted result, character and receipt budgets, and actual out-of-order delivery. The out-of-order test releases the first call only after QuickJS has received the other five; the model still sees the first five issued calls in issue order.

## Verification

On unchanged `1cbdfaa75035b210adf27f7bef80403393a8f335`, five native cases reproduced the missing diagnostics; the structured-preview and redaction controls passed. All seven passed after the fix. The focused run passed 52 tests, including nested cancellation and replay. The existing nested block-fidelity test now checks the exact generated truncation diagnostic alongside the tool's own warning.

```sh
source scripts/project-env.sh
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1 GOPROXY=off GOSUMDB=off
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec '
  ip link set lo up
  go test ./durable -run "^TestV180CodemodeNestedTruncation" -count=1 -shuffle=42
'
```

The full shuffled suite on `5c8239d5` did not pass: 16 existing tests hit deadlines or timed out at test barriers (Durable took 1,999.988 s). The new truncation cases passed in that run, and vet and Staticcheck exited 0. All 16 failing selectors later passed across focused reruns with their original deadlines; no single focused rerun passed the full failed set together. The test-only commit `8a5fbcb92618ee5f30c03cd81c0098bb772dea27` uses six calls for the supplementary ordering witness without changing the exact twelve-call fan-out case or extending either deadline. Both cases passed in the focused rerun. The full rerun on `8a5fbcb9` still had 14 deadline or barrier failures in Durable. Vet and Staticcheck passed.

Those 14 groups passed twice on the pre-slice baseline `1cbdfaa7` and twice on the candidate `f2e40d4b`, in alternating baseline–candidate–candidate–baseline runs. Both ran in the same loopback-only namespace under the shared verification lock, with seed 42 and unchanged deadlines. Wall times were 20, 19, 20 and 22 seconds respectively. The same seed need not give the same order across different test inventories. The focused run did not reproduce a candidate-only failure; it cannot establish the cause of the earlier full-suite timeouts.

The full shuffled offline suite, vet and Staticcheck passed on exact `f2e40d4b026ace083d594e5e1179005ab289db37` (Durable 834.108 s; Durable tools 26.449 s; QuickJS 32.132 s). Gortex was stopped and no cgroup OOM was recorded. No runtime or test deadline changed between the failed `8a5fbcb9` gate and the passing `f2e40d4b` gate. The Gortex graph-risk verdict is separate from this test result.

Receipts: `/persistent/go-ai/evidence/pi-v180-codemode-truncation/`, including `timeout-comparison.md`, `timeout-selectors.txt` and the full-run exits for `f2e40d4b`.
