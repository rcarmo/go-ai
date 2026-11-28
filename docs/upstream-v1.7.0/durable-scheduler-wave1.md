# Durable scheduler and recovery parity, wave 1

This bounded comparison owns the exact v1.7.0 originals in the 16 `packages/durable/test/harness-*.test.ts` files recorded by the accompanying assertion ledger. The source pin is `fb0fe823539f6d04850f6e34748c01f01f212e1f`; the native lane starts at `cf4520bda26f70ca68648a697ca5ee96fa5b4012`.

## Original verification

Every owned file matched its pinned Git blob and its detached SHA-256 fingerprint before the native baseline. The 348 test declarations contain 1,161 direct scoped assertion sites; Vitest reports 355 cases because one or more declarations instantiate repeated cases.

Vitest 4.1.12 ran from the Durable package with the package config and the shared `/work/port-lanes/.v170-focused-verify.lock`: **16 files passed, 355 tests passed, 0 skipped** in 15.63 seconds. A root-level invocation failed to resolve package build exports; it is a harness invocation error, not an original or implementation result. The package-level run is the authoritative original result.

```sh
cd "$PI_MIRROR/packages/durable"
flock /work/port-lanes/.v170-focused-verify.lock node ../../node_modules/vitest/dist/cli.js --run \
  test/harness-scheduler-retention.test.ts test/harness-signals.test.ts \
  test/harness-sleep.test.ts test/harness-storage-failure.test.ts \
  test/harness-structured-output.test.ts test/harness-structured.test.ts \
  test/harness-submissions.test.ts test/harness-submit-in-commit.test.ts \
  test/harness-task-graph.test.ts test/harness-tasks-recovery.test.ts \
  test/harness-tasks.test.ts test/harness-telemetry-options.test.ts \
  test/harness-telemetry.test.ts test/harness-tool-parks.test.ts \
  test/harness-tools-recovery.test.ts test/harness-tools.test.ts
```

## Baseline and demonstrated fix

Before production changes, the unchanged native baseline failed `TestSession120FatalReadLatchedAndClosed`, `TestSession120CallerCancelledBackendReadDoesNotFailSession`, and `TestSession120InvalidReadAndCallerCancellationAreRecoverable` when the public Storage decorator embedded the concrete SQLite backend. Session's read guard bypassed the decorator's authoritative `Snapshot`, so injected failures or caller cancellation never reached the failure classifier.

The fix uses the exact-concrete SQLite fast path only for a direct `*SQLiteStorage`. Decorators continue through their public `Snapshot` method. The originating call retains its own backend error or cancellation; only later calls receive `SessionFailed`. The change preserves direct SQLite publication images, ownership, cancellation classification, redaction and all existing limits.

The unchanged test source already translated the relevant original storage-failure assertions. Its comment now records the pinned source locator. A wider selector exposed several pre-existing native controls that do not provide a clean repeated receipt in this lane. They are excluded from the receipt and the ledger uses the nearest passing public controls with partial status instead of claiming those failed controls as evidence.

## Native controls

The public SQLite-focused selector covers 233 top-level controls across scheduler retention, signals, sleeping and wake state, storage failure, structured and tool output, submissions, transaction admission, task ownership/recovery/graph, telemetry, tool parks and recovery. Under the project environment, `CGO_ENABLED=0`, one Go package worker, two `GOMAXPROCS` and a 650 MiB heap limit, it passed twice:

```sh
source scripts/project-env.sh
export CGO_ENABLED=0 GOFLAGS=-p=1 GOMAXPROCS=2 GOMEMLIMIT=650MiB
flock /work/port-lanes/.v170-focused-verify.lock \
  go test ./durable -run "$WAVE1_SELECTOR" -count=2
```

The focused run completed in 172.731 seconds. The exact selector is generated from the receipted `nativeTests` table in the accompanying ledger. Vet and Staticcheck v0.8.2 also passed under the project environment.

## Limits

The ledger distinguishes the directly demonstrated mapped fix from partial public controls. Partial records intentionally do not claim byte-level JavaScript identity, private `MemoryStorage` storage-call order, Chord callback envelopes, promise objects or TypeScript-only shape checks. The native controls use the production public paths and SQLite; no alternate backend or weakened assertion substitutes for storage. This is a bounded parity slice, not full acceptance, release preparation, acceptance profiling or a push.
