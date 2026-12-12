package durable

import (
	"context"
	"errors"
	"fmt"
	goai "github.com/rcarmo/go-ai"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// taskScheduler is the sole task reservation/cancellation/join owner. All maps
// below belong to the Session line; off-line code only signals wake/seal flags.
type taskScheduler struct {
	h               *Harness
	enabled         atomic.Bool
	sealed          atomic.Bool
	wake            chan struct{}
	done            chan struct{}
	invocations     map[ID]*TaskRuntime
	active          sync.Map    // *TaskRuntime -> struct{}; off-line close cancellation registry
	wakeSleeping    map[ID]Task // immutable published records; exact native reads only
	wakeSleepingSeq uint64
	gatePublication map[ID]uint64 // process-local decision stamp, absent for a recovered sleep
	idleIndex       *idleIndex    // published metadata, Session-line owned
	abandoned       map[ID]bool   // live restart-disposable tasks captured once at Open
	failed          map[ID]*TaskDefinition
	failures        map[ID]error
	retryAfter      map[ID]uint64 // failed host admission requires a newer external epoch
	epoch           atomic.Uint64
	reconcileRetry  *uint64 // failed pass ignores self/stale wake tokens
	cursor          ID
	reports         []error                   // line decision failures; delivered after leave
	tickets         map[ID]map[*taskWait]bool // target -> individual wait registrations
	waiters         map[*taskWait]bool
	unsubscribe     func()
	stopMu          sync.Mutex
	stops           []taskStop
}

func newTaskScheduler(h *Harness) *taskScheduler {
	s := &taskScheduler{h: h, wake: make(chan struct{}, 1), done: make(chan struct{}), invocations: map[ID]*TaskRuntime{}, failed: map[ID]*TaskDefinition{}, failures: map[ID]error{}, retryAfter: map[ID]uint64{}, tickets: map[ID]map[*taskWait]bool{}, waiters: map[*taskWait]bool{}}
	// Construction precedes the scheduler loop and exposure of the Harness.
	if h.session.hasNativeReadImage() {
		s.sleepingForWake(h.session.readImage)
	}
	return s
}
func (s *taskScheduler) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *taskScheduler) externalKick() { s.epoch.Add(1); s.kick() }
func (s *taskScheduler) enable() {
	if s.h.session.readOnly {
		return
	}
	s.enabled.Store(true)
	s.externalKick()
}
func (s *taskScheduler) capacity() int {
	n := s.h.session.limits.MaxPage
	if n > 64 {
		n = 64
	}
	return n
}

// Reporting is synchronous and host-only, always outside Session/storage lines.
// A callback panic cannot replace the original operation's error.
func reportTaskError(report func(error), err error) {
	if err != nil && report != nil {
		func() { defer func() { _ = recover() }(); report(err) }()
	}
}
func (s *taskScheduler) report(err error) {
	var failed *SessionFailed
	if errors.As(err, &failed) {
		if failure := s.h.session.failure(); failure != nil && errors.Is(err, failure.(*SessionFailed).Cause) {
			return // this backend cause is reported by failure shutdown
		}
	}
	if report, ok := err.(*attributedReport); ok {
		s.h.report(report.ctx, report.cause, report.info)
		return
	}
	// An unscoped failure here is infrastructure reacting to an adopted
	// publication, rather than code executing inside a task phase.
	s.h.report(context.Background(), err, ReportInfo{Type: "listener_error"})
}
func (s *taskScheduler) loop() {
	defer close(s.done)
	publisher := &wakePublisher{}
	defer publisher.stopAlarm()
	for {
		select {
		case <-s.h.life.Done():
			return
		case <-s.wake:
		}
		if s.sealed.Load() {
			continue
		}
		if s.enabled.Load() {
			func() {
				if err := s.reconcilePass(true); err != nil {
					if !errors.Is(err, errTaskPassAwaitingWake) {
						s.report(err)
					}
					return
				}
				reservations, err := s.reserve()
				if err != nil {
					s.report(err)
					return
				}
				// Publish adopted activity before invoking host task code, so a host
				// can arm its recovery heartbeat before effects begin.
				publisher.update(s)
				for _, runtime := range reservations {
					go s.run(runtime)
				}
				s.updateDiagnostics()
			}()
		}
		if !s.sealed.Load() {
			publisher.update(s)
		}
	}
}
func (s *taskScheduler) updateDiagnostics() {
	busy := map[ID]bool{}
	retiredPins := map[ID]bool{}
	err := s.h.session.readTasks(context.Background(), func(state Snapshot) error {
		for _, task := range state.Tasks {
			if privateBuiltinTask(task, "pi.generation") {
				if !terminalStatus(task.Status) {
					busy[task.Conversation] = true
				}
				if terminalStatus(task.Status) && s.invocations[task.ID] == nil {
					retiredPins[task.ID] = true
				}
			}
		}
		return nil
	})
	if err != nil {
		return
	}
	s.h.mu.Lock()
	s.h.workers = busy
	// Delete only witnessed immutable terminals. A new pin installed after
	// this line snapshot must not be pruned merely because it was absent there.
	for id := range retiredPins {
		delete(s.h.pins, id)
	}
	close(s.h.changed)
	s.h.changed = make(chan struct{})
	s.h.mu.Unlock()
}

func taskManaged(task Task) bool {
	return privateBuiltinTask(task, "pi.generation") || privateBuiltinTask(task, "pi.tool") || task.Execution != nil && task.Execution.Native != nil
}
func (s *taskScheduler) runnable(state Snapshot, task Task) bool {
	return s.runnableWithCancellation(state, task, mayCancelOwnedTasks(state))
}

func (s *taskScheduler) runnableWithCancellation(state Snapshot, task Task, cancelPossible bool) bool {
	if !taskManaged(task) {
		return false
	}
	if epoch, blocked := s.retryAfter[task.ID]; blocked && s.epoch.Load() <= epoch {
		return false
	}
	if terminalStatus(task.Status) || taskHasDecidedOutcome(task) {
		return false
	}
	// Bounded mark prefixes cannot admit a later unmarked descendant/sibling
	// ordinary phase while its already-confirmed cascade intent is unresolved.
	if cancelPossible && !taskAborted(task) && (taskBelowCancelledPossible(state, task) || taskInheritedSelectedFailFastCancellation(state, task)) {
		return false
	}
	if _, active := s.invocations[task.ID]; active {
		return false
	}
	if taskAborted(task) && !privateBuiltinTask(task, "pi.tool") {
		return len(s.ownedLive(state, task.ID)) == 0
	}
	if s.recoveredToolWaitsForParkedChildren(state, task) {
		return false
	}
	if task.Status == "sleeping" && task.Execution != nil && task.Execution.Native != nil {
		if !s.gateWakeDue(task) && !nativeSleepDue(task.Execution.Native, s.h.session.now()) {
			return false
		}
	} else if until, sleeping := taskSleepDeadline(task); sleeping && until > s.h.session.now() {
		return false
	}
	if task.Execution != nil && task.Execution.Native != nil && task.Execution.Native.State.Status == "waiting" {
		wait := task.Execution.Native.State
		waitAny := wait.Policy == "any"
		ended := false
		for _, id := range wait.On {
			member, found := state.Tasks[id]
			terminal := found && terminalStatus(member.Status)
			if waitAny && terminal {
				ended = true
				break
			}
			if !waitAny && !terminal {
				return false
			}
		}
		if waitAny && !ended {
			return false
		}
	}
	if privateBuiltinTask(task, "pi.generation") {
		var cp generationCheckpoint
		if fromObject(task.Checkpoint, &cp, s.h.session.limits) != nil {
			return false
		}
		if cp.Phase == "queued" && failedQueueHeld(state, task.Conversation) {
			return false
		}
		// A committed live run outranks queued inputs even when its successor
		// has a newer ID. Keep ID ordering within genuinely queued runs.
		var active ID
		for _, doc := range state.Documents {
			if doc.Scope != "conversation" || doc.Owner != task.Conversation || doc.Kind != "pi.live" || doc.Retired {
				continue
			}
			if run, ok := doc.Value["run"].(map[string]any); ok {
				if value, ok := exactNumber(run["task"]); ok && value.IsInt() {
					active = ID(value.Num().Uint64())
				}
			}
			break
		}
		if active != 0 && active != task.ID {
			if live, ok := state.Tasks[active]; ok && !terminalStatus(live.Status) {
				return false
			}
		}
		for _, other := range state.Tasks {
			if active == task.ID {
				continue
			}
			if other.Kind == task.Kind && other.Conversation == task.Conversation && other.ID < task.ID && !terminalStatus(other.Status) {
				return false
			}
		}
		if cp.Phase == "drain" && cp.AfterRun != nil {
			for _, id := range cp.AfterRunTasks {
				child, ok := state.Tasks[id]
				if !ok || !terminalStatus(child.Status) || s.invocations[id] != nil {
					return false
				}
			}
			return true
		}
		if cp.Phase == "compaction" {
			child, exists := state.Tasks[cp.Compaction]
			return exists && terminalStatus(child.Status) && s.invocations[child.ID] == nil && len(s.ownedLive(state, task.ID)) == 0
		}
		if cp.Phase == "tools" {
			children, err := s.toolRoundChildren(state, task, cp)
			if err != nil {
				return false
			}
			for _, child := range children {
				if !terminalStatus(child.Status) || s.invocations[child.ID] != nil {
					return false
				}
			}
			return len(s.ownedLive(state, task.ID)) == 0
		}
		return true
	}
	if privateBuiltinTask(task, "pi.tool") {
		parent, ok := state.Tasks[task.Owner]
		if !ok || parent.Kind != "pi.generation" {
			return false
		}
		var cp generationCheckpoint
		if fromObject(parent.Checkpoint, &cp, s.h.session.limits) != nil {
			return false
		}
		children, err := s.toolRoundChildren(state, parent, cp)
		if err != nil {
			return false
		}
		if !cp.Sequential && cp.ToolExecution == "parallel" {
			for _, child := range children {
				if child.ID == task.ID {
					return !taskAborted(task) || len(s.ownedLive(state, task.ID)) == 0
				}
			}
			return false
		}
		for _, child := range children {
			if terminalStatus(child.Status) && s.invocations[child.ID] == nil {
				continue
			}
			return child.ID == task.ID && (!taskAborted(task) || len(s.ownedLive(state, task.ID)) == 0)
		}
		return false
	}
	return task.Execution != nil && task.Execution.Native != nil
}
func (s *taskScheduler) reserve() ([]*TaskRuntime, error) { return s.reservePass(true) }
func (s *taskScheduler) reservePass(requireEnabled bool) ([]*TaskRuntime, error) {
	reservations := []*TaskRuntime{}
	var faultReports []*attributedReport // published only after decision adoption
	attempted := map[ID]bool{}
	// Preserve ticket owners across provisional reservation and adoption.
	attemptWaits := map[*taskWait]bool{}
	var attemptEpoch uint64
	_, err := s.h.session.taskCommit(context.Background(), func(tx *Tx) error {
		attemptEpoch = s.epoch.Load()
		tx.taskRollback = func(failure error) {
			// This callback belongs to Session's original admission. No wait
			// can observe a rejected provisional runtime before its removal.
			for id := range attempted {
				s.retryAfter[id] = attemptEpoch
			}
			for wait := range attemptWaits {
				s.signalWait(wait, failure)
			}
			for _, r := range reservations {
				if s.invocations[r.taskID] == r {
					delete(s.invocations, r.taskID)
					s.refreshIdleHost(r.taskID)
				}
				for wait := range s.waiters {
					if wait.claims[r.taskID] || wait.target == r.taskID {
						s.signalWait(wait, failure)
					}
				}
				r.ended.Store(true)
				s.active.Delete(r)
				close(r.done)
			}
			// Revalidate ALL surviving dependency registrations against the
			// unchanged confirmed state, including A -> held P -> pending B.
			if !errors.Is(failure, ErrPoisoned) {
				s.refreshBoundWaits(tx.state, false)
			}
		}
		if s.sealed.Load() || s.h.closing.Load() || requireEnabled && !s.enabled.Load() {
			return nil
		}
		if tx.state.retained != nil && tx.state.retained.native != nil && tx.state.retained.native.undecided == 0 && len(s.tickets) == 0 {
			return nil
		}
		// f9 scheduler1933: cutoff decisions precede registry access. A
		// blocked/failing snapshot must not prevent terminal cutoff cleanup.
		var snapshot TaskRegistrySnapshot
		snapshotTaken := false
		cancelPossible := mayCancelOwnedTasks(tx.state)
		for target := range s.tickets {
			task, ok := tx.state.Tasks[target]
			if !ok || !s.runnableWithCancellation(tx.state, task, cancelPossible) {
				s.failTicket(target, &InvocationWaitRequiresYield{Task: target})
			}
		}
		order := schedulerTaskIDs(tx.state)
		rotate := sort.Search(len(order), func(i int) bool { return order[i] > s.cursor })
		tryReserve := func(id ID, ticketed bool) (bool, error) {
			// One task transition per admission: later candidates cannot reject
			// an earlier valid prefix under persisted write/frame budgets. Its
			// adoption wakes the next pass, filling the unchanged capacity C.
			if len(tx.writes) > 0 || len(s.invocations) >= s.capacity() {
				return true, nil
			}
			task := tx.state.Tasks[id]
			if !s.runnableWithCancellation(tx.state, task, cancelPossible) {
				return false, nil
			}
			if (s.tickets[id] != nil) != ticketed {
				return false, nil
			}
			if !ticketed && len(s.invocations)+len(s.tickets) >= s.capacity() {
				return false, nil
			}
			attempted[id] = true
			for wait := range s.tickets[id] {
				attemptWaits[wait] = true
			}
			if task.Restarts > 0 && task.Restarts >= s.h.RestartLimit() && (taskAborted(task) || !selfLimitsRestarts(task)) {
				message := fmt.Sprintf("Task %d (%s) was cut off %d times without progress", task.ID, task.Kind, task.Restarts)
				if taskAborted(task) {
					message = fmt.Sprintf("Abort handler of task %d (%s) was cut off %d times", task.ID, task.Kind, task.Restarts)
				}
				cause := errors.New(message)
				outcome := TaskOutcome{Status: "faulted", Error: &TaskOutcomeError{Message: cause.Error(), Detail: &TaskValue{Present: true, Value: JSON{"reason": "restart_limit"}}}}
				var err error
				if task.Execution != nil && task.Execution.Native != nil {
					err = s.nativeDecision(tx, task, outcome)
				} else {
					err = s.builtinDecision(tx, task, outcome)
				}
				if err != nil {
					return false, err
				}
				s.failTicket(id, &InvocationWaitRequiresYield{Task: id})
				faultReports = append(faultReports, &attributedReport{cause: cause, info: taskReportInfo(task, TaskRegistrySnapshot{}, "task_faulted", "restart_limit")})
				return len(tx.writes) > 0, nil
			}
			if !snapshotTaken {
				var err error
				snapshot, err = s.h.options.Registry.taskSnapshot(tx.limits)
				if err != nil {
					return false, err
				}
				snapshotTaken = true
			}
			var definition *TaskDefinition
			if privateBuiltinTask(task, "pi.generation") {
				var cp generationCheckpoint
				if err := fromObject(task.Checkpoint, &cp, tx.limits); err != nil {
					return false, err
				}
				if cp.Phase != "queued" && cp.Phase != "prepare-next" && cp.Phase != "intent" && cp.Phase != "tools" && cp.Phase != "retry" && cp.Phase != "compaction" && cp.Phase != "poll" && cp.Phase != "finish" && cp.Phase != "drain" {
					s.failTicket(id, &InvocationWaitRequiresYield{Task: id})
					if err := s.builtinDecision(tx, task, TaskOutcome{Status: "orphaned", Reason: "missing_builtin_phase"}); err != nil {
						return false, err
					}
					return len(tx.writes) > 0, nil
				}
			}
			if task.Execution != nil && task.Execution.Native != nil {
				definition = snapshot.Task(task.Kind)
				if definition == nil || definition.Version() < task.Execution.Native.Version {
					s.failTicket(id, &InvocationWaitRequiresYield{Task: id})
					if taskAborted(task) && task.AbortReason != "restart" {
						reason := "missing_task"
						if definition != nil {
							reason = "task_too_old"
						}
						if err := s.orphan(tx, task, reason); err != nil {
							return false, err
						}
					}
					return len(tx.writes) > 0, nil
				}
				if s.failed[id] == definition {
					s.failTicket(id, &InvocationWaitRequiresYield{Task: id})
					if taskAborted(task) && task.AbortReason != "restart" {
						if err := s.orphan(tx, task, "migration_failed"); err != nil {
							return false, err
						}
					}
					return len(tx.writes) > 0, nil
				}
				if definition.Version() > task.Execution.Native.Version {
					if definition.options.Migrate == nil {
						s.failed[id] = definition
						s.h.session.refreshTaskGraphObservers()
						s.failures[id] = reject("missing task migration")
						s.reports = append(s.reports, &attributedReport{cause: s.failures[id], info: taskReportInfo(task, snapshot, "migration_failed", "")})
						s.failTicket(id, &InvocationWaitRequiresYield{Task: id})
						if taskAborted(task) && task.AbortReason != "restart" {
							if err := s.orphan(tx, task, "migration_failed"); err != nil {
								return false, err
							}
						}
						return len(tx.writes) > 0, nil
					}
					input, err := copyTaskValue(task.Execution.Native.Input, tx.limits)
					if err != nil {
						return false, err
					}
					checkpoint, err := copyTaskCheckpointValue(task.Execution.Native.State.Checkpoint, tx.limits)
					if err != nil {
						return false, err
					}
					nextInput, nextCheckpoint, err := callTaskMigration(definition, input.Value, checkpoint, task.Execution.Native.Version)
					if err == nil {
						trial, e := copyTask(task, tx.limits)
						if e != nil {
							err = e
						} else {
							trial.Execution.Native.Input = &TaskValue{Present: true, Value: nextInput}
							trial.Execution.Native.State.Checkpoint = nextCheckpoint
							trial.Execution.Native.Version = definition.Version()
							_, err = copyTask(trial, tx.limits)
							if err == nil {
								phase, _ := nextCheckpoint["phase"].(string)
								if definition.options.Phases[phase] == nil {
									err = reject("migrated phase unavailable")
								}
							}
						}
					}
					if err != nil {
						s.failed[id] = definition
						s.h.session.refreshTaskGraphObservers()
						s.failures[id] = err
						s.reports = append(s.reports, &attributedReport{cause: err, info: taskReportInfo(task, snapshot, "migration_failed", "")})
						s.failTicket(id, &InvocationWaitRequiresYield{Task: id})
						if taskAborted(task) && task.AbortReason != "restart" {
							if err := s.orphan(tx, task, "migration_failed"); err != nil {
								return false, err
							}
						}
						return len(tx.writes) > 0, nil
					}
					native := *task.Execution.Native
					task.Execution = &TaskExecution{Tag: nativeTaskTag, Native: &native}
					native.Input = &TaskValue{Present: true, Value: nextInput}
					native.State.Checkpoint = nextCheckpoint
					native.Version = definition.Version()
				}
			}
			owned, err := copyTask(task, tx.limits)
			if err != nil {
				return false, err
			}
			task = owned
			if task.Execution != nil && task.Execution.Native != nil {
				native := task.Execution.Native
				if !taskAborted(task) {
					switch task.Status {
					case "sleeping":
						reserveNativeSleepWake(native, s.h.session.now())
					case "waiting":
						ended := make([]ID, 0, len(native.State.On))
						for _, id := range native.State.On {
							if member, found := tx.state.Tasks[id]; found && terminalStatus(member.Status) {
								ended = append(ended, id)
							}
						}
						native.State.Wake = &WakeReason{Reason: "tasks", Ended: ended}
					}
				}
				native.State.Status = "running"
				native.State.On = nil
				native.State.Policy = ""
				native.State.Until = nil
				native.State.Signals = nil
			}
			task.Status = "running"
			if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
				return false, err
			}
			// Close first seals admission and stops invocation-owned watches,
			// then explicitly signals handlers and joins their actual return.
			// Inheriting life cancellation would signal before that stop order.
			ctx, cancel := context.WithCancel(context.WithoutCancel(s.h.life))
			runtime := &TaskRuntime{harness: s.h, taskID: id, conversation: task.Conversation, kind: task.Kind, context: ctx, cancel: cancel, registry: snapshot, definition: definition, reportExtension: snapshot.installer(task.Kind, definition), abortMode: taskAborted(task), done: make(chan struct{})}
			runtime.initTelemetry(task)
			delete(s.tickets, id)
			s.invocations[id] = runtime
			s.active.Store(runtime, struct{}{})
			if s.h.closing.Load() {
				runtime.requestClose()
			}
			s.refreshIdleHost(id)
			reservations = append(reservations, runtime)
			s.cursor = id
			return true, nil
		}
		for _, ticketed := range []bool{true, false} {
			if ticketed && len(s.tickets) == 0 {
				continue
			}
			for _, part := range [2][]ID{order[rotate:], order[:rotate]} {
				for _, id := range part {
					stop, err := tryReserve(id, ticketed)
					if err != nil {
						return err
					}
					if stop {
						return nil
					}
				}
			}
		}
		return nil
	})
	var reports []error
	s.h.session.taskBookkeeping(func() { reports = s.reports; s.reports = nil })
	if err != nil {
		// Rollback already ran before the Session line was released. Only host
		// cancellation/report delivery happens here, off-line.
		for _, r := range reservations {
			r.cancel()
		}
		for _, failure := range reports {
			s.report(failure)
		}
		return nil, err
	}
	for _, failure := range reports {
		s.report(failure)
	}
	for _, failure := range faultReports {
		s.report(failure)
	}
	return reservations, nil
}
func (s *taskScheduler) runBuiltin(runtime *TaskRuntime) {
	var task Task
	err := s.h.session.readTasks(context.Background(), func(state Snapshot) error {
		if s.sealed.Load() {
			return ErrClosed
		}
		current, ok := state.Tasks[runtime.taskID]
		if !ok {
			return ErrSealed
		}
		if !runtime.abortMode && (taskAborted(current) || taskBelowCancelled(state, current) || taskSelectedFailFastCancellation(state, current.ID)) {
			s.endOnLine(runtime)
			return ErrSealed
		}
		var err error
		task, err = copyTask(current, s.h.session.limits)
		return err
	})
	if err != nil {
		return
	}
	runtime.beginPhase(task.Checkpoint)
	if runtime.check() != nil || s.sealed.Load() || s.h.closing.Load() {
		return
	}
	if privateBuiltinTask(task, "pi.tool") {
		if err := s.h.executeTool(task, runtime); err != nil {
			var invalid *invalidToolResult
			if errors.As(err, &invalid) {
				decided := false
				_, faultErr := s.h.session.invocationCommit(context.Background(), task.ID, func(tx *Tx) error {
					current := tx.state.Tasks[task.ID]
					if s.sealed.Load() || taskAborted(current) || taskHasDecidedOutcome(current) || terminalStatus(current.Status) {
						return nil
					}
					if err := s.builtinDecision(tx, current, TaskOutcome{Status: "faulted", Error: &TaskOutcomeError{Message: invalid.reason}}); err != nil {
						return err
					}
					decided = true
					return nil
				})
				if faultErr != nil {
					runtime.admissionFailed = true
					runtime.reportError(faultErr)
				} else if decided {
					runtime.report(err, runtime.reportInfo("task_faulted", "threw"))
				}
				return
			}
			runtime.admissionFailed = true
			runtime.reportError(err)
			return
		}
	}
	if privateBuiltinTask(task, "pi.generation") {
		var cp generationCheckpoint
		if err := fromObject(task.Checkpoint, &cp, s.h.session.limits); err != nil {
			runtime.reportError(err)
			return
		}
		if err := s.h.runGenerationInvocation(runtime, task, cp); err != nil {
			var provider *generationProviderFault
			if errors.As(err, &provider) {
				decided := false
				_, faultErr := s.h.session.invocationCommit(context.Background(), task.ID, func(tx *Tx) error {
					current := tx.state.Tasks[task.ID]
					if taskAborted(current) || s.h.closing.Load() {
						return ErrSealed
					}
					if taskHasDecidedOutcome(current) || terminalStatus(current.Status) {
						return nil
					}
					if err := s.builtinDecision(tx, current, TaskOutcome{Status: "faulted", Error: &TaskOutcomeError{Message: provider.Error()}}); err != nil {
						return err
					}
					decided = true
					return nil
				})
				if faultErr != nil {
					runtime.admissionFailed = true
					runtime.reportError(faultErr)
				} else if decided {
					runtime.report(err, runtime.reportInfo("task_faulted", "threw"))
				}
				return
			}
			runtime.admissionFailed = true
			if !s.expectedGenerationStop(runtime, err) {
				runtime.reportError(err)
			}
			return
		}
	}
	// A successful built-in unit must either decide an outcome or make durable
	// progress. Uncaught corruption/no-progress is a SCHEDULER fault, not an
	// ordinary unavailable/interrupted tool error receipt.
	noProgress := false
	_, err = s.h.session.invocationCommit(context.Background(), runtime.taskID, func(tx *Tx) error {
		current, ok := tx.state.Tasks[runtime.taskID]
		if !ok || current.Status != "running" || taskHasDecidedOutcome(current) || taskAborted(current) || s.sealed.Load() || s.h.closing.Load() {
			return nil
		}
		before, e := ownJSONValue(task.Checkpoint, tx.limits)
		if e != nil {
			return e
		}
		after, e := ownJSONValue(current.Checkpoint, tx.limits)
		if e != nil {
			return e
		}
		if !equalDeltaJSON(before, after) {
			return nil
		}
		if err := s.builtinDecision(tx, current, TaskOutcome{Status: "faulted", Error: &TaskOutcomeError{Message: "builtin_no_progress"}}); err != nil {
			return err
		}
		noProgress = true
		return nil
	})
	if err != nil {
		runtime.admissionFailed = true
		runtime.reportError(err)
	} else if noProgress {
		runtime.report(reject("builtin_no_progress"), runtime.reportInfo("task_faulted", "threw"))
	}
}

// Normal abort/Close races can stop a built-in before its host work starts.
// Suppress only control-flow errors with a verified cancellation intent; genuine
// storage, provider and callback failures still reach OnReport.
func (s *taskScheduler) expectedGenerationStop(runtime *TaskRuntime, err error) bool {
	var rejected *StorageRejected
	control := errors.Is(err, context.Canceled) || errors.Is(err, ErrSealed) || errors.Is(err, ErrClosed) ||
		(errors.As(err, &rejected) && rejected.Reason == "generation aborted")
	if !control {
		return false
	}
	if s.sealed.Load() || s.h.closing.Load() || runtime.context.Err() != nil || runtime.ended.Load() {
		return true
	}
	stopped := false
	_ = s.h.session.readTasks(context.Background(), func(state Snapshot) error {
		current, ok := state.Tasks[runtime.taskID]
		stopped = !ok || taskAborted(current) || taskBelowCancelled(state, current) || taskSelectedFailFastCancellation(state, current.ID)
		return nil
	})
	return stopped
}

func (s *taskScheduler) run(runtime *TaskRuntime) {
	runtime.activeInvocation(1)
	defer func() {
		runtime.finishPhase()
		runtime.activeInvocation(-1)
		var watches []*DocumentWatch
		s.h.session.taskBookkeeping(func() { runtime.ended.Store(true); watches = runtime.takeWatches() })
		// Stop invocation-owned watches before cancelling their acquisition
		// context, so normal host return has a deterministic stopped reason.
		for _, watch := range watches {
			watch.Stop()
		}
		runtime.cancel()
		runtime.joinPhaseAgent()
		s.h.session.taskBookkeeping(func() {
			if s.invocations[runtime.taskID] == runtime {
				delete(s.invocations, runtime.taskID)
				s.refreshIdleHost(runtime.taskID)
			}
			s.h.session.expireContextRanges()
			if runtime.admissionFailed {
				s.retryAfter[runtime.taskID] = runtime.admissionEpoch
			} else {
				delete(s.retryAfter, runtime.taskID)
				s.epoch.Add(1) // genuine successful host return frees dependency work
			}
			// Release and frontier re-ticketing share ONE line admission. Cleanup
			// precedes the optional read: poison never loses the actual host join.
			state, published, err := s.h.session.taskSnapshotView(context.Background())
			if err == nil && !s.sealed.Load() {
				s.refreshBoundWaits(state, published)
			}
			s.notifyWaiters(err)
			// Close observes both the actual return AND completed line bookkeeping.
			s.active.Delete(runtime)
			close(runtime.done)
		})
		s.h.notify()
		if !s.h.closing.Load() {
			s.kick()
		}
	}()
	if s.sealed.Load() || s.h.closing.Load() {
		return
	}
	if runtime.definition == nil {
		s.runBuiltin(runtime)
		return
	}
	var previous any
	var handlerError error
	for {
		var task TaskRecord
		var proceed bool
		var handoverReport error
		var faultReport error
		_, err := s.h.session.invocationCommit(context.Background(), runtime.taskID, func(tx *Tx) error {
			raw, ok := tx.state.Tasks[runtime.taskID]
			if !ok || s.sealed.Load() || runtime.ended.Load() || raw.Status != "running" {
				s.endOnLine(runtime)
				return nil
			}
			view, err := CanonicalTask(raw, tx.limits)
			if err != nil {
				return err
			}
			task = view
			if !runtime.abortMode && (view.AbortRequested || taskBelowCancelled(tx.state, raw) || taskSelectedFailFastCancellation(tx.state, raw.ID)) {
				// Confirmed cascade intent wins at every phase boundary, even
				// before this task's bounded mark prefix is adopted. End/join;
				// reconcile commits the mark before a fresh abort reservation.
				s.endOnLine(runtime)
				return nil
			}
			if previous != nil {
				if handlerError != nil {
					if !errors.Is(handlerError, ErrClosed) {
						faultReport = handlerError
					}
					return s.fault(tx, raw, handlerError)
				}
				if runtime.abortMode {
					faultReport = fmt.Errorf("Abort handler of task %d returned without a terminal outcome", raw.ID)
					return s.fault(tx, raw, faultReport)
				}
				before, err := ownJSONValue(previous, tx.limits)
				if err != nil {
					return err
				}
				after, err := ownJSONValue(view.State.Checkpoint, tx.limits)
				if err != nil {
					return err
				}
				if equalDeltaJSON(before, after) {
					faultReport = fmt.Errorf("Task %s phase %s returned without durable progress", raw.Kind, taskCheckpointMap(previous)["phase"])
					return s.fault(tx, raw, faultReport)
				}
				snapshot, err := s.h.options.Registry.taskSnapshot(tx.limits)
				if err != nil {
					return err
				}
				next := snapshot.Task(raw.Kind)
				if next != runtime.definition && next != nil && (next.Version() == view.Version || next.Version() > view.Version && next.options.Migrate != nil) {
					owned, err := copyTask(raw, tx.limits)
					if err != nil {
						return err
					}
					raw = owned
					raw.Status = "pending"
					raw.Execution.Native.State.Status = "pending"
					tx.taskStops = append(tx.taskStops, taskStop{runtime: runtime})
					return tx.stage(Write{Op: "put-task", Task: &raw})
				}
				if next != runtime.definition && (!runtime.handoverReported || runtime.handoverToken != next) {
					code := "incompatible_task"
					if next == nil {
						code = "missing_task"
					}
					handoverReport = &attributedReport{cause: reject(code), info: runtime.reportInfo("task_outdated", code), ctx: runtime.context}
					runtime.handoverReported = true
					runtime.handoverToken = next
				} else if next == runtime.definition {
					runtime.handoverReported = false
					runtime.handoverToken = nil
				}
				runtime.phaseMu.Lock()
				runtime.publishAgentPhaseLocked(snapshot)
				runtime.phaseMu.Unlock()
			}
			proceed = true
			return nil
		})
		// Reports never run under Session/Registry locks. One retained resolved
		// token suppresses repeated boundaries without retaining a token history.
		if handoverReport != nil {
			s.report(handoverReport)
		}
		if err != nil {
			runtime.admissionFailed = true
			runtime.reportError(err)
			return
		}
		if faultReport != nil {
			runtime.report(faultReport, runtime.reportInfo("task_faulted", "threw"))
		}
		runtime.finishPhase()
		if !proceed || s.sealed.Load() || s.h.closing.Load() || runtime.ended.Load() {
			return
		}
		previous, _ = copyTaskCheckpointValue(task.State.Checkpoint, s.h.session.limits)
		checkpoint := taskCheckpointMap(task.State.Checkpoint)
		phase, _ := checkpoint["phase"].(string)
		handler := runtime.definition.options.Phases[phase]
		if runtime.abortMode {
			handler = runtime.definition.options.Abort
		}
		runtime.beginPhase(checkpoint)
		if runtime.check() != nil || s.sealed.Load() || s.h.closing.Load() {
			return
		}
		if handler == nil {
			handlerError = reject("task phase unavailable")
		} else {
			handlerError = callTaskPhase(handler, runtime.context, task, runtime)
		}
		runtime.joinPhaseAgent()
	}
}
func callTaskMigration(def *TaskDefinition, input any, checkpoint any, version uint64) (value any, next JSON, err error) {
	defer func() {
		if recover() != nil {
			err = reject("task migration panic")
		}
	}()
	return def.options.Migrate(input, checkpoint, version)
}

func callTaskPhase(handler TaskPhase, ctx context.Context, task TaskRecord, runtime *TaskRuntime) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("%v", value)
		}
	}()
	return handler(ctx, task, runtime)
}

// nativeBlockedReason is a pure fit of an already captured definition snapshot.
// Unknown migration results remain reservation work; no host code runs here.
func (s *taskScheduler) nativeBlockedReason(task Task, snapshot TaskRegistrySnapshot) string {
	if task.Execution == nil || task.Execution.Native == nil {
		return ""
	}
	if reason := s.definitionBlockedReason(task.ID, task.Kind, task.Execution.Native.Version, snapshot); reason != "" {
		return reason
	}
	return ""
}

func (s *taskScheduler) definitionBlockedReason(id ID, kind string, version uint64, snapshot TaskRegistrySnapshot) string {
	definition := snapshot.Task(kind)
	if definition == nil {
		return "missing_task"
	}
	if definition.Version() < version {
		return "task_too_old"
	}
	if s.failed[id] == definition || definition.Version() > version && definition.options.Migrate == nil {
		return "migration_failed"
	}
	return ""
}

// A marked native task without a usable definition can settle at admission
// if it has no invocation or live owned work to drain.
func (s *taskScheduler) orphanBlockedAbort(tx *Tx, task Task) (bool, error) {
	if task.Execution == nil || task.Execution.Native == nil || taskHasDecidedOutcome(task) || s.invocations[task.ID] != nil || len(s.ownedLive(tx.state, task.ID)) != 0 {
		return false, nil
	}
	snapshot, err := s.h.options.Registry.taskSnapshot(tx.limits)
	if err != nil {
		return false, err
	}
	if reason := s.nativeBlockedReason(task, snapshot); reason != "" {
		return true, s.orphan(tx, task, reason)
	}
	return false, nil
}

func (s *taskScheduler) orphan(tx *Tx, task Task, reason string) error {
	owned, err := copyTask(task, tx.limits)
	if err != nil {
		return err
	}
	task = owned
	outcome := TaskOutcome{Status: "orphaned", Reason: reason}
	if task.Execution == nil || task.Execution.Native == nil {
		return reject("orphan generic task envelope missing")
	}
	return s.nativeDecision(tx, task, outcome)
}

func (s *taskScheduler) fault(tx *Tx, task Task, err error) error {
	if errors.Is(err, ErrClosed) {
		return nil
	}
	return s.nativeDecision(tx, task, TaskOutcome{Status: "faulted", Error: &TaskOutcomeError{Message: err.Error()}})
}
func (s *taskScheduler) nativeDecision(tx *Tx, task Task, outcome TaskOutcome) error {
	owned, e := copyTask(task, tx.limits)
	if e != nil {
		return e
	}
	task = owned
	native := *task.Execution.Native
	native.State = TaskState{Status: "terminal", Outcome: &outcome}
	native.Memos = nil
	task.Restarts = 0
	task.Execution = &TaskExecution{Tag: nativeTaskTag, Native: &native}
	task.Status = "failed"
	candidate := tx.state
	if len(tx.writes) > 0 {
		candidate, e = tx.current()
		if e != nil {
			return e
		}
	}
	if s.hasOwnedWork(candidate, task.ID) {
		task.Status = "completing"
		native.State.Status = "completing"
	}
	runtime := s.invocations[task.ID]
	if runtime != nil {
		tx.taskStops = append(tx.taskStops, taskStop{runtime: runtime})
	}
	if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
		return err
	}
	if task.Status != "completing" {
		return canonicalSchedulerOutcome(tx, task, outcome)
	}
	return nil
}
func taskAborted(task Task) bool {
	if task.Execution != nil {
		if task.Execution.Native != nil && task.Execution.Native.AbortRequested {
			return true
		}
		if task.Execution.Builtin != nil && task.Execution.Builtin.AbortRequested {
			return true
		}
	}
	aborted, _ := task.Checkpoint["abort"].(bool)
	return aborted
}

// effectiveTaskOwner crosses a conversation boundary when the task has no
// direct task owner. Background tasks terminate downward ownership traversal.
func effectiveTaskOwner(state Snapshot, task Task) ID {
	if task.Owner != 0 {
		return task.Owner
	}
	return state.Conversations[task.Conversation].Owner
}

func taskOwnedLive(state Snapshot, owner ID) []ID {
	return collectOwnedLive(state, owner, nil)
}

func collectOwnedLive(state Snapshot, owner ID, invocations map[ID]*TaskRuntime) []ID {
	children := make(map[ID][]ID)
	for id, task := range state.Tasks {
		if !taskBackground(task) {
			parent := effectiveTaskOwner(state, task)
			_, exists := state.Tasks[parent]
			if parent != 0 && (parent == owner || exists) {
				children[parent] = append(children[parent], id)
			}
		}
	}
	result := []ID{}
	seen := map[ID]bool{owner: true}
	stack := children[owner]
	for len(stack) != 0 {
		top := len(stack) - 1
		id := stack[top]
		stack = stack[:top]
		if seen[id] {
			continue
		}
		seen[id] = true
		if !terminalStatus(state.Tasks[id].Status) || invocations[id] != nil {
			result = append(result, id)
		}
		stack = append(stack, children[id]...)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

// liveWorkOwners answers all boolean hold checks in one walk. A marked task
// already has a known active branch, so later walks stop when they reach it.
func (s *taskScheduler) liveWorkOwners(state Snapshot) map[ID]bool {
	owners := make(map[ID]bool)
	for id, task := range state.Tasks {
		if terminalStatus(task.Status) && s.invocations[id] == nil {
			continue
		}
		for current := task; current.ID != 0 && !taskBackground(current); {
			parent := effectiveTaskOwner(state, current)
			if parent == 0 || parent == id || owners[parent] {
				break
			}
			owners[parent] = true
			current = state.Tasks[parent]
		}
	}
	return owners
}

func taskCanCancelOwnedWork(task Task) bool {
	return !terminalStatus(task.Status) && (taskAborted(task) || taskFailedOutcome(task) ||
		task.Execution != nil && task.Execution.Native != nil && task.Execution.Native.State.Status == "waiting" && task.Execution.Native.State.Policy == "failFast")
}

func mayCancelOwnedTasks(state Snapshot) bool {
	if state.retained != nil && state.retained.native != nil {
		return state.retained.native.cancelSources != 0
	}
	for _, task := range state.Tasks {
		if taskCanCancelOwnedWork(task) {
			return true
		}
	}
	return false
}

func taskBelowCancelled(state Snapshot, task Task) bool {
	if taskBackground(task) || !mayCancelOwnedTasks(state) {
		return false
	}
	return taskBelowCancelledPossible(state, task)
}

func taskBelowCancelledPossible(state Snapshot, task Task) bool {
	if taskBackground(task) {
		return false
	}
	// Also derive selected-ancestor intent for conversation-only probes used
	// by queued input withdrawal, before bounded marks reach their owners.
	if taskInheritedSelectedFailFastCancellation(state, task) {
		return true
	}
	owners, err := taskOwnerChain(state, task)
	if err != nil {
		return false
	}
	// Walk in order so an unmarked background owner stops ordinary traversal.
	current := task
	seen := map[ID]bool{}
	for {
		id := current.Owner
		if id == 0 {
			id = state.Conversations[current.Conversation].Owner
		}
		if id == 0 || seen[id] {
			return false
		}
		seen[id] = true
		parent := state.Tasks[id]
		if !terminalStatus(parent.Status) && (taskAborted(parent) || taskFailedOutcome(parent)) {
			return true
		}
		if taskBackground(parent) {
			return false
		}
		current = parent
		_ = owners
	}
}

// Direct selection remains distinct from inheritance: a selected member may
// itself be a background task, but ordinary descendants must stop at an
// unselected background or terminal owner. No provisional marks/signals occur.
func taskSelectedFailFastCancellation(state Snapshot, id ID) bool {
	candidate, exists := state.Tasks[id]
	return exists && mayCancelOwnedTasks(state) && taskInheritedSelectedFailFastCancellation(state, candidate)
}

func taskInheritedSelectedFailFastCancellation(state Snapshot, candidate Task) bool {
	if terminalStatus(candidate.Status) {
		return false
	}
	if candidate.ID != 0 && taskDirectSelectedFailFastCancellation(state, candidate.ID) {
		return true
	}
	if taskBackground(candidate) {
		return false
	}
	current := candidate
	seen := map[ID]bool{candidate.ID: true}
	for {
		owner := current.Owner
		if owner == 0 {
			owner = state.Conversations[current.Conversation].Owner
		}
		if owner == 0 || seen[owner] {
			return false
		}
		seen[owner] = true
		parent, exists := state.Tasks[owner]
		if !exists || terminalStatus(parent.Status) {
			return false
		}
		if taskDirectSelectedFailFastCancellation(state, owner) {
			return true
		}
		if taskBackground(parent) {
			return false
		}
		current = parent
	}
}

func taskDirectSelectedFailFastCancellation(state Snapshot, id ID) bool {
	candidate, exists := state.Tasks[id]
	if !exists || terminalStatus(candidate.Status) {
		return false
	}
	for _, parent := range state.Tasks {
		if parent.Execution == nil || parent.Execution.Native == nil || parent.Execution.Native.State.Status != "waiting" || parent.Execution.Native.State.Policy != "failFast" {
			continue
		}
		on := parent.Execution.Native.State.On
		selected, failed := false, false
		for _, member := range on {
			if member == id {
				selected = true
			}
			t := state.Tasks[member]
			if taskFailedOutcome(t) || terminalStatus(t.Status) && t.Status != "done" {
				failed = true
			}
		}
		if selected && failed && !taskFailedOutcome(state.Tasks[id]) {
			return true
		}
	}
	return false
}
func taskFailedOutcome(task Task) bool {
	if !taskHasDecidedOutcome(task) {
		return false
	}
	if task.Execution.Native != nil {
		return task.Execution.Native.State.Outcome.Status != "completed"
	}
	return task.Execution.Builtin.Hold.Outcome.Status != "completed"
}
func (s *taskScheduler) prepareTaskWrites(tx *Tx) error {
	if len(tx.writes) == 0 {
		return nil
	}
	// Waiting transitions also need source-equivalent cycle admission. Ordinary
	// progress/document admissions do not need another full candidate replay.
	terminal := false
	waiting := false
	for _, write := range tx.writes {
		if write.Task != nil && write.Task.Execution != nil && terminalStatus(write.Task.Status) {
			terminal = true
		}
		if write.Task != nil && write.Task.Execution != nil && write.Task.Execution.Native != nil && write.Task.Execution.Native.State.Status == "waiting" {
			waiting = true
		}
	}
	if !terminal && !waiting {
		return nil
	}
	// Hold selection occurs in the deciding adapter BEFORE its task is staged.
	// Never append terminal->completing over a terminal provisional candidate.
	candidate, err := tx.current()
	if err != nil {
		return err
	}
	checked := make(map[ID]bool)
	for _, write := range tx.writes {
		if write.Task != nil && !checked[write.Task.ID] {
			checked[write.Task.ID] = true
			task := candidate.Tasks[write.Task.ID]
			if task.Execution != nil && task.Execution.Native != nil && task.Execution.Native.State.Status == "waiting" {
				if err := validateTaskReferences(candidate, task, tx.limits); err != nil {
					return err
				}
				var cycle []ID
				if !taskAborted(task) {
					cycle = persistedWaitCycle(candidate, task.ID, task.Execution.Native.State.On)
				}
				if len(cycle) > 0 {
					parts := []string{fmt.Sprint(task.ID)}
					for _, id := range cycle {
						parts = append(parts, fmt.Sprint(id))
					}
					return reject("Task " + fmt.Sprint(task.ID) + " cannot wait on " + fmt.Sprint(cycle[0]) + ": " + strings.Join(parts, " -> ") + " is a wait cycle")
				}
			}
		}
		if write.Task != nil && write.Task.Execution != nil && terminalStatus(write.Task.Status) && s.hasOwnedWork(candidate, write.Task.ID) {
			return reject("terminal task still owns live work")
		}
	}
	return nil
}
func schedulerTaskIDs(state Snapshot) []ID {
	if state.retained != nil && state.retained.native != nil {
		return state.retained.native.ids
	}
	return ids(state.Tasks)
}

func (s *taskScheduler) hasOwnedWork(state Snapshot, owner ID) bool {
	if state.retained == nil || state.retained.native == nil {
		return len(s.ownedLive(state, owner)) != 0
	}
	index := state.retained.native
	if index.branches(owner) != 0 {
		return true
	}
	// The persisted status can be terminal before its host has joined.
	for id := range s.invocations {
		if id == owner || !terminalStatus(state.Tasks[id].Status) {
			continue
		}
		for parent := index.parents[id]; parent != 0; parent = index.parents[parent] {
			if parent == owner {
				return true
			}
		}
	}
	return false
}

func (s *taskScheduler) ownedLive(state Snapshot, owner ID) []ID {
	return collectOwnedLive(state, owner, s.invocations)
}

type taskWait struct {
	signal    chan struct{}
	failure   error
	target    ID
	targets   []ID // all dependency edges in one bounded idle registration
	binding   *TaskRuntime
	claims    map[ID]bool
	idleScope *ID
}

func (s *taskScheduler) signalWait(wait *taskWait, err error) {
	if err != nil {
		if wait.failure == nil {
			wait.failure = err
		}
		// Reject the WHOLE registration while still on its original line.
		// Other healthy callers retain shared tickets; adopted tasks are untouched.
		s.releaseWaitClaims(wait)
		delete(s.waiters, wait)
	}
	select {
	case wait.signal <- struct{}{}:
	default:
	}
}
func (s *taskScheduler) notifyWaiters(err error) {
	for wait := range s.waiters {
		s.signalWait(wait, err)
	}
}
func (s *taskScheduler) failTicket(target ID, err error) {
	claims := s.tickets[target]
	delete(s.tickets, target)
	for wait := range claims {
		s.signalWait(wait, err)
	}
}

type taskStop struct {
	runtime *TaskRuntime
	watches []*DocumentWatch
}

func (s *taskScheduler) endOnLine(r *TaskRuntime) {
	if r.ended.Swap(true) {
		return
	}
	stop := taskStop{runtime: r, watches: r.takeWatches()}
	for wait := range s.waiters {
		if wait.binding == r {
			s.signalWait(wait, ErrSealed)
			s.releaseWaitClaims(wait)
		}
	}
	s.stopMu.Lock()
	s.stops = append(s.stops, stop)
	s.stopMu.Unlock()
}
func (s *taskScheduler) dispatchStops() {
	s.stopMu.Lock()
	stops := s.stops
	s.stops = nil
	s.stopMu.Unlock()
	for _, stop := range stops {
		for _, watch := range stop.watches {
			watch.Stop()
		}
		stop.runtime.stopTimers()
		stop.runtime.cancel()
	}
}
func (s *taskScheduler) adopt(seq uint64, tx *Tx) {
	updateSleeping := s.wakeSleeping != nil && s.wakeSleepingSeq+1 == seq && tx.taskAdoptState != nil
	if s.wakeSleeping != nil && !updateSleeping {
		// Private receipt adoption or a skipped image must rebuild before use.
		s.wakeSleeping = nil
	}
	for _, stop := range tx.taskStops {
		s.endOnLine(stop.runtime)
	}
	// End capabilities against the ADOPTED lifetime before refreshing dependency
	// frontiers. A newly waiting/held invocation still owns its host permit, but
	// is no longer independent running work that can satisfy a bound wait.
	// Mark cancellation is dispatched off-line, never inline.
	for _, write := range tx.writes {
		if write.Task != nil {
			if !parkedAtToolGate(*write.Task) {
				delete(s.gatePublication, write.Task.ID)
			} else if tx.byTask == write.Task.ID && tx.toolGatePublication != nil {
				if s.gatePublication == nil {
					s.gatePublication = make(map[ID]uint64)
				}
				s.gatePublication[write.Task.ID] = *tx.toolGatePublication
			}
			if updateSleeping {
				// Read the final adopted record, not an intermediate write or a
				// caller-owned checkpoint. Repeated writes to one ID are harmless.
				task, ok := tx.taskAdoptState.Tasks[write.Task.ID]
				if ok && task.Status == "sleeping" {
					s.wakeSleeping[task.ID] = task
				} else {
					delete(s.wakeSleeping, write.Task.ID)
				}
			}
			if taskAborted(*write.Task) && !taskAborted(tx.state.Tasks[write.Task.ID]) {
				s.epoch.Add(1)
				delete(s.retryAfter, write.Task.ID)
			}
			if terminalStatus(write.Task.Status) {
				delete(s.failed, write.Task.ID)
				delete(s.failures, write.Task.ID)
				delete(s.retryAfter, write.Task.ID)
			}
			if r := s.invocations[write.Task.ID]; r != nil {
				if taskAborted(*write.Task) && !r.abortMode {
					r.marked.Store(true)
					if r.definition == nil {
						s.endOnLine(r)
					} else {
						// A native mark rejects writes immediately, but reads remain
						// available until the actual host returns. Keep its permit;
						// cancellation never invents an invocation end.
						s.stopMu.Lock()
						s.stops = append(s.stops, taskStop{runtime: r})
						s.stopMu.Unlock()
					}
				}
				if terminalStatus(write.Task.Status) {
					delete(s.failed, write.Task.ID)
					delete(s.failures, write.Task.ID)
				}
				if terminalStatus(write.Task.Status) || taskHasDecidedOutcome(*write.Task) || write.Task.Status == "waiting" || write.Task.Status == "sleeping" {
					s.endOnLine(r)
				}
			}
		}
	}
	if updateSleeping {
		s.wakeSleepingSeq = seq
	}
	if len(tx.writes) > 0 {
		if tx.externalTaskCommit {
			s.epoch.Add(1)
		}
		if tx.taskAdoptState != nil {
			// taskAdoptState is assigned from the adopted logical image: a
			// receipted commit or eligible runtime document-only memory progress.
			s.refreshBoundWaits(*tx.taskAdoptState, s.h.session.hasNativeReadImage())
		}
		s.notifyWaiters(nil)
		s.h.notifySubmissionWaiters(tx)
		s.kick()
	}
}

var errTaskPassAwaitingWake = errors.New("durable: internal scheduling pass awaits genuine wake")

func (s *taskScheduler) reconcile() error { return s.reconcilePass(false) }
func (s *taskScheduler) reconcilePass(requireEnabled bool) error {
	cancels := []context.CancelFunc{}
	var attemptEpoch uint64
	var retryAtAdmission *uint64
	_, err := s.h.session.taskCommit(context.Background(), func(tx *Tx) error {
		retryAtAdmission = s.reconcileRetry
		attemptEpoch = s.epoch.Load()
		tx.taskRollback = func(failure error) {
			if !errors.Is(failure, errTaskPassAwaitingWake) {
				epoch := attemptEpoch
				s.reconcileRetry = &epoch
			}
		}
		if s.reconcileRetry != nil && attemptEpoch <= *s.reconcileRetry {
			return errTaskPassAwaitingWake
		}
		if s.sealed.Load() || requireEnabled && !s.enabled.Load() {
			return nil
		}
		// A genuine pass must expire process-local idle ranges even when it
		// stages no writes and never reaches the publication settlement hook.
		s.h.session.expireContextRanges()
		state := tx.state
		// Restart abandonment is durably marked before reservation/effects. Newly
		// created disposable tasks are not in this Open-time set.
		for _, id := range ids(s.abandoned) {
			task, ok := state.Tasks[id]
			if !ok || terminalStatus(task.Status) {
				delete(s.abandoned, id)
				continue
			}
			if !taskAborted(task) {
				task = markTask(task)
				task.AbortReason = "restart"
				return tx.stage(Write{Op: "put-task", Task: &task})
			}
			delete(s.abandoned, id)
		}
		// Withdraw one indivisible queued-input unit before cascading marks:
		// generation+submission+inbox must never be partially admitted. A unit
		// larger than configured budgets rejects explicitly, not split apart.
		if err := s.h.withdrawScopedInputBatch(tx, 0, false, map[ID]bool{}, true); err != nil {
			return err
		}
		if len(tx.writes) > 0 {
			return nil
		}
		// Mark unmarked descendants before replacing the reason of an already
		// restart-marked owner. A descendant's first cascade mark must observe
		// its nearest cancelling owner, not a rewrite inherited later from that
		// owner's explicit ancestor.
		if mayCancelOwnedTasks(state) {
			for _, id := range schedulerTaskIDs(state) {
				task := state.Tasks[id]
				if terminalStatus(task.Status) || taskAborted(task) || !taskBelowCancelledPossible(state, task) {
					continue
				}
				task = markTask(task)
				// A same-pass failFast selection is explicit cancellation, not a
				// restart inheritance. It must win even while an abandoned owner
				// still supplies a restart reason.
				if !taskSelectedFailFastCancellation(state, task.ID) {
					task.AbortReason = restartCascadeReason(state, task)
				}
				if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
					return err
				}
				return nil // next adoption continues the bounded cascade
			}
			for _, id := range schedulerTaskIDs(state) {
				task := state.Tasks[id]
				if terminalStatus(task.Status) {
					continue
				}
				// Explicit owner intent supersedes a restart-only mark after all
				// unmarked descendants have inherited that nearest restart reason.
				if task.AbortReason == "restart" && taskBelowCancelled(state, task) && restartCascadeReason(state, task) == "" {
					task = markTask(task)
					task.AbortReason = ""
					if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
						return err
					}
					return nil
				}
				if taskAborted(task) {
					if r := s.invocations[id]; r != nil && !r.abortMode {
						cancels = append(cancels, r.cancel)
					}
				}
				if task.Execution != nil && task.Execution.Native != nil && task.Execution.Native.State.Status == "waiting" && task.Execution.Native.State.Policy == "failFast" {
					members := task.Execution.Native.State.On
					failed := false
					for _, member := range members {
						if taskFailedOutcome(state.Tasks[member]) || terminalStatus(state.Tasks[member].Status) && state.Tasks[member].Status != "done" {
							failed = true
						}
					}
					if failed {
						for _, member := range members {
							child := state.Tasks[member]
							if !terminalStatus(child.Status) && !taskFailedOutcome(child) && !taskAborted(child) {
								child = markTask(child)
								if err := tx.stage(Write{Op: "put-task", Task: &child}); err != nil {
									return err
								}
								return nil // selected surviving siblings marked on next pass
							}
						}
					}
				}
			}
		}
		// Mark/withdraw prefixes have already returned for adoption. No later
		// final cleanup may reject earlier independent cascade work.
		// One bottom-up terminal transition per pass, including owned conversations.
		{
			candidate, err := tx.current()
			if err != nil && len(tx.writes) > 0 {
				return err
			}
			if len(tx.writes) == 0 {
				candidate = state
			}
			var holds map[ID]bool
			indexed := candidate.retained != nil && candidate.retained.native != nil
			if indexed && candidate.retained.native.readyHolds == 0 {
				return nil
			}
			for _, id := range schedulerTaskIDs(candidate) {
				current := candidate.Tasks[id]
				if current.Status != "completing" || !taskHasDecidedOutcome(current) || s.invocations[id] != nil {
					continue
				}
				if !indexed && holds == nil {
					holds = s.liveWorkOwners(candidate)
				}
				if holds[id] || indexed && s.hasOwnedWork(candidate, id) {
					continue
				}
				task, err := copyTask(current, tx.limits)
				if err != nil {
					return err
				}
				if task.Execution.Native != nil {
					task.Status = outcomeRawStatus(task.Execution.Native.State.Outcome)
					task.Execution.Native.State.Status = "terminal"
					if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
						return err
					}
					if err := canonicalSchedulerOutcome(tx, task, *task.Execution.Native.State.Outcome); err != nil {
						return err
					}
				} else {
					if err := s.h.finalizeBuiltinHold(tx, task); err != nil {
						return err
					}
				}
				// A terminal+all-task-document retirement is one indivisible
				// transition. Adopt it alone; later passes continue bottom-up.
				return nil
			}
		}
		return nil
	})
	s.h.session.taskBookkeeping(func() {
		if err == nil && s.reconcileRetry == retryAtAdmission {
			// Do not clear a newer failed pass that adopted its barrier after
			// this successful pass released the Session line.
			s.reconcileRetry = nil
		} // Failure barrier was installed before the original Session.leave.
	})
	if err == nil {
		for _, cancel := range cancels {
			cancel()
		}
	}
	return err
}
func markTask(task Task) Task {
	task.Restarts = 0
	task.AbortReason = "" // explicit cancellation supersedes restart-only intent
	if task.Execution != nil && task.Execution.Native != nil {
		native := *task.Execution.Native
		native.AbortRequested = true
		execution := *task.Execution
		execution.Native = &native
		task.Execution = &execution
	} else {
		checkpoint := make(JSON, len(task.Checkpoint)+1)
		for k, v := range task.Checkpoint {
			checkpoint[k] = v
		}
		checkpoint["abort"] = true
		task.Checkpoint = checkpoint
		if task.Execution != nil {
			builtin := *task.Execution.Builtin
			builtin.AbortRequested = true
			execution := *task.Execution
			execution.Builtin = &builtin
			task.Execution = &execution
		}
	}
	return task
}

// A bound wait claims every unreserved eligible frontier permit atomically.
// This is re-evaluated at each adopted state change, including a formerly
// running target becoming waiting/completing. Partial claims never survive.
func (s *taskScheduler) admitBoundWait(state Snapshot, wait *taskWait, id ID) error {
	return s.admitBoundTargets(state, wait, []ID{id})
}

func (s *taskScheduler) admitBoundTargets(state Snapshot, wait *taskWait, targets []ID) error {
	// Remove only this registration's old claims before planning the WHOLE new
	// frontier. No partial claim is ever published, even on failed refresh.
	s.releaseWaitClaims(wait)
	caller := wait.binding
	id := wait.target
	if id == caller.taskID {
		return &InvocationWaitRequiresYield{Task: id}
	}
	owners, err := taskOwnerChain(state, state.Tasks[caller.taskID])
	if err != nil {
		return err
	}
	if owners[id] {
		return &InvocationWaitRequiresYield{Task: id}
	}
	if !s.waiters[wait] && len(s.waiters) >= s.h.session.limits.MaxPage {
		return reject("task waiter capacity")
	}
	for _, target := range targets {
		if s.boundWaitCycle(state, caller.taskID, target, map[ID]bool{}) {
			return &InvocationWaitRequiresYield{Task: target}
		}
	}
	snapshot, err := s.h.options.Registry.taskSnapshot(s.h.session.limits)
	if err != nil {
		return err
	}
	needed := map[ID]bool{}
	claimsNeeded := map[ID]bool{}
	visiting := map[ID]bool{}
	var visit func(ID) error
	visit = func(targetID ID) error {
		if targetID == caller.taskID || owners[targetID] || visiting[targetID] {
			return &InvocationWaitRequiresYield{Task: id}
		}
		task, ok := state.Tasks[targetID]
		if !ok {
			return reject("unknown task")
		}
		if terminalStatus(task.Status) {
			return nil
		}
		visiting[targetID] = true
		defer delete(visiting, targetID)
		if runtime := s.invocations[targetID]; runtime != nil && !runtime.ended.Load() && task.Status == "running" && !taskHasDecidedOutcome(task) && !taskAborted(task) {
			if s.boundWaitCycle(state, caller.taskID, targetID, map[ID]bool{}) {
				return &InvocationWaitRequiresYield{Task: id}
			}
			return nil
		}
		if taskHasDecidedOutcome(task) {
			for _, child := range s.ownedLive(state, targetID) {
				if err := visit(child); err != nil {
					return err
				}
			}
			return nil
		}
		if privateBuiltinTask(task, "pi.generation") {
			var cp generationCheckpoint
			if err := fromObject(task.Checkpoint, &cp, s.h.session.limits); err != nil {
				return err
			}
			if cp.Phase == "tools" {
				children, err := s.toolRoundChildren(state, task, cp)
				if err != nil {
					return err
				}
				for _, child := range children {
					if !terminalStatus(child.Status) || s.invocations[child.ID] != nil {
						return visit(child.ID)
					}
				}
				if owned := s.ownedLive(state, targetID); len(owned) > 0 {
					for _, child := range owned {
						if err := visit(child); err != nil {
							return err
						}
					}
					return nil
				}
			}
		}
		if task.Execution != nil && task.Execution.Native != nil && task.Execution.Native.State.Status == "waiting" && !taskAborted(task) {
			live := false
			for _, child := range task.Execution.Native.State.On {
				if !terminalStatus(state.Tasks[child].Status) {
					live = true
					if err := visit(child); err != nil {
						return err
					}
				}
			}
			if live {
				return nil
			}
		}
		if taskAborted(task) && len(s.ownedLive(state, targetID)) > 0 {
			for _, child := range s.ownedLive(state, targetID) {
				if err := visit(child); err != nil {
					return err
				}
			}
			return nil
		}
		// A returned handler still holding its real permit is join work, not a new
		// executor. Wait for its observed return before another reservation.
		if runtime := s.invocations[targetID]; runtime != nil {
			return nil
		}
		if !s.runnable(state, task) {
			// A caller may await its directly owned nested tool across a
			// signal park or a pending-namespace gate sleep. Neither takes a
			// permit until a wake makes the child runnable. Other blocked
			// dependency frontiers must still yield.
			if targetID == id && task.Status == "sleeping" && task.Owner == caller.taskID && canonicalToolRecord(task) &&
				!taskAborted(task) && !taskBelowCancelled(state, task) && !taskSelectedFailFastCancellation(state, task.ID) {
				if pendingNamespaceGateSleep(task) {
					return nil
				}
				native := task.Execution.Native
				if native.Input != nil && generationObject(native.Input.Value)["kind"] == "nested" &&
					taskCheckpointMap(native.State.Checkpoint)["phase"] == "parked" && len(native.State.Signals) > 0 && !nativeSleepDue(native, s.h.session.now()) {
					return nil
				}
			}
			return &InvocationWaitRequiresYield{Task: id}
		}
		if task.Execution != nil && task.Execution.Native != nil {
			def := snapshot.Task(task.Kind)
			if def == nil || def.Version() < task.Execution.Native.Version || def.Version() > task.Execution.Native.Version && def.options.Migrate == nil || s.failed[targetID] == def {
				return &InvocationWaitRequiresYield{Task: id}
			}
		}
		claimsNeeded[targetID] = true
		if s.tickets[targetID] == nil {
			needed[targetID] = true
		}
		return nil
	}
	for _, target := range targets {
		if err := visit(target); err != nil {
			return err
		}
	}
	if len(s.invocations)+len(s.tickets)+len(needed) > s.capacity() {
		return &InvocationWaitRequiresYield{Task: id}
	}
	s.releaseWaitClaims(wait)
	wait.claims = map[ID]bool{}
	for target := range claimsNeeded {
		if s.tickets[target] == nil {
			s.tickets[target] = map[*taskWait]bool{}
		}
		s.tickets[target][wait] = true
		wait.claims[target] = true
	}
	// claimsNeeded includes existing tickets as well as new ones: each bound
	// registration owns its claim, independently of other callers' cancellation.
	wait.targets = append([]ID(nil), targets...)
	if len(needed) > 0 {
		s.kick()
	}
	return nil
}

func (s *taskScheduler) releaseWaitClaims(wait *taskWait) {
	for target := range wait.claims {
		claims := s.tickets[target]
		delete(claims, wait)
		if len(claims) == 0 {
			delete(s.tickets, target)
		}
	}
	wait.claims = nil
}
func (s *taskScheduler) boundWaitCycle(state Snapshot, caller, target ID, seen map[ID]bool) bool {
	if target == caller {
		return true
	}
	if seen[target] {
		return false
	}
	seen[target] = true
	// Volatile roots can lead THROUGH persisted joins before reaching another
	// active invocation. Include those durable edges in the same cycle graph.
	task, exists := state.Tasks[target]
	if exists && !terminalStatus(task.Status) {
		var dependencies []ID
		if taskHasDecidedOutcome(task) || taskAborted(task) {
			dependencies = s.ownedLive(state, target)
		}
		if !taskAborted(task) && !taskHasDecidedOutcome(task) && task.Execution != nil && task.Execution.Native != nil && task.Execution.Native.State.Status == "waiting" {
			dependencies = append(dependencies, task.Execution.Native.State.On...)
		}
		if privateBuiltinTask(task, "pi.generation") && !taskHasDecidedOutcome(task) {
			var cp generationCheckpoint
			if fromObject(task.Checkpoint, &cp, s.h.session.limits) == nil && cp.Phase == "tools" {
				dependencies = append(dependencies, cp.Children...)
			}
		}
		for _, dependency := range dependencies {
			if child, ok := state.Tasks[dependency]; ok && (!terminalStatus(child.Status) || s.invocations[dependency] != nil) && s.boundWaitCycle(state, caller, dependency, seen) {
				return true
			}
		}
	}
	for wait := range s.waiters {
		if wait.binding == nil || wait.binding.taskID != target || wait.failure != nil {
			continue
		}
		for _, dependency := range wait.targets {
			if s.boundWaitCycle(state, caller, dependency, seen) {
				return true
			}
		}
	}
	return false
}

// refreshBoundWaits runs on adoption and actual permit release BEFORE ordinary
// selection. One idle registration plans all current scope edges atomically.
func (s *taskScheduler) refreshBoundWaits(state Snapshot, published bool) {
	for wait := range s.waiters {
		if wait.binding == nil || wait.failure != nil {
			continue
		}
		if err := wait.binding.check(); err != nil {
			s.releaseWaitClaims(wait)
			s.signalWait(wait, err)
			continue
		}
		targets := []ID{wait.target}
		if wait.idleScope != nil {
			targets = s.idleTargetsForView(state, *wait.idleScope, published)
		}
		if err := s.admitBoundTargets(state, wait, targets); err != nil {
			s.signalWait(wait, err)
		}
	}
}
func (s *taskScheduler) idleTaskInScope(state Snapshot, task Task, conversation ID) bool {
	if s.heldFailedInput(state, task) {
		return false
	}
	return (!terminalStatus(task.Status) || s.invocations[task.ID] != nil) && taskInScope(state, task, conversation, false)
}
func (s *taskScheduler) idleTargets(state Snapshot, conversation ID) []ID {
	targets := []ID{}
	for _, id := range ids(state.Tasks) {
		if s.idleTaskInScope(state, state.Tasks[id], conversation) {
			targets = append(targets, id)
		}
	}
	return targets
}

// Validate the ENTIRE persisted round before selecting its first live member.
// A corrupt suffix cannot admit a valid-looking prefix effect.
func (s *taskScheduler) toolRoundChildren(state Snapshot, parent Task, cp generationCheckpoint) ([]Task, error) {
	children := make([]Task, 0, len(cp.Children))
	seen := map[ID]bool{}
	for _, id := range cp.Children {
		child, ok := state.Tasks[id]
		if seen[id] || !ok || !privateBuiltinTask(child, "pi.tool") || child.Owner != parent.ID || child.Conversation != parent.Conversation {
			return nil, reject("invalid tool round child")
		}
		seen[id] = true
		var toolCP toolCheckpoint
		if err := fromObject(child.Checkpoint, &toolCP, s.h.session.limits); err != nil {
			return nil, err
		}
		if toolCP.CallID == "" {
			return nil, reject("tool round call identity")
		}
		if terminalStatus(child.Status) && toolCP.Result == nil && child.Execution != nil && child.Execution.Builtin != nil {
			hold := child.Execution.Builtin.Hold
			if hold != nil && hold.Stage == "final" && hold.Action == "scheduler-tool-missing" && hold.Entry == 0 && (hold.Outcome.Status == "faulted" || hold.Outcome.Status == "orphaned") {
				if err := validateBuiltinHold(child, hold, s.h.session.limits); err != nil {
					return nil, err
				}
				children = append(children, child)
				continue
			}
		}
		if terminalStatus(child.Status) || toolCP.Result != nil {
			if toolCP.Result == nil || toolCP.Result.Role != goai.RoleToolResult || toolCP.Result.ToolCallID != toolCP.CallID || toolCP.Result.ToolName != toolCP.Offer.Name {
				return nil, reject("tool round result identity")
			}
			value, err := dtoObject(*toolCP.Result, s.h.session.limits)
			if err != nil {
				return nil, err
			}
			found := false
			for _, entry := range state.Entries {
				// The actual pre-S2e producer omitted ByTask. Only an absent
				// execution envelope may use that historical placement; native
				// Holds retain their strict producing-task reference validation.
				attributed := entry.ByTask == child.ID || child.Execution == nil && entry.ByTask == 0
				if entry.Conversation == child.Conversation && attributed && isMessageEntry(entry) && entryValueEquals(entry, value, s.h.session.limits) {
					found = true
					break
				}
			}
			if !found {
				return nil, reject("tool round receipt missing")
			}
		}
		children = append(children, child)
	}
	return children, nil
}

// builtinDecision is only for scheduler-written corruption/fault or an absent
// built-in phase adapter. Ordinary tool errors keep their accepted receipt path.
func (s *taskScheduler) builtinDecision(tx *Tx, task Task, outcome TaskOutcome) error {
	owned, err := copyTask(task, tx.limits)
	if err != nil {
		return err
	}
	task = owned
	if taskHasDecidedOutcome(task) || terminalStatus(task.Status) {
		return nil
	}
	hold := &BuiltinTaskHold{Stage: "held", Outcome: outcome, FinalStatus: "failed", Conversation: task.Conversation, Owner: task.Owner}
	switch task.Kind {
	case "pi.generation":
		var cp generationCheckpoint
		if err := fromObject(task.Checkpoint, &cp, tx.limits); err != nil {
			return err
		}
		hold.Action = "scheduler-generation"
		hold.Submission = cp.Submission
	case "pi.tool":
		var cp toolCheckpoint
		if err := fromObject(task.Checkpoint, &cp, tx.limits); err != nil {
			return err
		}
		hold.Action = "scheduler-tool-missing"
		hold.CallID = cp.CallID
	default:
		return reject("unknown builtin adapter")
	}
	metadata := &BuiltinTaskExecution{}
	if task.Execution != nil {
		*metadata = *task.Execution.Builtin
	}
	metadata.Memos = nil
	task.Restarts = 0
	metadata.Hold = hold
	task.Execution = &TaskExecution{Tag: builtinTaskTag, Builtin: metadata}
	task.Status = "completing"
	candidate := tx.state
	if len(tx.writes) > 0 {
		candidate, err = tx.current()
		if err != nil {
			return err
		}
	}
	if len(s.ownedLive(candidate, task.ID)) == 0 {
		if err := s.h.finalizeBuiltinHold(tx, task); err != nil {
			return err
		}
	} else if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
		return err
	}
	if r := s.invocations[task.ID]; r != nil {
		tx.taskStops = append(tx.taskStops, taskStop{runtime: r})
	}
	return nil
}
