package goai_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	goai "github.com/rcarmo/go-ai"
	_ "github.com/rcarmo/go-ai/inference/provider/openaicodex"
	_ "github.com/rcarmo/go-ai/inference/provider/openairesponses"
)

const parityWave2CopilotID = "call_4VnzVawQXPB9MgYib7CiQFEY|I9b95oN1wD/cHXKTw3PpRkL6KkCtzTJhUxMouMWYwHeTo2j3htzfSk7YPx2vifiIM4g3A8XXyOj8q4Bt6SLUG7gqY1E3ELkrkVQNHglRfUmWj84lqxJY+Puieb3VKyX0FB+83TUzn91cDMF/4gzt990IzqVrc+nIb9RRscRD070Du16q1glydVjWR0SBJsE6TbY/esOjFpqplogQqrajm1eI++f3eLi73R6q7hVusY0QbeFySVxABCjhN0lXB04caBe1rzHjYzul6MAXj7uq+0r17VLq+yrtyYhN12wkmFqHeqTyEei6EFPbMy24Nc+IbJlkP0OCg02W+gOnyBFcbi2ctvJFSOhSjt1CqBdqCnnhwUqXjbWiT0wh3DmLScRgTHmGkaI+oAcQQjfic65nxj+TnEkReA=="

type parityWave2Capture struct {
	body    map[string]any
	header  http.Header
	frames  []any
	request *http.Request
}

func (c *parityWave2Capture) RoundTrip(request *http.Request) (*http.Response, error) {
	c.request = request.Clone(request.Context())
	c.header = request.Header.Clone()
	reader, err := parityWave2RequestReader(request)
	if err != nil {
		return nil, err
	}
	if err := json.NewDecoder(reader).Decode(&c.body); err != nil {
		return nil, fmt.Errorf("decode parity request: %w", err)
	}
	var wire bytes.Buffer
	for _, frame := range c.frames {
		raw, marshalErr := json.Marshal(frame)
		if marshalErr != nil {
			return nil, marshalErr
		}
		fmt.Fprintf(&wire, "data: %s\n\n", raw)
	}
	if len(c.frames) == 0 {
		fmt.Fprint(&wire, "data: [DONE]\n\n")
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(bytes.NewReader(wire.Bytes())), Request: request}, nil
}

func parityWave2RequestReader(request *http.Request) (io.Reader, error) {
	switch request.Header.Get("Content-Encoding") {
	case "zstd":
		decoder, err := zstd.NewReader(request.Body)
		if err != nil {
			return nil, err
		}
		return decoder, nil
	case "gzip":
		return gzip.NewReader(request.Body)
	default:
		return request.Body, nil
	}
}

func parityWave2Run(t *testing.T, model *goai.Model, input *goai.Context, opts *goai.StreamOptions, frames ...any) (*goai.Message, map[string]any, http.Header) {
	t.Helper()
	capture := &parityWave2Capture{frames: frames}
	copyOpts := *opts
	copyOpts.HTTPTransport = capture
	zero := 0
	copyOpts.MaxRetries = &zero
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var result *goai.Message
	for event := range goai.Stream(ctx, model, input, &copyOpts) {
		switch event := event.(type) {
		case *goai.ErrorEvent:
			t.Fatalf("public %s transport failed: %v", model.Api, event.Err)
		case *goai.DoneEvent:
			result = event.Message
		}
	}
	if result == nil {
		t.Fatal("public transport did not emit a terminal assistant message")
	}
	if capture.body == nil {
		t.Fatal("public transport did not receive the request body")
	}
	return result, capture.body, capture.header
}

func parityWave2Completed(id string) any {
	return map[string]any{"type": "response.completed", "response": map[string]any{"id": id, "status": "completed"}}
}

func parityWave2Input(body map[string]any) []any {
	items, _ := body["input"].([]any)
	return items
}

func parityWave2Map(value any) map[string]any {
	item, _ := value.(map[string]any)
	return item
}

func parityWave2OpenAIModel() *goai.Model {
	return &goai.Model{ID: "gpt-5-mini", Provider: goai.ProviderOpenAI, Api: goai.ApiOpenAIResponses, BaseURL: "https://api.openai.com/v1", Reasoning: true, Input: []string{"text"}, ContextWindow: 400000, MaxTokens: 128000, Cost: goai.ModelCost{Input: 1, Output: 2, CacheRead: 0.5, CacheWrite: 1}}
}

func parityWave2CodexModel() *goai.Model {
	model := parityWave2OpenAIModel()
	model.ID = "gpt-6.1-sol"
	model.Provider = goai.ProviderOpenAICodex
	model.Api = goai.ApiOpenAICodexResponses
	model.BaseURL = "https://chatgpt.com/backend-api"
	return model
}

func parityWave2CodexToken() string {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"acct_parity"}}`))
	return "header." + claims + ".signature"
}

func TestOpenAIResponsesParityWave2PublicRequestPolicy(t *testing.T) {
	max := 1000
	cacheLong := goai.CacheRetentionLong

	t.Run("chatgpt sign-in fields", func(t *testing.T) {
		model := parityWave2OpenAIModel()
		_, body, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "chatgpt-access-token", MaxTokens: &max, Temperature: func() *float64 { v := 0.5; return &v }(), CacheRetention: cacheLong}, parityWave2Completed("resp_signin"))
		for _, field := range []string{"max_output_tokens", "temperature", "prompt_cache_retention", "prompt_cache_options"} {
			if _, present := body[field]; present {
				t.Errorf("ChatGPT sign-in request includes %s = %v; want absent", field, body[field])
			}
		}
	})

	t.Run("api-key and proxy fields", func(t *testing.T) {
		for _, tc := range []struct {
			name, key, baseURL string
		}{
			{"OpenAI API key", "sk-proj-test", "https://api.openai.com/v1"},
			{"compatible endpoint", "gateway-key", "https://gateway.example.com/v1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				model := parityWave2OpenAIModel()
				model.BaseURL = tc.baseURL
				temperature := 0.5
				_, body, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: tc.key, MaxTokens: &max, Temperature: &temperature, CacheRetention: cacheLong}, parityWave2Completed("resp_fields"))
				if body["max_output_tokens"] != float64(1000) || body["temperature"] != 0.5 || body["prompt_cache_retention"] != "24h" {
					t.Errorf("request fields = %#v; want max 1000, temperature 0.5 and 24h retention", body)
				}
			})
		}
	})

	t.Run("explicit prompt cache mode", func(t *testing.T) {
		model := parityWave2OpenAIModel()
		model.ResponsesCompat = &goai.OpenAIResponsesCompat{SupportsExplicitPromptCacheMode: boolParityWave2(true)}
		_, signIn, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "chatgpt-access-token", CacheRetention: cacheLong}, parityWave2Completed("resp_signin_cache"))
		_, apiKey, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "sk-proj-test", CacheRetention: cacheLong}, parityWave2Completed("resp_key_cache"))
		if _, present := signIn["prompt_cache_options"]; present {
			t.Errorf("sign-in prompt_cache_options = %v; want absent", signIn["prompt_cache_options"])
		}
		if !reflect.DeepEqual(apiKey["prompt_cache_options"], map[string]any{"ttl": "30m"}) {
			t.Errorf("API-key prompt_cache_options = %v; want ttl 30m", apiKey["prompt_cache_options"])
		}
	})

	t.Run("prompt cache key policy", func(t *testing.T) {
		for _, tc := range []struct {
			name, mode string
			retention  goai.CacheRetention
			want       any
		}{
			{"default", "", goai.CacheRetentionShort, "session-123"},
			{"enabled", "enabled", goai.CacheRetentionShort, "session-123"},
			{"disabled", "disabled", goai.CacheRetentionShort, nil},
			{"none overrides enabled", "enabled", goai.CacheRetentionNone, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				model := parityWave2OpenAIModel()
				model.Provider = goai.Provider("proxy")
				model.BaseURL = "https://proxy.example.com/v1"
				model.ResponsesCompat = &goai.OpenAIResponsesCompat{PromptCacheKeyMode: tc.mode}
				_, body, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, &goai.StreamOptions{APIKey: "test-key", SessionID: "session-123", CacheRetention: tc.retention}, parityWave2Completed("resp_key_mode"))
				got, present := body["prompt_cache_key"]
				if tc.want == nil && present || tc.want != nil && got != tc.want {
					t.Errorf("prompt_cache_key = %v present=%t; want %v", got, present, tc.want)
				}
			})
		}
	})
}

func boolParityWave2(value bool) *bool { return &value }

func TestOpenAIResponsesParityWave2CompatibilityWire(t *testing.T) {
	goai.RegisterBuiltinModels()

	t.Run("default reasoning by published model", func(t *testing.T) {
		for _, tc := range []struct {
			provider goai.Provider
			id       string
			present  bool
			effort   string
		}{
			{goai.ProviderGitHubCopilot, "gpt-6-sol", false, ""},
			{goai.ProviderOpenAI, "gpt-5.1", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.2", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.3-codex", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.4", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.4-mini", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.4-nano", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.5", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.6-sol", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.6-terra", true, "none"},
			{goai.ProviderOpenAI, "gpt-5.6-luna", true, "none"},
			{goai.ProviderOpenAI, "gpt-6-sol", true, "none"},
			{goai.ProviderOpenAI, "gpt-6-luna", true, "none"},
			{goai.ProviderOpenAI, "gpt-5", false, ""},
			{goai.ProviderOpenAI, "gpt-5-mini", false, ""},
			{goai.ProviderOpenAI, "gpt-5-nano", false, ""},
			{goai.ProviderOpenAI, "gpt-5-pro", false, ""},
			{goai.ProviderOpenAI, "gpt-5.2-pro", false, ""},
			{goai.ProviderOpenAI, "gpt-5.4-pro", false, ""},
			{goai.ProviderOpenAI, "gpt-5.5-pro", false, ""},
		} {
			t.Run(string(tc.provider)+"/"+tc.id, func(t *testing.T) {
				model := goai.GetModel(tc.provider, tc.id)
				if model == nil || model.Api != goai.ApiOpenAIResponses {
					t.Fatal("missing pinned Responses model")
				}
				_, body, _ := parityWave2Run(t, model, &goai.Context{SystemPrompt: "sys", Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "sk-test"}, parityWave2Completed("resp_defaults"))
				value, present := body["reasoning"]
				if present != tc.present || tc.present && !reflect.DeepEqual(value, map[string]any{"effort": tc.effort}) {
					t.Errorf("reasoning = %v present=%t; want present=%t effort=%q", value, present, tc.present, tc.effort)
				}
			})
		}
	})

	t.Run("strict tools and required tool choice", func(t *testing.T) {
		for _, providerModel := range []struct {
			provider goai.Provider
			id       string
		}{
			{goai.ProviderCloudflareAIGateway, "gpt-5.6-sol"},
			{goai.ProviderGitHubCopilot, "gpt-5.3-codex"},
			{goai.ProviderGitHubCopilot, "mai-code-2"},
			{goai.ProviderGitHubCopilot, "grok-4.7"},
		} {
			model := goai.GetModel(providerModel.provider, providerModel.id)
			if model == nil {
				t.Fatal("missing strict Responses model")
			}
			input := &goai.Context{Messages: []goai.Message{goai.UserMessage("Use a tool.")}, Tools: []goai.Tool{
				{Name: "ordinary", Description: "An ordinary tool", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"offset":{"type":"number"}},"required":["path"]}`)},
				{Name: "constrained", Description: "A constrained tool", Parameters: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}`), ConstrainedSampling: &goai.ToolConstrainedSampling{Type: "json_schema", Strict: "prefer"}},
			}}
			_, body, _ := parityWave2Run(t, model, input, &goai.StreamOptions{APIKey: "sk-test"}, parityWave2Completed("resp_strict"))
			tools, _ := body["tools"].([]any)
			if len(tools) != 2 || parityWave2Map(tools[0])["strict"] != false || parityWave2Map(tools[1])["strict"] != true {
				t.Errorf("strict tools = %#v; want ordinary false and constrained true", tools)
			}
			parameters := parityWave2Map(tools[0])["parameters"].(map[string]any)
			if !reflect.DeepEqual(parameters["required"], []any{"path"}) {
				t.Errorf("ordinary required = %#v; want path only", parameters["required"])
			}
		}

		model := goai.GetModel(goai.ProviderOpenAI, "gpt-5.6-luna")
		_, body, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("Do not call ping. Respond with text instead.")}, Tools: []goai.Tool{{Name: "ping", Description: "Ping", Parameters: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}}}`)}}}, &goai.StreamOptions{APIKey: "sk-test", ToolChoice: goai.ToolChoiceRequired}, parityWave2Completed("resp_choice"))
		items := parityWave2Input(body)
		if body["tool_choice"] != "required" || len(items) < 1 || parityWave2Map(items[0])["type"] != "additional_tools" {
			t.Errorf("required tool payload = %#v; want tool_choice required with additional_tools first", body)
		}
	})

	t.Run("cache affinity", func(t *testing.T) {
		for _, tc := range []struct {
			name, provider, baseURL, format, wantSession, wantRequest, wantX string
			retention                                                        goai.CacheRetention
			override                                                         map[string]string
		}{
			{name: "official", provider: string(goai.ProviderOpenAI), baseURL: "https://api.openai.com/v1", wantSession: "session-123", wantRequest: "session-123"},
			{name: "proxy", provider: "opencode", baseURL: "https://proxy.example.com/v1", wantSession: "session-123", wantRequest: "session-123"},
			{name: "OpenRouter explicit", provider: "proxy", baseURL: "https://proxy.example.com/v1", format: "openrouter", wantX: "session-123"},
			{name: "OpenRouter detected", provider: string(goai.ProviderOpenRouter), baseURL: "https://openrouter.ai/api/v1", wantX: "session-123"},
			{name: "no session explicit", provider: "proxy", baseURL: "https://proxy.example.com/v1", format: "openai-nosession", wantRequest: "session-123"},
			{name: "OpenCode generated", provider: string(goai.ProviderOpenCode), baseURL: "https://proxy.example.com/v1", format: "openai-nosession", wantRequest: "session-123"},
			{name: "override", provider: string(goai.ProviderOpenAI), baseURL: "https://api.openai.com/v1", wantSession: "override-session", wantRequest: "override-request", override: map[string]string{"session-id": "override-session", "x-client-request-id": "override-request"}},
			{name: "none", provider: string(goai.ProviderOpenAI), baseURL: "https://api.openai.com/v1", retention: goai.CacheRetentionNone},
		} {
			t.Run(tc.name, func(t *testing.T) {
				model := parityWave2OpenAIModel()
				model.Provider = goai.Provider(tc.provider)
				model.BaseURL = tc.baseURL
				if tc.format != "" {
					model.ResponsesCompat = &goai.OpenAIResponsesCompat{SessionAffinityFormat: tc.format}
				}
				_, body, headers := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "sk-test", SessionID: "session-123", CacheRetention: tc.retention, Headers: tc.override}, parityWave2Completed("resp_affinity"))
				for header, want := range map[string]string{"session-id": tc.wantSession, "session_id": "", "x-client-request-id": tc.wantRequest, "x-session-id": tc.wantX} {
					if got := headers.Get(header); got != want {
						t.Errorf("%s = %q; want %q", header, got, want)
					}
				}
				if tc.retention == goai.CacheRetentionNone {
					if _, present := body["prompt_cache_key"]; present {
						t.Errorf("cache none includes prompt_cache_key = %v", body["prompt_cache_key"])
					}
				} else if _, present := body["session_id"]; present || body["prompt_cache_key"] != "session-123" {
					t.Errorf("affinity payload = %#v; want no session_id and prompt_cache_key", body)
				}
			})
		}

		model := parityWave2OpenAIModel()
		_, body, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "sk-test", SessionID: strings.Repeat("x", 67)}, parityWave2Completed("resp_clamp"))
		if body["prompt_cache_key"] != strings.Repeat("x", 64) {
			t.Errorf("clamped prompt cache key = %v", body["prompt_cache_key"])
		}
	})

	t.Run("service tier cost and max output", func(t *testing.T) {
		for _, tc := range []struct {
			id, requested, returned string
			multiplier              float64
		}{
			{"gpt-5.4", "priority", "priority", 2},
			{"gpt-5.5", "priority", "priority", 2.5},
			{"gpt-5.5", "flex", "flex", 0.5},
			{"gpt-6-luna", "priority", "fast", 2},
			{"gpt-6-luna", "fast", "fast", 2},
		} {
			model := goai.GetModel(goai.ProviderOpenAI, tc.id)
			frame := map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "service_tier": tc.returned, "usage": map[string]any{"input_tokens": 100000, "output_tokens": 100000, "total_tokens": 200000, "input_tokens_details": map[string]any{"cached_tokens": 0}}}}
			result, _, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "sk-test", ServiceTier: tc.requested}, frame)
			wantInput, wantOutput := model.Cost.Input*tc.multiplier*0.1, model.Cost.Output*tc.multiplier*0.1
			if result.Usage == nil || mathAbsParityWave2(result.Usage.Cost.Input-wantInput) >= 0.5e-12 || mathAbsParityWave2(result.Usage.Cost.Output-wantOutput) >= 0.5e-12 || mathAbsParityWave2(result.Usage.Cost.Total-(wantInput+wantOutput)) >= 0.5e-12 {
				t.Errorf("%s tier cost = %#v; want input %.16g output %.16g", tc.id, result.Usage, wantInput, wantOutput)
			}
		}
		cap := 1024
		model := goai.GetModel(goai.ProviderOpenAI, "gpt-5.4")
		_, body, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "sk-test", MaxTokens: &cap}, parityWave2Completed("resp_cap"))
		if body["max_output_tokens"] != float64(cap) {
			t.Errorf("max_output_tokens = %v; want %d", body["max_output_tokens"], cap)
		}
		copyModel := *model
		compat := *model.ResponsesCompat
		compat.SupportsMaxOutputTokens = boolParityWave2(false)
		copyModel.ResponsesCompat = &compat
		_, body, _ = parityWave2Run(t, &copyModel, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "sk-test", MaxTokens: &cap}, parityWave2Completed("resp_cap_off"))
		if _, present := body["max_output_tokens"]; present {
			t.Errorf("cap opt-out includes max_output_tokens = %v", body["max_output_tokens"])
		}
	})
}

func mathAbsParityWave2(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

func TestOpenAIResponsesParityWave2PublicToolHistory(t *testing.T) {
	t.Run("whitespace tool output", func(t *testing.T) {
		for _, text := range []string{"", "\r\n", " \n\t"} {
			model := parityWave2OpenAIModel()
			input := &goai.Context{Messages: []goai.Message{
				goai.UserMessage("Run the command"),
				{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, StopReason: goai.StopReasonToolUse, Usage: &goai.Usage{}, Content: []goai.ContentBlock{{Type: "toolCall", ID: "tool-1", Name: "bash", Arguments: map[string]any{"command": "true"}}}},
				{Role: goai.RoleToolResult, ToolCallID: "tool-1", ToolName: "bash", Content: []goai.ContentBlock{{Type: "text", Text: text}}},
			}}
			_, body, _ := parityWave2Run(t, model, input, &goai.StreamOptions{APIKey: "sk-test"}, parityWave2Completed("resp_empty"))
			var output any
			for _, raw := range parityWave2Input(body) {
				item := parityWave2Map(raw)
				if item["type"] == "function_call_output" {
					output = item["output"]
				}
			}
			if output != "(no tool output)" || strings.Contains(fmt.Sprint(output), "see attached image") {
				t.Errorf("tool output for %q = %v; want only no-tool-output placeholder", text, output)
			}
		}
	})

	t.Run("foreign Copilot tool item ID through Codex", func(t *testing.T) {
		model := parityWave2CodexModel()
		assistant := goai.Message{Role: goai.RoleAssistant, Api: goai.ApiOpenAIResponses, Provider: goai.ProviderGitHubCopilot, Model: "gpt-5.5", StopReason: goai.StopReasonToolUse, Usage: &goai.Usage{}, Content: []goai.ContentBlock{{Type: "toolCall", ID: parityWave2CopilotID, Name: "edit", Arguments: map[string]any{"path": "src/styles/app.css"}}}}
		input := &goai.Context{SystemPrompt: "You are concise.", Messages: []goai.Message{goai.UserMessage("Use the tool."), assistant, {Role: goai.RoleToolResult, ToolCallID: parityWave2CopilotID, ToolName: "edit", Content: []goai.ContentBlock{{Type: "text", Text: "ok"}}}}}
		_, body, _ := parityWave2Run(t, model, input, &goai.StreamOptions{APIKey: parityWave2CodexToken(), Transport: goai.TransportSSE}, parityWave2Completed("resp_foreign"))
		var call map[string]any
		for _, raw := range parityWave2Input(body) {
			item := parityWave2Map(raw)
			if item["type"] == "function_call" {
				call = item
			}
		}
		if call == nil {
			t.Fatal("Codex input is missing the replayed function_call")
		}
		itemID := strings.SplitN(parityWave2CopilotID, "|", 2)[1]
		want := "fc_" + parityWave2ShortHash(itemID)
		if call["id"] != want || len(fmt.Sprint(call["id"])) > 64 || !regexp.MustCompile(`^fc_[A-Za-z0-9]+$`).MatchString(fmt.Sprint(call["id"])) {
			t.Errorf("foreign function_call id = %v; want %q, <=64 chars and fc alphanumeric", call["id"], want)
		}
	})

	t.Run("multiple assistant text block IDs through Codex", func(t *testing.T) {
		model := parityWave2CodexModel()
		assistant := goai.Message{Role: goai.RoleAssistant, Api: goai.ApiAnthropicMessages, Provider: goai.ProviderAnthropic, Model: "claude-opus-4-8", StopReason: goai.StopReasonStop, Usage: &goai.Usage{}, Content: []goai.ContentBlock{{Type: "text", Text: "first answer"}, {Type: "text", Text: "visible answer"}}}
		_, body, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello"), assistant}}, &goai.StreamOptions{APIKey: parityWave2CodexToken(), Transport: goai.TransportSSE}, parityWave2Completed("resp_ids"))
		var ids []string
		for _, raw := range parityWave2Input(body) {
			item := parityWave2Map(raw)
			if item["type"] == "message" {
				if id, ok := item["id"].(string); ok {
					ids = append(ids, id)
				}
			}
		}
		if !reflect.DeepEqual(ids, []string{"msg_pi_1", "msg_pi_1_1"}) {
			t.Errorf("message IDs = %#v; want two unique source IDs msg_pi_1 and msg_pi_1_1", ids)
		}
	})
}

func parityWave2ShortHash(value string) string {
	h1, h2 := uint32(0xdeadbeef), uint32(0x41c6ce57)
	for _, r := range value {
		ch := uint32(r)
		h1 = uint32(uint64(h1^ch) * 2654435761)
		h2 = uint32(uint64(h2^ch) * 1597334677)
	}
	h1 = (uint32(uint64(h1^(h1>>16))*2246822507) ^ uint32(uint64(h2^(h2>>13))*3266489909))
	h2 = (uint32(uint64(h2^(h2>>16))*2246822507) ^ uint32(uint64(h1^(h1>>13))*3266489909))
	return fmt.Sprintf("%s%s", strings.ToLower(base36ParityWave2(h2)), strings.ToLower(base36ParityWave2(h1)))
}

func base36ParityWave2(value uint32) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	if value == 0 {
		return "0"
	}
	var out []byte
	for value > 0 {
		out = append([]byte{alphabet[value%36]}, out...)
		value /= 36
	}
	return string(out)
}

func TestOpenAIResponsesParityWave2PublicStreamSemantics(t *testing.T) {
	t.Run("input transformations direct and Codex", func(t *testing.T) {
		prefix := map[string]any{"type": "reasoning", "id": "rs_edited", "action": "removed", "reason": "prefix_mismatch"}
		boundary := map[string]any{"type": "reasoning", "id": "rs_old_turn", "action": "removed", "reason": "turn_boundary"}
		org := map[string]any{"type": "reasoning", "id": "rs_org", "action": "removed", "reason": "organization_mismatch"}
		for _, tc := range []struct {
			name  string
			model *goai.Model
			opts  *goai.StreamOptions
			kind  string
		}{
			{"direct completed", parityWave2OpenAIModel(), &goai.StreamOptions{APIKey: "sk-test"}, "response.completed"},
			{"direct incomplete", parityWave2OpenAIModel(), &goai.StreamOptions{APIKey: "sk-test"}, "response.incomplete"},
			{"Codex done", parityWave2CodexModel(), &goai.StreamOptions{APIKey: parityWave2CodexToken(), Transport: goai.TransportSSE}, "response.done"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				response := map[string]any{"id": "resp_transformations", "status": "completed", "output": []any{}, "input_transformations": []any{prefix, boundary, org}}
				if tc.kind == "response.incomplete" {
					response["status"], response["incomplete_details"] = "incomplete", map[string]any{"reason": "max_output_tokens"}
				}
				result, _, _ := parityWave2Run(t, tc.model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, tc.opts, map[string]any{"type": tc.kind, "response": response})
				if tc.kind == "response.incomplete" && result.StopReason != goai.StopReasonLength || tc.kind != "response.incomplete" && result.StopReason != goai.StopReasonStop {
					t.Errorf("stop reason = %q", result.StopReason)
				}
				if len(result.Diagnostics) != 1 || result.Diagnostics[0].Type != "openai_input_transformations" {
					t.Fatalf("diagnostics = %#v; want one OpenAI transformation diagnostic", result.Diagnostics)
				}
				transformations := result.Diagnostics[0].Details["transformations"]
				if !reflect.DeepEqual(transformations, []any{prefix, org}) {
					t.Errorf("transformations = %#v; want prefix and organization removals only", transformations)
				}
			})
		}

		for _, tc := range []struct {
			name   string
			report any
			want   []any
		}{
			{"future reason", []any{map[string]any{"type": "reasoning", "id": "rs_future", "action": "removed", "reason": "future_reason"}}, []any{map[string]any{"type": "reasoning", "id": "rs_future", "action": "removed", "reason": "future_reason"}}},
			{"missing", nil, nil},
			{"null", []any{nil}, nil},
			{"empty", []any{}, nil},
			{"turn boundaries", []any{boundary, boundary}, nil},
			{"malformed object", map[string]any{"malformed": true}, nil},
			{"unrecognized values", []any{nil, "rs_text", map[string]any{"type": "message", "id": "msg_1", "action": "removed", "reason": "prefix_mismatch"}}, nil},
			{"changed item", []any{map[string]any{"type": "reasoning", "id": "rs_changed", "action": "changed", "reason": "prefix_mismatch"}}, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				response := map[string]any{"id": "resp_filter", "status": "completed", "output": []any{}}
				if tc.report != nil {
					response["input_transformations"] = tc.report
				}
				result, _, _ := parityWave2Run(t, parityWave2OpenAIModel(), &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, &goai.StreamOptions{APIKey: "sk-test"}, map[string]any{"type": "response.completed", "response": response})
				if result.StopReason != goai.StopReasonStop {
					t.Errorf("stop reason = %q; want stop", result.StopReason)
				}
				if tc.want == nil {
					if len(result.Diagnostics) != 0 {
						t.Errorf("diagnostics = %#v; want absent", result.Diagnostics)
					}
					return
				}
				if len(result.Diagnostics) != 1 || !reflect.DeepEqual(result.Diagnostics[0].Details["transformations"], tc.want) {
					t.Errorf("diagnostics = %#v; want transformations %#v", result.Diagnostics, tc.want)
				}
			})
		}
	})

	t.Run("namespace late done and replay", func(t *testing.T) {
		model := parityWave2OpenAIModel()
		for _, custom := range []bool{false, true} {
			kind, id, name, valueField, value := "function_call", "fc_test", "lookup", "arguments", "{\"value\":\"hello\"}"
			tools := []goai.Tool{}
			if custom {
				kind, id, name, valueField, value = "custom_tool_call", "ctc_test", "query", "input", "hello"
				tools = []goai.Tool{{Name: name, ConstrainedSampling: &goai.ToolConstrainedSampling{Type: "grammar", Variants: map[string]string{"openai_lark": `start: "hello"`}}, Parameters: json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`)}}
				model.ResponsesCompat = &goai.OpenAIResponsesCompat{SupportsOpenAIGrammarTools: boolParityWave2(true)}
			}
			added := map[string]any{"type": kind, "id": id, "call_id": "call_test", "name": name, valueField: map[string]any{"function_call": "", "custom_tool_call": ""}[kind]}
			done := map[string]any{"type": kind, "id": id, "call_id": "call_test", "name": name, valueField: value, "namespace": "dynamic_tools"}
			result, _, _ := parityWave2Run(t, model, &goai.Context{Tools: tools, Messages: []goai.Message{goai.UserMessage("run")}}, &goai.StreamOptions{APIKey: "sk-test"},
				map[string]any{"type": "response.output_item.added", "output_index": 0, "item": added},
				map[string]any{"type": "response.output_item.done", "output_index": 0, "item": done},
				parityWave2Completed("resp_namespace"))
			if len(result.Content) != 1 || result.Content[0].Namespace != "dynamic_tools" || !result.Content[0].NamespacePresent {
				t.Errorf("%s namespace = %q present=%t", kind, result.Content[0].Namespace, result.Content[0].NamespacePresent)
			}
			encoded, err := json.Marshal(result)
			if err != nil || strings.Contains(string(encoded), `"errorMessage"`) {
				t.Errorf("successful result has an errorMessage property: %s (%v)", encoded, err)
			}
			_, replay, _ := parityWave2Run(t, model, &goai.Context{Tools: tools, Messages: []goai.Message{*result}}, &goai.StreamOptions{APIKey: "sk-test"}, parityWave2Completed("resp_replay"))
			var call map[string]any
			for _, raw := range parityWave2Input(replay) {
				item := parityWave2Map(raw)
				if item["type"] == kind {
					call = item
				}
			}
			if call == nil || call["namespace"] != "dynamic_tools" || call["id"] != id {
				t.Errorf("%s replay = %#v; want id %s and namespace dynamic_tools", kind, call, id)
			}
			for _, target := range []*goai.Model{
				{ID: "gpt-5.2", Provider: goai.ProviderOpenAI, Api: goai.ApiOpenAIResponses, BaseURL: "https://api.openai.com/v1"},
				{ID: "gpt-5.4", Provider: goai.Provider("azure"), Api: goai.ApiOpenAIResponses, BaseURL: "https://azure.example.com/v1"},
				parityWave2CodexModel(),
			} {
				_, unsupported, _ := parityWave2Run(t, target, &goai.Context{Tools: tools, Messages: []goai.Message{*result}}, &goai.StreamOptions{APIKey: parityWave2CodexToken(), Transport: goai.TransportSSE}, parityWave2Completed("resp_namespace_drop"))
				for _, raw := range parityWave2Input(unsupported) {
					item := parityWave2Map(raw)
					if item["type"] == kind {
						if _, present := item["namespace"]; present {
							t.Errorf("%s replay to %s/%s retained namespace: %#v", kind, target.Provider, target.ID, item)
						}
					}
				}
			}
		}
	})

	t.Run("final tool arguments remove partial state and reject malformed JSON", func(t *testing.T) {
		for _, tc := range []struct {
			name, final string
			want        map[string]any
			wantError   bool
		}{
			{"valid", `{"path":"README.md","content":"updated"}`, map[string]any{"path": "README.md", "content": "updated"}, false},
			{"malformed", `{"path":"README.md","content":"updated","mode":.5}`, map[string]any{}, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				frames := []any{
					map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "function_call", "id": "fc_test", "call_id": "call_test", "name": "edit", "arguments": ""}},
					map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": `{"path":"README.md"`},
					map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": `,"content":"updated"}`},
					map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "arguments": tc.final},
					map[string]any{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{"type": "function_call", "id": "fc_test", "call_id": "call_test", "name": "edit", "arguments": tc.final}},
					parityWave2Completed("resp_arguments"),
				}
				result, _, _ := parityWave2Run(t, parityWave2OpenAIModel(), &goai.Context{Messages: []goai.Message{goai.UserMessage("edit")}}, &goai.StreamOptions{APIKey: "sk-test"}, frames...)
				if len(result.Content) != 1 || !reflect.DeepEqual(result.Content[0].Arguments, tc.want) {
					t.Errorf("arguments = %#v; want %#v", result.Content, tc.want)
				}
				if tc.wantError && (!strings.Contains(result.Content[0].ArgumentsError, "Received arguments:\n"+tc.final)) || !tc.wantError && result.Content[0].ArgumentsError != "" {
					t.Errorf("argumentsError = %q for %s", result.Content[0].ArgumentsError, tc.final)
				}
				raw, err := json.Marshal(result.Content[0])
				if err != nil || strings.Contains(string(raw), "partialJson") {
					t.Errorf("persisted tool call retained partialJson: %s (%v)", raw, err)
				}
			})
		}
	})
}

func TestOpenAIResponsesParityWave2MidConversationEffort(t *testing.T) {
	yes := true
	model := parityWave2OpenAIModel()
	model.ID = "gpt-6-luna"
	model.ThinkingLevelMap = map[goai.ModelThinkingLevel]*string{goai.ModelThinkingLevel(goai.ThinkingOff): parityString("none"), goai.ModelThinkingLevel(goai.ThinkingLow): parityString("low"), goai.ModelThinkingLevel(goai.ThinkingMedium): parityString("medium"), goai.ModelThinkingLevel(goai.ThinkingHigh): parityString("high")}
	model.ResponsesCompat = &goai.OpenAIResponsesCompat{SupportsMidConvoEffort: &yes}
	user := goai.UserMessage("one")
	levelHigh, levelLow := goai.ThinkingLevel("high"), goai.ThinkingLevel("low")
	messageFrame := func(id string) []any {
		return []any{
			map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "message", "id": id, "role": "assistant", "content": []any{}}},
			map[string]any{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{"type": "message", "id": id, "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "answer"}}}},
			parityWave2Completed("resp_" + id),
		}
	}
	first, firstBody, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{user}}, &goai.StreamOptions{APIKey: "sk-test", Reasoning: &levelHigh}, messageFrame("msg_first")...)
	second, secondBody, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{user, *first, goai.UserMessage("two")}}, &goai.StreamOptions{APIKey: "sk-test", Reasoning: &levelHigh}, messageFrame("msg_second")...)
	third, thirdBody, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{user, *first, goai.UserMessage("two"), *second, goai.UserMessage("three")}}, &goai.StreamOptions{APIKey: "sk-test", Reasoning: &levelLow}, messageFrame("msg_third")...)
	firstInput, secondInput, thirdInput := parityWave2Input(firstBody), parityWave2Input(secondBody), parityWave2Input(thirdBody)
	if !reflect.DeepEqual(firstInput, []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "one"}}}, map[string]any{"type": "configuration_update", "reasoning": map[string]any{"effort": "high"}}}) {
		t.Errorf("first input = %#v; want user then high update", firstInput)
	}
	if !reflect.DeepEqual(secondInput[:len(firstInput)], firstInput) || !reflect.DeepEqual(thirdInput[:len(secondInput)], secondInput) {
		t.Errorf("retained prefixes changed: first=%#v second=%#v third=%#v", firstInput, secondInput, thirdInput)
	}
	if got := parityWave2Efforts(thirdBody); !reflect.DeepEqual(got, []string{"high", "high", "low"}) {
		t.Errorf("third effort updates = %#v; want high, high, low", got)
	}
	if last := thirdInput[len(thirdInput)-1]; !reflect.DeepEqual(last, map[string]any{"type": "configuration_update", "reasoning": map[string]any{"effort": "low"}}) {
		t.Errorf("terminal input item = %#v; want low update", last)
	}
	for i, message := range []*goai.Message{first, second, third} {
		want := []string{"high", "high", "low"}[i]
		if message.ProviderThinkingLevel != want {
			t.Errorf("reply %d provider level = %q; want %q", i+1, message.ProviderThinkingLevel, want)
		}
	}
	for _, body := range []map[string]any{firstBody, secondBody, thirdBody} {
		if !reflect.DeepEqual(body["reasoning"], map[string]any{"effort": "medium", "summary": "auto"}) {
			t.Errorf("request reasoning = %#v; want retained medium baseline", body["reasoning"])
		}
	}

	t.Run("tool loop uses next level", func(t *testing.T) {
		callFrames := []any{
			map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "lookup", "arguments": ""}},
			map[string]any{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "lookup", "arguments": "{}", "status": "completed"}},
			parityWave2Completed("resp_tool"),
		}
		toolCall, toolBody, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{user}}, &goai.StreamOptions{APIKey: "sk-test", Reasoning: &levelHigh}, callFrames...)
		afterTool, afterBody, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{user, *toolCall, {Role: goai.RoleToolResult, ToolCallID: "call_1|fc_1", ToolName: "lookup", Content: []goai.ContentBlock{{Type: "text", Text: "result"}}}}}, &goai.StreamOptions{APIKey: "sk-test", Reasoning: &levelLow}, messageFrame("msg_after_tool")...)
		inputs := parityWave2Input(afterBody)
		if len(inputs) < len(parityWave2Input(toolBody))+2 || !reflect.DeepEqual(inputs[:len(parityWave2Input(toolBody))], parityWave2Input(toolBody)) {
			t.Errorf("tool-loop prefix = %#v; tool request = %#v", inputs, parityWave2Input(toolBody))
		}
		if !reflect.DeepEqual(inputs[len(inputs)-2:], []any{inputs[len(inputs)-2], map[string]any{"type": "configuration_update", "reasoning": map[string]any{"effort": "low"}}}) || parityWave2Map(inputs[len(inputs)-2])["type"] != "function_call_output" {
			t.Errorf("tool-loop suffix = %#v; want output then low update", inputs)
		}
		if afterTool.ProviderThinkingLevel != "low" {
			t.Errorf("tool-loop reply level = %q; want low", afterTool.ProviderThinkingLevel)
		}
	})

	t.Run("gates replay", func(t *testing.T) {
		for _, tc := range []struct {
			name, key string
			supported bool
			level     *goai.ThinkingLevel
			effort    string
		}{
			{"sign-in token", "chatgpt-access-token", true, &levelLow, "low"},
			{"compat disabled", "sk-test", false, &levelLow, "low"},
			{"thinking off", "sk-test", true, nil, "none"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				copyModel := *model
				compat := *model.ResponsesCompat
				compat.SupportsMidConvoEffort = boolParityWave2(tc.supported)
				copyModel.ResponsesCompat = &compat
				base, _, _ := parityWave2Run(t, &copyModel, &goai.Context{Messages: []goai.Message{user}}, &goai.StreamOptions{APIKey: tc.key, Reasoning: &levelHigh}, messageFrame("msg_gate_first")...)
				result, body, _ := parityWave2Run(t, &copyModel, &goai.Context{Messages: []goai.Message{user, *base, goai.UserMessage("two")}}, &goai.StreamOptions{APIKey: tc.key, Reasoning: tc.level}, messageFrame("msg_gate_second")...)
				if bodyReasoning := parityWave2Map(body["reasoning"]); bodyReasoning["effort"] != tc.effort || len(parityWave2Efforts(body)) != 0 || result.ProviderThinkingLevel != "" {
					t.Errorf("gated replay: reasoning=%#v efforts=%#v marker=%q", bodyReasoning, parityWave2Efforts(body), result.ProviderThinkingLevel)
				}
			})
		}
	})

	t.Run("only selected model replies get updates", func(t *testing.T) {
		unstamped, _, _ := parityWave2Run(t, &goai.Model{ID: model.ID, Provider: model.Provider, Api: model.Api, BaseURL: model.BaseURL, Reasoning: true, ResponsesCompat: &goai.OpenAIResponsesCompat{}}, &goai.Context{Messages: []goai.Message{user}}, &goai.StreamOptions{APIKey: "sk-test", Reasoning: &levelHigh}, messageFrame("msg_unstamped")...)
		otherProvider, otherModel, recorded := *unstamped, *unstamped, *unstamped
		otherProvider.Provider, otherProvider.ProviderThinkingLevel = goai.ProviderOpenCode, "high"
		otherModel.Model, otherModel.ProviderThinkingLevel = "gpt-6-sol", "high"
		recorded.ProviderThinkingLevel = "high"
		_, body, _ := parityWave2Run(t, model, &goai.Context{Messages: []goai.Message{user, *unstamped, user, otherProvider, user, otherModel, user, recorded, user}}, &goai.StreamOptions{APIKey: "sk-test", Reasoning: &levelLow}, parityWave2Completed("resp_selected"))
		if got := parityWave2Efforts(body); !reflect.DeepEqual(got, []string{"high", "low"}) {
			t.Errorf("selected updates = %#v; want high, low", got)
		}
	})
}

func parityString(value string) *string { return &value }

func parityWave2Efforts(body map[string]any) []string {
	var efforts []string
	for _, raw := range parityWave2Input(body) {
		item := parityWave2Map(raw)
		if item["type"] == "configuration_update" {
			efforts = append(efforts, fmt.Sprint(parityWave2Map(item["reasoning"])["effort"]))
		}
	}
	return efforts
}

func TestOpenAIResponsesParityWave2CredentialE2E(t *testing.T) {
	if os.Getenv("PI_PARITY_WAVE2_LIVE") != "1" {
		t.Skip("live parity E2E requires PI_PARITY_WAVE2_LIVE=1")
	}
	openAIKey := os.Getenv("OPENAI_API_KEY")
	if openAIKey == "" {
		t.Fatal("PI_PARITY_WAVE2_LIVE=1 requires OPENAI_API_KEY")
	}
	model := parityWave2OpenAIModel()
	model.ID = "gpt-5.4"
	goai.RegisterBuiltinModels()
	if catalog := goai.GetModel(goai.ProviderOpenAI, model.ID); catalog != nil {
		model = catalog
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	var result *goai.Message
	for event := range goai.Stream(ctx, model, &goai.Context{SystemPrompt: "Reply exactly as requested.", Messages: []goai.Message{goai.UserMessage("Reply with exactly: openai cache affinity e2e success")}}, &goai.StreamOptions{APIKey: openAIKey, SessionID: "0195d6e4-4cf9-7f44-a2d8-f8f7f49ee9d3"}) {
		switch event := event.(type) {
		case *goai.ErrorEvent:
			t.Fatalf("live OpenAI Responses E2E: %v", event.Err)
		case *goai.DoneEvent:
			result = event.Message
		}
	}
	if result == nil || result.StopReason == goai.StopReasonError || result.ErrorMessage != "" || !strings.Contains(goai.ContentText(result.Content), "openai cache affinity e2e success") {
		t.Fatalf("live cache-affinity result = %#v", result)
	}
}

func TestOpenAIResponsesParityWave2OpenAIReasoningReplayCredentialE2E(t *testing.T) {
	if os.Getenv("PI_PARITY_WAVE2_LIVE") != "1" {
		t.Skip("live parity E2E requires PI_PARITY_WAVE2_LIVE=1")
	}
	goai.RegisterBuiltinModels()
	type target struct {
		name, key string
		model     *goai.Model
		transport goai.Transport
	}
	targets := []target{{name: "OpenAI", key: os.Getenv("OPENAI_API_KEY"), model: goai.GetModel(goai.ProviderOpenAI, "gpt-6.2-sol")}, {name: "Codex SSE", key: os.Getenv("PI_OPENAI_CODEX_TOKEN"), model: goai.GetModel(goai.ProviderOpenAICodex, "gpt-6.2-sol"), transport: goai.TransportSSE}, {name: "Codex WebSocket", key: os.Getenv("PI_OPENAI_CODEX_TOKEN"), model: goai.GetModel(goai.ProviderOpenAICodex, "gpt-6.2-sol"), transport: goai.TransportWebSocket}}
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			if target.key == "" {
				t.Skip("explicit live provider credential is unavailable")
			}
			if target.model == nil {
				t.Fatal("missing pinned target model")
			}
			request := func(input *goai.Context, level goai.ThinkingLevel) *goai.Message {
				return parityWave2Live(t, target.model, input, &goai.StreamOptions{APIKey: target.key, Transport: target.transport, SessionID: "pi-e2e-reasoning-replay", Reasoning: &level, MaxTokens: intPtrParityWave2(4000)})
			}
			input := &goai.Context{SystemPrompt: "You are a terse assistant.", Tools: []goai.Tool{{Name: "lookup", Description: "Look up a numeric value by key.", Parameters: json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}`)}}, Messages: []goai.Message{goai.UserMessage("First think about which prime factors 982451653 has, then call the lookup tool with key 'alpha'. Then reply with the looked-up value multiplied by 961748941, only the integer.")}}
			toolUse := request(input, goai.ThinkingMedium)
			if toolUse.StopReason != goai.StopReasonToolUse {
				t.Fatalf("initial stop reason = %q; want toolUse", toolUse.StopReason)
			}
			callIndex := -1
			for index, block := range toolUse.Content {
				if block.Type == "toolCall" {
					callIndex = index
					break
				}
			}
			if callIndex < 0 {
				t.Fatal("missing lookup tool call")
			}
			call := toolUse.Content[callIndex]
			toolResult := goai.Message{Role: goai.RoleToolResult, ToolCallID: call.ID, ToolName: call.Name, Content: []goai.ContentBlock{{Type: "text", Text: "7919"}}}
			input.Messages = append(input.Messages, *toolUse, toolResult)
			answer := request(input, goai.ThinkingMedium)
			if removals := parityWave2Transformations(answer); len(removals) != 0 {
				t.Fatalf("same-turn removals = %#v; want none", removals)
			}
			input.Messages = append(input.Messages, *answer, goai.UserMessage("Multiply that by 982451653. Only the integer."))
			higher := request(input, goai.ThinkingHigh)
			if removals := parityWave2Transformations(higher); len(removals) != 0 {
				t.Fatalf("thinking-level-change removals = %#v; want none", removals)
			}
			input.Messages = append(input.Messages, *higher, goai.Message{Role: goai.RoleSystem, Content: []goai.ContentBlock{{Type: "text", Text: "From now on, answer in German words."}}}, goai.UserMessage("Compute the digit sum of that number, then square it. Only the integer."))
			afterSystem := request(input, goai.ThinkingHigh)
			if removals := parityWave2Transformations(afterSystem); len(removals) != 0 {
				t.Fatalf("system-update removals = %#v; want none", removals)
			}
			toolResultIndex := -1
			for index := range input.Messages {
				if reflect.DeepEqual(input.Messages[index], toolResult) {
					toolResultIndex = index
					break
				}
			}
			if toolResultIndex < 0 {
				t.Fatal("tool result not found in history")
			}
			input.Messages[toolResultIndex].Content = []goai.ContentBlock{{Type: "text", Text: "7907"}}
			input.Messages = append(input.Messages, *afterSystem, goai.UserMessage("Say ok."))
			afterEdit := request(input, goai.ThinkingHigh)
			following := append(append(parityWave2ReasoningIDs(answer), parityWave2ReasoningIDs(higher)...), parityWave2ReasoningIDs(afterSystem)...)
			if len(following) == 0 {
				t.Fatal("expected replayed reasoning IDs before edited history")
			}
			want := make([]any, 0, len(following))
			for _, id := range following {
				want = append(want, map[string]any{"type": "reasoning", "id": id, "action": "removed", "reason": "prefix_mismatch"})
			}
			if got := parityWave2Transformations(afterEdit); !reflect.DeepEqual(got, want) {
				t.Errorf("after-edit removals = %#v; want %#v", got, want)
			}
		})
	}
}

func parityWave2Live(t *testing.T, model *goai.Model, input *goai.Context, opts *goai.StreamOptions) *goai.Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	var result *goai.Message
	for event := range goai.Stream(ctx, model, input, opts) {
		switch event := event.(type) {
		case *goai.ErrorEvent:
			t.Fatalf("live %s/%s request: %v", model.Provider, model.ID, event.Err)
		case *goai.DoneEvent:
			result = event.Message
		}
	}
	if result == nil || result.StopReason == goai.StopReasonError {
		t.Fatalf("live result = %#v", result)
	}
	if result.ErrorMessage != "" {
		t.Fatalf("live response error = %q", result.ErrorMessage)
	}
	return result
}

func intPtrParityWave2(value int) *int { return &value }

func parityWave2ReasoningIDs(message *goai.Message) []string {
	var ids []string
	for _, block := range message.Content {
		if block.Type != "thinking" || block.ThinkingSignature == "" {
			continue
		}
		var item struct {
			ID string `json:"id"`
		}
		if json.Unmarshal([]byte(block.ThinkingSignature), &item) == nil && item.ID != "" {
			ids = append(ids, item.ID)
		}
	}
	return ids
}

func parityWave2Transformations(message *goai.Message) []any {
	var values []any
	for _, diagnostic := range message.Diagnostics {
		if diagnostic.Type != "openai_input_transformations" {
			continue
		}
		if transformations, ok := diagnostic.Details["transformations"].([]any); ok {
			values = append(values, transformations...)
		}
	}
	return values
}

func TestOpenAIResponsesParityWave2HistoricalReplayCredentialE2E(t *testing.T) {
	if os.Getenv("PI_PARITY_WAVE2_LIVE") != "1" {
		t.Skip("live parity E2E requires PI_PARITY_WAVE2_LIVE=1")
	}
	openAIKey, anthropicKey := os.Getenv("OPENAI_API_KEY"), os.Getenv("ANTHROPIC_API_KEY")
	if openAIKey == "" || anthropicKey == "" {
		t.Fatal("PI_PARITY_WAVE2_LIVE=1 requires OPENAI_API_KEY and ANTHROPIC_API_KEY")
	}
	goai.RegisterBuiltinModels()
	tool := goai.Tool{Name: "double_number", Description: "Doubles a number and returns the result", Parameters: json.RawMessage(`{"type":"object","properties":{"value":{"type":"number","description":"A number to double"}},"required":["value"]}`)}
	high := goai.ThinkingLevel("high")
	complete := func(model *goai.Model, input *goai.Context, key string) *goai.Message {
		return parityWave2Live(t, model, input, &goai.StreamOptions{APIKey: key, Reasoning: &high})
	}

	t.Run("aborted reasoning-only history", func(t *testing.T) {
		model := goai.GetModel(goai.ProviderOpenAI, "gpt-5-mini")
		user := goai.UserMessage("Use the double_number tool to double 21.")
		assistant := complete(model, &goai.Context{SystemPrompt: "You are a helpful assistant. Use the tool.", Messages: []goai.Message{user}, Tools: []goai.Tool{tool}}, openAIKey)
		var thinking *goai.ContentBlock
		for index := range assistant.Content {
			if assistant.Content[index].Type == "thinking" && assistant.Content[index].ThinkingSignature != "" {
				thinking = &assistant.Content[index]
				break
			}
		}
		if thinking == nil {
			t.Fatal("missing OpenAI Responses thinking signature")
		}
		corrupted := *assistant
		corrupted.Content = []goai.ContentBlock{*thinking}
		corrupted.StopReason = goai.StopReasonAborted
		response := complete(model, &goai.Context{SystemPrompt: "You are a helpful assistant.", Messages: []goai.Message{user, corrupted, goai.UserMessage("Say hello to confirm you can continue.")}, Tools: []goai.Tool{tool}}, openAIKey)
		if response.StopReason == goai.StopReasonError || response.ErrorMessage != "" || len(response.Content) == 0 {
			t.Fatalf("aborted replay result = %#v", response)
		}
	})

	t.Run("same provider different model", func(t *testing.T) {
		modelA, modelB := goai.GetModel(goai.ProviderOpenAI, "gpt-5-mini"), goai.GetModel(goai.ProviderOpenAI, "gpt-5.5")
		user := goai.UserMessage("Use the double_number tool to double 21.")
		assistant := complete(modelA, &goai.Context{SystemPrompt: "You are a helpful assistant. Always use the tool when asked.", Messages: []goai.Message{user}, Tools: []goai.Tool{tool}}, openAIKey)
		var call *goai.ContentBlock
		for index := range assistant.Content {
			if assistant.Content[index].Type == "toolCall" {
				call = &assistant.Content[index]
				break
			}
		}
		if call == nil {
			t.Fatal("missing tool call from gpt-5-mini")
		}
		toolResult := goai.Message{Role: goai.RoleToolResult, ToolCallID: call.ID, ToolName: call.Name, Content: []goai.ContentBlock{{Type: "text", Text: "42"}}}
		response := complete(modelB, &goai.Context{SystemPrompt: "You are a helpful assistant. Answer concisely.", Messages: []goai.Message{user, *assistant, toolResult, goai.UserMessage("What was the result? Answer with just the number.")}, Tools: []goai.Tool{tool}}, openAIKey)
		if response.StopReason == goai.StopReasonError || response.ErrorMessage != "" || len(response.Content) == 0 || !strings.Contains(goai.ContentText(response.Content), "42") {
			t.Fatalf("same-provider handoff result = %#v", response)
		}
	})

	t.Run("cross provider to OpenAI", func(t *testing.T) {
		anthropicModel, openAIModel := goai.GetModel(goai.ProviderAnthropic, "claude-sonnet-4-5"), goai.GetModel(goai.ProviderOpenAI, "gpt-5.5")
		user := goai.UserMessage("Use the double_number tool to double 21.")
		assistant := parityWave2Live(t, anthropicModel, &goai.Context{SystemPrompt: "You are a helpful assistant. Always use the tool when asked.", Messages: []goai.Message{user}, Tools: []goai.Tool{tool}}, &goai.StreamOptions{APIKey: anthropicKey, Reasoning: &high})
		var call *goai.ContentBlock
		for index := range assistant.Content {
			if assistant.Content[index].Type == "toolCall" {
				call = &assistant.Content[index]
				break
			}
		}
		if call == nil {
			t.Fatal("missing Anthropic tool call")
		}
		toolResult := goai.Message{Role: goai.RoleToolResult, ToolCallID: call.ID, ToolName: call.Name, Content: []goai.ContentBlock{{Type: "text", Text: "42"}}}
		response := complete(openAIModel, &goai.Context{SystemPrompt: "You are a helpful assistant. Answer concisely.", Messages: []goai.Message{user, *assistant, toolResult, goai.UserMessage("What was the result? Answer with just the number.")}, Tools: []goai.Tool{tool}}, openAIKey)
		if response.StopReason == goai.StopReasonError || response.ErrorMessage != "" || len(response.Content) == 0 || !strings.Contains(goai.ContentText(response.Content), "42") {
			t.Fatalf("cross-provider handoff result = %#v", response)
		}
	})
}

func TestOpenAIResponsesParityWave2CodexCredentialE2E(t *testing.T) {
	if os.Getenv("PI_PARITY_WAVE2_LIVE") != "1" {
		t.Skip("live parity E2E requires PI_PARITY_WAVE2_LIVE=1")
	}
	token := os.Getenv("PI_OPENAI_CODEX_TOKEN")
	if token == "" {
		t.Fatal("PI_PARITY_WAVE2_LIVE=1 requires PI_OPENAI_CODEX_TOKEN")
	}
	goai.RegisterBuiltinModels()
	catalog := goai.GetModel(goai.ProviderOpenAICodex, "gpt-6.2-sol")
	if catalog == nil {
		t.Fatal("missing pinned Codex model")
	}
	for _, transport := range []goai.Transport{goai.TransportSSE, goai.TransportWebSocket} {
		t.Run(string(transport), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
			defer cancel()
			var result *goai.Message
			for event := range goai.Stream(ctx, catalog, &goai.Context{SystemPrompt: "You are a terse assistant.", Messages: []goai.Message{goai.UserMessage("Reply with exactly: codex reasoning replay e2e success")}}, &goai.StreamOptions{APIKey: token, Transport: transport, SessionID: "pi-e2e-reasoning-replay", Reasoning: func() *goai.ThinkingLevel { level := goai.ThinkingLevel("medium"); return &level }()}) {
				switch event := event.(type) {
				case *goai.ErrorEvent:
					t.Fatalf("live Codex %s E2E: %v", transport, event.Err)
				case *goai.DoneEvent:
					result = event.Message
				}
			}
			if result == nil || result.StopReason == goai.StopReasonError || result.ErrorMessage != "" || !strings.Contains(goai.ContentText(result.Content), "codex reasoning replay e2e success") {
				t.Fatalf("live Codex %s result = %#v", transport, result)
			}
		})
	}
}
