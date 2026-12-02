package durable

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStoragePriorNativeTaskWithoutInputReopens(t *testing.T) {
	const rootFrame = `{"seq":1,"writes":[{"op":"create-conversation","conversation":{"id":1}}]}`
	const taskFrame = `{"seq":2,"writes":[{"op":"put-task","task":{"id":2,"conversation":1,"kind":"legacy.task","status":"pending","checkpoint":{},"execution":{"tag":"native-task-v1","native":{"version":1,"input":null,"background":false,"abortRequested":false,"state":{"status":"pending","checkpoint":{}}}}}}]}`
	for _, fixture := range []string{"frame", "checkpoint"} {
		t.Run(fixture, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fixture+".sqlite")
			store, err := openFrameSQLiteFixture(t, path, SQLiteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(bg); err != nil {
				t.Fatal(err)
			}
			raw := openV170RawSQLite(t, path)
			if fixture == "frame" {
				if _, err := raw.Exec(`INSERT INTO frames(ordinal,kind,highwater,payload) VALUES(2,2,1,?),(3,2,2,?)`, []byte(rootFrame), []byte(taskFrame)); err != nil {
					t.Fatal(err)
				}
			} else {
				checkpoint := `{"seq":2,"highWater":2,"ordinal":3,"conversations":[{"id":1}],"tasks":[{"id":2,"conversation":1,"kind":"legacy.task","status":"pending","checkpoint":{},"execution":{"tag":"native-task-v1","native":{"version":1,"input":null,"background":false,"abortRequested":false,"state":{"status":"pending","checkpoint":{}}}}}]}`
				if _, err := raw.Exec(`INSERT INTO checkpoint(id,value) VALUES(1,?)`, []byte(checkpoint)); err != nil {
					t.Fatal(err)
				}
			}
			if err := raw.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenSQLite(path, SQLiteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close(bg)
			state, err := reopened.Snapshot(bg)
			if err != nil {
				t.Fatal(err)
			}
			if got := state.Tasks[2]; got.Execution == nil || got.Execution.Native == nil || got.Execution.Native.Input != nil {
				t.Fatalf("prior absent input was invented: %+v", got)
			}
			if _, found, err := reopened.Task(bg, 2); err == nil || !found {
				t.Fatalf("canonical projection admitted prior absent input: found=%v err=%v", found, err)
			}
		})
	}

	public := TaskRecord{ID: 2, Conversation: 1, Kind: "null.input", Version: 1, Input: &TaskValue{Present: true, Value: nil}, State: TaskState{Status: "pending", Checkpoint: JSON{}}}
	wire, err := public.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip TaskRecord
	if err := roundtrip.UnmarshalJSON(wire); err != nil || roundtrip.Input == nil || !roundtrip.Input.Present || roundtrip.Input.Value != nil {
		t.Fatal(roundtrip, err)
	}
}

type authoritativePointStorage struct {
	*SQLiteStorage
	cause        error
	conversation Conversation
	task         TaskRecord
	submission   SubmissionRecord
}

func (s *authoritativePointStorage) Conversation(context.Context, ID) (Conversation, bool, error) {
	if s.cause != nil {
		return Conversation{}, false, s.cause
	}
	return s.conversation, true, nil
}
func (s *authoritativePointStorage) Task(context.Context, ID) (TaskRecord, bool, error) {
	if s.cause != nil {
		return TaskRecord{}, false, s.cause
	}
	return s.task, true, nil
}
func (s *authoritativePointStorage) Submission(context.Context, ID) (SubmissionRecord, bool, error) {
	if s.cause != nil {
		return SubmissionRecord{}, false, s.cause
	}
	return s.submission, true, nil
}
func (s *authoritativePointStorage) SubmissionByRequest(context.Context, ID, string) (SubmissionRecord, bool, error) {
	if s.cause != nil {
		return SubmissionRecord{}, false, s.cause
	}
	return s.submission, true, nil
}

func seedAuthoritativePointRows(t *testing.T, base *SQLiteStorage) {
	t.Helper()
	result, err := base.Commit(bg, [][]StorageWrite{{
		{Type: "conversation", Value: Conversation{ID: 2}},
		{Type: "task", Value: TaskRecord{ID: 3, Conversation: 2, Kind: "base.task", Version: 1, Input: &TaskValue{Present: true, Value: JSON{"source": "base"}}, State: TaskState{Status: "pending", Checkpoint: JSON{}}}},
		{Type: "submission", Value: SubmissionRecord{ID: 4, Conversation: 2, RequestID: "wrapper", RequestIDPresent: true, Type: "input", Status: "queued"}},
	}}, nil)
	if err != nil || result.Stored != 1 || result.Refused != nil {
		t.Fatal(result, err)
	}
}

func TestStorageDecoratorOwnsPositivePointReads(t *testing.T) {
	base, err := OpenSQLite(filepath.Join(t.TempDir(), "points.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seedAuthoritativePointRows(t, base)
	store := &authoritativePointStorage{
		SQLiteStorage: base,
		conversation:  Conversation{ID: 2},
		task: TaskRecord{ID: 3, Conversation: 2, Kind: "external", Version: 1,
			Input: &TaskValue{Present: true, Value: JSON{"source": "wrapper"}},
			State: TaskState{Status: "pending", Checkpoint: JSON{}}},
		submission: SubmissionRecord{ID: 4, Conversation: 2, Type: "input", Status: "queued"},
	}
	session, err := OpenSession(store)
	if err != nil {
		_ = base.Close(bg)
		t.Fatal(err)
	}
	defer session.Close(bg)
	if got, found, err := session.Conversation(bg, 2); err != nil || !found || got.ID != 2 {
		t.Fatal(got, found, err)
	}
	if got, found, err := session.Task(bg, 3); err != nil || !found || got.Kind != "external" {
		t.Fatal(got, found, err)
	}
	if got, found, err := session.Submission(bg, 4); err != nil || !found || got.ID != 4 {
		t.Fatal(got, found, err)
	}
	if got, found, err := session.SubmissionByRequest(bg, 2, "wrapper"); err != nil || !found || got.ID != 4 {
		t.Fatal(got, found, err)
	}
	_, err = session.Commit(bg, func(tx *Tx) (any, error) {
		if got, found, err := tx.Conversation(2); err != nil || !found || got.ID != 2 {
			if err != nil {
				return nil, err
			}
			return nil, errors.New("transaction conversation bypassed wrapper")
		}
		if got, found, err := tx.Task(3); err != nil || !found || got.Kind != "external" {
			if err != nil {
				return nil, err
			}
			return nil, errors.New("transaction task bypassed wrapper")
		}
		if got, found, err := tx.Submission(4); err != nil || !found || got.ID != 4 {
			if err != nil {
				return nil, err
			}
			return nil, errors.New("transaction submission bypassed wrapper")
		}
		if got, found, err := tx.SubmissionByRequest(2, "wrapper"); err != nil || !found || got.ID != 4 {
			if err != nil {
				return nil, err
			}
			return nil, errors.New("transaction submission request bypassed wrapper")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStorageDecoratorPointReadErrorIdentity(t *testing.T) {
	for _, read := range []string{"conversation", "task", "submission", "submission-request"} {
		for _, transaction := range []bool{false, true} {
			name := "Session"
			if transaction {
				name = "Tx"
			}
			t.Run(read+"/"+name, func(t *testing.T) {
				base, err := OpenSQLite(filepath.Join(t.TempDir(), "point-error.sqlite"), SQLiteOptions{})
				if err != nil {
					t.Fatal(err)
				}
				seedAuthoritativePointRows(t, base)
				cause := errors.New("authoritative point error")
				store := &authoritativePointStorage{SQLiteStorage: base, cause: cause}
				session, err := OpenSession(store)
				if err != nil {
					_ = base.Close(bg)
					t.Fatal(err)
				}
				defer session.Close(bg)
				readTx := func(tx *Tx) error {
					switch read {
					case "conversation":
						_, _, err = tx.Conversation(2)
					case "task":
						_, _, err = tx.Task(3)
					case "submission":
						_, _, err = tx.Submission(4)
					case "submission-request":
						_, _, err = tx.SubmissionByRequest(2, "wrapper")
					}
					return err
				}
				if transaction {
					_, err = session.Commit(bg, func(tx *Tx) (any, error) { return nil, readTx(tx) })
				} else {
					switch read {
					case "conversation":
						_, _, err = session.Conversation(bg, 2)
					case "task":
						_, _, err = session.Task(bg, 3)
					case "submission":
						_, _, err = session.Submission(bg, 4)
					case "submission-request":
						_, _, err = session.SubmissionByRequest(bg, 2, "wrapper")
					}
				}
				if err != cause {
					t.Fatalf("read error changed: %v", err)
				}
			})
		}
	}
}

func TestStorageDecoratorClaimsNativeBacking(t *testing.T) {
	base, err := OpenSQLite(filepath.Join(t.TempDir(), "owner.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	first := &sourceConcreteStorageDecorator{SQLiteStorage: base}
	second := &sourceConcreteStorageDecorator{SQLiteStorage: base}
	session, err := OpenSession(first)
	if err != nil {
		_ = base.Close(bg)
		t.Fatal(err)
	}
	if other, err := OpenSession(second); !errors.Is(err, ErrOwned) || other != nil {
		t.Fatalf("second delegated owner: %+v %v", other, err)
	}
	if err := base.Close(bg); !errors.Is(err, ErrOwned) {
		t.Fatalf("active delegate allowed backing Close: %v", err)
	}
	if err := session.Close(bg); err != nil {
		t.Fatal(err)
	}
}

type blockedCloseStorage struct {
	*SQLiteStorage
	entered chan struct{}
	release chan struct{}
}

func (s *blockedCloseStorage) Close(ctx context.Context) error {
	close(s.entered)
	select {
	case <-s.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.SQLiteStorage.Close(ctx)
}

func TestStorageDecoratorReservationCoversBlockedClose(t *testing.T) {
	base, err := OpenSQLite(filepath.Join(t.TempDir(), "close-owner.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	store := &blockedCloseStorage{SQLiteStorage: base, entered: make(chan struct{}), release: make(chan struct{})}
	first, err := OpenSession(store)
	if err != nil {
		_ = base.Close(bg)
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- first.Close(bg) }()
	select {
	case <-store.entered:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if second, err := OpenSession(&sourceConcreteStorageDecorator{SQLiteStorage: base}); !errors.Is(err, ErrOwned) || second != nil {
		t.Fatalf("second opener crossed blocked Close: %+v %v", second, err)
	}
	close(store.release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
}

func TestStorageGenuineUpstreamSchemaClassification(t *testing.T) {
	path := copySQLiteV152Fixture(t, "viewer.sqlite")
	for _, readOnly := range []bool{true, false} {
		store, err := OpenSQLite(path, SQLiteOptions{ReadOnly: readOnly})
		if err != nil {
			t.Fatal(err)
		}
		if !store.upstreamSchema || store.nativeCompatibility {
			t.Fatalf("readonly=%v misclassified upstream schema", readOnly)
		}
		var native int
		if err := store.db.QueryRowContext(bg, `SELECT count(*) FROM sqlite_schema WHERE name IN ('config','frames','checkpoint')`).Scan(&native); err != nil || native != 0 {
			t.Fatalf("upstream gained native tables: %d %v", native, err)
		}
		if err := store.Close(bg); err != nil {
			t.Fatal(err)
		}
	}
}

func openLegacyDualSQLiteFixture(t testing.TB, path string, options SQLiteOptions) (*SQLiteStorage, error) {
	t.Helper()
	store, err := openFrameSQLiteFixture(t, path, options)
	if err != nil {
		return nil, err
	}
	if err := store.migrateUpstreamSQLite(); err != nil {
		_ = store.Close(bg)
		return nil, err
	}
	store.nativeCompatibility = true
	return store, nil
}

func assertCompatibleMirrorDocument(t *testing.T, store *SQLiteStorage, id ID) {
	t.Helper()
	var claims, documents, revisions int
	if err := store.db.QueryRowContext(bg, `SELECT (SELECT count(*) FROM "record_ids" WHERE id=?), (SELECT count(*) FROM "documents" WHERE id=?), (SELECT count(*) FROM "document_revisions" WHERE document_id=?)`, id, id, id).Scan(&claims, &documents, &revisions); err != nil || claims != 1 || documents != 1 || revisions == 0 {
		t.Fatalf("mirror counts=%d,%d,%d err=%v", claims, documents, revisions, err)
	}
}

func TestStorageIncompleteLegacyMirrorRepairsFromNativeState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "incomplete-mirror.sqlite")
	store, err := openLegacyDualSQLiteFixture(t, path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := store.Commit(bg, [][]StorageWrite{{
		{Type: "conversation", Value: Conversation{ID: 1}},
		v152SessionDocument(2, "counter", nil, JSON{"n": 0}),
	}}, nil); err != nil || result.Stored != 1 || result.Refused != nil {
		t.Fatal(result, err)
	}
	for _, statement := range []string{
		`DELETE FROM "document_revisions" WHERE document_id=2`,
		`DELETE FROM "documents" WHERE id=2`,
		`DELETE FROM "record_ids" WHERE id=2`,
		`DROP TABLE "durable_schema"`,
	} {
		if err := store.exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(bg); err != nil {
		t.Fatal(err)
	}
	store, err = OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	if doc, found, err := store.DocumentAt(bg, 2, CurrentDocumentPoint()); err != nil || !found || !equalJSONValue(doc.Value, JSON{"n": 0}) {
		t.Fatal(doc, found, err)
	}
	assertCompatibleMirrorDocument(t, store, 2)
	result, err := store.Commit(bg, [][]StorageWrite{{{Type: "document.change", ID: 2, Content: &DocumentContent{Kind: "delta", Version: 1, Ops: []Operation{{"s", []any{"n"}, 1}}}}}}, nil)
	if err != nil || result.Stored != 1 || result.Refused != nil {
		t.Fatal(result, err)
	}
	if doc, found, err := store.DocumentAt(bg, 2, CurrentDocumentPoint()); err != nil || !found || !equalJSONValue(doc.Value, JSON{"n": 1}) {
		t.Fatal(doc, found, err)
	}
	assertCompatibleMirrorDocument(t, store, 2)
}

func TestStorageLegacyRepairSkipsUnrepresentableSubmission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unrepresentable-submission.sqlite")
	store, err := openLegacyDualSQLiteFixture(t, path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := store.Commit(bg, [][]StorageWrite{{{Type: "conversation", Value: Conversation{ID: 1}}}}, nil); err != nil || result.Stored != 1 || result.Refused != nil {
		t.Fatal(result, err)
	}
	frame, err := encodeBounded(commitRecord{Seq: 2, Writes: []Write{{Op: "put-submission", Submission: &Submission{ID: 2, Conversation: 1, Type: "write", Status: "done", Value: JSON{"result": true}}}}}, store.limits, store.limits.MaxFramePayloadBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.exec("INSERT INTO frames(ordinal,kind,highwater,payload) VALUES(?,?,?,?)", store.ordinal+1, 2, 2, frame); err != nil {
		t.Fatal(err)
	}
	if err := store.exec(`DROP TABLE "durable_schema"`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(bg); err != nil {
		t.Fatal(err)
	}

	store, err = OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	state, err := store.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	if got := state.Submissions[2]; got.ID != 2 || got.Type != "write" || got.Status != "done" || !equalJSONValue(got.Value, JSON{"result": true}) {
		t.Fatal(got)
	}
	var mirrored int
	if err := store.db.QueryRowContext(bg, `SELECT count(*) FROM "submissions" WHERE id=2`).Scan(&mirrored); err != nil || mirrored != 0 {
		t.Fatalf("incompatible legacy submission mirrored=%d err=%v", mirrored, err)
	}
	result, err := store.Commit(bg, [][]StorageWrite{{{Type: "entry", Value: Entry{ID: 3, Conversation: 1, Kind: "note"}}}}, nil)
	if err != nil || result.Stored != 1 || result.Refused != nil {
		t.Fatal(result, err)
	}
}

func TestStorageLegacyCompatibilityReopenKeepsMirror(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old-compat.sqlite")
	store, err := openLegacyDualSQLiteFixture(t, path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.exec("DROP TABLE " + store.upstreamTable("durable_schema")); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(bg); err != nil {
		t.Fatal(err)
	}
	store, err = OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	result, err := store.Commit(bg, [][]StorageWrite{{{Type: "conversation", Value: Conversation{ID: 1}}}}, nil)
	if err != nil || result.Stored != 1 || result.Refused != nil {
		t.Fatal(result, err)
	}
	var count int
	if err := store.db.QueryRowContext(bg, `SELECT count(*) FROM "conversations" WHERE id=1`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}

	frameOnly, err := openFrameSQLiteFixture(t, filepath.Join(t.TempDir(), "frame-only.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer frameOnly.Close(bg)
	var metadata int
	if err := frameOnly.db.QueryRowContext(bg, `SELECT count(*) FROM sqlite_schema WHERE name='durable_metadata'`).Scan(&metadata); err != nil || metadata != 0 {
		t.Fatal(metadata, err)
	}
}

type settlementRollbackFault struct {
	sqliteConnection
	projection bool
	insert     bool
	cause      error
	rollback   error
	commits    int
}

func (f *settlementRollbackFault) ExecContext(ctx context.Context, text string, args ...any) (sql.Result, error) {
	if f.insert && strings.HasPrefix(text, sqliteFrameInsert) {
		return nil, f.cause
	}
	if f.projection && strings.HasPrefix(text, `INSERT INTO "entries"`) {
		return nil, f.cause
	}
	if text == "COMMIT" {
		f.commits++
	}
	if text == "ROLLBACK" {
		return nil, f.rollback
	}
	return f.sqliteConnection.ExecContext(ctx, text, args...)
}

func TestStorageNativeRollbackFailureCannotCommit(t *testing.T) {
	for _, scenario := range []string{"insert", "projection"} {
		t.Run(scenario, func(t *testing.T) {
			store, err := openLegacyDualSQLiteFixture(t, filepath.Join(t.TempDir(), "rollback-fault.sqlite"), SQLiteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			fault := &settlementRollbackFault{sqliteConnection: store.db, cause: errors.New("settlement fault"), rollback: errors.New("rollback fault")}
			fault.insert = scenario == "insert"
			fault.projection = scenario == "projection"
			store.db = fault
			var receipts int
			result, err := store.Commit(bg, [][]StorageWrite{{
				{Type: "conversation", Value: Conversation{ID: 1}},
				{Type: "entry", Value: Entry{ID: 2, Conversation: 1, Kind: "note"}},
			}, {
				{Type: "conversation", Value: Conversation{ID: 1}},
			}}, func(int, uint64) { receipts++ })
			if err == nil || !errors.Is(err, ErrPoisoned) || result.Stored != 0 || result.Refused != nil || receipts != 0 || fault.commits != 0 || store.upstreamPublicTx {
				t.Fatalf("result=%+v receipts=%d commits=%d tx=%v err=%v", result, receipts, fault.commits, store.upstreamPublicTx, err)
			}
			_ = store.Close(bg)
		})
	}
}

type copyRollbackFault struct {
	sqliteConnection
	cause   error
	commits int
}

func (f *copyRollbackFault) QueryContext(ctx context.Context, text string, args ...any) (*sql.Rows, error) {
	if strings.Contains(text, `FROM "documents" WHERE id = ?`) {
		return nil, f.cause
	}
	return f.sqliteConnection.QueryContext(ctx, text, args...)
}
func (f *copyRollbackFault) ExecContext(ctx context.Context, text string, args ...any) (sql.Result, error) {
	if text == "ROLLBACK" {
		return nil, errors.New("copy rollback fault")
	}
	if text == "COMMIT" {
		f.commits++
	}
	return f.sqliteConnection.ExecContext(ctx, text, args...)
}

func TestStorageRefusedCopyRollbackFailureCannotCommit(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "copy-rollback.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seedRootConversation(t, store)
	raw := store.db
	fault := &copyRollbackFault{sqliteConnection: raw, cause: errors.New("copy lookup fault")}
	store.db = fault
	entry, source, target := mint(t, store), ID(800), mint(t, store)
	fault.commits = 0
	copy := StorageWrite{Type: "document.copy", Record: &DocumentCreate{ID: target, Kind: "copy", Scope: DocumentCreateScope{Kind: "conversation", ConversationID: 1}, History: "rewindable", Fork: "asOf"}, Source: &DocumentCopySource{ID: source, At: CurrentDocumentPoint()}}
	var receipts int
	result, err := store.Commit(bg, [][]StorageWrite{{{Type: "entry", Value: Entry{ID: entry, Conversation: 1, Kind: "note"}}}, {copy}}, func(int, uint64) { receipts++ })
	if err == nil || !errors.Is(err, ErrPoisoned) || result.Stored != 0 || result.Refused != nil || receipts != 0 || fault.commits != 0 || store.upstreamPublicTx {
		t.Fatalf("result=%+v receipts=%d commits=%d tx=%v err=%v", result, receipts, fault.commits, store.upstreamPublicTx, err)
	}
	_ = store.Close(bg)
}

type nativeFrameInsertFault struct {
	sqliteConnection
	cause error
}

func (f *nativeFrameInsertFault) ExecContext(ctx context.Context, text string, args ...any) (sql.Result, error) {
	if strings.HasPrefix(text, sqliteFrameInsert) {
		return nil, f.cause
	}
	return f.sqliteConnection.ExecContext(ctx, text, args...)
}

func TestStorageNativeInsertFaultRollsBackAndRetries(t *testing.T) {
	store, err := openLegacyDualSQLiteFixture(t, filepath.Join(t.TempDir(), "insert-fault.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	raw := store.db
	cause := errors.New("frame insert fault")
	store.db = &nativeFrameInsertFault{sqliteConnection: raw, cause: cause}
	batches := [][]StorageWrite{{{Type: "conversation", Value: Conversation{ID: 1}}}}
	if got, err := store.Commit(bg, batches, nil); err == nil || got.Stored != 0 || got.Refused != nil {
		t.Fatal(got, err)
	}
	store.db = raw
	if got, err := store.Commit(bg, batches, nil); err != nil || got.Stored != 1 || got.Refused != nil {
		t.Fatal(got, err)
	}
}

func TestStorageSessionCommitsCheckSideTableDeltaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session-delta-basis.sqlite")
	store, err := OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Commit(bg, [][]StorageWrite{{{Type: "conversation", Value: Conversation{ID: 1}}, v152SessionDocument(2, "counter", nil, JSON{"n": 0})}}, nil); err != nil || got.Stored != 1 || got.Refused != nil {
		t.Fatal(got, err)
	}
	session, err := OpenSession(store)
	if err != nil {
		_ = store.Close(bg)
		t.Fatal(err)
	}
	if err := store.exec(`UPDATE "document_revisions" SET version=2 WHERE document_id=2`); err != nil {
		t.Fatal(err)
	}
	_, err = session.Commit(bg, func(tx *Tx) (any, error) {
		return nil, tx.stage(Write{Op: "delta-document", Delta: &DocumentDelta{ID: 2, Version: 1, Ops: []Operation{{"s", []any{"n"}, 1}}}})
	})
	if err == nil {
		t.Fatal("Session stale projection delta accepted")
	}
	_ = session.Close(bg)
	raw := openV170RawSQLite(t, path)
	if _, repairErr := raw.Exec(`UPDATE "document_revisions" SET version=1 WHERE document_id=2`); repairErr != nil {
		t.Fatal(repairErr)
	}
	if repairErr := raw.Close(); repairErr != nil {
		t.Fatal(repairErr)
	}
	reopened, err := OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(bg)
	state, err := reopened.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	if state.Seq != 1 || state.Documents[2].Version != 1 || !equalJSONValue(state.Documents[2].Value, JSON{"n": 0}) {
		t.Fatal(state)
	}
}

func TestStorageRawCommitsCheckSideTableDeltaVersion(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "delta-basis.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	if got, err := store.Commit(bg, [][]StorageWrite{{{Type: "conversation", Value: Conversation{ID: 1}}, v152SessionDocument(2, "counter", nil, JSON{"n": 0})}}, nil); err != nil || got.Stored != 1 || got.Refused != nil {
		t.Fatal(got, err)
	}
	if err := store.exec(`UPDATE "document_revisions" SET version=2 WHERE document_id=2`); err != nil {
		t.Fatal(err)
	}
	before, err := store.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Apply(bg, Batch{Writes: []Write{{Op: "delta-document", Delta: &DocumentDelta{ID: 2, Version: 1, Ops: []Operation{{"s", []any{"n"}, 1}}}}}})
	if err == nil {
		t.Fatal("stale projection delta accepted")
	}
	after, err := store.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.Documents, after.Documents) || after.Seq != before.Seq {
		t.Fatal("failed delta changed native state")
	}
}

func TestStoragePrivateEntryConversationTiming(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "entry-conversation.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	if _, err := store.Apply(bg, Batch{Writes: []Write{{Op: "append-entry", Entry: &Entry{ID: 2, Conversation: 1, Kind: "note", Value: JSON{}}}}}); err == nil {
		t.Fatal("entry without conversation accepted by private Apply")
	}
	if _, err := store.Apply(bg, Batch{Writes: []Write{
		{Op: "create-conversation", Conversation: &Conversation{ID: 1}},
		{Op: "append-entry", Entry: &Entry{ID: 2, Conversation: 1, Kind: "note", Value: JSON{}}},
	}}); err != nil {
		t.Fatal(err)
	}
	if got, found, err := store.Entry(bg, 2); err != nil || !found || got.Entry.Conversation != 1 {
		t.Fatal(got, found, err)
	}
	// The original public storage command union deliberately does not require
	// the referenced conversation record; only the private Session/Apply layer
	// enforces chronological conversation presence.
	if got, err := store.Commit(bg, [][]StorageWrite{{{Type: "entry", Value: Entry{ID: 3, Conversation: 7, Kind: "note"}}}}, nil); err != nil || got.Stored != 1 || got.Refused != nil {
		t.Fatal(got, err)
	}
}
