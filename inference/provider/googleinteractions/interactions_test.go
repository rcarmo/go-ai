package googleinteractions_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
	_ "github.com/rcarmo/go-ai/inference/provider/googleinteractions"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func model(t *testing.T) *goai.Model {
	t.Helper()
	goai.RegisterBuiltinModels()
	m := goai.GetModel("google-ai-ultra", "gemini-4-hydrogen")
	if m == nil {
		t.Fatal("catalogue row missing")
	}
	return m
}
func sse(events ...string) string {
	var b strings.Builder
	for _, s := range events {
		fmt.Fprintf(&b, "data: %s\n\n", s)
	}
	return b.String()
}

const textStart = `{"event_type":"step.start","index":1,"step":{"type":"model_output"}}`
const textDelta = `{"event_type":"step.delta","index":1,"delta":{"type":"text","text":"Hello"}}`
const textStop = `{"event_type":"step.stop","index":1}`
const complete = `{"event_type":"interaction.completed","interaction":{"status":"completed","id":"i1"}}`

func response(status int, content string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(content))}
}
func options(f transport) *goai.StreamOptions {
	return &goai.StreamOptions{Headers: map[string]string{"authorization": "Bearer fixture-token"}, HTTPTransport: f}
}
func conversation() *goai.Context {
	return &goai.Context{Messages: []goai.Message{goai.UserMessage("Hi")}}
}

// pi v1.9.1 google-interactions.test.ts:24–90.
func TestV191InteractionsSteps(t *testing.T) {
	m := model(t)
	body := sse(
		`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"Need the file."}}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"c2ln"}}`,
		`{"event_type":"step.stop","index":0}`, textStart,
		`{"event_type":"step.delta","index":1,"delta":{"type":"text","text":"Reading it."}}`, textStop,
		`{"event_type":"step.start","index":2,"step":{"type":"function_call","id":"call_1","name":"read_file","arguments":{}}}`,
		`{"event_type":"step.delta","index":2,"delta":{"type":"arguments_delta","arguments":"{\"path\":"}}`,
		`{"event_type":"step.delta","index":2,"delta":{"type":"arguments_delta","arguments":"\"a.py\"}"}}`,
		`{"event_type":"step.stop","index":2}`,
		`{"event_type":"interaction.completed","interaction":{"status":"requires_action","usage":{"total_tokens":184,"total_input_tokens":114,"total_cached_tokens":10,"total_output_tokens":26,"total_thought_tokens":44}}}`, "[DONE]")
	var calls int
	opts := options(func(*http.Request) (*http.Response, error) { calls++; return response(200, body), nil })
	var observed int
	opts.OnProviderStreamEvent = func(any, *goai.Model) error { observed++; return nil }
	var got *goai.Message
	var emitted []string
	for event := range goai.Stream(context.Background(), m, conversation(), opts) {
		emitted = append(emitted, fmt.Sprintf("%T", event))
		switch e := event.(type) {
		case *goai.ErrorEvent:
			t.Fatalf("stream failed after %d requests: %v", calls, e.Err)
		case *goai.DoneEvent:
			got = e.Message
		}
	}
	want := "[*goai.StartEvent *goai.ThinkingStartEvent *goai.ThinkingDeltaEvent *goai.ThinkingEndEvent *goai.TextStartEvent *goai.TextDeltaEvent *goai.TextEndEvent *goai.ToolCallStartEvent *goai.ToolCallDeltaEvent *goai.ToolCallDeltaEvent *goai.ToolCallEndEvent *goai.DoneEvent]"
	if calls != 1 || observed != 12 || fmt.Sprint(emitted) != want || got == nil || got.StopReason != goai.StopReasonToolUse || len(got.Content) != 3 {
		t.Fatalf("requests=%d observed=%d events=%v message=%+v", calls, observed, emitted, got)
	}
	thought, text, call := got.Content[0], got.Content[1], got.Content[2]
	if thought.Type != "thinking" || thought.Thinking != "Need the file." || thought.ThinkingSignature != "c2ln" || text.Type != "text" || text.Text != "Reading it." || call.Type != "toolCall" || call.ID != "call_1" || call.Name != "read_file" || !reflect.DeepEqual(call.Arguments, map[string]any{"path": "a.py"}) {
		t.Fatalf("content: %+v", got.Content)
	}
	u := got.Usage
	if u == nil || u.Input != 104 || u.CacheRead != 10 || u.Output != 70 || u.Reasoning != 44 || u.TotalTokens != 184 {
		t.Fatalf("usage: %+v", u)
	}
}

func TestV191InteractionsPrematureClose(t *testing.T) {
	got, err := goai.Complete(context.Background(), model(t), conversation(), options(func(*http.Request) (*http.Response, error) { return response(200, sse(textStart, textDelta)), nil }))
	if got == nil || got.StopReason != goai.StopReasonError || err == nil || !strings.Contains(err.Error(), "Google stream ended before interaction.completed") {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// pi v1.9.1 google-interactions.test.ts:92–122 and google-interactions-replay.test.ts.
func TestV191InteractionsPayloadAndReplay(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprintf("foreign=%v", foreign), func(t *testing.T) {
			m := model(t)
			c := conversation()
			c.SystemPrompt = "Be brief."
			c.Tools = []goai.Tool{{Name: "read_file", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)}}
			a := goai.Message{Role: goai.RoleAssistant, Api: m.Api, Provider: m.Provider, Model: m.ID, StopReason: goai.StopReasonToolUse, Content: []goai.ContentBlock{{Type: "thinking", ThinkingSignature: "c2ln"}, {Type: "toolCall", ID: "call_1", Name: "read_file", Arguments: map[string]any{"path": "a.py"}}}}
			if foreign {
				a.Api, a.Provider, a.Model = "anthropic-messages", "anthropic", "claude-opus-5-5"
			}
			c.Messages = append(c.Messages, a, goai.Message{Role: goai.RoleToolResult, ToolCallID: "call_1", ToolName: "read_file", Content: []goai.ContentBlock{{Type: "text", Text: "file contents"}}})
			var req *http.Request
			var payload map[string]any
			opts := options(func(r *http.Request) (*http.Response, error) {
				req = r
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					return nil, err
				}
				return response(200, sse(complete)), nil
			})
			temp, level := 0.5, goai.ThinkingLevel("minimal")
			opts.Temperature, opts.Reasoning = &temp, &level
			got, err := goai.Complete(context.Background(), m, c, opts)
			if err != nil || got == nil || req == nil {
				t.Fatalf("dispatch: message=%+v err=%v", got, err)
			}
			if req.Method != "POST" || req.URL.String() != m.BaseURL+"/interactions:createPerUserQuota" || req.Header.Get("Authorization") != "Bearer fixture-token" || req.Header.Get("Accept") != "text/event-stream" {
				t.Fatalf("wire route/headers: %s %s %v", req.Method, req.URL, req.Header)
			}
			if payload["model"] != m.ID || payload["store"] != false || payload["stream"] != true || payload["system_instruction"] != "Be brief." {
				t.Fatalf("request: %v", payload)
			}
			gen, _ := payload["generation_config"].(map[string]any)
			if _, ok := gen["temperature"]; ok || gen["thinking_level"] != "low" || gen["thinking_summaries"] != "auto" {
				t.Fatalf("generation options: %v", gen)
			}
			var tools []struct {
				Type, Name, Description string
				Parameters              map[string]any
			}
			data, _ := json.Marshal(payload["tools"])
			if json.Unmarshal(data, &tools) != nil || len(tools) != 1 || tools[0].Type != "function" || tools[0].Name != "read_file" || tools[0].Description != "Read a file" || tools[0].Parameters["type"] != "object" {
				t.Fatalf("tools: %s", data)
			}
			sig := "c2ln"
			if foreign {
				sig = "skip_thought_signature_validator"
			}
			var want any
			if err := json.Unmarshal([]byte(`[{"type":"user_input","content":[{"type":"text","text":"Hi"}]},{"type":"thought","signature":"`+sig+`"},{"type":"function_call","id":"call_1","name":"read_file","arguments":{"path":"a.py"}},{"type":"function_result","call_id":"call_1","name":"read_file","result":"file contents"}]`), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(payload["input"], want) {
				t.Fatalf("steps: %#v; want %#v", payload["input"], want)
			}
		})
	}
}

// pi v1.9.1 google-interactions-errors.test.ts:150–205.
func TestV191InteractionsRequestRetry(t *testing.T) {
	for _, tc := range []struct {
		name, message, hint string
		count               int
	}{
		{"allowance", "You've reached your monthly Google AI Ultra allowance in third-party apps.", "reached your monthly Google AI Ultra allowance", 1},
		{"zero limit", "Rate limit exceeded for model gemini-4-argon (limit: 0 tokens per day)", "is not available on the Google AI Ultra plan", 1},
		{"per minute", "Too many requests.", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := model(t)
			var calls int
			opts := options(func(*http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					return response(200, sse(textStart, textDelta, textStop, complete)), nil
				}
				r := response(429, fmt.Sprintf(`{"error":{"message":%q}}`, tc.message))
				r.Header.Set("Retry-After", "0")
				return r, nil
			})
			maxRetries := 2
			opts.MaxRetries = &maxRetries
			var statuses []int
			opts.OnResponse = func(status int, _ map[string]string, _ *goai.Model) { statuses = append(statuses, status) }
			got, err := goai.Complete(context.Background(), m, conversation(), opts)
			if calls != tc.count || len(statuses) != tc.count || statuses[0] != 429 || got == nil {
				t.Fatalf("requests=%d statuses=%v message=%+v err=%v", calls, statuses, got, err)
			}
			if tc.count == 2 {
				if err != nil || statuses[1] != 200 || got.StopReason != goai.StopReasonStop || got.ResponseID != "i1" || len(got.Content) != 1 || got.Content[0].Text != "Hello" {
					t.Fatalf("retry answer: %+v %v", got, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.hint) || got.StopReason != goai.StopReasonError || goai.IsRetryableAssistantError(got) {
				t.Fatalf("final error: %+v %v", got, err)
			}
		})
	}
}

// pi v1.9.1 google-interactions.test.ts:124–158. The fake transport blocks on
// request cancellation for the header deadline, and delays only the body for the control.
func TestV191InteractionsHeaderDeadline(t *testing.T) {
	for _, phase := range []string{"headers", "body"} {
		t.Run(phase, func(t *testing.T) {
			timeout := 20
			opts := options(func(r *http.Request) (*http.Response, error) {
				if phase == "headers" {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				rd, wr := io.Pipe()
				go func() {
					defer wr.Close()
					time.Sleep(100 * time.Millisecond)
					if r.Context().Err() == nil {
						_, _ = io.WriteString(wr, sse(textStart, textDelta, textStop, complete))
					}
				}()
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: rd}, nil
			})
			opts.TimeoutMs = &timeout
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			got, err := goai.Complete(ctx, model(t), conversation(), opts)
			if phase == "headers" {
				if got == nil || got.StopReason != goai.StopReasonError || err == nil || !strings.Contains(err.Error(), "Google response headers timed out after 20ms") {
					t.Fatalf("header deadline: %+v %v", got, err)
				}
			} else if err != nil || got == nil || got.StopReason != goai.StopReasonStop || len(got.Content) != 1 || got.Content[0].Text != "Hello" {
				t.Fatalf("slow body: %+v %v", got, err)
			}
		})
	}
}

// Native controls for cancellation, response ownership and credential safety.
func TestV191InteractionsLifecycle(t *testing.T) {
	t.Run("abort while body stalls", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rd, wr := io.Pipe()
		defer wr.Close()
		opts := options(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: rd}, nil
		})
		opts.OnProviderStreamEvent = func(any, *goai.Model) error { cancel(); return nil }
		go func() { _, _ = io.WriteString(wr, sse(textStart)) }()
		result := make(chan error, 1)
		m := model(t)
		go func() {
			got, err := goai.Complete(ctx, m, conversation(), opts)
			if got == nil || got.StopReason != goai.StopReasonAborted || err == nil {
				result <- fmt.Errorf("cancelled: %+v %v", got, err)
				return
			}
			result <- nil
		}()
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("cancelled stream did not terminate")
		}
		closed := make(chan error, 1)
		go func() { _, err := io.WriteString(wr, "extra"); closed <- err }()
		select {
		case err := <-closed:
			if err == nil {
				t.Fatal("cancelled stream accepted extra bytes")
			}
		case <-time.After(time.Second):
			t.Fatal("cancelled stream did not close the body")
		}
	})
	t.Run("missing credentials", func(t *testing.T) {
		opts := options(func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("unexpected transport call") })
		opts.SuppressHeaders = []string{"Authorization"}
		got, err := goai.Complete(context.Background(), model(t), conversation(), opts)
		if got == nil || got.ErrorMessage != "No credentials for provider: google-ai-ultra" || err == nil {
			t.Fatalf("missing credentials: %+v %v", got, err)
		}
	})
	t.Run("redact provider error", func(t *testing.T) {
		opts := options(func(*http.Request) (*http.Response, error) {
			return response(401, `{"error":{"message":"Bearer fixture-token rejected"}}`), nil
		})
		got, err := goai.Complete(context.Background(), model(t), conversation(), opts)
		if got == nil || got.ErrorMessage != "401 [redacted] rejected Run /login to sign in again." || err == nil || strings.Contains(err.Error(), "fixture-token") {
			t.Fatalf("error redaction: %+v %v", got, err)
		}
	})
	t.Run("loopback and cross-origin redirect", func(t *testing.T) {
		var leaked atomic.Int32
		other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Add(1) }))
		defer other.Close()
		handler := func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer fixture-token" {
				w.WriteHeader(401)
				return
			}
			switch r.URL.Path {
			case "/ok/interactions:createPerUserQuota":
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, sse(textStart, textDelta, textStop, complete))
			case "/redirect/interactions:createPerUserQuota":
				http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
			default:
				w.WriteHeader(404)
			}
		}
		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		m := *model(t)
		opts := &goai.StreamOptions{Headers: map[string]string{"authorization": "Bearer fixture-token"}}
		m.BaseURL = server.URL + "/ok"
		got, err := goai.Complete(context.Background(), &m, conversation(), opts)
		if got == nil || got.StopReason != goai.StopReasonStop || err != nil || got.ResponseID != "i1" {
			t.Fatalf("loopback: %+v %v", got, err)
		}
		m.BaseURL = server.URL + "/redirect"
		got, err = goai.Complete(context.Background(), &m, conversation(), opts)
		if got == nil || got.StopReason != goai.StopReasonError || err == nil || !strings.HasPrefix(err.Error(), "307") || leaked.Load() != 0 {
			t.Fatalf("redirect: message=%+v err=%v leaked=%d", got, err, leaked.Load())
		}
	})
}
