package bedrock

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

type bedrockTransportProbe struct{ calls atomic.Int32 }

func (p *bedrockTransportProbe) RoundTrip(*http.Request) (*http.Response, error) {
	p.calls.Add(1)
	return nil, errors.New("unexpected custom Bedrock request")
}

// pi v1.9.1 packages/ai/test/fetch-option.test.ts:205–216.
func TestV191BedrockRejectsCustomTransport(t *testing.T) {
	configureEmptyBedrockAmbient(t)
	var fallback atomic.Int32
	server := newBedrockRequestSink(t, func(*http.Request) { fallback.Add(1) })
	model := &goai.Model{ID: "test-model", Api: goai.ApiBedrockConverseStream, Provider: goai.ProviderAmazonBedrock, BaseURL: server.URL}
	conv := &goai.Context{Messages: []goai.Message{goai.UserMessage("hello")}}
	transport := &bedrockTransportProbe{}
	opts := &goai.StreamOptions{Region: "us-east-1", Env: goai.ProviderEnv{"AWS_BEDROCK_SKIP_AUTH": "1"}, HTTPTransport: transport}
	var terminal *goai.ErrorEvent
	for event := range goai.Stream(t.Context(), model, conv, opts) {
		if e, ok := event.(*goai.ErrorEvent); ok {
			terminal = e
		}
	}
	const want = "Custom fetch is not supported by the Amazon Bedrock adapter"
	if terminal == nil || terminal.Reason != goai.StopReasonError || terminal.Err == nil || terminal.Err.Error() != want {
		t.Errorf("terminal event = %+v; want error %q", terminal, want)
	} else if m := terminal.Error; m == nil || m.StopReason != goai.StopReasonError || m.ErrorMessage != want || m.Model != model.ID {
		t.Errorf("assistant error = %+v; want the adapter diagnostic and model identity", m)
	}
	if custom, sdk := transport.calls.Load(), fallback.Load(); custom != 0 || sdk != 0 {
		t.Errorf("custom calls=%d, SDK calls=%d; want zero of both", custom, sdk)
	}

	// Without the override the same model still reaches the SDK request handler.
	defaultOpts := *opts
	defaultOpts.HTTPTransport = nil
	if _, err := goai.Complete(t.Context(), model, conv, &defaultOpts); err == nil {
		t.Fatal("expected the SDK request to surface the fixture's HTTP error")
	}
	if calls := fallback.Load(); calls != 1 {
		t.Errorf("SDK calls after ordinary request = %d; want 1", calls)
	}
}
