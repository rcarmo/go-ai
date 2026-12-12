package durable

import (
	"context"
	"encoding/json"
	"fmt"
	goai "github.com/rcarmo/go-ai"
)

// ToolPark suspends the current call on a sleep or a wait. Exactly one must be present.
type ToolPark struct {
	Sleep *ToolSleep
	Wait  *ToolWait
}

// ToolSleep waits for a deadline, a signal, or whichever comes first.
type ToolSleep struct {
	Until         *int64
	Signals       []SignalKey
	Checkpoint    any
	HasCheckpoint bool
}

// ToolWait waits for owned tasks under the given task wait policy.
type ToolWait struct {
	On            []ID
	Policy        string
	Checkpoint    any
	HasCheckpoint bool
}

// Only a pre-execution call sleeper is eligible for a registry wake. A tool
// parked by Execute still needs its own deadline, signal or task results.
func parkedAtToolGate(task Task) bool {
	return task.Kind == "pi.tool" && task.Status == "sleeping" && task.Execution != nil && task.Execution.Native != nil &&
		taskCheckpointMap(task.Execution.Native.State.Checkpoint)["phase"] == "call"
}

func (s *taskScheduler) gateWakeDue(task Task) bool {
	if !parkedAtToolGate(task) {
		return false
	}
	stamp, known := s.gatePublication[task.ID]
	return !known || stamp != s.h.options.Registry.publication.Load()
}

type toolResume struct {
	wake       *WakeReason
	checkpoint any
}

func resumedToolFromCheckpoint(cp JSON) toolResume {
	resume := toolResume{checkpoint: cp["checkpoint"]}
	if raw := cp["wake"]; raw != nil {
		if data, err := json.Marshal(raw); err == nil {
			_ = json.Unmarshal(data, &resume.wake)
		}
	}
	return resume
}

// ReadSignal reads a signal delivered to this tool's durable task.
func (a *ToolAPI) ReadSignal(ctx context.Context, token *SignalToken, key string) (*SignalState, error) {
	a.mu.Lock()
	runtime, active := a.runtime, a.active
	a.mu.Unlock()
	if !active {
		return nil, ErrSealed
	}
	if runtime == nil {
		return nil, ErrUnsupported
	}
	return runtime.ReadSignal(ctx, token, key)
}

func canonicalParkTool(ctx context.Context, r *TaskRuntime, api *ToolAPI, reg registeredTool, args any, park *ToolPark, input canonicalToolInput, call goai.ToolCall) error {
	if (park.Sleep == nil) == (park.Wait == nil) {
		return reject("tool park requires one sleep or wait")
	}
	replay := "unsafe"
	if reg.offer.ReplaySafe {
		replay = "safe"
	}
	cp := JSON{"phase": "parked", "arguments": args, "replay": replay}
	rememberResolvedTool(cp, input, call)
	next := &TaskState{Checkpoint: cp}
	if sleep := park.Sleep; sleep != nil {
		next.Status, next.Until, next.Signals = "sleeping", sleep.Until, sleep.Signals
		if sleep.HasCheckpoint || sleep.Checkpoint != nil {
			cp["checkpoint"] = sleep.Checkpoint
		}
	} else {
		wait := park.Wait
		next.Status, next.On, next.Policy = "waiting", wait.On, wait.Policy
		if wait.HasCheckpoint || wait.Checkpoint != nil {
			cp["checkpoint"] = wait.Checkpoint
		}
	}
	progress, err := dtoObject(api.checkpoint, r.harness.session.limits)
	if err != nil {
		return err
	}
	return r.Commit(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
		for _, id := range next.On {
			if task, found := tx.state.Tasks[id]; !found || task.Owner != r.taskID {
				return nil, fmt.Errorf("Task %d is not owned by tool task %d", id, r.taskID)
			}
		}
		if err := canonicalToolSlotUpdate(tx, r.taskID, r.conversation, func(slot JSON) {
			setToolPresentation(slot, progress, api.checkpoint.HasDetails)
			slot["status"] = next.Status
			clearCanonicalToolOutput(slot)
		}); err != nil {
			return nil, err
		}
		return next, nil
	})
}

func canonicalToolParkedPhase(ctx context.Context, task TaskRecord, r *TaskRuntime) error {
	input, call, err := readCanonicalTool(ctx, task, r)
	if err != nil {
		return err
	}
	agent, reg, found, err := canonicalToolSelection(ctx, r, input, call)
	if err != nil {
		return err
	}
	if task.Restarts >= r.harness.RestartLimit() {
		return canonicalToolCutOff(ctx, task, r, input, call, agent, reg)
	}
	if !found {
		message := fmt.Sprintf("Tool %s is not available", call.Name)
		r.reportError(fmt.Errorf("%s: its parked call %s cannot run again", message, call.ID))
		result, err := canonicalToolFromSlot(ctx, r, "tool_unavailable", message)
		if err != nil {
			return err
		}
		result, err = canonicalToolHooks(ctx, r, agent, call, result)
		if err != nil {
			return err
		}
		return settleCanonicalTool(ctx, r, input, call, reg, result, "failed", message, nil)
	}
	parked := taskCheckpointMap(task.State.Checkpoint)
	replay := "unsafe"
	if reg.offer.ReplaySafe {
		replay = "safe"
	}
	intent := JSON{"phase": "execute", "arguments": parked["arguments"], "replay": replay}
	rememberResolvedTool(intent, input, call)
	if value, found := parked["checkpoint"]; found {
		intent["checkpoint"] = value
	}
	if wake := task.State.Wake; wake != nil {
		data, err := json.Marshal(wake)
		if err != nil {
			return err
		}
		var value any
		if err = decodePublicJSON(data, &value); err != nil {
			return err
		}
		intent["wake"] = value
	}
	if err := r.Commit(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
		if err := canonicalToolSlotUpdate(tx, r.taskID, r.conversation, func(slot JSON) {
			slot["status"] = "running"
			clearCanonicalToolOutput(slot)
		}); err != nil {
			return nil, err
		}
		return &TaskState{Status: "running", Checkpoint: intent}, nil
	}); err != nil {
		return err
	}
	return runCanonicalTool(ctx, r, input, call, agent, reg, unwrapToolArgumentValue(parked["arguments"]), toolResume{wake: task.State.Wake, checkpoint: parked["checkpoint"]})
}

func (a *ToolAPI) checkToolStarts(implicit bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancelling {
		//lint:ignore ST1005 Exact pinned cancel API error.
		return fmt.Errorf("Tool %s cannot start nested calls or tasks in cancel", a.checkpoint.Offer.Name)
	}
	if implicit && a.Wake != nil {
		//lint:ignore ST1005 Exact pinned tool wake error.
		return fmt.Errorf("Tool call %s needs explicit keys after a wake", a.checkpoint.CallID)
	}
	return nil
}

func canonicalCancelPark(ctx context.Context, r *TaskRuntime, input canonicalToolInput, call goai.ToolCall, reg registeredTool, arguments, checkpoint any) error {
	if reg.cancel == nil {
		return nil
	}
	api := &ToolAPI{Checkpoint: checkpoint, cancelling: true, h: r.harness,
		task: Task{ID: r.taskID, Conversation: r.conversation}, checkpoint: toolCheckpoint{Offer: reg.offer, CallID: call.ID},
		active: true, ctx: ctx, runtime: r, canonicalInput: input}
	api.environment, api.environmentErr = resolveEnvironment(ctx, r.harness.life, r.harness, r, r.conversation, false)
	api.environmentResolved = true
	err := api.environmentErr
	if err == nil {
		args, copyErr := copyScopedToolValue(unwrapToolArgumentValue(arguments), call.HasStreamingArguments(), r.harness.session.limits)
		err = copyErr
		if err == nil {
			func() {
				defer func() {
					if panicValue := recover(); panicValue != nil {
						err = fmt.Errorf("%v", panicValue)
					}
				}()
				err = reg.cancel(ctx, args, api)
			}()
		}
	}
	if sealErr := api.seal(); err == nil {
		err = sealErr
	}
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		r.reportExtensionError(err, reg.extension)
	}
	return nil
}

// An abort can land before the run saves its park. The abort handler will see
// the old checkpoint, so this attempt cleans up using the refused park's value.
func cleanupRefusedToolPark(r *TaskRuntime, input canonicalToolInput, call goai.ToolCall, reg registeredTool, args any, park *ToolPark) bool {
	ctx := r.harness.life
	task, found, err := r.Task(ctx, r.taskID)
	if err != nil || !found || !task.AbortRequested {
		return false
	}
	var checkpoint any
	switch {
	case park.Sleep != nil && park.Wait == nil:
		checkpoint = park.Sleep.Checkpoint
	case park.Wait != nil && park.Sleep == nil:
		checkpoint = park.Wait.Checkpoint
	default:
		return true
	}
	_ = canonicalCancelPark(ctx, r, input, call, reg, args, checkpoint)
	return true
}

func clearCanonicalToolOutput(slot JSON) {
	delete(slot, "output")
	delete(slot, "droppedBytes")
	delete(slot, "droppedLines")
}

func (a *ToolAPI) recordBasePark(park *ToolPark) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active {
		if a.baseParks == nil {
			a.baseParks = make(map[*ToolPark]struct{})
		}
		a.baseParks[park] = struct{}{}
	}
}

func (a *ToolAPI) hasBasePark(park *ToolPark) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, found := a.baseParks[park]
	return found
}

// Only an interrupted tool run loses children that depend on it. A tool
// waiting between runs will reattach by the same durable child keys.
func toolKeepsChildren(owner Task) bool {
	if !canonicalToolRecord(owner) || terminalStatus(owner.Status) || taskHasDecidedOutcome(owner) {
		return false
	}
	phase := taskCheckpointMap(owner.Execution.Native.State.Checkpoint)["phase"]
	return phase == "call" || phase == "parked"
}

func createKeyedToolTask(tx *Tx, caller ID, callID string, def *TaskDefinition, input any, options TaskOptions) (ID, error) {
	member, err := tx.AcquireDocument(canonicalNestedCallDoc, caller, &options.Key, nil)
	if err != nil {
		return 0, err
	}
	value, err := member.Get()
	if err != nil {
		return 0, err
	}
	if id := submissionEntryID(value["taskId"]); id != 0 {
		if value["kind"] == "task" {
			existing, found, err := tx.Task(id)
			if err != nil {
				return 0, err
			}
			if found && existing.Kind == def.Kind() && existing.Input != nil {
				candidate, err := ownJSONValue(input, tx.limits)
				if err != nil {
					return 0, err
				}
				if equalJSONValue(existing.Input.Value, candidate) {
					return id, nil
				}
			}
		}
		return 0, fmt.Errorf("Key %s of tool call %s was already used for another call or task", options.Key, callID)
	}
	id, err := tx.CreateTask(def, input, options)
	if err != nil {
		return 0, err
	}
	value["kind"], value["taskId"] = "task", id
	return id, member.Set(value)
}
