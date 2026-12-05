package durable

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func v180KindDefinition(kind string) (*DocumentDefinition, error) {
	return DefineDocument(DefinitionOptions{
		Kind: kind, Version: 1, Scope: "session", Family: true,
		Initial:        func(JSON) (JSON, error) { return JSON{"n": 1}, nil },
		CheckpointWhen: func(JSON, []Operation, CheckpointInfo) (bool, error) { return false, nil },
	})
}

// Supplemental pinned Session/SQLite observation: identityProblem allows an
// empty document kind; families still require nonempty, valid member keys.
func TestV180EmptyDocumentKindDefinitionAndReopen(t *testing.T) {
	empty, err := v180KindDefinition("")
	if err != nil {
		t.Fatalf("definition rejected the empty kind: %v", err)
	}
	path := filepath.Join(t.TempDir(), "empty-kind.sqlite")
	const prefix = "app_"
	store, err := OpenSQLite(path, SQLiteOptions{Prefix: prefix})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	s, err := OpenSession(store)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(bg)
	key := "a"
	if _, err := s.Commit(bg, func(tx *Tx) (any, error) {
		_, err := tx.AcquireDocument(empty, 0, &key, nil)
		return nil, err
	}); err != nil {
		t.Fatal(err)
	}
	var kind string
	if err := store.db.QueryRowContext(bg, `SELECT kind FROM app_documents WHERE key_value='a'`).Scan(&kind); err != nil || kind != "" {
		t.Fatalf("expected a plain empty text kind, got %q: %v", kind, err)
	}
	if err := s.Close(bg); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenSQLite(path, SQLiteOptions{Prefix: prefix, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(bg)
	addr := DocumentAddress{Scope: "session", Kind: "", Key: key, Family: true}
	doc, found, err := reader.FindDocument(bg, addr, CurrentDocumentPoint())
	if err != nil || !found || doc.Kind != "" || doc.Key != key {
		t.Fatalf("read-only lookup: doc=%+v found=%v err=%v", doc, found, err)
	}
	value, found, err := reader.DocumentAt(bg, doc.ID, CurrentDocumentPoint())
	if err != nil || !found || !equalJSONValue(value.Value, JSON{"n": 1}) {
		t.Fatalf("read-only materialization: doc=%+v found=%v err=%v", value, found, err)
	}
}

// Supplemental source scan: omitted kind returns all, and an explicitly empty
// kind remains a filter on subsequent pages. Apply the same selector shape to
// the existing Go task scan and its legacy document projection.
func TestV180ExplicitEmptyKindFilters(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		empty, err := v180KindDefinition("")
		if err != nil {
			t.Fatal(err)
		}
		named, err := v180KindDefinition("named")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.Commit(bg, func(tx *Tx) (any, error) {
			for _, member := range []struct {
				def *DocumentDefinition
				key string
			}{{empty, "a"}, {named, "named-member"}, {empty, "b"}} {
				if _, err := tx.AcquireDocument(member.def, 0, &member.key, nil); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
		query := DocumentQuery{Scope: "session", At: CurrentDocumentPoint()}
		store := h.session.guardedStorage()
		all, err := store.ScanDocuments(bg, query, 10, nil)
		if err != nil || len(all.Items) != 3 || all.Items[0].Key != "a" || all.Items[1].Key != "named-member" || all.Items[2].Key != "b" {
			t.Fatalf("omitted kind query: %+v %v", all, err)
		}
		query.KindSet = true
		wire, err := json.Marshal(query)
		if err != nil {
			t.Fatal(err)
		}
		var decoded DocumentQuery
		if err := json.Unmarshal(wire, &decoded); err != nil || decoded != query {
			t.Fatalf("encoded query lost the distinction: %s (%v)", wire, err)
		}
		first, err := store.ScanDocuments(bg, decoded, 1, nil)
		if err != nil || len(first.Items) != 1 || first.Items[0].Key != "a" || first.Next == nil {
			t.Fatalf("first explicitly empty page: %+v %v", first, err)
		}
		second, err := store.ScanDocuments(bg, decoded, 1, first.Next)
		if err != nil || len(second.Items) != 1 || second.Items[0].Key != "b" || second.Next != nil {
			t.Fatalf("second explicitly empty page: %+v %v", second, err)
		}
		query.Kind, query.KindSet = "named", false
		selected, err := store.ScanDocuments(bg, query, 10, nil)
		if err != nil || len(selected.Items) != 1 || selected.Items[0].ID != all.Items[1].ID {
			t.Fatalf("existing string filter: %+v %v", selected, err)
		}
		legacy, err := b.store.(nativeTestStorage).Documents(bg, Query{Scope: "session", KindSet: true, Limit: 10})
		if err != nil || len(legacy) != 2 || !slices.Equal([]ID{legacy[0].ID, legacy[1].ID}, []ID{first.Items[0].ID, second.Items[0].ID}) {
			t.Fatalf("legacy document filter: %+v %v", legacy, err)
		}

		def := taskDefinition(t, "test.kind-filter", func(context.Context, TaskRecord, *TaskRuntime) error { return nil })
		id := createPublicTask(t, h, def, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		allTasks, err := h.session.ScanTasks(bg, TaskQuery{}, 10, nil)
		if err != nil || len(allTasks.Items) != 1 || allTasks.Items[0].ID != id {
			t.Fatalf("omitted task filter: %+v %v", allTasks, err)
		}
		noTask := TaskQuery{KindSet: true}
		filtered, err := h.session.ScanTasks(bg, noTask, 10, nil)
		if err != nil || len(filtered.Items) != 0 || filtered.Next != nil {
			t.Fatalf("empty task filter included a named task: %+v %v", filtered, err)
		}
		if _, err := h.Commit(bg, func(tx *Tx) (any, error) {
			beforeWrite, err := tx.ScanTasks(noTask, 10, nil)
			if err != nil || len(beforeWrite.Items) != 0 || beforeWrite.Next != nil {
				return nil, fmt.Errorf("transaction empty task filter: %+v %v", beforeWrite, err)
			}
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestV180DocumentKindWirePresence(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		valid       bool
	}{
		{"present-empty", `,"kind":""`, true},
		{"missing", ``, false},
		{"null", `,"kind":null`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var frame Document
			data := []byte(`{"id":2,"scope":"session","key":"","version":1,"value":{}` + tc.field + `}`)
			if err := decodeStrict(data, DefaultLimits(), DefaultLimits().MaxRecordBytes, &frame); (err == nil) != tc.valid || frame.Kind != "" {
				t.Fatalf("native document kind: %q, err=%v", frame.Kind, err)
			}
			var cmd StorageWrite
			data = []byte(`{"type":"document.create","record":{"id":2,"scope":{"kind":"session"}` + tc.field + `},"content":{"kind":"base","version":1,"value":{}}}`)
			if err := json.Unmarshal(data, &cmd); (err == nil) != tc.valid || (tc.valid && (cmd.Record == nil || cmd.Record.Kind != "")) {
				t.Fatalf("public command kind: %+v, err=%v", cmd.Record, err)
			}
		})
	}
}

// A v2 record contains an explicit empty kind while its index still holds the
// JSON string token. Read-only projection and writer migration must agree.
func TestV180SQLiteMigratesEmptyDocumentKind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-empty-kind.sqlite")
	const prefix = "app_"
	old := v180LegacySQLite(t, path, prefix, 2)
	execV180Legacy(t, old, prefix, `INSERT INTO pi_schema_record_ids VALUES (2,'document')`)
	execV180Legacy(t, old, prefix, `INSERT INTO pi_schema_documents VALUES
		(2,'""',1,'"a"','session',0,1,NULL,'{"id":2,"kind":"","key":"a","scope":{"kind":"session"},"createdAt":1}')`)
	execV180Legacy(t, old, prefix, `INSERT INTO pi_schema_document_revisions VALUES (2,1,'base',1,'{"n":1}')`)
	execV180Legacy(t, old, prefix, `UPDATE pi_schema_durable_metadata SET next_id='3',next_seq=2`)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		readOnly bool
		marker   int
		index    string
	}{{true, 2, `""`}, {false, 3, ""}} {
		store, err := OpenSQLite(path, SQLiteOptions{Prefix: prefix, ReadOnly: tc.readOnly})
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close(bg)
		var marker int
		var index string
		if err := store.db.QueryRowContext(bg, `SELECT version,kind FROM app_durable_schema,app_documents WHERE id=2`).Scan(&marker, &index); err != nil || marker != tc.marker || index != tc.index {
			t.Fatalf("readOnly=%v marker=%d index=%q: %v", tc.readOnly, marker, index, err)
		}
		page, err := store.ScanDocuments(bg, DocumentQuery{Scope: "session", At: CurrentDocumentPoint(), KindSet: true}, 1, nil)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != 2 || page.Items[0].Kind != "" || page.Next != nil {
			t.Fatalf("readOnly=%v page=%+v: %v", tc.readOnly, page, err)
		}
		if err := store.Close(bg); err != nil {
			t.Fatal(err)
		}
	}
}
