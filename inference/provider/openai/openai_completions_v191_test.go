package openai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// pi v1.9.1 openai-completions-tool-choice.test.ts:1714–1760 changes the
// Copilot model to Gemini 4 Carbon; the reasoning usage fixture is unchanged.
func TestV191CompletionsCopilotCarbon(t *testing.T) {
	goai.RegisterBuiltinModels()
	model := promptCacheCatalogueV160(t, goai.ProviderGitHubCopilot, "gemini-4-carbon")
	conv := &goai.Context{Messages: []goai.Message{goai.UserMessage("Reply with exactly OK")}}
	got := observeCompletionsStreamV160(t, model, conv, 1752).message
	if got == nil || got.Usage == nil || got.Usage.Reasoning != 30 || got.Usage.Output != 40 {
		t.Fatalf("Gemini Carbon usage: %+v", got)
	}
	for _, level := range []goai.ThinkingLevel{goai.ThinkingLow, goai.ThinkingHigh} {
		captureCompletionsEffortV160(t, model, conv, level).field(t, "reasoning_effort", string(level))
	}
}

// Offline control for the model substitution in context-overflow.test.ts:576–585.
// This does not test the actual provider's new context limit or rejection text.
func TestV191CompletionsMistralOverflowFixture(t *testing.T) {
	goai.RegisterBuiltinModels()
	const id = "mistralai/mistral-large-2512"
	const phrase = "This model's maximum context length is 262144 tokens"
	model := promptCacheCatalogueV160(t, goai.ProviderOpenRouter, id)
	var requests int
	opts := &goai.StreamOptions{APIKey: "fixture", HTTPTransport: openaiTestRoundTripper(func(r *http.Request) (*http.Response, error) {
		requests++
		defer r.Body.Close()
		var req struct {
			Model string `json:"model"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != id {
			return nil, fmt.Errorf("expected the Mistral Large 2512 route, got %q", req.Model)
		}
		return &http.Response{StatusCode: 400, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"` + phrase + `"}}`))}, nil
	})}
	msg, err := goai.Complete(t.Context(), model, &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}, opts)
	if requests != 1 || err == nil || msg == nil || msg.StopReason != goai.StopReasonError || !strings.Contains(msg.ErrorMessage, phrase) || !goai.IsContextOverflow(msg, model.ContextWindow) {
		t.Fatalf("offline overflow: requests=%d msg=%+v err=%v", requests, msg, err)
	}
}
