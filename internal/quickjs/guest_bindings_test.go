package quickjs

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

// pi v1.8.0 sandbox.test.ts: local declarations may shadow the guest globals,
// and globalThis still reaches the tool and console from the prelude.
func TestGuestLocalBindings(t *testing.T) {
	engine, err := NewEngine(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close(context.Background()) })
	for _, declaration := range []string{"const", "let"} {
		for _, name := range []string{"tools", "console"} {
			t.Run(declaration+"/"+name, func(t *testing.T) {
				code := fmt.Sprintf(`%s %s = await globalThis.tools.echo("local");
text(%s);
globalThis.console.log("global");
return await globalThis.tools.echo("global");`, declaration, name, name)
				result := engine.Execute(t.Context(), code, Options{Tools: []Tool{{
					Name: "echo", Execute: func(_ context.Context, args json.RawMessage) (json.RawMessage, error) {
						if string(args) != `"local"` && string(args) != `"global"` {
							return nil, fmt.Errorf("unexpected echo argument %s", args)
						}
						return args, nil
					},
				}}})
				if !result.OK || result.Error != nil || string(result.Value) != `"global"` {
					t.Fatalf("result = %+v, want successful global echo: %v", result, result.Error)
				}
				wantOutput := []OutputItem{{Type: "text", Text: "local"}, {Type: "console", Text: "global"}}
				if !reflect.DeepEqual(result.Output, wantOutput) {
					t.Errorf("output = %+v, want %+v", result.Output, wantOutput)
				}
				if len(result.Calls) != 2 {
					t.Fatalf("calls = %+v, want two echo calls", result.Calls)
				}
				for _, call := range result.Calls {
					if call.Name != "echo" || call.Status != "ok" {
						t.Errorf("call = %+v, want successful echo", call)
					}
				}
			})
		}
	}
}
