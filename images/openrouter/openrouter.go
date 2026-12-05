package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/images"
	"github.com/rcarmo/go-ai/internal/openroutercost"
)

type imageRoute struct {
	path  string
	build func(*images.ImagesModel, images.ImagesContext, *images.ImagesOptions) (map[string]any, error)
	parse func(map[string]any, *images.ImagesModel, *images.AssistantImages)
}

// GenerateImagesOpenRouter uses OpenRouter's dedicated images endpoint.
func GenerateImagesOpenRouter(model *images.ImagesModel, ictx images.ImagesContext, opts *images.ImagesOptions) (*images.AssistantImages, error) {
	return generateImages(model, ictx, opts, imageRoute{"/images", buildDirectImagesPayload, parseDirectImagesResponse})
}

// GenerateImagesOpenRouterChat uses chat completions with image modalities.
func GenerateImagesOpenRouterChat(model *images.ImagesModel, ictx images.ImagesContext, opts *images.ImagesOptions) (*images.AssistantImages, error) {
	return generateImages(model, ictx, opts, imageRoute{"/chat/completions", buildChatImagesPayload, parseChatImagesResponse})
}

func generateImages(model *images.ImagesModel, ictx images.ImagesContext, opts *images.ImagesOptions, route imageRoute) (*images.AssistantImages, error) {
	out := &images.AssistantImages{Api: model.Api, Provider: model.Provider, Model: model.ID, Output: []images.ImageOutput{}, StopReason: goai.StopReasonStop, Timestamp: time.Now().UnixMilli()}
	apiKey := ""
	if opts != nil {
		apiKey = opts.APIKey
	}
	if apiKey == "" {
		var env goai.ProviderEnv
		if opts != nil {
			env = opts.Env
		}
		apiKey = goai.GetEnvAPIKeyWithEnv(goai.Provider(model.Provider), env)
	}
	if apiKey == "" {
		out.StopReason = goai.StopReasonError
		out.ErrorMessage = fmt.Sprintf("No API key for provider: %s", model.Provider)
		return out, nil
	}

	payload, err := route.build(model, ictx, opts)
	if err != nil {
		out.StopReason = goai.StopReasonError
		out.ErrorMessage = err.Error()
		return out, nil
	}
	if opts != nil {
		if opts.OnPayloadWithTelemetry != nil {
			next, err := opts.OnPayloadWithTelemetry(payload, model, opts.Telemetry)
			if err != nil {
				out.StopReason = goai.StopReasonError
				out.ErrorMessage = err.Error()
				return out, nil
			}
			if next != nil {
				payload = next
			}
		}
		if opts.OnPayload != nil {
			next, err := opts.OnPayload(payload, model)
			if err != nil {
				out.StopReason = goai.StopReasonError
				out.ErrorMessage = err.Error()
				return out, nil
			}
			if next != nil {
				payload = next
			}
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		out.StopReason = goai.StopReasonError
		out.ErrorMessage = err.Error()
		return out, nil
	}

	client := http.DefaultClient
	if opts != nil && opts.HTTPClient != nil {
		client = opts.HTTPClient
	}
	ctx := context.Background()
	if opts != nil {
		if opts.Signal != nil {
			ctx = opts.Signal
		}
		if opts.Context != nil {
			ctx = opts.Context
		}
	}
	if ctx.Err() != nil {
		out.StopReason = goai.StopReasonAborted
		out.ErrorMessage = imageContextErrorMessage(ctx.Err())
		return out, nil
	}
	if timeout := imageTimeout(opts); timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	maxRetries := 0
	if opts != nil && opts.MaxRetries > 0 {
		maxRetries = opts.MaxRetries
	}
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if ctx.Err() != nil {
			out.StopReason = goai.StopReasonAborted
			out.ErrorMessage = imageContextErrorMessage(ctx.Err())
			return out, nil
		}
		result, retryAfter, retry, err := doOpenRouterImageRequest(ctx, client, model, opts, apiKey, body, route)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if !retry || attempt == maxRetries {
			break
		}
		delay := imageRetryDelay(attempt+1, opts)
		if retryAfter > delay {
			delay = capImageRetryDelay(retryAfter, opts)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			out.StopReason = goai.StopReasonAborted
			out.ErrorMessage = imageContextErrorMessage(ctx.Err())
			return out, nil
		case <-timer.C:
		}
	}
	if ctx.Err() != nil {
		out.StopReason = goai.StopReasonAborted
		out.ErrorMessage = imageContextErrorMessage(ctx.Err())
	} else {
		out.StopReason = goai.StopReasonError
		if lastErr == nil {
			lastErr = fmt.Errorf("unknown image generation failure")
		}
		out.ErrorMessage = lastErr.Error()
	}
	return out, nil
}

func buildChatImagesPayload(model *images.ImagesModel, ictx images.ImagesContext, opts *images.ImagesOptions) (map[string]any, error) {
	content := make([]any, 0, len(ictx.Input))
	for _, in := range ictx.Input {
		if in.Type == "text" {
			content = append(content, map[string]any{"type": "text", "text": goai.SanitizeSurrogates(in.Text)})
			continue
		}
		// Upstream treats every non-text image input block as an image_url.
		content = append(content, imageURLInput(in))
	}
	modes := []string{"image"}
	for _, o := range model.Output {
		if o == "text" {
			modes = append(modes, "text")
			break
		}
	}
	payload := map[string]any{
		"model":      model.ID,
		"messages":   []any{map[string]any{"role": "user", "content": content}},
		"stream":     false,
		"modalities": modes,
	}
	if opts != nil {
		config := map[string]string{}
		if opts.AspectRatio != nil && *opts.AspectRatio != "" {
			config["aspect_ratio"] = *opts.AspectRatio
		}
		if opts.Size != nil && *opts.Size != "" {
			config["image_size"] = *opts.Size
		}
		if len(config) != 0 {
			payload["image_config"] = config
		}
	}
	return payload, nil
}

func doOpenRouterImageRequest(ctx context.Context, client *http.Client, model *images.ImagesModel, opts *images.ImagesOptions, apiKey string, body []byte, route imageRoute) (*images.AssistantImages, time.Duration, bool, error) {
	out := &images.AssistantImages{Api: model.Api, Provider: model.Provider, Model: model.ID, Output: []images.ImageOutput{}, StopReason: goai.StopReasonStop, Timestamp: time.Now().UnixMilli()}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(model.BaseURL, "/")+route.path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, false, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	var identity *goai.ClientIdentity
	if opts != nil {
		identity = opts.Identity
	}
	goai.ApplyDefaultHeaders(req.Header, goai.GetIdentityHeaders(goai.ClientIdentityTarget{Provider: string(model.Provider), BaseURL: model.BaseURL}, identity))
	for k, v := range model.Headers {
		req.Header.Set(k, v)
	}
	if opts != nil {
		goai.ApplyHeaders(req.Header, opts.Headers)
		goai.SuppressHeaders(req.Header, opts.SuppressHeaders)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, false, err
		}
		return nil, 0, true, err
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, retryAfter(resp.Header), true, fmt.Errorf("reading openrouter images response body (status %d): %w", resp.StatusCode, readErr)
	}
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		if err := invokeImagesOnResponse(opts, images.ImagesResponseMetadata{Status: resp.StatusCode, Headers: headersToMap(resp.Header)}, model); err != nil {
			return nil, 0, false, err
		}
		return nil, retryAfter(resp.Header), true, fmt.Errorf("openrouter images request failed: status %d: %s", resp.StatusCode, string(raw))
	}
	if err := invokeImagesOnResponse(opts, images.ImagesResponseMetadata{Status: resp.StatusCode, Headers: headersToMap(resp.Header)}, model); err != nil {
		return nil, 0, false, err
	}
	if resp.StatusCode >= 300 {
		out.StopReason = goai.StopReasonError
		out.ErrorMessage = fmt.Sprintf("%d: %s", resp.StatusCode, string(raw))
		return out, 0, false, nil
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, 0, false, err
	}
	if response, ok := decoded.(map[string]any); ok {
		route.parse(response, model, out)
	} else {
		failImageResult(out, "Provider returned an unexpected response")
	}
	return out, 0, false, nil
}

func parseChatImagesResponse(decoded map[string]any, model *images.ImagesModel, out *images.AssistantImages) {
	if id, ok := decoded["id"].(string); ok {
		out.ResponseID = id
	}
	if usage, ok := decoded["usage"].(map[string]any); ok {
		out.Usage = parseOpenRouterImageUsage(usage, model, false)
	}
	choices, _ := decoded["choices"].([]any)
	var c map[string]any
	if len(choices) != 0 {
		c, _ = choices[0].(map[string]any)
	}
	topError := imageChoiceError(decoded["error"])
	if c == nil {
		out.StopReason = goai.StopReasonError
		out.ErrorMessage = topError
		if out.ErrorMessage == "" {
			out.ErrorMessage = "Provider returned no choices"
		}
		return
	}
	choiceError := imageChoiceError(c["error"])
	if choiceError == "" {
		choiceError = topError
	}
	if choiceError != "" {
		out.StopReason, out.ErrorMessage = goai.StopReasonError, choiceError
		return
	}
	if finish, _ := c["finish_reason"].(string); finish != "" && finish != "stop" && finish != "end" {
		out.StopReason = goai.StopReasonError
		out.ErrorMessage = "Provider finish_reason: " + finish
		if native, _ := c["native_finish_reason"].(string); native != "" && native != finish {
			out.ErrorMessage += " (native_finish_reason: " + native + ")"
		}
		return
	}
	msg, ok := c["message"].(map[string]any)
	if !ok {
		return
	}
	if txt, ok := msg["content"].(string); ok && txt != "" {
		out.Output = append(out.Output, images.ImageOutput{Type: "text", Text: txt})
	}
	imgs, ok := msg["images"].([]any)
	if !ok {
		return
	}
	for _, it := range imgs {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		var u string
		if uu, ok := m["image_url"].(map[string]any); ok {
			u, _ = uu["url"].(string)
		} else {
			u, _ = m["image_url"].(string)
		}
		if inline, ok := parseImageDataURL(u); ok {
			out.Output = append(out.Output, inline)
		}
	}
}

func failImageResult(out *images.AssistantImages, message string) {
	out.StopReason, out.ErrorMessage = goai.StopReasonError, message
}

func imageURLInput(in images.ImageInput) map[string]any {
	return map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + in.MimeType + ";base64," + in.Data}}
}

func parseImageDataURL(url string) (images.ImageOutput, bool) {
	value, ok := strings.CutPrefix(url, "data:")
	mime, data, separated := strings.Cut(value, ";base64,")
	if !ok || !separated || mime == "" || data == "" || strings.Contains(mime, ";") || strings.ContainsAny(data, "\r\n") {
		return images.ImageOutput{}, false
	}
	return images.ImageOutput{Type: "image", MimeType: mime, Data: data}, true
}

func imageChoiceError(value any) string {
	detail, _ := value.(map[string]any)
	if message, _ := detail["message"].(string); strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message)
	}
	switch value := detail["code"].(type) {
	case string:
		if code := strings.TrimSpace(value); code != "" {
			return "Provider error (" + code + ")"
		}
	case float64:
		return "Provider error (" + strconv.FormatFloat(value, 'f', -1, 64) + ")"
	}
	return ""
}

func parseOpenRouterImageUsage(raw map[string]any, model *images.ImagesModel, direct bool) *goai.Usage {
	prompt := nonnegativeTokenCount(raw["prompt_tokens"])
	completion := nonnegativeTokenCount(raw["completion_tokens"])
	cached, cacheWrite := 0, 0
	if details, ok := raw["prompt_tokens_details"].(map[string]any); ok {
		cached = nonnegativeTokenCount(details["cached_tokens"])
		cacheWrite = nonnegativeTokenCount(details["cache_write_tokens"])
	}
	// OpenAI/OpenRouter report cached_tokens as cache-read + cache-write.
	// Match upstream pi-ai by subtracting explicit writes when present.
	cacheRead := cached
	if cacheWrite > 0 {
		cacheRead = max(0, cached-cacheWrite)
	}
	input := max(0, prompt-cacheRead-cacheWrite)
	u := &goai.Usage{Input: input, Output: completion, CacheRead: cacheRead, CacheWrite: cacheWrite, TotalTokens: max(sumTokenCounts(input, completion, cacheRead, cacheWrite), nonnegativeTokenCount(raw["total_tokens"]))}
	u.ReasoningSet = true
	if details, ok := raw["completion_tokens_details"].(map[string]any); ok {
		u.Reasoning = nonnegativeTokenCount(details["reasoning_tokens"])
		if n, ok := details["image_tokens"].(float64); ok && n >= 0 && !math.IsInf(n, 0) {
			u.ImageOutput, u.ImageOutputSet = nonnegativeTokenCount(n), true
		}
	}
	u.Cost = goai.CalculateCost(&goai.Model{Cost: model.Cost}, u)
	var accounting openroutercost.Accounting
	if encoded, err := json.Marshal(raw); err == nil && json.Unmarshal(encoded, &accounting) == nil {
		if total, reported := openroutercost.BilledTotal(accounting); reported {
			u.Cost.Total, u.Cost.TotalFromProvider = total, new(true)
			return u
		}
	}
	if _, present := raw["is_byok"].(bool); direct && !present {
		if total, ok := raw["cost"].(float64); ok && total >= 0 && !math.IsInf(total, 0) {
			u.Cost.Total, u.Cost.TotalFromProvider = total, new(true)
		}
	}
	return u
}

func imageRetryDelay(attempt int, opts *images.ImagesOptions) time.Duration {
	return capImageRetryDelay(time.Duration(attempt)*250*time.Millisecond, opts)
}

func capImageRetryDelay(delay time.Duration, opts *images.ImagesOptions) time.Duration {
	if opts != nil && opts.MaxRetryDelayMs > 0 {
		capDelay := time.Duration(opts.MaxRetryDelayMs) * time.Millisecond
		if delay > capDelay {
			return capDelay
		}
	}
	return delay
}

func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(v); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		delay := time.Until(t)
		if delay < 0 {
			return 0
		}
		return delay
	}
	return 0
}

func imageContextErrorMessage(err error) string {
	if errors.Is(err, context.Canceled) {
		return "Request aborted"
	}
	return err.Error()
}

func imageTimeout(opts *images.ImagesOptions) time.Duration {
	if opts == nil {
		return 0
	}
	if opts.Timeout > 0 {
		return opts.Timeout
	}
	if opts.TimeoutMs > 0 {
		return time.Duration(opts.TimeoutMs) * time.Millisecond
	}
	return 0
}

func headersToMap(h http.Header) map[string]string {
	out := map[string]string{}
	for k, v := range h {
		out[k] = strings.Join(v, ", ")
	}
	return out
}

func nonnegativeTokenCount(v any) int {
	n, ok := v.(float64)
	if !ok || !(n >= 0) || math.IsInf(n, 0) {
		return 0
	}
	if n >= float64(math.MaxInt) {
		return math.MaxInt
	}
	return int(n)
}

func sumTokenCounts(counts ...int) int {
	total := 0
	for _, n := range counts {
		if n > math.MaxInt-total {
			return math.MaxInt
		}
		total += n
	}
	return total
}

func invokeImagesOnResponse(opts *images.ImagesOptions, metadata images.ImagesResponseMetadata, model *images.ImagesModel) error {
	if opts == nil {
		return nil
	}
	if opts.OnResponseWithTelemetry != nil {
		if err := opts.OnResponseWithTelemetry(metadata, model, opts.Telemetry); err != nil {
			return err
		}
	}
	if opts.OnResponse != nil {
		return opts.OnResponse(metadata, model)
	}
	return nil
}
