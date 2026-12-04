package durable

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Port the request-ID part of the two identity cases in pi v1.8.0
// session-tables.test.ts. Go represents lone surrogate strings as ill-formed
// UTF-8 bytes at this boundary, and an explicit empty ID with RequestIDPresent.
type v180IdentityCountingStorage struct {
	Storage
	reads, commits atomic.Int64
}

func (s *v180IdentityCountingStorage) SubmissionByRequest(ctx context.Context, owner ID, request string) (SubmissionRecord, bool, error) {
	s.reads.Add(1)
	return s.Storage.SubmissionByRequest(ctx, owner, request)
}

func (s *v180IdentityCountingStorage) Commit(ctx context.Context, batches [][]StorageWrite, receive func(int, uint64)) (CommitResult, error) {
	s.commits.Add(1)
	return s.Storage.Commit(ctx, batches, receive)
}

func TestV180SessionRequestIdentityRefusals(t *testing.T) {
	for _, tc := range []struct{ name, request string }{
		{"empty", ""}, {"lone-low-surrogate", "lone.\xed\xb0\x80"}, {"nul", "nul.\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := newTestSQLite(t)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close(bg)
			seedRootConversation(t, store)
			observed := &v180IdentityCountingStorage{Storage: store}
			session, err := OpenSession(observed)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close(bg)

			reads := observed.reads.Load()
			err = session.ReadOnLine(bg, func(line *ReadLine) error {
				_, _, err := line.SubmissionByRequest(1, tc.request)
				return err
			})
			var invalid *StorageRequestError
			if !errors.As(err, &invalid) || !strings.Contains(invalid.Reason, "Request ID") {
				t.Errorf("invalid line read=%v, want Request ID StorageRequestError", err)
			}
			if got := observed.reads.Load(); got != reads {
				t.Errorf("invalid line read reached storage %d times", got-reads)
			}

			baseline := observed.commits.Load()
			_, err = session.Commit(bg, func(tx *Tx) (any, error) {
				return tx.CreateSubmission(SubmissionCreate{Conversation: 1, Type: "input", Status: "queued", RequestID: tc.request, RequestIDPresent: true})
			})
			if err == nil || !strings.Contains(err.Error(), "Request ID") {
				t.Errorf("submission creation=%v, want Request ID refusal", err)
			}
			_, err = session.Commit(bg, func(tx *Tx) (any, error) {
				_, _, err := tx.SubmissionByRequest(1, tc.request)
				return nil, err
			})
			if err == nil || !strings.Contains(err.Error(), "Request ID") {
				t.Errorf("transaction lookup=%v, want Request ID refusal", err)
			}
			if got := observed.commits.Load(); got != baseline {
				t.Errorf("invalid identities changed commit count from %d to %d", baseline, got)
			}

			_, err = session.Commit(bg, func(tx *Tx) (any, error) {
				_, found, err := tx.SubmissionByRequest(1, "known")
				if found {
					t.Error("known request unexpectedly found")
				}
				return nil, err
			})
			if err != nil {
				t.Fatalf("session could not read valid request after refusal: %v", err)
			}
		})
	}
}

func (s *v180IdentityCountingStorage) ScanTasks(ctx context.Context, q TaskQuery, limit int, cursor Cursor) (Page[TaskRecord], error) {
	s.reads.Add(1)
	return s.Storage.ScanTasks(ctx, q, limit, cursor)
}

func (s *v180IdentityCountingStorage) FindDocument(ctx context.Context, a DocumentAddress, at DocumentPoint) (Document, bool, error) {
	s.reads.Add(1)
	return s.Storage.FindDocument(ctx, a, at)
}

func (s *v180IdentityCountingStorage) ScanDocuments(ctx context.Context, q DocumentQuery, limit int, cursor Cursor) (Page[Document], error) {
	s.reads.Add(1)
	return s.Storage.ScanDocuments(ctx, q, limit, cursor)
}

func TestV180SessionDocumentAndTaskIdentities(t *testing.T) {
	store, err := newTestSQLite(t)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	seedRootConversation(t, store)
	observed := &v180IdentityCountingStorage{Storage: store}
	session, err := OpenSession(observed)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(bg)

	taskOptions := taskDefinition(t, "test.task", func(context.Context, TaskRecord, *TaskRuntime) error { return nil }).options
	docOptions := DefinitionOptions{
		Kind: "test.cache", Version: 1, Scope: "session", Family: true,
		Initial:        func(JSON) (JSON, error) { return JSON{"ok": true}, nil },
		CheckpointWhen: func(JSON, []Operation, CheckpointInfo) (bool, error) { return false, nil },
	}
	for _, name := range []string{"lone.\xed\xa0\x80", "nul.\x00"} {
		task, doc := taskOptions, docOptions
		task.Kind, doc.Kind = name, name
		if _, err := DefineTask(task); err == nil || !strings.Contains(err.Error(), "Task kind") {
			t.Errorf("task kind %q: %v", name, err)
		}
		if _, err := DefineDocument(doc); err == nil || !strings.Contains(err.Error(), "Document kind") {
			t.Errorf("document kind %q: %v", name, err)
		}
	}
	cache := mustDefinition(t, docOptions)
	create := func(def *DocumentDefinition, key string) error {
		_, err := session.Commit(bg, func(tx *Tx) (any, error) {
			_, err := tx.AcquireDocument(def, 0, &key, nil)
			return nil, err
		})
		return err
	}
	commits := observed.commits.Load()
	for _, key := range []string{"", "nul.\x00"} {
		if err := create(cache, key); err == nil || !strings.Contains(err.Error(), "Document key") {
			t.Errorf("creation key %q: %v", key, err)
		}
	}
	if got := observed.commits.Load(); got != commits {
		t.Errorf("invalid keys changed commits from %d to %d", commits, got)
	}

	reads := observed.reads.Load()
	refused := func(err error, what string) {
		t.Helper()
		var invalid *StorageRequestError
		if !errors.As(err, &invalid) || !strings.Contains(invalid.Reason, what) {
			t.Errorf("got %v, want %s StorageRequestError", err, what)
		}
	}
	_, err = session.ScanTasks(bg, TaskQuery{Kind: "nul.\x00"}, 10, nil)
	refused(err, "Task kind")
	// Go exposes typed definition reads publicly and uses guarded storage for
	// the raw FindDocument and ScanDocuments calls on the Session line.
	err = session.ReadOnLine(bg, func(*ReadLine) error {
		_, _, err := session.guardedStorage().FindDocument(bg, DocumentAddress{Scope: "session", Kind: "k", Family: true}, CurrentDocumentPoint())
		return err
	})
	refused(err, "Document key")
	err = session.ReadOnLine(bg, func(*ReadLine) error {
		_, err := session.guardedStorage().ScanDocuments(bg, DocumentQuery{Scope: "session", At: CurrentDocumentPoint(), Kind: "lone.\xed\xa0\x80"}, 10, nil)
		return err
	})
	refused(err, "Document kind")
	emptyKey := ""
	_, _, err = session.SnapshotDefinition(bg, cache, 0, &emptyKey)
	refused(err, "Document key")
	if got := observed.reads.Load(); got != reads {
		t.Errorf("invalid reads reached storage %d times", got-reads)
	}

	if err := create(cache, "cut.\xed\xa0\xbd"); err != nil {
		t.Errorf("normalised key creation: %v", err)
	}
	clean := DocumentAddress{Scope: "session", Kind: "test.cache", Family: true, Key: "cut.\ufffd"}
	if doc, found, err := store.FindDocument(bg, clean, CurrentDocumentPoint()); err != nil || !found || doc.Key != clean.Key {
		t.Errorf("stored key: %q, found=%v err=%v", doc.Key, found, err)
	}
	cut := "cut.\xed\xb0\x80"
	if _, found, err := session.SnapshotDefinition(bg, cache, 0, &cut); err != nil || !found {
		t.Errorf("normalised definition lookup: found=%v err=%v", found, err)
	}
	if err := session.ReadOnLine(bg, func(*ReadLine) error {
		clean.Key = cut
		if doc, found, err := session.guardedStorage().FindDocument(bg, clean, CurrentDocumentPoint()); err != nil || !found || doc.Key != "cut.\ufffd" {
			t.Errorf("normalised address lookup: %q, found=%v err=%v", doc.Key, found, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	docOptions.Kind = `"quoted`
	quoted, err := DefineDocument(docOptions)
	if err != nil {
		t.Errorf("quoted kind: %v", err)
	} else if err := create(quoted, "pair.😀"); err != nil {
		t.Errorf("quoted kind with valid pair: %v", err)
	} else if doc, found, err := store.FindDocument(bg, DocumentAddress{Scope: "session", Kind: docOptions.Kind, Family: true, Key: "pair.😀"}, CurrentDocumentPoint()); err != nil || !found || doc.Key != "pair.😀" {
		t.Errorf("valid pair: %q, found=%v err=%v", doc.Key, found, err)
	}
	if got := observed.commits.Load(); got != commits+2 {
		t.Errorf("commits=%d, want %d", got, commits+2)
	}
}

// v1.8 Session admission does not reinterpret existing wire records or their
// SQLite indexes. Older Go stores could write explicitly empty identities.
func TestV180SessionKeepsLegacyEmptyIdentityRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	store, err := OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	empty := ""
	writes := []StorageWrite{
		{Type: "conversation", Value: Conversation{ID: 1}},
		{Type: "submission", Value: SubmissionRecord{ID: 2, Conversation: 1, Type: "input", Status: "queued", RequestIDPresent: true}},
		{Type: "document.create", Record: &DocumentCreate{ID: 3, Kind: "legacy.family", Scope: DocumentCreateScope{Kind: "session"}, Key: &empty}, Content: &DocumentContent{Kind: "base", Version: 1, Value: JSON{"legacy": true}}},
	}
	if result, err := store.Commit(bg, [][]StorageWrite{writes}, nil); err != nil || result.Stored != 1 || result.Refused != nil {
		t.Fatalf("legacy fixtures: %+v %v %v", result, result.Refused.AsError(), err)
	}
	if err := store.Close(bg); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(bg)
	session, err := OpenSession(reopened)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(bg)
	var invalid *StorageRequestError
	if _, found, err := session.SubmissionByRequest(bg, 1, ""); found || !errors.As(err, &invalid) {
		t.Errorf("empty lookup through Session: found=%v err=%v", found, err)
	}
	if record, found, err := session.Submission(bg, 2); err != nil || !found || !record.RequestIDPresent || record.RequestID != "" {
		t.Errorf("legacy record through Session: %+v found=%v err=%v", record, found, err)
	}
	if doc, found, err := reopened.FindDocument(bg, DocumentAddress{Scope: "session", Kind: "legacy.family", Family: true}, CurrentDocumentPoint()); err != nil || !found || doc.ID != 3 || doc.Key != "" || !doc.Family {
		t.Errorf("legacy document address: %+v found=%v err=%v", doc, found, err)
	}
	if doc, found, err := reopened.DocumentAt(bg, 3, CurrentDocumentPoint()); err != nil || !found || doc.Value["legacy"] != true {
		t.Errorf("legacy document content: %+v found=%v err=%v", doc, found, err)
	}
}

func TestV180SessionIdentityKeepsTransactionFences(t *testing.T) {
	store, err := newTestSQLite(t)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	seedRootConversation(t, store)
	session, err := OpenSession(store)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(bg)
	var sealed *Tx
	if _, err := session.Commit(bg, func(tx *Tx) (any, error) {
		sealed = tx
		if _, err := tx.CreateSubmission(SubmissionCreate{Conversation: 1, Type: "input", Status: "queued", RequestIDPresent: true}); err == nil || !strings.Contains(err.Error(), "Request ID") {
			t.Errorf("invalid creation: %v", err)
		}
		_, _, err := tx.SubmissionByRequest(1, "")
		var fence *ReadAfterWrite
		if !errors.As(err, &fence) || fence.Method != "submissionByRequest" {
			t.Errorf("lookup after attempted table write: %v", err)
		}
		_, err = tx.ScanTasks(TaskQuery{Kind: "nul.\x00"}, 10, nil)
		if !errors.As(err, &fence) || fence.Method != "scanTasks" {
			t.Errorf("scan after attempted table write: %v", err)
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sealed.SubmissionByRequest(1, ""); !errors.Is(err, ErrSealed) {
		t.Errorf("lookup on sealed transaction: %v", err)
	}
	if _, err := sealed.ScanTasks(TaskQuery{Kind: "nul.\x00"}, 10, nil); !errors.Is(err, ErrSealed) {
		t.Errorf("scan on sealed transaction: %v", err)
	}
}
