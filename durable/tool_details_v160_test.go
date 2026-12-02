package durable

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Source: pi v1.6.0 harness-tools.test.ts:1117–1129. An explicit null
// replaces progress details; the omitted case verifies the fallback separately.
func TestSourceV160ToolResultExplicitNullDetails(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit bool
		want     string
	}{
		{"explicit-null", true, "null"},
		{"omitted-control", false, `{"old":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqliteStore(t, func(t *testing.T, b sqliteFixture) {
				var requests, effects atomic.Int64
				registry := NewRegistry()
				if err := registry.Register(ToolRegistration{
					Definition:     goai.Tool{Name: "null", Description: "The null tool", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
					Implementation: "null.native", Version: 1,
					Execute: func(_ context.Context, _ any, api *ToolAPI) (ToolResult, error) {
						effects.Add(1)
						if err := api.Details(JSON{"old": 1}); err != nil {
							return ToolResult{}, err
						}
						return ToolResult{Blocks: []goai.ContentBlock{}, HasDetails: tc.explicit}, nil
					},
				}); err != nil {
					t.Fatal(err)
				}
				ref, options := setupFakeAPI(t, func(context.Context, *goai.Model, *goai.Context, *goai.StreamOptions) <-chan goai.Event {
					events := make(chan goai.Event, 1)
					if requests.Add(1) == 1 {
						events <- toolAnswer("c1", "null", JSON{})
					} else {
						events <- terminal("done")
					}
					close(events)
					return events
				})
				options.Registry = registry
				h := openHarness(t, b.store, options)
				c := root(t, h, ref)
				sub, err := c.Submit(bg, Input{Content: "go"})
				if err != nil {
					t.Fatal(err)
				}
				if settled := waitSubmission(t, sub).Submission; settled.Status != "done" || requests.Load() != 2 || effects.Load() != 1 {
					t.Fatalf("settlement=%+v requests=%d effects=%d", settled, requests.Load(), effects.Load())
				}
				check := func(c *ConversationHandle) {
					t.Helper()
					result := v160ToolResult(t, bg, c, "c1")
					if result.IsError || !result.HasDetails {
						t.Fatalf("missing successful tool details: %+v", result)
					}
					// Upstream harness/tool.ts settledResult has one JSON-value
					// property. The Go object accessor can mirror an object, but
					// must not resurrect one when the tool explicitly returns null.
					if tc.explicit && result.Details != nil || result.Details != nil && !equalJSONValue(result.Details, result.DetailsValue) {
						t.Fatalf("receipt object accessor disagrees with settled details: %+v", result)
					}
					data, err := json.Marshal(result.DetailsValue)
					if err != nil || string(data) != tc.want {
						t.Fatalf("receipt details = %q, err=%v; want %q", data, err, tc.want)
					}
				}
				check(c)
				if err := h.Close(bg); err != nil {
					t.Fatal(err)
				}
				h = openHarness(t, reopenStoreAfterHarnessClose(t, b.store), options)
				reopened, err := h.Conversation(bg, c.ID())
				if err != nil {
					t.Fatal(err)
				}
				check(reopened)
				if requests.Load() != 2 || effects.Load() != 1 {
					t.Fatal("reopen redispatched", requests.Load(), effects.Load())
				}
			})
		})
	}
}
