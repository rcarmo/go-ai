package durable

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// harness-ownership.test.ts:315–336: create the whole chain together, open
// all gates except the live leaf, and let every task run its real phase. No
// state, scheduler pass, host completion, or SQLite receipt is injected.
func TestSQLiteDeepOwnershipHostPhases(t *testing.T) {
	if os.Getenv("PI_PARITY_DEEP_OWNERSHIP") != "1" {
		t.Skip("set PI_PARITY_DEEP_OWNERSHIP=1 to run all 20,002 SQLite task phases")
	}
	const links = 20_000
	const tasks = links + 2
	limits := DefaultLimits()
	limits.MaxWrites = tasks
	limits.MaxMembers = 32_768
	limits.MaxNodes = 1_048_576
	limits.MaxFramePayloadBytes = 8 << 20
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "ownership.sqlite"), SQLiteOptions{Prefix: "app_", Limits: &limits})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	gate := make(chan struct{})
	runs := make([]atomic.Uint32, tasks)
	var finished atomic.Int64
	ctx := t.Context()
	hold := taskDefinition(t, "test.deep-owner-phase", func(ctx context.Context, task TaskRecord, runtime *TaskRuntime) error {
		index, err := task.Input.Value.(json.Number).Int64()
		if err != nil || index < 0 || index >= tasks {
			return fmt.Errorf("invalid task index: %v", task.Input.Value)
		}
		runs[index].Add(1)
		if index == tasks-1 {
			select {
			case <-gate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := runtime.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) {
			return taskDone(nil), nil
		}); err != nil {
			return err
		}
		if count := finished.Add(1); count == 100 || count%1000 == 0 {
			t.Logf("%d/%d host outcome commits returned", count, tasks)
		}
		return nil
	})
	h := taskTestHarness(t, store, hold)
	root, err := h.Root(ctx, AgentChange{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := h.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]ID, tasks)
	created := time.Now()
	_, err = root.Commit(ctx, func(tx *Tx) (any, error) {
		owner := TaskOwnership{Kind: "conversation"}
		for i := range ids {
			id, err := tx.CreateTask(hold, i, TaskOptions{Ownership: owner})
			if err != nil {
				return nil, fmt.Errorf("create task %d: %w", i+1, err)
			}
			ids[i] = id
			owner = TaskOwnership{Kind: "task", Task: id}
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after, err := h.Snapshot(ctx)
	if err != nil || len(after.Tasks) != tasks || after.Seq != before.Seq+1 {
		t.Fatalf("creation: tasks=%d seq=%d, want %d at %d: %v", len(after.Tasks), after.Seq, tasks, before.Seq+1, err)
	}
	t.Logf("published %d tasks at one sequence in %s", tasks, time.Since(created))
	top, leaf := ids[0], ids[tasks-1]
	if err := h.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	// Use the pinned test's 500 polls at 5ms intervals for the top hold.
	for attempt := 0; ; attempt++ {
		record, found, err := h.Task(ctx, top)
		if err != nil || !found || record.State.Status == "terminal" {
			t.Fatalf("top settled before the leaf gate: state=%s found=%v err=%v", record.State.Status, found, err)
		}
		if record.State.Status == "completing" {
			break
		}
		if attempt == 500 {
			t.Fatal("top did not reach completing")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(gate)
	t.Log("top is completing; released leaf gate")
	for _, id := range []ID{leaf, top} {
		record, err := h.WaitForTask(ctx, id)
		if err != nil || record.State.Outcome == nil || record.State.Outcome.Status != "completed" {
			t.Fatalf("task %d settlement: state=%+v err=%v", id, record.State, err)
		}
	}
	after, err = h.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		record := after.Tasks[id]
		if runs[i].Load() != 1 || record.Status != "done" || record.Execution == nil || record.Execution.Native == nil || record.Execution.Native.State.Outcome == nil || record.Execution.Native.State.Outcome.Status != "completed" {
			t.Fatalf("task %d ran %d times, status=%s", id, runs[i].Load(), record.Status)
		}
	}
}
