package quickjs

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

func TestV1100PendingNamespaceHostDispatch(t *testing.T) {
	engine, err := NewEngine(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close(context.Background())
	const known = "mcp__docs__search"
	for _, deterministic := range []bool{false, true} {
		t.Run(fmt.Sprint(deterministic), func(t *testing.T) {
			encode := func(name string) (json.RawMessage, error) { return json.Marshal(name) }
			opts := Options{Deterministic: deterministic,
				PendingNamespaces: []string{"mcp", "mcp__docs", "mcp__finance"},
				Tools: []Tool{
					{Name: known, Execute: func(context.Context, json.RawMessage) (json.RawMessage, error) { return encode("captured") }},
					{Name: "mcp__docs__search__recent", Execute: func(context.Context, json.RawMessage) (json.RawMessage, error) { return encode("recent") }},
				},
			}
			if deterministic {
				opts.PrepareCall = func(_ context.Context, _ int, _ bool, name string, _ json.RawMessage) (func(context.Context) (json.RawMessage, error), error) {
					if name == known {
						name = "captured"
					}
					return func(context.Context) (json.RawMessage, error) { return encode(name) }, nil
				}
			} else {
				opts.ExecutePending = func(_ context.Context, name string, _ json.RawMessage) (json.RawMessage, error) { return encode(name) }
			}
			r := engine.Execute(t.Context(), `let missing; try { await tools.other.X(); } catch (e) { missing = e.message.includes('does not exist'); }
return [await tools.MCP.Docs.Search(), await tools.mcp.docs.ReadFile(), await tools.MCP__Finance.Get_Stats(), await tools.MCP__DOCS__List(), "mcp" in tools, Object.keys(tools), missing];`, opts)
			want := `["captured","mcp__docs__ReadFile","mcp__finance__Get_Stats","mcp__docs__List",false,["mcp__docs__search","mcp__docs__search__recent"],true]`
			if !r.OK || string(r.Value) != want || len(r.Calls) != 4 {
				t.Fatalf("got ok=%v value=%s calls=%+v error=%+v; want %s", r.OK, r.Value, r.Calls, r.Error, want)
			}
			for _, namespace := range []string{"mcp-only", "__invalid"} {
				bad := opts
				bad.PendingNamespaces = []string{namespace}
				if r := engine.Execute(t.Context(), `return 1`, bad); r.OK || r.Error == nil || r.Error.Kind != ErrorSandbox {
					t.Fatalf("invalid namespace %q passed admission: %+v", namespace, r)
				}
			}
			missing := opts
			missing.PendingNamespaces = nil
			if r := engine.Execute(t.Context(), `return await tools.other.call()`, missing); r.OK || len(r.Calls) != 0 {
				t.Fatalf("unknown namespace acquired authority: %+v", r)
			}
		})
	}
}
