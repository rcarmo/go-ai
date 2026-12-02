package quickjs

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestQuickJS120ExplicitScriptNameAndCollision(t *testing.T) {
	engine, err := NewEngine(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close(context.Background())
	calls := 0
	tool := Tool{Name: "mcp.original-name", JSName: "custom_name", Execute: func(_ context.Context, args json.RawMessage) (json.RawMessage, error) {
		calls++
		if string(args) != `{"n":7}` {
			t.Errorf("arguments %s", args)
		}
		return json.RawMessage(`{"ok":true}`), nil
	}}
	result := engine.Execute(context.Background(), `const value=await tools.custom_name({n:7});let hidden=false;try{tools.mcp_original_name}catch{hidden=true};return [value,hidden];`, Options{Timeout: 5 * time.Second, Tools: []Tool{tool}})
	if result.Error != nil || string(result.Value) != `[{"ok":true},true]` || calls != 1 {
		t.Fatal(result.Error, string(result.Value), calls)
	}
	otherCalls := 0
	other := Tool{Name: "other-host-name", JSName: tool.JSName, Execute: func(context.Context, json.RawMessage) (json.RawMessage, error) {
		otherCalls++
		return json.RawMessage(`{"ok":false}`), nil
	}}
	// The pinned standalone prelude-source.ts keeps the first shared
	// identifier. Durable admission separately rejects ambiguous aliases.
	result = engine.Execute(context.Background(), `return tools.custom_name({n:7});`, Options{Timeout: 5 * time.Second, Tools: []Tool{tool, other}})
	if result.Error != nil || string(result.Value) != `{"ok":true}` || calls != 2 || otherCalls != 0 {
		t.Fatal("collision did not dispatch only to the first host tool", result.Error, string(result.Value), calls, otherCalls)
	}
}
