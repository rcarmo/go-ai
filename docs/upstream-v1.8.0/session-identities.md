# Durable Session identities

Go `99f46f9077281148b88caa85f64ae9f0c9b4031c` validates indexed identities at the Session boundary. A supplied request ID and a family key must be nonempty and contain no NUL. Document family keys replace lone surrogates carried as WTF-8 with U+FFFD before admission or lookup. A malformed read returns `StorageRequestError` without calling the backing lookup or failing the Session. Transaction lifetime and read-after-write fences take precedence.

## Source crosswalk

The cases come from pi [`session-tables.test.ts:333–404`](https://github.com/earendil-works/pi/blob/867444aa64f64a5dd69efe74a620530fa5fd37ea/packages/durable/test/session-tables.test.ts#L333-L404), with `ids.ts`, `documents.ts`, `tasks.ts`, `session/session.ts`, and `session/transaction.ts` as the implementation anchors. All six files matched the pinned Git bytes. The unchanged original file passed 14/14 cases under Node 22.23.5 and Vitest 4.1.12 in loopback isolation.

| Contract | Go witness in `durable/session_identity_v180_test.go` |
| --- | --- |
| Reject empty, lone-surrogate and NUL request IDs on creation and transaction lookup. Reject the line read before lookup; a valid later lookup still works. | `TestV180SessionRequestIdentityRefusals` |
| Reject unusable definition kinds and family keys without a commit. Reject invalid task scans, document address reads and document kind scans before storage. Store and find a normalised cut key; preserve the quoted kind and valid Unicode pair. | `TestV180SessionDocumentAndTaskIdentities` |
| Open records with legacy explicitly empty IDs and keys without rewriting them. By-ID reads and raw document address/content still work. | `TestV180SessionKeepsLegacyEmptyIdentityRecords` (Go regression) |
| An attempted table write fences later transaction reads; a sealed transaction stays sealed, even with an invalid argument. | `TestV180SessionIdentityKeepsTransactionFences` (Go regression) |

New Session admission is stricter than raw legacy storage and wire decoding. The existing Go document-kind bounds still require 1–128 bytes. Go's string-valued scan filters also treat `""` as omitted; the upstream API can distinguish an omitted filter from an explicit empty kind. Those are outside the mapped cases in this slice.

## Verification

The expanded Go tests reproduced the mismatches on `51aa14d684a0dff8f722054133b5d80193c64a5f`. The fence regression then failed on the initial fix `97dfcf0d0fe3aa6c7a086972382c627cb30c8940`. At `99f46f90`, 170 focused Go tests passed, including SQLite v3 migration and legacy reopen checks. Existing publication, wrapper, deduplication and record ownership tests now use valid request IDs; the historical empty-wire and raw storage checkpoint tests are unchanged.

```sh
source scripts/project-env.sh
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1 GOPROXY=off GOSUMDB=off
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec '
  ip link set lo up
  go test ./durable -run "(Identity|Identities|Submission|TransactionTables|DocumentDefinition|Session.*Read|.*CommitObserver|Session.*Public.*Image|StorageRequests|V180SQLite)" -count=1 -shuffle=42
'
```

The first full run on `99f46f90` found four older fixture assertions tied to values whose validity changed in v1.8. The watch fixture now uses a nonempty absent key. Both storage conformance entries now reject a kind containing NUL. The task test keeps a NUL-containing phase while giving the task a valid indexed kind. These test-only changes are in `b5c188a8722efd6054d14744deb2699c4eb591b6`; 42 focused tests passed after the fixture changes.

The full shuffled offline Go suite (`-count=1 -shuffle=42 -timeout=90m`), `make vet`, and Staticcheck v0.8.2 exited 0 on `b5c188a8` (Durable 816.786 s). A fresh clone reproduced the pinned test inventories and published catalog comparison. Receipts: `/persistent/go-ai/evidence/pi-v180-session-identities/`.
