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

## Verification

The pinned [upstream witness](https://github.com/earendil-works/pi/blob/85d8aa1104042064da11f68c1f77cbd931dbb769/packages/durable/test/harness-ownership.test.ts#L315-L336) creates the entire chain in one commit and runs all phases. `TestSQLiteDeepOwnershipSingleCommit` checks one SQLite publication, the configured write ceiling and owner links at every depth. It reopens SQLite, prepares 20,000 ended bridges in separate fixture writes, and runs the top and leaf through the scheduler. The top must report `completing` while the leaf is live; both must report `completed` after the leaf is released. This test does not exercise the 20,000 intermediate host phases or their top-down completion sequence. The [default-limit refusal](../upstream-v1.8.0/native-resource.md) remains a separate atomic rollback test.

The pinned upstream file has SHA-256 `d1ebcb2e1f8a28abcc5008e57d7be16555d668439bb0d43674a619708de9f5a4` and matches the v1.8.0 file byte for byte. The new Go witness passed in 36.27 seconds in the clean Linux ARM64 run on `36459aa74ee2c3651dfe3da2482ab72c40318e4a`. It published all 20,002 rows at SQLite sequence 3. The full shuffled suite (seed 42) recorded 15,521 passing test/subtest events, 139 skips and zero failures. Vet, Staticcheck, the logging gate, catalogue regeneration and its negative controls, and the Schema corpus also passed. Receipts and checksums are under `/persistent/go-ai/evidence/pi-v191-deep-ownership/`.

```sh
make test PACKAGES=./durable TEST_FLAGS='-run "^Test(SQLiteDeepOwnershipSingleCommit|V180NativeOwnershipBatchRefusalIsAtomic)" -count=1 -v'
```
