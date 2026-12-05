package goai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
	_ "github.com/rcarmo/go-ai/inference/provider/anthropic"
	_ "github.com/rcarmo/go-ai/inference/provider/openai"
	_ "github.com/rcarmo/go-ai/inference/provider/openairesponses"
)

func v170Tool(t *testing.T, schema string, arguments any) (goai.Tool, goai.ToolCall) {
	t.Helper()
	return goai.Tool{Name: "probe", Parameters: json.RawMessage(schema)}, goai.ToolCall{ID: "probe-1", Name: "probe", Arguments: arguments}
}

// The only v1.7.0 delta in validation-probes.test.ts changes TypeBox BigInt
// and Undefined inputs from rejection to their TypeBox-compatible conversions.
func TestSourceV170ValidationProbesNativeTypeCoercion(t *testing.T) {
	for _, tc := range []struct {
		name, schema string
		arguments    any
		check        func(any) bool
	}{
		{"integer BigInt", `{"type":"object","properties":{"n":{"type":"bigint"}},"required":["n"]}`, map[string]any{"n": 1}, func(value any) bool { return value.(*big.Int).Int64() == 1 }},
		{"string BigInt", `{"type":"object","properties":{"n":{"type":"bigint"}},"required":["n"]}`, map[string]any{"n": "12"}, func(value any) bool { return value.(*big.Int).Int64() == 12 }},
		{"Undefined from JSON null", `{"type":"object","properties":{"n":{"type":"undefined"}},"required":["n"]}`, map[string]any{"n": nil}, func(value any) bool { _, ok := value.(goai.SchemaUndefined); return ok }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, call := v170Tool(t, tc.schema, tc.arguments)
			out, err := goai.ValidateToolArguments(&tool, call)
			if err != nil {
				t.Fatal(err)
			}
			value, ok := out.(map[string]any)["n"]
			if !ok || !tc.check(value) {
				t.Fatalf("coerced output=%#v", out)
			}
		})
	}
}

func TestSourceV170ValidationMalformedArgumentsAndOwnedCopy(t *testing.T) {
	tool, call := v170Tool(t, `{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}`, map[string]any{"value": "x"})
	got, err := goai.ValidateToolArguments(&tool, call)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(got, call.Arguments) == false || got.(map[string]any)["value"] != "x" {
		t.Fatalf("unexpected copy: %#v", got)
	}
	got.(map[string]any)["value"] = "changed"
	if call.Arguments.(map[string]any)["value"] != "x" {
		t.Fatal("validated arguments share the caller's map")
	}
	call.ArgumentsError = "Unexpected token"
	if _, err := goai.ValidateToolArguments(&tool, call); err == nil || err.Error() != `invalid tool call arguments for tool "probe": Unexpected token` {
		t.Fatalf("malformed argument error=%v", err)
	}
}

func TestSourceV170XAIAndEdgeModelCatalogs(t *testing.T) {
	goai.RegisterBuiltinModels()
	xai := goai.ListModels(goai.ProviderXAI)
	ids := map[string]bool{}
	for _, model := range xai {
		ids[model.ID] = true
		if model.Api != goai.ApiOpenAIResponses {
			t.Fatalf("xAI %s api=%q", model.ID, model.Api)
		}
	}
	for _, removed := range []string{"grok-3", "grok-3-fast", "grok-4.20-0309-non-reasoning", "grok-4.20-0309-reasoning", "grok-build-0.1", "grok-code-fast-1"} {
		if ids[removed] {
			t.Fatalf("retired xAI model %s remains", removed)
		}
	}
	for _, id := range []string{"grok-4.5", "grok-4.6", "grok-4.7", "grok-4.3"} {
		if !ids[id] {
			t.Fatalf("missing xAI model %s", id)
		}
	}
	grok47 := requireModel(t, goai.ProviderXAI, "grok-4.7")
	if grok47.ContextWindow != 500000 || grok47.MaxTokens != 500000 || grok47.Cost.Input != 2 || grok47.Cost.Output != 6 || grok47.Cost.CacheRead != .5 || len(grok47.Cost.Tiers) != 1 || grok47.Cost.Tiers[0].InputTokensAbove != 200000 || grok47.Cost.Tiers[0].Input != 4 || grok47.Cost.Tiers[0].Output != 12 || grok47.Cost.Tiers[0].CacheRead != 1 {
		t.Fatalf("Grok 4.7 metadata=%#v", grok47)
	}
	wantLevels := []goai.ModelThinkingLevel{"low", "medium", "high", "xhigh"}
	for _, id := range []string{"grok-4.5", "grok-4.6", "grok-4.7"} {
		if got := goai.GetSupportedThinkingLevels(requireModel(t, goai.ProviderXAI, id)); !reflect.DeepEqual(got, wantLevels) {
			t.Fatalf("%s levels=%v", id, got)
		}
	}
	if got, want := goai.GetSupportedThinkingLevels(requireModel(t, goai.ProviderXAI, "grok-4.3")), []goai.ModelThinkingLevel{"off", "low", "medium", "high", "xhigh"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("grok-4.3 levels=%v", got)
	}
}

func TestSourceV170XiaomiReplacementCatalogAndThinkingToggle(t *testing.T) {
	goai.RegisterBuiltinModels()
	for _, provider := range []goai.Provider{goai.ProviderXiaomi, goai.ProviderXiaomiTokenPlanCN, goai.ProviderXiaomiTokenPlanAMS, goai.ProviderXiaomiTokenPlanSGP} {
		models := goai.ListModels(provider)
		ids := make(map[string]bool, len(models))
		for _, model := range models {
			ids[model.ID] = true
			if model.Reasoning {
				if got, want := goai.GetSupportedThinkingLevels(model), []goai.ModelThinkingLevel{"off", "high"}; !reflect.DeepEqual(got, want) {
					t.Fatalf("%s/%s levels=%v", provider, model.ID, got)
				}
			}
		}
		for _, retired := range []string{"mimo-v2-flash", "mimo-v2-omni", "mimo-v2-pro"} {
			if ids[retired] {
				t.Fatalf("%s retains %s", provider, retired)
			}
		}
		for _, replacement := range []string{"mimo-v2.6-flash", "mimo-v2.6-pro"} {
			if !ids[replacement] {
				t.Fatalf("%s missing %s", provider, replacement)
			}
		}
	}
}

func TestSourceV170XAIResponsesPublicWireAndUserAgent(t *testing.T) {
	goai.RegisterBuiltinModels()
	for _, tc := range []struct {
		name       string
		modelID    string
		reasoning  *goai.ThinkingLevel
		userAgent  string
		wantEffort any
	}{
		{"medium and default user agent", "grok-4.5", func() *goai.ThinkingLevel { v := goai.ThinkingMedium; return &v }(), "", "medium"},
		{"xhigh and caller user agent", "grok-4.7", func() *goai.ThinkingLevel { v := goai.ThinkingXHigh; return &v }(), "custom-xai-agent", "xhigh"},
		{"no effort override", "grok-4.5", nil, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var request *http.Request
			var body map[string]any
			transport := v170RoundTrip(func(req *http.Request) (*http.Response, error) {
				request = req.Clone(req.Context())
				raw, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, err
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_xai_test\",\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2,\"input_tokens_details\":{\"cached_tokens\":0}}}}\n\ndata: [DONE]\n\n")),
					Request:    req,
				}, nil
			})
			model := *requireModel(t, goai.ProviderXAI, tc.modelID)
			model.BaseURL = "https://captured.xai.invalid/v1"
			opts := &goai.StreamOptions{APIKey: "xai-test-token", SessionID: "pi-session-123", CacheRetention: goai.CacheRetentionLong, Reasoning: tc.reasoning, HTTPTransport: transport}
			if tc.userAgent != "" {
				opts.Headers = map[string]string{"User-Agent": tc.userAgent}
			}
			for range goai.Stream(t.Context(), &model, &goai.Context{SystemPrompt: "You are careful.", Messages: []goai.Message{goai.UserMessage("hello")}}, opts) {
			}
			if request == nil {
				t.Fatal("no Responses request")
			}
			if request.URL.String() != "https://captured.xai.invalid/v1/responses" || request.Header.Get("Authorization") != "Bearer xai-test-token" {
				t.Fatalf("request=%s %v", request.URL, request.Header)
			}
			wantUA := tc.userAgent
			if wantUA == "" {
				wantUA = goai.FormatUserAgent(nil)
			}
			if got := request.Header.Get("User-Agent"); got != wantUA {
				t.Fatalf("User-Agent=%q want %q", got, wantUA)
			}
			if request.Header.Get("session-id") != "pi-session-123" || request.Header.Get("session_id") != "" {
				t.Fatalf("session headers=%v", request.Header)
			}
			if body["model"] != tc.modelID || body["store"] != false || body["stream"] != true || body["prompt_cache_key"] != "pi-session-123" {
				t.Fatalf("body core=%#v", body)
			}
			if _, present := body["prompt_cache_retention"]; present {
				t.Fatalf("xAI prompt_cache_retention=%#v", body)
			}
			include, ok := body["include"].([]any)
			if !ok || len(include) != 1 || include[0] != "reasoning.encrypted_content" {
				t.Fatalf("include=%#v", body["include"])
			}
			reasoning, present := body["reasoning"].(map[string]any)
			if tc.wantEffort == nil && present {
				t.Fatalf("unexpected reasoning=%#v", body["reasoning"])
			}
			if tc.wantEffort != nil && (!present || reasoning["effort"] != tc.wantEffort) {
				t.Fatalf("reasoning=%#v", body["reasoning"])
			}
			input, _ := body["input"].([]any)
			if len(input) == 0 {
				t.Fatal("missing input")
			}
			developer, _ := input[0].(map[string]any)
			if developer["role"] != "developer" || developer["content"] != "You are careful." {
				t.Fatalf("developer=%#v input=%#v", developer, input)
			}
		})
	}
}

func TestSourceV170XAICompletionsPublicUserAgent(t *testing.T) {
	model := *requireModel(t, goai.ProviderXAI, "grok-4.5")
	model.Api = goai.ApiOpenAICompletions
	model.BaseURL = "https://captured.xai.invalid/v1"
	for _, custom := range []string{"", "custom-agent"} {
		var userAgent string
		transport := v170RoundTrip(func(req *http.Request) (*http.Response, error) {
			userAgent = req.Header.Get("User-Agent")
			body := "data: {\"id\":\"chatcmpl-xai\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":null,\"index\":0}]}\n\n" +
				"data: {\"id\":\"chatcmpl-xai\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\",\"index\":0}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"prompt_tokens_details\":{\"cached_tokens\":0},\"completion_tokens_details\":{\"reasoning_tokens\":0}}}\n\n" +
				"data: [DONE]\n\n"
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		})
		opts := &goai.StreamOptions{APIKey: "xai-test-token", HTTPTransport: transport}
		if custom != "" {
			opts.Headers = map[string]string{"User-Agent": custom}
		}
		for range goai.Stream(t.Context(), &model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, opts) {
		}
		want := custom
		if want == "" {
			want = goai.FormatUserAgent(nil)
		}
		if userAgent != want {
			t.Fatalf("custom=%q User-Agent=%q want %q", custom, userAgent, want)
		}
	}
}

func TestSourceV170XiaomiPublicThinkingPayload(t *testing.T) {
	goai.RegisterBuiltinModels()
	for _, provider := range []goai.Provider{goai.ProviderXiaomi, goai.ProviderXiaomiTokenPlanCN, goai.ProviderXiaomiTokenPlanAMS, goai.ProviderXiaomiTokenPlanSGP} {
		for _, modelID := range []string{"mimo-v2.6-flash", "mimo-v2.6-pro"} {
			model := requireModel(t, provider, modelID)
			for _, tc := range []struct {
				name      string
				reasoning *goai.ThinkingLevel
				want      string
			}{{"enabled", func() *goai.ThinkingLevel { v := goai.ThinkingHigh; return &v }(), "enabled"}, {"disabled", nil, "disabled"}} {
				var payload map[string]any
				var captureErr error
				stop := errors.New("payload captured")
				for range goai.Stream(t.Context(), model, &goai.Context{Messages: []goai.Message{goai.UserMessage("test")}}, &goai.StreamOptions{
					APIKey:    "test-xiaomi-key",
					Reasoning: tc.reasoning,
					OnPayload: func(value any, _ *goai.Model) (any, error) {
						raw, err := json.Marshal(value)
						if err == nil {
							err = json.Unmarshal(raw, &payload)
						}
						captureErr = err
						return nil, stop
					},
				}) {
				}
				if captureErr != nil {
					t.Fatal(captureErr)
				}
				thinking, _ := payload["thinking"].(map[string]any)
				if thinking["type"] != tc.want {
					t.Fatalf("%s/%s %s thinking=%#v", provider, modelID, tc.name, payload["thinking"])
				}
				if _, present := payload["reasoning_effort"]; present {
					t.Fatalf("%s/%s reasoning_effort=%#v", provider, modelID, payload["reasoning_effort"])
				}
			}
		}
	}
}

func TestSourceV170XiaomiEmptySignaturePublicReplayShape(t *testing.T) {
	allow := true
	model := &goai.Model{
		ID: "mimo-v2.6-pro", Name: "MiMo replay", Api: goai.ApiAnthropicMessages,
		Provider: goai.ProviderXiaomiTokenPlanAMS, BaseURL: "https://token-plan-ams.xiaomimimo.com/anthropic",
		Reasoning: true, Input: []string{"text"}, ContextWindow: 1048576, MaxTokens: 1024,
		AnthropicCompat: &goai.AnthropicMessagesCompat{AllowEmptySignature: &allow},
	}
	var payload map[string]any
	stop := errors.New("payload captured")
	conv := &goai.Context{Messages: []goai.Message{
		goai.UserMessage("first"),
		{Role: goai.RoleAssistant, Content: []goai.ContentBlock{{Type: "thinking", Thinking: "internal", ThinkingSignature: "", ThinkingSignaturePresent: true}, {Type: "text", Text: "first-ok"}}, Provider: goai.ProviderXiaomiTokenPlanAMS, Api: goai.ApiAnthropicMessages, Model: "mimo-v2.6-pro", StopReason: goai.StopReasonStop, Usage: &goai.Usage{}},
		goai.UserMessage("second"),
	}}
	for range goai.Stream(context.Background(), model, conv, &goai.StreamOptions{APIKey: "test", Reasoning: func() *goai.ThinkingLevel { v := goai.ThinkingHigh; return &v }(), OnPayload: func(value any, _ *goai.Model) (any, error) {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		return nil, stop
	}}) {
	}
	messages, _ := payload["messages"].([]any)
	var assistant map[string]any
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		if message["role"] == "assistant" {
			assistant = message
		}
	}
	content, _ := assistant["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("assistant content=%#v payload=%#v", content, payload)
	}
	thinking, _ := content[0].(map[string]any)
	text, _ := content[1].(map[string]any)
	if thinking["type"] != "thinking" || thinking["thinking"] != "internal" || thinking["signature"] != "" || text["type"] != "text" || text["text"] != "first-ok" {
		t.Fatalf("replay blocks=%#v", content)
	}
}

func TestSourceV170ZAICodingPlanModels(t *testing.T) {
	goai.RegisterBuiltinModels()
	model := retiredChatModelV170(t, goai.ProviderZAICodingCN, "glm-4.6v")
	if model.Api != goai.ApiOpenAICompletions || model.BaseURL != "https://open.bigmodel.cn/api/coding/paas/v4" || !model.Reasoning || !reflect.DeepEqual(model.Input, []string{"text", "image"}) || model.Cost.Input != .3 || model.Cost.Output != .9 || model.Cost.CacheRead != .05 || model.ContextWindow != 128000 || model.MaxTokens != 32768 || model.CompletionsCompat == nil || model.CompletionsCompat.MaxTokensField != "max_tokens" || model.CompletionsCompat.ThinkingFormat != "zai" || model.CompletionsCompat.ZaiToolStream == nil || !*model.CompletionsCompat.ZaiToolStream {
		t.Fatalf("glm-4.6v metadata=%#v", model)
	}
	for _, provider := range []goai.Provider{goai.ProviderZAI, goai.ProviderZAICodingCN} {
		glm53 := requireModel(t, provider, "glm-5.3")
		if glm53.Cost.Input != 1.4 || glm53.Cost.Output != 4.4 || glm53.Cost.CacheRead != .26 || glm53.Cost.CacheWrite != 0 {
			t.Fatalf("%s glm-5.3 cost=%#v", provider, glm53.Cost)
		}
	}
	if got := requireModel(t, goai.ProviderZAI, "glm-5.2").Cost; got.Input != 1.4 || got.Output != 4.4 || got.CacheRead != .26 || got.CacheWrite != 0 {
		t.Fatalf("glm-5.2 cost=%#v", got)
	}
	if got := requireModel(t, goai.ProviderZAI, "glm-5.3-highspeed").Cost; got.Input != 0 || got.Output != 0 || got.CacheRead != 0 || got.CacheWrite != 0 {
		t.Fatalf("global highspeed cost=%#v", got)
	}
	if removed := goai.GetModel(goai.ProviderZAICodingCN, "glm-5.3-highspeed"); removed != nil {
		t.Fatalf("retired CN highspeed row remains: %#v", removed)
	}
	if got := requireModel(t, goai.ProviderZAI, "glm-5.2-highspeed").Cost; got.Input != 0 || got.Output != 0 || got.CacheRead != 0 || got.CacheWrite != 0 {
		t.Fatalf("glm-5.2 highspeed cost=%#v", got)
	}
}

type v170RoundTrip func(*http.Request) (*http.Response, error)

func (f v170RoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
