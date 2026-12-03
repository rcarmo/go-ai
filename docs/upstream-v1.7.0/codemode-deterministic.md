# Codemode deterministic clock, seed and call order on pi v1.7.0

The unchanged `packages/codemode/test/deterministic.test.ts` at `fb0fe823539f6d04850f6e34748c01f01f212e1f` was byte-verified from Git blob `cb5d7895a5b227a114731c7398e98c7774d5128c` with SHA-256 `7e052391ea766e58e34ae204c8b641f60a0eeaa47137f3247304c47d2847d912`. Vitest 4.1.12 on Node 26.13.0 ran the unchanged file under `/tmp/go-ai/v170-focused-verify.lock` with a 650 MiB heap: **30 passed, 0 failed, 0 skipped**. This lane starts at native `b1801c447d1193d56e3fadba2ac5100593b76813` and does not claim the worker or remote process boundaries.

## Bounded public comparison

Two neutral public `durable.QuickJSSandbox` controls compare the representable deterministic-start contracts: fixed start clock and pinned seed values, monotonic delivery time, identical replay calls/results, and call/result application in sequence rather than delivery-arrival order. The existing native clock test is updated to admit a lagging host timestamp while retaining the non-rewind projection.

Before the fix, both new controls failed through `Deliver` with `durable: rejected: invalid QuickJS parallel delivery`. The unchanged parallel adapter required sequence numbers to equal the next delivery and equated delivery arrival with VM application order. It also rejected a timestamp behind its previous accepted timestamp instead of retaining the maximum observed clock.

The bounded production change keeps per-call admission independent, queues validated deliveries by host sequence, releases only the next sequence into the VM, and advances the deterministic clock only when a callback is processed. A delivery sequence is accepted once; its validation, call identity and JSON ownership checks remain unchanged. On drain-enabled runs, acknowledgement is renewed at the drain boundary rather than per call in a parallel batch.

## Exact locators

- Original case/line locators: `docs/upstream-v1.7.0/assertions/codemode-deterministic.jsonl`.
- Public seed/clock/replay test: `durable/codemode_deterministic_v170_test.go:TestPublicCodemodeV170DeterministicSeedAndClockBoundaries`.
- Public ordered-delivery test: `durable/codemode_deterministic_v170_test.go:TestPublicCodemodeV170DeterministicCallOrderBoundaries`.
- Updated non-rewind control: `durable/codemode_quickjs_clock_120_test.go:TestCodemode120QuickJSClockAdvancesWithoutRewinding`.
- Existing pinned seed/environment control: `durable/codemode_deterministic_crosswalk_120_test.go:TestCodemode120PinnedDeterministicSeedsAndEnvironment`.
- Production boundary: `durable/codemode_quickjs.go` (`quickjsExecution`, `PrepareCall`, `Deliver`, `advanceQueuedDelivery`, `releaseQueuedDeliveryLocked`).

## Focused validation

```sh
source scripts/project-env.sh
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1 GOTOOLCHAIN=go1.27.3
gofmt -w durable/codemode_quickjs.go \
  durable/codemode_quickjs_clock_120_test.go \
  durable/codemode_deterministic_v170_test.go
flock -w 300 /tmp/go-ai/v170-focused-verify.lock go test ./durable \
  -run '^(TestPublicCodemodeV170DeterministicSeedAndClockBoundaries|TestPublicCodemodeV170DeterministicCallOrderBoundaries|TestCodemode120PinnedDeterministicSeedsAndEnvironment|TestCodemode120QuickJSClockAdvancesWithoutRewinding)$' \
  -count=2 -timeout=90s
flock -w 300 /tmp/go-ai/v170-focused-verify.lock go vet ./durable
flock -w 300 /tmp/go-ai/v170-focused-verify.lock \
  go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./durable
```

The selector passed twice. `go vet ./durable`, Staticcheck v0.8.2, and `git diff --check` passed. No broader Codemode/full-acceptance run, profiling gate, hosted CI, process claim, or push is part of this receipt.

# Deterministic completion packet 5da814db

Runtime commit `5da814db7a4215875b243b5d1cef57d67e842310` closes the previously omitted representable deterministic obligations. Public `CodemodeResult` now reports call names/statuses and the final `{seq, issued}` position. `CodemodeExecutionFinished` exposes the terminal bit without changing the base execution interface. Guest `text()` output is checked at the delivery clock, and public drain events now identify the result sequence: initial, intermediate and a separately marked `Final` drain.

New runs persist `sequenceDrains=true`; absent starts and journals retain the historical call-ID drain identity. Replay checks reject a mismatch between the saved start and journal, and a dedicated compatibility test accepts exactly one convention per journal. The worker and native remote adapters forward the capability, while unknown legacy remotes do not. Fatal/script-error termination records a public result position without certifying an admission drain. A cancellation result remains observable after the VM joins; late delivery is ignored after a failed terminal outcome, while a duplicate after normal success is rejected.

The ordinary QuickJS execute path retains `WeakRef` and `FinalizationRegistry`, follows the host `TZ`, and uses real clock/random values. Deterministic starts continue to hide those GC-observation intrinsics and use UTC and the pinned seed.

The exact-focused receipt covers all direct starts in the deterministic original after classifying helper/continuation syntax. It maps replay call identity, full result call metadata, seed-versus-start behavior, staged idle batches, global/tool call details, rejection properties, serialization refusal/retry, terminal position, finished-before-result publication, normal and aborted late-delivery no-ops, finished state, invalid/duplicate delivery fences while another call remains pending, aliases, remote reordering and ordinary execute. JS-only fingerprint text and the `Started` callback remain partial because Go exposes persisted runtime identity and Call/Drain events rather than upstream's JavaScript callback string. A Go `int64` clock makes JavaScript `NaN` unrepresentable; the native DTO rejects non-finite JSON payloads before admission instead. BigInt and arbitrary `properties` shapes are likewise outside the strict Go JSON DTO and are covered at that typed boundary.

Loopback-only execution under the shared lock passed three shuffled repetitions of the new and affected recovery controls. Durable completed in 30.295s and `internal/quickjs` in 2.362s; `go vet ./durable ./internal/quickjs` and `git diff --check` passed. The log is `/tmp/go-ai/codemode-schema-closure/codemode-core-focused.log`. Offline Staticcheck was not rerun because its tool module was not present in the isolated module cache. The unchanged f34627d6 broad Codemode shuffle is independently red with varying deadline/barrier groups, so this receipt relies on exact repeated selectors rather than extending waits or attributing baseline timing failures to this packet.

# Deterministic Sol correction packet

Codex review rejected the first terminal-channel implementation because a two-channel `select` could expose `Result` before an already-queued `Call`/`Drain`, and because `Next` waited for VM exit after the execution context was canceled even when the caller's independent context expired. The correction keeps terminal publication separate for cancellation survival, but gives queued events FIFO priority and marks `Finished` before publishing the result. A post-result publication is fenced before entering the event queue. `Next` now observes its own deadline while an acquire or start hook is held.

`Deliver` now follows `runtime/execution.ts:260-275`: it returns before context or DTO validation once finished, including after normal success. Used-sequence and zero-sequence failures are therefore witnessed while a second call is actually pending, not after terminal publication. The exact retry controls now use source value `"fine"` and value `1`; full replay compares the complete call DTO; the successful terminal witness returns result 2 during `{2,2}`. Global/tool drains are acknowledged as `[0,1]` then `[1,2]`, and the emitted `no` text is checked separately from rejection properties. Duplicate script names, synthetic abort output, and TypeScript transport reply delay remain precise partials rather than envelope/transport claims. The remote control proves result ordering, not RPC reply reversal.

A public Version 0 remote start opts into sequence drains only when its `CodemodeRemote` advertises `CodemodeSandboxSequenceDrains`. A real non-advertising custom wire test sends seq 1 for call 2 and a legacy drain ID 2, saves the exact no-flag start/journal after an interrupted count commit, reopens SQLite, replays the confirmed delivery without repeating the fast effect, and completes the slow call. An additional direct public Version 0 control proves the custom start did not receive the flag.

The old `5da814db` runtime was used as the red side: the queued-event test returned a terminal result ahead of the call on iteration 1, the held-acquire `Next` missed its independent deadline, and the non-advertising legacy remote failed with `invalid remote drain sequence`. The corrected selector passed three shuffled loopback-only repetitions in 34.159s for Durable and 2.118s for QuickJS; `go vet ./durable ./internal/quickjs` passed. Logs are `/tmp/go-ai/codemode-schema-closure/codemode-review-red-5da.log`, `/tmp/go-ai/codemode-schema-closure/codemode-review-red-legacy-5da.log`, and `/tmp/go-ai/codemode-schema-closure/codemode-review-fix-focused-2.log`.

# Remote terminal Sol correction packet

Runtime commit `531f60a5605934f35813eef9fdebf67694496525` defers `Finished` until the remote `Execute` call has returned and the terminal result or trailing transport error has been accepted for publication. A held-transport control proves `Finished` stays false after the VM result callback and that a delivery is rejected rather than silently ignored. It covers both transport acceptance and a trailing failure, followed by the uniform finished `Next` outcome.

The public Version 0 custom-remote witness now completes the full non-negotiating exchange: two calls, initial drain, seq 1 for call 2 with legacy drain ID 2, seq 2 for call 1 with legacy drain ID 1, then a result. The separate SQLite test saves that exact no-flag convention before a count-commit cutoff, reopens it, avoids repeating the fast effect, and completes the slow call.

The prior `ea0e746d` runtime reports both held-terminal cases as already finished before transport release. The corrected exact selector passed three loopback-only shuffled repetitions in 32.579s for Durable and 2.268s for QuickJS, with `go vet ./durable ./internal/quickjs`. The red/green logs are `/tmp/go-ai/codemode-schema-closure/codemode-sol-second-red-ea0.log` and `/tmp/go-ai/codemode-schema-closure/codemode-sol-second-focused.log`.

# Remote stop-cause Sol correction packet

Runtime commit `bb70e33f1c34e95da7659414a76a255a050c145c` preserves a joined cancellation cause when the remote `done` channel wins the `Next` race. The done/default branch now consults queued terminal events and then `stopError`, so caller cancellation remains `context.Canceled` and host close remains `errCodemodeHostCutoff`; only a healthy completed transport reports the immediate finished sentinel.

The barrier test holds the remote after cancellation, releases and joins it, then checks the public cause for both caller cancellation and `Close`. The healthy terminal control separately proves the next `Next` returns before its deadline instead of waiting for a timeout. On `531f60a5`, the joined-cause test reproduced the rejected-finished substitution repeatedly across 100 runs for both barriers. The corrected selector passed three shuffled loopback-only repetitions in 35.157s for Durable and 2.372s for QuickJS with vet. Logs are `/tmp/go-ai/codemode-schema-closure/codemode-sol-third-red-531.log` and `/tmp/go-ai/codemode-schema-closure/codemode-sol-third-focused.log`.

# Accepted exact evidence packet

The final ledger corrections use separate public runs for the upstream global projection and rejection-properties behavior. The global run publishes calls 1 and 2, acknowledges idles `[0,1]` and `[1,2]`, returns `["found"]`, and emits `no`; a distinct run returns `[true,"denied","Error",{"code":7}]`. The call-batch witness explicitly asserts that issued calls 2 and 3 are non-global and checks their IDs, names and arguments. Three isolated repetitions passed in 1.431s. The assertion validator still accepts 8,514 locators and 324/324 represented paths; no source locator or oracle bytes changed.
