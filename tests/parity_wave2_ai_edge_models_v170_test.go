package goai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	goai "github.com/rcarmo/go-ai"
	_ "github.com/rcarmo/go-ai/inference/provider/google"
	_ "github.com/rcarmo/go-ai/inference/provider/mistral"
	_ "github.com/rcarmo/go-ai/inference/provider/openai"
)

type parityBinding struct {
	input any
	init  any
	value any
	err   error
}

func (b *parityBinding) Fetch(input any, init any) (any, error) {
	b.input, b.init = input, init
	return b.value, b.err
}

func TestParityWave2CloudflareBindingPublicBoundaryV170(t *testing.T) {
	binding := &parityBinding{value: &parityBindingResponse{body: "data: {}\n\n"}}
	fetch, err := goai.CreateCloudflareAIBindingFetch(binding)
	if err != nil {
		t.Fatal(err)
	}
	url := "https://workers-binding.ai/ai-gateway/gateways/my-gateway/anthropic/v1/messages?beta=true"
	init := map[string]any{
		"method": "POST",
		"headers": map[string]string{
			"content-type":         "application/json",
			"cf-aig-authorization": "Bearer " + goai.CloudflareGatewayBindingAuthSentinel,
			"anthropic-version":    "2023-06-01",
		},
		"body": `{"model":"claude","messages":[{"role":"user","content":"hi"}]}`,
	}
	response, err := fetch(url, init)
	if err != nil || response != binding.value {
		t.Fatalf("binding response=%#v err=%v", response, err)
	}
	if binding.input != url || !reflect.DeepEqual(binding.init, init) {
		t.Fatalf("binding request changed: input=%#v init=%#v", binding.input, binding.init)
	}
	if got := binding.value.(*parityBindingResponse).body; got != "data: {}\n\n" {
		t.Fatal(got)
	}

	var requestHeaders http.Header
	transport := parityRoundTripper(func(req *http.Request) (*http.Response, error) {
		requestHeaders = req.Header.Clone()
		return paritySSE(http.StatusBadRequest, `{"error":{"type":"bad_request","message":"stubbed"}}`), nil
	})
	model := parityCompletionsModel("http://edge.example.invalid/v1")
	zero := 0
	message := parityComplete(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, &goai.StreamOptions{
		APIKey: "unused", MaxRetries: &zero, HTTPTransport: transport,
		Headers:         map[string]string{"cf-aig-authorization": "Bearer " + goai.CloudflareGatewayBindingAuthSentinel},
		SuppressHeaders: []string{"Authorization", "X-Api-Key"},
	})
	if message.StopReason != goai.StopReasonError {
		t.Fatal(message)
	}
	if requestHeaders.Get("authorization") != "" || requestHeaders.Get("x-api-key") != "" {
		t.Fatalf("placeholder auth reached production transport: %v", requestHeaders)
	}
	if requestHeaders.Get("cf-aig-authorization") != "Bearer "+goai.CloudflareGatewayBindingAuthSentinel {
		t.Fatalf("binding sentinel missing: %v", requestHeaders)
	}
}

type parityBindingResponse struct{ body string }

func TestParityWave2CloudflareWorkersAIClassifierPublicBoundaryV170(t *testing.T) {
	goai.RegisterBuiltinClassifierModels()
	models := goai.ListClassifierModels(goai.ClassifierProviderCloudflareWorkersAI)
	if len(models) == 0 {
		t.Fatal("Cloudflare classifier catalog is empty")
	}
	for _, id := range []string{"@cf/cloudflare/clef", "@cf/cloudflare/clef-flash", "@cf/cloudflare/clef-omni", "typesafe/jev", "typesafe/jev-1.14.0"} {
		model := goai.GetClassifierModel(goai.ClassifierProviderCloudflareWorkersAI, id)
		if model == nil || !slices.Contains(model.Input, "image") || model.Api != goai.ClassifierApiCloudflareWorkersAI {
			t.Fatalf("classifier %s = %#v", id, model)
		}
		if goai.GetModel(goai.ProviderCloudflareWorkersAI, id) != nil {
			t.Fatalf("classifier %s leaked into chat catalog", id)
		}
	}
	contextValue := parityClassifierContext()
	for _, tc := range []struct {
		id        string
		inputRate float64
	}{
		{"@cf/cloudflare/clef", 0.24},
		{"@cf/cloudflare/clef-flash", 0.038},
		{"@cf/cloudflare/clef-omni", 0.15},
	} {
		t.Run(tc.id+"/direct", func(t *testing.T) {
			var payload map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/client/v4/accounts/account-id/ai/run" || r.Header.Get("authorization") != "Bearer cf-key" {
					t.Errorf("request URL/header = %s %v", r.URL, r.Header)
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				_ = json.NewEncoder(w).Encode(parityCloudflareOutput())
			}))
			defer server.Close()
			model := goai.GetClassifierModel(goai.ClassifierProviderCloudflareWorkersAI, tc.id)
			model.BaseURL = server.URL + "/client/v4/accounts/{CLOUDFLARE_ACCOUNT_ID}/ai"
			result, err := goai.Classify(model, contextValue, &goai.ClassifierOptions{APIKey: "cf-key", Env: goai.ProviderEnv{"CLOUDFLARE_ACCOUNT_ID": "account-id"}})
			if err != nil || result.StopReason != goai.StopReasonStop {
				t.Fatalf("result=%#v err=%v", result, err)
			}
			if result.Answers["is_urgent"].Type != "bool" || result.Answers["is_urgent"].Probability != 0.9912 || result.Answers["department"].Choice != "technical" || result.Answers["department"].Confidence != 0.4538 {
				t.Fatalf("answers=%#v", result.Answers)
			}
			if result.Usage == nil || result.Usage.Input != 222 || result.Usage.Output != 0 || result.Usage.TotalTokens != 222 {
				t.Fatalf("usage=%#v", result.Usage)
			}
			wantCost := 222 * tc.inputRate / 1_000_000
			if delta := result.Usage.Cost.Input - wantCost; delta < -1e-12 || delta > 1e-12 {
				t.Fatalf("cost=%g want %g", result.Usage.Cost.Input, wantCost)
			}
			input := payload["input"].(map[string]any)
			questions := input["questions"].(map[string]any)
			if payload["model"] != tc.id || questions["is_urgent"].(map[string]any)["type"] != "noul" || questions["department"].(map[string]any)["type"] != "choice" {
				t.Fatalf("payload=%#v", payload)
			}
		})
	}

	for _, id := range []string{"typesafe/jev", "typesafe/jev-1.14.0"} {
		t.Run(id+"/nested-images", func(t *testing.T) {
			var payload map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&payload)
				_, _ = io.WriteString(w, `{"result":{"state":"Completed","result":`+parityJevOutput()+`},"success":true,"errors":[],"messages":[]}`)
			}))
			defer server.Close()
			model := goai.GetClassifierModel(goai.ClassifierProviderCloudflareWorkersAI, id)
			model.BaseURL = server.URL
			ctx := contextValue
			ctx.Images = []goai.ImageContent{{Type: "image", Data: "cG5n", MimeType: "image/png"}}
			result, err := goai.Classify(model, ctx, &goai.ClassifierOptions{APIKey: "cf-key"})
			if err != nil || result.StopReason != goai.StopReasonStop {
				t.Fatalf("result=%#v err=%v", result, err)
			}
			input := payload["input"].(map[string]any)
			state := input["state"].([]any)
			assets := input["assets"].(map[string]any)
			if payload["model"] != id || state[0] != "<image-1>" || !reflect.DeepEqual(assets["<image-1>"], map[string]any{"type": "image", "format": "png", "data_base64": "cG5n"}) {
				t.Fatalf("System One image payload=%#v", payload)
			}
		})
	}

	t.Run("clef-image-form-and-limit", func(t *testing.T) {
		var payload map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&payload)
			_ = json.NewEncoder(w).Encode(parityCloudflareOutput())
		}))
		defer server.Close()
		model := goai.GetClassifierModel(goai.ClassifierProviderCloudflareWorkersAI, "@cf/cloudflare/clef-flash")
		model.BaseURL = server.URL
		ctx := contextValue
		image := goai.ImageContent{Type: "image", Data: "d2VicA==", MimeType: "image/webp"}
		ctx.Images = []goai.ImageContent{{Type: "image", Data: "cG5n", MimeType: "image/png"}, image}
		result, err := goai.Classify(model, ctx, &goai.ClassifierOptions{APIKey: "cf-key"})
		if err != nil || result.StopReason != goai.StopReasonStop {
			t.Fatalf("result=%#v err=%v", result, err)
		}
		input := payload["input"].(map[string]any)
		if !reflect.DeepEqual(input["images"], []any{"data:image/png;base64,cG5n", "data:image/webp;base64,d2VicA=="}) || input["assets"] != nil {
			t.Fatalf("Clef image payload=%#v", input)
		}

		var requests atomic.Int32
		limited := goai.GetClassifierModel(goai.ClassifierProviderCloudflareWorkersAI, "@cf/cloudflare/clef-flash")
		limited.BaseURL = server.URL
		ctx.Images = []goai.ImageContent{image, image, image, image, image}
		before := requests.Load()
		failed, err := goai.Classify(limited, ctx, &goai.ClassifierOptions{APIKey: "cf-key", OnPayload: func(payload map[string]any, _ *goai.ClassifierModel) (map[string]any, error) {
			requests.Add(1)
			return payload, nil
		}})
		if err != nil || failed.StopReason != goai.StopReasonError || requests.Load() != before {
			t.Fatalf("five-image limit=%#v requests=%d err=%v", failed, requests.Load(), err)
		}
		if failed.ErrorMessage != "Cloudflare Workers AI accepts at most 4 images for @cf/cloudflare/clef-flash, got 5" {
			t.Fatalf("limit diagnostic=%q", failed.ErrorMessage)
		}
	})

	for _, tc := range []struct {
		name, body, diagnostic string
	}{
		{"incomplete", `{"result":{"state":"Queued","result":null},"success":true}`, "run did not complete (state: Queued)"},
		{"envelope", `{"success":false,"errors":[{"code":5007,"message":"No such model"}],"result":null}`, "Cloudflare Workers AI error: No such model"},
	} {
		t.Run(tc.name+"-error", func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.body) }))
			defer server.Close()
			model := goai.GetClassifierModel(goai.ClassifierProviderCloudflareWorkersAI, "typesafe/jev")
			model.BaseURL = server.URL
			result, err := goai.Classify(model, contextValue, &goai.ClassifierOptions{APIKey: "cf-key"})
			if err != nil || result.StopReason != goai.StopReasonError || !strings.Contains(result.ErrorMessage, tc.diagnostic) {
				t.Fatalf("result=%#v err=%v; want %q", result, err, tc.diagnostic)
			}
		})
	}
}

func TestParityWave2PublishedEdgeModelGenerationV170(t *testing.T) {
	goai.RegisterBuiltinModels()
	copilotSonnet := goai.GetModel(goai.ProviderGitHubCopilot, "claude-sonnet-5.5")
	copilotHaiku := goai.GetModel(goai.ProviderGitHubCopilot, "claude-haiku-5.5")
	bedrockSonnet := goai.GetModel(goai.ProviderAmazonBedrock, "us.anthropic.claude-sonnet-5-5")
	fable := goai.GetModel(goai.ProviderAnthropic, "claude-fable-5-2")
	for _, tc := range []struct {
		name  string
		model *goai.Model
		off   bool
	}{
		{"copilot-sonnet", copilotSonnet, false},
		{"copilot-haiku", copilotHaiku, true},
		{"bedrock-canonical", bedrockSonnet, false},
		{"authored-fable", fable, false},
	} {
		if tc.model == nil {
			t.Fatalf("%s is absent", tc.name)
		}
		if got := slices.Contains(goai.GetSupportedThinkingLevels(tc.model), goai.ModelThinkingLevel(goai.ThinkingOff)); got != tc.off {
			t.Errorf("%s off=%v levels=%v", tc.name, got, goai.GetSupportedThinkingLevels(tc.model))
		}
	}

	for _, tc := range []struct {
		id     string
		levels []goai.ModelThinkingLevel
	}{
		{"accounts/fireworks/models/deepseek-v4p1-flash", []goai.ModelThinkingLevel{"off", "low", "high", "max"}},
		{"accounts/fireworks/models/qwen3p8-max", []goai.ModelThinkingLevel{"off", "low", "medium", "xhigh"}},
		{"accounts/fireworks/models/qwen3p8-2p4t-a95b", []goai.ModelThinkingLevel{"off", "low", "medium", "xhigh"}},
	} {
		model := goai.GetModel(goai.ProviderFireworks, tc.id)
		if model == nil || model.AnthropicCompat == nil || model.AnthropicCompat.ForceAdaptiveThinking == nil || !*model.AnthropicCompat.ForceAdaptiveThinking {
			t.Fatalf("%s is not an adaptive Messages model: %#v", tc.id, model)
		}
		if got := goai.GetSupportedThinkingLevels(model); !slices.Equal(got, tc.levels) {
			t.Errorf("%s levels=%v want %v", tc.id, got, tc.levels)
		}
	}
	for _, id := range []string{"accounts/fireworks/models/glm-5p3", "accounts/fireworks/routers/glm-5p3-fast", "accounts/fireworks/models/kimi-k3", "accounts/fireworks/routers/kimi-k3-fast"} {
		if got := goai.GetSupportedThinkingLevels(goai.GetModel(goai.ProviderFireworks, id)); !slices.Equal(got, []goai.ModelThinkingLevel{"low", "high", "max"}) {
			t.Errorf("%s levels=%v", id, got)
		}
	}
}

func TestParityWave2ProxyScopedPublicBoundaryV170(t *testing.T) {
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("content-type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"proxied\"},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer proxy.Close()
	model := parityCompletionsModel("http://edge-models-proxy-target.invalid/v1")
	zero := 0

	message := parityComplete(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, &goai.StreamOptions{APIKey: "test", MaxRetries: &zero, Env: goai.ProviderEnv{"HTTP_PROXY": proxy.URL}})
	if message.StopReason != goai.StopReasonStop || hits.Load() != 1 || strings.Join(parityText(message), "") != "proxied" {
		t.Fatalf("scoped proxy result=%#v hits=%d", message, hits.Load())
	}

	hits.Store(0)
	message = parityComplete(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, &goai.StreamOptions{APIKey: "test", MaxRetries: &zero, Env: goai.ProviderEnv{"HTTP_PROXY": proxy.URL, "NO_PROXY": "edge-models-proxy-target.invalid"}})
	if message.StopReason != goai.StopReasonError || hits.Load() != 0 {
		t.Fatalf("NO_PROXY result=%#v proxy hits=%d", message, hits.Load())
	}

	for _, proxyURL := range []string{"socks5://proxy.example:1080", "pac+http://proxy.example/proxy.pac"} {
		hits.Store(0)
		message = parityComplete(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, &goai.StreamOptions{APIKey: "test", MaxRetries: &zero, Env: goai.ProviderEnv{"HTTP_PROXY": proxyURL}})
		if message.StopReason != goai.StopReasonError || !strings.Contains(message.ErrorMessage, "Unsupported proxy protocol") || hits.Load() != 0 {
			t.Fatalf("unsupported %s result=%#v proxy hits=%d", proxyURL, message, hits.Load())
		}
	}
}

func TestParityWave2MistralReasoningPublicPayloadsV170(t *testing.T) {
	none := edgeParityString("none")
	high := edgeParityString("high")
	for _, tc := range []struct {
		name, id, effort, prompt, cache string
		reasoning                       bool
		mapping                         map[goai.ModelThinkingLevel]*string
		level                           *goai.ThinkingLevel
		retention                       goai.CacheRetention
	}{
		{name: "magistral", id: "magistral-medium-latest", reasoning: true, level: parityThinking(goai.ThinkingMedium), prompt: "reasoning"},
		{name: "magistral-off", id: "magistral-medium-latest", reasoning: true},
		{name: "mapped-high", id: "mistral-medium-latest", reasoning: true, mapping: map[goai.ModelThinkingLevel]*string{"off": none, "low": nil, "high": high}, level: parityThinking(goai.ThinkingLow), effort: "high"},
		{name: "mapped-off", id: "mistral-medium-latest", reasoning: true, mapping: map[goai.ModelThinkingLevel]*string{"off": none, "high": high}, effort: "none"},
		{name: "glm-max", id: "zai-glm-5-2", reasoning: true, mapping: map[goai.ModelThinkingLevel]*string{"off": none, "max": edgeParityString("max")}, level: parityThinking(goai.ThinkingMax), effort: "max"},
		{name: "glm-medium-clamp", id: "zai-glm-5-3", reasoning: true, mapping: map[goai.ModelThinkingLevel]*string{"low": edgeParityString("low"), "high": high, "max": edgeParityString("max")}, level: parityThinking(goai.ThinkingMedium), effort: "high"},
		{name: "non-reasoning", id: "mistral-medium-2505", reasoning: false, level: parityThinking(goai.ThinkingMedium)},
		{name: "cache", id: "mistral-large-latest", cache: "session-123"},
		{name: "cache-disabled", id: "mistral-large-latest", retention: goai.CacheRetentionNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &goai.Model{ID: tc.id, Api: goai.ApiMistralConversations, Provider: goai.ProviderMistral, Reasoning: tc.reasoning, ThinkingLevelMap: tc.mapping}
			options := &goai.StreamOptions{APIKey: "fake-key", Reasoning: tc.level, CacheRetention: tc.retention}
			if tc.cache != "" || tc.name == "cache-disabled" {
				options.SessionID = "session-123"
			}
			captured := parityCapturePayload(t, model, options)
			if parityMapString(captured, "reasoning_effort") != tc.effort || parityMapString(captured, "prompt_mode") != tc.prompt || parityMapString(captured, "prompt_cache_key") != tc.cache {
				t.Fatalf("payload=%#v want effort=%q prompt=%q cache=%q", captured, tc.effort, tc.prompt, tc.cache)
			}
		})
	}
}

func TestParityWave2FireworksPublicEffortAndToolImagePayloadsV170(t *testing.T) {
	goai.RegisterBuiltinModels()
	for _, tc := range []struct {
		id    string
		level goai.ModelThinkingLevel
	}{
		{"accounts/fireworks/models/deepseek-v4p1-flash", "low"},
		{"accounts/fireworks/models/qwen3p8-max", "xhigh"},
		{"accounts/fireworks/models/qwen3p8-2p4t-a95b", "medium"},
	} {
		reasoning := goai.ThinkingLevel(tc.level)
		payload := parityCapturePayload(t, goai.GetModel(goai.ProviderFireworks, tc.id), &goai.StreamOptions{APIKey: "test-fireworks-key", Reasoning: &reasoning})
		thinking, _ := payload["thinking"].(map[string]any)
		output, _ := payload["output_config"].(map[string]any)
		if thinking["type"] != "adaptive" || output["effort"] != string(tc.level) {
			t.Fatalf("%s payload=%#v", tc.id, payload)
		}
	}

	model := parityCompletionsModel("https://openai.example.invalid/v1")
	model.Input = []string{"text", "image"}
	var wire map[string]any
	assistant := goai.Message{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, StopReason: goai.StopReasonToolUse, Content: []goai.ContentBlock{{Type: "toolCall", ID: "call-1", Name: "get_circle", Arguments: map[string]any{}}}, Usage: &goai.Usage{}}
	toolResult := goai.Message{Role: goai.RoleToolResult, ToolCallID: "call-1", ToolName: "get_circle", Content: []goai.ContentBlock{{Type: "text", Text: "diameter 100 pixels"}, {Type: "image", Data: "aW1n", MimeType: "image/png"}}}
	transport := parityRoundTripper(func(req *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(req.Body).Decode(&wire); err != nil {
			return nil, err
		}
		return paritySSE(http.StatusOK, ""), nil
	})
	message := parityComplete(t, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("describe"), assistant, toolResult}}, &goai.StreamOptions{APIKey: "test", HTTPTransport: transport})
	if message.StopReason != goai.StopReasonStop {
		t.Fatal(message)
	}
	encoded, _ := json.Marshal(wire["messages"])
	if !strings.Contains(string(encoded), `data:image/png;base64,aW1n`) || !strings.Contains(string(encoded), "diameter 100 pixels") {
		t.Fatalf("tool image wire=%s", encoded)
	}
}

func TestParityWave2GoogleThinkingOffPublicPayloadsV170(t *testing.T) {
	for _, tc := range []struct {
		name       string
		model      *goai.Model
		max        *int
		wantMode   any
		wantBudget any
	}{
		{
			name:       "gemini-2.5",
			model:      &goai.Model{ID: "gemini-2.5-flash", Provider: goai.ProviderGoogle, Api: goai.ApiGoogleGenerativeAI, Reasoning: true},
			wantBudget: float64(0),
		},
		{
			name:     "gemini-3-flash",
			model:    &goai.Model{ID: "gemini-3-flash-preview", Provider: goai.ProviderGoogle, Api: goai.ApiGoogleGenerativeAI, Reasoning: true, ThinkingLevelMap: map[goai.ModelThinkingLevel]*string{"off": nil, "minimal": edgeParityString("minimal")}},
			wantMode: "MINIMAL",
		},
		{
			name:     "gemini-3.1-pro",
			model:    &goai.Model{ID: "gemini-3.1-pro-preview", Provider: goai.ProviderGoogle, Api: goai.ApiGoogleGenerativeAI, Reasoning: true, ThinkingLevelMap: map[goai.ModelThinkingLevel]*string{"off": nil, "minimal": nil, "low": edgeParityString("low")}},
			max:      parityInt(512),
			wantMode: "LOW",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var captured map[string]any
			stop := errors.New("payload captured")
			for event := range goai.Stream(t.Context(), tc.model, &goai.Context{Messages: []goai.Message{goai.UserMessage("solve, then reply pong")}}, &goai.StreamOptions{
				APIKey: "test", MaxTokens: tc.max,
				OnPayload: func(payload any, _ *goai.Model) (any, error) {
					raw, err := json.Marshal(payload)
					if err != nil {
						return nil, err
					}
					if err = json.Unmarshal(raw, &captured); err != nil {
						return nil, err
					}
					return nil, stop
				},
			}) {
				if failure, ok := event.(*goai.ErrorEvent); !ok || !errors.Is(failure.Err, stop) {
					if failure, ok := event.(*goai.ErrorEvent); ok {
						t.Fatalf("hook failure=%v", failure.Err)
					}
					continue
				}
			}
			generation := captured["generationConfig"].(map[string]any)
			thinking := generation["thinkingConfig"].(map[string]any)
			if thinking["thinkingLevel"] != tc.wantMode || thinking["thinkingBudget"] != tc.wantBudget {
				t.Fatalf("thinking config=%#v want mode=%#v budget=%#v", thinking, tc.wantMode, tc.wantBudget)
			}
			if _, present := thinking["includeThoughts"]; present {
				t.Fatalf("disabled thinking emitted includeThoughts: %#v", thinking)
			}
			if tc.max != nil && generation["maxOutputTokens"] != float64(*tc.max) {
				t.Fatalf("max tokens=%#v", generation["maxOutputTokens"])
			}
		})
	}
}

func TestParityWave2EmptyAndAbortThroughOpenAIProductionPathV170(t *testing.T) {
	var requestIndex atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestIndex.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.Header().Set("content-type", "text/event-stream")
		if strings.Contains(r.URL.Path, "chat/completions") {
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
		}
	}))
	defer server.Close()
	model := parityCompletionsModel(server.URL + "/v1")
	zero := 0
	for _, tc := range []struct {
		name string
		ctx  *goai.Context
	}{
		{"empty-content", &goai.Context{Messages: []goai.Message{{Role: goai.RoleUser}}}},
		{"empty-string", &goai.Context{Messages: []goai.Message{{Role: goai.RoleUser, Content: []goai.ContentBlock{{Type: "text", Text: ""}}}}}},
		{"whitespace", &goai.Context{Messages: []goai.Message{goai.UserMessage("   \n\t  ")}}},
		{"empty-assistant", &goai.Context{Messages: []goai.Message{goai.UserMessage("hello"), {Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, StopReason: goai.StopReasonStop, Usage: &goai.Usage{}}, goai.UserMessage("respond")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := parityComplete(t, model, tc.ctx, &goai.StreamOptions{APIKey: "test", MaxRetries: &zero})
			if message == nil || message.Role != goai.RoleAssistant {
				t.Fatalf("message=%#v", message)
			}
			if message.StopReason != goai.StopReasonError && len(message.Content) == 0 {
				t.Fatal("successful response had no content")
			}
		})
	}
	if requestIndex.Load() != 4 {
		t.Fatalf("requests=%d want 4", requestIndex.Load())
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	message, err := goai.Complete(ctx, model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, &goai.StreamOptions{APIKey: "test", MaxRetries: &zero})
	if err == nil || message == nil || message.StopReason != goai.StopReasonAborted || len(message.Content) != 0 {
		t.Fatalf("immediate abort=%#v err=%v", message, err)
	}
}

func parityClassifierContext() goai.ClassifierContext {
	return goai.ClassifierContext{
		State: map[string]any{"message": "Help! My payouts have been failing for 3 days."},
		Questions: map[string]goai.ClassifierQuestion{
			"is_urgent":  {Type: "bool", Instructions: "Does this convey urgency?", Criteria: goai.ClassifierBoolCriteria{True: "Explicitly time-sensitive", False: "No urgency expressed"}},
			"department": {Type: "choice", Instructions: "Which team should handle this?", Criteria: map[string]string{"billing": "Payments", "technical": "Bugs"}},
		},
	}
}

func parityCloudflareOutput() map[string]any {
	return map[string]any{"result": map[string]any{
		"model": "clef", "answers": map[string]any{
			"is_urgent":  map[string]any{"type": "noul", "noul": 0.9912},
			"department": map[string]any{"type": "choice", "choice": "technical", "probabilities": map[string]any{"billing": 0.1632, "technical": 0.8368}, "confidence": 0.4538},
		}, "usage": map[string]any{"input_tokens": 222, "output_tokens": 0},
	}, "success": true, "errors": []any{}, "messages": []any{}}
}

func parityJevOutput() string {
	return `{"model":"jev-1.13.0","answers":{"is_urgent":{"type":"noul","noul":0.95},"department":{"type":"choice","choice":"billing","confidence":0.8,"probabilities":{"billing":0.87,"technical":0.13}}},"usage":{"input_tokens":426,"output_tokens":73}}`
}

func edgeParityString(value string) *string { return &value }

func parityInt(value int) *int { return &value }

func parityThinking(value goai.ThinkingLevel) *goai.ThinkingLevel { return &value }

func parityMapString(value map[string]any, key string) string {
	text, _ := value[key].(string)
	return text
}

func parityCapturePayload(t *testing.T, model *goai.Model, options *goai.StreamOptions) map[string]any {
	t.Helper()
	if options == nil {
		options = &goai.StreamOptions{}
	}
	stop := errors.New("payload captured")
	var captured map[string]any
	options.OnPayload = func(payload any, _ *goai.Model) (any, error) {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &captured); err != nil {
			return nil, err
		}
		return nil, stop
	}
	for event := range goai.Stream(t.Context(), model, &goai.Context{Messages: []goai.Message{goai.UserMessage("test")}}, options) {
		if failure, ok := event.(*goai.ErrorEvent); ok && !errors.Is(failure.Err, stop) {
			t.Fatalf("payload hook failed: %v", failure.Err)
		}
	}
	if captured == nil {
		t.Fatal("payload hook was not reached")
	}
	return captured
}

func parityCompletionsModel(baseURL string) *goai.Model {
	return &goai.Model{ID: "test-model", Name: "Test Model", Api: goai.ApiOpenAICompletions, Provider: goai.ProviderOpenAI, BaseURL: baseURL, Reasoning: false, Input: []string{"text"}, ContextWindow: 10000, MaxTokens: 1000}
}

func parityComplete(t *testing.T, model *goai.Model, ctx *goai.Context, opts *goai.StreamOptions) *goai.Message {
	t.Helper()
	if opts == nil {
		opts = &goai.StreamOptions{}
	}
	var result *goai.Message
	for event := range goai.Stream(t.Context(), model, ctx, opts) {
		switch event := event.(type) {
		case *goai.DoneEvent:
			result = event.Message
		case *goai.ErrorEvent:
			result = event.Error
			if result == nil {
				t.Fatalf("stream failed without terminal message: %v", event.Err)
			}
		}
	}
	if result == nil {
		t.Fatal("stream ended without terminal event")
	}
	return result
}

func parityText(message *goai.Message) []string {
	out := make([]string, 0, len(message.Content))
	for _, block := range message.Content {
		if block.Type == "text" {
			out = append(out, block.Text)
		}
	}
	return out
}

type parityRoundTripper func(*http.Request) (*http.Response, error)

func (f parityRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func paritySSE(status int, body string) *http.Response {
	reader := io.NopCloser(strings.NewReader(body))
	if status == http.StatusOK {
		reader = io.NopCloser(strings.NewReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"))
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: reader}
}
