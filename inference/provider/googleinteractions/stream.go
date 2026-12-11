package googleinteractions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/internal/jsonparse"
	"github.com/rcarmo/go-ai/transports/sse"
)

type stepEvent struct {
	Type  string `json:"event_type"`
	Index int    `json:"index"`
	Step  struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		Name      string `json:"name"`
		Signature string `json:"signature"`
	} `json:"step"`
	Delta struct {
		Type      string `json:"type"`
		Text      string `json:"text"`
		Signature string `json:"signature"`
		Arguments string `json:"arguments"`
		Content   struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"delta"`
	Interaction struct {
		ID     string            `json:"id"`
		Status string            `json:"status"`
		Usage  *interactionUsage `json:"usage"`
	} `json:"interaction"`
	Error struct {
		Message *string `json:"message"`
	} `json:"error"`
}

type interactionUsage struct {
	Input   int `json:"total_input_tokens"`
	Cached  int `json:"total_cached_tokens"`
	Output  int `json:"total_output_tokens"`
	Thought int `json:"total_thought_tokens"`
	Total   int `json:"total_tokens"`
}

type openStep struct {
	index int
	args  *jsonparse.ToolCallArgumentsStream
}

type stepConverter struct {
	model *goai.Model
	msg   *goai.Message
	open  map[int]openStep
	send  func(goai.Event)
}

func processStream(ctx context.Context, body io.Reader, model *goai.Model, opts *goai.StreamOptions, msg *goai.Message, send func(goai.Event)) error {
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := stepConverter{model: model, msg: msg, open: make(map[int]openStep), send: send}
	for frame := range sse.ParseContext(streamCtx, body) {
		if frame.Event == sse.EventError {
			return errors.New(frame.Data)
		}
		if frame.Data == "" || frame.Data == "[DONE]" {
			continue
		}
		data := []byte(frame.Data)
		if opts.OnProviderStreamEvent != nil {
			var raw map[string]any
			if err := json.Unmarshal(data, &raw); err != nil {
				return err
			}
			if err := opts.OnProviderStreamEvent(raw, model); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		var ev stepEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return err
		}
		switch ev.Type {
		case "step.start":
			c.start(ev)
		case "step.delta":
			c.delta(ev)
		case "step.stop":
			c.stop(ev.Index)
		case "error":
			if ev.Error.Message != nil {
				return errors.New(*ev.Error.Message)
			}
			//lint:ignore ST1005 Keep the pinned SSE error diagnostic.
			return errors.New("Google stream error")
		case "interaction.completed":
			if ev.Interaction.Status == "" {
				continue
			}
			return c.complete(ev)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	//lint:ignore ST1005 Keep the pinned interrupted-stream diagnostic.
	return errors.New("Google stream ended before interaction.completed")
}

func (c *stepConverter) start(ev stepEvent) {
	i := len(c.msg.Content)
	step := openStep{index: i}
	var block goai.ContentBlock
	var e goai.Event
	switch ev.Step.Type {
	case "thought":
		block = goai.ContentBlock{Type: "thinking", ThinkingSignature: ev.Step.Signature}
		e = &goai.ThinkingStartEvent{ContentIndex: i, Partial: c.msg}
	case "model_output":
		block = goai.ContentBlock{Type: "text"}
		e = &goai.TextStartEvent{ContentIndex: i, Partial: c.msg}
	case "function_call":
		block = goai.ContentBlock{Type: "toolCall", ID: ev.Step.ID, Name: ev.Step.Name, Arguments: map[string]any{}}
		step.args = new(jsonparse.ToolCallArgumentsStream)
		e = &goai.ToolCallStartEvent{ContentIndex: i, Partial: c.msg}
	default:
		return // The adapter does not request server-side tool steps.
	}
	c.msg.Content = append(c.msg.Content, block)
	c.open[ev.Index] = step
	c.send(e)
}

func (c *stepConverter) delta(ev stepEvent) {
	step, ok := c.open[ev.Index]
	if !ok {
		return
	}
	i := step.index
	block := &c.msg.Content[i]
	d := ev.Delta
	switch {
	case block.Type == "text" && d.Type == "text":
		block.Text += d.Text
		c.send(&goai.TextDeltaEvent{ContentIndex: i, Delta: d.Text, Partial: c.msg})
	case block.Type == "thinking" && d.Type == "thought_summary" && d.Content.Type == "text" && d.Content.Text != "":
		block.Thinking += d.Content.Text
		c.send(&goai.ThinkingDeltaEvent{ContentIndex: i, Delta: d.Content.Text, Partial: c.msg})
	case block.Type == "thinking" && d.Type == "thought_signature":
		block.ThinkingSignature += d.Signature
	case step.args != nil && d.Type == "arguments_delta" && d.Arguments != "":
		block.SetStreamingArguments(step.args.Append(d.Arguments), "")
		c.send(&goai.ToolCallDeltaEvent{ContentIndex: i, Delta: d.Arguments, Partial: c.msg})
	}
}

func (c *stepConverter) stop(index int) {
	step, ok := c.open[index]
	if !ok {
		return
	}
	delete(c.open, index)
	i := step.index
	block := &c.msg.Content[i]
	switch block.Type {
	case "text":
		c.send(&goai.TextEndEvent{ContentIndex: i, Content: block.Text, Partial: c.msg})
	case "thinking":
		c.send(&goai.ThinkingEndEvent{ContentIndex: i, Content: block.Thinking, Partial: c.msg})
	case "toolCall":
		args, diagnostic := step.args.Finish()
		block.SetStreamingArguments(args, diagnostic)
		call := goai.ToolCall{Type: "toolCall", ID: block.ID, Name: block.Name}
		call.SetStreamingArguments(args, diagnostic)
		c.send(&goai.ToolCallEndEvent{ContentIndex: i, ToolCall: call, Partial: c.msg})
	}
}

func (c *stepConverter) complete(ev stepEvent) error {
	c.msg.ResponseID = ev.Interaction.ID
	if u := ev.Interaction.Usage; u != nil {
		if min(u.Input, u.Cached, u.Output, u.Thought, u.Total) < 0 || u.Output > math.MaxInt-u.Thought {
			return errors.New("invalid Google interaction usage")
		}
		c.msg.Usage = &goai.Usage{Input: u.Input - u.Cached, Output: u.Output + u.Thought, CacheRead: u.Cached, Reasoning: u.Thought, ReasoningSet: true, TotalTokens: u.Total}
		goai.CalculateCost(c.model, c.msg.Usage)
	}
	c.msg.RawStopReason = ev.Interaction.Status
	switch ev.Interaction.Status {
	case "completed":
		c.msg.StopReason = goai.StopReasonStop
	case "requires_action":
		c.msg.StopReason = goai.StopReasonToolUse
	case "incomplete":
		c.msg.StopReason = goai.StopReasonLength
	default:
		//lint:ignore ST1005 Keep the pinned interaction status diagnostic.
		return fmt.Errorf("Interaction ended with status %s", ev.Interaction.Status)
	}
	return nil
}
