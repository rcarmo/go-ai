# Synchronous Durable task-graph observer

Go `1dc15c874989b6c925eb229481ae17d131f2c49c` adds `Harness.ObserveTaskGraph`. It attaches to a readonly revision on the Session line, advances synchronously after an adopted publication and ends with the original Session failure or a close error. Cancelling the attach context afterwards does not cancel the observation. `WatchTaskGraph` remains an asynchronous watch with detached values and its own lifetime context.

Simultaneous synchronous observers share a mounted revision. A bound `Detach` retains only the guard, which releases its callback references; the last detach drops the mount. Registry and scheduler metadata changes coalesce into one refresh worker per Session. They can update the blocked reason without a commit. Observer callback failures end only the caller's attachment.

## Source crosswalk

The three test files below and the task-graph, view, Harness and Session sources were byte-checked against pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The unchanged tests passed 29 cases under Node 22.23.5 and Vitest 4.1.12 with loopback only.

| Pinned test | Go witness or boundary |
| --- | --- |
| `harness-observers.test.ts:102–137,183–192`; `harness-task-graph.test.ts:368–391` | `TestV180GraphObserverPublishesWithViewAndEnds`: empty baseline, no graph callback for entry-only commits, view and graph callbacks for one SQLite commit outside its storage append, replayable graph operations, close error and closed attachment rejection. Existing async watch close semantics are not changed. |
| `harness-observers.test.ts:139–152` | `TestV180GraphObserverEndsWithStorageFailure`: the original storage error reaches the graph even when the rejected write did not affect a task. |
| `harness-observers.test.ts:194–217` | `TestV180GraphObserverRejectsQueuedCancellation`: a held SQLite publication gates acquisition; cancellation installs no observer and delivers no callback. |
| `harness-observers.test.ts:219–261` | `TestV180GraphObserverBlockedRefreshWithoutCommit`: task creation publishes `missing_task`; registry installation emits the deletion of `blocked` and does not change the durable sequence. It does not duplicate this source case's final scheduling step. |
| `harness-observers.test.ts:295–344` | `TestV180GraphObserverReleasesFirstRevisionContextAndMount` covers the graph arm with weak references to the original readonly node and the attach context. The [view and document arms](view-observer-lifetime.md) ran in the earlier SQLite packet. |
| `harness-task-graph.test.ts:319–364` | The same lifetime test covers shared revision identity and a fresh mount after the last detach, for the synchronous observer. It does not claim matching reference identity for Go's asynchronous DTO watches or re-port the memo-specific source test. |

`TestV180GraphObserverFailureDoesNotDetachPeer` adapts the source's view-specific throwing-observer control (`harness-observers.test.ts:154–181`) to the new graph guard. It verifies error identity, reporting, continued peer delivery, and that detaching suppresses an end callback. This is not a weak-reference witness for the source's separate detached-callback collection test. The three `harness-registry-reader.test.ts` cases ran unchanged upstream; their end-to-end integrations were not newly ported.

## Verification

The first four native cases failed to compile against unchanged Go `de7aa217` because `ObserveTaskGraph` and its callback type did not exist. The candidate passed the same cases and two added guard/failure tests in five rounds. A broader seed-42 run passed 121 Go graph, observer, registry-reader, publication and view tests. Neither run extended test deadlines.

```sh
source scripts/project-env.sh
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1 GOPROXY=off GOSUMDB=off
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec '
  ip link set lo up
  go test ./durable -run "^TestV180GraphObserver" -count=5 -shuffle=42
'
```

The full offline `make test TEST_FLAGS='-count=1 -shuffle=42 -timeout=90m'` passed on `1dc15c87` with Go 1.27.3 (Durable: 829.656 s). `make vet` and `make staticcheck` passed in loopback isolation; Staticcheck resolved modules from the local cache. A fresh clone reproduced the pinned path and test inventories and complete npm catalog differences. No live or release checks ran.
