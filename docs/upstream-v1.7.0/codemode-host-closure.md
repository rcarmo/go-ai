# Codemode host closure on pi v1.7.0

Runtime test packet: `a2629f8f0ed3942029d1d4c4c1f76f7e98a2fdf6`.

The scope is the pinned public host suites `packages/codemode/test/portable.test.ts` and `packages/codemode/test/worker-lifetime.test.ts` at `fb0fe823539f6d04850f6e34748c01f01f212e1f`. The unchanged files retained these SHA-256 values:

| Source | SHA-256 |
| --- | --- |
| `portable.test.ts` | `e80323f38106e4f63590a7ff727965c3b450422b95f6de679d9960b7d9db784f` |
| `worker-lifetime.test.ts` | `bbfd2ed4acbe7ceef8eeeae54f304dfdaba1a999e7e860f45bcb86059509d02e` |

Both unchanged originals passed under loopback-only `unshare -Urn` on Node with Vitest 4.1.12: **2 files, 21 tests, no skips**. The run used the pinned checkout's installed modules and did not mutate tracked pinned inputs.

## Native evidence added

The new test file is [durable/codemode_host_v170_test.go](../../durable/codemode_host_v170_test.go). It uses real `QuickJSSandbox` and `CodemodeRemoteServer` paths, not a test-only approximation of remote execution.

Covered behavior:

- interrupt budgets across synchronous, asynchronous and tool-waiting compute;
- caller-owned remote tool admission, exact argument projection and return/output delivery;
- remote server interrupt and memory ceilings applied to requested over-limit values;
- cancellation during a pending remote call, with `Close` joining the actual transport;
- failing, silent and panicking remote transports without terminal publication;
- timeout, caller cancellation and close decisions with exactly one acquire/start/release sequence;
- release only after the actual module-exit signal;
- start-hook first-cause fencing, redaction, and no guest output/tool event;
- two successful public starts with two actual exit notifications and releases.

The focused native selector passed shuffled and loopback-isolated on Go 1.27.3 with `CGO_ENABLED=0`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60` and `GOFLAGS=-p=1`:

```text
go test ./durable -run '^TestSourceV170Codemode(Portable|Worker)' -count=1 -shuffle=17 -timeout=120s
ok github.com/rcarmo/go-ai/durable 5.774s
```

The packet changed tests and evidence only. The pre-existing native implementation passed the new host behaviors, so no production rewrite or relaxed assertion was introduced.

## Exact closure boundaries

The corresponding assertion manifests now cover all 17 ledger-eligible direct call sites in `portable.test.ts` and all 34 ledger-eligible direct sites in `worker-lifetime.test.ts`. The additional inner `expect.stringContaining` call at worker line 44 is covered by its parent assertion at line 42. The packet does not call every source assertion an exact native match:

- Go returns a public `CodemodeResult.Error` string or a Go execution error where the TypeScript API returns a typed `{ ok: false, error: ... }` value. Those rows are partial because the observed first cause and terminal boundary match, while the public shape does not.
- Durable terminal results intentionally do not carry the TypeScript `calls` or output-item arrays. The native event stream verifies call admission, delivery and output instead.
- A native canceled or closed VM joins actual module exit before settlement. The upstream test's mocked Node worker may decide a result before `terminate()` resolves; that opposite lifecycle is explicitly unmatched.
- WASM is compiled before `AcquireWorker` exists in the native API. A rejected per-execution WASM promise is a JavaScript loading boundary with no public native callback-order analogue. Native module-instantiation failure still has exactly-once release after admission.
- `Worker.prototype.terminate`, `ref`, `unref`, Node/Bun process-exit frames and process-liveness timing are host-runtime-specific and remain unmatched. The source originals establish those behaviors; Go evidence makes no Node/Bun identity claim.
- JavaScript promise identity is not a Go observable. Native late remote terminal/protocol rejection is covered separately as one-deciding-outcome fencing.

## Remaining Codemode work outside this lane

This host packet does not own the separate deterministic guest/runtime assertions in `deterministic.test.ts` or the four inner matcher locators in `sandbox.test.ts`. Those are outside the assigned `portable.test.ts` and `worker-lifetime.test.ts` scope. Root integration owns regenerated aggregate counters and cross-files.
