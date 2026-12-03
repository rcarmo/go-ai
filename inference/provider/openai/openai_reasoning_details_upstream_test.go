package openai

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func TestOpenAICompletionsReasoningDetailsPreservesBeforeMatchingToolCall(t *testing.T) {
	body := io.NopCloser(io.MultiReader(
		stringsReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_details\":[{\"type\":\"reasoning.encrypted\",\"id\":\"call_1\",\"data\":\"encrypted-signature\"}]}}]}\n\n"),
		stringsReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\\\"README.md\\\"}\"}}]}}]}\n\n"),
		stringsReader("data: {\"choices\":[{\"index\":0,\"finish_reason\":\"tool_calls\",\"delta\":{}}]}\n\n"),
		stringsReader("data: [DONE]\n\n"),
	))
	ch := make(chan goai.Event, 16)
	processSSEStream(body, &goai.Model{ID: "google/gemini-test", Provider: goai.ProviderOpenRouter, Api: goai.ApiOpenAICompletions}, goai.NewAssistantEventSender(ch))
	close(ch)

	var assistant *goai.Message
	for ev := range ch {
		if d, ok := ev.(*goai.DoneEvent); ok {
			assistant = d.Message
		}
	}
	if assistant == nil {
		t.Fatal("missing assistant message")
	}
	if len(assistant.Content) != 2 || assistant.Content[0].Type != "thinking" || assistant.Content[1].Type != "toolCall" {
		t.Fatalf("assistant content = %#v", assistant.Content)
	}
	wantSig := `[{"type":"reasoning.encrypted","id":"call_1","data":"encrypted-signature"}]`
	if assistant.Content[0].ThinkingSignature != wantSig {
		t.Fatalf("thinking signature = %q, want %q", assistant.Content[0].ThinkingSignature, wantSig)
	}
	if assistant.Content[1].ThoughtSignature != "" {
		t.Fatalf("tool call should not duplicate signature: %#v", assistant.Content[1])
	}

	req := buildRequestBody(&goai.Model{ID: "google/gemini-test", Provider: goai.ProviderOpenRouter, Api: goai.ApiOpenAICompletions}, &goai.Context{
		Messages: []goai.Message{*assistant},
		Tools:    []goai.Tool{{Name: "read", Description: "Read a file"}},
	}, &goai.StreamOptions{})
	if len(req.Messages) < 1 || len(req.Messages[0].ReasoningDetails) != 1 {
		t.Fatalf("reasoning_details not replayed in assistant payload: %#v", req.Messages)
	}
	if got := req.Messages[0].ReasoningDetails[0]; got.Type != "reasoning.encrypted" || got.ID == nil || *got.ID != "call_1" || got.Data != "encrypted-signature" {
		t.Fatalf("reasoning detail = %#v", got)
	}
}

func reasoningDetailStreamV170(t *testing.T, deltas ...map[string]any) *goai.Message {
	t.Helper()
	var body strings.Builder
	for i, delta := range deltas {
		finish := any(nil)
		if i == len(deltas)-1 {
			finish = "tool_calls"
		}
		chunk := map[string]any{"id": "chatcmpl-test", "model": "google/gemini-test", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
		encoded, err := json.Marshal(chunk)
		if err != nil {
			t.Fatal(err)
		}
		body.WriteString("data: ")
		body.Write(encoded)
		body.WriteString("\n\n")
	}
	body.WriteString("data: [DONE]\n\n")
	transport := openaiTestRoundTripper(func(req *http.Request) (*http.Response, error) {
		return successfulSSETestResponse(req, body.String()), nil
	})
	model := &goai.Model{ID: "google/gemini-test", Name: "Gemini Test", Provider: goai.ProviderOpenRouter, Api: goai.ApiOpenAICompletions, BaseURL: "https://openrouter.ai/api/v1", Reasoning: true, Input: []string{"text"}, ContextWindow: 100000, MaxTokens: 4096}
	ctx := &goai.Context{Tools: []goai.Tool{{Name: "read", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	var result *goai.Message
	for event := range goai.Stream(t.Context(), model, ctx, &goai.StreamOptions{APIKey: "test", HTTPTransport: transport}) {
		switch event := event.(type) {
		case *goai.DoneEvent:
			result = event.Message
		case *goai.ErrorEvent:
			t.Fatalf("stream error: %v (%+v)", event.Err, event.Error)
		}
	}
	if result == nil {
		t.Fatal("missing terminal assistant message")
	}
	return result
}

func reasoningAssistantPayloadV170(t *testing.T, assistant goai.Message) map[string]any {
	t.Helper()
	model := &goai.Model{ID: assistant.Model, Provider: assistant.Provider, Api: assistant.Api, BaseURL: "https://openrouter.ai/api/v1"}
	ctx := &goai.Context{Messages: []goai.Message{assistant}, Tools: []goai.Tool{{Name: "read", Description: "Read a file"}}}
	wire, err := json.Marshal(buildRequestBody(model, ctx, &goai.StreamOptions{}))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(wire, &payload); err != nil {
		t.Fatal(err)
	}
	for _, message := range payload.Messages {
		if message["role"] == "assistant" {
			return message
		}
	}
	t.Fatal("missing replayed assistant payload")
	return nil
}

func TestSourceV170OpenAICompletionsReasoningDetailsReplay(t *testing.T) {
	encrypted := map[string]any{"type": "reasoning.encrypted", "id": "call_1", "data": "encrypted-signature"}
	toolDelta := map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"README.md"}`}}}}

	t.Run("encrypted tool signature fallback", func(t *testing.T) {
		assistant := reasoningDetailStreamV170(t, map[string]any{"reasoning_details": []any{encrypted}}, toolDelta, map[string]any{})
		for i := len(assistant.Content) - 1; i >= 0; i-- {
			if assistant.Content[i].Type == "thinking" {
				assistant.Content = append(assistant.Content[:i], assistant.Content[i+1:]...)
			}
		}
		for i := range assistant.Content {
			if assistant.Content[i].Type == "toolCall" {
				assistant.Content[i].ThoughtSignature = string(mustJSONV170(t, encrypted))
			}
		}
		payload := reasoningAssistantPayloadV170(t, *assistant)
		if !reflect.DeepEqual(payload["reasoning_details"], []any{encrypted}) {
			t.Fatalf("replayed details=%#v", payload["reasoning_details"])
		}
	})

	t.Run("signed sequence", func(t *testing.T) {
		text := map[string]any{"type": "reasoning.text", "text": "I should call the read tool.", "signature": "sha256:signed-text", "id": "reasoning-text-1", "format": "anthropic-claude-v1", "index": 0}
		summary := map[string]any{"type": "reasoning.summary", "summary": "Decided to inspect the requested file.", "id": "reasoning-summary-1", "format": "anthropic-claude-v1", "index": 1}
		assistant := reasoningDetailStreamV170(t,
			map[string]any{"reasoning": text["text"], "reasoning_details": []any{text}},
			map[string]any{"reasoning_details": []any{encrypted, summary}}, toolDelta, map[string]any{})
		want := []any{text, encrypted, summary}
		wantJSON := decodeJSONV170(t, string(mustJSONV170(t, want)))
		if len(assistant.Content) == 0 || assistant.Content[0].Type != "thinking" || assistant.Content[0].Thinking != text["text"] || !reflect.DeepEqual(decodeJSONV170(t, assistant.Content[0].ThinkingSignature), wantJSON) {
			t.Fatalf("thinking=%#v", assistant.Content)
		}
		payload := reasoningAssistantPayloadV170(t, *assistant)
		if !reflect.DeepEqual(payload["reasoning_details"], wantJSON) {
			t.Fatalf("replayed sequence=%#v", payload["reasoning_details"])
		}
		if _, present := payload["reasoning"]; present {
			t.Fatal("reasoning field must be absent when structured details are replayed")
		}
	})

	t.Run("consecutive deltas merge", func(t *testing.T) {
		assistant := reasoningDetailStreamV170(t,
			map[string]any{"reasoning_details": []any{map[string]any{"type": "reasoning.text", "text": "The", "index": 0}}},
			map[string]any{"reasoning_details": []any{map[string]any{"type": "reasoning.text", "text": " user wants the time.", "signature": "sha256:text-signature", "format": "openai-responses-v1", "index": 0}}},
			map[string]any{"reasoning_details": []any{map[string]any{"type": "reasoning.summary", "summary": "Looked", "index": 0}}},
			map[string]any{"reasoning_details": []any{map[string]any{"type": "reasoning.summary", "summary": " up time.", "format": "openai-responses-v1", "index": 0}}},
			map[string]any{"reasoning_details": []any{encrypted}},
			map[string]any{"reasoning_details": []any{map[string]any{"type": "reasoning.summary", "summary": "After encrypted block.", "format": "openai-responses-v1", "index": 0}}}, toolDelta, map[string]any{})
		want := []any{
			map[string]any{"type": "reasoning.text", "text": "The user wants the time.", "index": 0, "signature": "sha256:text-signature", "format": "openai-responses-v1"},
			map[string]any{"type": "reasoning.summary", "summary": "Looked up time.", "index": 0, "format": "openai-responses-v1"}, encrypted,
			map[string]any{"type": "reasoning.summary", "summary": "After encrypted block.", "format": "openai-responses-v1", "index": 0},
		}
		wantJSON := decodeJSONV170(t, string(mustJSONV170(t, want)))
		if len(assistant.Content) == 0 || !reflect.DeepEqual(decodeJSONV170(t, assistant.Content[0].ThinkingSignature), wantJSON) {
			t.Fatalf("thinking signature=%#v", assistant.Content)
		}
		if got := reasoningAssistantPayloadV170(t, *assistant)["reasoning_details"]; !reflect.DeepEqual(got, wantJSON) {
			t.Fatalf("replayed merged details=%#v", got)
		}
	})

	for _, tc := range []struct {
		name  string
		delta map[string]any
		want  []string
	}{
		{"reasoning_content", map[string]any{"role": "assistant", "reasoning_content": "thinking", "content": "answer"}, []string{"thinking", "text"}},
		{"reasoning_details", map[string]any{"reasoning_details": []any{encrypted}, "content": "answer"}, []string{"thinking", "text"}},
	} {
		t.Run(tc.name+" orders thinking before text", func(t *testing.T) {
			assistant := reasoningDetailStreamV170(t, tc.delta)
			got := make([]string, len(assistant.Content))
			for i := range assistant.Content {
				got[i] = assistant.Content[i].Type
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("content types=%v, want %v", got, tc.want)
			}
		})
	}
}

func decodeJSONV170(t *testing.T, value string) any {
	t.Helper()
	var decoded any
	if err := json.Unmarshal([]byte(value), &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func mustJSONV170(t *testing.T, value any) []byte {
	t.Helper()
	wire, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

// pi v1.8.0 openai-completions-reasoning-details.test.ts (#9534, #12615).
func TestStreamedReasoningDetailSignaturesAndIndexes(t *testing.T) {
	const format = "anthropic-claude-v1"
	const thought = "I should call the read tool."
	toolCall := map[string]any{"tool_calls": []any{map[string]any{
		"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"README.md"}`},
	}}}
	for _, tc := range []struct {
		name    string
		entries []map[string]any
		want    []map[string]any
	}{
		{
			name: "signature after text",
			entries: []map[string]any{
				{"type": "reasoning.text", "text": thought, "index": 0},
				{"type": "reasoning.text", "signature": "sha256:late-signature", "format": format, "index": 0},
			},
			want: []map[string]any{{"type": "reasoning.text", "text": thought, "signature": "sha256:late-signature", "format": format, "index": 0}},
		},
		{
			name:    "standalone signature with null text",
			entries: []map[string]any{{"type": "reasoning.text", "text": nil, "signature": "sha256:standalone-signature", "format": format, "index": 0}},
			want:    []map[string]any{{"type": "reasoning.text", "text": "", "signature": "sha256:standalone-signature", "format": format, "index": 0}},
		},
		{
			name: "different text indexes",
			entries: []map[string]any{
				{"type": "reasoning.text", "text": "", "signature": "S0", "format": format, "index": 0},
				{"type": "reasoning.text", "text": "Checking the calendar.", "format": format, "index": 1},
				{"type": "reasoning.text", "signature": "S1", "format": format, "index": 1},
			},
			want: []map[string]any{
				{"type": "reasoning.text", "text": "", "signature": "S0", "format": format, "index": 0},
				{"type": "reasoning.text", "text": "Checking the calendar.", "signature": "S1", "format": format, "index": 1},
			},
		},
		{
			// Source-derived guard for the same index check on summary entries.
			name: "different summary indexes",
			entries: []map[string]any{
				{"type": "reasoning.summary", "summary": "first", "index": 0},
				{"type": "reasoning.summary", "summary": "second", "index": 1},
				{"type": "reasoning.text", "signature": "", "index": 2},
			},
			want: []map[string]any{
				{"type": "reasoning.summary", "summary": "first", "index": 0},
				{"type": "reasoning.summary", "summary": "second", "index": 1},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deltas []map[string]any
			for _, entry := range tc.entries {
				deltas = append(deltas, map[string]any{"reasoning_details": []any{entry}})
			}
			assistant := reasoningDetailStreamV170(t, append(deltas, toolCall, map[string]any{})...)
			want := decodeJSONV170(t, string(mustJSONV170(t, tc.want)))
			if len(assistant.Content) != 2 || assistant.Content[0].Type != "thinking" || assistant.Content[0].Thinking != "" ||
				!reflect.DeepEqual(decodeJSONV170(t, assistant.Content[0].ThinkingSignature), want) || assistant.Content[1].Type != "toolCall" {
				t.Fatalf("thinking and tool call = %#v, want signature %#v", assistant.Content, want)
			}
			model := &goai.Model{ID: assistant.Model, Name: "Replay", Provider: assistant.Provider, Api: assistant.Api, BaseURL: "https://openrouter.ai/api/v1"}
			ctx := &goai.Context{Messages: []goai.Message{*assistant}, Tools: []goai.Tool{{Name: "read"}}}
			requests, assistantMessages := 0, 0
			transport := openaiTestRoundTripper(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				requests++
				// Decode the raw request below so an omitted text field cannot
				// masquerade as an explicitly empty string.
				var raw struct {
					Messages []map[string]any `json:"messages"`
				}
				if err := json.NewDecoder(req.Body).Decode(&raw); err != nil {
					return nil, err
				}
				for _, message := range raw.Messages {
					if message["role"] != "assistant" {
						continue
					}
					if got := message["reasoning_details"]; !reflect.DeepEqual(got, want) {
						t.Errorf("wire reasoning details = %#v, want %#v", got, want)
					}
					assistantMessages++
				}
				return successfulSSETestResponse(req, "data: {\"choices\":[{\"index\":0,\"finish_reason\":\"stop\",\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"), nil
			})
			zero := 0
			out, err := goai.Complete(t.Context(), model, ctx, &goai.StreamOptions{APIKey: "test", MaxRetries: &zero, HTTPTransport: transport})
			if err != nil || out == nil || out.StopReason != goai.StopReasonStop || requests != 1 || assistantMessages != 1 {
				t.Fatalf("replay result=%+v err=%v requests=%d assistant messages=%d", out, err, requests, assistantMessages)
			}
		})
	}
}
