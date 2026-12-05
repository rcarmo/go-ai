package durable

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"weak"
)

func v180QuietGraphObserver() TaskGraphObserver {
	return TaskGraphObserver{
		Advance: func(context.Context, ReadonlyValue, []Operation) error { return nil },
		End:     func(WatchEnd) error { return nil },
	}
}

// harness-observers.test.ts:102–137 and harness-task-graph.test.ts:368–391.
func TestV180GraphObserverPublishesWithViewAndEnds(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		c := root(t, h, ModelRef{})
		def := taskDefinition(t, "test.graph.publish", func(context.Context, TaskRecord, *TaskRuntime) error { return nil })
		var inAppend atomic.Bool
		var callbackInStorage bool
		appendFrame := h.session.core.appendFrame
		installTaskAppend(t, h, h.session.core, func(kind byte, ordinal, high uint64, payload []byte) error {
			inAppend.Store(true)
			defer inAppend.Store(false)
			return appendFrame(kind, ordinal, high, payload)
		})
		var seen []string
		view, err := h.ObserveConversation(bg, c.ID(), ViewObserver{
			Advance: func(context.Context, ConversationView, []Operation) error {
				callbackInStorage = callbackInStorage || inAppend.Load()
				seen = append(seen, "view")
				return nil
			},
			End: func(WatchEnd) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Detach()
		var ends []WatchEnd
		var delivered ReadonlyValue
		var delta []Operation
		attach, cancel := context.WithCancel(bg)
		defer cancel()
		graph, err := h.ObserveTaskGraph(attach, TaskGraphObserver{
			Advance: func(_ context.Context, value ReadonlyValue, ops []Operation) error {
				callbackInStorage = callbackInStorage || inAppend.Load()
				seen = append(seen, "graph")
				delivered, delta = value, ops
				return nil
			},
			End: func(end WatchEnd) error { ends = append(ends, end); return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer graph.Detach()
		cancel() // the successful attachment no longer depends on this context
		if tasks, ok := graph.Value.Get("tasks"); !ok || !tasks.IsObject() || tasks.Len() != 0 {
			t.Fatal("nonempty graph baseline", graph.Value.Copy())
		}
		upstreamViewNotes(t, h, 1)
		if !slices.Equal(seen, []string{"view"}) {
			t.Fatal("entry-only commit touched graph", seen)
		}
		seen = nil
		_, err = h.Commit(bg, func(tx *Tx) (any, error) {
			id, err := tx.mintID()
			if err != nil {
				return nil, err
			}
			if err = tx.appendEntryRecord(Entry{ID: id, Conversation: c.ID(), Kind: "note"}); err != nil {
				return nil, err
			}
			return tx.CreateTask(def, nil, TaskOptions{Conversation: c.ID(), Ownership: TaskOwnership{Kind: "conversation"}})
		})
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(seen)
		if !slices.Equal(seen, []string{"graph", "view"}) || callbackInStorage {
			t.Fatal("both callbacks must finish by the publication, outside the storage append", seen, callbackInStorage)
		}
		replayed, err := ApplyOperations(graph.Value.Copy(), delta, h.session.limits)
		if err != nil || len(delta) != 1 || !equalJSONValue(replayed, delivered.Copy()) {
			t.Fatal("graph ops do not replay", delta, err)
		}
		if err = h.Close(bg); err != nil {
			t.Fatal(err)
		}
		if len(ends) != 1 || ends[0].Reason != "failed" || ends[0].Error == nil || ends[0].Error.Error() != "session closed" {
			t.Fatal("wrong graph termination", ends)
		}
		if observation, err := h.ObserveTaskGraph(bg, v180QuietGraphObserver()); observation != nil || !errors.Is(err, ErrClosed) {
			t.Fatal("closed harness accepted attachment", observation, err)
		}
	})
}

// harness-observers.test.ts:219–261. A registry install changes no SQLite seq.
func TestV180GraphObserverBlockedRefreshWithoutCommit(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		registry := NewRegistry()
		h := openHarness(t, b.store, Options{Registry: registry})
		def := taskDefinition(t, "test.graph.refresh", func(ctx context.Context, _ TaskRecord, r *TaskRuntime) error {
			return r.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) { return taskDone(nil), nil })
		})
		type revision struct {
			value ReadonlyValue
			ops   []Operation
		}
		calls := make(chan revision, 4)
		var capture atomic.Bool
		capture.Store(true)
		observer := v180QuietGraphObserver()
		observer.Advance = func(_ context.Context, value ReadonlyValue, ops []Operation) error {
			if capture.Load() {
				calls <- revision{value, ops}
			}
			return nil
		}
		graph, err := h.ObserveTaskGraph(bg, observer)
		if err != nil {
			t.Fatal(err)
		}
		defer graph.Detach()
		id := createPublicTask(t, h, def, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		key := strconv.FormatUint(uint64(id), 10)
		select {
		case first := <-calls:
			tasks, _ := first.value.Get("tasks")
			node, _ := tasks.Get(key)
			blocked, ok := node.Get("blocked")
			if !ok || blocked.String() != "missing_task" || len(first.ops) != 1 || first.ops[0][0] != "s" {
				t.Fatal("missing reason on task creation", first.value.Copy(), first.ops)
			}
		default:
			t.Fatal("task publication returned before observer advanced")
		}
		before, err := h.Snapshot(bg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = registry.RegisterTask(def); err != nil {
			t.Fatal(err)
		}
		next := watchReceive(t, calls)
		tasks, _ := next.value.Get("tasks")
		node, _ := tasks.Get(key)
		if _, exists := node.Get("blocked"); exists || !equalJSONValue(next.ops, []Operation{{"d", []any{"tasks", key, "blocked"}}}) {
			t.Fatal("unexpected metadata-only revision", next.value.Copy(), next.ops)
		}
		after, err := h.Snapshot(bg)
		if err != nil || before.Seq != after.Seq {
			t.Fatal("registry install wrote to storage", before.Seq, after.Seq, err)
		}
		capture.Store(false)
		if err := h.Resume(bg); err != nil {
			t.Fatal(err)
		}
		result := waitPublicTask(t, h, id)
		if result.State.Outcome == nil || result.State.Outcome.Status != "completed" {
			t.Fatalf("unblocked task did not complete after resume: %+v", result)
		}
	})
}

//go:noinline
func v180GraphDetachOnly(t *testing.T, h *Harness, advanced *int) v180ObservationWitness {
	t.Helper()
	ctx := &v180AttachContext{Context: bg, done: make(chan struct{})}
	observer := v180QuietGraphObserver()
	observer.Advance = func(context.Context, ReadonlyValue, []Operation) error { *advanced++; return nil }
	observation, err := h.ObserveTaskGraph(ctx, observer)
	if err != nil {
		t.Fatal(err)
	}
	return v180ObservationWitness{observation.Detach, weak.Make(observation.Value.immutableNode()), weak.Make(ctx)}
}

// harness-observers.test.ts:263–344 and mount identity from harness-task-graph.test.ts:319–364.
func TestV180GraphObserverReleasesFirstRevisionContextAndMount(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		def := taskDefinition(t, "test.graph.first-value", func(context.Context, TaskRecord, *TaskRuntime) error { return nil })
		var advanced int
		witness := v180GraphDetachOnly(t, h, &advanced)
		defer witness.detach()
		if witness.first.Value() == nil {
			t.Fatal("mount dropped its initial revision too early")
		}
		createPublicTask(t, h, def, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		for range 5 {
			runtime.GC()
		}
		if advanced != 1 || witness.first.Value() != nil || witness.ctx.Value() != nil {
			t.Fatal("detach handle kept earlier graph or attach context", advanced, witness.first.Value() != nil, witness.ctx.Value() != nil)
		}
		first, err := h.ObserveTaskGraph(bg, v180QuietGraphObserver())
		if err != nil {
			t.Fatal(err)
		}
		second, err := h.ObserveTaskGraph(bg, v180QuietGraphObserver())
		if err != nil {
			t.Fatal(err)
		}
		if first.Value != second.Value {
			t.Fatal("simultaneous observations did not share the mount revision")
		}
		witness.detach()
		first.Detach()
		second.Detach()
		second.Detach()
		rebuilt, err := h.ObserveTaskGraph(bg, v180QuietGraphObserver())
		if err != nil {
			t.Fatal(err)
		}
		defer rebuilt.Detach()
		if rebuilt.Value == first.Value || !equalJSONValue(rebuilt.Value.Copy(), first.Value.Copy()) {
			t.Fatal("last detach did not drop the mount")
		}
	})
}

// harness-observers.test.ts:194–217. The queued attachment registers nothing.
func TestV180GraphObserverRejectsQueuedCancellation(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		c := root(t, h, ModelRef{})
		held := &mainGatesHeld{entered: make(chan struct{}), release: make(chan struct{})}
		core := h.session.core
		installTaskAppend(t, h, core, held.install(core.appendFrame))
		defer held.releaseHold()
		held.holdCommits()
		committing := make(chan error, 1)
		go func() { committing <- c.Configure(bg, AgentChange{ThinkingLevel: "high"}) }()
		awaitTaskSignal(t, held.entered)
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		waiting := &mainCommitAdmissionContext{Context: ctx, entered: make(chan struct{})}
		attaching := make(chan error, 1)
		called := make(chan struct{}, 4)
		go func() {
			observe := TaskGraphObserver{
				Advance: func(context.Context, ReadonlyValue, []Operation) error { called <- struct{}{}; return nil },
				End:     func(WatchEnd) error { called <- struct{}{}; return nil },
			}
			observation, err := h.ObserveTaskGraph(waiting, observe)
			if observation != nil {
				observation.Detach()
				err = errors.New("queued cancellation returned an observer")
			}
			attaching <- err
		}()
		awaitTaskSignal(t, waiting.entered)
		cancel()
		held.releaseHold()
		if err := watchReceive(t, committing); err != nil {
			t.Fatal(err)
		}
		if err := watchReceive(t, attaching); !errors.Is(err, context.Canceled) {
			t.Fatal("queued cancellation", err)
		}
		if err := h.Close(bg); err != nil || len(called) != 0 {
			t.Fatal("cancelled observer was registered", err, len(called))
		}
	})
}

// harness-observers.test.ts:139–152. The graph receives the original failure,
// even though an entry-only commit does not change the graph.
func TestV180GraphObserverEndsWithStorageFailure(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		c := root(t, h, ModelRef{})
		var calls []WatchEnd
		observer := v180QuietGraphObserver()
		observer.Advance = func(context.Context, ReadonlyValue, []Operation) error {
			return errors.New("unexpected advance after failed write")
		}
		observer.End = func(end WatchEnd) error { calls = append(calls, end); return nil }
		observation, err := h.ObserveTaskGraph(bg, observer)
		if err != nil {
			t.Fatal(err)
		}
		defer observation.Detach()
		failure := &StorageRejected{Reason: "disk gone"}
		var fail atomic.Bool
		fail.Store(true)
		original := h.session.core.appendFrame
		installTaskAppend(t, h, h.session.core, func(kind byte, ordinal, high uint64, payload []byte) error {
			if kind == 2 && fail.Swap(false) {
				return failure
			}
			return original(kind, ordinal, high, payload)
		})
		if err := c.Configure(bg, AgentChange{ThinkingLevel: "high"}); !errors.Is(err, failure) {
			t.Fatal("expected injected failure", err)
		}
		if _, err := h.Closed(bg); err != nil {
			t.Fatal(err)
		}
		if len(calls) != 1 || calls[0].Reason != "failed" || calls[0].Error != failure {
			t.Fatal("graph did not end with original error", calls)
		}
	})
}

// Guard control analogous to harness-observers.test.ts:154–181 (view arm).
func TestV180GraphObserverFailureDoesNotDetachPeer(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		bug := errors.New("graph observer bug")
		var reports []error
		h := openHarness(t, b.store, Options{OnReport: func(err error) { reports = append(reports, err) }})
		def := taskDefinition(t, "test.graph.listener-error", func(context.Context, TaskRecord, *TaskRuntime) error { return nil })
		var failingCalls, healthyCalls int
		var failingEnds, healthyEnds []WatchEnd
		bad, err := h.ObserveTaskGraph(bg, TaskGraphObserver{
			Advance: func(context.Context, ReadonlyValue, []Operation) error { failingCalls++; panic(bug) },
			End:     func(end WatchEnd) error { failingEnds = append(failingEnds, end); return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer bad.Detach()
		good, err := h.ObserveTaskGraph(bg, TaskGraphObserver{
			Advance: func(context.Context, ReadonlyValue, []Operation) error { healthyCalls++; return nil },
			End:     func(end WatchEnd) error { healthyEnds = append(healthyEnds, end); return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer good.Detach()
		for range 2 {
			createPublicTask(t, h, def, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		}
		good.Detach()
		if err := h.Close(bg); err != nil {
			t.Fatal(err)
		}
		if failingCalls != 1 || healthyCalls != 2 || len(failingEnds) != 1 || failingEnds[0] != (WatchEnd{Reason: "listener_error", Error: bug}) || len(healthyEnds) != 0 || !slices.Equal(reports, []error{bug}) {
			t.Fatal("listener isolation failed", failingCalls, healthyCalls, failingEnds, healthyEnds, reports)
		}
	})
}
