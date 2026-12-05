package goai_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

const (
	v170ThinkingOff     goai.ModelThinkingLevel = "off"
	v170ThinkingMinimal goai.ModelThinkingLevel = "minimal"
	v170ThinkingLow     goai.ModelThinkingLevel = "low"
	v170ThinkingMedium  goai.ModelThinkingLevel = "medium"
	v170ThinkingHigh    goai.ModelThinkingLevel = "high"
	v170ThinkingXHigh   goai.ModelThinkingLevel = "xhigh"
	v170ThinkingMax     goai.ModelThinkingLevel = "max"
)

func hasThinkingLevel(levels []goai.ModelThinkingLevel, want goai.ModelThinkingLevel) bool {
	return slices.Contains(levels, want)
}

func requireThinkingLevels(t *testing.T, provider, id string, want []goai.ModelThinkingLevel) {
	t.Helper()
	model := goai.GetModel(goai.Provider(provider), id)
	if model == nil {
		t.Fatalf("GetModel(%q, %q) = nil", provider, id)
	}
	if got := goai.GetSupportedThinkingLevels(model); !reflect.DeepEqual(got, want) {
		t.Fatalf("GetModel(%q, %q) levels = %v, want %v", provider, id, got, want)
	}
}

// Mirrors packages/ai/test/supports-xhigh.test.ts at v1.7.0 through the public
// generated catalog and simple-option paths.
func TestSourceV170AIMessageTelemetryThinkingLevels(t *testing.T) {
	goai.RegisterBuiltinModels()

	for _, tc := range []struct {
		provider string
		id       string
		contains []goai.ModelThinkingLevel
		excludes []goai.ModelThinkingLevel
	}{
		{"anthropic", "claude-opus-4-6", []goai.ModelThinkingLevel{v170ThinkingMax}, []goai.ModelThinkingLevel{v170ThinkingXHigh}},
		{"anthropic", "claude-opus-4-8", []goai.ModelThinkingLevel{v170ThinkingXHigh, v170ThinkingMax}, nil},
		{"anthropic", "claude-opus-5", []goai.ModelThinkingLevel{v170ThinkingXHigh, v170ThinkingMax}, nil},
		{"anthropic", "claude-sonnet-4-6", []goai.ModelThinkingLevel{v170ThinkingMax}, []goai.ModelThinkingLevel{v170ThinkingXHigh}},
		{"anthropic", "claude-sonnet-5", []goai.ModelThinkingLevel{v170ThinkingXHigh, v170ThinkingMax}, nil},
		{"anthropic", "claude-fable-5", []goai.ModelThinkingLevel{v170ThinkingXHigh, v170ThinkingMax}, []goai.ModelThinkingLevel{v170ThinkingOff}},
		{"anthropic", "claude-sonnet-4-5", nil, []goai.ModelThinkingLevel{v170ThinkingXHigh, v170ThinkingMax}},
		{"kimi-coding", "kimi-for-coding-highspeed", nil, []goai.ModelThinkingLevel{v170ThinkingOff}},
		{"openrouter", "anthropic/claude-opus-4.6", []goai.ModelThinkingLevel{v170ThinkingMax}, []goai.ModelThinkingLevel{v170ThinkingXHigh}},
		{"amazon-bedrock", "global.anthropic.claude-opus-5", []goai.ModelThinkingLevel{v170ThinkingXHigh, v170ThinkingMax}, nil},
		{"amazon-bedrock", "global.anthropic.claude-fable-5", []goai.ModelThinkingLevel{v170ThinkingXHigh, v170ThinkingMax}, []goai.ModelThinkingLevel{v170ThinkingOff}},
	} {
		t.Run(tc.provider+"/"+tc.id, func(t *testing.T) {
			model := goai.GetModel(goai.Provider(tc.provider), tc.id)
			if tc.provider == "anthropic" && tc.id == "claude-sonnet-4-5" {
				model = retiredChatModelV170(t, goai.Provider(tc.provider), tc.id)
			}
			if model == nil {
				t.Fatal("model not found")
			}
			levels := goai.GetSupportedThinkingLevels(model)
			for _, level := range tc.contains {
				if !hasThinkingLevel(levels, level) {
					t.Errorf("levels %v do not contain %s", levels, level)
				}
			}
			for _, level := range tc.excludes {
				if hasThinkingLevel(levels, level) {
					t.Errorf("levels %v contain %s", levels, level)
				}
			}
		})
	}
	for _, tc := range []struct {
		provider string
		id       string
		levels   []goai.ModelThinkingLevel
	}{
		{"anthropic", "claude-opus-5-5", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh, v170ThinkingMax}},
		{"anthropic", "claude-sonnet-5-5", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh, v170ThinkingMax}},
		{"openai", "gpt-5.5-pro", []goai.ModelThinkingLevel{v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh}},
		{"openrouter", "openai/gpt-5.5-pro", []goai.ModelThinkingLevel{v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh}},
		{"deepseek", "deepseek-flash", []goai.ModelThinkingLevel{v170ThinkingOff, v170ThinkingLow, v170ThinkingHigh, v170ThinkingMax}},
		{"openrouter", "deepseek/deepseek-v4.1-flash", []goai.ModelThinkingLevel{v170ThinkingOff, v170ThinkingLow, v170ThinkingHigh, v170ThinkingMax}},
		{"opencode-go", "deepseek-v4.1-flash", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingHigh, v170ThinkingMax}},
		{"moonshotai", "kimi-k2.7-code", []goai.ModelThinkingLevel{v170ThinkingMinimal, v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh}},
		{"moonshotai-cn", "kimi-k2.7-code", []goai.ModelThinkingLevel{v170ThinkingMinimal, v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh}},
		{"moonshotai", "kimi-k3", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingHigh, v170ThinkingMax}},
		{"moonshotai-cn", "kimi-k3", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingHigh, v170ThinkingMax}},
		{"kimi-coding", "k3", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingHigh, v170ThinkingMax}},
		{"opencode", "grok-build-0.1", []goai.ModelThinkingLevel{v170ThinkingHigh}},
		{"openrouter", "deepseek/deepseek-v4-flash", []goai.ModelThinkingLevel{v170ThinkingOff, v170ThinkingHigh, v170ThinkingXHigh}},
		{"xai", "grok-4.6", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh}},
	} {
		t.Run(tc.provider+"/"+tc.id+"-exact", func(t *testing.T) { requireThinkingLevels(t, tc.provider, tc.id, tc.levels) })
	}

	for _, id := range []string{"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-6-astra", "gpt-6-sol", "gpt-6-luna", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol"} {
		model := goai.GetModel(goai.ProviderOpenAICodex, id)
		if model == nil || !hasThinkingLevel(goai.GetSupportedThinkingLevels(model), v170ThinkingXHigh) {
			t.Errorf("openai-codex %s lacks xhigh", id)
		}
	}
	for _, id := range []string{"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-6-sol", "gpt-6-luna", "gpt-6.1-terra"} {
		requireThinkingLevels(t, "openai", id, []goai.ModelThinkingLevel{v170ThinkingOff, v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh, v170ThinkingMax})
	}
	for _, id := range []string{"gpt-6.1-sol", "gpt-6.2-astra", "gpt-6.2-sol"} {
		for _, tc := range []struct {
			provider string
			want     []goai.ModelThinkingLevel
		}{
			{"openai", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh, v170ThinkingMax}},
			{"azure", []goai.ModelThinkingLevel{v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh, v170ThinkingMax}},
			{"openai-codex", []goai.ModelThinkingLevel{v170ThinkingMinimal, v170ThinkingLow, v170ThinkingMedium, v170ThinkingHigh, v170ThinkingXHigh, v170ThinkingMax}},
		} {
			requireThinkingLevels(t, tc.provider, id, tc.want)
			model := goai.GetModel(goai.Provider(tc.provider), id)
			if model == nil || model.ThinkingLevelMap == nil || model.ThinkingLevelMap[v170ThinkingOff] != nil {
				t.Errorf("%s/%s off map = %v", tc.provider, id, model)
			}
		}
	}
	for _, provider := range []string{"openai", "azure", "openai-codex"} {
		model := goai.GetModel(goai.Provider(provider), "gpt-6.1-terra")
		if model == nil || model.ThinkingLevelMap == nil || model.ThinkingLevelMap[v170ThinkingOff] == nil || *model.ThinkingLevelMap[v170ThinkingOff] != "none" {
			t.Fatalf("%s GPT-6.1 Terra off mapping = %#v", provider, model)
		}
		minimal, ok := model.ThinkingLevelMap[v170ThinkingMinimal]
		if provider == "openai-codex" {
			if !ok || minimal == nil || *minimal != "low" {
				t.Fatalf("codex minimal mapping = %v", minimal)
			}
		} else if ok && minimal != nil {
			t.Fatalf("%s minimal mapping = %q", provider, *minimal)
		}
	}

	for _, tc := range []struct {
		id       string
		cost     goai.ModelCost
		codexCtx int
	}{
		{"gpt-6-sol", goai.ModelCost{Input: 2, Output: 10, CacheRead: .2, CacheWrite: 2.5}, 272000},
		{"gpt-6-luna", goai.ModelCost{Input: .1, Output: .5, CacheRead: .01, CacheWrite: .125}, 272000},
		{"gpt-6.1-sol", goai.ModelCost{Input: 2, Output: 10, CacheRead: .1, CacheWrite: 2.5}, 500000},
		{"gpt-6.1-terra", goai.ModelCost{Input: 1, Output: 5, CacheRead: .05, CacheWrite: 1.25}, 500000},
		{"gpt-6.2-astra", goai.ModelCost{Input: 8, Output: 40, CacheRead: .4, CacheWrite: 10}, 272000},
		{"gpt-6.2-sol", goai.ModelCost{Input: 2, Output: 10, CacheRead: .1, CacheWrite: 2.5}, 500000},
	} {
		for _, provider := range []string{"openai", "openai-codex"} {
			model := goai.GetModel(goai.Provider(provider), tc.id)
			if model == nil {
				t.Fatalf("missing %s/%s", provider, tc.id)
			}
			if !reflect.DeepEqual(model.Input, []string{"text", "image"}) || model.MaxTokens != 128000 || model.Cost.Input != tc.cost.Input || model.Cost.Output != tc.cost.Output || model.Cost.CacheRead != tc.cost.CacheRead || model.Cost.CacheWrite != tc.cost.CacheWrite || len(model.Cost.Tiers) != 1 {
				t.Errorf("%s/%s metadata = %#v", provider, tc.id, model)
			}
			wantWindow := 272000
			if provider == "openai-codex" {
				wantWindow = tc.codexCtx
			}
			if model.ContextWindow != wantWindow {
				t.Errorf("%s/%s context = %d, want %d", provider, tc.id, model.ContextWindow, wantWindow)
			}
			trueBool := func(value *bool) bool { return value != nil && *value }
			if model.ResponsesCompat == nil || !trueBool(model.ResponsesCompat.SupportsAdditionalTools) || !trueBool(model.ResponsesCompat.SupportsMidConvoSystemMessages) || !trueBool(model.ResponsesCompat.SupportsOpenAIGrammarTools) || !trueBool(model.ResponsesCompat.SupportsToolSearch) {
				t.Errorf("%s/%s compat = %#v", provider, tc.id, model.ResponsesCompat)
			}
			tier := model.Cost.Tiers[0]
			if tier.InputTokensAbove != 272000 || tier.Input != tc.cost.Input*2 || tier.Output != tc.cost.Output*1.5 || tier.CacheRead != tc.cost.CacheRead*2 || tier.CacheWrite != tc.cost.CacheWrite*2 {
				t.Errorf("%s/%s tier = %#v", provider, tc.id, tier)
			}
		}
	}
	for _, id := range []string{"gpt-6-astra", "gpt-6-luna", "gpt-6-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol"} {
		if got := goai.GetModel(goai.ProviderAzureOpenAI, id); got == nil || got.ContextWindow != 1050000 {
			t.Errorf("azure %s context = %#v", id, got)
		}
	}
}

func messageTelemetryTool(name string) goai.Tool {
	return goai.Tool{Name: name, Description: name + " tool", Parameters: json.RawMessage(`{"type":"object"}`)}
}

// Mirrors the portable assertions in system-message-replay.test.ts through
// public transcript projection rather than upstream JavaScript utility types.
func TestSourceV170AIMessageTelemetrySystemReplay(t *testing.T) {
	ptr := func(s string) *string { return &s }
	first := messageTelemetryTool("first")
	second := messageTelemetryTool("second")
	messages := []goai.Message{
		{Role: goai.RoleSystem, Content: []goai.ContentBlock{{Type: "text", Text: "base"}}, Sections: map[string]*string{"a": ptr("<a>1</a>"), "b": ptr("<b>1</b>")}, ToolsAdded: []goai.Tool{first}, Timestamp: 10},
		{Role: goai.RoleUser, Content: []goai.ContentBlock{{Type: "text", Text: "hello"}}, Timestamp: 11},
		{Role: goai.RoleSystem, Content: []goai.ContentBlock{{Type: "text", Text: "also do this"}}, Timestamp: 12},
		{Role: goai.RoleAssistant, Content: []goai.ContentBlock{{Type: "text", Text: "ok"}}, Timestamp: 13},
		{Role: goai.RoleSystem, Sections: map[string]*string{"a": ptr("<a>2</a>"), "b": nil, "c": ptr("<c>1</c>")}, ToolsRemoved: []goai.ToolReference{{Name: "first"}}, ToolsAdded: []goai.Tool{second}, Timestamp: 14},
	}
	collapsed := goai.ResolveTranscript(&goai.Context{Messages: messages}, false)
	if len(collapsed.Messages) != 3 || collapsed.Messages[0].Role != goai.RoleSystem {
		t.Fatalf("collapsed roles = %#v", collapsed.Messages)
	}
	legacy := goai.ContextFromTranscript(collapsed)
	if legacy.SystemPrompt != "base\n\nalso do this\n\n<a>2</a>\n\n<c>1</c>" {
		t.Fatalf("prompt = %q", legacy.SystemPrompt)
	}
	if len(legacy.Tools) != 1 || !reflect.DeepEqual(legacy.Tools[0], second) || collapsed.Messages[0].Timestamp != 10 {
		t.Fatalf("replayed state = %#v / %#v", legacy.Tools, collapsed.Messages[0])
	}
	if got := goai.GetSystemMessageText(messages[0]); got != "base\n\n<a>1</a>\n\n<b>1</b>" {
		t.Fatalf("leading text = %q", got)
	}
	if got := goai.RenderSystemMessageText(messages[4]); got != "Updated system prompt section \"a\":\n\n<a>2</a>\n\nRemoved system prompt section \"b\".\n\nUpdated system prompt section \"c\":\n\n<c>1</c>" {
		t.Fatalf("rendered update = %q", got)
	}

	empty := []goai.Message{{Role: goai.RoleUser, Content: []goai.ContentBlock{{Type: "text", Text: "hi"}}, Timestamp: 1}}
	if got := goai.ContextFromTranscript(goai.ResolveTranscript(&goai.Context{Messages: empty}, false)); got.SystemPrompt != "" || !reflect.DeepEqual(got.Messages, empty) {
		t.Fatalf("empty replay = %#v", got)
	}
	legacyContext := &goai.Context{Messages: []goai.Message{{Role: goai.RoleUser, Content: []goai.ContentBlock{{Type: "text", Text: "hi"}}, Timestamp: 1}}}
	if got := goai.NormalizeContext(legacyContext).Messages; !reflect.DeepEqual(got, legacyContext.Messages) {
		t.Fatalf("empty normalization = %#v", got)
	}
	if got := goai.NormalizeContext(&goai.Context{SystemPrompt: "be brief", Tools: []goai.Tool{messageTelemetryTool("a")}, Messages: legacyContext.Messages}).Messages; len(got) != 2 || got[0].Role != goai.RoleSystem || goai.ContentText(got[0].Content) != "be brief" || len(got[0].ToolsAdded) != 1 || got[0].Timestamp != 0 {
		t.Fatalf("legacy normalization = %#v", got)
	}

	toolHistory := []goai.Message{
		{Role: goai.RoleSystem, ToolsAdded: []goai.Tool{messageTelemetryTool("a")}},
		{Role: goai.RoleSystem, ToolsRemoved: []goai.ToolReference{{Name: "a"}}},
		{Role: goai.RoleSystem, ToolsAdded: []goai.Tool{messageTelemetryTool("a")}},
	}
	if got := goai.ResolveTranscriptTools(toolHistory, goai.ToolSupportAdditions); got.FoldedSystemMessages != 3 || len(got.RequestTools) != 1 || !goai.HasNonAdditiveToolChanges(toolHistory) {
		t.Fatalf("tool replay = %#v", got)
	}

	base := goai.ToolSupportAdditions
	boundaryMessages := []goai.Message{
		{Role: goai.RoleSystem, ToolsAdded: []goai.Tool{{Name: "base_tool"}, {Name: "drop_tool"}}},
		{Role: goai.RoleSystem, ToolsRemoved: []goai.ToolReference{{Name: "drop_tool"}}},
		{Role: goai.RoleSystem, ToolsAdded: []goai.Tool{{Name: "drop_tool"}}},
		{Role: goai.RoleSystem, ToolsAdded: []goai.Tool{{Name: "late_tool", Description: "x"}}},
		{Role: goai.RoleSystem, ToolsAdded: []goai.Tool{{Name: "late_tool", Description: "y"}}},
	}
	if got := goai.ResolveTranscriptTools(boundaryMessages[:2], base); got.FoldedSystemMessages != 2 || !reflect.DeepEqual(got.RequestTools, []goai.Tool{{Name: "base_tool"}}) {
		t.Fatalf("boundary first = %#v", got)
	}
	if got := goai.ResolveTranscriptTools(boundaryMessages, base); got.FoldedSystemMessages != 5 || len(got.RequestTools) != 3 || got.RequestTools[2].Description != "y" {
		t.Fatalf("boundary last = %#v", got)
	}
	if got := goai.ResolveTranscriptTools(boundaryMessages, goai.ToolSupportChanges); got.FoldedSystemMessages != 0 || len(got.RequestTools) != 0 {
		t.Fatalf("changes = %#v", got)
	}
}

func TestSourceV170AIMessageTelemetryText(t *testing.T) {
	content := []goai.ContentBlock{
		{Type: "thinking", Thinking: "reasoning"},
		{Type: "text", Text: "first"},
		{Type: "toolCall", ID: "1", Name: "read"},
		{Type: "text", Text: "second"},
	}
	if got := goai.ContentText(content); got != "first\nsecond" {
		t.Fatalf("default = %q", got)
	}
	if got := goai.ContentText(content, ""); got != "firstsecond" {
		t.Fatalf("empty separator = %q", got)
	}
	if got := goai.ContentText("hello"); got != "hello" {
		t.Fatalf("string = %q", got)
	}
	toolContent := []goai.ContentBlock{{Type: "text", Text: "first"}, {Type: "image", Data: "...", MimeType: "image/png"}, {Type: "text", Text: "second"}}
	if got := goai.ContentText(toolContent, ""); got != "firstsecond" {
		t.Fatalf("tool result = %q", got)
	}
}

func TestSourceV170AIMessageTelemetryTransform(t *testing.T) {
	model := &goai.Model{ID: "claude-sonnet-4.6", Provider: goai.ProviderGitHubCopilot, Api: goai.ApiAnthropicMessages, Input: []string{"text"}}
	assistant := goai.Message{
		Role: goai.RoleAssistant, Provider: goai.ProviderGitHubCopilot, Api: goai.ApiOpenAIResponses, Model: "gpt-5", StopReason: goai.StopReasonToolUse,
		Content: []goai.ContentBlock{
			{Type: "toolCall", ID: "call_123", Name: "bash", Arguments: map[string]any{"command": "ls"}, ThoughtSignature: `{"type":"reasoning.encrypted"}`},
		},
	}
	messages := []goai.Message{{Role: goai.RoleUser, Content: []goai.ContentBlock{{Type: "text", Text: "run"}}}, assistant, {Role: goai.RoleToolResult, ToolCallID: "call_123", ToolName: "bash", Content: []goai.ContentBlock{{Type: "text", Text: "output"}}}}
	got := goai.TransformMessages(messages, model)
	if got[1].Content[0].ThoughtSignature != "" {
		t.Fatalf("cross-model thought signature survived: %#v", got[1].Content[0])
	}

	orphan := []goai.Message{{Role: goai.RoleUser}, assistant}
	got = goai.TransformMessages(orphan, model)
	if len(got) != 3 || got[2].Role != goai.RoleToolResult || got[2].ToolCallID != "call_123" || got[2].ToolName != "bash" || !got[2].IsError || goai.ContentText(got[2].Content) != "No result provided" {
		t.Fatalf("orphan transform = %#v", got)
	}

	kimi := &goai.Model{ID: "moonshotai/Kimi-K3", Provider: "sference", Api: goai.ApiOpenAICompletions, Input: []string{"text"}}
	foreign := goai.Message{Role: goai.RoleAssistant, Provider: "sference", Api: goai.ApiOpenAICompletions, Model: "zai-org/GLM-5.3", StopReason: goai.StopReasonToolUse, Content: []goai.ContentBlock{{Type: "thinking", Thinking: "secret", ThinkingSignature: "reasoning_content"}, {Type: "text", Text: "answer"}}}
	if got := goai.TransformMessages([]goai.Message{{Role: goai.RoleUser}, foreign, {Role: goai.RoleToolResult, ToolCallID: "call_1"}}, kimi); len(got[1].Content) != 1 || got[1].Content[0].Type != "text" || got[1].Content[0].Text != "answer" {
		t.Fatalf("foreign thinking = %#v", got[1].Content)
	}

	alternating := []goai.Message{{Role: goai.RoleUser}}
	for _, tc := range []struct{ model, text string }{{kimi.ID, "kimi 1"}, {"zai-org/GLM-5.3", "glm 1"}, {kimi.ID, "kimi 2"}, {"zai-org/GLM-5.3", "glm 2"}} {
		alternating = append(alternating, goai.Message{Role: goai.RoleAssistant, Provider: kimi.Provider, Api: kimi.Api, Model: tc.model, StopReason: goai.StopReasonStop, Content: []goai.ContentBlock{{Type: "thinking", Thinking: tc.text, ThinkingSignature: "reasoning_content"}, {Type: "text", Text: tc.text + " answer"}}})
	}
	transformed := goai.TransformMessages(alternating, kimi)
	for i, msg := range transformed {
		if msg.Role != goai.RoleAssistant {
			continue
		}
		wantThinking := msg.Model == kimi.ID
		if (len(msg.Content) == 2) != wantThinking {
			t.Fatalf("assistant %d content = %#v; model %q wantThinking=%v", i, msg.Content, msg.Model, wantThinking)
		}
	}
}

type v170TelemetryRecord struct {
	mu         sync.Mutex
	starts     []string
	startAttrs map[string]any
	endAttrs   map[string]any
	events     []map[string]any
	counters   []float64
	histograms []float64
	status     string
	errorName  string
	errorValue string
	ends       int
	child      *goai.TelemetrySpan
}

func newV170TelemetryRecord() (*v170TelemetryRecord, *goai.TelemetrySpan) {
	r := &v170TelemetryRecord{}
	r.child = &goai.TelemetrySpan{
		SetAttributes: func(a map[string]any) { r.mu.Lock(); r.endAttrs = a; r.mu.Unlock() },
		AddEvent: func(name string, a map[string]any) {
			r.mu.Lock()
			a["name"] = name
			r.events = append(r.events, a)
			r.mu.Unlock()
		},
		SetStatus: func(status, name, message string) {
			r.mu.Lock()
			r.status, r.errorName, r.errorValue = status, name, message
			r.mu.Unlock()
		},
		End: func() { r.mu.Lock(); r.ends++; r.mu.Unlock() },
	}
	root := &goai.TelemetrySpan{StartSpan: func(name string, attrs map[string]any) *goai.TelemetrySpan {
		r.mu.Lock()
		r.starts = append(r.starts, name)
		r.startAttrs = attrs
		r.mu.Unlock()
		return r.child
	}, Metrics: &goai.TelemetryMetrics{
		Counter: func(_ string, value float64, _ map[string]any) {
			r.mu.Lock()
			r.counters = append(r.counters, value)
			r.mu.Unlock()
		},
		Histogram: func(_ string, value float64, _ map[string]any, _ *goai.TelemetrySpan) {
			r.mu.Lock()
			r.histograms = append(r.histograms, value)
			r.mu.Unlock()
		},
	}}
	return r, root
}

func v170RegisterTelemetryProvider(t *testing.T, events []goai.Event, observed *[]*goai.TelemetrySpan) *goai.Model {
	t.Helper()
	api := goai.Api("v170-telemetry-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()))
	stream := func(_ context.Context, _ *goai.Model, _ *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
		if observed != nil && opts != nil {
			*observed = append(*observed, opts.Telemetry)
		}
		ch := make(chan goai.Event, len(events))
		for _, event := range events {
			ch <- event
		}
		close(ch)
		return ch
	}
	goai.RegisterApi(&goai.ApiProvider{Api: api, Stream: stream, StreamSimple: stream, FetchDeferred: func(ctx context.Context, model *goai.Model, _ goai.DeferredHandle, opts *goai.StreamOptions) <-chan goai.Event {
		return stream(ctx, model, nil, opts)
	}})
	t.Cleanup(func() { goai.UnregisterApi(api) })
	return &goai.Model{ID: "model", Name: "Model", Api: api, Provider: "test", Reasoning: true, Input: []string{"text"}, Cost: goai.ModelCost{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4}}
}

func TestSourceV170AIMessageTelemetryTelemetry(t *testing.T) {
	terminal := &goai.Message{Role: goai.RoleAssistant, Api: "telemetry-test", Provider: "test", Model: "model", ResponseID: "response", StopReason: goai.StopReasonStop, Usage: &goai.Usage{Input: 11, Output: 22, CacheRead: 33, CacheWrite: 44, Cost: goai.CostBreakdown{Total: 1}}}
	arguments := `{"value":"argument-secret"}`
	events := []goai.Event{
		&goai.StartEvent{Partial: terminal},
		&goai.TextEndEvent{ContentIndex: 0, Content: "text-secret"},
		&goai.ThinkingEndEvent{ContentIndex: 1, Content: "thinking-secret"},
		&goai.ToolCallDeltaEvent{ContentIndex: 2, Delta: arguments[:10]},
		&goai.ToolCallDeltaEvent{ContentIndex: 2, Delta: arguments[10:]},
		&goai.ToolCallEndEvent{ContentIndex: 2, ToolCall: goai.ToolCall{ID: "call-secret", Name: "lookup", Arguments: map[string]any{"value": "argument-secret"}}},
		&goai.DoneEvent{Reason: goai.StopReasonStop, Message: terminal},
	}
	for _, mode := range []string{"stream", "streamSimple", "deferred"} {
		t.Run(mode, func(t *testing.T) {
			r, root := newV170TelemetryRecord()
			var observed []*goai.TelemetrySpan
			model := v170RegisterTelemetryProvider(t, events, &observed)
			reasoning := goai.ThinkingLevel(v170ThinkingHigh)
			var got *goai.Message
			var err error
			if mode == "deferred" {
				got, err = goai.FetchDeferred(t.Context(), model, goai.DeferredHandle{ID: "deferred-secret"}, &goai.StreamOptions{Telemetry: root})
			} else {
				for event := range goai.Stream(t.Context(), model, &goai.Context{}, &goai.StreamOptions{Telemetry: root, Reasoning: &reasoning}) {
					if done, ok := event.(*goai.DoneEvent); ok {
						got = done.Message
					}
				}
			}
			if err != nil || got != terminal || len(observed) != 1 || observed[0] != root {
				t.Fatalf("result=%#v err=%v observed=%#v", got, err, observed)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(r.starts) != 1 || r.starts[0] != map[bool]string{true: "pi.ai.poll", false: "pi.ai.request"}[mode == "deferred"] || r.ends != 1 {
				t.Fatalf("record = %#v", r)
			}
			if r.endAttrs["usage.input"] != 11 || r.endAttrs["usage.output"] != 22 || r.endAttrs["usage.cache_read"] != 33 || r.endAttrs["usage.cache_write"] != 44 || r.endAttrs["cost.total"] != float64(1) || r.endAttrs["response.id"] != "response" {
				t.Fatalf("end attrs = %#v", r.endAttrs)
			}
			if len(r.events) != 4 || r.events[0]["name"] != "pi.ai.first_chunk" || r.events[1]["chars"] != 11 || r.events[2]["chars"] != 15 || r.events[3]["chars"] != len(arguments) || r.events[3]["tool"] != "lookup" {
				t.Fatalf("events = %#v; arg len=%d", r.events, len(arguments))
			}
			private, _ := json.Marshal([]any{r.startAttrs, r.endAttrs, r.events})
			for _, secret := range []string{"text-secret", "thinking-secret", "argument-secret", "call-secret", "deferred-secret"} {
				if strings.Contains(string(private), secret) {
					t.Fatalf("telemetry leaked %q in %s", secret, private)
				}
			}
			if !reflect.DeepEqual(r.counters, []float64{11, 22, 33, 44, 1}) || len(r.histograms) != 2 {
				t.Fatalf("metrics counters=%v histograms=%v", r.counters, r.histograms)
			}
		})
	}

	for _, stop := range []goai.StopReason{goai.StopReasonPending, goai.StopReasonDeferred, goai.StopReasonStop, goai.StopReasonError, goai.StopReasonAborted} {
		t.Run("poll-"+string(stop), func(t *testing.T) {
			result := &goai.Message{StopReason: stop, ErrorMessage: strings.Repeat("x", 600) + "discarded-tail", Usage: &goai.Usage{Input: 1}}
			providerEvent := goai.Event(&goai.DoneEvent{Reason: stop, Message: result})
			if stop == goai.StopReasonError || stop == goai.StopReasonAborted {
				providerEvent = &goai.ErrorEvent{Reason: stop, Error: result}
			}
			model := v170RegisterTelemetryProvider(t, []goai.Event{providerEvent}, nil)
			r, root := newV170TelemetryRecord()
			got, err := goai.FetchDeferred(t.Context(), model, goai.DeferredHandle{}, &goai.StreamOptions{Telemetry: root})
			if err != nil || got != result {
				t.Fatalf("got=%#v err=%v", got, err)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			wantCounters := 5
			if stop == goai.StopReasonPending || stop == goai.StopReasonDeferred {
				wantCounters = 0
			}
			if len(r.counters) != wantCounters || (stop == goai.StopReasonError && (r.status != "error" || r.errorName != "provider_error" || r.errorValue != strings.Repeat("x", 500))) || strings.Contains(r.errorValue, "discarded-tail") {
				t.Fatalf("stop=%s record=%#v", stop, r)
			}
		})
	}

	t.Run("setup-failure", func(t *testing.T) {
		r, root := newV170TelemetryRecord()
		model := &goai.Model{ID: "missing", Provider: "test", Api: "missing-v170-api"}
		for range goai.Stream(t.Context(), model, &goai.Context{}, &goai.StreamOptions{Telemetry: root}) {
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.ends != 1 || r.status != "error" || r.errorName != "provider_error" || !strings.Contains(r.errorValue, "no provider registered") {
			t.Fatalf("setup telemetry = %#v", r)
		}
	})
}

func TestSourceV170AIMessageTelemetryTypeSafe(t *testing.T) {
	wireAnswers := map[string]any{
		"category":     map[string]any{"type": "choice", "choice": "success", "probabilities": map[string]any{"success": .9, "failure": .1}, "confidence": .8},
		"satisfaction": map[string]any{"type": "score", "score": 2, "confidence": .7},
		"approved":     map[string]any{"type": "noul", "noul": .95},
	}
	classCtx := goai.ClassifierContext{
		State: map[string]any{"text": "The deployment succeeded, thank you."},
		Questions: map[string]goai.ClassifierQuestion{
			"category":     {Type: "choice", Instructions: "Classify the message", Criteria: map[string]string{"success": "Successful", "failure": "Failed"}},
			"satisfaction": {Type: "score", Instructions: "Score satisfaction", Criteria: []string{"low", "neutral", "high"}},
			"approved":     {Type: "bool", Instructions: "Does the user approve?", Criteria: goai.ClassifierBoolCriteria{True: "Approval", False: "No approval"}},
		},
	}
	var requests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		data, _ := io.ReadAll(req.Body)
		var body map[string]any
		_ = json.Unmarshal(data, &body)
		requests = append(requests, body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": wireAnswers, "usage": map[string]any{"input_tokens": 308, "output_tokens": 23}})
	}))
	defer server.Close()
	model := &goai.ClassifierModel{ID: "jev-latest", Name: "Jev", Api: goai.ClassifierApiTypeSafeSystemOne, Provider: goai.ClassifierProviderTypeSafe, BaseURL: server.URL, Input: []string{"text"}, Cost: goai.ModelCost{Input: .042}}
	zero := 0
	result, err := goai.Classify(model, classCtx, &goai.ClassifierOptions{Context: t.Context(), APIKey: "secret", MaxRetriesOverride: &zero, HTTPClient: server.Client()})
	if err != nil || result.StopReason != goai.StopReasonStop || result.Usage == nil || result.Usage.Input != 308 || result.Usage.Output != 23 || result.Usage.TotalTokens != 331 {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	if answer := result.Answers["approved"]; answer.Type != "bool" || answer.Probability != .95 {
		t.Fatalf("approved = %#v", answer)
	}
	if answer := result.Answers["category"]; answer.Type != "choice" || answer.Choice != "success" {
		t.Fatalf("category = %#v", answer)
	}
	if answer := result.Answers["satisfaction"]; answer.Type != "score" || answer.Score != 2 || answer.Confidence != .7 {
		t.Fatalf("satisfaction = %#v", answer)
	}
	if len(requests) != 1 || requests[0]["model"] != "jev-latest" {
		t.Fatalf("requests = %#v", requests)
	}
	questions := requests[0]["questions"].(map[string]any)
	if questions["approved"].(map[string]any)["type"] != "noul" {
		t.Fatalf("questions = %#v", questions)
	}
	if got := requests[0]["temperature"]; got != nil {
		t.Fatalf("temperature = %#v", got)
	}
}
