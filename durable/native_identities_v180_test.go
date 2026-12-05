package durable

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Supplemental source contract: ids.ts and tasks.ts allow a present empty
// name. Exercise the executable definition, plain SQLite index and task scans.
func TestV180NativeEmptyTaskKindSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "task.sqlite")
	store, err := OpenSQLite(path, SQLiteOptions{Prefix: "app_"})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	phase := func(ctx context.Context, task TaskRecord, r *TaskRuntime) error {
		return r.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) {
			return taskDone("kind:" + task.Kind), nil
		})
	}
	blank := taskDefinition(t, "", phase)
	named := taskDefinition(t, "named", phase)
	h := taskTestHarness(t, store, blank, named)
	options := TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}}
	a := createPublicTask(t, h, blank, nil, options)
	b := createPublicTask(t, h, named, nil, options)
	c := createPublicTask(t, h, blank, nil, options)
	for _, want := range []struct {
		id   ID
		kind string
	}{{a, ""}, {b, "named"}, {c, ""}} {
		stored := waitPublicTask(t, h, want.id)
		outcome := stored.State.Outcome
		if stored.Kind != want.kind || outcome == nil || outcome.Status != "completed" || outcome.Result == nil || !outcome.Result.Present || outcome.Result.Value != "kind:"+want.kind {
			t.Fatalf("task %d did not execute its registered kind: %+v", want.id, stored)
		}
	}
	var kind, sqlType string
	if err := store.db.QueryRowContext(bg, `SELECT kind, typeof(kind) FROM app_tasks WHERE id=?`, a).Scan(&kind, &sqlType); err != nil || kind != "" || sqlType != "text" {
		t.Fatalf("SQLite kind = %q (%s), %v", kind, sqlType, err)
	}
	query := TaskQuery{Order: Descending, KindSet: true}
	first, err := h.session.ScanTasks(bg, query, 1, nil)
	if err != nil || len(first.Items) != 1 || first.Items[0].ID != c || first.Next == nil {
		t.Fatalf("first descending page: %+v, %v", first, err)
	}
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenSQLite(path, SQLiteOptions{Prefix: "app_", ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(bg)
	// Use a different page size and let the cursor supply the direction.
	query.Order = ""
	last, err := reader.ScanTasks(bg, query, 2, first.Next)
	if err != nil || len(last.Items) != 1 || last.Items[0].ID != a || last.Items[0].Kind != "" || last.Next != nil {
		t.Fatalf("resumed read-only page: %+v, %v", last, err)
	}
	query.Order = Ascending
	if _, err := reader.ScanTasks(bg, query, 2, first.Next); err == nil {
		t.Fatal("resumed descending scan with a conflicting order")
	}
	all, err := reader.ScanTasks(bg, TaskQuery{}, 3, nil)
	if err != nil || all.Next != nil || !slices.Equal(taskIDsV180(all.Items), []ID{a, b, c}) {
		t.Fatalf("omitted kind after reopen: %+v, %v", all, err)
	}
}

func taskIDsV180(tasks []TaskRecord) []ID {
	ids := make([]ID, len(tasks))
	for i, task := range tasks {
		ids[i] = task.ID
	}
	return ids
}

// documents.ts supplies a key only for a family. A standalone address and a
// family member of the same kind are distinct; absence is not an empty key.
func TestV180NativeStandaloneDocumentAddress(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		s, err := OpenSession(b.store)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(bg)
		options := DefinitionOptions{
			Kind: "", Scope: "session", Version: 1,
			Initial:        func(JSON) (JSON, error) { return JSON{"standalone": true}, nil },
			CheckpointWhen: func(JSON, []Operation, CheckpointInfo) (bool, error) { return false, nil },
		}
		standalone := mustDefinition(t, options)
		options.Family = true
		family := mustDefinition(t, options)
		empty, key := "", "member"
		for _, want := range []struct {
			definition *DocumentDefinition
			key        *string
			errorText  string
		}{{standalone, &empty, "family/key mismatch"}, {family, &empty, "Document key must not be empty"}} {
			_, err := s.Commit(bg, func(tx *Tx) (any, error) {
				_, err := tx.AcquireDocument(want.definition, 0, want.key, nil)
				return nil, err
			})
			if err == nil || !strings.Contains(err.Error(), want.errorText) {
				t.Fatalf("invalid address: %v; want %q", err, want.errorText)
			}
		}
		if _, err := s.Commit(bg, func(tx *Tx) (any, error) {
			if _, err := tx.AcquireDocument(standalone, 0, nil, nil); err != nil {
				return nil, err
			}
			_, err := tx.AcquireDocument(family, 0, &key, nil)
			return nil, err
		}); err != nil {
			t.Fatal(err)
		}
		standaloneRow, found, err := b.store.FindDocument(bg, DocumentAddress{Scope: "session"}, CurrentDocumentPoint())
		if err != nil || !found || standaloneRow.Kind != "" || standaloneRow.Key != "" || documentFamily(standaloneRow) {
			t.Fatalf("standalone address: %+v, %v, %v", standaloneRow, found, err)
		}
		member, found, err := b.store.FindDocument(bg, DocumentAddress{Scope: "session", Family: true, Key: key}, CurrentDocumentPoint())
		if err != nil || !found || member.ID == standaloneRow.ID || member.Key != key || !documentFamily(member) {
			t.Fatalf("family address: %+v, %v, %v", member, found, err)
		}
	})
}
