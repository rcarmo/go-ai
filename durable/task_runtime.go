package durable

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	goai "github.com/rcarmo/go-ai"
)

// InvocationWaitRequiresYield is a bounded-capacity rejection, never a durable
// cancellation. Commit waiting and return, or return a tool result into Hold.
type InvocationWaitRequiresYield struct{ Task ID }

func (*InvocationWaitRequiresYield) Error() string { return "durable: invocation_wait_requires_yield" }

type TaskRuntime struct {
	resourceMu           sync.Mutex  // invocation-owned watches; independent of Session admission
	closeRequested       atomic.Bool // close fence before an in-flight call can release the line
	timerMu              sync.Mutex
	timers               map[*invocationTimer]struct{}
	codemodeMu           sync.Mutex
	codemodeActive       map[string]bool // one driver per durable run key within an invocation
	nestedSequence       atomic.Uint64   // invocation-local default call order, reset on replay
	harness              *Harness
	telemetry            *invocationTelemetry // process-local, initialized before host publication
	taskID, conversation ID
	kind                 string
	reportExtension      string // definition's installer, pinned at reservation
	context              context.Context
	cancel               context.CancelFunc
	ended                atomic.Bool
	marked               atomic.Bool
	registry             TaskRegistrySnapshot
	phaseMu              sync.RWMutex
	agentResolution      *phaseAgentResolution
	phaseDraining        bool // closes resolver admission until the next phase is published
	phaseReady           chan struct{}
	definition           *TaskDefinition
	abortMode            bool
	admissionFailed      bool // host-owned until return; published on the line
	admissionEpoch       uint64
	fallbackEpoch        *uint64 // line-owned one deciding/fallback attempt boundary
	handoverReported     bool
	handoverToken        *TaskDefinition // last resolved token only, bounded by invocation
	done                 chan struct{}
	watches              []*DocumentWatch // Session-line owned; drained after host return
}

func (r *TaskRuntime) check() error {
	if r == nil || r.ended.Load() || r.closeRequested.Load() {
		return ErrSealed
	}
	return nil
}
func (r *TaskRuntime) TaskID() ID               { return r.taskID }
func (r *TaskRuntime) ConversationID() ID       { return r.conversation }
func (r *TaskRuntime) Context() context.Context { return r.context }
func (r *TaskRuntime) Registry() (TaskRegistrySnapshot, error) {
	if err := r.check(); err != nil {
		return TaskRegistrySnapshot{}, err
	}
	r.phaseMu.RLock()
	defer r.phaseMu.RUnlock()
	return r.registry, nil
}
func (r *TaskRuntime) Commit(ctx context.Context, change func(*Tx, TaskRecord) (*TaskState, error), options ...CommitOptions) error {
	return r.commit(ctx, change, false, options...)
}

// Private PROGRESS_COMMIT prerequisite. Runtime lifetime checks are identical
// to Commit; only eligible document-only writes may remain in memory. Task
// transitions, creations and other mixed writes still settle immediately.
func (r *TaskRuntime) commitProgress(ctx context.Context, change func(*Tx, TaskRecord) (*TaskState, error)) error {
	return r.commit(ctx, change, true)
}

func (r *TaskRuntime) commit(ctx context.Context, change func(*Tx, TaskRecord) (*TaskState, error), progress bool, options ...CommitOptions) error {
	if err := r.check(); err != nil {
		return err
	}
	if change == nil {
		return reject("nil runtime commit")
	}
	if progress {
		options = []CommitOptions{{Persistence: &CommitPersistence{Kind: "deferred"}}}
	}
	deferred, window, err := r.harness.session.commitPolicy(options)
	if err != nil {
		return err
	}
	checkpointChanged := false
	var interruptedMessage, interruptedReason string
	var interruptedRestarts uint64
	_, err = r.harness.session.commitPersistence(ctx, func(tx *Tx) error {
		if err := r.check(); err != nil {
			return err
		}
		if r.harness.closing.Load() {
			return ErrClosed
		}
		task, ok := tx.state.Tasks[r.taskID]
		if !ok || terminalStatus(task.Status) || taskHasDecidedOutcome(task) || task.Status != "running" {
			return ErrSealed
		}
		if !r.abortMode && taskAborted(task) {
			return reject("task has durable abort mark")
		}
		view, err := CanonicalTask(task, tx.limits)
		if err != nil {
			return err
		}
		tx.taskConversation = r.conversation
		tx.byTask = r.taskID
		next, err := change(tx, view)
		if err != nil {
			return err
		}
		if next == nil {
			return nil
		}
		if next.OpaqueTerminal != nil {
			return reject("opaque terminal storage record is not a runtime outcome")
		}
		if task.Execution == nil || task.Execution.Native == nil {
			return reject("builtin runtime cannot replace its execution state")
		}
		if next.Status == "sleeping" && !r.abortMode {
			memos := task.Execution.Native.Memos
			if candidate, found, err := tx.stagedCanonicalTask(task.ID); err != nil {
				return err
			} else if found {
				memos = candidate.Memos
			}
			if err := checkSignalSleep(task.ID, *next, memos); err != nil {
				return err
			}
		}
		state, err := copyTaskState(*next, tx.limits)
		if err != nil {
			return err
		}
		if state.Status != "running" && state.Status != "waiting" && state.Status != "sleeping" && state.Status != "terminal" {
			return reject("runtime next state union")
		}
		// A current definition executes phases by string key. Raw storage still
		// retains older opaque checkpoint values until migration.
		if state.Status == "running" || state.Status == "waiting" || state.Status == "sleeping" {
			phase, ok := taskCheckpointMap(state.Checkpoint)["phase"].(string)
			if !ok || !validTaskKey(phase, r.harness.session.limits) {
				return reject("runtime checkpoint phase")
			}
		}
		if (state.Status == "waiting" || state.Status == "sleeping") && r.abortMode {
			return reject("abort handler cannot wait")
		}
		if state.Outcome != nil && (state.Outcome.Status == "faulted" || state.Outcome.Status == "orphaned") {
			return reject("scheduler-only outcome")
		}
		native := *task.Execution.Native
		state.Wake = nil
		if state.Status == "running" && equalJSONValue(native.State.Checkpoint, state.Checkpoint) {
			state.Wake = native.State.Wake
		}
		native.State = state
		if state.Status == "terminal" {
			native.Memos = nil
			terminalCheckpoint := state.checkpoint
			if terminalCheckpoint == nil {
				terminalCheckpoint = taskCheckpointMap(view.checkpoint)
			}
			if len(terminalCheckpoint) == 0 {
				terminalCheckpoint = taskCheckpointMap(view.State.Checkpoint)
			}
			if task.Kind == "pi.generation" {
				if len(terminalCheckpoint) == 0 {
					terminalCheckpoint = taskCheckpointMap(view.State.Checkpoint)
				}
				terminalCheckpoint["phase"] = "terminal"
				attempt := submissionEntryID(terminalCheckpoint["attempt"])
				cutoff := submissionEntryID(terminalCheckpoint["cutoff"])
				var model *goai.Model
				if ref := generationObject(terminalCheckpoint["model"]); ref != nil {
					id, _ := ref["modelId"].(string)
					provider, _ := ref["provider"].(string)
					model = &goai.Model{ID: id, Name: id, Provider: goai.Provider(provider)}
				}
				if state.Outcome != nil && state.Outcome.Error != nil && state.Outcome.Error.Detail != nil {
					reason, _ := generationObject(state.Outcome.Error.Detail.Value)["reason"].(string)
					if reason == "invalid_preparation" || reason == "no_model" {
						attempt, model = 0, nil
					}
				}
				terminalCP := generationCheckpoint{Phase: "terminal", Attempt: uint64(attempt), Cutoff: cutoff, Model: model}
				encoded, err := dtoObject(terminalCP, r.harness.session.limits)
				if err != nil {
					return err
				}
				view.checkpoint = encoded
				task.Checkpoint = encoded
			} else {
				view.checkpoint = terminalCheckpoint
				task.Checkpoint = terminalCheckpoint
			}
			task.Status = outcomeRawStatus(state.Outcome)
			candidate := tx.state
			if len(tx.writes) > 0 {
				candidate, err = tx.current()
				if err != nil {
					return err
				}
			}
			if len(r.harness.scheduler.ownedLive(candidate, task.ID)) > 0 {
				native.State.Status = "completing"
				task.Status = "completing"
			}
		} else {
			task.Status = state.Status
		}
		task.Execution = &TaskExecution{Tag: nativeTaskTag, Native: &native}
		nextPhase, nextOK := taskCheckpointMap(state.Checkpoint)["phase"].(string)
		previousPhase, _ := taskCheckpointMap(view.State.Checkpoint)["phase"].(string)
		checkpointChanged = state.Status == "running" && nextOK && nextPhase != previousPhase
		// Source scheduler #commitState clears restarts for changed states and
		// decided outcomes; the raw stage helper no longer performs this step.
		if task.Restarts != 0 && taskMadeProgress(tx.state.Tasks[r.taskID], task) {
			task.Restarts = 0
		}
		replacement, err := CanonicalTask(task, tx.limits)
		if err != nil {
			return err
		}
		if err := tx.setTask(replacement); err != nil {
			return err
		}
		// Source Runtime.commit reports crash termination after its commit
		// settles, with the pre-transition restart count. Nothing is stored.
		if next.Status == "terminal" && next.Outcome != nil {
			if next.Outcome.Status == "failed" && next.Outcome.Error != nil && next.Outcome.Error.Detail != nil {
				detail := generationObject(next.Outcome.Error.Detail.Value)
				reason, _ := detail["reason"].(string)
				if reason == "restart_limit" || reason == "interrupted" {
					interruptedMessage, interruptedReason = next.Outcome.Error.Message, reason
				}
			}
			if interruptedReason == "" && next.endedByCrashes != "" {
				interruptedMessage, interruptedReason = next.endedByCrashes, "restart_limit"
			}
			interruptedRestarts = view.Restarts
		}
		return nil
	}, false, r.taskID, deferred, window...)
	if err == nil && interruptedReason != "" {
		info := r.reportInfo("task_interrupted", interruptedReason)
		info.Restarts = &interruptedRestarts
		r.report(errors.New(interruptedMessage), info)
	}
	if err == nil && checkpointChanged {
		r.telemetryEvent("pi.durable.checkpoint", nil)
	}
	return err
}
func (r *TaskRuntime) Memo(ctx context.Context, name string) (any, bool, error) {
	if err := r.check(); err != nil {
		return nil, false, err
	}
	var value any
	var found bool
	err := r.harness.session.readTasks(ctx, func(state Snapshot) error {
		if err := r.check(); err != nil {
			return err
		}
		task := state.Tasks[r.taskID]
		var memos map[string]*TaskValue
		if task.Execution != nil {
			if task.Execution.Native != nil {
				memos = task.Execution.Native.Memos
			} else {
				memos = task.Execution.Builtin.Memos
			}
		}
		if v, ok := memos[name]; ok {
			copy, err := copyTaskValue(v, r.harness.session.limits)
			if err != nil {
				return err
			}
			value = copy.Value
			found = true
		}
		return nil
	})
	return value, found, err
}
func (r *TaskRuntime) MemoCandidate(ctx context.Context, name string, candidate any) (any, error) {
	var winner any
	if err := r.check(); err != nil {
		return nil, err
	}
	_, err := r.harness.session.invocationCommit(ctx, r.taskID, func(tx *Tx) error {
		if err := r.check(); err != nil {
			return err
		}
		if r.harness.closing.Load() {
			return ErrClosed
		}
		task, ok := tx.state.Tasks[r.taskID]
		if !ok || task.Status != "running" || taskHasDecidedOutcome(task) {
			return ErrSealed
		}
		if !r.abortMode && taskAborted(task) {
			return reject("task aborted")
		}
		if err := (&jsonBudget{l: tx.limits}).str(name); err != nil {
			return err
		}
		memos := map[string]*TaskValue{}
		if task.Execution != nil && task.Execution.Native != nil {
			for k, v := range task.Execution.Native.Memos {
				memos[k] = v
			}
			if v, ok := memos[name]; ok {
				copy, err := copyTaskValue(v, tx.limits)
				if err != nil {
					return err
				}
				winner = copy.Value
				return nil
			}
			value, err := copyTaskValue(&TaskValue{Present: true, Value: candidate}, tx.limits)
			if err != nil {
				return err
			}
			memos[name] = value
			native := *task.Execution.Native
			native.Memos = memos
			task.Execution = &TaskExecution{Tag: nativeTaskTag, Native: &native}
		} else {
			builtin := &BuiltinTaskExecution{}
			if task.Execution != nil {
				*builtin = *task.Execution.Builtin
			}
			for k, v := range builtin.Memos {
				memos[k] = v
			}
			if v, ok := memos[name]; ok {
				copy, err := copyTaskValue(v, tx.limits)
				if err != nil {
					return err
				}
				winner = copy.Value
				return nil
			}
			value, err := copyTaskValue(&TaskValue{Present: true, Value: candidate}, tx.limits)
			if err != nil {
				return err
			}
			memos[name] = value
			builtin.Memos = memos
			task.Execution = &TaskExecution{Tag: builtinTaskTag, Builtin: builtin}
		}
		if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
			return err
		}
		copy, err := copyTaskValue(memos[name], tx.limits)
		if err != nil {
			return err
		}
		winner = copy.Value
		return nil
	})
	return winner, err
}
func (r *TaskRuntime) Task(ctx context.Context, id ID) (TaskRecord, bool, error) {
	if err := r.check(); err != nil {
		return TaskRecord{}, false, err
	}
	var view TaskRecord
	var found bool
	err := r.harness.session.readTasks(ctx, func(state Snapshot) error {
		if err := r.check(); err != nil {
			return err
		}
		task, ok := state.Tasks[id]
		found = ok
		if !ok {
			return nil
		}
		var err error
		view, err = CanonicalTask(task, r.harness.session.limits)
		return err
	})
	return view, found, err
}
func (r *TaskRuntime) WaitForTask(ctx context.Context, id ID) (TaskRecord, error) {
	if err := r.check(); err != nil {
		return TaskRecord{}, err
	}
	if ctx == nil {
		return TaskRecord{}, reject("nil task wait context")
	}
	combined, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.context, cancel)
	defer func() {
		stop()
		cancel()
		r.harness.scheduler.kick()
	}()
	return r.harness.waitTask(combined, id, r)
}
func (r *TaskRuntime) Outcomes(ctx context.Context, ids []ID) ([]TaskOutcome, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	var out []TaskOutcome
	err := r.harness.session.readTasks(ctx, func(state Snapshot) error {
		if err := r.check(); err != nil {
			return err
		}
		l := r.harness.session.limits
		if len(ids) > l.MaxPage {
			return reject("task outcome collection limit")
		}
		candidate := make([]TaskOutcome, 0, len(ids))
		for _, id := range ids {
			raw, ok := state.Tasks[id]
			if !ok {
				return reject("task outcome not terminal")
			}
			task, err := CanonicalTask(raw, l)
			if err != nil {
				return err
			}
			if task.State.Status != "terminal" || task.State.Outcome == nil {
				return reject("task outcome not terminal")
			}
			owned, err := copyTaskOutcome(task.State.Outcome, l)
			if err != nil {
				return err
			}
			candidate = append(candidate, *owned)
		}
		// Duplicates retain caller order but own independent placements. Bound
		// the complete response, not just individual stored task outcomes.
		if _, err := encodeBounded(JSON{"outcomes": candidate}, l, l.MaxFramePayloadBytes); err != nil {
			return err
		}
		out = candidate
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
func (r *TaskRuntime) Now() (int64, error) {
	if err := r.check(); err != nil {
		return 0, err
	}
	return r.harness.readClock(r), nil
}
func (r *TaskRuntime) Report(err error) error { return r.reportFrom(err, nil) }

// ReportFrom attributes a diagnostic to a host callback or extension. Report's
// original single-argument method type is retained for interface compatibility.
func (r *TaskRuntime) ReportFrom(err error, from ReportFrom) error { return r.reportFrom(err, &from) }
func (r *TaskRuntime) reportFrom(err error, from *ReportFrom) error {
	if e := r.check(); e != nil {
		return e
	}
	info := r.reportInfo("task_error", "")
	if from != nil {
		origin := *from
		switch origin.Type {
		case "extension":
			if origin.Callback != "" || origin.Extension != "" && !validKind(origin.Extension) {
				return reject("invalid extension report origin")
			}
			info.Type = "extension_error"
			info.Extension = origin.Extension
		case "host":
			if origin.Extension != "" || !validHostCallback(origin.Callback) {
				return reject("invalid host report origin")
			}
			info.Type = "host_error"
			info.Extension = ""
			info.Callback = origin.Callback
		default:
			return reject("invalid report origin")
		}
	}
	r.report(err, info)
	return nil
}

// SleepUntil atomically stores a sleeping continuation and ends this invocation.
// The phase must return immediately afterwards; it resumes at checkpoint once due.
func (r *TaskRuntime) SleepUntil(ctx context.Context, until int64, checkpoint JSON) error {
	return r.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) {
		return &TaskState{Status: "sleeping", Until: &until, Checkpoint: checkpoint}, nil
	})
}

// waitUntil is legacy builtin pacing, pending conversion to durable continuations.
func (r *TaskRuntime) waitUntil(ctx context.Context, until int64) error {
	if err := r.check(); err != nil {
		return err
	}
	if ctx == nil {
		return reject("nil sleep context")
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.context.Err(); err != nil {
			return err
		}
		now, err := r.Now()
		if err != nil {
			return err
		}
		if now >= until {
			return nil
		}
		timer := time.NewTimer(taskSleepDelay(now, until))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-r.context.Done():
			timer.Stop()
			return r.context.Err()
		}
	}
}

// Called only for until>now. Modular unsigned subtraction is the exact positive
// mathematical distance across int64 clock signs; clamp BEFORE conversion.
func taskSleepDelay(now, until int64) time.Duration {
	distance := uint64(until) - uint64(now)
	if distance >= 1000 {
		return time.Second
	}
	return time.Duration(distance) * time.Millisecond
}
func (r *TaskRuntime) ContextView(ctx context.Context, conversation, at ID) (ContextView, error) {
	if err := r.check(); err != nil {
		return ContextView{}, err
	}
	view, err := r.harness.session.ContextView(ctx, conversation, at)
	if err == nil {
		err = r.check()
	}
	return view, err
}
func (r *TaskRuntime) SnapshotDefinition(ctx context.Context, def *DocumentDefinition, owner ID, key *string) (value ReadonlyValue, found bool, err error) {
	if err := r.check(); err != nil {
		return nil, false, err
	}
	session := r.harness.session
	if err := session.enter(ctx); err != nil {
		return nil, false, err
	}
	outcome := session.jobOutcome
	defer func() {
		session.leave()
		err = session.deliveredError(outcome, err)
		if err != nil {
			value = nil
			found = false
		}
	}()
	// Runtime reads also depend on their invocation's own task authority.
	if err := session.touch(ctx, taskKey(r.taskID)); err != nil {
		return nil, false, err
	}
	if err := r.check(); err != nil {
		return nil, false, err
	}
	if err := session.touchDefinition(ctx, def, owner, key, 0, false); err != nil {
		return nil, false, err
	}
	if err := r.check(); err != nil {
		return nil, false, err
	}
	return session.snapshotDefinition(ctx, def, owner, key)
}
func (r *TaskRuntime) SnapshotDefinitionAsOf(ctx context.Context, def *DocumentDefinition, owner ID, key *string, at ID) (value ReadonlyValue, found bool, err error) {
	if err := r.check(); err != nil {
		return nil, false, err
	}
	session := r.harness.session
	if err := session.enter(ctx); err != nil {
		return nil, false, err
	}
	outcome := session.jobOutcome
	defer func() {
		session.leave()
		err = session.deliveredError(outcome, err)
		if err != nil {
			value = nil
			found = false
		}
	}()
	// Runtime reads also depend on their invocation's own task authority.
	if err := session.touch(ctx, taskKey(r.taskID)); err != nil {
		return nil, false, err
	}
	if err := r.check(); err != nil {
		return nil, false, err
	}
	if err := session.touchDefinition(ctx, def, owner, key, at, true); err != nil {
		return nil, false, err
	}
	if err := r.check(); err != nil {
		return nil, false, err
	}
	return session.snapshotDefinitionAsOf(ctx, def, owner, key, at)
}
func (r *TaskRuntime) WatchDefinition(ctx context.Context, def *DocumentDefinition, owner ID, key *string) (*DocumentWatch, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	if r.harness.closing.Load() {
		return nil, ErrClosed
	}
	watch, _, err := r.harness.session.WatchDefinition(ctx, def, owner, key)
	if err != nil || watch == nil {
		return watch, err
	}
	return r.attachWatch(ctx, watch)
}

// attachWatch rechecks ownership when an earlier Session acquisition completes.
// Rejected attachment always retires the acquired process watch off-line.
func (r *TaskRuntime) attachWatch(ctx context.Context, watch *DocumentWatch) (*DocumentWatch, error) {
	err := r.harness.session.readTasks(ctx, func(Snapshot) error {
		if err := r.check(); err != nil {
			return err
		}
		if r.harness.closing.Load() {
			return ErrClosed
		}
		r.resourceMu.Lock()
		defer r.resourceMu.Unlock()
		if err := r.check(); err != nil {
			return err
		}
		live := r.watches[:0]
		for _, prior := range r.watches {
			select {
			case <-prior.Closed():
			default:
				live = append(live, prior)
			}
		}
		r.watches = live
		if len(r.watches) >= r.harness.session.limits.MaxPage {
			return reject("invocation watch capacity")
		}
		r.watches = append(r.watches, watch)
		return nil
	})
	if err != nil {
		watch.Stop()
		return nil, err
	}
	return watch, nil
}
func (r *TaskRuntime) Entry(ctx context.Context, id ID) (Entry, bool, error) {
	if err := r.check(); err != nil {
		return Entry{}, false, err
	}
	var result Entry
	var found bool
	err := r.harness.session.readTasks(ctx, func(state Snapshot) error {
		if err := r.check(); err != nil {
			return err
		}
		stored, ok, err := lookupStoredEntry(state, r.harness.session.limits, []ID{r.conversation, id})
		result, found = stored.Entry, ok
		return err
	})
	return result, found, err
}
func (r *TaskRuntime) TypedEntry(ctx context.Context, def *EntryDefinition, id ID) (Entry, bool, error) {
	if err := r.check(); err != nil {
		return Entry{}, false, err
	}
	if def == nil {
		return Entry{}, false, reject("nil entry definition")
	}
	entry, ok, err := r.Entry(ctx, id)
	if err != nil || !ok || !def.Is(entry) {
		return Entry{}, false, err
	}
	return entry, true, nil
}

// InvocationConversation is a distinct bound capability; ordinary stateless
// ConversationHandle retains its legacy struct shape and host lifetime.
type InvocationConversation struct {
	runtime *TaskRuntime
	handle  *ConversationHandle
}

func (r *TaskRuntime) Conversation(ctx context.Context, id ID) (*InvocationConversation, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	handle, err := r.harness.Conversation(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	if handle == nil {
		return nil, nil
	}
	return &InvocationConversation{runtime: r, handle: handle}, nil
}
func (c *InvocationConversation) ID() ID { return c.handle.id }

// SubmitIn admits in a caller commit while retaining this invocation's binding.
func (c *InvocationConversation) SubmitIn(tx *Tx, input Input) (ID, error) {
	return c.handle.submitIn(tx, input, c.runtime)
}

func (c *InvocationConversation) Submit(ctx context.Context, input Input) (*InvocationSubmission, error) {
	if err := c.runtime.check(); err != nil {
		return nil, err
	}
	sub, err := c.handle.submitBound(ctx, input, c.runtime)
	if err != nil {
		return nil, err
	}
	return &InvocationSubmission{runtime: c.runtime, handle: sub}, nil
}
func (c *InvocationConversation) WaitForIdle(ctx context.Context) error {
	return c.handle.h.waitIdleScope(ctx, c.handle.id, c.runtime)
}
func (c *InvocationConversation) Abort(ctx context.Context) error {
	return c.AbortWithOptions(ctx, ConversationAbortOptions{})
}
func (c *InvocationConversation) AbortWithOptions(ctx context.Context, options ConversationAbortOptions) error {
	if err := c.runtime.check(); err != nil {
		return err
	}
	return c.handle.abortBound(ctx, options, c.runtime)
}

type InvocationSubmission struct {
	runtime *TaskRuntime
	handle  *SubmissionHandle
}

func (s *InvocationSubmission) ID() ID { return s.handle.id }
func (s *InvocationSubmission) Wait(ctx context.Context) (Settlement, error) {
	return s.handle.wait(ctx, s.runtime)
}
