package durable

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Translate pi v1.8.0 sqlite-migrations.test.ts through OpenSQLite. The
// Go read projection also needs record claims, counters and document bases.
func v180LegacySQLite(t *testing.T, path, prefix string, version int) *sql.DB {
	t.Helper()
	db := openV170RawSQLite(t, path)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	var migrations []struct{ Statements []string }
	if err := json.Unmarshal([]byte(upstreamSQLiteSchema), &migrations); err != nil {
		t.Fatal(err)
	}
	execV180Legacy(t, db, prefix, `CREATE TABLE pi_schema_durable_schema (singleton INTEGER PRIMARY KEY CHECK(singleton=1), version INTEGER NOT NULL CHECK(version>=0)) STRICT`)
	execV180Legacy(t, db, prefix, `INSERT INTO pi_schema_durable_schema VALUES (1,?)`, version)
	for _, migration := range migrations[:version] {
		for _, statement := range migration.Statements {
			execV180Legacy(t, db, prefix, statement)
		}
	}
	return db
}

func execV180Legacy(t *testing.T, db *sql.DB, prefix, statement string, args ...any) {
	t.Helper()
	if _, err := db.Exec(strings.ReplaceAll(statement, "pi_schema_", prefix), args...); err != nil {
		t.Fatal(err)
	}
}

func v180LegacyTask(t *testing.T, db *sql.DB, prefix, encodedKind string) string {
	t.Helper()
	record := `{"id":2,"conversationId":1,"kind":` + encodedKind + `,"version":1,"input":null,"background":false,"abortRequested":false,"state":{"status":"pending","checkpoint":{"phase":"run"}}}`
	execV180Legacy(t, db, prefix, `INSERT INTO pi_schema_record_ids VALUES (1,'conversation'),(2,'task')`)
	execV180Legacy(t, db, prefix, `INSERT INTO pi_schema_conversations VALUES (1,NULL,NULL,'{"id":1}')`)
	execV180Legacy(t, db, prefix, `INSERT INTO pi_schema_tasks VALUES (2,1,?,'pending',0,0,?)`, encodedKind, record)
	execV180Legacy(t, db, prefix, `UPDATE pi_schema_durable_metadata SET next_id='3',next_seq=2`)
	return record
}

func TestV180SQLiteMigrationFreshReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db.sqlite")
	for i := 0; i < 2; i++ {
		store, err := OpenSQLite(path, SQLiteOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close(bg)
		var version, nextSeq, sync int
		var nextID string
		if err := store.db.QueryRowContext(bg, `SELECT version,next_id,next_seq FROM durable_schema,durable_metadata`).Scan(&version, &nextID, &nextSeq); err != nil || version != 3 || nextID != "2" || nextSeq != 1 {
			t.Errorf("open %d: version=%d next_id=%q next_seq=%d err=%v", i, version, nextID, nextSeq, err)
		}
		if err := store.db.QueryRowContext(bg, `PRAGMA synchronous`).Scan(&sync); err != nil || sync != 2 {
			t.Errorf("synchronous=%d err=%v", sync, err)
		}
		if err := store.Close(bg); err != nil {
			t.Fatal(err)
		}
	}
}

func TestV180SQLiteMigrationPlainIndexedText(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			prefix := "app_"
			if version == 1 {
				prefix = ""
			}
			path := filepath.Join(t.TempDir(), "db.sqlite")
			db := v180LegacySQLite(t, path, prefix, version)
			taskRecord := v180LegacyTask(t, db, prefix, `"pi.tool"`)
			execV180Legacy(t, db, prefix, `INSERT INTO pi_schema_record_ids VALUES (3,'submission'),(4,'submission'),(5,'document'),(6,'document')`)
			execV180Legacy(t, db, prefix, `INSERT INTO pi_schema_submissions VALUES
				(3,1,'"owner:1"','queued','{"id":3,"conversationId":1,"requestId":"owner:1","type":"input","status":"queued"}'),
				(4,1,NULL,'queued','{"id":4,"conversationId":1,"type":"input","status":"queued"}')`)
			execV180Legacy(t, db, prefix, `INSERT INTO pi_schema_documents VALUES
				(5,'"pi.live"',0,'""','session',0,1,NULL,'{"id":5,"kind":"pi.live","scope":{"kind":"session"},"createdAt":1}'),
				(6,'"pi.cache"',1,'"c12"','session',0,1,NULL,'{"id":6,"kind":"pi.cache","key":"c12","scope":{"kind":"session"},"createdAt":1}')`)
			execV180Legacy(t, db, prefix, `INSERT INTO pi_schema_document_revisions VALUES (5,1,'base',1,'{}'),(6,1,'base',1,'{}')`)
			execV180Legacy(t, db, prefix, `UPDATE pi_schema_durable_metadata SET next_id='7'`)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			for _, readOnly := range []bool{true, false} {
				store, err := OpenSQLite(path, SQLiteOptions{Prefix: prefix, ReadOnly: readOnly})
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close(bg)
				page, err := store.ScanTasks(bg, TaskQuery{Kind: "pi.tool"}, 10, nil)
				if err != nil || len(page.Items) != 1 || page.Items[0].ID != 2 || page.Items[0].State.Status != "pending" {
					t.Errorf("readOnly=%v tasks=%+v err=%v", readOnly, page, err)
				}
				if record, found, err := store.SubmissionByRequest(bg, 1, "owner:1"); err != nil || !found || record.ID != 3 || record.Status != "queued" {
					t.Errorf("readOnly=%v submission=%+v found=%v err=%v", readOnly, record, found, err)
				}
				for i, addr := range []DocumentAddress{{Scope: "session", Kind: "pi.live"}, {Scope: "session", Kind: "pi.cache", Key: "c12", Family: true}} {
					if doc, found, err := store.FindDocument(bg, addr, CurrentDocumentPoint()); err != nil || !found || doc.ID != ID(5+i) || doc.CreatedAt != 1 || doc.Key != addr.Key {
						t.Errorf("readOnly=%v document=%+v found=%v err=%v", readOnly, doc, found, err)
					}
				}
				var marker, nextSeq int
				var kind, record, nextID, singletonKind, singletonKey, memberKind, memberKey string
				var request, absent sql.NullString
				query := `SELECT version,next_id,next_seq,t.kind,t.record,
					(SELECT request_id FROM pi_schema_submissions WHERE id=3),
					(SELECT request_id FROM pi_schema_submissions WHERE id=4),s.kind,s.key_value,m.kind,m.key_value
					FROM pi_schema_durable_schema,pi_schema_durable_metadata,pi_schema_tasks t,pi_schema_documents s,pi_schema_documents m
					WHERE s.id=5 AND m.id=6`
				if err := store.db.QueryRowContext(bg, strings.ReplaceAll(query, "pi_schema_", prefix)).Scan(&marker, &nextID, &nextSeq, &kind, &record, &request, &absent, &singletonKind, &singletonKey, &memberKind, &memberKey); err != nil {
					t.Fatal(err)
				}
				if nextID != "7" || nextSeq != 2 || record != taskRecord || !request.Valid || absent.Valid {
					t.Errorf("readOnly=%v counters=%s/%d task=%s request=%+v absent=%+v", readOnly, nextID, nextSeq, record, request, absent)
				}
				got := []string{kind, request.String, singletonKind, singletonKey, memberKind, memberKey}
				want := []string{"pi.tool", "owner:1", "pi.live", "", "pi.cache", "c12"}
				wantMarker := 3
				if readOnly {
					wantMarker = version
					for i := range want {
						want[i] = fmt.Sprintf("%q", want[i])
					}
				}
				if marker != wantMarker || strings.Join(got, ":") != strings.Join(want, ":") {
					t.Errorf("readOnly=%v marker=%d want=%d indexed=%q want=%q", readOnly, marker, wantMarker, got, want)
				}
				if err := store.Close(bg); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestV180SQLiteMigrationIdentityRollback(t *testing.T) {
	for _, encoded := range []string{`"lone.\ud800"`, `"nul.\u0000"`, `"a\\ud800"`} {
		t.Run(encoded, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "db.sqlite")
			const prefix = "app_"
			db := v180LegacySQLite(t, path, prefix, 2)
			record := v180LegacyTask(t, db, prefix, encoded)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			store, err := OpenSQLite(path, SQLiteOptions{Prefix: prefix})
			if encoded == `"a\\ud800"` {
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close(bg)
				page, err := store.ScanTasks(bg, TaskQuery{Kind: `a\ud800`}, 10, nil)
				if err != nil || len(page.Items) != 1 || page.Items[0].Kind != `a\ud800` {
					t.Errorf("escaped-backslash task=%+v err=%v", page, err)
				}
				var kind string
				if err := store.db.QueryRowContext(bg, `SELECT kind FROM app_tasks`).Scan(&kind); err != nil || kind != `a\ud800` {
					t.Errorf("escaped-backslash index=%q err=%v", kind, err)
				}
				return
			}
			if store != nil {
				if err := store.Close(bg); err != nil {
					t.Fatal(err)
				}
			}
			if err == nil || !strings.Contains(err.Error(), "a lone surrogate or NUL") {
				t.Errorf("expected reserved identity refusal, got %v", err)
			}
			db = openV170RawSQLite(t, path)
			var version, check, nextSeq int
			var gotKind, gotRecord, nextID string
			if err := db.QueryRow(`SELECT version,kind,record,next_id,next_seq,
				(SELECT count(*) FROM sqlite_schema WHERE name='app_durable_schema_v3_check')
				FROM app_durable_schema,app_tasks,app_durable_metadata`).Scan(&version, &gotKind, &gotRecord, &nextID, &nextSeq, &check); err != nil || version != 2 || gotKind != encoded || gotRecord != record || nextID != "3" || nextSeq != 2 || check != 0 {
				t.Errorf("rollback version=%d kind=%q record=%s counters=%s/%d check=%d err=%v", version, gotKind, gotRecord, nextID, nextSeq, check, err)
			}
		})
	}
}

func TestV180SQLiteMigrationWritesPlainIndexedText(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "db.sqlite"), SQLiteOptions{Prefix: "app_"})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	const kind, request, key = "quoted.kind", `r\ud800`, `"pair.😀`
	familyKey := key
	doc := func(id ID) StorageWrite {
		return StorageWrite{Type: "document.create", Record: &DocumentCreate{ID: id, Kind: kind, Key: &familyKey, Scope: DocumentCreateScope{Kind: "session"}}, Content: &DocumentContent{Kind: "base", Version: 1, Value: JSON{}}}
	}
	writes := []StorageWrite{
		{Type: "conversation", Value: Conversation{ID: 1}},
		{Type: "task", Value: TaskRecord{ID: 2, Conversation: 1, Kind: kind, Version: 1, Input: &TaskValue{Present: true}, State: TaskState{Status: "pending", Checkpoint: JSON{"phase": "run"}}}},
		{Type: "submission", Value: SubmissionRecord{ID: 3, Conversation: 1, RequestID: request, Type: "input", Status: "queued"}},
		doc(4),
	}
	if result, err := store.Commit(bg, [][]StorageWrite{writes}, nil); err != nil || result.Stored != 1 || result.Refused != nil {
		t.Fatalf("commit=%+v refusal=%v err=%v", result, result.Refused.AsError(), err)
	}
	var taskKind, requestID, docKind, docKey string
	if err := store.db.QueryRowContext(bg, `SELECT t.kind,s.request_id,d.kind,d.key_value FROM app_tasks t,app_submissions s,app_documents d`).Scan(&taskKind, &requestID, &docKind, &docKey); err != nil || taskKind != kind || requestID != request || docKind != kind || docKey != key {
		t.Errorf("plain indexes: task=%q request=%q doc=%q key=%q err=%v", taskKind, requestID, docKind, docKey, err)
	}
	if result, err := store.Commit(bg, [][]StorageWrite{{doc(5)}}, nil); err != nil || result.Stored != 0 || result.Refused == nil {
		t.Fatalf("duplicate address: commit=%+v err=%v", result, err)
	}
}
