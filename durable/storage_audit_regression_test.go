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
	path := filepath.Join(t.TempDir(), "prior.sqlite")
	store, err := OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seedRootConversation(t, store)
	id := mint(t, store)
	legacy := Task{
		ID: id, Conversation: 1, Kind: "legacy.task", Status: "pending", Checkpoint: JSON{},
		Execution: &TaskExecution{Tag: nativeTaskTag, Native: &NativeTaskExecution{
			Version: 1, State: TaskState{Status: "pending", Checkpoint: JSON{}},
		}},
	}
	if _, err := store.Apply(bg, Batch{Writes: []Write{{Op: "put-task", Task: &legacy}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(bg); err != nil {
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
	if got := state.Tasks[id]; got.Execution == nil || got.Execution.Native == nil || got.Execution.Native.Input != nil {
		t.Fatalf("prior absent input was invented: %+v", got)
	}
	if _, found, err := reopened.Task(bg, id); err == nil || !found {
		t.Fatalf("canonical projection admitted prior absent input: found=%v err=%v", found, err)
	}
	var mirrored []byte
	if err := reopened.db.QueryRowContext(bg, `SELECT record FROM "tasks" WHERE id=?`, id).Scan(&mirrored); err != nil {
		t.Fatal(err)
	}
	var wire JSON
	if err := decodeStrict(mirrored, reopened.limits, reopened.limits.MaxRecordBytes, &wire); err != nil {
		t.Fatal(err)
	}
	if _, present := wire["input"]; present {
		t.Fatal("legacy projection invented input")
	}

	nullish := legacy
	nullish.ID = mint(t, reopened)
	native := *legacy.Execution.Native
	native.Input = &TaskValue{Value: nil}
	nullish.Execution = &TaskExecution{Tag: nativeTaskTag, Native: &native}
	if _, err := reopened.Apply(bg, Batch{Writes: []Write{{Op: "put-task", Task: &nullish}}}); err == nil {
		t.Fatal("explicit non-present input accepted")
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

func TestStorageDecoratorOwnsPositivePointReads(t *testing.T) {
	base, err := OpenSQLite(filepath.Join(t.TempDir(), "points.sqlite"), SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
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
		t.Run(read, func(t *testing.T) {
			base, err := OpenSQLite(filepath.Join(t.TempDir(), "point-error.sqlite"), SQLiteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			cause := errors.New("authoritative point error")
			store := &authoritativePointStorage{SQLiteStorage: base, cause: cause}
			session, err := OpenSession(store)
			if err != nil {
				_ = base.Close(bg)
				t.Fatal(err)
			}
			defer session.Close(bg)
			switch read {
			case "conversation":
				_, _, err = session.Conversation(bg, 2)
			case "task":
				_, _, err = session.Task(bg, 3)
			case "submission":
				_, _, err = session.Submission(bg, 4)
			case "submission-request":
				_, _, err = session.SubmissionByRequest(bg, 2, "request")
			}
			if err != cause {
				t.Fatalf("read error changed: %v", err)
			}
		})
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
		t.Fatalf("delegate backing close bypassed owner: %v", err)
	}
	if err := session.Close(bg); err != nil {
		t.Fatal(err)
	}
}

func TestStorageLegacyCompatibilityReopenKeepsMirror(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old-compat.sqlite")
	store, err := OpenSQLite(path, SQLiteOptions{})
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
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "insert-fault.sqlite"), SQLiteOptions{})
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
