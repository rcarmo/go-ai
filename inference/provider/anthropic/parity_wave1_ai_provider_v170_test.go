package anthropic

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func TestParityWave1AnthropicTemperatureAndThinkingPublicPayloadsV170(t *testing.T) {
	tests := []struct {
		name          string
		model         string
		temperature   *float64
		reasoning     *goai.ThinkingLevel
		wantTemp      *float64
		checkThinking bool
		wantThinking  *anthropicThinking
		wantEffort    *string
	}{
		{name: "opus-4.7 temperature off", model: "claude-opus-4-7", temperature: float64Pointer(0)},
		{name: "opus-4.8 temperature off", model: "claude-opus-4-8", temperature: float64Pointer(0)},
		{name: "sonnet-5 temperature off", model: "claude-sonnet-5", temperature: float64Pointer(0)},
		{name: "opus-4.7 default temperature off", model: "claude-opus-4-7", temperature: float64Pointer(1)},
		{name: "opus-4.6 temperature on", model: "claude-opus-4-6", temperature: float64Pointer(0), wantTemp: float64Pointer(0)},
		{name: "sonnet-4.6 temperature on", model: "claude-sonnet-4-6", temperature: float64Pointer(0), wantTemp: float64Pointer(0)},
		{name: "budget thinking disabled", model: "claude-sonnet-4-5", checkThinking: true, wantThinking: &anthropicThinking{Type: "disabled"}},
		{name: "adaptive thinking disabled", model: "claude-opus-4-6", checkThinking: true, wantThinking: &anthropicThinking{Type: "disabled"}},
		{name: "opus-4.8 thinking disabled", model: "claude-opus-4-8", checkThinking: true, wantThinking: &anthropicThinking{Type: "disabled"}},
		{name: "fable off omitted", model: "claude-fable-5", checkThinking: true},
		{name: "opus-4.8 adaptive high", model: "claude-opus-4-8", reasoning: thinkingPointer(goai.ThinkingHigh), checkThinking: true, wantThinking: &anthropicThinking{Type: "adaptive", Display: "summarized"}, wantEffort: stringPointer("high")},
		{name: "sonnet-5 adaptive high", model: "claude-sonnet-5", reasoning: thinkingPointer(goai.ThinkingHigh), checkThinking: true, wantThinking: &anthropicThinking{Type: "adaptive", Display: "summarized"}, wantEffort: stringPointer("high")},
		{name: "opus-4.8 adaptive xhigh", model: "claude-opus-4-8", reasoning: thinkingPointer(goai.ThinkingXHigh), checkThinking: true, wantThinking: &anthropicThinking{Type: "adaptive", Display: "summarized"}, wantEffort: stringPointer("xhigh")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var model *goai.Model
			if tt.model == "claude-sonnet-4-5" {
				model = historicalSonnet45V170(t)
			} else {
				model = mustAnthropicModel(t, tt.model)
			}
			payload := captureParityWave1AnthropicPayload(t, model, &goai.StreamOptions{Temperature: tt.temperature, Reasoning: tt.reasoning})
			if !equalFloatPointers(payload.Temperature, tt.wantTemp) {
				t.Fatalf("temperature = %v, want %v", payload.Temperature, tt.wantTemp)
			}
			if tt.checkThinking {
				if tt.wantThinking != nil && (payload.Thinking == nil || payload.Thinking.Type != tt.wantThinking.Type || payload.Thinking.Display != tt.wantThinking.Display) {
					t.Fatalf("thinking = %#v, want %#v", payload.Thinking, tt.wantThinking)
				}
				if tt.wantThinking == nil && payload.Thinking != nil {
					t.Fatalf("thinking = %#v, want omitted", payload.Thinking)
				}
			}
			if tt.wantEffort == nil && tt.checkThinking {
				if payload.OutputConfig != nil {
					t.Fatalf("output_config = %#v, want omitted", payload.OutputConfig)
				}
			} else if tt.wantEffort != nil && (payload.OutputConfig == nil || payload.OutputConfig.Effort != *tt.wantEffort) {
				t.Fatalf("output_config = %#v, want effort %q", payload.OutputConfig, *tt.wantEffort)
			}
		})
	}
}

func TestParityWave1AnthropicCustomTemperaturePublicPayloadV170(t *testing.T) {
	model := &goai.Model{ID: "vendor--claude-opus-4-7", Provider: "vendor-proxy", Api: goai.ApiAnthropicMessages, BaseURL: "https://anthropic.example", Reasoning: true, AnthropicCompat: &goai.AnthropicMessagesCompat{SupportsTemperature: boolPtr(false)}}
	payload := captureParityWave1AnthropicPayload(t, model, &goai.StreamOptions{Temperature: float64Pointer(0)})
	if payload.Temperature != nil {
		t.Fatalf("temperature = %v, want omitted", payload.Temperature)
	}
}

func TestParityWave1AnthropicOAuthToolNamesPublicRoundTripV170(t *testing.T) {
	for _, tt := range []struct{ original, outbound string }{
		{"todowrite", "TodoWrite"},
		{"read", "Read"},
		{"find", "find"},
		{"my_custom_tool", "my_custom_tool"},
	} {
		t.Run(tt.original, func(t *testing.T) {
			var sent string
			model := &goai.Model{ID: "claude-sonnet-4-6", Provider: goai.ProviderAnthropic, Api: goai.ApiAnthropicMessages, BaseURL: "https://anthropic.example"}
			input := &goai.Context{Messages: []goai.Message{goai.UserMessage("Use the tool")}, Tools: []goai.Tool{{Name: tt.original, Description: "test", Parameters: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}}}`)}}}
			opts := &goai.StreamOptions{APIKey: "sk-ant-oat-test", RetryConfig: &goai.RetryConfig{MaxRetries: 0}, HTTPTransport: anthropicThreadTestTransport(func(req *http.Request) (*http.Response, error) {
				var payload struct {
					Tools []struct {
						Name string `json:"name"`
					} `json:"tools"`
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					return nil, err
				}
				if len(payload.Tools) != 1 {
					t.Fatalf("tools = %#v", payload.Tools)
				}
				sent = payload.Tools[0].Name
				body := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_test\",\"usage\":{}}}\n\n" +
					"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tool_test\",\"name\":" + mustJSONString(tt.outbound) + ",\"input\":{}}}\n\n" +
					"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
					"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"}}\n\n" +
					"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			var returned string
			var done *goai.Message
			for event := range goai.Stream(t.Context(), model, input, opts) {
				switch e := event.(type) {
				case *goai.ToolCallEndEvent:
					returned = e.ToolCall.Name
				case *goai.DoneEvent:
					done = e.Message
				case *goai.ErrorEvent:
					t.Fatal(e.Err)
				}
			}
			if sent != tt.outbound {
				t.Fatalf("outbound name = %q, want %q", sent, tt.outbound)
			}
			if done == nil || done.StopReason != goai.StopReasonToolUse {
				t.Fatalf("completion = %#v, want toolUse", done)
			}
			if returned != tt.original {
				t.Fatalf("inbound name = %q, want %q", returned, tt.original)
			}
		})
	}
}

var errParityWave1PayloadCaptured = errors.New("parity-wave1 payload captured")

func captureParityWave1AnthropicPayload(t *testing.T, model *goai.Model, supplied *goai.StreamOptions) anthropicRequest {
	t.Helper()
	copyModel := *model
	copyModel.BaseURL = "https://anthropic.example"
	var payload anthropicRequest
	opts := goai.StreamOptions{APIKey: "fake-key", RetryConfig: &goai.RetryConfig{MaxRetries: 0}}
	if supplied != nil {
		opts = *supplied
		opts.APIKey = "fake-key"
		opts.RetryConfig = &goai.RetryConfig{MaxRetries: 0}
	}
	opts.OnPayload = func(raw any, _ *goai.Model) (any, error) {
		request, ok := raw.(anthropicRequest)
		if !ok {
			return nil, errors.New("unexpected Anthropic payload type")
		}
		payload = request
		return nil, errParityWave1PayloadCaptured
	}
	for event := range goai.Stream(t.Context(), &copyModel, &goai.Context{Messages: []goai.Message{goai.UserMessage("Hello")}}, &opts) {
		if terminal, ok := event.(*goai.ErrorEvent); ok && !errors.Is(terminal.Err, errParityWave1PayloadCaptured) {
			t.Fatal(terminal.Err)
		}
	}
	return payload
}

func float64Pointer(value float64) *float64                        { return &value }
func thinkingPointer(value goai.ThinkingLevel) *goai.ThinkingLevel { return &value }
func stringPointer(value string) *string                           { return &value }

func equalFloatPointers(left, right *float64) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}
