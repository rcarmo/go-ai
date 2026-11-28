package faux_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/inference/provider/faux"
)

// Pinned unchanged packages/ai/test/faux-provider.test.ts at
// fb0fe823539f6d04850f6e34748c01f01f212e1f. These controls use the public
// registration and inference paths before any production change.
func TestV170FauxUnchangedOriginalPublicPaths(t *testing.T) {
	t.Run("queued content usage models and factories", func(t *testing.T) {
		reg := faux.Register(&faux.Options{Provider: "faux-v170", Models: []faux.ModelDef{{ID: "fast", Reasoning: false}, {ID: "thinker", Reasoning: true}}})
		defer goai.UnregisterApi(reg.Api)
		first := faux.FauxAssistantMessage("hello world")
		reg.SetResponses([]faux.ResponseStep{first, faux.ResponseFactory(func(ctx *goai.Context, _ *goai.StreamOptions, state *faux.State, model *goai.Model) *goai.Message {
			return faux.TextMessage(model.ID + ":" + ctx.Messages[0].Content[0].Text + ":" + string(rune('0'+state.CallCount)))
		})})
		message, err := goai.Complete(t.Context(), reg.GetModel("fast"), &goai.Context{SystemPrompt: "Be concise.", Messages: []goai.Message{goai.UserMessage("hi")}}, nil)
		if err != nil || !reflect.DeepEqual(message.Content, []goai.ContentBlock{{Type: "text", Text: "hello world"}}) {
			t.Fatalf("complete = %#v, %v", message, err)
		}
		if message.Usage.Input <= 0 || message.Usage.Output <= 0 || message.Usage.TotalTokens != message.Usage.Input+message.Usage.Output {
			t.Fatalf("usage = %#v", message.Usage)
		}
		second, err := goai.Complete(t.Context(), reg.GetModel("thinker"), &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, nil)
		if err != nil || second.Content[0].Text != "thinker:hi:2" || second.Api != reg.Api || second.Provider != "faux-v170" || second.Model != "thinker" {
			t.Fatalf("factory = %#v, %v", second, err)
		}
		if reg.State.CallCount != 2 || reg.GetModel("fast").Reasoning || !reg.GetModel("thinker").Reasoning {
			t.Fatalf("registration state = %#v", reg.State)
		}
	})

	t.Run("queue replacement append and exhaustion", func(t *testing.T) {
		reg := faux.Register(&faux.Options{Api: "faux-v170-queue", Provider: "faux-v170-queue"})
		defer goai.UnregisterApi(reg.Api)
		reg.SetResponses([]faux.ResponseStep{faux.TextMessage("first"), faux.TextMessage("second")})
		ctx := &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}
		for i, want := range []string{"first", "second"} {
			got, err := goai.Complete(t.Context(), reg.GetModel(), ctx, nil)
			if err != nil || got.Content[0].Text != want || i == 0 && reg.PendingResponseCount() != 1 {
				t.Fatalf("call %d = %#v, %v; pending=%d", i, got, err, reg.PendingResponseCount())
			}
		}
		reg.AppendResponses([]faux.ResponseStep{faux.TextMessage("third")})
		reg.SetResponses([]faux.ResponseStep{faux.TextMessage("replacement")})
		got, err := goai.Complete(t.Context(), reg.GetModel(), ctx, nil)
		if err != nil || got.Content[0].Text != "replacement" || reg.PendingResponseCount() != 0 {
			t.Fatalf("replacement = %#v, %v; pending=%d", got, err, reg.PendingResponseCount())
		}
		got, err = goai.Complete(t.Context(), reg.GetModel(), ctx, nil)
		if err == nil || got == nil || got.StopReason != goai.StopReasonError || got.ErrorMessage != "No more faux responses queued" || reg.State.CallCount != 4 {
			t.Fatalf("exhaustion = %#v, %v; calls=%d", got, err, reg.State.CallCount)
		}
	})

	t.Run("terminal validation and error shapes", func(t *testing.T) {
		reg := faux.Register(&faux.Options{Api: "faux-v170-terminal", Provider: "faux-v170-terminal"})
		defer goai.UnregisterApi(reg.Api)
		pending := faux.FauxAssistantMessage("partial")
		pending.StopReason = goai.StopReasonPending
		reg.SetResponses([]faux.ResponseStep{pending, errors.New("boom")})
		ctx := &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}
		for _, want := range []string{"Faux response ended without a stop reason", "boom"} {
			var terminal *goai.ErrorEvent
			for event := range goai.Stream(t.Context(), reg.GetModel(), ctx, nil) {
				if event, ok := event.(*goai.ErrorEvent); ok {
					terminal = event
				}
			}
			if terminal == nil || terminal.Error == nil || terminal.Error.StopReason != goai.StopReasonError || terminal.Error.ErrorMessage != want {
				t.Fatalf("terminal %q = %#v", want, terminal)
			}
		}
	})

	t.Run("usage cache isolation", func(t *testing.T) {
		reg := faux.Register(&faux.Options{Api: "faux-v170-cache", Provider: "faux-v170-cache"})
		defer goai.UnregisterApi(reg.Api)
		reg.SetResponses([]faux.ResponseStep{faux.TextMessage("a"), faux.TextMessage("b"), faux.TextMessage("c"), faux.TextMessage("d")})
		base := &goai.Context{Messages: []goai.Message{goai.UserMessage("hello world")}}
		run := func(session string, retention goai.CacheRetention, ctx *goai.Context) *goai.Usage {
			msg, err := goai.Complete(t.Context(), reg.GetModel(), ctx, &goai.StreamOptions{SessionID: session, CacheRetention: retention})
			if err != nil {
				t.Fatal(err)
			}
			return msg.Usage
		}
		first := run("one", "short", base)
		if first.CacheWrite != 4 || first.Input != 0 || first.CacheRead != 0 {
			t.Fatalf("first = %#v", first)
		}
		separate := run("two", "short", base)
		if separate.CacheRead != 0 || separate.CacheWrite != 4 {
			t.Fatalf("separate = %#v", separate)
		}
		withoutSession := run("", "short", base)
		if withoutSession.CacheRead != 0 || withoutSession.CacheWrite != 0 {
			t.Fatalf("no session = %#v", withoutSession)
		}
		none := run("one", goai.CacheRetentionNone, base)
		if none.CacheRead != 0 || none.CacheWrite != 0 || none.Input == 0 {
			t.Fatalf("disabled = %#v", none)
		}
	})

	t.Run("stream shapes fixed chunks errors aborts and unregister", func(t *testing.T) {
		options := &faux.Options{Api: "faux-v170-shapes", Provider: "faux-v170-shapes", TokensPerSecond: 1000000}
		options.TokenSize.Min, options.TokenSize.Max = 1, 1
		reg := faux.Register(options)
		reg.SetResponses([]faux.ResponseStep{
			faux.FauxAssistantMessage([]goai.ContentBlock{faux.FauxThinking("go"), faux.FauxText("ok"), faux.FauxToolCall("echo", map[string]any{"text": "hi", "count": 12}, "tool-1")}, faux.AssistantMessageOptions{StopReason: goai.StopReasonToolUse}),
			faux.FauxAssistantMessage("partial", faux.AssistantMessageOptions{StopReason: goai.StopReasonError, ErrorMessage: "upstream failed"}),
			faux.FauxAssistantMessage("partial", faux.AssistantMessageOptions{StopReason: goai.StopReasonAborted, ErrorMessage: "Request was aborted"}),
		})
		ctx := &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}
		var types []string
		var toolJSON string
		var startStop goai.StopReason
		for event := range goai.Stream(t.Context(), reg.GetModel(), ctx, nil) {
			switch event := event.(type) {
			case *goai.StartEvent:
				types = append(types, "start")
				startStop = event.Partial.StopReason
			case *goai.ThinkingStartEvent:
				types = append(types, "thinking_start")
			case *goai.ThinkingDeltaEvent:
				types = append(types, "thinking_delta")
			case *goai.ThinkingEndEvent:
				types = append(types, "thinking_end")
			case *goai.TextStartEvent:
				types = append(types, "text_start")
			case *goai.TextDeltaEvent:
				types = append(types, "text_delta")
			case *goai.TextEndEvent:
				types = append(types, "text_end")
			case *goai.ToolCallStartEvent:
				types = append(types, "toolcall_start")
			case *goai.ToolCallDeltaEvent:
				types = append(types, "toolcall_delta")
				toolJSON += event.Delta
			case *goai.ToolCallEndEvent:
				types = append(types, "toolcall_end")
			case *goai.DoneEvent:
				types = append(types, "done")
			}
		}
		if startStop != goai.StopReasonPending || types[0] != "start" || types[len(types)-1] != "done" || toolJSON != `{"count":12,"text":"hi"}` || len(types) < 11 {
			t.Fatalf("shape types=%v start=%s tool=%s", types, startStop, toolJSON)
		}
		for index, wantReason := range []goai.StopReason{goai.StopReasonError, goai.StopReasonAborted} {
			var terminal *goai.ErrorEvent
			for event := range goai.Stream(t.Context(), reg.GetModel(), ctx, nil) {
				if event, ok := event.(*goai.ErrorEvent); ok {
					terminal = event
				}
			}
			if terminal == nil || terminal.Reason != wantReason || terminal.Error.StopReason != wantReason {
				t.Fatalf("terminal %d = %#v", index, terminal)
			}
		}

		before := context.WithValue(t.Context(), struct{}{}, true)
		cancelled, cancel := context.WithCancel(before)
		cancel()
		reg.SetResponses([]faux.ResponseStep{faux.TextMessage("not started")})
		var early *goai.ErrorEvent
		for event := range goai.Stream(cancelled, reg.GetModel(), ctx, nil) {
			if event, ok := event.(*goai.ErrorEvent); ok {
				early = event
			}
		}
		if early == nil || early.Reason != goai.StopReasonAborted {
			t.Fatalf("early abort = %#v", early)
		}

		reg.Unregister()
		if goai.GetApiProvider(reg.Api) != nil {
			t.Fatal("unregister retained API")
		}
		var missing *goai.ErrorEvent
		for event := range goai.Stream(t.Context(), reg.GetModel(), ctx, nil) {
			if event, ok := event.(*goai.ErrorEvent); ok {
				missing = event
			}
		}
		if missing == nil {
			t.Fatal("unregistered API still streamed")
		}
	})

	t.Run("factory failure becomes terminal error", func(t *testing.T) {
		reg := faux.Register(&faux.Options{Api: "faux-v170-panic", Provider: "faux-v170-panic"})
		defer reg.Unregister()
		reg.SetResponses([]faux.ResponseStep{faux.ResponseFactory(func(*goai.Context, *goai.StreamOptions, *faux.State, *goai.Model) *goai.Message { panic("boom") })})
		var terminal *goai.ErrorEvent
		for event := range goai.Stream(t.Context(), reg.GetModel(), &goai.Context{}, nil) {
			if event, ok := event.(*goai.ErrorEvent); ok {
				terminal = event
			}
		}
		if terminal == nil || terminal.Error.ErrorMessage != "boom" {
			t.Fatalf("panic = %#v", terminal)
		}
	})

	t.Run("midstream abort for every block", func(t *testing.T) {
		for _, block := range []goai.ContentBlock{
			{Type: "text", Text: "abcdefghijklmnopqrstuvwxyz"},
			{Type: "thinking", Thinking: "abcdefghijklmnopqrstuvwxyz"},
			{Type: "toolCall", ID: "tool-1", Name: "echo", Arguments: map[string]any{"value": "abcdefghijklmnopqrstuvwxyz"}},
		} {
			reg := faux.Register(&faux.Options{Api: "faux-v170-abort-" + block.Type, Provider: "faux-v170-abort"})
			reg.SetResponses([]faux.ResponseStep{faux.FauxAssistantMessage(block, faux.AssistantMessageOptions{StopReason: goai.StopReasonToolUse})})
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			var aborted bool
			for event := range goai.Stream(ctx, reg.GetModel(), &goai.Context{Messages: []goai.Message{goai.UserMessage("hi")}}, nil) {
				if _, ok := event.(*goai.ThinkingDeltaEvent); ok {
					cancel()
				}
				if _, ok := event.(*goai.TextDeltaEvent); ok {
					cancel()
				}
				if _, ok := event.(*goai.ToolCallStartEvent); ok {
					cancel()
				}
				if failure, ok := event.(*goai.ErrorEvent); ok {
					aborted = failure.Reason == goai.StopReasonAborted
				}
			}
			cancel()
			goai.UnregisterApi(reg.Api)
			if !aborted {
				t.Errorf("%s did not abort", block.Type)
			}
		}
	})
}
