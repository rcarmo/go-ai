package durable

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// harness-ownership.test.ts:315–336 builds 20,000 links plus top and leaf
// in one transaction. The default Go policy keeps its smaller atomic ceiling.
func TestV180NativeOwnershipBatchRefusalIsAtomic(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "ownership.sqlite"), SQLiteOptions{Prefix: "app_"})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	hold := taskDefinition(t, "test.deep-owner", func(context.Context, TaskRecord, *TaskRuntime) error { return nil })
	h := taskTestHarness(t, store, hold)
	root, err := h.Root(bg, AgentChange{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := h.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	const tasks = 20_002
	staged := 0
	_, refusal := root.Commit(bg, func(tx *Tx) (any, error) {
		ownership := TaskOwnership{Kind: "conversation"}
		for range tasks {
			id, err := tx.CreateTask(hold, nil, TaskOptions{Ownership: ownership})
			if err != nil {
				return nil, err
			}
			staged++
			ownership = TaskOwnership{Kind: "task", Task: id}
		}
		return nil, nil
	})
	if staged != DefaultLimits().MaxWrites || refusal == nil || !strings.Contains(refusal.Error(), "invalid write count") {
		t.Fatalf("staged %d of %d tasks; want write-limit refusal at %d: %v", staged, tasks, DefaultLimits().MaxWrites, refusal)
	}
	after, err := h.Snapshot(bg)
	if err != nil || after.Seq != before.Seq || len(after.Tasks) != 0 {
		t.Fatalf("rejected batch published: before seq=%d, after seq=%d tasks=%d: %v", before.Seq, after.Seq, len(after.Tasks), err)
	}
	var rows int
	if err := store.db.QueryRowContext(bg, `SELECT count(*) FROM app_tasks`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rejected batch wrote %d task rows: %v", rows, err)
	}
	t.Logf("%s: %d of %d tasks staged; no task records or commit published", refusal, staged, tasks)
}

// The pinned fixture's top, 20,000 links, and leaf must publish together.
func TestSQLiteDeepOwnershipSingleCommit(t *testing.T) {
	limits := DefaultLimits()
	limits.MaxWrites = 20_002
	limits.MaxMembers = 32_768
	limits.MaxNodes = 1_048_576
	limits.MaxFramePayloadBytes = 8 << 20
	path := filepath.Join(t.TempDir(), "ownership.sqlite")
	store, err := OpenSQLite(path, SQLiteOptions{Prefix: "app_", Limits: &limits})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	leafGate := make(chan struct{})
	reachedLeaf := make(chan struct{})
	hold := taskDefinition(t, "test.deep-owner", func(ctx context.Context, record TaskRecord, runtime *TaskRuntime) error {
		if record.Owner != 0 {
			close(reachedLeaf)
			select {
			case <-leafGate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return runtime.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) {
			return taskDone("finished"), nil
		})
	})
	h := taskTestHarness(t, store, hold)
	root, err := h.Root(bg, AgentChange{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := h.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	var top, leaf ID
	_, err = root.Commit(bg, func(tx *Tx) (any, error) {
		ownership := TaskOwnership{Kind: "conversation"}
		for i := range limits.MaxWrites {
			id, err := tx.CreateTask(hold, i, TaskOptions{Ownership: ownership})
			if err != nil {
				return nil, fmt.Errorf("create task %d: %w", i+1, err)
			}
			if i == 0 {
				top = id
			}
			leaf = id
			ownership = TaskOwnership{Kind: "task", Task: id}
		}
		if _, err := tx.CreateTask(hold, nil, TaskOptions{Ownership: ownership}); err == nil || !strings.Contains(err.Error(), "invalid write count") {
			return nil, fmt.Errorf("expected the configured write ceiling: %v", err)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRowContext(bg, `SELECT count(*) FROM app_tasks`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	after, err := h.Snapshot(bg)
	if err != nil || count != limits.MaxWrites || after.Seq != before.Seq+1 {
		t.Fatalf("task rows=%d, seq=%d, want %d at %d: %v", count, after.Seq, limits.MaxWrites, before.Seq+1, err)
	}
	for id := leaf; id > top; id-- {
		if got := after.Tasks[id].Owner; got != id-1 {
			t.Fatalf("task %d: owner=%d, want %d", id, got, id-1)
		}
	}
	t.Logf("committed %d tasks at SQLite sequence %d", count, after.Seq)
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	// Prepare 20,000 ended bridges through the raw SQLite interface and
	// reopen the harness. Only the top and the leaf execute host phases in
	// this witness; the creation transaction above contains every link.
	store, err = OpenSQLite(path, SQLiteOptions{Prefix: "app_"})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	if got, err := store.Limits(); err != nil || got != limits {
		t.Fatal("reopen lost the explicit storage limits")
	}
	var writes []Write
	for id := top + 1; id < leaf; id++ {
		task := after.Tasks[id]
		task.Status = "done"
		task.Execution.Native.State = *taskDone(nil)
		writes = append(writes, Write{Op: "put-task", Task: &task})
	}
	// Terminal records are larger than the pending writes. Prepare this
	// separate recovery fixture within the same JSON node budget.
	for part := range slices.Chunk(writes, 10_000) {
		if _, err := store.Apply(bg, Batch{Writes: part}); err != nil {
			t.Fatal(err)
		}
	}
	registry := NewRegistry()
	if _, err := registry.RegisterTask(hold); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(bg, store, Options{Registry: registry})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(bg)
	ctx, cancel := context.WithTimeout(bg, 20*time.Second)
	defer cancel()
	if err := reopened.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reachedLeaf:
	case <-ctx.Done():
		t.Fatal("leaf did not start:", ctx.Err())
	}
	for {
		parent, found, err := reopened.Task(ctx, top)
		if err != nil || !found || parent.State.Status == "terminal" {
			t.Fatalf("top settled before its leaf: state=%s found=%v err=%v", parent.State.Status, found, err)
		}
		if parent.State.Status == "completing" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("top did not reach completing:", ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	close(leafGate)
	for _, id := range []ID{leaf, top} {
		got, err := reopened.WaitForTask(ctx, id)
		if err != nil || got.State.Outcome == nil || got.State.Outcome.Status != "completed" {
			t.Fatalf("task %d settlement: state=%+v err=%v", id, got.State, err)
		}
	}
}
