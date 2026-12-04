package durable

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
)

const v180TruncationWarning = "[warn] tools.big: Output truncated to its beginning: 1 lines, 3 bytes dropped"

// Port pi v1.8.0 durable/test/codemode.test.ts:978–1021 through an actual
// SQLite Harness, the embedded QuickJS guest and the model-facing tool receipt.
func TestV180CodemodeNestedTruncation(t *testing.T) {
	for _, tc := range []struct {
		name, code                                       string
		reopen, structured, spill, order, stream, redact bool
	}{
		{name: "live", code: `const value = await tools.big({}); return value.length;`, spill: true},
		{name: "replay", code: `const value = await tools.big({}); await tools.hold({}); return value.length;`, reopen: true, spill: true},
		{name: "streamed", code: `const value = await tools.big({}); return value.length;`, stream: true, spill: true},
		{name: "redacted", code: `const value = await tools.big({}); return value.length;`, stream: true, spill: true, redact: true},
		{name: "structured-preview", code: `return await tools.big({});`, structured: true},
		{name: "fan-out", code: `await Promise.all(Array.from({length: 12}, () => tools.big({})));`},
		{name: "out-of-order", code: `await Promise.all(Array.from({length: 6}, (_, n) => tools.big({n})));`, order: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, err := NewQuickJSSandbox(bg)
			if err != nil {
				t.Fatal(err)
			}
			defer engine.Close(bg)
			var sandbox CodemodeSandbox = engine
			var order *v180TruncationSandbox
			if tc.order {
				order = &v180TruncationSandbox{QuickJSSandbox: engine, release: make(chan struct{})}
				sandbox = order
			}
			registry := NewRegistry()
			var bigCalls, holdCalls, requests atomic.Int64
			parked := make(chan struct{})
			big := wrapRegistration("big")
			big.OutputLimits = &ToolOutputLimits{MaxLines: 1, MaxBytes: 1024, Retain: "head"}
			if tc.structured {
				big.StructuredOutputSchema = JSON{"type": "string"}
			}
			big.Execute = func(ctx context.Context, args any, api *ToolAPI) (ToolResult, error) {
				bigCalls.Add(1)
				text := "one\ntwo"
				if tc.order {
					n, ok := asNumber(generationObject(args)["n"])
					if !ok || n < 0 || n >= 6 || n != float64(int(n)) {
						return ToolResult{}, fmt.Errorf("unexpected nested arguments: %v", args)
					}
					if n == 0 {
						select {
						case <-ctx.Done():
							return ToolResult{}, ctx.Err()
						case <-order.release:
						}
					}
					text += strings.Repeat("x", int(n))
				}
				result := ToolResult{}
				if tc.stream {
					if err := api.Output(text); err != nil {
						return ToolResult{}, err
					}
				} else {
					result.Blocks = []goai.ContentBlock{{Type: "text", Text: text}}
				}
				if tc.structured {
					result.StructuredOutput, result.HasStructuredOutput = "whole value", true
				}
				if tc.spill {
					result.Diagnostics = []ToolDiagnostic{
						{Severity: "info", Code: "full_output", Message: "Full output: /tmp/big.txt"},
						{Severity: "info", Code: "other", Message: "Unrelated diagnostic must stay nested"},
					}
				}
				return result, nil
			}
			if err := registry.Register(big); err != nil {
				t.Fatal(err)
			}
			if tc.redact {
				err := registry.Install(&Extension{Name: "test.redact", ToolHooks: ToolHooks{AfterTool: func(_ context.Context, call goai.ToolCall, _ ToolResult, _ *HookAPI) (*ToolResult, error) {
					if call.Name == "big" {
						return &ToolResult{Content: "redacted"}, nil
					}
					return nil, nil
				}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			if tc.reopen {
				hold := wrapRegistration("hold")
				hold.Execute = func(ctx context.Context, _ any, _ *ToolAPI) (ToolResult, error) {
					if holdCalls.Add(1) == 1 {
						close(parked)
						<-ctx.Done()
						return ToolResult{}, ctx.Err()
					}
					return ToolResult{Content: "resumed"}, nil
				}
				if err := registry.Register(hold); err != nil {
					t.Fatal(err)
				}
			}
			ext, err := NewCodemodeExtension(sandbox)
			if err != nil {
				t.Fatal(err)
			}
			if err := registry.Install(&ext); err != nil {
				t.Fatal(err)
			}
			observed := make(chan goai.Message, 1)
			ref, options := setupFakeAPI(t, func(_ context.Context, _ *goai.Model, input *goai.Context, _ *goai.StreamOptions) <-chan goai.Event {
				ch := make(chan goai.Event, 1)
				if call := requests.Add(1); call == 1 {
					msg := &goai.Message{Role: goai.RoleAssistant, StopReason: goai.StopReasonToolUse, Content: []goai.ContentBlock{{Type: "toolCall", ID: "script-call", Name: "codemode", Arguments: JSON{"code": tc.code}}}}
					ch <- &goai.DoneEvent{Reason: goai.StopReasonToolUse, Message: msg}
				} else {
					if call == 2 {
						observed <- input.Messages[len(input.Messages)-1]
					}
					ch <- terminal("done")
				}
				close(ch)
				return ch
			})
			options.Registry = registry
			store, err := newTestSQLite(t)
			if err != nil {
				t.Fatal(err)
			}
			h := openHarness(t, store, options)
			conv := root(t, h, ref)
			sub, err := conv.Submit(bg, Input{Content: "go"})
			if err != nil {
				t.Fatal(err)
			}
			// This deadline is a hang guard, not a latency assertion. The fan-out
			// drives twelve real nested settlements and their SQLite publications.
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			if tc.reopen {
				select {
				case <-parked:
				case <-ctx.Done():
					t.Fatalf("restart barrier: %v; big=%d hold=%d", ctx.Err(), bigCalls.Load(), holdCalls.Load())
				}
				state, err := h.Snapshot(bg)
				if err != nil {
					t.Fatal(err)
				}
				var first *CodemodeDelivery
				for _, doc := range state.Documents {
					if doc.Kind == codemodeJournalKind && doc.Key == "script" {
						var journal codemodeJournalState
						if err := fromObject(doc.Value, &journal, h.session.limits); err != nil {
							t.Fatal(err)
						}
						if len(journal.Deliveries) == 1 {
							first = &journal.Deliveries[0]
						}
					}
				}
				if first == nil || first.Call.Name != "big" || first.Value != "one\n" || bigCalls.Load() != 1 || requests.Load() != 1 {
					t.Fatalf("restart was not between deliveries: %+v, big=%d model=%d", first, bigCalls.Load(), requests.Load())
				}
				id := sub.ID()
				if err := h.Close(bg); err != nil {
					t.Fatal(err)
				}
				h = openHarness(t, reopenStoreAfterHarnessClose(t, store), options)
				if err := h.Resume(bg); err != nil {
					t.Fatal(err)
				}
				sub, err = h.Submission(bg, id)
				if err != nil || sub == nil {
					t.Fatalf("reopened submission: %v %v", sub, err)
				}
			}
			done, err := sub.Wait(ctx)
			if err != nil || done.Submission.Status != "done" || requests.Load() != 2 {
				t.Fatalf("settlement: %+v, requests=%d big=%d hold=%d err=%v", done, requests.Load(), bigCalls.Load(), holdCalls.Load(), err)
			}
			select {
			case message := <-observed:
				if message.Role != goai.RoleToolResult || message.IsError {
					t.Fatalf("model received %+v", message)
				}
				text := goai.ContentText(message.Content, "")
				_, body, found := strings.Cut(text, "\nOutput:\n")
				if !found || !strings.HasPrefix(text, "Script completed\nWall time ") {
					t.Fatalf("missing transcript header: %q", text)
				}
				body = strings.TrimPrefix(body, "\n") // Go adds a separator after the header block.
				switch {
				case tc.redact:
					if body != "8" || bigCalls.Load() != 1 {
						t.Errorf("redacted model body=%q; big=%d", body, bigCalls.Load())
					}
				case tc.spill:
					want := "4<harness>\n" + v180TruncationWarning + "\nFull output: /tmp/big.txt\n</harness>"
					if body != want || bigCalls.Load() != 1 || tc.reopen && holdCalls.Load() != 2 {
						t.Errorf("model body=%q want %q; big=%d hold=%d", body, want, bigCalls.Load(), holdCalls.Load())
					}
				case tc.structured:
					if body != "whole value" || bigCalls.Load() != 1 {
						t.Errorf("structured model body=%q; big=%d", body, bigCalls.Load())
					}
				default:
					var want strings.Builder
					want.WriteString("<harness>\n")
					for i := range 5 {
						warning := v180TruncationWarning
						if tc.order {
							warning = strings.Replace(warning, "3 bytes", fmt.Sprintf("%d bytes", i+3), 1)
						}
						want.WriteString(warning + "\n")
					}
					count := int64(12)
					if tc.order {
						count = 6
					}
					fmt.Fprintf(&want, "[warn] Additional nested calls with truncated output: %d.\n</harness>", count-5)
					if body != want.String() || bigCalls.Load() != count {
						t.Errorf("fan-out model body=%q want %q; big=%d", body, want.String(), bigCalls.Load())
					}
					if tc.order && (len(order.order) != 6 || order.order[len(order.order)-1] != 1) {
						t.Errorf("lowest call ID did not arrive last: %v", order.order)
					}
				}
			default:
				t.Fatal("model did not receive tool receipt")
			}
		})
	}
}

// Record real guest deliveries, and release the first call only after the
// other five have been delivered, without depending on wall-clock delays.
type v180TruncationSandbox struct {
	*QuickJSSandbox
	release chan struct{}
	order   []int
}

func (s *v180TruncationSandbox) Start(ctx context.Context, code string, start CodemodeStart) (CodemodeExecution, error) {
	e, err := s.QuickJSSandbox.Start(ctx, code, start)
	if err != nil {
		return nil, err
	}
	return &v180TruncationExecution{CodemodeExecution: e, host: s}, nil
}

type v180TruncationExecution struct {
	CodemodeExecution
	host *v180TruncationSandbox
}

func (e *v180TruncationExecution) Deliver(ctx context.Context, delivery CodemodeDelivery) error {
	if err := e.CodemodeExecution.Deliver(ctx, delivery); err != nil {
		return err
	}
	e.host.order = append(e.host.order, delivery.Call.ID)
	if len(e.host.order) == 5 {
		close(e.host.release)
	}
	return nil
}

func (e *v180TruncationExecution) AcknowledgeDrain(ctx context.Context, drain CodemodeDrain) error {
	return e.CodemodeExecution.(CodemodeDrainExecution).AcknowledgeDrain(ctx, drain)
}

func TestV180CodemodeNestedTruncationMetadataBudget(t *testing.T) {
	note := func(code, text string) any { return JSON{"code": code, "message": text} }
	long := strings.Repeat("界", 2200)
	result := JSON{"diagnostics": []any{
		note("full_output", "first spill "+long),
		note("full_output", "ignored spill"),
		note("truncated", "first drop "+long),
		note("truncated", "ignored drop"),
	}}
	message, found := codemodeTruncationMessage("big-file", result, true)
	parts := strings.Split(message, "\n")
	if !found || len(parts) != 2 || !strings.HasPrefix(parts[0], "tools.big_file: first drop ") || !strings.HasPrefix(parts[1], "first spill ") {
		t.Fatalf("bad samples: %q, found=%v", message, found)
	}
	for _, part := range parts {
		if codemodeTextUnits(part) != 2048 || !strings.HasSuffix(part, "...") {
			t.Fatalf("unbounded sample: %d units", codemodeTextUnits(part))
		}
	}
	limits := DefaultLimits()
	limits.MaxStringBytes = 160
	diagnostics := fitCodemodeTruncationWarnings([]ToolDiagnostic{codemodeTruncationWarning("first"), codemodeTruncationWarning(message)}, 3, limits)
	if len(diagnostics) != 2 || diagnostics[0].Message != "first" || diagnostics[1].Message != "Additional nested calls with truncated output: 2." || len(renderToolDiagnostics(diagnostics)) > limits.MaxStringBytes {
		t.Fatalf("small store budget: %+v", diagnostics)
	}
}
