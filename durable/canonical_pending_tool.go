package durable

import (
	"context"
	"fmt"
	"slices"
	"strings"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/internal/quickjs"
)

const pendingToolUntilMemo = "pi.tool.pendingUntil"

func pendingToolDeadline(value any) (int64, bool) {
	deadline, valid := exactNumber(value)
	if !valid || !deadline.IsInt() || !deadline.Num().IsInt64() {
		return 0, false
	}
	return deadline.Num().Int64(), true
}

// A v5 namespace sleeper is a confirmed pre-execution wait. In particular,
// an ordinary tool-gate sleeper or an imported timer without the deadline
// memo cannot keep a bound invocation waiting on an idle tool.
func pendingNamespaceGateSleep(task Task) bool {
	if !parkedAtToolGate(task) {
		return false
	}
	native := task.Execution.Native
	if native.Version != 5 || native.Input == nil || !native.Input.Present || native.State.Until == nil || len(native.State.Signals) != 0 {
		return false
	}
	input := taskCheckpointMap(native.Input.Value)
	namespace, _ := input["namespace"].(string)
	name, _ := taskCheckpointMap(input["call"])["name"].(string)
	parent, valid := exactNumber(input["parent"])
	if input["kind"] != "nested" || !validToolName(namespace) || !validToolName(name) || !toolUnderNamespace(name, namespace) ||
		!valid || !parent.IsInt() || !parent.Num().IsUint64() || ID(parent.Num().Uint64()) != task.Owner {
		return false
	}
	memo := native.Memos[pendingToolUntilMemo]
	if memo == nil || !memo.Present {
		return false
	}
	deadline, valid := pendingToolDeadline(memo.Value)
	return valid && deadline == *native.State.Until
}

func toolUnderNamespace(name, namespace string) bool {
	suffix, ok := strings.CutPrefix(name, namespace+"__")
	return ok && suffix != ""
}

func validResolvedPendingTool(namespace, original, tool string) bool {
	return validToolName(tool) && toolUnderNamespace(tool, namespace) && quickjs.ComparableName(original) == quickjs.ComparableName(tool)
}

func findPendingTool(pins map[string]registeredTool, namespace, name string) (registeredTool, bool) {
	wanted := quickjs.ComparableName(name)
	var match registeredTool
	found := false
	for candidate, tool := range pins {
		if !toolUnderNamespace(candidate, namespace) || !toolCallerAllowed(tool.offer, "tools") || quickjs.ComparableName(candidate) != wanted {
			continue
		}
		if found {
			return registeredTool{}, false
		}
		match, found = tool, true
	}
	return match, found
}

func rememberResolvedTool(checkpoint JSON, input canonicalToolInput, call goai.ToolCall) {
	if input.Namespace != "" && input.Call.Name != call.Name {
		checkpoint["tool"] = call.Name
	}
}

// A registry wake refreshes the phase-local selection, never an old closure.
// The first wait's deadline is a durable memo so installs and reopen cannot
// extend it. An empty message means this phase has committed a gate sleep.
func (r *TaskRuntime) waitForPendingTool(ctx context.Context, agent agentState, input canonicalToolInput, name string) (string, error) {
	message := fmt.Sprintf("Tool %s is not available", name)
	if input.Kind != "nested" || input.Namespace == "" {
		return message, nil
	}
	resolved, err := r.phaseAgent(ctx)
	if err != nil {
		return "", err
	}
	for _, ns := range resolved.agent.codemodeNamespaces.declarations {
		if ns.Name != input.Namespace || !ns.Pending {
			continue
		}
		now, err := r.Now()
		if err != nil {
			return "", err
		}
		memo, err := r.MemoCandidate(ctx, pendingToolUntilMemo, now+60_000)
		if err != nil {
			return "", err
		}
		until, valid := pendingToolDeadline(memo)
		if !valid {
			return "", reject("invalid pending tool deadline")
		}
		if now >= until {
			return message + ": " + input.Namespace + " is still connecting after a minute", nil
		}
		snapshot, err := r.Registry()
		if err != nil {
			return "", err
		}
		return "", r.Commit(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
			tx.toolGatePublication = &snapshot.publication
			if err := canonicalToolSlotUpdate(tx, r.taskID, r.conversation, func(slot JSON) {
				slot["status"] = "sleeping"
			}); err != nil {
				return nil, err
			}
			return &TaskState{Status: "sleeping", Checkpoint: JSON{"phase": "call"}, Until: &until}, nil
		})
	}
	_, pins, _, _, err := r.phaseSelection().selectedTools(r.harness.selectionAgent(agent), r.harness.session.limits, false, r.reportError)
	if err != nil {
		return "", err
	}
	var names []string
	for candidate, tool := range pins {
		if toolUnderNamespace(candidate, input.Namespace) && toolCallerAllowed(tool.offer, "tools") {
			names = append(names, candidate)
		}
	}
	if len(names) == 0 {
		return message + ": " + input.Namespace + " has no tools", nil
	}
	slices.Sort(names)
	message += ": " + input.Namespace + " has no such tool. Its tools: " + strings.Join(names[:min(len(names), 10)], ", ")
	if len(names) > 10 {
		message += ", ..."
	}
	return message, nil
}

func codemodeDeclaredTool(start CodemodeStart, name string) bool {
	return slices.ContainsFunc(start.Tools, func(t CodemodeToolDescription) bool { return t.Name == name })
}

func codemodePendingNamespace(start CodemodeStart, name string) string {
	var found string
	for _, namespace := range start.Namespaces {
		if namespace.Pending && len(namespace.Name) > len(found) && toolUnderNamespace(name, namespace.Name) {
			found = namespace.Name
		}
	}
	return found
}

func codemodeToolAllowed(start CodemodeStart, names map[string]bool, name string) bool {
	return names[name] || validToolName(name) && codemodePendingNamespace(start, name) != ""
}
