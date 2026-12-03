package durable

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
)

// Source: pi v1.7.0 harness-nested-tools.test.ts:737. A stops only after B
// observes cancellation. Parent settlement must mark both callbacks before
// joining either child's genuine terminal outcome.
func TestSourceV170NestedSettlementMarksAllOwnedSiblingsBeforeJoin(t *testing.T) {
	sqliteStore(t, func(t *testing.T, fixture sqliteFixture) {
		var aRuns, bRuns atomic.Int32
		var bSawAbort atomic.Bool
		var parentID, aID, bID atomic.Uint64
		aStarted, bStarted := make(chan struct{}), make(chan struct{})
		bRunExited, abortHookEntered := make(chan struct{}), make(chan struct{})
		releaseAbortHook, returnParent := make(chan struct{}), make(chan struct{})
		storage := &nestedSettlementOrderStorage{Storage: fixture.store, aStored: make(chan struct{})}

		a := wrapRegistration("a")
		a.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) {
			aRuns.Add(1)
			close(aStarted)
			<-bRunExited
			return ToolResult{Content: "a"}, nil
		}
		b := wrapRegistration("b")
		b.Execute = func(ctx context.Context, _ any, _ *ToolAPI) (ToolResult, error) {
			bRuns.Add(1)
			close(bStarted)
			<-ctx.Done()
			bSawAbort.Store(true)
			close(bRunExited)
			return ToolResult{}, ctx.Err()
		}
		batch := wrapRegistration("batch")
		batch.Execute = func(ctx context.Context, _ any, api *ToolAPI) (ToolResult, error) {
			parentID.Store(uint64(api.TaskID()))
			aHandle, err := api.StartTool(ctx, "a", "a", JSON{})
			if err != nil {
				return ToolResult{}, err
			}
			aID.Store(uint64(aHandle.ID()))
			bHandle, err := api.StartTool(ctx, "b", "b", JSON{})
			if err != nil {
				return ToolResult{}, err
			}
			bID.Store(uint64(bHandle.ID()))
			<-aStarted
			<-bStarted
			<-returnParent
			return ToolResult{Content: "batch"}, nil
		}
		registry := NewRegistry()
		for _, registration := range []ToolRegistration{a, b, batch} {
			if err := registry.Register(registration); err != nil {
				t.Fatal(err)
			}
		}
		if err := registry.Install(&Extension{Name: "abort-gate", ToolHooks: ToolHooks{AfterTool: func(ctx context.Context, call goai.ToolCall, result ToolResult, _ *HookAPI) (*ToolResult, error) {
			if call.Name == "b" {
				close(abortHookEntered)
				select {
				case <-releaseAbortHook:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return &result, nil
		}}}); err != nil {
			t.Fatal(err)
		}

		calls := 0
		ref, options := setupFakeAPI(t, func(context.Context, *goai.Model, *goai.Context, *goai.StreamOptions) <-chan goai.Event {
			calls++
			ch := make(chan goai.Event, 1)
			if calls == 1 {
				ch <- &goai.DoneEvent{Reason: goai.StopReasonToolUse, Message: &goai.Message{Role: goai.RoleAssistant, StopReason: goai.StopReasonToolUse, Content: []goai.ContentBlock{{Type: "toolCall", ID: "c1", Name: "batch", Arguments: JSON{}}}}}
			} else {
				ch <- terminal("done")
			}
			close(ch)
			return ch
		})
		options.Registry = registry
		harness := openHarness(t, storage, options)
		cleanupTaskGates(t, releaseAbortHook, returnParent)
		conversation := root(t, harness, ref)
		submission, err := conversation.Submit(bg, Input{Type: "input", Content: "go"})
		if err != nil {
			t.Fatal(err)
		}
		awaitNestedSettlementSignal(t, aStarted)
		awaitNestedSettlementSignal(t, bStarted)
		if aRuns.Load() != 1 || bRuns.Load() != 1 {
			t.Fatalf("callbacks before parent return = %d, %d; want 1, 1", aRuns.Load(), bRuns.Load())
		}
		close(returnParent)
		awaitNestedSettlementSignal(t, bRunExited)
		awaitNestedSettlementSignal(t, abortHookEntered)
		awaitNestedSettlementSignal(t, storage.aStored)
		if !bSawAbort.Load() {
			t.Fatal("B abort hook entered before B observed cancellation")
		}

		state, err := harness.Snapshot(bg)
		if err != nil {
			t.Fatal(err)
		}
		for label, id := range map[string]ID{"a": ID(aID.Load()), "b": ID(bID.Load())} {
			task, ok := state.Tasks[id]
			if !ok || !taskAborted(task) || task.Owner != ID(parentID.Load()) {
				t.Fatalf("%s abort mark not adopted: %+v", label, task)
			}
		}
		parent := state.Tasks[ID(parentID.Load())]
		if parent.Status == "completing" || taskHasDecidedOutcome(parent) || terminalStatus(parent.Status) {
			t.Fatal("parent became deciding or terminal while abort hook was held", parent)
		}
		if modelToolReceipts(t, conversation) != 0 {
			t.Fatal("model receipt published while nested abort hook was held")
		}
		if got := storage.receipts(); !slices.Equal(got, []string{"nested:a"}) {
			t.Fatalf("stored terminal receipts while B abort hook held = %v; want [nested:a]", got)
		}

		releaseTaskGate(releaseAbortHook)
		ctx, cancel := context.WithTimeout(bg, 10*time.Second)
		defer cancel()
		settled, err := submission.Wait(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if settled.Record.Status != "done" {
			t.Fatal("batch did not settle", settled.Record.Status)
		}
		if got := storage.receipts(); !slices.Equal(got, []string{"nested:a", "nested:b", "model"}) {
			t.Fatalf("stored terminal receipt order = %v; want [nested:a nested:b model]", got)
		}
		if modelToolReceipts(t, conversation) != 1 {
			t.Fatal("normal model receipt missing")
		}
		state, err = harness.Snapshot(bg)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []ID{ID(aID.Load()), ID(bID.Load())} {
			if !terminalStatus(state.Tasks[id].Status) || state.Tasks[id].Execution.Native.State.Outcome == nil {
				t.Fatal("nested task did not adopt terminal outcome", state.Tasks[id])
			}
		}
		if aRuns.Load() != 1 || bRuns.Load() != 1 {
			t.Fatal("nested executions", aRuns.Load(), bRuns.Load())
		}
	})
}

func awaitNestedSettlementSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(15 * time.Second):
		t.Fatal("nested settlement barrier timed out")
	}
}

func modelToolReceipts(t *testing.T, conversation *ConversationHandle) int {
	t.Helper()
	page, err := conversation.Entries(bg, EntryQuery{}, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range page.Items {
		for _, receipt := range entry.Model {
			if receipt.Role == goai.RoleToolResult {
				count++
			}
		}
	}
	return count
}

// A settlement cleanup request is not public AbortTask supersession: a restart
// mark already owned by the invocation must remain the reason seen by cleanup.
func TestSourceV170OwnedAbortPreservesRestartMark(t *testing.T) {
	sqliteStore(t, func(t *testing.T, fixture sqliteFixture) {
		var observed atomic.Value
		childDefinition := taskDefinition(t, "nested-settlement-restart-child", func(context.Context, TaskRecord, *TaskRuntime) error {
			return errors.New("ordinary child execution must not start")
		})
		childDefinition.options.Abort = func(ctx context.Context, record TaskRecord, runtime *TaskRuntime) error {
			observed.Store(record.AbortReason)
			return runtime.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) {
				return &TaskState{Status: "terminal", Outcome: &TaskOutcome{Status: "aborted", Reason: "restart_preserved"}}, nil
			})
		}
		parentDefinition := taskDefinition(t, "nested-settlement-restart-parent", func(ctx context.Context, record TaskRecord, runtime *TaskRuntime) error {
			var child ID
			if err := runtime.Commit(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
				var err error
				child, err = tx.CreateTask(childDefinition, nil, TaskOptions{Ownership: TaskOwnership{Kind: "task", Task: record.ID}})
				return nil, err
			}); err != nil {
				return err
			}
			if err := runtime.Commit(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
				marked := markTask(tx.state.Tasks[child])
				marked.AbortReason = "restart"
				return nil, tx.stage(Write{Op: "put-task", Task: &marked})
			}); err != nil {
				return err
			}
			if err := runtime.AbortOwned(ctx, child); err != nil {
				return err
			}
			settled, ok, err := runtime.Task(ctx, child)
			if err != nil || !ok || settled.AbortReason != "restart" || settled.State.Outcome == nil || settled.State.Outcome.Reason != "restart_preserved" {
				return errors.New("owned abort replaced restart marker")
			}
			return runtime.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) { return taskDone("parent"), nil })
		})
		harness := taskTestHarness(t, fixture.store, parentDefinition, childDefinition)
		parent := createPublicTask(t, harness, parentDefinition, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		result := waitPublicTask(t, harness, parent)
		if result.State.Outcome == nil || result.State.Outcome.Status != "completed" {
			t.Fatal(result)
		}
		if got, _ := observed.Load().(string); got != "restart" {
			t.Fatalf("abort handler reason = %q; want restart", got)
		}
	})
}

func TestSourceV170NestedSettlementFailureHasNoFallbackReceipt(t *testing.T) {
	for _, mode := range []string{"mark-refused", "terminal-poison"} {
		t.Run(mode, func(t *testing.T) {
			sqliteStore(t, func(t *testing.T, fixture sqliteFixture) {
				cause := errors.New("nested settlement storage " + mode)
				ignoredEntered, ignoredAbort, releaseIgnored := make(chan struct{}), make(chan struct{}), make(chan struct{})
				bStarted := make(chan struct{})
				var aID, bID, parentID atomic.Uint64

				a := wrapRegistration("a")
				a.Execute = func(ctx context.Context, _ any, _ *ToolAPI) (ToolResult, error) {
					close(ignoredEntered)
					<-ctx.Done()
					close(ignoredAbort)
					<-releaseIgnored
					return ToolResult{}, ctx.Err()
				}
				b := wrapRegistration("b")
				b.Execute = func(ctx context.Context, _ any, _ *ToolAPI) (ToolResult, error) {
					close(bStarted)
					<-ctx.Done()
					return ToolResult{}, ctx.Err()
				}
				batch := wrapRegistration("batch")
				batch.Execute = func(ctx context.Context, _ any, api *ToolAPI) (ToolResult, error) {
					parentID.Store(uint64(api.TaskID()))
					aHandle, err := api.StartTool(ctx, "a", "a", JSON{})
					if err != nil {
						return ToolResult{}, err
					}
					aID.Store(uint64(aHandle.ID()))
					bHandle, err := api.StartTool(ctx, "b", "b", JSON{})
					if err != nil {
						return ToolResult{}, err
					}
					bID.Store(uint64(bHandle.ID()))
					<-ignoredEntered
					<-bStarted
					return ToolResult{Content: "batch"}, nil
				}
				registry := NewRegistry()
				for _, registration := range []ToolRegistration{a, b, batch} {
					if err := registry.Register(registration); err != nil {
						t.Fatal(err)
					}
				}
				var calls int
				ref, options := setupFakeAPI(t, func(context.Context, *goai.Model, *goai.Context, *goai.StreamOptions) <-chan goai.Event {
					calls++
					ch := make(chan goai.Event, 1)
					if calls == 1 {
						ch <- &goai.DoneEvent{Reason: goai.StopReasonToolUse, Message: &goai.Message{Role: goai.RoleAssistant, StopReason: goai.StopReasonToolUse, Content: []goai.ContentBlock{{Type: "toolCall", ID: "c1", Name: "batch", Arguments: JSON{}}}}}
					} else {
						ch <- terminal("done")
					}
					close(ch)
					return ch
				})
				options.Registry = registry
				harness := openHarness(t, fixture.store, options)
				cleanupTaskGates(t, releaseIgnored)
				selected := installNestedSettlementFault(t, harness, mode, cause)
				conversation := root(t, harness, ref)
				if _, err := conversation.Submit(bg, Input{Type: "input", Content: "go"}); err != nil {
					t.Fatal(err)
				}
				awaitNestedSettlementSignal(t, ignoredEntered)
				awaitNestedSettlementSignal(t, bStarted)
				awaitNestedSettlementSignal(t, selected)
				awaitNestedSettlementSignal(t, ignoredAbort)
				releaseTaskGate(releaseIgnored)
				ctx, cancel := context.WithTimeout(bg, 3*time.Second)
				defer cancel()
				closed, err := harness.session.Closed(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if closed.Reason != "failed" {
					t.Fatal("session did not preserve failure", closed)
				}
				if mode == "mark-refused" && !errors.Is(closed.Error, cause) || mode == "terminal-poison" && !errors.Is(closed.Error, ErrPoisoned) {
					t.Fatalf("first cause = %v; want %v mode", closed.Error, mode)
				}
				if err := harness.Close(bg); err != nil {
					t.Fatal(err)
				}
				projection, err := testStorageProjection(reopenStoreAfterHarnessClose(t, fixture.store)).Snapshot(bg)
				if err != nil {
					t.Fatal(err)
				}
				parent := projection.Tasks[ID(parentID.Load())]
				if parent.Status == "completing" || terminalStatus(parent.Status) || taskHasDecidedOutcome(parent) {
					t.Fatal("parent invented a fallback terminal state", parent)
				}
				for _, entry := range projection.Entries {
					for _, receipt := range entry.Model {
						if receipt.Role == goai.RoleToolResult || receipt.ToolCallID != "" {
							t.Fatal("parent published a model tool receipt after failed cleanup", receipt)
						}
					}
				}
				if !taskAborted(projection.Tasks[ID(aID.Load())]) {
					t.Fatal("ignored child was not marked before the later failure")
				}
				bTask := projection.Tasks[ID(bID.Load())]
				if mode == "mark-refused" && taskAborted(bTask) {
					t.Fatal("refused B mark was adopted")
				}
				if mode == "terminal-poison" && (!taskHasDecidedOutcome(bTask) || !errors.Is(closed.Error, ErrPoisoned)) {
					t.Fatal("poisoned B terminal adoption not preserved", bTask, closed.Error)
				}
			})
		})
	}
}

type nestedSettlementOrderStorage struct {
	Storage
	mu      sync.Mutex
	order   []string
	aStored chan struct{}
	aOnce   sync.Once
}

func (s *nestedSettlementOrderStorage) Commit(ctx context.Context, batches [][]StorageWrite, receive func(int, uint64)) (CommitResult, error) {
	result, err := s.Storage.Commit(ctx, batches, receive)
	if err != nil {
		return result, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, batch := range batches {
		for _, write := range batch {
			record, ok := recordValue[TaskRecord](write.Value)
			if !ok || record.Kind != "pi.tool" || record.Input == nil || record.State.Status != "terminal" {
				continue
			}
			switch generationObject(record.Input.Value)["kind"] {
			case "nested":
				call := generationObject(record.Input.Value)["call"]
				name, _ := generationObject(call)["name"].(string)
				s.order = append(s.order, "nested:"+name)
				if name == "a" {
					s.aOnce.Do(func() { close(s.aStored) })
				}
			case "model":
				s.order = append(s.order, "model")
			}
		}
	}
	return result, nil
}

func (s *nestedSettlementOrderStorage) receipts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.order...)
}

func installNestedSettlementFault(t *testing.T, harness *Harness, mode string, cause error) <-chan struct{} {
	t.Helper()
	selected := make(chan struct{})
	var once sync.Once
	core := harness.session.core
	original := core.appendFrame
	installTaskAppend(t, harness, core, func(kind byte, ordinal, high uint64, payload []byte) error {
		fail := false
		if kind == 2 {
			var commit commitRecord
			if err := decodeStrict(payload, harness.session.limits, harness.session.limits.MaxFramePayloadBytes, &commit); err != nil {
				return err
			}
			for _, write := range commit.Writes {
				if write.Task == nil || write.Task.Kind != "pi.tool" || write.Task.Execution == nil || write.Task.Execution.Native == nil || write.Task.Execution.Native.Input == nil {
					continue
				}
				input := generationObject(write.Task.Execution.Native.Input.Value)
				name, _ := generationObject(input["call"])["name"].(string)
				if input["kind"] != "nested" || name != "b" {
					continue
				}
				if mode == "mark-refused" && write.Task.Execution.Native.AbortRequested || mode == "terminal-poison" && taskHasDecidedOutcome(*write.Task) {
					fail = true
				}
			}
		}
		if !fail {
			if original != nil {
				return original(kind, ordinal, high, payload)
			}
			return nil
		}
		once.Do(func() { close(selected) })
		if mode == "mark-refused" {
			return cause
		}
		if original != nil {
			if err := original(kind, ordinal, high, payload); err != nil {
				return err
			}
		}
		return errors.New("uncertain " + cause.Error())
	})
	return selected
}
