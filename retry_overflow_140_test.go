package goai

import "testing"

// Cases from upstream 1.4.0 test/retry.test.ts (#10920, #10996, #11057)
// plus empty-boundary coverage for the RE2 translation of lookarounds.
func TestRetry140Classification(t *testing.T) {
	for _, text := range []string{
		"request to https://oauth2.googleapis.com/token failed, reason:",
		"request to https://oauth2.googleapis.com/token failed, reason: connect ECONNREFUSED 127.0.0.1:9",
		"unknown: Unable to forward upstream stream", "upstream_error: Upstream request failed",
		"upstream_stream_read_error: Upstream response stream was interrupted", "Upstream HTTP/2 stream failed",
		"The service is temporarily unavailable. Please retry later.",
		"stream ended before a terminal response event", "stream disconnected before completion",
		"subscription_sharing_usage_unavailable: Usage cannot be checked.",
		"subscription_sharing_user_unavailable: User cannot be loaded.",
		"429", "500 error", "520 status code (no body)", "524 status code (no body)",
		"(503)", "_502_", "é504é",
	} {
		t.Run(text, func(t *testing.T) {
			if !IsRetryableAssistantError(&Message{StopReason: StopReasonError, ErrorMessage: text}) {
				t.Fatal("expected transient error")
			}
		})
	}
	for _, text := range []string{
		`401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_011CU503xyz"}`,
		"400 image exceeds 5 MB maximum: 5316784 bytes > 5242880 bytes",
		"x429", "429x", "1500", "5030", "",
		"429 quota exceeded", "429 billing error",
		`OpenAI API error (429): {"code":"subscription_sharing_usage_limit_exceeded"}`,
		`OpenAI API error (429): {"code":"subscription_sharing_workplace_individual_usage_limit_exceeded"}`,
	} {
		t.Run(text, func(t *testing.T) {
			if IsRetryableAssistantError(&Message{StopReason: StopReasonError, ErrorMessage: text}) {
				t.Fatal("expected non-retryable error")
			}
		})
	}
	if IsRetryableAssistantError(nil) || IsRetryableAssistantError(&Message{StopReason: StopReasonAborted, ErrorMessage: "503"}) {
		t.Fatal("only assistant error outcomes can retry")
	}
}

func TestOverflow140RequestSizeAndStatusBoundaries(t *testing.T) {
	for _, text := range []string{
		`github-copilot API error (413): {"message":"failed to parse request","code":""}`,
		"413 request rejected", "413: request rejected", "413",
		"Prompt too long", "Range of input length should be [1, 1000]",
		"413 status code (no body)",
	} {
		if !IsContextOverflow(&Message{StopReason: StopReasonError, ErrorMessage: text}, 0) {
			t.Errorf("expected overflow: %s", text)
		}
	}
	// Pinned packages/ai/src/utils/overflow.ts treats opaque 400 as overflow
	// only for Cerebras; explicit 413 remains provider-independent.
	const bodyless400 = "400 status code (no body)"
	if !IsContextOverflow(&Message{Provider: ProviderCerebras, StopReason: StopReasonError, ErrorMessage: bodyless400}, 0) {
		t.Error("Cerebras bodyless 400 was not recognised")
	}
	for _, text := range []string{bodyless400, "429 status code (no body)", "error mentions 413 in response body", "4130 rejected", "rate limit: too many tokens"} {
		if IsContextOverflow(&Message{StopReason: StopReasonError, ErrorMessage: text}, 0) {
			t.Errorf("unexpected overflow: %s", text)
		}
	}
}

// pi v1.8.0 retry.test.ts: gateway SSE failures, Bedrock throttling and
// malformed Gemini responses are transient; other Gemini errors are not.
func TestRetryProviderMessageClassification(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"upstream_error: upstream SSE stream failed", true},
		{"Provider stopped with: MALFORMED_RESPONSE", true},
		{"Throttling error: Too many tokens, please wait before trying again.", true},
		{"Throttling error: Too many requests, please wait before trying again.", true},
		{"Validation error: unexpected Throttling error: prefix", false},
		{"Provider stopped with: MALFORMED_FUNCTION_CALL", false},
		{"Provider stopped with: SAFETY", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			if got := IsRetryableAssistantError(&Message{StopReason: StopReasonError, ErrorMessage: tc.message}); got != tc.want {
				t.Fatalf("retryable = %v, want %v", got, tc.want)
			}
		})
	}
}

// pi v1.8.0 overflow.test.ts #12625: HTTP 400 can report a body cap even
// when the provider's error prefix also looks retryable.
func TestOverflowOpenCodeGoDecodedBodyLimit(t *testing.T) {
	message := &Message{Provider: Provider("opencode-go"), StopReason: StopReasonError,
		ErrorMessage: `400: {"param":null,"type":"invalid_request_error","code":"invalid_request_error","message":"Upstream request failed: [invalid_request_error] decoded body exceeds 50331648 bytes (request_id: gw-ede9672ddf8c-33635dd)"}`}
	if !IsContextOverflow(message, 1_000_000) {
		t.Fatal("OpenCode Go decoded body cap was not classified as overflow")
	}
}
