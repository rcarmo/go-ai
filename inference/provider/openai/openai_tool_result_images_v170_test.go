package openai

import (
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func TestSourceV170OpenAICompletionsBatchesToolResultImages(t *testing.T) {
	model := &goai.Model{ID: "gpt-4o-mini", Provider: goai.ProviderOpenAI, Api: goai.ApiOpenAICompletions, BaseURL: "https://api.openai.com/v1", Input: []string{"text", "image"}}
	assistant := goai.Message{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, StopReason: goai.StopReasonToolUse,
		Usage: &goai.Usage{}, Content: []goai.ContentBlock{
			{Type: "toolCall", ID: "tool-1", Name: "read", Arguments: map[string]any{"path": "img-1.png"}},
			{Type: "toolCall", ID: "tool-2", Name: "read", Arguments: map[string]any{"path": "img-2.png"}},
		}}
	toolResult := func(id string) goai.Message {
		return goai.Message{Role: goai.RoleToolResult, ToolCallID: id, ToolName: "read", Content: []goai.ContentBlock{
			{Type: "text", Text: "Read image file [image/png]"},
			{Type: "image", Data: "ZmFrZQ==", MimeType: "image/png"},
		}}
	}
	ctx := &goai.Context{Messages: []goai.Message{goai.UserMessage("Read the images"), assistant, toolResult("tool-1"), toolResult("tool-2")}}
	messages := convertMessages(model, ctx, &goai.OpenAICompletionsCompat{})
	roles := make([]string, len(messages))
	for i := range messages {
		roles[i] = messages[i].Role
	}
	wantRoles := []string{"user", "assistant", "tool", "tool", "user"}
	if len(roles) != len(wantRoles) {
		t.Fatalf("roles=%v, want %v", roles, wantRoles)
	}
	for i := range roles {
		if roles[i] != wantRoles[i] {
			t.Fatalf("roles=%v, want %v", roles, wantRoles)
		}
	}
	last := messages[len(messages)-1]
	parts, ok := last.Content.([]contentPart)
	if last.Role != "user" || !ok {
		t.Fatalf("image message=%#v", last)
	}
	images := 0
	for _, part := range parts {
		if part.Type == "image_url" {
			images++
		}
	}
	if images != 2 {
		t.Fatalf("image parts=%d, want 2 (%#v)", images, parts)
	}
}
