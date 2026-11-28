package goai_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
)

// Pinned unchanged packages/ai/test/retry.test.ts cases at
// fb0fe823539f6d04850f6e34748c01f01f212e1f through public retry paths.
func TestV170RetryUnchangedOriginalClassification(t *testing.T) {
	const codex = "Codex error: Responses websocket connection limit reached (60 minutes). Create a new websocket connection to continue."
	const openAI = "An error occurred while processing your request. You can retry your request, or contact us through our help center at help.openai.com if the error persists. Please include the request ID req_******** in your message."
	const bedrock = `{"message":"The system encountered an unexpected error during processing. Try your request again."}`
	const nvidia = "ResourceExhausted: Worker local total request limit reached (288/48)"
	cases := []struct {
		text string
		want bool
	}{
		{codex, true}, {"Codex error: websocket_connection_limit_reached", true}, {"connection limit reached", false},
		{openAI, true}, {bedrock, true}, {nvidia, true},
		{"The socket connection was closed unexpectedly. For more information, pass `verbose: true` in the second argument to fetch()", true},
		{"Error: exceeded request buffer limit while retrying upstream", true},
		{"The pending stream has been canceled (caused by: getaddrinfo ENOTFOUND bedrock-runtime.us-east-1.amazonaws.com)", true},
		{"connect ENOTFOUND api.example.com", true}, {"EAI_AGAIN api.example.com", true}, {"getaddrinfo failed for api.example.com", true},
		{"read ECONNRESET", true}, {"connect ETIMEDOUT 140.82.113.3:443", true}, {"write EPIPE", true}, {"connect ECONNREFUSED 127.0.0.1:443", true}, {"ECONNABORTED", true}, {"Connection reset by peer", true},
		{"Invalid value EXECONNRESET", false}, {"Unknown field ETIMEDOUTX", false}, {"Invalid key ERR_EPIPE_ID", false},
		{"The pending stream has been canceled", true}, {"The pending stream has been canceled (caused by: socket closed)", true},
		{"The service is temporarily unavailable. Please retry later.", true}, {"Service unavailable: The service is temporarily unavailable.", true},
		{"request to https://oauth2.googleapis.com/token failed, reason:", true}, {"request to https://oauth2.googleapis.com/token failed, reason: connect ECONNREFUSED 127.0.0.1:9", true},
		{"unknown: Unable to forward upstream stream", true}, {"upstream_error: Upstream request failed", true}, {"upstream_stream_read_error: Upstream response stream was interrupted", true}, {"Upstream HTTP/2 stream failed", true},
		{"Claude Code's stream from Anthropic was cut short after the reply had begun", true},
		{"The provider is temporarily unavailable. Retry shortly.", true}, {"The upstream provider is temporarily unavailable. Try again shortly.", true}, {"The provider ended the response before it was complete.", true}, {"The connection to the provider was reset. Retry shortly.", true}, {"The provider reported a failure while generating the response.", true},
		{"Provider unavailable for this model", false}, {"The provider is unavailable in your region", false},
		{`{"type":"error","error":{"type":"api_error","message":"Connection closed."}}`, true},
		{"Your request rate increased too quickly", true}, {"Request rate increased too quickly. To ensure system stability, please adjust your client logic to scale requests more smoothly over time.", true},
		{"OpenAI Responses stream ended before a terminal response event", true},
		{"The system is currently experiencing high demand and cannot process your request. Your request exceeds the maximum usage size allowed during peak load. For improved capacity reliability, consider switching to Provisioned Throughput.", true},
		{"429 quota exceeded", false}, {`OpenAI API error (429): {"code":"subscription_sharing_usage_limit_exceeded","message":"Usage limit reached."}`, false}, {`OpenAI API error (429): {"code":"subscription_sharing_workplace_individual_usage_limit_exceeded","message":"Usage limit reached."}`, false},
		{"subscription_sharing_usage_unavailable: Usage cannot be checked.", true}, {"subscription_sharing_user_unavailable: User cannot be loaded.", true},
		{"overloaded_error", true}, {"520 status code (no body)", true}, {"524 status code (no body)", true}, {"525 <!DOCTYPE html><title>SSL handshake failed</title>", true},
		{`401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_011CU503xyz"}`, false},
		{"400 image exceeds 5 MB maximum: 5316784 bytes > 5242880 bytes", false},
		{"Unable to process request. Repeat the request later.", true}, {"waited 73.4s in queue, reaching this model's admission ceiling of 60s; retry after the hinted delay", true},
		{`{"type":"error","error":{"details":null,"type":"api_error","message":"Unable to complete this request right now. Please try again."},"request_id":"req_011CgfE1bTgPTDsor4TsApFv"}`, true},
		{"Provider finish_reason: error", true}, {"Provider returned an empty response", true}, {"Upstream error from Relace: The model stopped before completing the response.", true},
		{"The operation was aborted", false}, {`{"type":"error","error":{"type":"invalid_request_error","message":"messages: at least one message is required"}}`, false}, {"Provider finish_reason: content_filter", false}, {`{"type":"error","error":{"type":"api_error","message":"Monthly quota exceeded"}}`, false},
	}
	for _, tc := range cases {
		message := &goai.Message{Role: goai.RoleAssistant, StopReason: goai.StopReasonError, ErrorMessage: tc.text}
		if got := goai.IsRetryableAssistantError(message); got != tc.want {
			t.Errorf("retry(%q)=%v, want %v", tc.text, got, tc.want)
		}
	}
	if goai.IsRetryableAssistantError(&goai.Message{Role: goai.RoleAssistant, StopReason: goai.StopReasonStop, ErrorMessage: "overloaded_error"}) {
		t.Fatal("non-error message retried")
	}
}

func TestV170RetryUnchangedOriginalCalls(t *testing.T) {
	ok := func(text string) *goai.Message {
		return &goai.Message{Role: goai.RoleAssistant, Content: []goai.ContentBlock{{Type: "text", Text: text}}, StopReason: goai.StopReasonStop, Usage: &goai.Usage{}}
	}
	failure := func(text string) *goai.Message {
		return &goai.Message{Role: goai.RoleAssistant, StopReason: goai.StopReasonError, ErrorMessage: text, Usage: &goai.Usage{}}
	}
	for _, attempt := range []int{0, 5, 6} {
		cap := 5000
		_ = attempt
		policy := &goai.AssistantRetryPolicy{Enabled: true, MaxRetries: 5, BaseDelayMs: 2000, MaxAgentDelayMs: &cap}
		if attempt == 0 {
			continue
		}
		calls := 0
		goai.RetryAssistantCall(t.Context(), func() *goai.Message { calls++; return ok("unused") }, policy, nil)
		if calls != 1 {
			t.Fatal(calls)
		}
	}

	calls := 0
	var delays []time.Duration
	var events []string
	callbacks := &goai.AssistantRetryCallbacks{
		OnRetryScheduled: func(attempt, max int, delay time.Duration, message string) {
			calls++
			delays = append(delays, delay)
			events = append(events, "retry")
		},
		OnRetryAttemptStart: func() { events = append(events, "start") },
		OnRetryFinished: func(success bool, attempt int, message string) {
			if !success || attempt != 2 || message != "" {
				t.Fatalf("finish %v %d %q", success, attempt, message)
			}
			events = append(events, "finish")
		},
	}
	produce := 0
	result := goai.RetryAssistantCall(t.Context(), func() *goai.Message {
		produce++
		events = append(events, "produce")
		if produce < 3 {
			return failure("terminated")
		}
		return ok("recovered")
	}, &goai.AssistantRetryPolicy{Enabled: true, MaxRetries: 3}, callbacks)
	if result.Content[0].Text != "recovered" || produce != 3 || calls != 2 || !reflect.DeepEqual(events, []string{"produce", "retry", "start", "produce", "retry", "start", "produce", "finish"}) || !reflect.DeepEqual(delays, []time.Duration{0, 0}) {
		t.Fatalf("retry flow result=%#v produce=%d calls=%d events=%v delays=%v", result, produce, calls, events, delays)
	}

	calls, schedules, finishes := 0, 0, 0
	result = goai.RetryAssistantCall(t.Context(), func() *goai.Message { calls++; return failure("insufficient_quota") }, &goai.AssistantRetryPolicy{Enabled: true, MaxRetries: 3}, &goai.AssistantRetryCallbacks{OnRetryScheduled: func(int, int, time.Duration, string) { schedules++ }, OnRetryFinished: func(bool, int, string) { finishes++ }})
	if result.StopReason != goai.StopReasonError || calls != 1 || schedules != 0 || finishes != 0 {
		t.Fatalf("nonretryable calls=%d schedules=%d finishes=%d result=%#v", calls, schedules, finishes, result)
	}

	ctx, cancel := context.WithCancel(t.Context())
	calls, finishes = 0, 0
	run := goai.RetryAssistantCall(ctx, func() *goai.Message { calls++; cancel(); return failure("terminated") }, &goai.AssistantRetryPolicy{Enabled: true, MaxRetries: 5, BaseDelayMs: 10000}, &goai.AssistantRetryCallbacks{OnRetryFinished: func(success bool, attempt int, message string) {
		if success || attempt != 1 || message != "terminated" {
			t.Fatalf("aborted finish %v %d %q", success, attempt, message)
		}
		finishes++
	}})
	if run.StopReason != goai.StopReasonAborted || run.ErrorMessage != "" || calls != 1 || finishes != 1 {
		t.Fatalf("aborted=%#v calls=%d finishes=%d", run, calls, finishes)
	}
}
