# Deep ownership on SQLite

The default write limit is still 256. A fresh SQLite store can opt into larger transactions through its persisted `SQLiteOptions.Limits`. The 20,000-link fixture uses 20,002 task writes: one top task, 20,000 intermediate tasks and one leaf.

```go
limits := durable.DefaultLimits()
limits.MaxWrites = 20_002
limits.MaxMembers = 32_768
limits.MaxNodes = 1_048_576
limits.MaxFramePayloadBytes = 8 << 20
store, err := durable.OpenSQLite(path, durable.SQLiteOptions{Limits: &limits})
```

Set the limits when creating a store. Reopen it with `Limits: nil` to use the stored policy. Passing different limits to an existing store returns a conflict. The per-record, live-record, retained-state and journal defaults are unchanged. SQLite still uses `synchronous=FULL` and the same schema.

`Tx.CreateTask` tracks newly minted tasks and charges their writes incrementally for a large task-create batch. Final admission still runs through the normal commit validator. Ownership validation walks each edge once per candidate. The scheduler walks from an owner towards its children for live-descendant queries and checks all holds in one pass when looking for work to settle. Terminal intermediate tasks still connect their live descendants to the top, and background tasks still bound traversal.

## Full host-phase run

`TestSQLiteDeepOwnershipHostPhases` passed in 3,336.23 seconds on Linux ARM64 with the runtime at `5572c4c8d883a739533b319ccf81405c44845705`. It created all 20,002 tasks in one SQLite commit and observed the top task in `completing` before opening the leaf gate. Every task ran its real host phase exactly once and reached a durable `completed` outcome. The test uses the upstream hold check of 500 polls at 5 ms intervals. It does not seed ended records or inject task outcomes.

For large native task tables, single-task replacements that preserve identity and ownership reuse the validated ownership index. Changes that cannot use the index still validate the full candidate. The index tracks live ownership branches through ended tasks. The comparison test checks warm and full validation for accepted replacements, invalid state, ownership changes, retained-data limits and cancellation. The scheduler capacity, SQLite commit sequence, `synchronous=FULL` and default limits are unchanged.

Run the long test separately from the normal suite, using the [offline environment](verification.md#reproduction):

```sh
PI_PARITY_DEEP_OWNERSHIP=1 make test PACKAGES=./durable \
  TEST_FLAGS='-run TestSQLiteDeepOwnershipHostPhases -count=1 -v -timeout=90m'
```

The baseline probe stopped after 612 outcome records had reached `completing`; it did not attempt final settlement. The run log, sampled SQLite counts and regression receipts are under `/persistent/go-ai/evidence/pi-v191-full-phases/`. The duration is a measurement for this Linux Go run, not a match to the upstream JavaScript runtime.

The clean checkout of the same runtime passed the shuffled Go suite (seed 42): 15,527 passing test and subtest events, 140 skips and zero failures. The normal suite skips the separately run all-phase test. Vet, Staticcheck, logging, catalogue regeneration and its negative controls, and the Schema corpus also passed.

## Reopen and limit witnesses

The pinned [upstream witness](https://github.com/earendil-works/pi/blob/85d8aa1104042064da11f68c1f77cbd931dbb769/packages/durable/test/harness-ownership.test.ts#L315-L336) creates the entire chain in one commit and runs all phases. `TestSQLiteDeepOwnershipSingleCommit` checks one SQLite publication, the configured write ceiling and owner links at every depth. It reopens SQLite, prepares 20,000 ended bridges in separate fixture writes, and runs the top and leaf through the scheduler. The top must report `completing` while the leaf is live; both must report `completed` after the leaf is released. The separate full host-phase run exercises the intermediate tasks. The [default-limit refusal](../upstream-v1.8.0/native-resource.md) remains a separate atomic rollback test.

The pinned upstream file has SHA-256 `d1ebcb2e1f8a28abcc5008e57d7be16555d668439bb0d43674a619708de9f5a4` and matches the v1.8.0 file byte for byte. The new Go witness passed in 36.27 seconds in the clean Linux ARM64 run on `36459aa74ee2c3651dfe3da2482ab72c40318e4a`. It published all 20,002 rows at SQLite sequence 3. The full shuffled suite (seed 42) recorded 15,521 passing test/subtest events, 139 skips and zero failures. Vet, Staticcheck, the logging gate, catalogue regeneration and its negative controls, and the Schema corpus also passed. Receipts and checksums are under `/persistent/go-ai/evidence/pi-v191-deep-ownership/`.

```sh
make test PACKAGES=./durable TEST_FLAGS='-run "^Test(SQLiteDeepOwnershipSingleCommit|V180NativeOwnershipBatchRefusalIsAtomic)" -count=1 -v'
```
