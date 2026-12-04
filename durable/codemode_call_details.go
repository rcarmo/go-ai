package durable

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Read the sealed journal and its nested results from the same owner-guarded
// view. Report only adopted deliveries, including ones replayed after reopen.
func (r *TaskRuntime) codemodeCallDetails(ctx context.Context, key string) ([]any, []ToolDiagnostic, error) {
	rows := []any{}
	if err := r.check(); err != nil {
		return nil, nil, err
	}
	l := r.harness.session.limits
	var truncations []ToolDiagnostic
	err := r.harness.session.readTasks(ctx, func(state Snapshot) error {
		if err := r.check(); err != nil {
			return err
		}
		var journalDoc, runDoc JSON
		nested := make(map[string]JSON)
		for _, doc := range state.Documents {
			if doc.Scope != "task" || doc.Owner != r.taskID || !doc.Family || doc.Retired {
				continue
			}
			switch doc.Kind {
			case codemodeRunKind:
				if doc.Key == key {
					runDoc = doc.Value
				}
			case codemodeJournalKind:
				if doc.Key == key {
					journalDoc = doc.Value
				}
			case canonicalNestedCallDoc.options.Kind:
				if strings.HasPrefix(doc.Key, key+".c") {
					nested[doc.Key] = generationObject(doc.Value["result"])
				}
			}
		}
		if runDoc["result"] == nil || journalDoc == nil {
			return nil
		}
		var journal codemodeJournalState
		if err := fromObject(journalDoc, &journal, l); err != nil {
			return err
		}
		structured := codemodeStructuredTools(generationObject(runDoc["start"]))
		var truncated int
		delivered := make(map[int]CodemodeDelivery, len(journal.Deliveries))
		for _, delivery := range journal.Deliveries {
			delivered[delivery.Call.ID] = delivery
		}
		// Reserve space for the output and the surrounding receipt. As in the
		// source, the arguments and errors are previews, not replay inputs.
		budget := min(l.MaxDocumentBytes, l.MaxRecordBytes) / 4
		for _, call := range journal.Issued {
			if call.Global {
				continue
			}
			delivery, adopted := delivered[call.ID]
			var result JSON
			if adopted {
				result = nested[fmt.Sprintf("%s.c%d", key, call.ID)]
				if !structured[call.Name] {
					if message, found := codemodeTruncationMessage(call.Name, result, len(truncations) < codemodeMaxTruncationExamples); found {
						truncated++
						if len(truncations) < codemodeMaxTruncationExamples {
							truncations = append(truncations, codemodeTruncationWarning(message))
						}
					}
				}
			}
			if budget <= 0 {
				continue
			}
			args := "{}"
			if call.Arguments != nil {
				var buf bytes.Buffer
				encode := json.NewEncoder(&buf)
				encode.SetEscapeHTML(false)
				if err := encode.Encode(call.Arguments); err != nil {
					return err
				}
				args = strings.TrimSuffix(buf.String(), "\n")
			}
			row := JSON{"id": call.ID, "name": call.Name, "args": codemodeCallPreview(args, 200), "status": "cancelled"}
			if adopted {
				row["status"] = "ok"
				if delivery.Error != "" || result["isError"] == true {
					row["status"] = "error"
					message := delivery.Error
					if message == "" {
						message = codemodeNestedErrorText(result)
					}
					if message != "" {
						row["error"] = codemodeCallPreview(message, 500)
					}
				}
				if ms, ok := asNumber(result["durationMs"]); ok && ms >= 0 {
					row["durationMs"] = result["durationMs"]
				}
			}
			raw, err := encodeBounded(row, l, budget)
			if err != nil || len(raw)+1 > budget {
				budget = 0 // diagnostic count is independent of the call preview budget
				continue
			}
			rows = append(rows, row)
			budget -= len(raw) + 1
		}
		truncations = fitCodemodeTruncationWarnings(truncations, truncated, l)
		return r.check()
	})
	return rows, truncations, err
}

func codemodeCallPreview(text string, units int) string {
	if codemodeTextUnits(text) <= units {
		return text
	}
	return codemodePrefixUnits(text, units-3) + "..."
}

func codemodeNestedErrorText(result JSON) string {
	diagnostics, _ := result["diagnostics"].([]any)
	messages := []string{}
	for _, item := range diagnostics {
		diagnostic := generationObject(item)
		if text, ok := diagnostic["message"].(string); ok && diagnostic["severity"] == "error" {
			messages = append(messages, text)
		}
	}
	return strings.Join(messages, "\n")
}
