# Non-live Durable v1.7.0 validation

## Scope

- Lane base: `bffe9324b1554023ef24b933aaaa06f149364558`
- Source pin: `fb0fe823539f6d04850f6e34748c01f01f212e1f`
- Scope: SQLite publication, ownership, cancellation, recovery, storage and tool contracts.
- Gortex anchors: `go-ai/durable/session.go::Session.Snapshot`, `go-ai/durable/session.go::Session.taskSnapshotView`, `go-ai/durable/task_scheduler.go::taskScheduler.run`, `go-ai/durable/context_read.go::Session.contextView`, `go-ai/durable/session_failure.go::sessionStorage.Snapshot`.

## Baseline run

Environment: Go 1.27.3, `CGO_ENABLED=0`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1`, shared verification lock, `-count=2 -shuffle=42`. `durable/tools` passed in 48.724s; `durable` was red after 229.177s with demonstrated non-live groups.

At that baseline, failing groups included task recovery preparation/dispatch, synchronous document observer ownership, empty-batch rollback, deciding/final failure matrices, selected ancestor guards, codemode runtime identity fences, interrupted accounting, task/input receipt preservation, parked-scope aging, SQLite conformance, missing legacy `frames` fixtures, tool continuation ordering, and storage snapshot/adapter read preservation. These are ordinary SQLite/native failures, not live-provider exclusions.

The broad run is evidence of remaining offline work, not a pass claim. The exact v1.7.0 ledger rerun then passed twice, shuffled: `durable` in 453.420s, `durable/tools` in 5.383s, provider controls, and `internal/quickjs` in 34.553s. This validates represented pinned contracts despite unrelated broad-suite failures.

## Integrated checkpoint

`47891dc414b1a2db94303b883d5312ee2f62f3ef` passed all [131 selected Durable groups](non-live-durable-checkpoint-tests.txt) with shuffle seed 42 in 153.579 seconds. The selection includes the storage regressions, recovery append and handover fault witnesses, and nested live-slot settlement. The run used Go 1.27.3, the shared verification lock and a loopback-only network namespace. The live-slot tests also passed twice at `7eaf4dda`, where vet and Staticcheck passed.

The nested live-slot commit adopts the terminal summary and descendant removal with settlement. In the exceptional isolated UTF-16 case Go uses a private storage carrier; mounted read-only and observation values expose `summary.error`. Raw SQLite rows for that case differ from upstream.

The [comparative call-path audit](gortex-parity/call-structure.md) also identified sibling cancellation before join. Its fix and the remaining Azure loopback fixture correction were still under review at this checkpoint. The full offline suite must run on the combined candidate before promotion to `main`. No live-provider or release acceptance work is included.

To reproduce this selection on Linux, from the repository root:

```sh
source scripts/project-env.sh
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1
selector="^($(paste -sd'|' docs/upstream-v1.7.0/non-live-durable-checkpoint-tests.txt))$"
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec \
  'ip link set lo up; exec go test ./durable -run "$1" -count=1 -shuffle=42 -timeout=15m' sh "$selector"
```

## Full offline audit after provider integration

The full shuffled suite at `399ef4a6ebaad28379b1df0c3bcfdf1265a0ebc0` returned a non-zero exit. All packages except `durable` passed, including `durable/tools` in 22.193 seconds and `internal/quickjs` in 30.664 seconds. None of the 18 failures from the previous shuffled Durable audit recurred. The Durable package ran for 839.234 seconds and reported two submission-wait deadlines:

| Test | Wait |
| --- | --- |
| `TestTaskRecoveryToolOutcomePanicRollbackFallbackAndReopen/panic/sqlite` | First submission settlement after the injected application callback panic |
| `TestTaskRecoveryGenerationDecidingFinalFailureMatrix/sqlite/deciding/uncertain-before` | Submission settlement after reopening the uncertain SQLite deciding append |

An earlier preflight timed out in `TestRead120InvocationModelLimitsAndNonvision/negative-width`. The case did not recur in the full run. These results do not establish the causes of the deadlines. The full offline gate was red on this candidate, which did not include the sibling-abort witness.

Reproduce with Go 1.27.3 and the environment shown above, using the same loopback-only namespace and lock:

```sh
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec \
  'ip link set lo up; exec make test TEST_FLAGS="-count=1 -shuffle=42 -timeout=90m"'
```

## Combined offline gate

Runtime commit `9427b284475c021390799b0fd8225e74b1f0515d` passed the full shuffled Go suite with Go 1.27.3 on Linux arm64, `CGO_ENABLED=0`, seed 42, and the loopback-only command above. `durable` passed in 792.239 seconds, `durable/tools` in 26.701 seconds and `internal/quickjs` in 32.429 seconds. Neither recovery deadline from the preceding full audit recurred. Both cases also passed 12 isolated repetitions on the preceding runtime; their earlier deadlines have no confirmed cause.

The combined candidate includes audited sibling cancellation before join and atomic live-slot summary and descendant removal. The cancellation tests distinguish confirmed rejection from uncertain storage settlement, verify the first cause, and compare stored child terminal receipts with stored parent decisions. The new nested tests and selected cancellation controls passed twice after the merge (13.825 seconds). Three unchanged upstream nested-tool cases passed against pinned bytes before integration.

Vet and Staticcheck v0.8.2 passed on the same runtime commit. A fresh clone verified 8,475 direct assertion locators across 311 paths, all 324 inventory files, and 1,400 changed paths. The 3,964 partial and 284 unmatched assertions retain their recorded dispositions. This gate did not use live providers, alternate Durable engines, or real Windows PowerShell. It did not run acceptance profiling or hosted release checks.
