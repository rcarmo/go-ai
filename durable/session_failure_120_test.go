package durable

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type failingSnapshot120 struct {
	*SQLiteStorage
	fail error
}

func (s *failingSnapshot120) AuthoritativeStorageSnapshot() {}

func (s *failingSnapshot120) Snapshot(ctx context.Context) (Snapshot, error) {
	if s.fail != nil {
		return Snapshot{}, s.fail
	}
	return s.SQLiteStorage.Snapshot(ctx)
}

// TestSession120FatalReadLatchedAndClosed translates the public read-failure
// boundary from fb0fe823 harness-storage-failure.test.ts:120-130. A decorator's
// Snapshot override is authoritative even when it embeds the concrete SQLite
// backend; the original read keeps its error and later calls receive SessionFailed.
func TestSession120FatalReadLatchedAndClosed(t *testing.T) {
	store, e := newTestSQLite(t)
	if e != nil {
		t.Fatal(e)
	}
	wrapper := &failingSnapshot120{SQLiteStorage: store}
	seedRootConversation(t, wrapper)
	s, e := OpenSession(wrapper)
	if e != nil {
		t.Fatal(e)
	}
	def := watchDoc(t, s)
	watch, _, e := s.WatchDefinition(bg, def, 0, nil)
	if e != nil {
		t.Fatal(e)
	}
	cause := errors.New("backend unavailable")
	wrapper.fail = cause
	_, e = s.Snapshot(bg)
	var failure *SessionFailed
	if e != cause || !errors.As(s.failure(), &failure) || failure.Cause != cause {
		t.Fatal("read must keep its own error and latch it for later calls", e, s.failure())
	}
	watchEnd, ended := watch.End()
	if !ended || watchEnd.Reason != "session_failed" || !errors.Is(watchEnd.Error, cause) {
		t.Fatal(watchEnd, ended)
	}
	if _, e = s.MintID(bg); !errors.As(e, &failure) {
		t.Fatal("failed session admitted reservation", e)
	}
	deadline, cancel := context.WithTimeout(bg, 3*time.Second)
	defer cancel()
	end, e := s.Closed(deadline)
	if e != nil || end.Reason != "failed" || !errors.Is(end.Error, cause) {
		t.Fatal(end, e)
	}
}
func TestSession120BackendMutationFailureIsFatalEvenRejected(t *testing.T) {
	for _, operation := range []string{"commit", "mint", "caught-mint", "create-submission", "append-entry", "create-conversation", "create-task", "acquire-document", "caught-create-submission", "caught-append-entry", "caught-create-conversation", "caught-create-task", "caught-acquire-document"} {
		t.Run(operation, func(t *testing.T) {
			sqliteFrameStoreFresh(t, func(t *testing.T, b sqliteFixture) {
				seedRootConversation(t, b.store)
				s, e := OpenSession(b.store)
				if e != nil {
					t.Fatal(e)
				}
				_, subscription, e := s.SubscribeCommits(bg)
				if e != nil {
					t.Fatal(e)
				}
				if operation == "commit" {
					if _, e = s.MintID(bg); e != nil {
						t.Fatal(e)
					}
				}
				before, e := s.Snapshot(bg)
				if e != nil {
					t.Fatal(e)
				}
				cause := &StorageRejected{Reason: "injected backend mutation rejection"}
				original := s.core.appendFrame
				s.core.appendFrame = func(byte, uint64, uint64, []byte) error { return cause }
				if operation == "mint" {
					_, e = s.MintID(bg)
				} else if operation == "caught-mint" {
					_, e = s.Commit(bg, func(tx *Tx) (any, error) { _, _ = tx.mintID(); return nil, nil })
				} else if operation != "commit" {
					_, e = s.Commit(bg, func(tx *Tx) (any, error) {
						construct := func() (any, error) {
							switch strings.TrimPrefix(operation, "caught-") {
							case "create-submission":
								return tx.CreateSubmission(SubmissionCreate{Conversation: 1, Type: "input", Status: "queued"})
							case "append-entry":
								return tx.AppendEntry(1, JSON{"kind": "test"})
							case "create-conversation":
								return tx.CreateConversation(JSON{"ownership": JSON{"kind": "ownerless"}})
							case "create-task":
								return tx.CreateTask(GenerationTask(), JSON{}, TaskOptions{Conversation: 1, Ownership: TaskOwnership{Kind: "conversation"}})
							case "acquire-document":
								def := checkpointDef(t, DefinitionOptions{Kind: "allocation.failure", Version: 1, Scope: "session", Initial: func(JSON) (JSON, error) { return JSON{}, nil }, CheckpointWhen: func(JSON, []Operation, CheckpointInfo) (bool, error) { return false, nil }})
								return tx.AcquireDocument(def, 0, nil, nil)
							}
							return nil, errors.New("unknown constructor fixture")
						}
						if strings.HasPrefix(operation, "caught-") {
							_, _ = construct()
							return nil, nil
						}
						return construct()
					})
				} else {
					_, e = s.Commit(bg, func(tx *Tx) (any, error) {
						return nil, tx.appendEntryRecord(Entry{ID: 2, Conversation: 1, Kind: "test", Value: JSON{"x": 1}})
					})
				}
				var failed *SessionFailed
				if !errors.Is(e, cause) || !errors.As(s.failure(), &failed) || failed.Cause != cause {
					t.Fatal("backend rejection was not latched", e, s.failure())
				}
				if !strings.HasPrefix(operation, "caught-") && e != cause {
					t.Fatal("originating call lost own error identity", e)
				}
				if strings.HasPrefix(operation, "caught-") && !errors.As(e, &failed) {
					t.Fatal("caught backend error escaped the post-callback health fence", e)
				}
				end, ended := subscription.End()
				if !ended || end.Reason != "session_failed" || !errors.Is(end.Error, cause) {
					t.Fatal("failure notification", end, ended)
				}
				deadline, cancel := context.WithTimeout(bg, 3*time.Second)
				defer cancel()
				result, e := s.Closed(deadline)
				if e != nil || result.Reason != "failed" {
					t.Fatal(result, e)
				}
				s.core.appendFrame = original
				reopened := reopenStoreAfterHarnessClose(t, b.store)
				defer reopened.Close(bg)
				after, e := testStorageProjection(reopened).Snapshot(bg)
				if e != nil || after.Seq != before.Seq || after.HighWater != before.HighWater || len(after.Entries) != len(before.Entries) {
					t.Fatal("rejected mutation adopted", after, e)
				}
			})
		})
	}
}
func TestSession120HarnessFailureJoinsActualHostBeforeStorageClose(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		cleanupTaskGates(t, release)
		def := taskDefinition(t, "fatal-stubborn", func(ctx context.Context, _ TaskRecord, _ *TaskRuntime) error {
			close(started)
			<-ctx.Done()
			close(cancelled)
			<-release
			return ctx.Err()
		})
		h := taskTestHarness(t, b.store, def)
		id := createPublicTask(t, h, def, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		if e := h.Resume(bg); e != nil {
			t.Fatal(e)
		}
		awaitTaskSignal(t, started)
		cause := errors.New("fatal snapshot")
		h.session.taskBookkeeping(func() { h.session.store = &failingSnapshotGeneric120{Storage: b.store, fail: cause} })
		if _, e := h.session.Snapshot(bg); !errors.Is(e, cause) {
			t.Fatal(e)
		}
		awaitTaskSignal(t, cancelled)
		ctx, cancel := context.WithCancel(bg)
		cancel()
		if _, e := h.session.Closed(ctx); !errors.Is(e, context.Canceled) {
			t.Fatal("close skipped host join", e)
		}
		if _, e := b.store.Snapshot(bg); e != nil {
			t.Fatal("closed storage before host returned", e)
		}
		releaseTaskGate(release)
		deadline, stop := context.WithTimeout(bg, 3*time.Second)
		defer stop()
		result, e := h.session.Closed(deadline)
		if e != nil || result.Reason != "failed" {
			t.Fatal(result, e)
		}
		if e = h.Close(deadline); e != nil {
			t.Fatal(e)
		}
		reopened := reopenStoreAfterHarnessClose(t, b.store)
		defer reopened.Close(bg)
		state, e := testStorageProjection(reopened).Snapshot(bg)
		if e != nil || taskHasDecidedOutcome(state.Tasks[id]) {
			t.Fatal("invented outcome on failure", state.Tasks[id], e)
		}
	})
}

func TestSession120LocalValidationDoesNotFailBackend(t *testing.T) {
	store, e := newTestSQLite(t)
	if e != nil {
		t.Fatal(e)
	}
	seedRootConversation(t, store)
	s, e := OpenSession(store)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close(bg)
	cause := reject("caller callback rejected")
	if _, e = s.Commit(bg, func(*Tx) (any, error) { return nil, cause }); !errors.Is(e, cause) {
		t.Fatal(e)
	}
	if _, e = s.Commit(bg, func(tx *Tx) (any, error) {
		return nil, tx.appendEntryRecord(Entry{ID: 99, Conversation: 1, Kind: "test", Value: JSON{}})
	}); e == nil {
		t.Fatal("unreserved entry accepted")
	}
	if _, e = s.Snapshot(bg); e != nil {
		t.Fatal("local validation failed Session", e)
	}
	if e = s.Close(bg); e != nil {
		t.Fatal(e)
	}
	result, e := s.Closed(bg)
	if e != nil || result.Reason != "closed" || result.Error != nil {
		t.Fatal(result, e)
	}
}
func TestSession120CallerCancelledBackendReadDoesNotFailSession(t *testing.T) {
	store, e := newTestSQLite(t)
	if e != nil {
		t.Fatal(e)
	}
	wrapper := &cancelRead120{SQLiteStorage: store}
	seedRootConversation(t, wrapper)
	s, e := OpenSession(wrapper)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close(bg)
	ctx, cancel := context.WithCancel(bg)
	wrapper.cancel = cancel
	if _, e = s.Snapshot(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	wrapper.cancel = nil
	if _, e = s.Snapshot(bg); e != nil {
		t.Fatal("cancelled backend read failed Session", e)
	}
}

type cancelRead120 struct {
	*SQLiteStorage
	cancel context.CancelFunc
}

func (s *cancelRead120) AuthoritativeStorageSnapshot() {}

func (s *cancelRead120) Snapshot(ctx context.Context) (Snapshot, error) {
	if s.cancel != nil {
		s.cancel()
		return Snapshot{}, ctx.Err()
	}
	return s.SQLiteStorage.Snapshot(ctx)
}

type failingSnapshotGeneric120 struct {
	Storage
	fail error
}

func (s *failingSnapshotGeneric120) AuthoritativeStorageSnapshot() {}

func (s *failingSnapshotGeneric120) Snapshot(context.Context) (Snapshot, error) {
	return Snapshot{}, s.fail
}

func TestSession120InvalidReadAndCallerCancellationAreRecoverable(t *testing.T) {
	store, e := newTestSQLite(t)
	if e != nil {
		t.Fatal(e)
	}
	wrapper := &failingSnapshot120{SQLiteStorage: store}
	seedRootConversation(t, wrapper)
	s, e := OpenSession(wrapper)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close(bg)
	wrapper.fail = storageRequest("invalid query")
	_, e = s.Snapshot(bg)
	var request *StorageRequestError
	if !errors.As(e, &request) {
		t.Fatal(e)
	}
	wrapper.fail = nil
	if _, e = s.Snapshot(bg); e != nil {
		t.Fatal("request failed session", e)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, e = s.Snapshot(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = s.MintID(bg); e != nil {
		t.Fatal("cancelled read failed session", e)
	}
}

func TestSession120HarnessFatalCauseReportedOnceOutsideLine(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		cause := errors.New("first fatal read")
		var reports atomic.Int64
		reported := make(chan error, 1)
		var h *Harness
		h = openHarness(t, b.store, Options{OnReport: func(err error) {
			reports.Add(1)
			_, _ = h.Snapshot(bg)
			// A reporting callback may synchronously wait for shutdown. Its
			// delivery must not be a prerequisite of that same shutdown.
			ctx, cancel := context.WithTimeout(bg, 3*time.Second)
			defer cancel()
			if _, closeErr := h.session.Closed(ctx); closeErr != nil {
				reported <- closeErr
				return
			}
			reported <- err
			panic("reporter panic must be isolated")
		}})
		// The scheduler is already running. Publish the replacement and its
		// initialized fields on the same line used by scheduler reads.
		h.session.taskBookkeeping(func() {
			h.session.store = &failingSnapshotGeneric120{h.session.store, cause}
		})
		if _, err := h.Snapshot(bg); !errors.Is(err, cause) {
			t.Fatal(err)
		}
		h.scheduler.report(&SessionFailed{Cause: cause})
		if _, err := h.Snapshot(bg); !errors.Is(err, cause) {
			t.Fatal(err)
		}
		select {
		case err := <-reported:
			if !errors.Is(err, cause) {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("fatal cause not reported/reentrant callback blocked")
		}
		ctx, cancel := context.WithTimeout(bg, 3*time.Second)
		defer cancel()
		if end, err := h.session.Closed(ctx); err != nil || end.Reason != "failed" {
			t.Fatal(end, err)
		}
		if reports.Load() != 1 {
			t.Fatal("fatal cause reported repeatedly", reports.Load())
		}
		// Do not hide an unrelated error merely because a host wrapped it in
		// SessionFailed; only this Session's latched backend cause is deduped.
		other := errors.New("unrelated host failure")
		h.scheduler.report(&SessionFailed{Cause: other})
		if err := <-reported; !errors.Is(err, other) || reports.Load() != 2 {
			t.Fatal("unrelated error suppressed", err, reports.Load())
		}
	})
}

func TestAuthoritativeSnapshotFirstCauseAndSessionFailure(t *testing.T) {
	for _, surface := range []string{"snapshot", "definition", "task-view"} {
		t.Run(surface, func(t *testing.T) {
			cause := errors.New("opted adapter snapshot failure: " + surface)
			store, err := newTestSQLite(t)
			if err != nil {
				t.Fatal(err)
			}
			seedRootConversation(t, store)
			adapter := &mainAuthoritativeFailureStorage{Storage: store}
			s, err := OpenSession(adapter)
			if err != nil {
				t.Fatal(err)
			}
			adapter.err = cause
			var first error
			switch surface {
			case "snapshot":
				_, first = s.Snapshot(bg)
			case "definition":
				def := mustDefinition(t, DefinitionOptions{Kind: "test.authoritative.failure", Scope: "session", Version: 1, Initial: func(JSON) (JSON, error) { return JSON{}, nil }, CheckpointWhen: func(JSON, []Operation, CheckpointInfo) (bool, error) { return false, nil }})
				_, _, first = s.SnapshotDefinition(bg, def, 0, nil)
			case "task-view":
				first = s.readTasks(bg, func(Snapshot) error { return nil })
			}
			if first != cause {
				t.Fatal("first authoritative failure cause changed", first, cause)
			}
			_, next := s.Snapshot(bg)
			var failed *SessionFailed
			if !errors.As(next, &failed) || failed.Cause != cause {
				t.Fatal("subsequent read did not latch SessionFailed", next)
			}
			_ = s.Close(bg)
		})
	}
}

type mainAuthoritativeFailureStorage struct {
	Storage
	err error
}

func (s *mainAuthoritativeFailureStorage) AuthoritativeStorageSnapshot() {}
func (s *mainAuthoritativeFailureStorage) Snapshot(context.Context) (Snapshot, error) {
	return Snapshot{}, s.err
}

func TestSourceDirectSQLiteWriterPoisonAndReadOnlyRefresh(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "direct.sqlite")
	writer, err := OpenSQLite(dir, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seedRootConversation(t, writer)
	writerSession, err := OpenSession(writer)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("writer snapshot poison")
	writerSession.store = &failingSnapshotGeneric120{Storage: writer, fail: cause}
	if _, err := writerSession.Snapshot(bg); err != cause {
		t.Fatal("writer first cause changed", err)
	}
	if _, err := writerSession.Snapshot(bg); err == nil || !errors.As(err, new(*SessionFailed)) {
		t.Fatal("writer poison not latched", err)
	}
	_ = writerSession.Close(bg)
	fresh, err := OpenSQLite(dir, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close(bg)
	viewer, err := OpenSQLite(dir, SQLiteOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close(bg)
	reader, err := OpenSession(viewer)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(bg)
	before, err := reader.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	entryID, err := fresh.MintID(bg)
	if err != nil {
		t.Fatal(err)
	}
	first, err := fresh.Commit(bg, [][]StorageWrite{{{Type: "entry", Value: Entry{ID: entryID, Conversation: 1, Kind: "note", Value: JSON{}}}}}, nil)
	if err != nil || first.Stored != 1 {
		t.Fatal(first, err)
	}
	afterEntry, err := reader.Snapshot(bg)
	if err != nil || afterEntry.Seq != before.Seq+1 || len(afterEntry.Entries) != len(before.Entries)+1 || afterEntry.Entries[entryID].Kind != "note" {
		t.Fatal("read-only SQLite snapshot lost entry commit content/seq", before.Seq, afterEntry.Seq, err)
	}
	if result, err := fresh.Commit(bg, [][]StorageWrite{{}}, nil); err != nil || result.Stored != 1 {
		t.Fatal("empty external commit", result, err)
	}
	afterEmpty, err := reader.Snapshot(bg)
	if err != nil || afterEmpty.Seq != afterEntry.Seq+1 || len(afterEmpty.Entries) != len(afterEntry.Entries) || !equalJSONValue(afterEmpty.Entries[entryID].Value, afterEntry.Entries[entryID].Value) {
		t.Fatal("read-only SQLite snapshot lost empty commit sequence", afterEntry.Seq, afterEmpty.Seq, err)
	}
}
