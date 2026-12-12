package durable

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	goai "github.com/rcarmo/go-ai"
)

// ToolTask is the source pi.tool v5 token for call, execute and parked states.
var canonicalToolOnce sync.Once
var canonicalToolDefinition *TaskDefinition

func ToolTask() *TaskDefinition {
	canonicalToolOnce.Do(func() {
		var err error
		canonicalToolDefinition, err = DefineTask(TaskDefinitionOptions{Kind: "pi.tool", Version: 5, Initial: func(any) (JSON, error) { return JSON{"phase": "call"}, nil }, Migrate: func(input, checkpoint any, version uint64) (any, JSON, error) {
			if version == 1 {
				out := JSON{"kind": "model"}
				for key, value := range generationObject(input) {
					out[key] = value
				}
				input = out
			}
			return input, taskCheckpointMap(checkpoint), nil
		}, Phases: map[string]TaskPhase{"call": canonicalToolCallPhase, "execute": canonicalToolExecutePhase, "parked": canonicalToolParkedPhase}, Abort: canonicalToolAbort})
		if err != nil {
			panic(err)
		}
	})
	return canonicalToolDefinition
}

type canonicalToolInput struct {
	Kind         string            `json:"kind"`
	Assistant    ID                `json:"assistant,omitempty"`
	CallID       string            `json:"callId,omitempty"`
	Unoffered    bool              `json:"unoffered,omitempty"`
	Parent       ID                `json:"parent,omitempty"`
	ParentCallID string            `json:"parentCallId,omitempty"`
	Key          string            `json:"key,omitempty"`
	Namespace    string            `json:"namespace,omitempty"`
	Call         goai.ContentBlock `json:"call,omitempty"`
	Progress     *bool             `json:"progress,omitempty"`
}

func readCanonicalTool(ctx context.Context, task TaskRecord, r *TaskRuntime) (canonicalToolInput, goai.ToolCall, error) {
	var input canonicalToolInput
	if task.Input == nil {
		return input, goai.ToolCall{}, reject("task record input is absent")
	}
	if err := fromObject(taskCheckpointMap(task.Input.Value), &input, r.harness.session.limits); err != nil {
		return input, goai.ToolCall{}, err
	}
	block := input.Call
	if input.Kind != "nested" {
		entry, found, err := r.Entry(ctx, input.Assistant)
		if err != nil {
			return input, goai.ToolCall{}, err
		}
		foundCall := false
		if found && entry.Kind == assistantEntryKind && len(entry.Model) > 0 && entry.Model[0].Role == goai.RoleAssistant {
			for _, value := range entry.Model[0].Content {
				if value.Type == "toolCall" && value.ID == input.CallID {
					block = value
					foundCall = true
					break
				}
			}
		}
		if !foundCall {
			return input, goai.ToolCall{}, fmt.Errorf("Entry %d has no tool call %s", input.Assistant, input.CallID)
		}
	}
	call := goai.ToolCall{ID: block.ID, Name: block.Name, Arguments: block.Arguments}
	if input.Namespace != "" {
		if input.Kind != "nested" || !validToolName(input.Namespace) || !toolUnderNamespace(call.Name, input.Namespace) {
			return input, goai.ToolCall{}, reject("invalid nested tool namespace")
		}
		if recorded, exists := taskCheckpointMap(task.State.Checkpoint)["tool"]; exists {
			tool, ok := recorded.(string)
			if !ok || !validResolvedPendingTool(input.Namespace, call.Name, tool) {
				return input, goai.ToolCall{}, reject("invalid resolved tool alias")
			}
			call.Name = tool
		}
	}
	if block.HasStreamingArguments() {
		call.SetStreamingArguments(block.Arguments, block.ArgumentsError)
	}
	r.toolTelemetry(call.Name, call.ID)
	return input, call, nil
}

func canonicalToolSelection(ctx context.Context, r *TaskRuntime, input canonicalToolInput, call goai.ToolCall) (agentState, registeredTool, bool, error) {
	return canonicalToolSelect(ctx, r, input, call, false)
}

func canonicalToolSelect(ctx context.Context, r *TaskRuntime, input canonicalToolInput, call goai.ToolCall, allowAlias bool) (agentState, registeredTool, bool, error) {
	selected, err := r.Agent(ctx)
	if err != nil {
		return agentState{}, registeredTool{}, false, err
	}
	state, err := r.harness.agent(selected.Configuration)
	if err != nil {
		return state, registeredTool{}, false, err
	}
	if input.Kind == "model" && input.Unoffered {
		return state, registeredTool{}, false, nil
	}
	var pins map[string]registeredTool
	if input.Kind == "nested" {
		_, pins, _, _, err = r.phaseSelection().selectedTools(r.harness.selectionAgent(state), r.harness.session.limits, false, r.reportError)
	} else {
		_, pins, _, _, err = r.phaseSelection().selectedGeneration(r.harness.selectionAgent(state), r.harness.session.limits, r.reportError)
	}
	reg, found := pins[call.Name]
	caller := "model"
	if input.Kind == "nested" {
		caller = "tools"
	}
	if found && toolCallerAllowed(reg.offer, caller) || !allowAlias || input.Namespace == "" {
		return state, reg, found && toolCallerAllowed(reg.offer, caller), err
	}
	reg, found = findPendingTool(pins, input.Namespace, call.Name)
	return state, reg, found, err
}

func canonicalToolError(code, message string) ToolResult {
	diagnostic := ToolDiagnostic{Severity: "error", Code: code, Message: message}
	// Preparation/validation errors are generated in the same argument domain
	// as parser diagnostics; preserve an original isolated UTF-16 message.
	if code == "invalid_arguments" && !utf8.ValidString(message) {
		diagnostic.argumentError = true
	}
	return ToolResult{IsError: true, Blocks: []goai.ContentBlock{}, harnessResult: true, Diagnostics: []ToolDiagnostic{diagnostic}}
}

func canonicalToolHooks(ctx context.Context, r *TaskRuntime, agent agentState, call goai.ToolCall, result ToolResult) (ToolResult, error) {
	for _, hook := range r.phaseSelection().selectedToolHooks(r.harness.selectionAgent(agent)) {
		if hook.AfterTool == nil {
			continue
		}
		owned, err := detachToolResult(result, r.harness.session.limits)
		if err != nil {
			return ToolResult{}, err
		}
		next, err := callAfterTool(ctx, hook.AfterTool, call, owned, r)
		if err != nil {
			if ctx.Err() != nil {
				return ToolResult{}, ctx.Err()
			}
			r.reportExtensionError(err, hook.extension)
			continue
		}
		if next != nil {
			// A copied hook result retains the omitted-output arm only while
			// it keeps that output; replacing it must discard its truncation.
			retained := result.usesRetainedOutput && next.usesRetainedOutput && next.Content == result.Content && next.Blocks == nil && result.Blocks == nil
			result, err = detachToolResult(*next, r.harness.session.limits)
			result.usesRetainedOutput = retained
			if err != nil {
				return ToolResult{}, err
			}
		}
	}
	return result, nil
}

func canonicalToolCallPhase(ctx context.Context, task TaskRecord, r *TaskRuntime) error {
	input, call, err := readCanonicalTool(ctx, task, r)
	if err != nil {
		return err
	}
	agent, reg, found, err := canonicalToolSelect(ctx, r, input, call, true)
	if err != nil {
		return err
	}
	if found && input.Namespace != "" && call.Name != reg.offer.Name {
		call.Name = reg.offer.Name
		r.toolTelemetry(call.Name, call.ID)
	}
	if task.Restarts >= r.harness.RestartLimit() {
		return canonicalToolCutOff(ctx, task, r, input, call, agent, reg)
	}
	rejectCall := func(result ToolResult) error {
		result, err := canonicalToolHooks(ctx, r, agent, call, result)
		if err != nil {
			return err
		}
		result.harnessResult = true
		return settleCanonicalTool(ctx, r, input, call, reg, result, "completed", "", nil)
	}
	if !found {
		message, err := r.waitForPendingTool(ctx, agent, input, call.Name)
		if err != nil || message == "" {
			return err
		}
		return rejectCall(canonicalToolError("tool_unavailable", message))
	}
	if call.ArgumentsError != "" {
		return rejectCall(ToolResult{IsError: true, harnessResult: true, Blocks: []goai.ContentBlock{}, Diagnostics: []ToolDiagnostic{{Severity: "error", Code: "invalid_arguments", Message: fmt.Sprintf(`Invalid arguments for tool "%s": %s`, call.Name, call.ArgumentsError), argumentError: true}}})
	}
	args, err := validateScopedArguments(ctx, reg, call.Arguments, r.harness.session.limits, call.HasStreamingArguments())
	if err != nil {
		return rejectCall(canonicalToolError("invalid_arguments", err.Error()))
	}
	for _, hook := range r.phaseSelection().selectedToolHooks(r.harness.selectionAgent(agent)) {
		if hook.BeforeTool == nil {
			continue
		}
		copy, err := copyScopedToolValue(args, call.HasStreamingArguments(), r.harness.session.limits)
		if err != nil {
			return err
		}
		checked := call
		checked.Arguments = toolCallArgumentValue(copy)
		decision, err := callBeforeTool(ctx, hook.BeforeTool, checked, r)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return rejectCall(canonicalToolError("blocked", "Tool call blocked: "+err.Error()))
		}
		if decision != nil {
			if decision.Block != "" {
				return rejectCall(canonicalToolError("blocked", "Tool call blocked: "+decision.Block))
			}
			if sleep := decision.Sleep; sleep != nil {
				snapshot, err := r.Registry()
				if err != nil {
					return err
				}
				err = r.Commit(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
					tx.toolGatePublication = &snapshot.publication
					if err := canonicalToolSlotUpdate(tx, r.taskID, r.conversation, func(slot JSON) {
						slot["status"] = "sleeping"
					}); err != nil {
						return nil, err
					}
					return &TaskState{Status: "sleeping", Checkpoint: JSON{"phase": "call"}, Until: sleep.Until, Signals: sleep.Signals}, nil
				})
				if err == nil || ctx.Err() != nil || r.harness.closing.Load() || r.harness.session.failure() != nil {
					return err
				}
				return rejectCall(canonicalToolError("invalid_park", fmt.Sprintf("Tool call %s cannot wait at its gates: %v", call.ID, err)))
			}
			if decision.Arguments != nil {
				args = decision.Arguments
			}
		}
	}
	checked := reg
	checked.prepare = nil
	args, err = validateScopedArguments(ctx, checked, args, r.harness.session.limits, call.HasStreamingArguments())
	if err != nil {
		return rejectCall(canonicalToolError("invalid_arguments", err.Error()))
	}
	if err := r.commitProgress(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
		return nil, canonicalToolSlotUpdate(tx, r.taskID, r.conversation, func(slot JSON) {
			slot["status"] = "running"
			if input.Kind == "nested" {
				slot["arguments"] = args
				slot["name"] = call.Name
			}
		})
	}); err != nil {
		return err
	}
	replay := "unsafe"
	if reg.offer.ReplaySafe {
		replay = "safe"
	}
	var checkpointArguments any = args
	if call.HasStreamingArguments() {
		checkpointArguments = sourceToolArguments{args}
	}
	if err := r.Commit(ctx, func(*Tx, TaskRecord) (*TaskState, error) {
		checkpoint := JSON{"phase": "execute", "arguments": checkpointArguments, "replay": replay}
		rememberResolvedTool(checkpoint, input, call)
		return &TaskState{Status: "running", Checkpoint: checkpoint}, nil
	}); err != nil {
		return err
	}
	return runCanonicalTool(ctx, r, input, call, agent, reg, args, toolResume{})
}

func canonicalToolExecutePhase(ctx context.Context, task TaskRecord, r *TaskRuntime) error {
	input, call, err := readCanonicalTool(ctx, task, r)
	if err != nil {
		return err
	}
	agent, reg, found, err := canonicalToolSelection(ctx, r, input, call) // replay requires the exact recorded name
	if err != nil {
		return err
	}
	if task.Restarts >= r.harness.RestartLimit() {
		return canonicalToolCutOff(ctx, task, r, input, call, agent, reg)
	}
	cp := taskCheckpointMap(task.State.Checkpoint)
	if cp["replay"] == "safe" && found && reg.offer.ReplaySafe {
		args := unwrapToolArgumentValue(cp["arguments"])
		// Recovery removes stale output durably before another effect. This
		// source Runtime.commit is immediate, not a progress publication.
		if err := r.Commit(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
			return nil, canonicalToolSlotUpdate(tx, r.taskID, r.conversation, func(slot JSON) {
				clearCanonicalToolOutput(slot)
				if cp["wake"] == nil {
					delete(slot, "details")
					delete(slot, "diagnostics")
				}
				slot["status"] = "running"
				if input.Kind == "nested" {
					slot["arguments"] = args
				}
			})
		}); err != nil {
			return err
		}
		return runCanonicalTool(ctx, r, input, call, agent, reg, args, resumedToolFromCheckpoint(cp))
	}
	if found && cp["wake"] != nil {
		if err := canonicalCancelPark(ctx, r, input, call, reg, cp["arguments"], cp["checkpoint"]); err != nil {
			return err
		}
	}
	message := fmt.Sprintf("Tool %s was interrupted and may have partially run", call.Name)
	result, err := canonicalToolFromSlot(ctx, r, "interrupted", message)
	if err != nil {
		return err
	}
	result, err = canonicalToolHooks(ctx, r, agent, call, result)
	if err != nil {
		return err
	}
	return settleCanonicalTool(ctx, r, input, call, reg, result, "failed", message, nil)
}

func canonicalToolAbort(ctx context.Context, task TaskRecord, r *TaskRuntime) error {
	input, call, err := readCanonicalTool(ctx, task, r)
	if err != nil {
		return err
	}
	cp := taskCheckpointMap(task.State.Checkpoint)
	code, message := "aborted", fmt.Sprintf("Tool %s was aborted", call.Name)
	if input.Unoffered {
		code, message = "tool_unavailable", fmt.Sprintf("Tool %s is not available", call.Name)
	} else if task.AbortReason == "restart" {
		code, message = "abandoned", fmt.Sprintf("Tool %s was not started: its caller ended with a restart", call.Name)
		switch cp["phase"] {
		case "execute":
			code, message = "interrupted", fmt.Sprintf("Tool %s was interrupted by a restart and may have partially run", call.Name)
		case "parked":
			code, message = "abandoned", fmt.Sprintf("Tool %s was parked: its caller ended with a restart", call.Name)
		}
	}
	agent, reg, found, selectErr := canonicalToolSelection(ctx, r, input, call)
	if selectErr == nil && (cp["phase"] == "parked" || cp["phase"] == "execute" && cp["wake"] != nil) {
		if found {
			if err := canonicalCancelPark(ctx, r, input, call, reg, cp["arguments"], cp["checkpoint"]); err != nil {
				return err
			}
		} else {
			//lint:ignore ST1005 Exact pinned tool cancellation report.
			r.reportError(fmt.Errorf("Tool %s is not available: its parked call %s was not cancelled", call.Name, call.ID))
		}
	}
	result, err := canonicalToolFromSlot(ctx, r, code, message)
	if err != nil {
		return err
	}
	if selectErr == nil && task.Restarts+1 < r.harness.RestartLimit() {
		result, err = canonicalToolHooks(ctx, r, agent, call, result)
		if err != nil {
			return err
		}
	}
	return settleCanonicalTool(ctx, r, input, call, reg, result, "aborted", "", nil)
}
func canonicalToolCutOff(ctx context.Context, task TaskRecord, r *TaskRuntime, input canonicalToolInput, call goai.ToolCall, agent agentState, reg registeredTool) error {
	message := fmt.Sprintf("Tool %s was interrupted %s; it is not run again", call.Name, canonicalCutOffCount(task.Restarts))
	result, err := canonicalToolFromSlot(ctx, r, "restart_limit", message)
	if err != nil {
		return err
	}
	if task.Restarts <= r.harness.RestartLimit() {
		result, err = canonicalToolHooks(ctx, r, agent, call, result)
		if err != nil {
			return err
		}
	}
	return settleCanonicalTool(ctx, r, input, call, reg, result, "failed", message, nil, "restart_limit")
}

func canonicalToolSlot(value JSON, id ID) JSON {
	for _, key := range []string{"tools", "nestedTools"} {
		items, _ := value[key].([]any)
		for _, raw := range items {
			slot := generationObject(raw)
			if submissionEntryID(slot["taskId"]) == id {
				return slot
			}
		}
	}
	return nil
}
func canonicalToolSlotUpdate(tx *Tx, id, conversation ID, change func(JSON)) error {
	live, err := builtin(tx, conversation, "pi.live")
	if err != nil {
		return err
	}
	return live.Update(func(value JSON) error {
		if slot := canonicalToolSlot(value, id); slot != nil {
			change(slot)
		}
		return nil
	})
}
func canonicalToolFromSlot(ctx context.Context, r *TaskRuntime, code, message string) (ToolResult, error) {
	result := canonicalToolError(code, message)
	err := r.harness.session.readTasks(ctx, func(state Snapshot) error {
		for _, doc := range state.Documents {
			if doc.Kind == "pi.live" && doc.Owner == r.conversation && !doc.Retired {
				slot := canonicalToolSlot(doc.Value, r.taskID)
				if slot != nil {
					result.Content, _ = slot["output"].(string)
					if details, found := slot["details"]; found {
						result.DetailsValue, result.HasDetails = details, true
					}
					if raw, found := slot["diagnostics"]; found {
						var value struct {
							Items []ToolDiagnostic `json:"items"`
						}
						if err := fromObject(JSON{"items": raw}, &value, r.harness.session.limits); err != nil {
							return err
						}
						result.Diagnostics = append(value.Items, result.Diagnostics...)
					}
				}
				break
			}
		}
		return nil
	})
	return result, err
}

func runCanonicalTool(ctx context.Context, r *TaskRuntime, input canonicalToolInput, call goai.ToolCall, agent agentState, reg registeredTool, args any, resumed toolResume) (finalErr error) {
	current, found, err := r.Task(ctx, r.taskID)
	if err != nil {
		return err
	}
	if !found {
		return ErrSealed
	}
	api := &ToolAPI{Wake: resumed.wake, Checkpoint: resumed.checkpoint, h: r.harness, task: Task{ID: r.taskID, Conversation: r.conversation, Owner: current.Owner}, checkpoint: toolCheckpoint{Offer: reg.offer, CallID: call.ID}, active: true, ctx: ctx, runtime: r, canonicalInput: input}
	if resumed.wake != nil {
		if err := r.harness.session.readTasks(ctx, func(state Snapshot) error {
			var err error
			api.checkpoint, err = toolPresentation(state, state.Tasks[r.taskID], api.checkpoint, r.harness.session.limits)
			return err
		}); err != nil {
			return err
		}
	}
	interval := int64(100)
	if p := r.harness.resolvedSettings(RequestSettings{}).Progress; p.OutputIntervalMs != nil {
		interval = *p.OutputIntervalMs
	}
	api.progress = newRuntimeToolProgress(api.publishCanonicalProgress, func(err error) {
		if ctx.Err() == nil {
			r.reportError(err)
		}
	}, r, progressInterval(interval))
	defer func() { settleProgress(api.pendingProgress, finalErr) }()
	api.environment, api.environmentErr = resolveInvocationEnvironment(ctx, r.harness, r, r.conversation, true)
	api.environmentResolved = true
	var result ToolResult
	err = api.environmentErr
	var duration *int64
	if err == nil {
		owned, copyErr := copyScopedToolValue(args, call.HasStreamingArguments(), r.harness.session.limits)
		err = copyErr
		if err == nil {
			started := time.Now()
			func() {
				defer func() {
					if value := recover(); value != nil {
						err = fmt.Errorf("%v", value)
					}
				}()
				result, err = reg.execute(ctx, owned, api)
			}()
			elapsed := time.Since(started).Round(time.Millisecond).Milliseconds()
			duration = &elapsed
		}
	}
	executionFailed := err != nil
	if sealErr := api.seal(); err == nil {
		err = sealErr
	}
	// Source aborts immediately when execute/env throws after its signal was
	// cancelled. Only a normal late return proceeds through finalResult hooks.
	if executionFailed && ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && result.Park != nil {
		var parkErr error
		if result.Content != "" || result.Blocks != nil || result.HasStructuredOutput || result.StructuredOutput != nil || result.Details != nil || result.HasDetails || result.DetailsValue != nil || result.Diagnostics != nil || result.IsError || result.Control != nil || result.Usage != nil || result.Commit != nil {
			parkErr = reject("tool park cannot include a result")
		} else if reg.composite && !api.hasBasePark(result.Park) {
			parkErr = fmt.Errorf("a wrapper returned a park its base did not return")
		} else {
			checkpointArgs := args
			if call.HasStreamingArguments() {
				checkpointArgs = sourceToolArguments{args}
			}
			parkErr = canonicalParkTool(ctx, r, api, reg, checkpointArgs, result.Park, input, call)
			if parkErr != nil && cleanupRefusedToolPark(r, input, call, reg, args, result.Park) {
				return parkErr
			}
		}
		if parkErr == nil {
			return nil
		} else if ctx.Err() != nil {
			return parkErr
		} else {
			message := fmt.Sprintf("Tool %s returned an invalid park: %v", call.Name, parkErr)
			result, hookErr := canonicalToolHooks(ctx, r, agent, call, canonicalToolError("invalid_park", message))
			if hookErr != nil {
				return hookErr
			}
			return settleCanonicalTool(ctx, r, input, call, reg, result, "failed", fmt.Sprintf("Tool %s returned an invalid park", call.Name), nil)
		}
	}
	api.mu.Lock()
	if result.Content == "" && result.Blocks == nil {
		result.Content = api.checkpoint.Output
		result.usesRetainedOutput = true
	}
	droppedBytes, droppedLines := api.checkpoint.DroppedBytes, api.checkpoint.DroppedLines
	if result.Details == nil && !result.HasDetails && api.checkpoint.HasDetails {
		result.DetailsValue, result.HasDetails = api.checkpoint.Details, true
	}
	result.Diagnostics = append(append([]ToolDiagnostic{}, api.checkpoint.Diagnostics...), result.Diagnostics...)
	api.mu.Unlock()
	if err != nil {
		result.IsError = true
		result.Diagnostics = append(result.Diagnostics, ToolDiagnostic{Severity: "error", Code: "tool_error", Message: err.Error()})
	}
	ending, message := "completed", ""
	if err != nil {
		ending, message = "failed", fmt.Sprintf("Tool %s threw", call.Name)
	}
	result, err = canonicalToolHooks(ctx, r, agent, call, result)
	if err != nil {
		return err
	}
	// Source finalResult still runs afterTool for a tool returning after abort.
	// The cancellation fence prevents its result from being committed afterwards.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Source finalResult adds retained-output truncation after afterTool, and
	// only while the hook kept that output. Returned content replaces progress.
	if result.usesRetainedOutput && droppedBytes > 0 {
		result.Diagnostics = append(result.Diagnostics, truncatedToolOutput(droppedBytes, droppedLines, resolvedToolOutputLimits(reg.offer.OutputLimits).Retain))
	}
	structured := reg.offer.StructuredOutputSchema != nil
	result.nestedStructured = &structured
	return settleCanonicalTool(ctx, r, input, call, reg, result, ending, message, duration)
}

func (a *ToolAPI) publishCanonicalProgress() (int, error) {
	a.mu.Lock()
	value, err := dtoObject(a.checkpoint, a.h.session.limits)
	a.mu.Unlock()
	if err != nil {
		return 0, err
	}
	var cp toolCheckpoint
	if err := fromObject(value, &cp, a.h.session.limits); err != nil {
		return 0, err
	}
	if a.canonicalInput.Kind == "nested" && a.canonicalInput.Progress != nil && !*a.canonicalInput.Progress {
		return 0, nil
	}
	written := 0
	err = a.runtime.commitProgress(a.ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
		var copyErr error
		err := canonicalToolSlotUpdate(tx, a.task.ID, a.task.Conversation, func(slot JSON) {
			previous, _ := slot["output"].(string)
			if strings.HasPrefix(cp.Output, previous) {
				written += len(cp.Output) - len(previous)
			} else {
				written += len(cp.Output)
			}
			for _, key := range []string{"details", "diagnostics"} {
				if !equalJSONValue(slot[key], value[key]) {
					bytes, err := encodeBounded(value[key], tx.limits, tx.limits.MaxDocumentBytes)
					if err != nil {
						copyErr = err
						return
					}
					written += len(bytes)
				}
			}
			setToolPresentation(slot, value, cp.HasDetails)
		})
		if err == nil {
			err = copyErr
		}
		return nil, err
	})
	return written, err
}

func settleCanonicalTool(ctx context.Context, r *TaskRuntime, input canonicalToolInput, call goai.ToolCall, reg registeredTool, result ToolResult, ending, message string, duration *int64, failureReason ...string) error {
	l := r.harness.session.limits
	owned, err := detachToolResult(result, l)
	if err != nil {
		return err
	}
	if !validUsage(owned.Usage) {
		return reject("invalid contribution usage")
	}
	if err := validateToolDiagnostics(owned.Diagnostics, l); err != nil {
		return err
	}
	if err := validateToolControl(owned.Control, l); err != nil {
		return err
	}
	limits := resolvedToolOutputLimits(reg.offer.OutputLimits)
	content := []goai.ContentBlock{}
	if owned.Content != "" {
		content = append(content, goai.ContentBlock{Type: "text", Text: owned.Content})
	}
	content = append(content, owned.Blocks...)
	var original strings.Builder
	for _, block := range content {
		if block.Type == "text" {
			original.WriteString(block.Text)
		}
	}
	bounded := boundToolText(original.String(), limits)
	if len(bounded) < original.Len() {
		owned.Diagnostics = append(owned.Diagnostics, truncatedToolOutput(uint64(original.Len()-len(bounded)), outputLines(original.String())-outputLines(bounded), limits.Retain))
	}
	content = boundToolBlocks(content, limits)
	summaryContent := content
	if input.Kind == "nested" {
		if result.harnessResult {
			owned.StructuredOutput, owned.HasStructuredOutput = nil, false
		}
		if reg.offer.StructuredOutputSchema == nil {
			if !result.harnessResult || !owned.IsError {
				owned.StructuredOutput = nestedOutputValue(ToolResult{Blocks: content})
				owned.HasStructuredOutput = true
			}
		} else if !result.harnessResult {
			owned, _ = validateNestedStructuredResult(owned, reg.offer, l)
			if owned.IsError && !owned.HasStructuredOutput && len(owned.Diagnostics) < l.MaxMembers && !slices.ContainsFunc(owned.Diagnostics, func(d ToolDiagnostic) bool { return d.Severity == "error" }) {
				// A caller receives no output blocks for a schema tool. Carry
				// its bounded failure text when there is no value or diagnostic.
				var text []string
				for _, block := range content {
					if block.Type == "text" {
						text = append(text, block.Text)
					}
				}
				diagnosticLimits := ToolOutputLimits{MaxBytes: l.MaxStringBytes, MaxLines: l.MaxStringBytes, Retain: "head"}
				if message := boundToolText(strings.Join(text, "\n"), diagnosticLimits); message != "" {
					owned.Diagnostics = append(owned.Diagnostics, ToolDiagnostic{Severity: "error", Code: "tool_error", Message: message})
				}
			}
		}
	} else {
		owned = r.harness.validateModelStructuredResult(owned, reg.offer, func(err error) { r.reportExtensionError(err, reg.extension) })
	}
	if len(owned.Diagnostics) > 0 {
		block := goai.ContentBlock{Type: "text", Text: renderToolDiagnostics(owned.Diagnostics)}
		for _, diagnostic := range owned.Diagnostics {
			if diagnostic.argumentError {
				block.SetToolArgumentDiagnostic(block.Text)
				break
			}
		}
		content = append(content, block)
	}
	// Keep non-text output verbatim (tool.ts finalResult/boundContent). Large
	// transcript images use conversation-owned chunks, just as codemode output
	// does, so the bounded entry envelope never drops their payload.
	if input.Kind == "model" && len(owned.imageChunks) == 0 {
		content, owned.imageChunks, err = r.chunkTranscriptImages(ctx, content)
		if err != nil {
			return err
		}
	}
	// Every live directly-owned nested call, including those left by earlier
	// attempts, must be marked before any sibling is joined.
	children, err := r.OwnedTasks(ctx)
	if err != nil {
		return err
	}
	nestedIDs := make([]ID, 0, len(children))
	for _, child := range children {
		if child.Kind == "pi.tool" && child.Input != nil && generationObject(child.Input.Value)["kind"] == "nested" {
			nestedIDs = append(nestedIDs, child.ID)
		}
	}
	if err := r.abortOwnedNested(ctx, nestedIDs); err != nil {
		return err
	}
	madeNestedValue, _, err := r.Memo(ctx, "pi.tool.madeNestedCalls")
	if err != nil {
		return err
	}
	madeNested, _ := madeNestedValue.(bool)
	err = r.Commit(ctx, func(tx *Tx, current TaskRecord) (*TaskState, error) {
		now := r.harness.session.now()
		if current.StartedAt != nil {
			elapsed := now - *current.StartedAt
			duration = &elapsed
		}
		// Validate and stage usage against this transaction's current ledger
		// before invoking app code. A later rollback cannot undo the invocation.
		if owned.Usage != nil {
			doc, err := builtin(tx, r.conversation, "pi.usage")
			if err != nil {
				return nil, err
			}
			value, err := doc.Get()
			if err != nil {
				return nil, err
			}
			if err := addToolUsage(value, call.Name, owned.Usage, l); err != nil {
				return nil, err
			}
			if err := doc.Set(value); err != nil {
				return nil, err
			}
		}
		if owned.Commit != nil {
			before := len(tx.writes)
			if err := callToolOutcome(owned.Commit, tx); err != nil {
				return nil, reject("application outcome callback failed")
			}
			// Only writes added by the application callback are subject to this
			// scope. Usage staging above and the receipt below are runtime-owned.
			for _, write := range tx.writes[before:] {
				if (write.Op != "put-document" && write.Op != "retire-document") || write.Document == nil || strings.HasPrefix(write.Document.Kind, "pi.") || write.Document.Scope != "conversation" || write.Document.Owner != r.conversation {
					return nil, reject("tool application mutation outside scope")
				}
			}
		}
		var settled, nestedSummary JSON
		if input.Kind == "nested" {
			items, witness, err := canonicalNestedDiagnostics(owned.Diagnostics, l)
			if err != nil {
				return nil, err
			}
			if items == nil {
				items = []any{}
			}
			nested := JSON{"taskId": r.taskID, "isError": owned.IsError, "diagnostics": items}
			if witness != nil {
				nested["utf16Diagnostics"] = witness
			}
			if duration != nil {
				nested["durationMs"] = *duration
			}
			if result.nestedStructured != nil && *result.nestedStructured {
				nested["structured"] = true
			}
			if owned.HasStructuredOutput {
				nested["structuredOutput"] = owned.StructuredOutput
			}
			if owned.HasDetails {
				nested["details"] = owned.DetailsValue
			} else if owned.Details != nil {
				nested["details"] = owned.Details
			}
			if owned.Usage != nil {
				usage, err := dtoObject(*owned.Usage, l)
				if err != nil {
					return nil, err
				}
				nested["usage"] = usage
			}
			doc, err := tx.AcquireDocument(canonicalNestedCallDoc, input.Parent, &input.Key, nil)
			if err != nil {
				return nil, err
			}
			value, err := doc.Get()
			if err != nil {
				return nil, err
			}
			if submissionEntryID(value["taskId"]) != r.taskID {
				//lint:ignore ST1005 Exact pinned tool.ts nested-index error.
				return nil, fmt.Errorf("Nested call %s is not in its caller's index", call.ID)
			}
			value["result"] = nested
			if err := doc.Set(value); err != nil {
				return nil, err
			}
			nestedSummary, err = canonicalNestedToolSummary(nested, owned.Diagnostics, summaryContent, l)
			if err != nil {
				return nil, err
			}
			settled = JSON{"kind": "nested"}
		} else {
			details := owned.Details
			if owned.HasDetails && owned.DetailsValue != nil && details == nil {
				switch value := owned.DetailsValue.(type) {
				case JSON:
					details = value
				case map[string]any:
					details = JSON(value)
				}
			}
			receipt := MessageReceipt{ImageChunks: owned.imageChunks, Role: goai.RoleToolResult, ToolCallID: call.ID, ToolName: call.Name, Content: content, IsError: owned.IsError, Diagnostics: owned.Diagnostics, Timestamp: now, DurationMs: duration, Details: details, DetailsValue: owned.DetailsValue, HasDetails: owned.HasDetails, Usage: owned.Usage}
			// Ordinary diagnostics live in entry data. Only the internal
			// fallback and the UTF-16 codec witness assign a receipt code.
			if result.outcomeFallback {
				receipt.ErrorCode = "tool_outcome_rejected"
			}
			for _, diagnostic := range owned.Diagnostics {
				if diagnostic.argumentError {
					receipt.ErrorCode = "invalid_arguments"
					break
				}
			}
			wire, err := dtoObject(receipt, l)
			if err != nil {
				return nil, err
			}
			id, err := tx.mintID()
			if err != nil {
				return nil, err
			}
			if err := tx.appendMessage(id, r.conversation, r.taskID, wire); err != nil {
				return nil, err
			}
			settled = JSON{"kind": "model", "entryId": id}
			if owned.Control != nil && ending == "completed" {
				control, err := dtoObject(*owned.Control, l)
				if err != nil {
					return nil, err
				}
				settled["control"] = control
			}
		}
		if err := canonicalToolSlotUpdate(tx, r.taskID, r.conversation, func(slot JSON) {
			slot["status"] = "done"
			for _, key := range []string{"output", "details", "diagnostics", "droppedBytes", "droppedLines"} {
				delete(slot, key)
			}
			if input.Kind == "nested" {
				slot["summary"] = nestedSummary
			} else {
				slot["entry"] = settled["entryId"]
			}
		}); err != nil {
			return nil, err
		}
		if madeNested {
			live, err := builtin(tx, r.conversation, "pi.live")
			if err != nil {
				return nil, err
			}
			if err := live.Update(func(value JSON) error {
				removeCanonicalNestedToolSlots(value, r.taskID)
				return nil
			}); err != nil {
				return nil, err
			}
		}
		outcome := &TaskOutcome{Status: ending, Result: &TaskValue{Present: true, Value: settled}}
		if ending == "failed" {
			outcome.Error = &TaskOutcomeError{Message: message}
			if len(failureReason) > 0 {
				outcome.Error.Detail = &TaskValue{Present: true, Value: JSON{"reason": failureReason[0]}}
			}
		}
		// Go's private terminal envelope mirrors UTF-16 argument provenance and
		// validation diagnostics for reopen/replay. Upstream's JS task value
		// needs no separate marker because its strings retain code units.
		started := true
		if phase, _ := taskCheckpointMap(current.State.Checkpoint)["phase"].(string); phase == "call" {
			started = false
		}
		checkpoint := toolCheckpoint{StreamingArguments: call.HasStreamingArguments(), Offer: reg.offer, CallID: call.ID, Assistant: input.Assistant, Arguments: JSON{}, ArgumentsError: call.ArgumentsError, Started: started, Output: owned.Content, Details: owned.DetailsValue, HasDetails: owned.HasDetails, Diagnostics: owned.Diagnostics, Result: nil}
		for _, diagnostic := range owned.Diagnostics {
			if checkpoint.ErrorCode == "" && diagnostic.Code != "" {
				checkpoint.ErrorCode = diagnostic.Code
			}
		}
		switch arguments := call.Arguments.(type) {
		case JSON:
			checkpoint.Arguments = arguments
		case map[string]any:
			checkpoint.Arguments = JSON(arguments)
		}
		if len(content) > 0 {
			receiptCode := checkpoint.ErrorCode
			for _, diagnostic := range owned.Diagnostics {
				if diagnostic.argumentError {
					receiptCode = "invalid_arguments"
					break
				}
			}
			result := MessageReceipt{ImageChunks: owned.imageChunks, Role: goai.RoleToolResult, ToolCallID: call.ID, ToolName: call.Name, Content: content, IsError: owned.IsError, ErrorCode: receiptCode, Diagnostics: owned.Diagnostics, Details: owned.Details, DetailsValue: owned.DetailsValue, HasDetails: owned.HasDetails, Usage: owned.Usage}
			checkpoint.Result = &result
		}
		raw, err := dtoObject(checkpoint, l)
		if err != nil {
			return nil, err
		}
		return &TaskState{checkpoint: raw, Status: "terminal", Outcome: outcome}, nil
	})
	var rejected *StorageRejected
	if err != nil && owned.Commit != nil && ctx.Err() == nil && errors.As(err, &rejected) {
		cp, cpErr := canonicalToolFromSlot(ctx, r, "tool_outcome_rejected", "Tool result outcome was rejected")
		if cpErr != nil {
			return cpErr
		}
		fallback := ToolResult{Content: cp.Content, IsError: true, Usage: owned.Usage, Diagnostics: append([]ToolDiagnostic(nil), cp.Diagnostics...), outcomeFallback: true}
		r.harness.session.taskBookkeeping(func() {
			epoch := r.admissionEpoch
			r.fallbackEpoch = &epoch
		})
		defer r.harness.session.taskBookkeeping(func() { r.fallbackEpoch = nil })
		return settleCanonicalTool(ctx, r, input, call, reg, fallback, "completed", "", nil)
	}
	return err
}

var canonicalNestedCallDoc = &DocumentDefinition{options: DefinitionOptions{Kind: "pi.tool.nested-call", Version: 1, Scope: "task", Family: true, Initial: func(JSON) (JSON, error) { return JSON{}, nil }, CheckpointWhen: func(JSON, []Operation, CheckpointInfo) (bool, error) { return false, nil }}}

func canonicalToolRecord(task Task) bool {
	return task.Kind == "pi.tool" && task.Execution != nil && task.Execution.Native != nil
}
