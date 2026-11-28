package openairesponses

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

type terminalV170Transport func(*http.Request) (*http.Response, error)

func (f terminalV170Transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func terminalV170Model() *goai.Model {
	return &goai.Model{ID: "gpt-5-mini", Name: "GPT-5 Mini", Api: goai.ApiOpenAIResponses, Provider: goai.ProviderOpenAI, BaseURL: "https://api.openai.test/v1", Reasoning: true, Input: []string{"text"}, ContextWindow: 400000, MaxTokens: 128000}
}

func runTerminalV170(t *testing.T, frames []string, hook func(any, *goai.Model) error) ([]goai.Event, *goai.Message, error) {
	t.Helper()
	model := terminalV170Model()
	transport := terminalV170Transport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		if req.Method != http.MethodPost || req.URL.String() != "https://api.openai.test/v1/responses" {
			t.Errorf("request = %s %s", req.Method, req.URL)
		}
		wire := "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
	})
	zero := 0
	var events []goai.Event
	var terminal *goai.Message
	var terminalErr error
	for event := range goai.GetApiProvider(model.Api).Stream(t.Context(), model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{
		APIKey: "test", HTTPTransport: transport, MaxRetries: &zero, OnProviderStreamEvent: hook,
	}) {
		events = append(events, goai.SnapshotEvent(event))
		switch value := event.(type) {
		case *goai.DoneEvent:
			terminal = value.Message
		case *goai.ErrorEvent:
			terminal = value.Error
			terminalErr = value.Err
		}
	}
	return events, terminal, terminalErr
}

// Source: pi v1.7.0 packages/ai/test/openai-responses-terminal-event.test.ts.
func TestSourceV170ResponsesToolResultImagesStayInCallOutput(t *testing.T) {
	model := terminalV170Model()
	model.Input = []string{"text", "image"}
	var request struct {
		Input []map[string]any `json:"input"`
	}
	transport := terminalV170Transport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_images\",\"status\":\"completed\"}}\n\n"))}, nil
	})
	zero := 0
	result, err := goai.Complete(t.Context(), model, &goai.Context{Messages: []goai.Message{
		goai.UserMessage("use the tool"),
		{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, StopReason: goai.StopReasonToolUse, Content: []goai.ContentBlock{{Type: "toolCall", ID: "call_1|fc_1", Name: "get_circle", Arguments: map[string]any{}}}},
		{Role: goai.RoleToolResult, ToolCallID: "call_1|fc_1", ToolName: "get_circle", Content: []goai.ContentBlock{{Type: "text", Text: "A red circle with a diameter of 100 pixels."}, {Type: "image", Data: "AAAA", MimeType: "image/png"}}},
	}}, &goai.StreamOptions{APIKey: "test", HTTPTransport: transport, MaxRetries: &zero})
	if err != nil || result.StopReason != goai.StopReasonStop {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	index := -1
	for i, item := range request.Input {
		if item["type"] == "function_call_output" {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatalf("request input=%#v", request.Input)
	}
	output, ok := request.Input[index]["output"].([]any)
	if !ok || len(output) != 2 {
		t.Fatalf("function_call_output=%#v", request.Input[index]["output"])
	}
	text, _ := output[0].(map[string]any)
	image, _ := output[1].(map[string]any)
	if text["type"] != "input_text" || !strings.Contains(text["text"].(string), "red circle") || image["type"] != "input_image" || !strings.HasPrefix(image["image_url"].(string), "data:image/png;base64,AAAA") {
		t.Fatalf("tool output=%#v", output)
	}
	for _, item := range request.Input[index+1:] {
		if item["role"] == "user" {
			t.Fatalf("image leaked into later user message: %#v", request.Input)
		}
	}
}

func TestSourceV170ResponsesTerminalGuardsAndRawEvents(t *testing.T) {
	frames := []string{
		`{"type":"response.created","response":{"id":"resp_early_eof"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_early_eof","summary":[]}}`,
		`{"type":"response.reasoning_text.delta","output_index":0,"delta":"partial reasoning before the stream ends"}`,
	}
	var observed []string
	var hookModels []*goai.Model
	events, result, err := runTerminalV170(t, frames, func(event any, model *goai.Model) error {
		value := event.(map[string]any)
		observed = append(observed, value["type"].(string))
		hookModels = append(hookModels, model)
		return nil
	})
	if err == nil || result == nil || result.StopReason != goai.StopReasonError || result.ErrorMessage != "OpenAI Responses stream ended before a terminal response event" {
		t.Fatalf("early EOF result=%#v err=%v", result, err)
	}
	if !reflect.DeepEqual(observed, []string{"response.created", "response.output_item.added", "response.reasoning_text.delta"}) {
		t.Fatalf("raw event order=%#v", observed)
	}
	for _, model := range hookModels {
		if model.ID != "gpt-5-mini" || model.Api != goai.ApiOpenAIResponses {
			t.Fatalf("hook model=%#v", model)
		}
	}
	if len(events) < 2 {
		t.Fatal("early EOF stream emitted no start/error pair")
	}
	start, ok := events[0].(*goai.StartEvent)
	if !ok || start.Partial.StopReason != goai.StopReasonPending {
		t.Fatalf("initial event=%#v", events[0])
	}
	if _, ok := events[len(events)-1].(*goai.ErrorEvent); !ok {
		t.Fatalf("terminal event=%#v", events[len(events)-1])
	}

	unfinished := []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"command\":\"rm -rf /tmp/build"}`,
		`{"type":"response.completed","response":{"id":"resp_unfinished","status":"completed"}}`,
	}
	_, result, err = runTerminalV170(t, unfinished, nil)
	if err == nil || result == nil || result.StopReason != goai.StopReasonError || !strings.Contains(err.Error(), "unfinished tool call: bash (call_1|fc_1)") {
		t.Fatalf("unfinished result=%#v err=%v", result, err)
	}

	noIndexes := []string{
		`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_a","call_id":"call_a","name":"bash","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","delta":"{\"command\":\"echo a\"}"}`,
		`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_b","call_id":"call_b","name":"bash","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","delta":"{\"command\":\"echo b\"}"}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_a","call_id":"call_a","name":"bash","arguments":"{\"command\":\"echo a\"}"}}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_b","call_id":"call_b","name":"bash","arguments":"{\"command\":\"echo b\"}"}}`,
		`{"type":"response.completed","response":{"id":"resp_no_output_index","status":"completed"}}`,
	}
	_, result, err = runTerminalV170(t, noIndexes, nil)
	if err == nil || result == nil || result.StopReason != goai.StopReasonError {
		t.Fatalf("parallel calls without output_index result=%#v err=%v", result, err)
	}
}

func TestSourceV170ResponsesTerminalPhasesAndReasons(t *testing.T) {
	for _, tc := range []struct {
		name          string
		added, done   string
		incomplete    bool
		wantObserved  []goai.StopReason
		wantReason    goai.StopReason
		wantRawReason string
	}{
		{"commentary", "commentary", "commentary", false, []goai.StopReason{goai.StopReasonPending, goai.StopReasonPending}, goai.StopReasonStop, "completed"},
		{"final-answer", "final_answer", "final_answer", false, []goai.StopReason{goai.StopReasonStop, goai.StopReasonStop}, goai.StopReasonStop, "completed"},
		{"phase-transition", "commentary", "final_answer", false, []goai.StopReason{goai.StopReasonPending, goai.StopReasonStop}, goai.StopReasonStop, "completed"},
		{"provisional-incomplete", "final_answer", "final_answer", true, []goai.StopReason{goai.StopReasonStop, goai.StopReasonStop}, goai.StopReasonLength, "incomplete.max_output_tokens"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terminalType, terminalResponse := "response.completed", `"id":"resp_phase","status":"completed"`
			if tc.incomplete {
				terminalType = "response.incomplete"
				terminalResponse = `"id":"resp_phase","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}`
			}
			frames := []string{
				`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_phase","phase":"` + tc.added + `","content":[]}}`,
				`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_phase","phase":"` + tc.done + `","content":[{"type":"output_text","text":"answer","annotations":[]}]}}`,
				`{"type":"` + terminalType + `","response":{` + terminalResponse + `}}`,
			}
			events, result, err := runTerminalV170(t, frames, nil)
			if err != nil || result == nil || result.StopReason != tc.wantReason || result.RawStopReason != tc.wantRawReason {
				t.Fatalf("result=%#v err=%v", result, err)
			}
			var observed []goai.StopReason
			for _, event := range events {
				switch value := event.(type) {
				case *goai.TextStartEvent:
					observed = append(observed, value.Partial.StopReason)
				case *goai.TextEndEvent:
					observed = append(observed, value.Partial.StopReason)
				}
			}
			if !reflect.DeepEqual(observed, tc.wantObserved) {
				t.Fatalf("partial stop reasons=%#v, want %#v", observed, tc.wantObserved)
			}
		})
	}

	for _, tc := range []struct {
		name, reason, wantRaw, wantMessage string
		want                               goai.StopReason
	}{
		{"completed", "completed", "completed", "", goai.StopReasonStop},
		{"max-output", "max_output_tokens", "incomplete.max_output_tokens", "", goai.StopReasonLength},
		{"content-filter", "content_filter", "incomplete.content_filter", "Response incomplete: content_filter", goai.StopReasonError},
		{"unknown-incomplete", "max_time_limit", "incomplete.max_time_limit", "Response incomplete: max_time_limit", goai.StopReasonError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind := "response.incomplete"
			response := `"id":"resp_terminal","status":"incomplete","incomplete_details":{"reason":"` + tc.reason + `"},"usage":{"input_tokens":30,"output_tokens":12,"total_tokens":42,"input_tokens_details":{"cached_tokens":5}}`
			if tc.reason == "completed" {
				kind = "response.completed"
				response = `"id":"resp_terminal","status":"completed","usage":{"input_tokens":20,"output_tokens":7,"total_tokens":27,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3}}`
			}
			_, result, err := runTerminalV170(t, []string{`{"type":"` + kind + `","response":{` + response + `}}`}, nil)
			if result == nil || result.StopReason != tc.want || result.RawStopReason != tc.wantRaw || result.ErrorMessage != tc.wantMessage {
				t.Fatalf("result=%#v err=%v", result, err)
			}
			if tc.want == goai.StopReasonError && err == nil || tc.want != goai.StopReasonError && err != nil {
				t.Fatalf("terminal error contract err=%v reason=%q", err, tc.want)
			}
			if tc.reason == "completed" {
				want := &goai.Usage{Input: 15, Output: 7, CacheRead: 2, CacheWrite: 3, TotalTokens: 27}
				if result.Usage.Input != want.Input || result.Usage.Output != want.Output || result.Usage.CacheRead != want.CacheRead || result.Usage.CacheWrite != want.CacheWrite || result.Usage.TotalTokens != want.TotalTokens {
					t.Fatalf("completed usage=%#v", result.Usage)
				}
			} else if tc.want == goai.StopReasonLength && (result.Usage.Input != 25 || result.Usage.CacheRead != 5 || result.Usage.CacheWrite != 0 || result.Usage.Output != 12 || result.Usage.TotalTokens != 42) {
				t.Fatalf("incomplete usage=%#v", result.Usage)
			}
		})
	}

	_, result, err := runTerminalV170(t, []string{`{"type":"response.failed","response":{"id":"resp_failed","status":"failed","error":{"code":"server_error","message":"boom"}}}`}, nil)
	if err == nil || result == nil || result.RawStopReason != "failed" || !strings.Contains(err.Error(), "server_error: boom") {
		t.Fatalf("failed terminal result=%#v err=%v", result, err)
	}
}
