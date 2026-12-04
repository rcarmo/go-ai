# Durable SQLite v3

Go commit `f6adc1d3b73a4a5d85ce3c5ed29f8044c77616ac` upgrades source-layout SQLite stores to the schema in pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The migration decodes indexed task and document kinds, submission request IDs and document keys to plain text. It leaves record JSON and allocation counters alone. The opening transaction rolls back on a refused identity. Go keeps `synchronous=FULL`; read-only opens project legacy records without migrating, and native frame-only stores do not acquire a source-layout namespace. Historical dual-layout Go mirrors retain their existing JSON indexes.

## Pinned cases

Each row points to assertions in [the pinned migration test](https://github.com/earendil-works/pi/blob/867444aa64f64a5dd69efe74a620530fa5fd37ea/packages/durable/test/sqlite-migrations.test.ts). Other cases in the same packages do not gain Go coverage from this run.

| Original | Go evidence |
| --- | --- |
| 62–77: current schema, repeat open and initial counters | `TestV180SQLiteMigrationFreshReopen`: schema 3 on both opens, `next_id="2"`, `next_seq=1` and FULL sync. |
| 79–135: v1 rebuild retains a task and permits sleeping tasks | `TestV170SQLiteMigrationsPreserveDataAndRollback`: existing waiting and sleeping witnesses. `TestV180SQLiteMigrationPlainIndexedText/1`: both migrations applied by the writer; legacy viewer leaves v1 intact. |
| 137–200: prefixed v2 indexed strings migrate, missing request ID stays NULL | `TestV180SQLiteMigrationPlainIndexedText/2`: task scan, request lookup, singleton and family lookup; raw indexes, task record bytes and counters checked. |
| 202–221: refuse an encoded lone surrogate or NUL without changing data; literal backslash accepted | `TestV180SQLiteMigrationIdentityRollback`: checks the refusal, schema marker, record bytes, encoded value, counters and absence of the migration check table. The accepted case checks both scan and raw index. |
| 223–234: reject a future schema | `TestV170SQLiteRejectsNewerSchemaBeforeMutation` and `TestSourceV152SQLiteRejectsNewerSchema`: v4 exceeds v3. |
| 236 onward: rollback on migration failure and retry | Existing `TestSourceV152SQLiteMigrationFailureCanRetry` and `TestV170SQLiteMigrationsPreserveDataAndRollback`; the new identity witness checks v2→v3 rollback. |

`TestV180SQLiteMigrationWritesPlainIndexedText` adds a Go write-side check: write a task, submission and family member, inspect their raw index values, then refuse the duplicate document address. The migration keeps the upstream encoded-escape guard. Session identity admission, key normalisation and read error scope require separate Go assertions.

## Verification

The new Go tests failed on unchanged runtime `2e5d2a30b54a777bcfdb625bec0c0bc2e9e1c3f5`: a fresh store stayed at v2, both legacy stores retained JSON indexes, and invalid encoded identities were accepted. New writes also retained the JSON indexes. The same test file passed after the runtime change (`git hash-object`: `999a17ba600011c6dd037bd5096e806eda93d937`). The focused shuffled selector `(SQLite|FrameOnly)` passed 93 Go tests.

Nine oracle files matched their pinned Git bytes. Under Node 22.23.5 (the CI major) and Vitest 4.1.12, `sqlite-migrations.test.ts`, `sqlite-storage.test.ts` and `session-tables.test.ts` passed 103 tests with one `setAuthorizer`-dependent skip. The same prepare-count assertion failed under Node 26.13.0 with four recompiles; the migration cases passed under both versions. Go does not map that Node driver assertion.

Run the focused Go gate from the repository root:

```sh
source scripts/project-env.sh
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1 GOPROXY=off GOSUMDB=off
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec '
  ip link set lo up
  go test ./durable -run "(SQLite|FrameOnly)" -count=1 -shuffle=42
'
```

On the exact runtime commit, the full offline Go suite (`-count=1 -shuffle=42 -timeout=90m`), `make vet` and pinned Staticcheck v0.8.2 all exited 0. Durable took 826.394 s. A fresh clone reproduced the pinned inventory and published catalog comparisons. Receipts are in `/tmp/go-ai/runs/v180-artifacts/`: `sqlite-source-bytes.log`, `sqlite-and-session-originals-node22.log`, `sqlite-go-red.log`, `sqlite-go-focused.log`, `full-offline-f6adc1d3.log`, `static-f6adc1d3.log` and `fresh-f6adc1d3.log`.
