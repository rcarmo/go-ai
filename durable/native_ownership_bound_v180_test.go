package durable

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// harness-ownership.test.ts:315–336 builds 20,000 links plus top and leaf
// in one transaction. Go keeps its smaller atomic transaction ceiling.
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
