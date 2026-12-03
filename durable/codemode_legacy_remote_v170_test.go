package durable

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// legacyWireRemoteV170 intentionally does not advertise sequence drains. Its
// drain identity is the call ID, so a delivery with seq 1 for call 2 produces
// drain ID 2, exactly as persisted pre-capability native remote journals did.
type legacyWireRemoteV170 struct{}

func (legacyWireRemoteV170) Execute(ctx context.Context, _ string, start CodemodeStart, exchange func(context.Context, CodemodeEvent) (CodemodeRemoteReply, error), receive func(context.Context) (CodemodeDelivery, error)) error {
	calls := []CodemodeCall{
		{ID: 1, Name: "codemode_slow", Arguments: JSON{}},
		{ID: 2, Name: "codemode_fast", Arguments: JSON{}},
	}
	for i := range calls {
		if _, err := exchange(ctx, CodemodeEvent{Call: &calls[i]}); err != nil {
			return err
		}
	}
	initial := CodemodeDrain{DeliveryID: 0, Issued: 2}
	reply, err := exchange(ctx, CodemodeEvent{Drain: &initial})
	if err != nil {
		return err
	}
	if reply.Acknowledged == nil || *reply.Acknowledged != initial {
		return fmt.Errorf("initial drain not acknowledged: %+v", reply)
	}
	for seq := 1; seq <= 2; seq++ {
		delivery, err := receive(ctx)
		if err != nil {
			return err
		}
		drain := CodemodeDrain{DeliveryID: delivery.Call.ID, Issued: 2}
		reply, err = exchange(ctx, CodemodeEvent{Drain: &drain})
		if err != nil {
			return err
		}
		if reply.Acknowledged == nil || *reply.Acknowledged != drain {
			return fmt.Errorf("legacy drain %d not acknowledged: %+v", seq, reply)
		}
	}
	_, err = exchange(ctx, CodemodeEvent{Result: &CodemodeResult{HasValue: true, Value: []any{"fast", "slow"}}})
	return err
}

type legacyRemoteSandboxV170 struct {
	remote     *RemoteCodemodeSandbox
	starts     atomic.Int64
	ready      chan struct{}
	release    chan struct{}
	crashAfter int
}

func (s *legacyRemoteSandboxV170) RuntimeIdentity() string           { return s.remote.RuntimeIdentity() }
func (*legacyRemoteSandboxV170) SupportsParallelCalls() bool         { return true }
func (*legacyRemoteSandboxV170) SupportsDrainAcknowledgements() bool { return true }
func (s *legacyRemoteSandboxV170) Start(ctx context.Context, code string, start CodemodeStart) (CodemodeExecution, error) {
	vm, err := s.remote.Start(ctx, code, start)
	if err != nil {
		return nil, err
	}
	return &legacyRemoteExecutionV170{CodemodeExecution: vm, first: s.starts.Add(1) == 1, sandbox: s}, nil
}

type legacyRemoteExecutionV170 struct {
	CodemodeExecution
	first   bool
	sandbox *legacyRemoteSandboxV170
}

func (e *legacyRemoteExecutionV170) Next(ctx context.Context) (CodemodeEvent, error) {
	event, err := e.CodemodeExecution.Next(ctx)
	if err == nil && e.first && e.sandbox.crashAfter != 0 && event.Drain != nil && event.Drain.DeliveryID == e.sandbox.crashAfter {
		close(e.sandbox.ready)
		<-ctx.Done()
		return CodemodeEvent{}, ctx.Err()
	}
	return event, err
}

func (e *legacyRemoteExecutionV170) AcknowledgeDrain(ctx context.Context, drain CodemodeDrain) error {
	err := e.CodemodeExecution.(CodemodeDrainExecution).AcknowledgeDrain(ctx, drain)
	if err == nil && !e.first && drain.DeliveryID == e.sandbox.crashAfter {
		close(e.sandbox.release)
	}
	return err
}

func TestCodemodeV170VersionZeroCustomRemoteUsesLegacyDrainWire(t *testing.T) {
	sandbox := &RemoteCodemodeSandbox{Remote: legacyWireRemoteV170{}, Identity: "legacy-wire-v170"}
	vm, err := sandbox.Start(context.Background(), "", CodemodeStart{
		Version: 0, ParallelCalls: true, DrainAcknowledgements: true,
		Tools: []CodemodeToolDescription{{Name: "codemode_slow"}, {Name: "codemode_fast"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	calls := map[int]CodemodeCall{}
	for range 2 {
		event, err := vm.Next(ctx)
		if err != nil || event.Call == nil {
			t.Fatal(event, err)
		}
		calls[event.Call.ID] = *event.Call
	}
	initial, err := vm.Next(ctx)
	if err != nil || initial.Drain == nil || initial.Drain.DeliveryID != 0 || initial.Drain.Issued != 2 {
		t.Fatal(initial, err)
	}
	if err := vm.(CodemodeDrainExecution).AcknowledgeDrain(ctx, *initial.Drain); err != nil {
		t.Fatal(err)
	}
	for seq, id := range []int{2, 1} {
		if err := vm.Deliver(ctx, CodemodeDelivery{Seq: seq + 1, Call: calls[id], HasValue: true, Value: nil}); err != nil {
			t.Fatal(err)
		}
		drain, err := vm.Next(ctx)
		if err != nil || drain.Drain == nil || drain.Drain.DeliveryID != id {
			t.Fatalf("legacy drain seq=%d call=%d event=%+v err=%v", seq+1, id, drain, err)
		}
		if err := vm.(CodemodeDrainExecution).AcknowledgeDrain(ctx, *drain.Drain); err != nil {
			t.Fatal(err)
		}
	}
	result, err := vm.Next(ctx)
	if err != nil || result.Result == nil || result.Result.Error != "" {
		t.Fatal(result, err)
	}
}

func TestCodemodeV170LegacyRemoteDrainIdentityReopensPersistedJournal(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		registry := NewRegistry()
		var fastEffects, slowEffects atomic.Int64
		fast := wrapRegistration("codemode_fast")
		fast.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) {
			fastEffects.Add(1)
			return ToolResult{Content: "fast"}, nil
		}
		sandbox := &legacyRemoteSandboxV170{ready: make(chan struct{}), release: make(chan struct{}), crashAfter: 2}
		slow := wrapRegistration("codemode_slow")
		slow.Execute = func(ctx context.Context, _ any, _ *ToolAPI) (ToolResult, error) {
			select {
			case <-sandbox.release:
				slowEffects.Add(1)
				return ToolResult{Content: "slow"}, nil
			case <-ctx.Done():
				return ToolResult{}, ctx.Err()
			}
		}
		if err := registry.Register(fast); err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(slow); err != nil {
			t.Fatal(err)
		}
		sandbox.remote = &RemoteCodemodeSandbox{Remote: legacyWireRemoteV170{}, Identity: "legacy-wire-v170"}
		definition := taskDefinition(t, "legacy-remote-parent", func(ctx context.Context, _ TaskRecord, r *TaskRuntime) error {
			result, err := r.RunCodemode(ctx, "run", `const slow=tools.codemode_slow({});const fast=tools.codemode_fast({});return await Promise.all([slow,fast]);`, sandbox)
			if err != nil {
				return err
			}
			if fmt.Sprint(result.Value) != "[fast slow]" {
				return reject("legacy remote result changed")
			}
			return r.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) { return taskDone(nil), nil })
		})
		if _, err := registry.RegisterTask(definition); err != nil {
			t.Fatal(err)
		}
		h := openHarness(t, b.store, Options{Registry: registry})
		id := createPublicTask(t, h, definition, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		if err := h.Resume(bg); err != nil {
			t.Fatal(err)
		}
		awaitTaskSignal(t, sandbox.ready)
		state, err := h.Snapshot(bg)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, doc := range state.Documents {
			if doc.Kind == codemodeRunKind {
				var run codemodeRunState
				if err := decodeDocumentValue(doc, h.session.limits, &run); err != nil {
					t.Fatal(err)
				}
				if run.Start.SequenceDrains {
					t.Fatal("legacy start opted into sequence drains")
				}
				raw, err := json.Marshal(doc.Value)
				if err != nil || strings.Contains(string(raw), "sequenceDrains") {
					t.Fatalf("legacy start flag was persisted raw=%s err=%v", raw, err)
				}
			}
			if doc.Kind != codemodeJournalKind {
				continue
			}
			var journal codemodeJournalState
			if err := decodeDocumentValue(doc, h.session.limits, &journal); err != nil {
				t.Fatal(err)
			}
			if journal.SequenceDrains || len(journal.Deliveries) != 1 || journal.Deliveries[0].Seq != 1 || journal.Deliveries[0].Call.ID != 2 || journal.Deliveries[0].IssuedAfter != nil {
				t.Fatalf("legacy prefix=%+v", journal)
			}
			found = true
		}
		if !found || fastEffects.Load() != 1 || slowEffects.Load() != 0 {
			t.Fatalf("legacy prefix effects found=%v fast=%d slow=%d", found, fastEffects.Load(), slowEffects.Load())
		}
		if err := h.Close(bg); err != nil {
			t.Fatal(err)
		}
		next := openHarness(t, reopenStoreAfterHarnessClose(t, b.store), h.options)
		record := waitPublicTask(t, next, id)
		if record.State.Outcome.Status != "completed" || sandbox.starts.Load() != 2 || fastEffects.Load() != 1 || slowEffects.Load() != 1 {
			t.Fatalf("legacy reopen=%+v starts=%d fast=%d slow=%d", record.State.Outcome, sandbox.starts.Load(), fastEffects.Load(), slowEffects.Load())
		}
	})
}
