package durable

import (
	"context"
	"runtime"
	"testing"
	"weak"
)

// A cancellable attachment context with no separate owner once attach returns.
// This mirrors the source's independently allocated attach contexts.
type v180AttachContext struct {
	context.Context
	done chan struct{}
}

func (c *v180AttachContext) Done() <-chan struct{} { return c.done }

type v180ObservationWitness struct {
	detach func()
	first  weak.Pointer[ImmutableValue]
	ctx    weak.Pointer[v180AttachContext]
}

//go:noinline
func v180ViewDetachOnly(t *testing.T, h *Harness, id ID, advanced *int) v180ObservationWitness {
	t.Helper()
	ctx := &v180AttachContext{Context: bg, done: make(chan struct{})}
	observation, err := h.ObserveConversation(ctx, id, ViewObserver{
		Advance: func(context.Context, ConversationView, []Operation) error { *advanced++; return nil },
		End:     func(WatchEnd) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return v180ObservationWitness{observation.Detach, weak.Make(observation.Value.Entries.immutableNode()), weak.Make(ctx)}
}

//go:noinline
func v180DocumentDetachOnly(t *testing.T, h *Harness, def *DocumentDefinition, advanced *int) v180ObservationWitness {
	t.Helper()
	ctx := &v180AttachContext{Context: bg, done: make(chan struct{})}
	observation, found, err := h.ObserveDefinition(ctx, def, 0, nil, DocumentObserver{
		Advance: func(context.Context, DocumentCall) error { *advanced++; return nil },
		End:     func(WatchEnd) error { return nil },
	})
	if err != nil || !found {
		t.Fatal(found, err)
	}
	return v180ObservationWitness{observation.Detach, weak.Make(observation.Value.immutableNode()), weak.Make(ctx)}
}

// pi v1.8.0 harness-observers.test.ts:295–344. A Go view is a value; the
// weak refs target the actual readonly entries node and document root.
func TestV180ObserversDoNotKeepFirstRevisionOrAttachContext(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		c := root(t, h, ModelRef{})
		def := mustDefinition(t, DefinitionOptions{
			Kind: "test.observers.first-values", Version: 1, Scope: "session",
			CheckpointWhen: func(JSON, []Operation, CheckpointInfo) (bool, error) { return true, nil },
			Initial:        func(JSON) (JSON, error) { return JSON{"text": "first"}, nil },
		})
		if _, err := h.Commit(bg, func(tx *Tx) (any, error) {
			_, err := tx.AcquireDocument(def, 0, nil, nil)
			return nil, err
		}); err != nil {
			t.Fatal(err)
		}
		var viewAdvances, docAdvances int
		view := v180ViewDetachOnly(t, h, c.ID(), &viewAdvances)
		doc := v180DocumentDetachOnly(t, h, def, &docAdvances)
		defer view.detach()
		defer doc.detach()
		if view.first.Value() == nil || doc.first.Value() == nil {
			t.Fatal("initial revision was not captured")
		}
		if _, err := h.Commit(bg, func(tx *Tx) (any, error) {
			d, err := tx.AcquireDocument(def, 0, nil, nil)
			if err != nil {
				return nil, err
			}
			if err := d.Set(JSON{"text": "second"}); err != nil {
				return nil, err
			}
			id, err := tx.mintID()
			if err != nil {
				return nil, err
			}
			return nil, tx.appendEntryRecord(Entry{ID: id, Conversation: c.ID(), Kind: "note"})
		}); err != nil {
			t.Fatal(err)
		}
		if viewAdvances != 1 || docAdvances != 1 {
			t.Fatalf("expected one replacement per observer, view=%d document=%d", viewAdvances, docAdvances)
		}
		for range 5 {
			runtime.GC()
		}
		if view.first.Value() != nil || doc.first.Value() != nil {
			t.Errorf("superseded value retained with only detach alive: view=%v document=%v", view.first.Value() != nil, doc.first.Value() != nil)
		}
		if view.ctx.Value() != nil || doc.ctx.Value() != nil {
			t.Errorf("attachment context retained: view=%v document=%v", view.ctx.Value() != nil, doc.ctx.Value() != nil)
		}
		runtime.KeepAlive(h)
		runtime.KeepAlive(view.detach)
		runtime.KeepAlive(doc.detach)
	})
}

// pi v1.8.0 harness-observers.test.ts:356–368, SQLite arm.
func TestV180AbsentConversationDoesNotMountOrFailSession(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		observer := ViewObserver{Advance: func(context.Context, ConversationView, []Operation) error { return nil }, End: func(WatchEnd) error { return nil }}
		observation, err := h.ObserveConversation(bg, 12345, observer)
		if observation != nil || err == nil || err.Error() != "Conversation 12345 does not exist" {
			t.Errorf("absent conversation: observation=%v err=%v", observation, err)
		}
		h.session.observerMu.Lock()
		mount, count := h.session.conversationMounts[12345], len(h.session.subscriptions)
		h.session.observerMu.Unlock()
		if mount != nil || count != 0 {
			t.Fatalf("absent conversation registered: mount=%v observers=%d", mount, count)
		}
		if _, err := h.Root(bg, AgentChange{}); err != nil {
			t.Fatalf("absent observation poisoned session: %v", err)
		}
	})
}

// pi v1.8.0 harness-observers.test.ts:371–412. Go acquires the window from an
// adopted Snapshot, so the pending attachment is held at the publication
// barrier rather than inside the source's separate entry-row scan.
func TestV180PendingObserverHydratesAfterLastMountDetaches(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		c := root(t, h, ModelRef{})
		if err := c.Configure(bg, AgentChange{ThinkingLevel: "low"}); err != nil {
			t.Fatal(err)
		}
		idle := ViewObserver{Advance: func(context.Context, ConversationView, []Operation) error { return nil }, End: func(WatchEnd) error { return nil }}
		old, err := h.ObserveConversation(bg, c.ID(), idle)
		if err != nil {
			t.Fatal(err)
		}
		defer old.Detach()
		level := func(view ConversationView) string {
			agent, _ := view.Docs.Get("pi.agent")
			value, _ := agent.Get("thinkingLevel")
			return value.String()
		}
		if got := level(old.Value); got != "low" {
			t.Fatalf("old mount thinking level=%q", got)
		}
		getMount := func() *conversationViewMount {
			h.session.observerMu.Lock()
			defer h.session.observerMu.Unlock()
			return h.session.conversationMounts[c.ID()]
		}
		firstMount := getMount()
		if firstMount == nil {
			t.Fatal("old observer did not mount")
		}
		held := &mainGatesHeld{entered: make(chan struct{}), release: make(chan struct{})}
		core := h.session.core
		installTaskAppend(t, h, core, held.install(core.appendFrame))
		defer held.releaseHold()
		held.holdCommits()
		committing := make(chan error, 1)
		go func() { committing <- c.Configure(bg, AgentChange{ThinkingLevel: "high"}) }()
		awaitTaskSignal(t, held.entered)
		queued := make(chan struct{})
		ctx := &documentGateContext{Context: bg, queued: queued}
		type attachResult struct {
			observation *ViewObservation
			err         error
		}
		reading := make(chan attachResult, 1)
		advanced := make(chan ConversationView, 1)
		go func() {
			observer := idle
			observer.Advance = func(_ context.Context, view ConversationView, _ []Operation) error { advanced <- view; return nil }
			observation, err := h.ObserveConversation(ctx, c.ID(), observer)
			reading <- attachResult{observation, err}
		}()
		awaitTaskSignal(t, queued)
		old.Detach()
		if mount := getMount(); mount != nil {
			t.Fatalf("last detach retained old mount: %+v", mount)
		}
		held.releaseHold()
		if err := watchReceive(t, committing); err != nil {
			t.Fatal(err)
		}
		reader := watchReceive(t, reading)
		if reader.err != nil || reader.observation == nil {
			t.Fatal(reader.err)
		}
		defer reader.observation.Detach()
		if mount := getMount(); mount == nil || mount == firstMount {
			t.Fatal("pending observer did not acquire a new mount")
		}
		notes := upstreamViewNotes(t, h, 1)
		latest := watchReceive(t, advanced)
		if got := [2]string{level(reader.observation.Value), level(latest)}; got != [2]string{"high", "high"} {
			t.Fatalf("first and next view levels=%v", got)
		}
		copy, err := latest.Copy(h.session.limits)
		if err != nil || len(copy.Entries) != 1 || copy.Entries[0].ID != notes[0] {
			t.Fatalf("next revision=%+v err=%v", copy.Entries, err)
		}
	})
}
