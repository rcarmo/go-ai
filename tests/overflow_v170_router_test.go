package goai_test

import (
	"fmt"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func v170OverflowError(text, provider string) *goai.Message {
	return &goai.Message{Role: goai.RoleAssistant, Provider: goai.Provider(provider), StopReason: goai.StopReasonError, ErrorMessage: text, Usage: &goai.Usage{}}
}

// Source: pi v1.7.0 packages/ai/test/overflow.test.ts.
func TestSourceV170OverflowRequestAndProviderBoundaries(t *testing.T) {
	for _, text := range []string{
		`github-copilot API error (413): {"message":"failed to parse request","code":""}`,
		`custom-provider API error (413): Payload Too Large`,
		`413 {"error":{"message":"failed to parse request","code":""}}`,
		`413: {"code":"plugin_request_too_large","message":"request too large"}`,
		"413",
		"request_too_large",
		`400 {"error":{"type":"request_too_large","message":"Request exceeds the maximum size"}}`,
		"Anthropic error: REQUEST_TOO_LARGE",
	} {
		t.Run(text, func(t *testing.T) {
			if !goai.IsContextOverflow(v170OverflowError(text, "ollama"), 1_000_000) {
				t.Fatalf("request overflow was not detected: %q", text)
			}
			if !goai.IsContextOverflow(v170OverflowError(text, "ollama"), 0) {
				t.Fatalf("request overflow without a context window was not detected: %q", text)
			}
		})
	}

	for _, text := range []string{
		`400 {"code":"plugin_request_too_large","message":"plugin input rejected"}`,
		`400 invalid_request_error: my_plugin_request_too_large_flag was set`,
		"Unknown error code xrequest_too_large",
		"Unknown error code request_too_large2",
		"Unknown error code request_too_large_flag",
		`github-copilot API error (400): {"message":"failed to parse request","code":""}`,
		`custom-provider API error (429): Too many requests`,
		`github-copilot API error (400): {"message":"failed to parse request: invalid value 413"}`,
		`custom-provider API error (400): upstream mentioned OpenAI API error (413): invalid input`,
		`custom-provider API error (4130): invalid input`,
		"4130 failed to parse request",
	} {
		t.Run("reject_"+fmt.Sprint(len(text))+"_"+text, func(t *testing.T) {
			if goai.IsContextOverflow(v170OverflowError(text, "custom"), 200_000) {
				t.Fatalf("unrelated error was treated as overflow: %q", text)
			}
		})
	}

	message := v170OverflowError(`OpenAI API error (413): {"message":"failed to parse request"}`, "openai")
	for _, reason := range []goai.StopReason{goai.StopReasonAborted, goai.StopReasonStop} {
		message.StopReason = reason
		if goai.IsContextOverflow(message, 200_000) {
			t.Fatalf("HTTP status matched successful or aborted message: %q", reason)
		}
	}
}

func TestSourceV170OverflowProviderWordingAndLengthRecovery(t *testing.T) {
	cases := []struct {
		name, text, provider string
		window               int
		want                 bool
	}{
		{"ollama", "400 `prompt too long; exceeded max context length by 100918 tokens`", "ollama", 32768, true},
		{"zai", `400 {"code":"1261","message":"Prompt too long"}`, "zai", 1048576, true},
		{"zai-cn", `400 {"code":"1261","message":"Prompt exceeds max length"}`, "zai", 1048576, true},
		{"together", "400 The input (516368 tokens) is longer than the model's context length (262144 tokens).", "together", 262144, true},
		{"litellm-length", "Error: 503 litellm.ServiceUnavailableError: litellm.MidStreamFallbackError: litellm.APIConnectionError: APIConnectionError: OpenAIException - Requested token count exceeds the model's maximum context length of 131072 tokens.", "openai", 131072, true},
		{"litellm-precall", `400: {"message":"litellm.ContextWindowExceededError: Context Window exceeded for given call."}`, "openai", 262144, true},
		{"openai-compatible", "Error: 400 Input length (265330) exceeds model's maximum context length (262144).", "custom", 262144, true},
		{"openrouter", "Provider returned error: Input length 131393 exceeds the maximum allowed input length of 131040 tokens.", "openrouter", 131072, true},
		{"ds4", "400 Prompt has 256468 tokens, but the configured context size is 256000 tokens", "openai", 256000, true},
		{"ds4-commas", "Prompt has 5,958,968 tokens, but the configured context size is 256,000 tokens", "openai", 256000, true},
		{"generic", "500 `model runner crashed unexpectedly`", "ollama", 32768, false},
		{"cerebras-bodyless", "400 status code (no body)", "cerebras", 131072, true},
		{"opencode-bodyless", "400 status code (no body)", "opencode-go", 1000000, false},
		{"bedrock-throttling", "Throttling error: Too many tokens, please wait before trying again.", "amazon-bedrock", 200000, false},
		{"bedrock-unavailable", "Service unavailable: The service is temporarily unavailable.", "amazon-bedrock", 200000, false},
		{"rate-limit", "Rate limit exceeded, please retry after 30 seconds.", "custom", 200000, false},
		{"http-rate-limit", "Too many requests. Please slow down.", "custom", 200000, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := goai.IsContextOverflow(v170OverflowError(tc.text, tc.provider), tc.window); got != tc.want {
				t.Fatalf("IsContextOverflow(%q, %s) = %v, want %v", tc.text, tc.provider, got, tc.want)
			}
		})
	}

	length := func(input, read, write, output int) *goai.Message {
		return &goai.Message{StopReason: goai.StopReasonLength, Usage: &goai.Usage{Input: input, CacheRead: read, CacheWrite: write, Output: output, TotalTokens: input + read + write + output}}
	}
	if !goai.IsContextOverflow(length(58, 1_048_512, 0, 0), 1_048_576) {
		t.Fatal("Xiaomi filled-context length stop was not overflow")
	}
	if !goai.IsRecoverableLength(length(3, 253_584, 25_554, 16), 128_000) {
		t.Fatal("short length stop was not recoverable")
	}
	if goai.IsRecoverableLength(length(4062, 0, 0, 1024), 1024) {
		t.Fatal("fully consumed length stop was recoverable")
	}
	if !goai.IsRecoverableLength(length(100, 0, 0, 0), 128_000) {
		t.Fatal("zero-output length stop was not recoverable")
	}
	if goai.IsContextOverflow(length(1000, 0, 0, 4096), 200_000) {
		t.Fatal("normal length stop was treated as overflow")
	}
	if goai.IsContextOverflow(length(100, 0, 0, 0), 200_000) {
		t.Fatal("sparse zero-output length stop was treated as overflow")
	}
}
