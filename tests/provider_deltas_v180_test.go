package goai_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/images"
	_ "github.com/rcarmo/go-ai/images/openrouter"
	_ "github.com/rcarmo/go-ai/inference/provider/openai"
)

func v180ProviderRows(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile("testdata/provider-v180-records.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows map[string]json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

// Source: packages/ai/test/classifier-models.test.ts, Baseten and OpenCode Go.
// Published v1.8.0 rows must be reachable through the built-in typed registry.
func TestV180ProviderClassifierSystemOne(t *testing.T) {
	goai.RegisterBuiltinModels()
	goai.RegisterBuiltinClassifierModels()
	rows := v180ProviderRows(t)
	for _, tc := range []struct{ provider, id, url, keyEnv string }{
		{"baseten", "decision-models/baseten-elephant-9b-latest", "https://inference.baseten.co/v1/systemone", "BASETEN_API_KEY"},
		{"opencode-go", "jev-1.14", "https://opencode.ai/inference/go/systemone/v1/systemone", "OPENCODE_API_KEY"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			var row goai.ClassifierModel
			if err := json.Unmarshal(rows[tc.provider], &row); err != nil {
				t.Fatal(err)
			}
			model := goai.GetClassifierModel(goai.ClassifierProvider(tc.provider), tc.id)
			if model == nil || model.Api != goai.ClassifierApiTypeSafeSystemOne || goai.GetModel(goai.Provider(tc.provider), tc.id) != nil || !reflect.DeepEqual(model, &row) {
				t.Fatalf("operation separation: %#v", model)
			}
			state := map[string]any{"text": "yes"}
			ctx := goai.ClassifierContext{State: state, Questions: map[string]goai.ClassifierQuestion{"approved": {
				Type: "bool", Instructions: "Does this express approval?", Criteria: goai.ClassifierBoolCriteria{True: "approval", False: "no approval"},
			}}}
			for _, key := range []struct{ explicit, want string }{{"secret", "secret"}, {"", "environment"}} {
				calls := 0
				client := &http.Client{Transport: roundTripFuncV170(func(req *http.Request) (*http.Response, error) {
					calls++
					var body map[string]any
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Errorf("decode request: %v", err)
					}
					if req.Method != http.MethodPost || req.URL.String() != tc.url || req.Header.Get("Authorization") != "Bearer "+key.want || body["model"] != tc.id || !reflect.DeepEqual(body["state"], state) {
						t.Errorf("request: %s %s authorization=%q body=%#v", req.Method, req.URL, req.Header.Get("Authorization"), body)
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"model":"` + tc.id + `","answers":{"approved":{"type":"noul","noul":0.8}}}`)), Request: req}, nil
				})}
				opts := &goai.ClassifierOptions{APIKey: key.explicit, Env: goai.ProviderEnv{tc.keyEnv: "environment"}, HTTPClient: client}
				result, err := goai.Classify(model, ctx, opts)
				if opts.APIKey != key.explicit {
					t.Fatal("resolved credential mutated caller options")
				}
				if err != nil || result == nil || result.StopReason != goai.StopReasonStop || result.Answers["approved"].Type != "bool" || result.Answers["approved"].Probability != .8 || calls != 1 {
					t.Fatalf("result=%#v err=%v requests=%d", result, err, calls)
				}
			}
			custom := *model
			custom.BaseURL = "https://unrelated.example/v1"
			result, err := goai.Classify(&custom, ctx, &goai.ClassifierOptions{Env: goai.ProviderEnv{tc.keyEnv: "environment"}, HTTPClient: &http.Client{Transport: roundTripFuncV170(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("implicit provider auth reached a custom endpoint: %s", req.URL)
				return nil, nil
			})}})
			if err != nil || result == nil || result.StopReason != goai.StopReasonError || result.ErrorMessage != "no API key for provider: "+tc.provider {
				t.Fatalf("custom host: result=%+v err=%v", result, err)
			}
		})
	}
}

// Source: packages/ai/test/openai-completions-tool-choice.test.ts, strict DeepSeek and non-strict Groq.
func TestV180ProviderToolChoiceFromReleasedCompat(t *testing.T) {
	goai.RegisterBuiltinModels()
	rows := v180ProviderRows(t)
	for _, tc := range []struct {
		provider string
		strict   bool
		required []any
	}{
		{"deepseek", true, []any{"required", "optional"}},
		{"groq", false, []any{"required"}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			var row struct {
				goai.Model
				Compat *goai.OpenAICompletionsCompat `json:"compat"`
			}
			if err := json.Unmarshal(rows[tc.provider], &row); err != nil {
				t.Fatal(err)
			}
			model := goai.GetModel(goai.Provider(tc.provider), row.ID)
			if model == nil || model.Api != goai.ApiOpenAICompletions || model.Provider != goai.Provider(tc.provider) || row.Compat == nil || row.Compat.SupportsStrictMode == nil || *row.Compat.SupportsStrictMode != tc.strict || !reflect.DeepEqual(model.CompletionsCompat, row.Compat) {
				t.Fatalf("published model=%+v compat=%+v", model, row.Compat)
			}
			var payload map[string]any
			calls := 0
			client := &http.Client{Transport: roundTripFuncV170(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodPost || req.URL.String() != model.BaseURL+"/chat/completions" {
					t.Errorf("request: %s %s", req.Method, req.URL)
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Errorf("decode request: %v", err)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"id\":\"gen-test\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")), Request: req}, nil
			})}
			ctx := &goai.Context{Messages: []goai.Message{goai.UserMessage("Call ping")}, Tools: []goai.Tool{{
				Name: "ping", Description: "Ping tool",
				Parameters:          json.RawMessage(`{"type":"object","properties":{"required":{"type":"string"},"optional":{"type":"string"}},"required":["required"]}`),
				ConstrainedSampling: &goai.ToolConstrainedSampling{Type: "json_schema", Strict: "prefer"},
			}}}
			off := goai.ThinkingLevel(goai.ThinkingOff)
			done := 0
			for event := range goai.Stream(t.Context(), model, ctx, &goai.StreamOptions{APIKey: "secret", HTTPTransport: client.Transport, Reasoning: &off}) {
				switch event := event.(type) {
				case *goai.ErrorEvent:
					t.Fatal(event.Err)
				case *goai.DoneEvent:
					done++
				}
			}
			tools, _ := payload["tools"].([]any)
			if calls != 1 || done != 1 || len(tools) != 1 {
				t.Fatalf("requests=%d completions=%d payload=%#v", calls, done, payload)
			}
			fn, _ := tools[0].(map[string]any)["function"].(map[string]any)
			params, _ := fn["parameters"].(map[string]any)
			strict, present := fn["strict"]
			if present != tc.strict || (present && strict != true) || !reflect.DeepEqual(params["required"], tc.required) {
				t.Fatalf("function=%#v", fn)
			}
		})
	}
}

// Source: packages/ai/test/provider-error-body-passthrough.test.ts.
func TestV180ProviderOpenRouterChatImageErrorBody(t *testing.T) {
	model := v180ImageModel(images.ImagesApiOpenRouterChat, "google/gemini-3.1-flash-image-preview", "image", "text")
	out, _, calls := v180ImageCall(t, model, v180ImageText("draw"), images.ImagesOptions{}, "/api/v1/chat/completions", 403, `{"error":"blocked by gateway WAF"}`)
	if calls != 1 || out.StopReason != goai.StopReasonError || !strings.Contains(out.ErrorMessage, "403") || !strings.Contains(out.ErrorMessage, "blocked by gateway WAF") || out.ErrorMessage == "403 status code (no body)" {
		t.Fatalf("response=%+v requests=%d", out, calls)
	}
}
