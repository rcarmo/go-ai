package googleinteractions

import (
	"encoding/json"
	"fmt"
	"strings"

	goai "github.com/rcarmo/go-ai"
)

const skipThoughtSignature = "skip_thought_signature_validator"

type wireObject = map[string]any

func buildRequest(model *goai.Model, ctx *goai.Context, opts *goai.StreamOptions, simple bool) (wireObject, error) {
	normalized := goai.ResolveContext(ctx, false)
	payload := wireObject{"model": model.ID, "store": false, "stream": true, "input": convertMessages(goai.TransformMessages(normalized.Messages, model))}
	if normalized.SystemPrompt != "" {
		payload["system_instruction"] = normalized.SystemPrompt
	}
	gen := wireObject{}
	thinking := opts.GoogleThinkingLevel
	maxTokens := opts.MaxTokens
	if simple && opts.Reasoning != nil {
		maxTokens = goai.ClampStreamMaxTokensPtr(model, ctx, opts)
		level := goai.ClampThinkingLevel(model, goai.ModelThinkingLevel(*opts.Reasoning))
		thinking = ""
		if level != goai.ThinkingOff {
			mapped, _ := goai.MapThinkingLevel(model, level)
			thinking = strings.ToLower(mapped)
		}
	}
	switch thinking {
	case "":
	case "minimal", "low", "medium", "high", "xhigh":
		gen["thinking_level"] = thinking
		gen["thinking_summaries"] = "auto"
	default:
		return nil, fmt.Errorf("unsupported Google thinking level %q for %s/%s", thinking, model.Provider, model.ID)
	}
	if maxTokens != nil {
		gen["max_output_tokens"] = *maxTokens
	}
	if len(normalized.Tools) > 0 {
		tools := make([]wireObject, 0, len(normalized.Tools))
		for _, tool := range normalized.Tools {
			params, err := goai.JSONSchemaToolParameters(tool, false)
			if err != nil {
				return nil, err
			}
			tools = append(tools, wireObject{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": json.RawMessage(params)})
		}
		payload["tools"] = tools
		switch opts.ToolChoice {
		case goai.ToolChoiceAuto, goai.ToolChoiceNone:
			gen["tool_choice"] = opts.ToolChoice
		case goai.ToolChoiceRequired, "any":
			gen["tool_choice"] = "any"
		}
	}
	if len(gen) > 0 {
		payload["generation_config"] = gen
	}
	return payload, nil
}

func convertMessages(messages []goai.Message) []wireObject {
	steps := make([]wireObject, 0, len(messages))
	for _, msg := range messages {
		switch msg.Role {
		case goai.RoleUser:
			content := make([]wireObject, 0, len(msg.Content))
			for _, block := range msg.Content {
				switch block.Type {
				case "text":
					content = append(content, wireText(block.Text))
				case "image":
					content = append(content, wireImage(block))
				}
			}
			if len(content) > 0 {
				steps = append(steps, wireObject{"type": "user_input", "content": content})
			}
		case goai.RoleAssistant:
			signed := false
			for _, block := range msg.Content {
				switch block.Type {
				case "thinking":
					step := wireObject{"type": "thought"}
					if block.ThinkingSignature != "" {
						step["signature"] = block.ThinkingSignature
						signed = true
					}
					if strings.TrimSpace(block.Thinking) != "" {
						step["summary"] = []wireObject{wireText(block.Thinking)}
					}
					steps = append(steps, step)
				case "text":
					if block.Text == "" {
						continue
					}
					if len(steps) > 0 && steps[len(steps)-1]["type"] == "model_output" {
						previous := steps[len(steps)-1]
						previous["content"] = append(previous["content"].([]wireObject), wireText(block.Text))
					} else {
						steps = append(steps, wireObject{"type": "model_output", "content": []wireObject{wireText(block.Text)}})
					}
				case "toolCall":
					if !signed {
						steps = append(steps, wireObject{"type": "thought", "signature": skipThoughtSignature})
						signed = true
					}
					args := block.Arguments
					if args == nil {
						args = map[string]any{}
					}
					steps = append(steps, wireObject{"type": "function_call", "id": block.ID, "name": block.Name, "arguments": args})
				}
			}
		case goai.RoleToolResult:
			var text []string
			var images []wireObject
			for _, block := range msg.Content {
				switch block.Type {
				case "text":
					text = append(text, block.Text)
				case "image":
					images = append(images, wireImage(block))
				}
			}
			joined := strings.Join(text, "\n")
			var result any = joined
			if len(images) > 0 {
				if joined != "" {
					images = append([]wireObject{wireText(joined)}, images...)
				}
				result = images
			}
			step := wireObject{"type": "function_result", "call_id": msg.ToolCallID, "name": msg.ToolName, "result": result}
			if msg.IsError {
				step["is_error"] = true
			}
			steps = append(steps, step)
		}
	}
	return steps
}

func wireText(text string) wireObject { return wireObject{"type": "text", "text": text} }
func wireImage(b goai.ContentBlock) wireObject {
	return wireObject{"type": "image", "mime_type": b.MimeType, "data": b.Data}
}
