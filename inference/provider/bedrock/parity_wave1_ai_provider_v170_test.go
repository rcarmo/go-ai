package bedrock

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	goai "github.com/rcarmo/go-ai"
)

func TestParityWave1BedrockCacheWriteOneHourPublicV170(t *testing.T) {
	server := parityWave1BedrockEventStreamServer(t, []parityWave1BedrockFrame{
		{name: "messageStart", payload: `{"role":"assistant"}`},
		{name: "metadata", payload: `{"usage":{"inputTokens":100,"outputTokens":5,"totalTokens":1000105,"cacheWriteInputTokens":1000000,"cacheDetails":[{"ttl":"1h","inputTokens":150000},{"ttl":"5m","inputTokens":600000},{"ttl":"1h","inputTokens":250000}]}}`},
		{name: "messageStop", payload: `{"stopReason":"end_turn"}`},
	})
	goai.RegisterBuiltinModels()
	model := *goai.GetModel(goai.ProviderAmazonBedrock, "us.anthropic.claude-opus-4-8")
	model.BaseURL = server.URL
	message := parityWave1BedrockComplete(t, &model)
	if message.Usage.CacheWrite != 1_000_000 {
		t.Fatalf("cacheWrite = %d, want 1000000", message.Usage.CacheWrite)
	}
	if message.Usage.CacheWrite1h != 400_000 {
		t.Fatalf("cacheWrite1h = %d, want 400000", message.Usage.CacheWrite1h)
	}
	want := (600_000*model.Cost.CacheWrite + 400_000*model.Cost.Input*2) / 1_000_000
	if math.Abs(message.Usage.Cost.CacheWrite-want) > 1e-10 {
		t.Fatalf("cacheWrite cost = %.12f, want %.12f", message.Usage.Cost.CacheWrite, want)
	}
}

func TestParityWave1BedrockStrictSessionPublicV170(t *testing.T) {
	var flags [][]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct {
			ToolConfig struct {
				Tools []struct {
					ToolSpec struct {
						Name   string `json:"name"`
						Strict *bool  `json:"strict"`
					} `json:"toolSpec"`
				} `json:"tools"`
			} `json:"toolConfig"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		trace := make([]any, len(payload.ToolConfig.Tools))
		for index, tool := range payload.ToolConfig.Tools {
			if tool.ToolSpec.Strict != nil {
				trace[index] = *tool.ToolSpec.Strict
			}
		}
		flags = append(flags, trace)
		if payload.ToolConfig.Tools[0].ToolSpec.Strict != nil && *payload.ToolConfig.Tools[0].ToolSpec.Strict {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Amzn-Errortype", "ValidationException")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"Schemas contains too many parameters with union types (20 parameters with type arrays or anyOf)."}`))
			return
		}
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		encoder := eventstream.NewEncoder()
		for _, frame := range []parityWave1BedrockFrame{{name: "messageStart", payload: `{"role":"assistant"}`}, {name: "messageStop", payload: `{"stopReason":"end_turn"}`}} {
			var headers eventstream.Headers
			headers.Set(":message-type", eventstream.StringValue("event"))
			headers.Set(":event-type", eventstream.StringValue(frame.name))
			headers.Set(":content-type", eventstream.StringValue("application/json"))
			if err := encoder.Encode(w, eventstream.Message{Headers: headers, Payload: []byte(frame.payload)}); err != nil {
				t.Error(err)
			}
		}
	}))
	defer server.Close()
	model := &goai.Model{ID: "test-model", Provider: goai.ProviderAmazonBedrock, Api: goai.ApiBedrockConverseStream, BaseURL: server.URL, BedrockCompat: &goai.BedrockCompat{SupportsStrictMode: boolPointer(true)}}
	tools := []goai.Tool{
		mainStrictTool("preferred", "prefer"),
		mainStrictTool("required", "require"),
	}
	input := &goai.Context{Messages: []goai.Message{goai.UserMessage("Hello")}, Tools: tools}
	complete := func(session string) *goai.Message {
		message, err := goai.Complete(t.Context(), model, input, &goai.StreamOptions{Region: "us-east-1", SessionID: session, Env: goai.ProviderEnv{"AWS_BEDROCK_SKIP_AUTH": "1", "AWS_EC2_METADATA_DISABLED": "true"}})
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	if err := goai.CleanupSessionResources(""); err != nil {
		t.Fatal(err)
	}
	complete("")
	complete("")
	if want := [][]any{{true, true}, {nil, true}, {true, true}, {nil, true}}; fmt.Sprint(flags) != fmt.Sprint(want) {
		t.Fatalf("sessionless strict flags = %v, want %v", flags, want)
	}
	flags = nil
	first := complete("rejected")
	second := complete("rejected")
	complete("other")
	if len(first.Diagnostics) == 0 || first.Diagnostics[0].Type != "bedrock_strict_tools_fallback" {
		t.Fatalf("first diagnostics = %#v", first.Diagnostics)
	}
	if len(second.Diagnostics) != 0 {
		t.Fatalf("remembered diagnostics = %#v", second.Diagnostics)
	}
	want := [][]any{{true, true}, {nil, true}, {nil, true}, {true, true}, {nil, true}}
	if fmt.Sprint(flags) != fmt.Sprint(want) {
		t.Fatalf("strict flags = %v, want %v", flags, want)
	}
	if err := goai.CleanupSessionResources("rejected"); err != nil {
		t.Fatal(err)
	}
	complete("rejected")
	if got := fmt.Sprint(flags[len(flags)-2:]); got != fmt.Sprint([][]any{{true, true}, {nil, true}}) {
		t.Fatalf("strict flags after cleanup = %s", got)
	}
}

func TestParityWave1BedrockStreamStatePublicV170(t *testing.T) {
	text, want := bedrockStreamArguments(5_000)
	frames := []parityWave1BedrockFrame{
		{name: "messageStart", payload: `{"role":"assistant"}`},
		{name: "contentBlockDelta", payload: `{"contentBlockIndex":0,"delta":{"reasoningContent":{"redactedContent":"AQI="}}}`},
		{name: "contentBlockDelta", payload: `{"contentBlockIndex":0,"delta":{"reasoningContent":{"redactedContent":"Aw=="}}}`},
		{name: "contentBlockStop", payload: `{"contentBlockIndex":0}`},
		{name: "contentBlockStart", payload: `{"contentBlockIndex":1,"start":{"toolUse":{"toolUseId":"tool_1","name":"write"}}}`},
	}
	for index := 0; index < len(text); index += 32 {
		end := min(index+32, len(text))
		frames = append(frames, parityWave1BedrockFrame{name: "contentBlockDelta", payload: fmt.Sprintf(`{"contentBlockIndex":1,"delta":{"toolUse":{"input":%s}}}`, parityWave1JSONString(text[index:end]))})
	}
	frames = append(frames,
		parityWave1BedrockFrame{name: "contentBlockStop", payload: `{"contentBlockIndex":1}`},
		parityWave1BedrockFrame{name: "messageStop", payload: `{"stopReason":"tool_use"}`},
	)
	server := parityWave1BedrockEventStreamServer(t, frames)
	model := &goai.Model{ID: "test-model", Provider: goai.ProviderAmazonBedrock, Api: goai.ApiBedrockConverseStream, BaseURL: server.URL}
	var final *goai.Message
	previous := -1
	for event := range goai.Stream(t.Context(), model, &goai.Context{Messages: []goai.Message{goai.UserMessage("write")}}, &goai.StreamOptions{Region: "us-east-1", Env: goai.ProviderEnv{"AWS_BEDROCK_SKIP_AUTH": "1", "AWS_EC2_METADATA_DISABLED": "true"}}) {
		switch e := event.(type) {
		case *goai.StartEvent, *goai.ThinkingStartEvent, *goai.ThinkingDeltaEvent, *goai.ThinkingEndEvent, *goai.ToolCallStartEvent:
			partial := parityWave1Partial(e)
			parityWave1AssertBedrockNoState(t, partial.Content)
		case *goai.ToolCallDeltaEvent:
			parityWave1AssertBedrockNoState(t, e.Partial.Content)
			if content, ok := e.Partial.Content[e.ContentIndex].Arguments["content"].(string); ok {
				if len(content) < previous || !strings.HasPrefix(want["content"].(string), content) {
					t.Fatal("argument preview is not a stable prefix")
				}
				previous = len(content)
			}
		case *goai.ToolCallEndEvent:
			arguments, _ := e.ToolCall.Arguments.(map[string]any)
			if e.ToolCall.ArgumentsError != "" || arguments["path"] != want["path"] || arguments["content"] != want["content"] {
				t.Fatalf("tool call = %#v, want %#v", e.ToolCall, want)
			}
			parityWave1AssertBedrockNoState(t, e.Partial.Content)
		case *goai.DoneEvent:
			final = e.Message
		case *goai.ErrorEvent:
			t.Fatal(e.Err)
		}
	}
	if final == nil || final.StopReason != goai.StopReasonToolUse {
		t.Fatalf("completion = %#v, want toolUse", final)
	}
	if len(final.Content) != 2 || final.Content[0].Thinking != "[Reasoning redacted]" || final.Content[0].ThinkingSignature != "AQID" || !final.Content[0].Redacted {
		t.Fatalf("final content = %#v", final.Content)
	}
	parityWave1AssertBedrockNoState(t, final.Content)
}

func boolPointer(value bool) *bool { return &value }

type parityWave1BedrockFrame struct {
	name    string
	payload string
}

func parityWave1BedrockEventStreamServer(t *testing.T, frames []parityWave1BedrockFrame) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		encoder := eventstream.NewEncoder()
		for _, frame := range frames {
			var headers eventstream.Headers
			headers.Set(":message-type", eventstream.StringValue("event"))
			headers.Set(":event-type", eventstream.StringValue(frame.name))
			headers.Set(":content-type", eventstream.StringValue("application/json"))
			if err := encoder.Encode(w, eventstream.Message{Headers: headers, Payload: []byte(frame.payload)}); err != nil {
				t.Error(err)
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func parityWave1JSONString(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func parityWave1BedrockComplete(t *testing.T, model *goai.Model) *goai.Message {
	t.Helper()
	message, err := goai.Complete(t.Context(), model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{Region: "us-east-1", Env: goai.ProviderEnv{"AWS_BEDROCK_SKIP_AUTH": "1", "AWS_EC2_METADATA_DISABLED": "true"}})
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func parityWave1Partial(event any) *goai.Message {
	switch e := event.(type) {
	case *goai.StartEvent:
		return e.Partial
	case *goai.ThinkingStartEvent:
		return e.Partial
	case *goai.ThinkingDeltaEvent:
		return e.Partial
	case *goai.ThinkingEndEvent:
		return e.Partial
	case *goai.ToolCallStartEvent:
		return e.Partial
	default:
		return nil
	}
}

func parityWave1AssertBedrockNoState(t *testing.T, blocks []goai.ContentBlock) {
	t.Helper()
	for _, block := range blocks {
		raw, err := json.Marshal(block)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"index", "partialJson", "redactedChunks"} {
			if _, ok := fields[key]; ok {
				t.Fatalf("%s stream state escaped into %s", key, raw)
			}
		}
	}
}
