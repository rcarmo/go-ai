package durable

import (
	"strings"
	"testing"
)

// pi v1.9.1 declarations.test.ts:251–277. The native JSON map representation
// sorts field names instead of preserving insertion order.
func TestV191CodemodeDescribeOutput(t *testing.T) {
	object := func(properties JSON, required ...string) JSON {
		keys := make([]any, len(required))
		for i, k := range required {
			keys[i] = k
		}
		return JSON{"type": "object", "properties": properties, "required": keys}
	}
	for _, tc := range []struct {
		name   string
		schema JSON
		want   string
	}{
		{"text", JSON{"type": "string"}, ""},
		{"nested", object(JSON{"kind": JSON{"const": "page"}, "items": JSON{"type": "array"}, "meta": object(JSON{"next": JSON{"type": "string"}}, "next")}, "kind", "items"), "`{ items, kind: \"page\", meta?: { next } }`"},
		{"union", JSON{"anyOf": []any{JSON{"$ref": "#/$defs/Ok"}, object(JSON{"error": JSON{"type": "string"}})}, "$defs": JSON{"Ok": object(JSON{"value": JSON{}}, "value")}}, "`{ value } | { error? }`"},
		{"count", JSON{"type": "number"}, "`number`"},
		{"entries", JSON{"type": "array", "items": object(JSON{"id": JSON{"type": "string", "description": "Id"}})}, "a value; `await api(\"entries\")` shows its type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DescribeCodemodeToolOutput(tc.name, tc.schema); got != tc.want {
				t.Fatalf("got %q; want %q", got, tc.want)
			}
		})
	}
}

// pi v1.9.1 discovery.test.ts:261–290.
func TestV191CodemodeOfferedToolsLine(t *testing.T) {
	read := CodemodeToolDescription{Name: "read", OutputSchema: JSON{"type": "string"}}
	shell := CodemodeToolDescription{Name: "bash", OutputSchema: JSON{"type": "object", "properties": JSON{"output": JSON{"type": "string"}, "exitCode": JSON{"type": "number"}}, "required": []any{"output", "exitCode"}}}
	mcp := JSON{"type": "object", "properties": JSON{"content": JSON{"type": "array"}, "structuredContent": JSON{}, "isError": JSON{"type": "boolean"}}, "required": []any{"content"}}
	got := CodemodeOfferedToolsLine([]CodemodeToolDescription{read, shell, {Name: "mcp__billing__list_invoices", OutputSchema: mcp}, {Name: "mcp__dev-radius__search", OutputSchema: mcp}})
	const want = "In scripts, the tools you are offered resolve to text, except: `tools.bash()` to `{ exitCode, output }`; `tools.mcp__billing__list_invoices()`, `tools.mcp__dev_radius__search()` to `{ content, isError?, structuredContent? }`."
	if got != want {
		t.Fatalf("got %q; want %q", got, want)
	}
	if CodemodeOfferedToolsLine(nil) != "" || CodemodeOfferedToolsLine([]CodemodeToolDescription{read}) != "" {
		t.Fatal("all-text catalogue renders an exception line")
	}
}

func TestV191CodemodeOfferedToolsInPrompt(t *testing.T) {
	offered := v160NamespaceTool("direct_result", "Offered structured tool")
	offered.StructuredOutputSchema = JSON{"type": "object", "properties": JSON{"status": JSON{"type": "string"}}, "required": []any{"status"}}
	scriptOnly := v160NamespaceTool("script_only", "Script-only structured tool")
	scriptOnly.StructuredOutputSchema = offered.StructuredOutputSchema
	scriptOnly.Callers = []string{"tools"}
	text := v160NamespaceTool("direct_text", "Offered text tool")
	h, _, ref := v160NamespaceHarness(t, nil, "", &Extension{Name: "fixtures", Tools: []ToolRegistration{offered, scriptOnly, text}})
	section := v160NamespaceSystem(t, root(t, h, ref)).Sections["codemode"]
	const want = "In scripts, the tools you are offered resolve to text, except: `tools.direct_result()` to `{ status }`."
	if section == nil || !strings.Contains(*section, want) {
		t.Fatalf("missing exact offered-tools line: %v", section)
	}
}
