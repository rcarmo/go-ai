package durable

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Source: pi v1.7.0 packages/codemode/test/portable.test.ts:33-58.
// The native API returns CodemodeResult rather than a JavaScript promise. The
// assertions below therefore observe the same timeout class and tool cadence
// through the public QuickJSSandbox boundary.
func TestSourceV170CodemodePortableInterruptBudget(t *testing.T) {
	for _, code := range []string{`while (true) {}`, `while (true) await null`} {
		sandbox, err := NewQuickJSSandbox(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		vm, err := sandbox.Start(t.Context(), code, CodemodeStart{InterruptBudget: 1000})
		if err != nil {
			t.Fatal(err)
		}
		event, err := vm.Next(t.Context())
		_ = vm.Close()
		_ = sandbox.Close(context.Background())
		if err != nil || event.Result == nil || !strings.Contains(event.Result.Error, "timeout: Execution exceeded its interrupt budget of 1000") {
			t.Fatalf("interrupt-budget result = %+v, %v; code=%q", event, err, code)
		}
	}
}

func TestSourceV170CodemodePortableBudgetAcrossToolWaits(t *testing.T) {
	sandbox, err := NewQuickJSSandbox(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	vm, err := sandbox.Start(ctx, `for (;;) { for (let i = 0; i < 1e5; i++); await tools.tick(); }`, CodemodeStart{
		InterruptBudget: 1000,
		Tools:           []CodemodeToolDescription{{Name: "tick", Identifier: "tick"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	calls := 0
	for {
		event, err := vm.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if event.Call != nil {
			calls++
			if event.Call.Name != "tick" || event.Call.Arguments == nil {
				t.Fatalf("unexpected tool call: %+v", event.Call)
			}
			if err := vm.Deliver(ctx, CodemodeDelivery{Seq: calls, Now: int64(calls), Call: *event.Call, HasValue: true, Value: true}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if event.Result == nil {
			t.Fatalf("unexpected event: %+v", event)
		}
		if !strings.Contains(event.Result.Error, "timeout:") || calls <= 1 {
			t.Fatalf("budget across waits lost: calls=%d result=%+v", calls, event.Result)
		}
		return
	}
}

type joinedCodemodeRemoteV170 struct {
	inner  CodemodeRemote
	joined chan struct{}
}

func (r joinedCodemodeRemoteV170) Execute(ctx context.Context, code string, start CodemodeStart, exchange func(context.Context, CodemodeEvent) (CodemodeRemoteReply, error), receive func(context.Context) (CodemodeDelivery, error)) error {
	defer close(r.joined)
	return r.inner.Execute(ctx, code, start, exchange, receive)
}

func newCodemodeRemoteV170(t *testing.T) (*QuickJSSandbox, *RemoteCodemodeSandbox) {
	t.Helper()
	engine, err := NewQuickJSSandbox(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close(context.Background()) })
	return engine, &RemoteCodemodeSandbox{Remote: &CodemodeRemoteServer{Sandbox: engine}, Identity: engine.RuntimeIdentity()}
}

func driveCodemodeRemoteV170(t *testing.T, vm CodemodeExecution, ctx context.Context, deliver func(int, CodemodeCall) CodemodeDelivery) (CodemodeResult, int) {
	t.Helper()
	calls, deliveries := 0, 0
	var pending *CodemodeCall
	for {
		event, err := vm.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case event.Call != nil:
			calls++
			if pending != nil {
				t.Fatal("a second call arrived before the preceding drain")
			}
			copy := *event.Call
			pending = &copy
		case event.Drain != nil:
			if err := vm.(CodemodeDrainExecution).AcknowledgeDrain(ctx, *event.Drain); err != nil {
				t.Fatal(err)
			}
			if pending != nil {
				deliveries++
				if err := vm.Deliver(ctx, deliver(deliveries, *pending)); err != nil {
					t.Fatal(err)
				}
				pending = nil
			}
		case event.Result != nil:
			return *event.Result, calls
		default:
			t.Fatal("event union was empty")
		}
	}
}

// Source: pi v1.7.0 packages/codemode/test/portable.test.ts:61-91.
func TestSourceV170CodemodePortableRemoteCallerTools(t *testing.T) {
	engine, sandbox := newCodemodeRemoteV170(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	vm, err := sandbox.Start(ctx, `text('hi'); return await tools.add({ a: 1 })`, CodemodeStart{
		RuntimeIdentity: engine.RuntimeIdentity(), ParallelCalls: true, DrainAcknowledgements: true,
		Tools: []CodemodeToolDescription{{Name: "add", Identifier: "add"}},
		Store: JSON{"k": float64(1)},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	seen := []CodemodeCall{}
	result, calls := driveCodemodeRemoteV170(t, vm, ctx, func(seq int, call CodemodeCall) CodemodeDelivery {
		seen = append(seen, call)
		return CodemodeDelivery{Seq: seq, Call: call, HasValue: true, Value: 2}
	})
	const rendered = "==> text 1/2 <==\nhi\n==> text 2/2 <==\n2"
	if result.Error != "" || !result.HasValue || !equalJSONValue(result.Value, float64(2)) || result.Output != rendered {
		t.Fatalf("remote result = %+v; want exact value and rendering %q", result, rendered)
	}
	if calls != 1 || len(seen) != 1 || seen[0].ID != 1 || seen[0].Global || seen[0].Name != "add" || len(seen[0].Arguments) != 1 || !equalJSONValue(seen[0].Arguments["a"], float64(1)) {
		t.Fatalf("host execution crossed the boundary incorrectly: calls=%d seen=%+v", calls, seen)
	}
}

// Source: pi v1.7.0 packages/codemode/test/portable.test.ts:93-107.
func TestSourceV170CodemodePortableRemoteServerCaps(t *testing.T) {
	engine, err := NewQuickJSSandbox(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close(context.Background())
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	budgetServer := &RemoteCodemodeSandbox{Remote: &CodemodeRemoteServer{Sandbox: engine, MaxInterruptBudget: 1000}, Identity: engine.RuntimeIdentity()}
	vm, err := budgetServer.Start(ctx, `while (true) {}`, CodemodeStart{
		RuntimeIdentity: engine.RuntimeIdentity(), ParallelCalls: true, DrainAcknowledgements: true,
		InterruptBudget: 1_000_000, MemoryLimitBytes: 128 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	event, err := vm.Next(ctx)
	_ = vm.Close()
	const budgetError = "timeout: Execution exceeded its interrupt budget of 1000 polls"
	if err != nil || event.Result == nil || event.Result.Error != budgetError {
		t.Fatalf("capped budget = %+v, %v; want %q", event, err, budgetError)
	}

	// This bounded allocation is a positive control at the requested 128 MiB
	// heap and a negative control once the same request is capped at 8 MiB.
	const memoryCode = `const parts=[]; for(let i=0;i<20;i++) parts.push('x'.repeat(1 << 20)); return parts.length;`
	runMemory := func(t *testing.T, maximum int) CodemodeResult {
		t.Helper()
		server := &RemoteCodemodeSandbox{Remote: &CodemodeRemoteServer{Sandbox: engine, MaxMemoryLimitBytes: maximum}, Identity: engine.RuntimeIdentity()}
		vm, err := server.Start(ctx, memoryCode, CodemodeStart{
			RuntimeIdentity: engine.RuntimeIdentity(), ParallelCalls: true, DrainAcknowledgements: true,
			InterruptBudget: DefaultCodemodeInterruptBudget, MemoryLimitBytes: 128 << 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer vm.Close()
		result, _ := driveCodemodeRemoteV170(t, vm, ctx, func(int, CodemodeCall) CodemodeDelivery {
			t.Fatal("bounded memory script issued a tool call")
			return CodemodeDelivery{}
		})
		return result
	}
	uncapped := runMemory(t, 128<<20)
	if uncapped.Error != "" || !uncapped.HasValue || !equalJSONValue(uncapped.Value, float64(20)) {
		t.Fatalf("128 MiB positive control failed: %+v", uncapped)
	}
	capped := runMemory(t, 8<<20)
	if capped.Error == "" || capped.HasValue || !strings.Contains(strings.ToLower(capped.Error), "memory") {
		t.Fatalf("8 MiB negative control failed to prove the server cap: %+v", capped)
	}
}

// Source: pi v1.7.0 packages/codemode/test/portable.test.ts:110-131.
// Native close reports cancellation as an execution error, not a JS result. It
// still waits for the remote adapter and VM to join before returning.
func TestSourceV170CodemodePortableRemoteAbortJoins(t *testing.T) {
	engine, base := newCodemodeRemoteV170(t)
	joined := make(chan struct{})
	sandbox := &RemoteCodemodeSandbox{Remote: joinedCodemodeRemoteV170{inner: base.Remote, joined: joined}, Identity: engine.RuntimeIdentity()}
	caller, cancelCaller := context.WithCancel(t.Context())
	defer cancelCaller()
	vm, err := sandbox.Start(caller, `await tools.hang(); return 'never'`, CodemodeStart{
		RuntimeIdentity: engine.RuntimeIdentity(), ParallelCalls: true, DrainAcknowledgements: true,
		Tools: []CodemodeToolDescription{{Name: "hang", Identifier: "hang"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	observe, stopObserve := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopObserve()
	var call CodemodeCall
	for {
		event, err := vm.Next(observe)
		if err != nil {
			t.Fatal(err)
		}
		if event.Call != nil {
			call = *event.Call
			continue
		}
		if event.Drain != nil {
			if err := vm.(CodemodeDrainExecution).AcknowledgeDrain(observe, *event.Drain); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if call.Name != "hang" {
		t.Fatalf("missing hang call: %+v", call)
	}
	cancelCaller()
	if event, err := vm.Next(observe); !errors.Is(err, context.Canceled) || event.Call != nil || event.Drain != nil || event.Result != nil {
		t.Fatalf("caller cancellation escaped as a terminal/event: event=%+v err=%v", event, err)
	}
	select {
	case <-joined:
	case <-observe.Done():
		t.Fatal("caller cancellation returned an error before the real remote transport joined")
	}
	// Close is cleanup only: caller cancellation above already had to join the
	// real remote transport under the independent observer deadline.
	if err := vm.Close(); err != nil {
		t.Fatal(err)
	}
}

type failingCodemodeRemoteV170 struct{ mode string }

func (r failingCodemodeRemoteV170) Execute(ctx context.Context, _ string, _ CodemodeStart, _ func(context.Context, CodemodeEvent) (CodemodeRemoteReply, error), _ func(context.Context) (CodemodeDelivery, error)) error {
	switch r.mode {
	case "failure":
		return errors.New("object reset")
	case "silent":
		return nil
	case "unreachable":
		panic("no binding")
	default:
		return fmt.Errorf("unknown fixture %q", r.mode)
	}
}

// Source: pi v1.7.0 packages/codemode/test/portable.test.ts:134-157.
// Go preserves the failure on Next rather than pretending it is a script
// result. The panic boundary is included to prove a host transport cannot hide
// a failed peer behind a successful terminal result.
func TestSourceV170CodemodePortableRemoteFailures(t *testing.T) {
	for _, mode := range []string{"failure", "silent", "unreachable"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			vm, err := (&RemoteCodemodeSandbox{Remote: failingCodemodeRemoteV170{mode: mode}, Identity: "fixture"}).Start(ctx, `return 1`, CodemodeStart{})
			if err != nil {
				t.Fatal(err)
			}
			defer vm.Close()
			event, err := vm.Next(ctx)
			if err == nil || event.Result != nil {
				t.Fatalf("remote %s hid its failure: event=%+v err=%v", mode, event, err)
			}
			if mode == "failure" && !strings.Contains(err.Error(), "object reset") {
				t.Fatal("transport cause was lost:", err)
			}
			if mode == "silent" && !strings.Contains(err.Error(), "without result") {
				t.Fatal("silent peer was not distinguished:", err)
			}
			if mode == "unreachable" && !strings.Contains(err.Error(), "panicked") {
				t.Fatal("transport panic was not contained:", err)
			}
		})
	}
}

// Source: pi v1.7.0 packages/codemode/test/worker-lifetime.test.ts:72-177.
// A native cancellation or timeout is a decided CodemodeResult only when the
// VM itself reaches its terminal interrupt. Capacity is released exactly once
// after the actual module-exit signal, unlike Node's mockable terminate/ref
// instrumentation.
func TestSourceV170CodemodeWorkerLifetimeDecisions(t *testing.T) {
	for _, mode := range []string{"timeout", "abort", "close"} {
		t.Run(mode, func(t *testing.T) {
			var acquired, released, starts atomic.Int64
			var exited <-chan struct{}
			startedWorker := make(chan struct{})
			sandbox, err := NewQuickJSSandbox(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer sandbox.Close(context.Background())
			sandbox.AcquireWorker = func() (func(), error) {
				acquired.Add(1)
				return func() {
					released.Add(1)
					if exited != nil {
						select {
						case <-exited:
						default:
							t.Error("capacity released before actual module exit")
						}
					}
				}, nil
			}
			sandbox.OnWorkerStarted = func(done <-chan struct{}) error {
				starts.Add(1)
				exited = done
				close(startedWorker)
				return nil
			}
			base, stopBase := context.WithTimeout(t.Context(), 5*time.Second)
			defer stopBase()
			startCtx := base
			cancelStart := func() {}
			if mode == "abort" {
				startCtx, cancelStart = context.WithCancel(base)
			}
			defer cancelStart()
			start := CodemodeStart{InterruptBudget: 1000}
			code := `while (true) {}`
			if mode == "timeout" {
				start.InterruptBudget = 1
			}
			if mode == "abort" {
				start.Tools = []CodemodeToolDescription{{Name: "hang", Identifier: "hang"}}
				code = `await tools.hang({}); return 1;`
			}
			vm, err := sandbox.Start(startCtx, code, start)
			if err != nil {
				t.Fatal(err)
			}
			observe, stopObserve := context.WithTimeout(t.Context(), 3*time.Second)
			defer stopObserve()
			select {
			case <-startedWorker:
			case <-observe.Done():
				t.Fatal("worker admission never started")
			}
			if mode == "abort" {
				event, err := vm.Next(observe)
				if err != nil || event.Call == nil || event.Call.ID != 1 || event.Call.Name != "hang" || event.Call.Global || len(event.Call.Arguments) != 0 {
					t.Fatalf("abort script did not reach its admitted wait call: event=%+v err=%v", event, err)
				}
				cancelStart()
				if exited == nil {
					t.Fatal("start hook did not retain the real module-exit signal")
				}
				select {
				case <-exited:
				case <-observe.Done():
					t.Fatal("caller cancellation did not terminate the admitted worker")
				}
				for released.Load() != 1 && observe.Err() == nil {
					time.Sleep(time.Millisecond)
				}
				if released.Load() != 1 {
					t.Fatalf("caller cancellation did not release exactly once: released=%d", released.Load())
				}
				for {
					event, err = vm.Next(observe)
					if errors.Is(err, context.Canceled) && observe.Err() == nil {
						continue
					}
					break
				}
				if err != nil || event.Result == nil {
					t.Fatalf("abort join lost the published terminal result: event=%+v err=%v", event, err)
				}
				const output = "Script error:\nScript aborted: Execution aborted\n\nTool calls made before the failure (they are not undone): hang (cancelled)"
				result := event.Result
				if result.Error != "aborted: Execution aborted" || result.HasValue || result.Value != nil || result.Output != output || len(result.Images) != 0 || len(result.StoreWrites) != 0 || len(result.StoreDeletes) != 0 || len(result.Calls) != 1 || result.Calls[0].Name != "hang" || result.Calls[0].Status != "cancelled" {
					t.Fatalf("abort terminal = %+v; want exact cancellation, canceled call and no success/effects", result)
				}
			} else {
				if mode == "close" {
					if err := sandbox.Close(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
				event, err := vm.Next(observe)
				if err != nil || event.Result == nil {
					t.Fatalf("%s lacked a terminal result: event=%+v err=%v", mode, event, err)
				}
				want := "timeout: Execution exceeded its interrupt budget of 1 polls"
				if mode == "close" {
					want = "aborted: Sandbox closed"
				}
				if event.Result.Error != want {
					t.Fatalf("%s outcome = %q; want %q", mode, event.Result.Error, want)
				}
			}
			if mode != "close" {
				if err := sandbox.Close(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			releaseDeadline := time.Now().Add(time.Second)
			for released.Load() != 1 && time.Now().Before(releaseDeadline) {
				time.Sleep(time.Millisecond)
			}
			if acquired.Load() != 1 || starts.Load() != 1 || released.Load() != 1 || exited == nil {
				t.Fatalf("lifecycle counts: acquired=%d started=%d released=%d exited=%v", acquired.Load(), starts.Load(), released.Load(), exited != nil)
			}
			select {
			case <-exited:
			default:
				t.Fatal("public settlement preceded actual module exit")
			}
			if err := vm.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Source: pi v1.7.0 packages/codemode/test/worker-lifetime.test.ts:181-202.
// The start callback is the final startup fence. A callback failure must keep
// private diagnostics out of the public result and prevent the script from
// producing calls or output.
func TestSourceV170CodemodeWorkerStartHookFirstCause(t *testing.T) {
	var acquired, released, started atomic.Int64
	var exited <-chan struct{}
	sandbox, err := NewQuickJSSandbox(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	sandbox.AcquireWorker = func() (func(), error) {
		acquired.Add(1)
		return func() { released.Add(1) }, nil
	}
	sandbox.OnWorkerStarted = func(done <-chan struct{}) error {
		started.Add(1)
		exited = done
		return errors.New("private lifetime diagnostic")
	}
	vm, err := sandbox.Start(t.Context(), `text('must not publish'); await tools.guest();`, CodemodeStart{
		Tools: []CodemodeToolDescription{{Name: "guest", Identifier: "guest"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	event, err := vm.Next(ctx)
	if err != nil || event.Result == nil || event.Call != nil || event.Drain != nil {
		t.Fatalf("start failure event = %+v, %v", event, err)
	}
	if event.Result.Error != "sandbox: QuickJS worker-start callback failed" || event.Result.HasValue || strings.Contains(event.Result.Output, "must not publish") || strings.Contains(event.Result.Output, "guest") {
		t.Fatalf("start failure exposed the wrong first cause or guest effects: %+v", event.Result)
	}
	if acquired.Load() != 1 || started.Load() != 1 || released.Load() != 1 || exited == nil {
		t.Fatalf("start failure accounting: acquired=%d started=%d released=%d exit=%v", acquired.Load(), started.Load(), released.Load(), exited != nil)
	}
	select {
	case <-exited:
	default:
		t.Fatal("start failure returned before module exit")
	}
}

// Source: pi v1.7.0 packages/codemode/test/worker-lifetime.test.ts:160-177.
func TestSourceV170CodemodeWorkerExitAccounting(t *testing.T) {
	var acquired, released, started, exited atomic.Int64
	sandbox, err := NewQuickJSSandbox(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	sandbox.AcquireWorker = func() (func(), error) {
		acquired.Add(1)
		return func() { released.Add(1) }, nil
	}
	sandbox.OnWorkerStarted = func(done <-chan struct{}) error {
		started.Add(1)
		go func() { <-done; exited.Add(1) }()
		return nil
	}
	for index, code := range []string{`return 1`, `return 2`} {
		vm, err := sandbox.Start(t.Context(), code, CodemodeStart{})
		if err != nil {
			t.Fatal(err)
		}
		event, err := vm.Next(t.Context())
		_ = vm.Close()
		if err != nil || event.Result == nil || event.Result.Error != "" || !event.Result.HasValue || !equalJSONValue(event.Result.Value, float64(index+1)) {
			t.Fatalf("run %q failed: event=%+v err=%v", code, event, err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for exited.Load() != 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if acquired.Load() != 2 || started.Load() != 2 || released.Load() != 2 || exited.Load() != 2 {
		t.Fatalf("exit accounting: acquired=%d started=%d released=%d exited=%d", acquired.Load(), started.Load(), released.Load(), exited.Load())
	}
}
