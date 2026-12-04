package durable

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// TaskGraphObserver receives adopted task-graph revisions synchronously. Its
// callbacks must not block or call Session APIs. An error or panic ends only
// this observer. Values are readonly; operation containers are callback-owned.
type TaskGraphObserver struct {
	Advance func(context.Context, ReadonlyValue, []Operation) error
	End     func(WatchEnd) error
}

// TaskGraphObservation holds the readonly graph at attachment, not a live view.
// A bound Detach holds only the guard. Detach is idempotent and suppresses End.
type TaskGraphObservation struct {
	Value ReadonlyValue
	*taskGraphObserverGuard
}

type taskGraphMount struct {
	value     ReadonlyValue
	observers []*taskGraphObserverGuard
	refresh   bool
}

type taskGraphObserverGuard struct {
	mu       sync.Mutex
	session  *Session
	observer TaskGraphObserver
}

// ObserveTaskGraph atomically attaches to the committed graph without enabling
// scheduling. Context cancellation applies only to attachment, not observation.
func (h *Harness) ObserveTaskGraph(ctx context.Context, observer TaskGraphObserver) (*TaskGraphObservation, error) {
	if h.closing.Load() {
		return nil, h.closedError()
	}
	if observer.Advance == nil || observer.End == nil {
		return nil, reject("incomplete task graph observer")
	}
	s := h.session
	var observation *TaskGraphObservation
	err := s.readTasks(ctx, func(state Snapshot) error {
		s.observerMu.Lock()
		defer s.observerMu.Unlock()
		if h.closing.Load() || s.closing.Load() {
			return h.closedError()
		}
		if s.observerProcessCountLocked() >= s.observerCapacity() {
			return reject("observer process count limit")
		}
		mount := s.taskGraphMount
		// Hold observerMu until registration so a registry wake racing hydration
		// can refresh the installed mount. Registry releases its lock before waking.
		if mount == nil {
			if s.graphMountReservation() > s.limits.MaxRetainedBytes-s.observerReservedBytesLocked() {
				return reject("task graph baseline exceeds process quota")
			}
			object, err := h.taskGraphObject(state)
			if err != nil {
				return err
			}
			node, err := NewImmutableValue(object, s.limits)
			if err != nil {
				return err
			}
			mount = &taskGraphMount{value: readonlyValue(node)}
		}
		if h.closing.Load() || s.closing.Load() {
			return h.closedError()
		}
		if err := contextError(ctx); err != nil {
			return err
		}
		guard := &taskGraphObserverGuard{session: s, observer: observer}
		mount.observers = append(mount.observers, guard)
		s.taskGraphMount = mount
		observation = &TaskGraphObservation{Value: mount.value, taskGraphObserverGuard: guard}
		return nil
	})
	if err == nil {
		err = contextError(ctx)
	}
	if err != nil {
		if observation != nil {
			observation.Detach()
		}
		return nil, err
	}
	return observation, nil
}

func (h *Harness) taskGraphObject(state Snapshot) (JSON, error) {
	graph, err := buildTaskGraph(state, h.session.limits)
	if err != nil {
		return nil, err
	}
	if err = h.applyGraphBlocking(&graph, graphSubjects(state)); err != nil {
		return nil, err
	}
	return dtoObject(graph, h.session.limits)
}

// Reserve the bounded projection once, regardless of subscriber count.
func (s *Session) graphMountReservation() int64 { return int64(s.limits.MaxDocumentBytes) }

func (o *taskGraphObserverGuard) release() (*Session, TaskGraphObserver) {
	o.mu.Lock()
	s, observer := o.session, o.observer
	o.session, o.observer = nil, TaskGraphObserver{}
	o.mu.Unlock()
	if s == nil {
		return nil, TaskGraphObserver{}
	}
	s.observerMu.Lock()
	if m := s.taskGraphMount; m != nil {
		if i := slices.Index(m.observers, o); i >= 0 {
			m.observers = slices.Delete(m.observers, i, i+1)
			if len(m.observers) == 0 {
				s.taskGraphMount = nil
				m.value = nil
			}
		}
	}
	s.observerMu.Unlock()
	return s, observer
}

func (o *taskGraphObserverGuard) Detach() {
	if o != nil {
		o.release()
	}
}

func (o *taskGraphObserverGuard) end(end WatchEnd) {
	if s, observer := o.release(); s != nil {
		if err := callSessionCommitObserver(func() error { return observer.End(end) }); err != nil {
			s.reportListener(context.Background(), err)
		}
	}
}

func (o *taskGraphObserverGuard) advance(ctx context.Context, value ReadonlyValue, ops []Operation) {
	o.mu.Lock()
	s, observer := o.session, o.observer
	o.mu.Unlock()
	if s == nil {
		return
	}
	owned, err := ownOperations(ops, s.limits)
	if err == nil {
		err = callSessionCommitObserver(func() error { return observer.Advance(ctx, value, owned) })
	}
	if err != nil {
		s.reportListener(ctx, err)
		o.end(WatchEnd{Reason: "listener_error", Error: err})
	}
}

// Only writes that may change a graph node need a projection. The adopted
// image and the callbacks are on the Session line, not in the storage call.
func (s *Session) publishTaskGraph(ctx context.Context, state Snapshot, publication sessionPublication) {
	for _, write := range publication.Tables {
		if write.Task != nil || (write.Conversation != nil && write.Conversation.Owner != 0) {
			s.observerMu.Lock()
			mount := s.taskGraphMount
			s.observerMu.Unlock()
			if mount != nil {
				s.advanceTaskGraph(context.WithoutCancel(ctx), state, mount)
			}
			return
		}
	}
}

// The line serializes revisions; observerMu coordinates detach and membership.
func (s *Session) advanceTaskGraph(ctx context.Context, state Snapshot, mount *taskGraphMount) {
	s.observerMu.Lock()
	before := mount.value
	s.observerMu.Unlock()
	if before == nil {
		return
	}
	object, err := s.taskScheduler.h.taskGraphObject(state)
	var ops []Operation
	var next *ImmutableValue
	if err == nil {
		ops, err = diffOperations(before.Copy(), object, s.limits)
		if err == nil && len(ops) == 0 {
			return
		}
		if err == nil {
			next, err = applyImmutableValue(before.immutableNode(), ops, s.limits)
		}
	}
	s.observerMu.Lock()
	if s.taskGraphMount != mount {
		s.observerMu.Unlock()
		return
	}
	observers := slices.Clone(mount.observers)
	if err == nil {
		mount.value = readonlyValue(next)
	}
	s.observerMu.Unlock()
	if err != nil {
		s.reportListener(ctx, err)
		for _, observer := range observers {
			observer.end(WatchEnd{Reason: "failed", Error: err})
		}
		return
	}
	value := readonlyValue(next)
	for _, observer := range observers {
		observer.advance(ctx, value, ops)
	}
}

func (s *Session) endTaskGraphObservers() {
	s.observerMu.Lock()
	var observers []*taskGraphObserverGuard
	if m := s.taskGraphMount; m != nil {
		observers = slices.Clone(m.observers)
	}
	s.observerMu.Unlock()
	if len(observers) == 0 {
		return
	}
	s.failureMu.Lock()
	cause := s.failureCause
	s.failureMu.Unlock()
	if cause == nil {
		cause = s.closeErr
	}
	if cause == nil {
		cause = errors.New("session closed")
	}
	for _, observer := range observers {
		observer.end(WatchEnd{Reason: "failed", Error: cause})
	}
}

// Requests can come from the registry off-line or the scheduler on-line. Use
// one coalescing worker, then read the current adopted image on the Session line.
func (s *Session) drainGraphRefresh() {
	ctx := context.Background()
	for {
		s.observerMu.Lock()
		m := s.taskGraphMount
		if m == nil || !m.refresh {
			s.graphRefreshRunning = false
			s.observerMu.Unlock()
			return
		}
		m.refresh = false
		s.observerMu.Unlock()
		if err := s.readTasks(ctx, func(state Snapshot) error {
			s.advanceTaskGraph(ctx, state, m)
			return nil
		}); err != nil {
			s.observerMu.Lock()
			s.graphRefreshRunning = false
			s.observerMu.Unlock()
			return
		}
	}
}
