# Durable conversation and document observer lifetime

Go `8214d0c3b2c2d998f356f3f5b2bc835af5c7d43b` separates an observer's detach guard from the first revision returned to its caller. A bound `Detach` no longer keeps that first revision alive after a later publication. A caller that retains the observation still owns its initial value. Attaching to a missing conversation now returns `Conversation <id> does not exist` without installing a mount.

## Source crosswalk

The tests and implementations in `harness-observers.test.ts`, `harness-view.test.ts`, `harness-view-run.test.ts`, `src/harness/view.ts` and `src/harness/task-graph.ts` matched pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The three unchanged originals passed 56 tests under Node 22.23.5 and Vitest 4.1.12 in loopback isolation. The changes to `harness-view.test.ts` and `harness-view-run.test.ts` remove per-case timeout overrides; their assertions are unchanged.

| Pinned `harness-observers.test.ts` | Native witness |
| --- | --- |
| 295–344: release the first value and attach context while retaining only detach | `TestV180ObserversDoNotKeepFirstRevisionOrAttachContext` updates a real conversation and document, then uses weak references to the retired readonly nodes and independent attachment contexts. Conversation and document arms are covered; the synchronous task-graph arm was covered in the [follow-up packet](task-graph-observer.md). |
| 356–368: missing conversation, SQLite arm | `TestV180AbsentConversationDoesNotMountOrFailSession` checks the exact error, no registered mount/subscription and a usable Session. |
| 371–412: last detach while a new observer waits, then both thinking levels are high | `TestV180PendingObserverHydratesAfterLastMountDetaches` holds an actual SQLite publication, waits for the new attachment to reach the barrier, detaches the old mount and checks a new mount plus the next entry revision. Go reads an adopted snapshot after the barrier; this covers the observable race outcome, not the original's separate entry-row scan timing. |

Go's `WatchTaskGraph` is asynchronous and its context governs the watch lifetime. It does not stand in for the synchronous task-graph observer or its attachment-only context. The source's memory and Chord Store backend arms are outside this SQLite packet.

## Verification

On unchanged `f22937be`, the detach-only test retained both first revisions and the absent-conversation test returned the old diagnostic. Both attach contexts were collectible, and the publication-race test passed before any change. All three groups passed five consecutive rounds after the fix. The broader focused run passed 139 Go tests (`(Observer|^Test.*(View|Transcript|TaskGraph|WatchAddress)|^TestV180PendingObserver|^TestV180AbsentConversation)`, seed 42). No test deadline changed.

```sh
source scripts/project-env.sh
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1 GOPROXY=off GOSUMDB=off
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec '
  ip link set lo up
  go test ./durable -run "^TestV180(Observers|AbsentConversation|PendingObserver)" -count=5 -shuffle=42
'
```

The full offline `make test TEST_FLAGS='-count=1 -shuffle=42 -timeout=90m'` passed on `8214d0c3` with Go 1.27.3 (Durable: 823.504 s). `make vet` and `make staticcheck` passed in the same loopback-only setup, with Staticcheck resolving modules from the local cache. A fresh clone reproduced the pinned path and test inventories and complete npm catalog differences. No live or release checks ran.
