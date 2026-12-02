# Comparative call-path audit: pi v1.7.0 and go-ai

The sampled workflows use the same major boundaries: admit work, commit the intent before dispatch, and publish the result and its successor after adoption. Their full call trees differ. Go adds writer admission, receipt publication and native recovery layers; JavaScript crosses async callbacks, private methods and runtime interfaces.

## Revisions and method

- **Upstream:** `fb0fe823539f6d04850f6e34748c01f01f212e1f`. The `pi-v170` index uses a checked subset (`eebd62ab0129`); all 1,040 indexed checkout files were byte-compared with the pinned checkout.
- **go-ai:** `7f1f205315ab194dc90b8207bd25a5bf752a9a0d` on `wip/audit-fix-1130`.
- **Gortex:** `v0.64.12-rcarmo.pre.2+d702d4f`, read-only graph exports. The [18 probes](paths.json) pair entry and target symbols by responsibility. [Raw results](call-paths.tsv) use directed `calls` edges, omit tests and synthetic nodes, and show the shortest path within five calls. Each `-[n]->` is the indexed call-site line.
- **Graph result:** 14 probes resolve on both sides; four resolve only on the Go side. This counts reachability, including paths through a different branch. Source confirms the four missing paths: TypeScript `tx.createTask`, the private Session commit and transaction assembly methods, and Codemode's event-driven pump. Call reachability does not establish order, transaction atomicity or equivalence on failure.

## Workflows

| Workflow | Upstream path | Go path | Comparison |
|---|---|---|---|
| Admission and first run | `admitSubmission` → `prepareBoundary` → (when selected) `applyBoundary`, `startRun` → `tx.createTask` | `ConversationHandle.admitSubmission` → `prepareCanonicalBoundary` → `canonicalBoundary.apply`, `canonicalStartRun` → `Tx.CreateTask` | Same split between read-side selection and write-side placement. Go also checks reserved work from legacy layouts. Gortex resolves selection and placement on both sides. The upstream `tx.createTask` call is present in `generation.ts:1363`, even though the graph did not resolve the interface target. |
| Generation intent and dispatch | `GenerationTask` `prepare` commits the request checkpoint; `request` records an attempt → `streamResponse` | `canonicalGenerationPrepare` saves the request checkpoint; `canonicalGenerationRequest` records an attempt → `goai.Stream` → `streamRequest` | Same checkpoints before the provider call. Both graphs resolve the request-to-stream edge. Settings and request callback timing differ (below). |
| Answer and handoff | `endAnsweredRun` selects the final boundary, settles the run and calls `startRun` for selected successor inputs | `concludeCanonicalAnswer` applies the boundary and calls `canonicalEndRun` and `canonicalStartRun` in the same commit | Both graphs resolve successor creation. Source shows that submission settlement, live run state and the next generation task share the deciding commit. |
| Tool intent and settlement | `call` → `commitIntent` (running progress, then execute checkpoint); `run` → `settle` → `appendToolResult` | `canonicalToolCallPhase` (running progress, then execute checkpoint) → `runCanonicalTool` → `settleCanonicalTool` → `Tx.appendMessage` | Two-stage intent and durable execution boundary match. Settlement appends the model result with task attribution in both. Gortex resolves entry creation across both runtime commit closures. Nested cleanup differs (below). |
| Session transaction and SQLite | `SessionImpl.commitWith` → `#enqueue` / `#runCommit` → transaction assembly; `SqliteStorage.commit` → `CommitState` / `PendingWrites.flush` → receipt after transaction | `Session.Commit` → `commitPersistence` → `commitJob` → `resolveSubmissionChanges` and finalisation; `SQLiteStorage.Commit` → `storeCore.commitPublic` → `settleUpstreamPublicGroup` → `appendUpstreamSeriesWithCheck` → `storeUpstreamSeries` | Same staging and storage-before-receipt boundary on the source layout. Go splits candidate state, physical write and Session publication. `#runCommit` and `#assemble` are absent from this export. The Go SQLite route includes a stored settlement callback. |
| Codemode journal and delivery | `CodemodeCall.pump` commits a journal row, then `CodemodeRun.deliver`; `deliverReplayed` reuses recorded outcomes | `runCodemodeWithCompletionQueue` → journal commit → `deliverCodemodeEvent`; the parallel path drains through `runParallelCodemode` and grouped settlement | Both graphs resolve persist and delivery probes. Source gives the ordering: persist before delivery, reuse confirmed results on replay. The graph cannot infer that ordering from the two outgoing edges. |
| AI provider dispatch and schema preparation | `compat.stream` → `resolveApiProvider`; schema `compile` → `compileCheck` | `Stream` → `streamRequest`; `CompileJSONSchema` → `prepareStandaloneSchemaValue` | Both graphs resolve both seams. These pairs compare the entry boundaries only, not the internals of each provider, schema keyword or TypeScript type builder. |

## Nested-tool gaps

- **Serial cancellation can stall settlement.** Upstream starts aborts for all live owned nested siblings in `Promise.all` (`harness/tool.ts:1171–1177`). Go loops over `Harness.AbortTask` ([`canonical_tool.go`](../../../durable/canonical_tool.go), lines 670–680), which waits for the current child's invocation to finish ([`harness.go`](../../../durable/harness.go), lines 996–1018). If that child waits for a sibling's abort, Go cannot reach the sibling. The source also preserves existing restart marks on its invocation-owned abort path (`harness/scheduler.ts:645–673,2954–2964`). The Go public abort path clears the prior mark reason when it rewrites an active task (`task_scheduler.go:1589–1596`). [Pinned sibling witness](https://github.com/earendil-works/pi/blob/fb0fe823539f6d04850f6e34748c01f01f212e1f/packages/durable/test/harness-nested-tools.test.ts#L737).
- **Normal settlement omits nested slot summaries and descendant cleanup.** Upstream writes the child's bounded summary and removes the settling task's descendant slots in the same commit (`harness/tool.ts:1186–1215,1405–1419`, `harness/live.ts:403–411`). Go writes a nested result document, marks the slot done and clears progress; those statements do not write the summary or remove descendants ([`canonical_tool.go`](../../../durable/canonical_tool.go), lines 720–764 and 807–817). The graph does find a Go route to cleanup through aborting and orphaning a blocked child, so reachability by itself would miss this gap. Later round cleanup can hide it in a final snapshot. Pinned witnesses: [slot survival](https://github.com/earendil-works/pi/blob/fb0fe823539f6d04850f6e34748c01f01f212e1f/packages/durable/test/harness-nested-tools.test.ts#L1060) and [done-slot summary](https://github.com/earendil-works/pi/blob/fb0fe823539f6d04850f6e34748c01f01f212e1f/packages/durable/test/harness-nested-tools.test.ts#L1154).

These are source-confirmed differences. A Go regression should hold the first child on its sibling's abort, and separately inspect the live document before the round settles. Neither reproducer has run on Go as part of this audit.

## Other differences

1. **Generation settings timing is a confirmed behavioural difference.** Upstream captures `runtime.settings` before rendering sections (`packages/durable/src/harness/generation.ts:202–250`). Go resolves host settings after rendering for the native `SetSettings` contract ([`canonical_generation.go`](../../../durable/canonical_generation.go), `canonicalGenerationPrepare`). It also probes the Go-only `RequestOptions` callback before dispatch and invokes it again at request time. A renderer that changes settings can affect the current Go request; the upstream path captures settings earlier.
2. **Go adds a tool settlement authority boundary.** The source `settle` transaction writes the slot and receipt (`harness/tool.ts:1160–1224`). Both account for tool usage. `settleCanonicalTool` also scopes application-document `Commit` writes to the owning conversation. On refused callback settlement it can publish a diagnostic from confirmed progress without accepting the rejected writes. This is a Go extension with its own rollback tests.
3. **Source-layout SQLite is only one Go path.** Upstream flushes staged writes and metadata in one transaction (`storage/sqlite/storage.ts:161–198`). Go adds a preflight/candidate layer and compatibility code for native frame files. Go checks the SQL basis for the entire requested group; upstream can stop before reading an unvisited suffix. A read fault or out-of-band drift there can therefore produce a different refusal. Go retains `synchronous=FULL` and a prefixed limits table.
4. **Codemode matches the journal-before-delivery boundary, not the host mechanism.** Upstream records the host time and clamps the guest clock on delivery (`codemode/codemode.ts:969–996`, `packages/codemode/src/runtime/vm.ts:210–220`). Go's producers can clamp before journalling ([`codemode_runtime.go`](../../../durable/codemode_runtime.go), `minimumNow`; [`codemode_drain_commit.go`](../../../durable/codemode_drain_commit.go), `nextParallelCodemodeDelivery`). The guest clock does not rewind in either case. Raw journal times, embedded QuickJS and Worker/process behaviour are separate comparisons.

The audited commit is a local integration candidate. The graph audit changes no assertion statuses or runtime code.

## Reproduce the graph probes

With both checkout revisions indexed under `go-ai` and `pi-v170`, export them from a read-only daemon and run:

```sh
for repo in go-ai pi-v170; do
  gortex export --require-fresh --format graphml --no-synthetic \
    --kinds function,method,type,interface,class,field,variable,constant \
    --repo "$repo" --out "$repo.graphml"
done
bun call-paths.ts pi-v170.graphml go-ai.graphml paths.json > call-paths.tsv
```
