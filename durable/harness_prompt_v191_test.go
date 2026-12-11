package durable

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// v1.9.1 harness-prompt.test.ts: positional minimal changes, not re-sends
// purely to match desired section/tool order. A head cut resets the order.
func TestV191SystemPromptMinimalPositionalChanges(t *testing.T) {
	sec := func(key, text string) RenderedSection { return RenderedSection{Key: key, Text: text} }
	tool := func(name, desc string) goai.Tool {
		return goai.Tool{Name: name, Description: desc, Parameters: json.RawMessage(`{"type":"object"}`)}
	}
	x, y := sec("x", "1"), sec("y", "2")
	a, b, c := tool("a", "old"), tool("b", "same"), tool("c", "added")
	plan := func(view ContextView, sections []RenderedSection, tools []goai.Tool) []Entry {
		t.Helper()
		entries, err := PlanSystemEntries(view, sections, tools, 1000, DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	initial := plan(ContextView{}, []RenderedSection{x, y}, []goai.Tool{a, b})
	if len(initial) != 1 {
		t.Fatal(initial)
	}
	view := ContextView{Messages: initial[0].Model}
	if got := plan(view, []RenderedSection{y, x}, []goai.Tool{b, a}); len(got) != 0 {
		t.Errorf("pure reorder emitted %d system entries", len(got))
	}
	a.Description = "new"
	patch := plan(view, []RenderedSection{y, sec("x", "10"), sec("z", "3")}, []goai.Tool{c, a, b})
	if len(patch) != 1 {
		t.Fatalf("system entries=%d; want one", len(patch))
	}
	msg := patch[0].Model[0]
	if !reflect.DeepEqual(msg.SectionOrder, []string{"x", "z"}) || len(msg.ToolsRemoved) != 1 || msg.ToolsRemoved[0].Name != "a" || len(msg.ToolsAdded) != 2 || msg.ToolsAdded[0].Name != "c" || msg.ToolsAdded[1].Name != "a" {
		t.Fatalf("non-minimal patch: %+v", msg)
	}
	view.Messages = append(view.Messages, msg)
	if text := promptText(ReplayPromptSections(view.Messages)); text != "10\n\n2\n\n3" {
		t.Errorf("section repositioned: %q", text)
	}
	tools := ReplayToolDeclarations(view.Messages)
	if len(tools) != 3 || tools[0].Name != "b" || tools[1].Name != "c" || tools[2].Name != "a" {
		t.Errorf("tool repositioned: %v", tools)
	}
	view.Head = &Entry{ID: 5, Head: 5}
	view.Entries = []Entry{{ID: 2, Kind: "pi.system"}}
	baseline := plan(view, []RenderedSection{y, x}, []goai.Tool{c, b, a})
	if len(baseline) != 1 || len(baseline[0].Edits) != 1 || baseline[0].Edits[0].Target != 2 || !reflect.DeepEqual(baseline[0].Model[0].SectionOrder, []string{"y", "x"}) || len(baseline[0].Model[0].ToolsAdded) != 3 || baseline[0].Model[0].ToolsAdded[0].Name != "c" {
		t.Fatalf("head cut did not restore desired baseline: %+v", baseline)
	}
}

// v1.9.1 harness-registry.test.ts and harness-prompt.test.ts: an untagged
// section key is an identifier for the host, not a tag name in the prompt.
func TestV191UntaggedPromptFileKey(t *testing.T) {
	value := "<file>fixture</file>"
	section := PromptSection{Key: "/repo/AGENTS.md", Untagged: true, Render: func(_ context.Context, _ PromptInput) (*string, error) { return &value, nil }}
	reg := NewRegistry()
	if err := reg.Install(&Extension{Name: "files", Sections: []PromptSection{section}}); err != nil {
		t.Fatal(err)
	}
	got, err := RenderPromptSections(bg, []PromptSection{section}, PromptInput{}, nil, nil)
	if err != nil || !reflect.DeepEqual(got, []RenderedSection{{Key: section.Key, Text: value}}) {
		t.Fatalf("file prompt: %v %v", got, err)
	}
	draft, err := PlanPromptEntries(ContextView{}, got, 1000)
	if err != nil || len(draft) != 1 || draft[0].Model[0].Sections[section.Key] == nil || *draft[0].Model[0].Sections[section.Key] != value {
		t.Fatalf("file patch: %v %v", draft, err)
	}
	section.Untagged = false
	if err := NewRegistry().Install(&Extension{Name: "files", Sections: []PromptSection{section}}); err == nil {
		t.Fatal("invalid tag name accepted")
	}
	section.Key, section.Untagged = "", true
	if err := NewRegistry().Install(&Extension{Name: "files", Sections: []PromptSection{section}}); err == nil {
		t.Fatal("empty untagged key accepted")
	}
}
