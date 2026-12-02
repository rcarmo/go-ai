package durable

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Source: pi v1.7.0 harness-nested-tools.test.ts:737. A stops only after B
// observes cancellation. Parent settlement must therefore mark both callbacks
// before joining either child's genuine terminal outcome.
func TestSourceV170NestedSettlementMarksAllOwnedSiblingsBeforeJoin(t *testing.T) {
	sqliteStore(t, func(t *testing.T, fixture sqliteFixture) {
		var aRuns, bRuns atomic.Int32
		var bSawAbort atomic.Bool
		var aStartedOnce, bStartedOnce, bFinishedOnce sync.Once
		aStarted, bStarted := make(chan struct{}), make(chan struct{})
		bFinished, forceB := make(chan struct{}), make(chan struct{})
		parentReady, returnParent := make(chan struct{}), make(chan struct{})
		cleanupTaskGates(t, bFinished, forceB, returnParent)

		a := wrapRegistration("a")
		a.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) {
			aRuns.Add(1)
			aStartedOnce.Do(func() { close(aStarted) })
			<-bFinished
			return ToolResult{Content: "a"}, nil
		}
		b := wrapRegistration("b")
		b.Execute = func(ctx context.Context, _ any, _ *ToolAPI) (ToolResult, error) {
			bRuns.Add(1)
			bStartedOnce.Do(func() { close(bStarted) })
			select {
			case <-ctx.Done():
				bSawAbort.Store(true)
			case <-forceB:
			}
			bFinishedOnce.Do(func() { close(bFinished) })
			return ToolResult{}, errors.New("b stopped")
		}
		batch := wrapRegistration("batch")
		batch.Execute = func(ctx context.Context, _ any, api *ToolAPI) (ToolResult, error) {
			if _, err := api.StartTool(ctx, "a", "a", JSON{}); err != nil {
				return ToolResult{}, err
			}
			if _, err := api.StartTool(ctx, "b", "b", JSON{}); err != nil {
				return ToolResult{}, err
			}
			<-aStarted
			<-bStarted
			close(parentReady)
			<-returnParent
			return ToolResult{Content: "batch"}, nil
		}

		storage := &nestedSettlementOrderStorage{Storage: fixture.store}
		harness, conversation := openNestedResultHarness(t, storage, a, b, batch)
		submission, err := conversation.Submit(bg, Input{Type: "input", Content: "go"})
		if err != nil {
			t.Fatal(err)
		}
		awaitTaskSignal(t, parentReady)
		if aRuns.Load() != 1 || bRuns.Load() != 1 {
			t.Fatalf("callbacks before parent return = %d, %d; want 1, 1", aRuns.Load(), bRuns.Load())
		}
		close(returnParent)
		ctx, cancel := context.WithTimeout(bg, 3*time.Second)
		defer cancel()
		settled, err := submission.Wait(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if settled.Record.Status != "done" || !bSawAbort.Load() {
			t.Fatal("batch did not observe sibling abort", settled.Record.Status, bSawAbort.Load())
		}
		if storage.prematureParent.Load() {
			t.Fatal("parent terminal publication preceded nested terminal outcomes")
		}
		state, err := harness.Snapshot(bg)
		if err != nil {
			t.Fatal(err)
		}
		var nested int
		for _, task := range state.Tasks {
			if task.Kind != "pi.tool" || task.Execution == nil || task.Execution.Native == nil || task.Execution.Native.Input == nil || generationObject(task.Execution.Native.Input.Value)["kind"] != "nested" {
				continue
			}
			nested++
			if !terminalStatus(task.Status) || task.Execution.Native.State.Outcome == nil {
				t.Fatal("nested task not terminal", task)
			}
		}
		if nested != 2 || aRuns.Load() != 1 || bRuns.Load() != 1 {
			t.Fatal("nested executions", nested, aRuns.Load(), bRuns.Load())
		}
	})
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

type nestedSettlementOrderStorage struct {
	Storage
	prematureParent atomic.Bool
	mu              sync.Mutex
	terminalNested  map[ID]ID
}

func (s *nestedSettlementOrderStorage) Commit(ctx context.Context, batches [][]StorageWrite, receive func(int, uint64)) (CommitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminalNested == nil {
		s.terminalNested = map[ID]ID{}
	}
	for _, batch := range batches {
		for _, write := range batch {
			if write.Type != "task" {
				continue
			}
			var record TaskRecord
			switch value := write.Value.(type) {
			case TaskRecord:
				record = value
			case *TaskRecord:
				if value != nil {
					record = *value
				}
			default:
				continue
			}
			if record.Kind != "pi.tool" || record.Input == nil || record.State.Status != "terminal" {
				continue
			}
			switch generationObject(record.Input.Value)["kind"] {
			case "nested":
				s.terminalNested[record.ID] = record.Owner
			case "model":
				terminalChildren := 0
				for _, owner := range s.terminalNested {
					if owner == record.ID {
						terminalChildren++
					}
				}
				if terminalChildren != 2 {
					s.prematureParent.Store(true)
				}
			}
		}
	}
	return s.Storage.Commit(ctx, batches, receive)
}
