package durable

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Native schedule for v1.9.1 examples/21-subagent-foreground.ts. All model
// turns are scripted; this test creates a task-owned SQLite conversation.
func TestV191ForegroundChildInheritsSelectedExtensionsAndAPIPrimer(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		reg := NewRegistry()
		primes := v160NamespaceTool("primes_first", "The first count prime numbers.")
		primes.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) { return ToolResult{Content: "2, 3, 5"}, nil }
		if err := reg.Install(&Extension{Name: "primes", Namespace: &ToolNamespace{Name: "primes"}, Tools: []ToolRegistration{primes}}); err != nil {
			t.Fatal(err)
		}
		delegate := v160NamespaceTool("subagent", "Answer a question in a task-owned conversation.")
		delegate.Execute = func(ctx context.Context, _ any, api *ToolAPI) (ToolResult, error) {
			parent, err := api.Agent(ctx)
			if err != nil {
				return ToolResult{}, err
			}
			selected := slices.DeleteFunc(slices.Clone(parent.Extensions), func(s string) bool { return s == "delegate" })
			tools, err := api.runtime.CodemodeTools(ctx)
			if err != nil {
				return ToolResult{}, err
			}
			namespaces, err := api.runtime.codemodeNamespaces(ctx, tools, nil)
			if err != nil {
				return ToolResult{}, err
			}
			primer, err := codemodeAPI(CodemodeStart{Tools: tools, Namespaces: namespaces}, []json.RawMessage{json.RawMessage(`"primes"`)})
			if err != nil {
				return ToolResult{}, err
			}
			childAgent := parent.Configuration
			childAgent.Extensions, childAgent.Instructions = &selected, &primer
			childAgent.ExtensionFilter = nil
			child, err := api.CreateOwnedConversation(ctx, "child", &childAgent)
			if err != nil {
				return ToolResult{}, err
			}
			sub, err := child.Submit(ctx, Input{Content: "Name three primes", RequestID: "one-answer"})
			if err != nil {
				return ToolResult{}, err
			}
			settled, err := sub.Wait(ctx)
			if err != nil {
				return ToolResult{}, err
			}
			if settled.Message == nil || len(settled.Message.Content) != 1 {
				return ToolResult{}, reject("missing fixture child answer")
			}
			return ToolResult{Content: settled.Message.Content[0].Text}, nil
		}
		if err := reg.Install(&Extension{Name: "delegate", Tools: []ToolRegistration{delegate}}); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		ref, opts := setupFakeAPI(t, func(_ context.Context, _ *goai.Model, input *goai.Context, _ *goai.StreamOptions) <-chan goai.Event {
			ch := make(chan goai.Event, 1)
			defer close(ch)
			switch calls.Add(1) {
			case 1:
				ch <- toolAnswer("delegate-call", "subagent", JSON{"path": "fixture"})
			case 2:
				ctx := goai.ResolveContext(input, false)
				if !strings.Contains(ctx.SystemPrompt, "tools.primes_first(") || !slices.ContainsFunc(ctx.Tools, func(t goai.Tool) bool { return t.Name == "primes_first" }) || slices.ContainsFunc(ctx.Tools, func(t goai.Tool) bool { return t.Name == "subagent" }) {
					t.Errorf("child did not receive the selected loadout and primer: %+v", ctx)
				}
				ch <- toolAnswer("prime-call", "primes_first", JSON{"path": "fixture"})
			case 3:
				ch <- terminal("2, 3, and 5.")
			default:
				ch <- terminal("The child says: 2, 3, and 5.")
			}
			return ch
		})
		opts.Registry = reg
		h := openHarness(t, b.store, opts)
		p := root(t, h, ref)
		sub, err := p.Submit(bg, Input{Content: "Name three primes"})
		if err != nil {
			t.Fatal(err)
		}
		result, err := sub.Wait(bg)
		if err != nil || result.Record.Status != "done" || calls.Load() != 4 {
			t.Fatalf("foreground primer: %v %v, %d calls", result.Record, err, calls.Load())
		}
		found := v160ToolResult(t, bg, p, "delegate-call")
		if found.IsError || !strings.Contains(v160ToolResultText(found), "2, 3, and 5.") {
			t.Fatal("parent did not receive child answer", found)
		}
	})
}
