package goai_test

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Source: pi v1.7.0 packages/ai/test/clamp-max-tokens.test.ts.
func TestSourceV170AIGenericClampMaxTokens(t *testing.T) {
	const window = 1_048_576
	contextWithInput := func(input int) *goai.Context {
		return &goai.Context{Messages: []goai.Message{
			goai.UserMessage("hi"),
			{
				Role: goai.RoleAssistant, Api: goai.ApiOpenAICompletions, Provider: goai.ProviderOpenAI,
				Model: "gpt-4o-mini", StopReason: goai.StopReasonStop, Timestamp: 2,
				Content: []goai.ContentBlock{{Type: "text", Text: "ok"}},
				Usage:   &goai.Usage{Input: input, TotalTokens: input},
			},
		}}
	}
	modelWith := func(maxTokens, contextWindow int) *goai.Model {
		return &goai.Model{ContextWindow: contextWindow, MaxTokens: maxTokens}
	}
	for _, tc := range []struct {
		name                       string
		maxTokens, input, contextW int
		want                       int
	}{
		{"proportional margin", 943_718, 220_815, window, window - 220_815 - 33_123},
		{"fixed small input margin", window, 10_000, window, window - 10_000 - 4_096},
		{"existing output limit fits", 64_000, 100_000, window, 64_000},
		{"minimum useful output", 943_718, 912_000, window, 32_768},
		{"remaining fixed room", 943_718, 1_030_000, window, window - 1_030_000 - 4_096},
		{"small window fixed margin", 32_768, 20_000, 32_768, 32_768 - 20_000 - 4_096},
		{"already over context", 943_718, 1_050_000, window, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := goai.ClampMaxTokensToContext(modelWith(tc.maxTokens, tc.contextW), contextWithInput(tc.input), tc.maxTokens)
			if got != tc.want {
				t.Fatalf("ClampMaxTokensToContext=%d, want %d", got, tc.want)
			}
			if tc.name == "proportional margin" && 229_747+got > window {
				t.Fatalf("OpenRouter overcount does not fit: %d", 229_747+got)
			}
		})
	}
}

// Source: pi v1.7.0 packages/ai/test/cache-retention.test.ts:239-253.
func TestSourceV170AIGenericCacheWarmMetadata(t *testing.T) {
	for _, id := range []string{
		"gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-luna",
		"gpt-6-sol", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol",
	} {
		t.Run(id, func(t *testing.T) {
			model := requireModel(t, goai.ProviderOpenAI, id)
			if model.PromptCache != nil {
				t.Fatalf("%s prompt cache = %+v, want omitted", id, model.PromptCache)
			}
		})
	}
}

// Source: pi v1.7.0 packages/ai/test/cache-retention.test.ts.
func TestSourceV170AIGenericCacheRetentionWire(t *testing.T) {
	const ephemeral = `{"type":"ephemeral"}`
	const hour = `{"type":"ephemeral","ttl":"1h"}`
	for _, tc := range []struct {
		name, env, want string
		retention       goai.CacheRetention
		proxy, optOut   bool
		lastUserBlock   bool
	}{
		{"default_env", "", ephemeral, "", false, false, false},
		{"long_env", "long", hour, "", false, false, false},
		{"long_env_proxy", "long", hour, "", true, false, false},
		{"proxy_long_unsupported", "", ephemeral, goai.CacheRetentionLong, true, true, false},
		{"none", "", "", goai.CacheRetentionNone, false, false, false},
		{"last_user_block", "", ephemeral, "", false, false, true},
		{"long_option", "", hour, goai.CacheRetentionLong, false, false, false},
	} {
		t.Run("anthropic/"+tc.name, func(t *testing.T) {
			model := *requireModel(t, goai.ProviderAnthropic, "claude-haiku-4-5")
			if tc.proxy {
				model.BaseURL = "https://my-proxy.example.com/v1"
			}
			if tc.optOut {
				no := false
				model.AnthropicCompat = &goai.AnthropicMessagesCompat{SupportsLongCacheRetention: &no}
			}
			opts := cacheRetentionOptionsV160(tc.env, tc.retention, "")
			checkCacheRetentionPayloadsV160(t, &model, cacheRetentionContextV160(), opts, func(t *testing.T, body map[string]json.RawMessage) {
				if tc.lastUserBlock {
					messages := cacheRetentionDecodeV160[[]map[string]json.RawMessage](t, body["messages"])
					blocks := cacheRetentionDecodeV160[[]map[string]json.RawMessage](t, messages[len(messages)-1]["content"])
					assertCacheRetentionFieldV160(t, blocks[len(blocks)-1], "cache_control", tc.want)
					return
				}
				system := cacheRetentionDecodeV160[[]map[string]json.RawMessage](t, body["system"])
				assertCacheRetentionFieldV160(t, system[0], "cache_control", tc.want)
			})
		})
	}

	for _, tc := range []struct {
		name, id, env, session string
		retention              goai.CacheRetention
		proxy, optOut          bool
		fields                 map[string]string
	}{
		{"default_env", "gpt-4o-mini", "", "", "", false, false, map[string]string{"prompt_cache_retention": ""}},
		{"long_env", "gpt-4o-mini", "long", "", "", false, false, map[string]string{"prompt_cache_retention": `"24h"`}},
		{"long_env_proxy", "gpt-4o-mini", "long", "", "", true, false, map[string]string{"prompt_cache_retention": `"24h"`}},
		{"long_unsupported", "gpt-4o-mini", "", "session-compat-false", goai.CacheRetentionLong, false, true, map[string]string{"prompt_cache_retention": ""}},
		{"none_explicit", "gpt-5.6-sol", "", "session-1", goai.CacheRetentionNone, false, false, map[string]string{"prompt_cache_key": "", "prompt_cache_retention": "", "prompt_cache_options": `{"mode":"explicit"}`}},
		{"none_unsupported", "gpt-4o-mini", "", "session-1", goai.CacheRetentionNone, false, false, map[string]string{"prompt_cache_key": "", "prompt_cache_options": ""}},
	} {
		t.Run("responses/"+tc.name, func(t *testing.T) {
			model := *requireModel(t, goai.ProviderOpenAI, tc.id)
			if tc.proxy {
				model.BaseURL = "https://my-proxy.example.com/v1"
			}
			if tc.optOut {
				no := false
				model.ResponsesCompat = &goai.OpenAIResponsesCompat{SupportsLongCacheRetention: &no}
			}
			opts := cacheRetentionOptionsV160(tc.env, tc.retention, tc.session)
			checkCacheRetentionPayloadsV160(t, &model, cacheRetentionContextV160(), opts, func(t *testing.T, body map[string]json.RawMessage) {
				for key, want := range tc.fields {
					assertCacheRetentionFieldV160(t, body, key, want)
				}
			})
		})
	}
	for _, tc := range []struct{ id, retention, options string }{
		{"gpt-4o-mini", `"24h"`, ""},
		{"gpt-6-astra", "", `{"ttl":"30m"}`},
		{"gpt-6-sol", "", `{"ttl":"30m"}`},
		{"gpt-6-luna", "", `{"ttl":"30m"}`},
	} {
		t.Run("responses/long/"+tc.id, func(t *testing.T) {
			body := cacheRetentionWireV160(t, requireModel(t, goai.ProviderOpenAI, tc.id), cacheRetentionContextV160(), cacheRetentionOptionsV160("", goai.CacheRetentionLong, "session-2"))
			assertCacheRetentionFieldV160(t, body, "prompt_cache_key", `"session-2"`)
			assertCacheRetentionFieldV160(t, body, "prompt_cache_retention", tc.retention)
			assertCacheRetentionFieldV160(t, body, "prompt_cache_options", tc.options)
		})
	}

	for _, tc := range []struct {
		name, session, key, retention string
		optOut                        bool
	}{
		{"proxy_default", "session-completions", `"session-completions"`, `"24h"`, false},
		{"proxy_long_unsupported", "session-completions-false", "", "", true},
	} {
		t.Run("completions/"+tc.name, func(t *testing.T) {
			model := &goai.Model{ID: "test-model", Name: "Test Model", Api: goai.ApiOpenAICompletions, Provider: "test-openai-completions", BaseURL: "https://my-proxy.example.com/v1", ContextWindow: 128000, MaxTokens: 4096, Input: []string{"text"}}
			if tc.optOut {
				no := false
				model.CompletionsCompat = &goai.OpenAICompletionsCompat{SupportsLongCacheRetention: &no}
			}
			opts := cacheRetentionOptionsV160("", goai.CacheRetentionLong, tc.session)
			opts.APIKey = "fake-key"
			body := cacheRetentionWireV160(t, model, cacheRetentionContextV160(), opts)
			assertCacheRetentionFieldV160(t, body, "prompt_cache_key", tc.key)
			assertCacheRetentionFieldV160(t, body, "prompt_cache_retention", tc.retention)
		})
	}
	for _, id := range []string{"deepseek-v4.1-flash", "deepseek-v4-pro", "minimax-m2.7"} {
		t.Run("completions/opencode/"+id, func(t *testing.T) {
			model := requireModel(t, goai.ProviderOpenCode, id)
			if model.CompletionsCompat == nil || model.CompletionsCompat.SupportsLongCacheRetention == nil || *model.CompletionsCompat.SupportsLongCacheRetention {
				t.Fatalf("supportsLongCacheRetention=%+v", model.CompletionsCompat)
			}
			opts := cacheRetentionOptionsV160("", goai.CacheRetentionLong, "session-opencode-long-cache-unsupported")
			opts.APIKey = "fake-key"
			body := cacheRetentionWireV160(t, model, cacheRetentionContextV160(), opts)
			assertCacheRetentionFieldV160(t, body, "prompt_cache_key", "")
			assertCacheRetentionFieldV160(t, body, "prompt_cache_retention", "")
		})
	}
	for _, id := range []string{"gpt-oss-120b", "qwen-3.8-27b"} {
		t.Run("completions/cerebras/"+id, func(t *testing.T) {
			model := requireModel(t, goai.ProviderCerebras, id)
			if model.CompletionsCompat != nil && model.CompletionsCompat.SupportsStrictMode != nil {
				t.Fatalf("supportsStrictMode=%v, want absent", *model.CompletionsCompat.SupportsStrictMode)
			}
			ctx := &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}, Tools: []goai.Tool{
				{Name: "t1", Parameters: json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}}}`), ConstrainedSampling: &goai.ToolConstrainedSampling{Type: "json_schema"}},
				{Name: "t2", Parameters: json.RawMessage(`{"type":"object","properties":{"y":{"type":"string"}}}`)},
			}}
			opts := cacheRetentionOptionsV160("", "", "test")
			opts.APIKey = "fake-key"
			body := cacheRetentionWireV160(t, model, ctx, opts)
			tools := cacheRetentionDecodeV160[[]map[string]json.RawMessage](t, body["tools"])
			if len(tools) != 2 {
				t.Fatalf("tools=%s", body["tools"])
			}
			for _, tool := range tools {
				function := cacheRetentionDecodeV160[map[string]json.RawMessage](t, tool["function"])
				assertCacheRetentionFieldV160(t, function, "strict", "")
			}
		})
	}
}

// Source: pi v1.7.0 packages/ai/test/compat-schema.test.ts.
func TestSourceV170AIGenericCompatSchemas(t *testing.T) {
	properties := func(t *testing.T, name string) map[string]any {
		t.Helper()
		raw, err := goai.ModelSchema(name)
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		return schema["properties"].(map[string]any)
	}
	provider := properties(t, "ProviderCompatSchema")
	if _, ok := provider["supportsStore"]; !ok {
		t.Fatal("provider schema lost supportsStore")
	}
	session := provider["sessionAffinityFormat"].(map[string]any)
	var values []any
	if raw, ok := session["enum"].([]any); ok {
		values = raw
	} else {
		for _, branch := range session["anyOf"].([]any) {
			if value, ok := branch.(map[string]any)["const"]; ok {
				values = append(values, value)
			}
		}
	}
	if !reflect.DeepEqual(values, []any{"openai", "openai-nosession", "openrouter"}) {
		t.Fatalf("sessionAffinityFormat values=%v", values)
	}
	defaults := func(props map[string]any) map[string]any {
		out := map[string]any{}
		for name, raw := range props {
			if value, ok := raw.(map[string]any)["default"]; ok {
				out[name] = value
			}
		}
		return out
	}
	completions := defaults(properties(t, "OpenAICompletionsCompatSchema"))
	if completions["thinkingFormat"] != nil || completions["supportsLongCacheRetention"] != nil {
		t.Fatalf("completions defaults=%v", completions)
	}
	responses := defaults(properties(t, "OpenAIResponsesCompatSchema"))
	if responses["supportsDeveloperRole"] != true {
		t.Fatalf("responses defaults=%v", responses)
	}
	anthropic := defaults(properties(t, "AnthropicMessagesCompatSchema"))
	if anthropic["sendSessionAffinityHeaders"] != nil || anthropic["supportsLongCacheRetention"] != true {
		t.Fatalf("anthropic defaults=%v", anthropic)
	}
	bedrock := defaults(properties(t, "BedrockCompatSchema"))
	if bedrock["supportsStrictMode"] != false {
		t.Fatalf("bedrock defaults=%v", bedrock)
	}
	for _, key := range []string{"supportsDeveloperRole", "sendSessionAffinityHeaders", "supportsLongCacheRetention", "supportsStrictMode"} {
		if defaults(provider)[key] != nil {
			t.Fatalf("provider superset has API-specific default %s", key)
		}
	}
}

// Source: pi v1.7.0 packages/ai/test/env-api-keys.test.ts.
func TestSourceV170AIGenericEnvAPIKeys(t *testing.T) {
	for _, key := range []string{
		"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "ZAI_CODING_CN_API_KEY",
		"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY",
	} {
		t.Setenv(key, "")
	}
	cases := []struct {
		name     string
		provider goai.Provider
		env      goai.ProviderEnv
		keys     []string
		key      string
	}{
		{"generic GitHub", goai.ProviderGitHubCopilot, goai.ProviderEnv{"GH_TOKEN": "gh-token", "GITHUB_TOKEN": "github-token"}, nil, ""},
		{"copilot token", goai.ProviderGitHubCopilot, goai.ProviderEnv{"COPILOT_GITHUB_TOKEN": "copilot-token", "GH_TOKEN": "gh-token", "GITHUB_TOKEN": "github-token"}, []string{"COPILOT_GITHUB_TOKEN"}, "copilot-token"},
		{"ZAI CN coding", goai.ProviderZAICodingCN, goai.ProviderEnv{"ZAI_CODING_CN_API_KEY": "zai-coding-cn-token"}, []string{"ZAI_CODING_CN_API_KEY"}, "zai-coding-cn-token"},
		{"Anthropic OAuth wins", goai.ProviderAnthropic, goai.ProviderEnv{"ANTHROPIC_AUTH_TOKEN": "auth-token", "ANTHROPIC_OAUTH_TOKEN": "oauth-token", "ANTHROPIC_API_KEY": "api-key"}, []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}, "oauth-token"},
		{"Anthropic auth is not key", goai.ProviderAnthropic, goai.ProviderEnv{"ANTHROPIC_AUTH_TOKEN": "auth-token"}, []string{"ANTHROPIC_AUTH_TOKEN"}, ""},
		{"Anthropic OAuth key", goai.ProviderAnthropic, goai.ProviderEnv{"ANTHROPIC_OAUTH_TOKEN": "oauth-token"}, []string{"ANTHROPIC_OAUTH_TOKEN"}, "oauth-token"},
		{"Anthropic API fallback", goai.ProviderAnthropic, goai.ProviderEnv{"ANTHROPIC_API_KEY": "api-key"}, []string{"ANTHROPIC_API_KEY"}, "api-key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := goai.FindEnvKeys(tc.provider, tc.env); !reflect.DeepEqual(got, tc.keys) {
				t.Fatalf("FindEnvKeys=%v, want %v", got, tc.keys)
			}
			if got := goai.GetEnvAPIKeyWithEnv(tc.provider, tc.env); got != tc.key {
				t.Fatalf("GetEnvAPIKeyWithEnv=%q, want %q", got, tc.key)
			}
		})
	}
}

// Source: pi v1.7.0 packages/ai/test/compat-env.test.ts. The native public
// registry is keyed by wire API; the custom provider ID verifies dispatch and
// explicit option key forwarding without a network boundary.
func TestSourceV170AIGenericCompatEnvironmentDispatch(t *testing.T) {
	const api goai.Api = "parity-wave1-custom-responses"
	var captured string
	goai.RegisterApi(&goai.ApiProvider{
		Api: api,
		Stream: func(_ context.Context, model *goai.Model, _ *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
			captured = opts.APIKey
			message := &goai.Message{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, StopReason: goai.StopReasonStop, Usage: &goai.Usage{}}
			out := make(chan goai.Event, 1)
			out <- &goai.DoneEvent{Reason: goai.StopReasonStop, Message: message}
			close(out)
			return out
		},
	})
	t.Cleanup(func() { goai.UnregisterApi(api) })
	model := &goai.Model{ID: "test-model", Api: api, Provider: "custom-openai"}
	message, err := goai.Complete(t.Context(), model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, &goai.StreamOptions{APIKey: "request-key"})
	if err != nil || message == nil {
		t.Fatalf("Complete=%+v, %v", message, err)
	}
	if captured != "request-key" {
		t.Fatalf("captured API key=%q, want request-key", captured)
	}
}

// Source: pi v1.7.0 packages/ai/test/context-overflow.test.ts. Live provider
// responses remain credential-bound; these public predicate controls use the
// exact pinned stop/error shapes and verify each portable detector assertion.
func TestSourceV170AIGenericContextOverflowShapes(t *testing.T) {
	for _, tc := range []struct {
		name, message, pattern string
		provider               goai.Provider
		stop                   goai.StopReason
		window, input, output  int
	}{
		{"Anthropic", "prompt is too long: 213462 tokens > 200000 maximum", `(?i)prompt is too long`, goai.ProviderAnthropic, goai.StopReasonError, 200000, 0, 0},
		{"Copilot Google", "input exceeds the limit of 1048576", `(?i)exceeds the limit of \d+`, goai.ProviderGitHubCopilot, goai.StopReasonError, 1048576, 0, 0},
		{"Copilot Anthropic", "input is too long", `(?i)exceeds the limit of \d+|input is too long`, goai.ProviderGitHubCopilot, goai.StopReasonError, 200000, 0, 0},
		{"OpenAI completions", "maximum context length exceeded", `(?i)maximum context length`, goai.ProviderOpenAI, goai.StopReasonError, 128000, 0, 0},
		{"OpenAI responses", "request exceeds the context window", `(?i)exceeds the context window`, goai.ProviderOpenAI, goai.StopReasonError, 128000, 0, 0},
		{"Azure", "maximum context", `(?i)context|maximum`, goai.ProviderAzureOpenAI, goai.StopReasonError, 128000, 0, 0},
		{"Google", "input token count 1049000 exceeds the maximum 1048576", `(?i)input token count.*exceeds the maximum`, goai.ProviderGoogle, goai.StopReasonError, 1048576, 0, 0},
		{"OpenAI Codex", "maximum context length exceeded", "", "openai-codex", goai.StopReasonError, 128000, 0, 0},
		{"Bedrock", "Input is too long for requested model", "", goai.ProviderAmazonBedrock, goai.StopReasonError, 200000, 0, 0},
		{"xAI", "maximum prompt length is 131072", `(?i)maximum prompt length is \d+`, goai.ProviderXAI, goai.StopReasonError, 131072, 0, 0},
		{"Groq", "reduce the length of the messages", `(?i)reduce the length of the messages`, goai.ProviderGroq, goai.StopReasonError, 131072, 0, 0},
		{"Cerebras", "HTTP 413: (no body)", `(?i)4(00|13|29).*\(no body\)`, goai.ProviderCerebras, goai.StopReasonError, 131072, 0, 0},
		{"Hugging Face", "input exceeds model context length", "", goai.ProviderHuggingFace, goai.StopReasonError, 131072, 0, 0},
		{"Together", "input is too long", "", goai.ProviderTogether, goai.StopReasonError, 131072, 0, 0},
		{"ZAI explicit", "model_context_window_exceeded", `(?i)model_context_window_exceeded`, goai.ProviderZAI, goai.StopReasonError, 131072, 0, 0},
		{"ZAI usage", "", "", goai.ProviderZAI, goai.StopReasonStop, 131072, 140000, 1},
		{"Mistral", "too large for model with 128000 maximum context length", `(?i)too large for model with \d+ maximum context length`, goai.ProviderMistral, goai.StopReasonError, 128000, 0, 0},
		{"MiniMax", "maximum context length exceeded", "", goai.ProviderMiniMax, goai.StopReasonError, 128000, 0, 0},
		{"Xiaomi", "", "", goai.ProviderXiaomi, goai.StopReasonLength, 1048576, 1048576, 0},
		{"Qwen", "input length exceeds limit", `(?i)input length`, goai.ProviderQwenTokenPlan, goai.StopReasonError, 262144, 0, 0},
		{"Kimi", "input is too long", "", goai.ProviderKimiCoding, goai.StopReasonError, 262144, 0, 0},
		{"AI Gateway", "input exceeds context length", "", goai.ProviderVercelAIGateway, goai.StopReasonError, 262144, 0, 0},
		{"OpenRouter", "maximum context length is 131072 tokens", `(?i)maximum context length is \d+ tokens`, goai.ProviderOpenRouter, goai.StopReasonError, 131072, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := &goai.Message{Role: goai.RoleAssistant, Provider: tc.provider, StopReason: tc.stop, ErrorMessage: tc.message, Usage: &goai.Usage{Input: tc.input, Output: tc.output}}
			if msg.StopReason != tc.stop {
				t.Fatalf("stop=%q, want %q", msg.StopReason, tc.stop)
			}
			if tc.pattern != "" && !regexp.MustCompile(tc.pattern).MatchString(msg.ErrorMessage) {
				t.Fatalf("error=%q does not match %s", msg.ErrorMessage, tc.pattern)
			}
			if !goai.IsContextOverflow(msg, tc.window) {
				t.Fatalf("shape was not detected as overflow: %+v", msg)
			}
		})
	}
}
