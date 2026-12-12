package durable

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
)

// pi v1.10.0 codemode.test.ts:1148–1197. Use real SQLite, generation,
// Codemode and nested tool tasks. Register tools only after the child parks.
func TestV1100DurableNamespaceWaitsForToolAndRejectsMissing(t *testing.T) {
	docs := ToolNamespace{Name: "docs", Pending: true}
	var hooked atomic.Int32
	hooks := &Extension{Name: "observer", ToolHooks: ToolHooks{BeforeTool: func(_ context.Context, call goai.ToolCall, _ *HookAPI) (*BeforeToolResult, error) {
		if call.Name == "docs__search" {
			hooked.Add(1)
		}
		if call.Name == "docs__Search" {
			t.Error("the hook saw the guest spelling")
		}
		return nil, nil
	}}}
	const script = `return [await tools.Docs.Search({text:"a"}), await tools.docs__missing({}).catch(e => e.message), await tools.Docs.Typed({})];`
	h, registry, ref := v160NamespaceHarness(t, nil, script, &Extension{Name: "docs", Namespaces: []ToolNamespace{docs}}, hooks)
	c := root(t, h, ref)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	sub, err := c.Submit(ctx, Input{Content: "go"})
	if err != nil {
		t.Fatal(err)
	}
	parked := func(name string) Task {
		t.Helper()
		for {
			state, err := h.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, task := range state.Tasks {
				if task.Status != "sleeping" || task.Execution == nil || task.Execution.Native == nil || task.Execution.Native.Input == nil {
					continue
				}
				input := taskCheckpointMap(task.Execution.Native.Input.Value)
				if input["kind"] == "nested" && taskCheckpointMap(input["call"])["name"] == name {
					return task
				}
			}
			select {
			case <-ctx.Done():
				t.Fatalf("nested tool %s did not park: %v", name, ctx.Err())
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	first := parked("docs__Search")
	if first.Execution.Native.Version != 5 || first.Execution.Native.State.Until == nil {
		t.Fatalf("waiting record has version %d and state %+v", first.Execution.Native.Version, first.Execution.Native.State)
	}
	search := wrapRegistration("docs__search")
	search.Execute = func(_ context.Context, args any, _ *ToolAPI) (ToolResult, error) {
		return ToolResult{Content: "found " + taskCheckpointMap(args)["text"].(string)}, nil
	}
	typed := wrapRegistration("docs__typed")
	typed.StructuredOutputSchema = JSON{"type": "object"}
	typed.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) {
		return ToolResult{HasStructuredOutput: true, StructuredOutput: JSON{"ok": false}, IsError: true}, nil
	}
	if err := registry.Install(&Extension{Name: "docs", Namespaces: []ToolNamespace{docs}, Tools: []ToolRegistration{search, typed}}); err != nil {
		t.Fatal(err)
	}
	parked("docs__missing")
	docs.Pending = false
	if err := registry.Install(&Extension{Name: "docs", Namespaces: []ToolNamespace{docs}, Tools: []ToolRegistration{search, typed}}); err != nil {
		t.Fatal(err)
	}
	if settled, err := sub.Wait(ctx); err != nil || settled.Record.Status != "done" {
		t.Fatalf("settlement=%+v err=%v", settled.Record, err)
	}
	result := v160ToolResult(t, ctx, c, "membership")
	want := `["found a","Tool docs__missing is not available: docs has no such tool. Its tools: docs__search, docs__typed",{"ok":false}]`
	if result.IsError || !strings.HasSuffix(strings.TrimSpace(v160ToolResultText(result)), want) || hooked.Load() != 1 {
		t.Fatalf("result=%q error=%v hooks=%d", v160ToolResultText(result), result.IsError, hooked.Load())
	}
}

// pi v1.10.0 codemode.test.ts:1199–1224. A registry wake does not
// extend the first wait's persisted deadline.
func TestV1100DurablePendingNamespaceExpires(t *testing.T) {
	sandbox, err := NewQuickJSSandbox(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sandbox.Close(bg) })
	codemode, err := NewCodemodeExtension(sandbox, CodemodeExtensionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	for _, ext := range []*Extension{&codemode, {Name: "blender", Namespace: &ToolNamespace{Name: "blender", Pending: true}}} {
		if err := registry.Install(ext); err != nil {
			t.Fatal(err)
		}
	}
	const script = `return await tools.blender.render({}).catch(e => e.message);`
	var requests atomic.Int32
	ref, opts := setupFakeAPI(t, func(context.Context, *goai.Model, *goai.Context, *goai.StreamOptions) <-chan goai.Event {
		ch := make(chan goai.Event, 1)
		if requests.Add(1) == 1 {
			ch <- toolAnswer("membership", "codemode", JSON{"code": script})
		} else {
			ch <- terminal("hi")
		}
		close(ch)
		return ch
	})
	var clock atomic.Int64
	clock.Store(1_750_000_000_000)
	opts.Now, opts.Registry = clock.Load, registry
	store, err := newTestSQLite(t)
	if err != nil {
		t.Fatal(err)
	}
	h := openHarness(t, store, opts)
	c := root(t, h, ref)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	sub, err := c.Submit(ctx, Input{Content: "go"})
	if err != nil {
		t.Fatal(err)
	}
	var deadline, seq uint64
	for attempt := range 2 {
		for {
			snapshot, err := h.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			if snapshot.Seq > seq {
				for _, record := range snapshot.Tasks {
					if record.Status != "sleeping" || record.Execution == nil || record.Execution.Native == nil || record.Execution.Native.Input == nil {
						continue
					}
					native := record.Execution.Native
					input := taskCheckpointMap(native.Input.Value)
					if taskCheckpointMap(input["call"])["name"] != "blender__render" || native.State.Until == nil {
						continue
					}
					until := uint64(*native.State.Until)
					if attempt == 0 {
						deadline = uint64(clock.Load() + 60_000)
					}
					if until != deadline {
						t.Fatalf("deadline=%d want %d", until, deadline)
					}
					seq, found = snapshot.Seq, true
					break
				}
			}
			if found {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal("pending call did not park after registry wake", ctx.Err())
			case <-time.After(5 * time.Millisecond):
			}
		}
		if attempt == 0 {
			clock.Add(50_000)
			if err := registry.Install(&Extension{Name: "first-wake"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	clock.Store(int64(deadline) + 1)
	if err := registry.Install(&Extension{Name: "expiry-wake"}); err != nil {
		t.Fatal(err)
	}
	if settled, err := sub.Wait(ctx); err != nil || settled.Record.Status != "done" {
		t.Fatalf("settlement=%+v err=%v", settled.Record, err)
	}
	result := v160ToolResult(t, ctx, c, "membership")
	if result.IsError || !strings.Contains(v160ToolResultText(result), "Tool blender__render is not available: blender is still connecting after a minute") {
		t.Fatalf("expiry result=%q error=%v", v160ToolResultText(result), result.IsError)
	}
}

func TestV1100PendingToolAliasCannotExpandAuthority(t *testing.T) {
	model := []string{"model"}
	pins := map[string]registeredTool{
		"docs__OpenFile":   {offer: toolOffer{Name: "docs__OpenFile", Callers: &model}},
		"docs__open_file":  {offer: toolOffer{Name: "docs__open_file"}},
		"do_cs__open_file": {offer: toolOffer{Name: "do_cs__open_file"}},
	}
	if got, ok := findPendingTool(pins, "docs", "docs__OpenFile"); !ok || got.offer.Name != "docs__open_file" {
		t.Fatalf("alias selection=%q allowed=%v", got.offer.Name, ok)
	}
	pins["docs__open-file"] = registeredTool{offer: toolOffer{Name: "docs__open-file"}}
	if got, ok := findPendingTool(pins, "docs", "docs__OpenFile"); ok {
		t.Fatalf("ambiguous name called %q", got.offer.Name)
	}
}
