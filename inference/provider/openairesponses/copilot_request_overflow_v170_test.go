package openairesponses

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

type copilotOverflowTransportV170 func(*http.Request) (*http.Response, error)

func (f copilotOverflowTransportV170) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSourceV170CopilotResponsesRequestSizeOverflow(t *testing.T) {
	for _, tc := range []struct {
		status   int
		nested   bool
		overflow bool
	}{
		{http.StatusRequestEntityTooLarge, true, true},
		{http.StatusRequestEntityTooLarge, false, true},
		{http.StatusBadRequest, true, false},
	} {
		t.Run(http.StatusText(tc.status)+"/nested="+map[bool]string{true: "true", false: "false"}[tc.nested], func(t *testing.T) {
			var calls atomic.Int32
			transport := copilotOverflowTransportV170(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				body := `{"message":"failed to parse request","code":""}`
				if tc.nested {
					body = `{"error":` + body + `}`
				}
				return &http.Response{StatusCode: tc.status, Status: http.StatusText(tc.status), Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			model := &goai.Model{ID: "copilot-test-model", Name: "Copilot test model", Provider: goai.ProviderGitHubCopilot, Api: goai.ApiOpenAIResponses, BaseURL: "https://copilot.invalid", Reasoning: true, Input: []string{"text", "image"}, ContextWindow: 1_000_000, MaxTokens: 128_000}
			ctx := &goai.Context{Messages: []goai.Message{goai.UserMessage("Continue")}}
			var result *goai.Message
			for event := range goai.Stream(context.Background(), model, ctx, &goai.StreamOptions{APIKey: "test-key", HTTPTransport: transport, RetryConfig: &goai.RetryConfig{MaxRetries: 0}}) {
				if terminal, ok := event.(*goai.ErrorEvent); ok {
					result = terminal.Error
				}
			}
			if calls.Load() != 1 || result == nil {
				t.Fatalf("calls=%d result=%+v", calls.Load(), result)
			}
			if result.Provider != model.Provider || result.StopReason != goai.StopReasonError || result.Usage == nil || result.Usage.TotalTokens != 0 {
				t.Fatalf("terminal metadata=%+v", result)
			}
			if !strings.Contains(result.ErrorMessage, http.StatusText(tc.status)) && !strings.Contains(result.ErrorMessage, map[int]string{400: "400", 413: "413"}[tc.status]) {
				t.Fatalf("error lacks status %d: %q", tc.status, result.ErrorMessage)
			}
			if !strings.Contains(result.ErrorMessage, "failed to parse request") {
				t.Fatalf("error lacks body: %q", result.ErrorMessage)
			}
			if got := goai.IsContextOverflow(result, model.ContextWindow); got != tc.overflow {
				t.Fatalf("IsContextOverflow=%v, want %v (%q)", got, tc.overflow, result.ErrorMessage)
			}
		})
	}
}
