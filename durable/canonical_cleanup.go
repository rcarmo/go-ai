package durable

import (
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/internal/jsonparse"
)

const nestedToolSummaryErrorUnits = 500

// nestedToolSummary truncates at a UTF-16 code-unit boundary, matching the
// caller-visible JavaScript string limit. Clone the retained slice so a live
// slot never keeps the larger diagnostic/output backing string alive.
func nestedToolSummaryText(value string) string {
	units, err := jsonparse.StringCodeUnits(value)
	if err != nil {
		return strings.Clone(value)
	}
	if len(units) > nestedToolSummaryErrorUnits {
		units = units[:nestedToolSummaryErrorUnits]
	}
	var escaped strings.Builder
	escaped.Grow(2 + len(units)*6)
	escaped.WriteByte('"')
	for _, unit := range units {
		fmt.Fprintf(&escaped, `\u%04x`, unit)
	}
	escaped.WriteByte('"')
	owned, err := jsonparse.ParseJSONValue(escaped.String(), true)
	if err != nil {
		return strings.Clone(value)
	}
	if exceptional, ok := owned.(goai.UTF16String); ok {
		return exceptional.WTF8()
	}
	return owned.(string)
}

type canonicalNestedSummary = JSON

// Go cannot persist isolated surrogate code units as ordinary JSON strings.
// Only the LiveDoc projection path calls this copier, after its carrier-bearing
// value passed ordinary bounded JSON validation. The private argument wrapper
// is inaccessible to application JSON and preserves UTF-16 while reset ops are
// owned; ordinary ApplyOperations inputs still follow the generic strict walk.
func scopeCanonicalNestedSummaryValue(value any) any {
	root := generationObject(value)
	if root == nil {
		return value
	}
	owned := cloneJSONValue(reflect.ValueOf(root)).(map[string]any)
	items, _ := owned["nestedTools"].([]any)
	for _, raw := range items {
		summary := generationObject(generationObject(raw)["summary"])
		if exceptional, ok := summary["error"].(goai.UTF16String); ok {
			summary["error"] = sourceToolArguments{exceptional}
		}
	}
	return owned
}

func scopeCanonicalNestedSummaryOperations(operations []Operation) []Operation {
	scoped := make([]Operation, len(operations))
	copy(scoped, operations)
	for index, operation := range scoped {
		if len(operation) == 2 && operation[0] == "r" {
			scoped[index] = Operation{operation[0], scopeCanonicalNestedSummaryValue(operation[1])}
		}
	}
	return scoped
}

func applyPublicLiveOperations(value, operations ReadonlyValue, l Limits) (any, error) {
	if value == nil || operations == nil {
		return nil, reject("opaque live replay requires readonly values")
	}
	owned := value.immutableNode().copy(true)
	ownedOps := operations.immutableNode().copy(true)
	raw, ok := ownedOps.([]any)
	if !ok {
		return nil, reject("opaque live replay operations must be an array")
	}
	ops := make([]Operation, len(raw))
	for index, item := range raw {
		tuple, ok := item.([]any)
		if !ok {
			return nil, reject("opaque live replay operation must be a tuple")
		}
		ops[index] = Operation(tuple)
	}
	return ApplyOperations(owned, ops, l)
}

func unwrapCanonicalNestedSummaryOperations(value any) any {
	root, ok := value.(map[string]any)
	if !ok {
		return value
	}
	items, _ := root["nestedTools"].([]any)
	for _, raw := range items {
		summary := generationObject(generationObject(raw)["summary"])
		if scoped, ok := summary["error"].(sourceToolArguments); ok {
			summary["error"] = scoped.value
		}
	}
	return root
}

func hasCanonicalPublicSummaryUTF16(value JSON) bool {
	items, _ := value["nestedTools"].([]any)
	for _, raw := range items {
		if _, ok := generationObject(generationObject(raw)["summary"])["error"].(goai.UTF16String); ok {
			return true
		}
	}
	return false
}

func hasCanonicalNestedSummaryCarrier(value JSON) bool {
	items, _ := value["nestedTools"].([]any)
	for _, raw := range items {
		if generationObject(generationObject(raw)["summary"])["utf16Error"] != nil {
			return true
		}
	}
	return false
}

func projectCanonicalNestedSummaries(value JSON, l Limits) (JSON, error) {
	if !hasCanonicalNestedSummaryCarrier(value) {
		return value, nil
	}
	value, err := copyObject(value, l)
	if err != nil {
		return nil, err
	}
	items, _ := value["nestedTools"].([]any)
	for _, raw := range items {
		slot := generationObject(raw)
		summary := generationObject(slot["summary"])
		if summary == nil {
			continue
		}
		rawCarrier, found := summary["utf16Error"]
		if !found {
			continue
		}
		var carrier struct {
			Items []string `json:"items"`
		}
		if err := fromObject(JSON{"items": rawCarrier}, &carrier, l); err != nil {
			return nil, err
		}
		decoded, err := decodeArgumentCarrier(carrier.Items, l)
		if err != nil {
			return nil, err
		}
		text, err := jsonparse.UTF16Text(decoded.ArgumentsError)
		if err != nil {
			return nil, err
		}
		if _, exceptional := text.(goai.UTF16String); exceptional {
			summary["error"] = sourceToolArguments{text}
		} else {
			summary["error"] = text
		}
		delete(summary, "utf16Error")
	}
	return value, nil
}

func publicCanonicalLiveValue(value JSON, l Limits) (ReadonlyValue, error) {
	projected, err := projectCanonicalNestedSummaries(value, l)
	if err != nil {
		return nil, err
	}
	root, err := freezeImmutableValue(map[string]any(projected))
	if err != nil {
		return nil, err
	}
	return readonlyValue(root), nil
}

func canonicalNestedDiagnostics(diagnostics []ToolDiagnostic, l Limits) (items any, witness any, err error) {
	wire, err := dtoObject(MessageReceipt{Role: goai.RoleToolResult, Content: []goai.ContentBlock{}, IsError: true, ErrorCode: "invalid_arguments", Diagnostics: diagnostics}, l)
	if err != nil {
		return nil, nil, err
	}
	return wire["diagnostics"], wire["utf16Arguments"], nil
}

func canonicalNestedToolSummary(nested JSON, diagnostics []ToolDiagnostic, content []goai.ContentBlock, l Limits) (JSON, error) {
	summary := canonicalNestedSummary{"isError": nested["isError"]}
	for _, key := range []string{"durationMs", "usage"} {
		if value, found := nested[key]; found {
			summary[key] = value
		}
	}
	if isError, _ := nested["isError"].(bool); !isError {
		return summary, nil
	}
	var errors []string
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == "error" {
			errors = append(errors, diagnostic.Message)
		}
	}
	var text string
	if len(errors) > 0 {
		text = strings.Join(errors, "\n")
	} else {
		parts := make([]string, 0, len(content))
		for _, block := range content {
			if block.Type == "text" {
				parts = append(parts, block.Text)
			}
		}
		text = strings.Join(parts, "\n")
	}
	if text != "" {
		text = nestedToolSummaryText(text)
		if utf8.ValidString(text) {
			summary["error"] = text
		} else {
			chunks, err := encodeArgumentCarrier(JSON{}, text, l, l.MaxDocumentBytes)
			if err != nil {
				return nil, err
			}
			summary["utf16Error"] = chunks
		}
	}
	return summary, nil
}

func removeCanonicalNestedToolSlots(live JSON, taskID ID) {
	items, _ := live["nestedTools"].([]any)
	if len(items) == 0 {
		return
	}
	removed := map[ID]bool{taskID: true}
	for changed := true; changed; {
		changed = false
		for _, raw := range items {
			slot := generationObject(raw)
			if removed[submissionEntryID(slot["parentTaskId"])] && !removed[submissionEntryID(slot["taskId"])] {
				removed[submissionEntryID(slot["taskId"])] = true
				changed = true
			}
		}
	}
	kept := make([]any, 0, len(items))
	for _, raw := range items {
		if !removed[submissionEntryID(generationObject(raw)["parentTaskId"])] {
			kept = append(kept, raw)
		}
	}
	if len(kept) == 0 {
		delete(live, "nestedTools")
	} else {
		live["nestedTools"] = kept
	}
}

// Source live.ts settleSchedulerOutcome: scheduler-written outcomes clean up
// only at the terminal transition, after ordinary owned work has ended.
func canonicalSchedulerOutcome(tx *Tx, task Task, outcome TaskOutcome) error {
	if outcome.Status != "faulted" && outcome.Status != "orphaned" {
		return nil
	}
	if task.Kind != "pi.generation" && task.Kind != "pi.tool" && task.Kind != "pi.compaction" {
		return nil
	}
	doc, err := builtin(tx, task.Conversation, "pi.live")
	if err != nil {
		return err
	}
	live, err := doc.Get()
	if err != nil {
		return err
	}
	cutOff := false
	if outcome.Error != nil && outcome.Error.Detail != nil {
		cutOff = generationObject(outcome.Error.Detail.Value)["reason"] == "restart_limit"
	}
	if task.Kind == "pi.tool" {
		for _, key := range []string{"tools", "nestedTools"} {
			items, _ := live[key].([]any)
			for _, raw := range items {
				slot := generationObject(raw)
				if submissionEntryID(slot["taskId"]) == task.ID {
					slot["status"] = "done"
					for _, field := range []string{"output", "droppedBytes", "droppedLines", "details", "diagnostics"} {
						delete(slot, field)
					}
				}
			}
		}
		removed := map[ID]bool{task.ID: true}
		items, _ := live["nestedTools"].([]any)
		kept := []any{}
		for _, raw := range items {
			slot := generationObject(raw)
			if removed[submissionEntryID(slot["parentTaskId"])] {
				removed[submissionEntryID(slot["taskId"])] = true
			} else {
				kept = append(kept, raw)
			}
		}
		if len(kept) == 0 {
			delete(live, "nestedTools")
		} else {
			live["nestedTools"] = kept
		}
	} else if task.Kind == "pi.compaction" {
		items, _ := live["compactions"].([]any)
		kept := []any{}
		for _, raw := range items {
			slot := generationObject(raw)
			if submissionEntryID(slot["taskId"]) != task.ID {
				kept = append(kept, raw)
				continue
			}
			if !cutOff {
				message := outcome.Reason
				if outcome.Error != nil {
					message = outcome.Error.Message
				}
				live["compactionFailure"] = JSON{"taskId": task.ID, "trigger": slot["trigger"], "error": message}
			}
		}
		if len(kept) == 0 {
			delete(live, "compactions")
		} else {
			live["compactions"] = kept
		}
	} else {
		if submissionEntryID(generationObject(live["run"])["taskId"]) != task.ID {
			return nil
		}
		if answer := submissionEntryID(generationObject(generationObject(live["run"])["yield"])["answer"]); answer != 0 {
			if err := canonicalEndRun(tx, live, task.ID, answer, "", nil); err != nil {
				return err
			}
			return doc.Set(live)
		}
		if !cutOff {
			if err := canonicalConvertPartial(tx, task.Conversation, live); err != nil {
				return err
			}
		}
		reason, detail := "orphaned", outcome.Reason
		var override []SubmissionSettlement
		if outcome.Status == "faulted" {
			reason = "faulted"
			if cutOff {
				reason = "aborted"
			}
			detail = outcome.Error.Message
		} else {
			override = []SubmissionSettlement{{Status: "unanswered", Reason: outcome.Reason}}
		}
		if err := canonicalEndRun(tx, live, task.ID, 0, reason, &detail, override...); err != nil {
			return err
		}
	}
	return doc.Set(live)
}
