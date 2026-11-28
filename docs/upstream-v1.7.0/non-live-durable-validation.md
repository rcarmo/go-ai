# Non-live Durable v1.7.0 validation

## Scope

- Lane base: `bffe9324b1554023ef24b933aaaa06f149364558`
- Source pin: `fb0fe823539f6d04850f6e34748c01f01f212e1f`
- Scope: SQLite publication, ownership, cancellation, recovery, storage and tool contracts.
- Gortex anchors: `go-ai/durable/session.go::Session.Snapshot`, `go-ai/durable/session.go::Session.taskSnapshotView`, `go-ai/durable/task_scheduler.go::taskScheduler.run`, `go-ai/durable/context_read.go::Session.contextView`, `go-ai/durable/session_failure.go::sessionStorage.Snapshot`.

## Baseline run

Environment: Go 1.27.3, `CGO_ENABLED=0`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1`, shared verification lock, `-count=2 -shuffle=42`. `durable/tools` passed in 48.724s; `durable` was red after 229.177s with demonstrated non-live groups.

Named unresolved examples include task recovery preparation/dispatch, synchronous document observer ownership, empty-batch rollback, deciding/final failure matrices, selected ancestor guards, codemode runtime identity fences, interrupted accounting, task/input receipt preservation, parked-scope aging, SQLite conformance, missing legacy `frames` fixtures, tool continuation ordering, and storage snapshot/adapter read preservation. These are ordinary SQLite/native failures, not live-provider exclusions.

The broad run is evidence of remaining offline work, not a pass claim. The exact v1.7.0 ledger rerun then passed twice, shuffled: `durable` in 453.420s, `durable/tools` in 5.383s, provider controls, and `internal/quickjs` in 34.553s. This validates represented pinned contracts despite unrelated broad-suite failures.
