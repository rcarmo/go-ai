package durable

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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
					if result.IsError || tc.explicit && (!result.HasDetails || result.Details != nil || result.DetailsValue != nil) {
						t.Fatalf("wrong successful tool details: %+v", result)
					}
					// Upstream harness/tool.ts finalResult and appendResult keep one
					// optional JSON property. Verify its exact value on the public
					// wire, independently of the Go accessor used for objects.
					wire, err := entryModelJSON([]MessageReceipt{result}, false)
					var model []struct {
						Details json.RawMessage `json:"details"`
					}
					if err != nil || json.Unmarshal(wire, &model) != nil || len(model) != 1 || string(model[0].Details) != tc.want {
						t.Fatalf("receipt model = %s, err=%v; want details %s", wire, err, tc.want)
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

func TestToolDetailsSourceSQLiteSingleValueReopen(t *testing.T) {
	store, dir := newSQLiteTestStore(t)
	// Two copies of this value exceed the native message's document budget.
	// The canonical upstream entry contains one optional JSON details value.
	large := `{"body":"` + strings.Repeat("x", 160<<10) + `"}`
	values := []string{"", `null`, `{}`, large}
	batch := make([]StorageWrite, 0, len(values))
	for i, details := range values {
		field := ""
		if details != "" {
			field = `,"details":` + details
		}
		var entry Entry
		if err := entry.UnmarshalJSON(fmt.Appendf(nil, `{"id":%d,"conversationId":1,"kind":"pi.tool-result","model":[{"role":"toolResult","toolCallId":"a","toolName":"test","content":[]%s}]}`, i+2, field)); err != nil {
			t.Fatal(err)
		}
		batch = append(batch, StorageWrite{Type: "entry", Value: entry})
	}
	if result, err := store.Commit(bg, [][]StorageWrite{batch}, nil); err != nil || result.Refused != nil || result.Stored != 1 {
		t.Fatal(result.Stored, result.Refused.Value(), err)
	}
	if err := store.Close(bg); err != nil {
		t.Fatal(err)
	}
	store, err := openSQLiteTestDirectory(dir, SQLiteOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(bg)
	for i, details := range values {
		record, found, err := store.Entry(bg, ID(i+2))
		if err != nil || !found {
			t.Fatal(i, found, err)
		}
		wire, err := record.Entry.MarshalJSON()
		var got struct {
			Model []struct {
				Details json.RawMessage `json:"details"`
			} `json:"model"`
		}
		if err != nil || json.Unmarshal(wire, &got) != nil || len(got.Model) != 1 || string(got.Model[0].Details) != details {
			t.Fatal("details shape changed on reopen", i, len(wire), err)
		}
	}
}
