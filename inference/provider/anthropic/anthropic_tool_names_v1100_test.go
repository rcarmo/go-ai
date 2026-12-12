package anthropic

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// pi v1.10.0 anthropic-claude-code-tool-names.test.ts. The stream reply
// deliberately keeps its wire spelling so the receive-side mapping is visible.
func TestV1100AnthropicClaudeCodeToolNames(t *testing.T) {
	off, on := false, true
	for _, tc := range []struct {
		name                string
		defaults, request   *bool
		simple, oauth       bool
		wireName, replyName string
	}{
		{"default", nil, nil, true, true, "Read", "read"},
		{"provider opt-out", &off, nil, true, true, "read", "Read"},
		{"request opt-out", nil, &off, false, true, "read", "Read"},
		{"request wins", &off, &on, false, true, "Read", "read"},
		{"API key unaffected", &on, nil, true, false, "read", "Read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var names, history, system []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Tools    []struct{ Name string }
					Messages []struct{ Content []struct{ Type, Name string } }
					System   []struct{ Text string }
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				for _, tool := range request.Tools {
					names = append(names, tool.Name)
				}
				for _, message := range request.Messages {
					for _, block := range message.Content {
						if block.Type == "tool_use" {
							history = append(history, block.Name)
						}
					}
				}
				for _, block := range request.System {
					system = append(system, block.Text)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("event: message_start\ndata: {\"message\":{\"id\":\"msg\",\"usage\":{\"input_tokens\":1}}}\n\nevent: content_block_start\ndata: {\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"newcall\",\"name\":\"Read\"}}\n\nevent: message_delta\ndata: {\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":1}}\n\nevent: message_stop\ndata: {}\n\n"))
			}))
			defer server.Close()
			model := &goai.Model{ID: "fixture", Api: goai.ApiAnthropicMessages, Provider: goai.ProviderAnthropic, BaseURL: server.URL, MaxTokens: 4096}
			ctx := &goai.Context{SystemPrompt: "application prompt", Tools: []goai.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}, Messages: []goai.Message{
				goai.UserMessage("Read a.txt"),
				{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, Content: []goai.ContentBlock{{Type: "toolCall", ID: "previous", Name: "read", Arguments: map[string]any{"path": "a.txt"}}}},
				{Role: goai.RoleToolResult, ToolCallID: "previous", ToolName: "read", Content: []goai.ContentBlock{{Type: "text", Text: "result"}}},
			}}
			key := "fixture-key"
			if tc.oauth {
				key = "sk-ant-oat-fixture"
			}
			p := NewAPI(Settings{ClaudeCodeToolNames: tc.defaults})
			stream := p.Stream
			if tc.simple {
				stream = p.StreamSimple
			}
			var done *goai.Message
			for ev := range stream(t.Context(), model, ctx, &goai.StreamOptions{APIKey: key, ClaudeCodeToolNames: tc.request, Env: goai.ProviderEnv{"ANTHROPIC_AUTH_TOKEN": ""}}) {
				switch ev := ev.(type) {
				case *goai.ErrorEvent:
					t.Fatal(ev.Err)
				case *goai.DoneEvent:
					done = ev.Message
				}
			}
			if !slices.Equal(names, []string{tc.wireName}) || !slices.Equal(history, []string{tc.wireName}) {
				t.Fatalf("tools=%v history=%v; want %q", names, history, tc.wireName)
			}
			wantSystem := []string{"application prompt"}
			if tc.oauth {
				wantSystem = append([]string{"You are Claude Code, Anthropic's official CLI for Claude."}, wantSystem...)
			}
			if !slices.Equal(system, wantSystem) {
				t.Fatalf("system=%q want %q", system, wantSystem)
			}
			if done == nil || len(done.Content) != 1 || done.Content[0].Name != tc.replyName {
				t.Fatalf("reply=%+v want name %q", done, tc.replyName)
			}
		})
	}
}
