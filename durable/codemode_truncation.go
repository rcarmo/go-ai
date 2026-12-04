package durable

import "fmt"

const codemodeMaxTruncationExamples = 5
const codemodeMaxTruncationMessageUnits = 2048

func codemodeStructuredTools(start JSON) map[string]bool {
	structured := make(map[string]bool)
	tools, _ := start["tools"].([]any)
	for _, item := range tools {
		tool := generationObject(item)
		// The native CodemodeToolDescription DTO stores Name as-is.
		if name, ok := tool["Name"].(string); ok && tool["structuredOutput"] == true {
			structured[name] = true
		}
	}
	return structured
}

// Read only the first matching final diagnostics. A spill path is reported
// text from the tool: no path is invented and no file is opened here.
func codemodeTruncationMessage(name string, result JSON, example bool) (string, bool) {
	diagnostics, _ := result["diagnostics"].([]any)
	var truncation, spill string
	var truncated, supplied bool
	for _, value := range diagnostics {
		diagnostic := generationObject(value)
		text, ok := diagnostic["message"].(string)
		if !ok {
			continue
		}
		switch diagnostic["code"] {
		case "truncated":
			if !example {
				return "", true
			}
			if !truncated {
				truncation, truncated = text, true
			}
		case "full_output":
			if !supplied {
				spill, supplied = text, true
			}
		}
		if truncated && supplied {
			break
		}
	}
	if !truncated {
		return "", false
	}
	message := codemodeCallPreview("tools."+CodemodeIdentifier(name)+": "+truncation, codemodeMaxTruncationMessageUnits)
	if supplied {
		message += "\n" + codemodeCallPreview(spill, codemodeMaxTruncationMessageUnits)
	}
	return message, true
}

func codemodeTruncationWarning(message string) ToolDiagnostic {
	return ToolDiagnostic{Severity: "warn", Code: "nested_output_truncated", Message: message}
}

// Keep the first examples in issue order. Under tighter Go limits, drop later
// examples before the count so warnings cannot consume the result's budget.
func fitCodemodeTruncationWarnings(examples []ToolDiagnostic, total int, l Limits) []ToolDiagnostic {
	if total == 0 {
		return nil
	}
	for n := len(examples); n >= 0; n-- {
		warnings := examples[:n:n]
		if omitted := total - n; omitted > 0 {
			warnings = append(warnings, codemodeTruncationWarning(fmt.Sprintf("Additional nested calls with truncated output: %d.", omitted)))
		}
		if len(warnings) <= l.MaxMembers && len(renderToolDiagnostics(warnings)) <= l.MaxStringBytes {
			if _, err := encodeBounded(warnings, l, l.MaxDocumentBytes/4); err == nil {
				return warnings
			}
		}
	}
	return nil
}
