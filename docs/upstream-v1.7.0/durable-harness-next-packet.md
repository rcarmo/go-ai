# Durable harness deferred, inbox and group-commit packet

This isolated lane starts at native main `07097a65a427a597577dc914624dc6818da8bbdb` and owns only four unchanged durable originals from upstream pi v1.7.0 `fb0fe823539f6d04850f6e34748c01f01f212e1f`: deferred progress, failed-run inbox, group commit and hook reads. No alternate storage engine test was run or changed.

## Pinned originals

The detached upstream checkout was at the exact pin with no tracked changes. Each staged test matched its Git blob byte for byte before and after execution:

| Original | SHA-256 | Git blob |
| --- | --- | --- |
| `packages/durable/test/harness-deferred-progress.test.ts` | `309d29bbbd9d087a08ced5e16349718d4186195fa7ad650ef7ac359a901bce4e` | `07116cc08a11311015fdbd52bc02d535b286e8cf` |
| `packages/durable/test/harness-failed-run-inbox.test.ts` | `3973e5e7c3d0b74e0b95a0fe70281f736abac87014c344752f4fc3ae37bd6491` | `c81b48e20a0d1da2ddad4ab85d0d638a250c1d5c` |
| `packages/durable/test/harness-group-commit.test.ts` | `980be6fc6b5ec19dfaaac0fa860f43104e95089f28d97ad3d409946464d18718` | `47c366057ac55b82c3a7a5407dfb933438197afb` |
| `packages/durable/test/harness-hook-reads.test.ts` | `d04265c97672ba7fde44d525a7195821a090b7156bb44210696760af9deec07b` | `2681d244d6f008c3c8f2d4ba06c69b5d4773b953` |

An initial invocation before the locked workspace packages were built failed at module resolution and executed no tests; that is a stage error, not a source failure. Building the unchanged telemetry, schema, chord, AI, Codemode and Durable packages with `npm run build` (AI used `build:offline`) left tracked files unchanged. Vitest 4.1.12 then ran all 34 originals: four test files passed, 34 tests passed, no skips or todos, in 7.10 seconds.

## Verification packet

The unchanged native baseline passed the already-ported neutral SQLite controls before any production edit. The active v1.7.0 source comments now point to `fb0fe823`, so the locator receipt does not retain an obsolete v1.5.0 pin. No production file changed and no implementation mismatch was demonstrated.

Deferred progress cases are represented by the production generation, tool, compaction and third-party task paths in:

- `TestMainHarnessDeferredProgressBatching`;
- `TestMainHarnessRecoveryStoredPartialAndReplica`, `TestMainHarnessRecoveryBeforeFirstStore` and `TestMainHarnessRecoveryRepeatedCrashes`;
- `TestMainHarnessCleanCloseStoresHeldGeneration` and `TestMainHarnessDeferredPollAfterCrash`;
- `TestMainToolProgressDoesNotResetCrashRestarts`, `TestMainUnsafeToolCrashUsesStoredOutput` and `TestMainSafeToolReplayClearsOutputThroughSecondCrash`;
- `TestMainHarnessSummarisationCrashResumesCheckpoint`; and
- `TestMainHarnessThirdPartyCommitStoresDerivedPartialAtomically`.

The failed-run inbox is covered through `TestFailedRun140InboxPolicies` and the write-only public boundary in `TestSourceV160FailedRunWriteOnlyBoundary`. The exact hook cases run in `TestV150HookReadsCommittedRawHistory` and `TestV150TaskPagesBoundedRawHistory`.

The group-commit packet uses production SQLite commit, scheduler, ownership, publication and close paths. The first three owner/abort races, the opposite-wait refusal and the close race have exact native controls. Reservation, migration, record-cache, current-record and continuation observations are retained as explicit partial adaptations where Go's single native line writer or current-record scheduler does not expose the JavaScript pending-group membership as a second admitted writer. Their assertions still bind to the observable durable publication, settled record, ownership, cache or continuation behavior; the packet does not relabel private JavaScript timing as a native guarantee.

## Reproduction and results

All Go commands used the project environment, `CGO_ENABLED=0`, Go 1.27.3, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1` and the shared lock `/tmp/go-ai/v170-focused-verify.lock`.

The final focused selector named 26 top-level SQLite-backed controls. `go test -json ./durable -run <selector> -count=2 -timeout=12m` completed in 30.682 seconds with 52 top-level pass events, 66 subtest pass events and zero fail events. The count=2 runs are the required two focused executions.

The same environment and lock passed both full static-analysis targets without diagnostics:

```sh
make vet staticcheck
```

That invoked `go vet ./...` and Staticcheck v0.8.2 over `./...`.

Ownership, cancellation, restart accounting, redaction boundaries, configured limits and SQLite-only operation remained unchanged. The assertion ledger records every direct original locator and names each partial timing adaptation rather than turning it into an unmatched claim.
