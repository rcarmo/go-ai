// Package google implements the Google Generative AI (Gemini) provider.
//
// Supports Gemini models via the REST API with streaming, thinking/reasoning,
// tool calling with thought signatures, and multi-turn conversations.
// Also serves as the base for Google Vertex AI (same wire format, different auth).
package google

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/internal/jsonparse"
	"github.com/rcarmo/go-ai/transports/sse"
)

var toolCallCounter int64

func init() {
	goai.RegisterApi(&goai.ApiProvider{
		Api:          goai.ApiGoogleGenerativeAI,
		Stream:       streamGoogle,
		StreamSimple: streamGoogleSimple,
	})
	goai.RegisterApi(&goai.ApiProvider{
		Api:          goai.ApiGoogleVertex,
		Stream:       streamGoogle,
		StreamSimple: streamGoogleSimple,
	})
}

func streamGoogleSimple(ctx context.Context, model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	if model != nil && model.MaxTokens > 0 && (opts == nil || opts.MaxTokens == nil) {
		// Simple streams default to the model cap; the request builder clamps
		// it to context. Direct streams still omit an unspecified cap.
		simple := goai.StreamOptions{}
		if opts != nil {
			simple = *opts
		}
		maxTokens := model.MaxTokens
		simple.MaxTokens = &maxTokens
		opts = &simple
	}
	return streamGoogle(ctx, model, convCtx, opts)
}

func streamGoogle(ctx context.Context, model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	ch := make(chan goai.Event, 32)
	send := goai.NewAssistantEventSender(ch)

	go func() {
		defer close(ch)

		goai.GetLogger().Debug("stream start", "api", "google-generative-ai", "provider", model.Provider, "model", model.ID)

		var apiKey, credentialFile string
		var vertexKey bool
		if model.Api == goai.ApiGoogleVertex {
			apiKey = resolveVertexAPIKey(model, opts)
			vertexKey = apiKey != "" && !isVertexADCMarker(apiKey)
			if !vertexKey {
				credentialFile = vertexCredentialFile(opts)
			}
		} else {
			apiKey = goai.ResolveAPIKey(model, opts)
		}
		if apiKey == "" && credentialFile == "" {
			//lint:ignore ST1005 upstream pi-ai exact error string starts with a capital letter.
			err := fmt.Errorf("No API key for provider: %s", model.Provider)
			if model.Api == goai.ApiGoogleVertex {
				failure := newGoogleStreamMessage(model)
				failure.StopReason = goai.StopReasonError
				failure.ErrorMessage = err.Error()
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: failure, Err: err})
			} else {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			}
			return
		}

		body, err := buildRequest(model, convCtx, opts)
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}
		payload, err := goai.InvokeOnPayload(opts, body, model)
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}
		bodyJSON, err := json.Marshal(payload)
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}

		// Build URL: REST API for Gemini/Vertex.
		url, err := buildStreamURL(model, apiKey, opts)
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}

		req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyJSON))
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}

		req.Header.Set("Content-Type", "application/json")
		if opts != nil {
			goai.ApplyHeaders(req.Header, goai.WithOpenCodeSessionHeader(model.Provider, opts.SessionID, opts.Headers))
		}
		goai.ApplyDefaultHeaders(req.Header, model.Headers)
		goai.ApplyDefaultHeaders(req.Header, goai.RequestIdentityHeaders(model, opts))
		const keyHeader = "X-Goog-Api-Key"
		if vertexKey || model.Api != goai.ApiGoogleVertex {
			// Match the pinned SDK's header authentication and leave explicit
			// headers untouched. Vertex ADC keeps its separate bearer flow.
			if _, present := req.Header[keyHeader]; !present {
				req.Header.Set(keyHeader, apiKey)
			}
		}
		if credentialFile != "" {
			if err := applyVertexFileAuth(ctx, req, credentialFile, opts); err != nil {
				failure := newGoogleStreamMessage(model)
				reason := goai.StopReasonError
				if ctx.Err() != nil {
					reason = goai.StopReasonAborted
					err = ctx.Err()
				}
				failure.StopReason = reason
				failure.ErrorMessage = err.Error()
				send(&goai.ErrorEvent{Reason: reason, Error: failure, Err: err})
				return
			}
		}
		if opts != nil {
			goai.SuppressHeaders(req.Header, opts.SuppressHeaders)
		}

		retryCfg := googleRetryConfig(opts)
		client := retryCfg.NewHTTPClient()
		if model.Api != goai.ApiGoogleVertex {
			client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return fmt.Errorf("stopped after 10 redirects")
				}
				// net/http does not treat the Google key header as sensitive.
				// Do not forward it to a different scheme or authority.
				if len(via) > 0 && (next.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(next.URL.Host, via[0].URL.Host)) {
					next.Header.Del(keyHeader)
				}
				return nil
			}
		}
		if opts != nil && opts.HTTPTransport != nil {
			client.Transport = opts.HTTPTransport
		} else if _, standard := http.DefaultTransport.(*http.Transport); !standard && http.DefaultTransport != nil {
			// The normal transport clone keeps configured timeouts. An ambient
			// custom transport owns its own dialing and header policy.
			client.Transport = http.DefaultTransport
		}
		goai.GetLogger().Debug("HTTP request", "url", req.URL.String(), "provider", model.Provider, "model", model.ID, "retries", retryCfg.MaxRetries)
		observed := model.Api == goai.ApiGoogleGenerativeAI && (opts == nil || opts.RetryConfig == nil)
		reportResponse := func(response *http.Response) {
			if observed && (response.StatusCode < 200 || response.StatusCode >= 300) {
				// The GenAI SDK error contains a status but no response headers.
				response = &http.Response{StatusCode: response.StatusCode}
			}
			goai.InvokeOnResponse(opts, response, model)
		}
		var onRetryResponse func(*http.Response)
		if observed {
			onRetryResponse = reportResponse
		}
		resp, err := doGoogleRequest(ctx, client, req, retryCfg, opts, onRetryResponse)
		if err != nil {
			if ctx.Err() != nil {
				goai.GetLogger().Debug("request aborted", "provider", model.Provider, "model", model.ID)
				failure := newGoogleStreamMessage(model)
				failure.StopReason = goai.StopReasonAborted
				failure.ErrorMessage = ctx.Err().Error()
				send(&goai.ErrorEvent{Reason: goai.StopReasonAborted, Error: failure, Err: ctx.Err()})
			} else {
				goai.GetLogger().Warn("network error", "provider", model.Provider, "model", model.ID, "error", err)
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			}
			return
		}
		defer resp.Body.Close()

		reportResponse(resp)

		if resp.StatusCode != 200 {
			goai.GetLogger().Warn("HTTP error response", "status", resp.StatusCode, "provider", model.Provider, "model", model.ID)
			bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			send(&goai.ErrorEvent{
				Reason: goai.StopReasonError,
				Err:    fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(bodyBytes)),
			})
			return
		}

		processStreamContext(ctx, resp.Body, model, send, opts)
	}()

	return ch
}

func buildStreamURL(model *goai.Model, apiKey string, opts *goai.StreamOptions) (string, error) {
	baseURL := model.BaseURL
	if model.Api == goai.ApiGoogleVertex {
		apiKey = trimGoogleSDKSpace(apiKey)
		// The pinned API-key client omits project/location, selecting Vertex
		// Express. ADC keeps the project-scoped path below.
		if apiKey != "" && !isVertexADCMarker(apiKey) {
			baseURL = strings.TrimSpace(baseURL)
			if baseURL == "" || strings.Contains(baseURL, "{location}") {
				baseURL = "https://aiplatform.googleapis.com"
			}
			baseURL = strings.TrimRight(baseURL, "/")
			if !vertexBaseIncludesVersion(baseURL) {
				baseURL += "/v1"
			}
			return fmt.Sprintf("%s/publishers/google/models/%s:streamGenerateContent?alt=sse", baseURL, url.PathEscape(model.ID)), nil
		}
		project, location, err := resolveVertexProjectLocation(opts)
		if err != nil {
			return "", err
		}
		baseURL = strings.TrimSpace(baseURL)
		if baseURL != "" && !strings.Contains(baseURL, "{location}") {
			// The pinned custom-base SDK options select COLLECTION scope,
			// including ADC clients. Never append a second project prefix.
			baseURL = strings.TrimRight(baseURL, "/")
			if !vertexBaseIncludesVersion(baseURL) {
				baseURL += "/v1"
			}
			return fmt.Sprintf("%s/publishers/google/models/%s:streamGenerateContent?alt=sse", baseURL, url.PathEscape(model.ID)), nil
		}
		switch location {
		case "global":
			baseURL = "https://aiplatform.googleapis.com"
		case "us", "eu":
			baseURL = "https://aiplatform." + location + ".rep.googleapis.com"
		default:
			baseURL = "https://" + location + "-aiplatform.googleapis.com"
		}
		endpoint := fmt.Sprintf("%s/v1/projects/%s/locations/%s/publishers/google/models/%s:streamGenerateContent?alt=sse",
			baseURL, url.PathEscape(project), url.PathEscape(location), url.PathEscape(model.ID))
		return endpoint, nil
	}
	if baseURL == "" {
		baseURL = "https://generativelanguage.googleapis.com/v1beta"
	}
	// The API key belongs in a header; only the model ID is a path component.
	return fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", strings.TrimRight(baseURL, "/"), url.PathEscape(model.ID)), nil
}

var vertexVersionSegment = regexp.MustCompile(`(?:^|/)v\d+(?:beta\d*)?(?:/|$)`)

func vertexBaseIncludesVersion(base string) bool {
	if parsed, err := url.Parse(base); err == nil {
		return vertexVersionSegment.MatchString(parsed.Path)
	}
	return vertexVersionSegment.MatchString(base)
}

var vertexPlaceholderKey = regexp.MustCompile(`^<[^>]+>$`)

func resolveVertexAPIKey(model *goai.Model, opts *goai.StreamOptions) string {
	// Public compatibility resolves env credentials when the option is
	// blank after trimming. A nonblank ADC marker remains authoritative.
	if opts != nil && opts.APIKey != "" && trimGoogleSDKSpace(opts.APIKey) == "" {
		withoutBlankKey := *opts
		withoutBlankKey.APIKey = ""
		opts = &withoutBlankKey
	}
	return trimGoogleSDKSpace(goai.ResolveAPIKey(model, opts))
}

func isVertexADCMarker(apiKey string) bool {
	return vertexPlaceholderKey.MatchString(apiKey) || apiKey == "gcp-vertex-credentials"
}

func resolveVertexProjectLocation(opts *goai.StreamOptions) (string, string, error) {
	env := goai.ProviderEnvFromOptions(opts)
	project := ""
	location := ""
	if opts != nil {
		project = opts.Project
		location = opts.Location
	}
	if project == "" {
		project = goai.GetProviderEnvValue("GOOGLE_CLOUD_PROJECT", env)
	}
	if project == "" {
		project = goai.GetProviderEnvValue("GCLOUD_PROJECT", env)
	}
	if location == "" {
		location = goai.GetProviderEnvValue("GOOGLE_CLOUD_LOCATION", env)
	}
	if project == "" {
		return "", "", fmt.Errorf("vertex AI requires a project ID; set GOOGLE_CLOUD_PROJECT/GCLOUD_PROJECT or pass Project in options")
	}
	if location == "" {
		return "", "", fmt.Errorf("vertex AI requires a location; set GOOGLE_CLOUD_LOCATION or pass Location in options")
	}
	return project, location, nil
}

// --- Request types ---

type geminiRequest struct {
	Contents          []geminiContent         `json:"contents"`
	SystemInstruction *geminiContent          `json:"systemInstruction,omitempty"`
	GenerationConfig  *geminiGenerationConfig `json:"generationConfig,omitempty"`
	Tools             []geminiToolDecl        `json:"tools,omitempty"`
	ToolConfig        *geminiToolConfig       `json:"toolConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string              `json:"text,omitempty"`
	TextPresent      bool                `json:"-"`
	Thought          *bool               `json:"thought,omitempty"`
	ThoughtSignature string              `json:"thoughtSignature,omitempty"`
	InlineData       *geminiInlineData   `json:"inlineData,omitempty"`
	FunctionCall     *geminiFunctionCall `json:"functionCall,omitempty"`
	FunctionResponse *geminiFuncResponse `json:"functionResponse,omitempty"`
}

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiFunctionCall struct {
	Name string                 `json:"name"`
	Args map[string]interface{} `json:"args,omitempty"`
	ID   string                 `json:"id,omitempty"`
}

type geminiFuncResponse struct {
	Name     string                 `json:"name"`
	Response map[string]interface{} `json:"response"`
	ID       string                 `json:"id,omitempty"`
	Parts    []geminiPart           `json:"parts,omitempty"`
}

type geminiGenerationConfig struct {
	Temperature     *float64              `json:"temperature,omitempty"`
	MaxOutputTokens *int                  `json:"maxOutputTokens,omitempty"`
	ThinkingConfig  *geminiThinkingConfig `json:"thinkingConfig,omitempty"`
}

type geminiThinkingConfig struct {
	IncludeThoughts *bool  `json:"includeThoughts,omitempty"`
	ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
}

type geminiToolDecl struct {
	FunctionDeclarations []geminiToolFunc `json:"functionDeclarations"`
}

type geminiToolFunc struct {
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Parameters           json.RawMessage `json:"parameters,omitempty"`
	ParametersJsonSchema json.RawMessage `json:"parametersJsonSchema,omitempty"`
}

type geminiToolConfig struct {
	FunctionCallingConfig *geminiFuncCallingConfig `json:"functionCallingConfig,omitempty"`
}

type geminiFuncCallingConfig struct {
	Mode string `json:"mode"` // AUTO, NONE, ANY, VALIDATED
}

func buildRequest(model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) (geminiRequest, error) {
	req := geminiRequest{}
	supportsStrictMode := supportsGoogleStrictToolSampling(model)
	// Validate every requirement, even when an explicit choice bypasses mode
	// resolution or an earlier strict tool already selects VALIDATED.
	for _, tool := range convCtx.Tools {
		if _, err := goai.ResolveJSONSchemaStrictSampling(tool, supportsStrictMode); err != nil {
			return req, err
		}
	}

	// System prompt
	if convCtx.SystemPrompt != "" {
		req.SystemInstruction = &geminiContent{
			Parts: []geminiPart{{Text: goai.SanitizeSurrogates(convCtx.SystemPrompt)}},
		}
	}

	// Convert messages
	req.Contents = convertMessages(model, convCtx)

	// Generation config
	genConfig := &geminiGenerationConfig{}
	hasConfig := false
	if opts != nil && opts.Temperature != nil {
		genConfig.Temperature = opts.Temperature
		hasConfig = true
	}
	if opts != nil && opts.MaxTokens != nil {
		genConfig.MaxOutputTokens = goai.ClampStreamMaxTokensPtr(model, convCtx, opts)
		hasConfig = true
	}

	// Thinking configuration — mirrors upstream's model-specific dispatch.
	if model.Reasoning {
		reasoningRequested := opts != nil && opts.Reasoning != nil && *opts.Reasoning != ""
		clamped := goai.ModelThinkingLevel(goai.ThinkingOff)
		if reasoningRequested {
			clamped = goai.ClampThinkingLevel(model, goai.ModelThinkingLevel(*opts.Reasoning))
		}
		if reasoningRequested && clamped != goai.ModelThinkingLevel(goai.ThinkingOff) {
			level, err := resolveGoogleThinkingLevel(model, clamped)
			if err != nil {
				return req, err
			}
			tc := &geminiThinkingConfig{}
			t := true
			tc.IncludeThoughts = &t
			if usesGoogleThinkingLevel(model) {
				tc.ThinkingLevel = getGoogleThinkingLevel(level, model)
			} else {
				budget := getGoogleBudget(model, level, opts.ThinkingBudgets)
				tc.ThinkingBudget = &budget
			}
			genConfig.ThinkingConfig = tc
			hasConfig = true
		} else {
			// Disable thinking
			tc, err := getDisabledThinkingConfig(model)
			if err != nil {
				return req, err
			}
			genConfig.ThinkingConfig = tc
			hasConfig = true
		}
	}

	if hasConfig {
		req.GenerationConfig = genConfig
	}

	// Tools
	req.Tools = convertTools(convCtx.Tools, false, supportsStrictMode)
	if len(convCtx.Tools) > 0 {
		var choice goai.ToolChoice
		if opts != nil {
			choice = opts.ToolChoice
		}
		mode, err := resolveGoogleFunctionCallingMode(convCtx.Tools, choice, supportsStrictMode)
		if err != nil {
			return req, err
		}
		if mode != "" {
			req.ToolConfig = &geminiToolConfig{FunctionCallingConfig: &geminiFuncCallingConfig{Mode: mode}}
		}
	}
	return req, nil
}

func convertTools(tools []goai.Tool, args ...bool) []geminiToolDecl {
	if len(tools) == 0 {
		return nil
	}
	useSchemaParameters := len(args) > 0 && args[0]
	supportsStrictMode := true
	if len(args) > 1 {
		supportsStrictMode = args[1]
	}
	funcs := make([]geminiToolFunc, 0, len(tools))
	for _, t := range tools {
		parameters := t.Parameters
		if strict, err := goai.ResolveJSONSchemaStrictSampling(t, supportsStrictMode); err == nil && strict != nil && *strict {
			if strictParameters, err := goai.JSONSchemaToolParameters(t, true); err == nil {
				parameters = strictParameters
			}
		}
		decl := geminiToolFunc{Name: t.Name, Description: t.Description}
		if useSchemaParameters {
			decl.Parameters = stripGoogleSchemaMeta(parameters)
		} else {
			decl.ParametersJsonSchema = rewriteGoogleConstSchema(parameters)
		}
		funcs = append(funcs, decl)
	}
	return []geminiToolDecl{{FunctionDeclarations: funcs}}
}

func stripGoogleSchemaMeta(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	value, ok := decodeGoogleToolSchema(raw)
	if !ok {
		return append(json.RawMessage(nil), raw...)
	}
	cleaned := stripGoogleSchemaMetaValue(value)
	out, err := json.Marshal(cleaned)
	if err != nil {
		return append(json.RawMessage(nil), raw...)
	}
	return out
}

func stripGoogleSchemaMetaValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			switch key {
			case "$schema", "$id", "$anchor", "$dynamicAnchor", "$vocabulary", "$comment", "$defs", "definitions":
				continue
			default:
				out[key] = stripGoogleSchemaMetaValue(child)
			}
		}
		return out
	case []any:
		// The legacy OpenAPI sanitizer leaves arrays unchanged, including literals.
		return v
	default:
		return value
	}
}

func convertMessages(model *goai.Model, convCtx *goai.Context) []geminiContent {
	var contents []geminiContent
	transformed := goai.TransformMessages(convCtx.Messages, model)
	supportsImages := false
	for _, input := range model.Input {
		if input == "image" {
			supportsImages = true
			break
		}
	}

	for _, msg := range transformed {
		switch msg.Role {
		case goai.RoleUser:
			var parts []geminiPart
			for _, block := range msg.Content {
				switch block.Type {
				case "text":
					parts = append(parts, geminiPart{Text: goai.SanitizeSurrogates(block.Text)})
				case "image":
					parts = append(parts, geminiPart{
						InlineData: &geminiInlineData{MimeType: block.MimeType, Data: block.Data},
					})
				}
			}
			if len(parts) > 0 {
				contents = append(contents, geminiContent{Role: "user", Parts: parts})
			}

		case goai.RoleAssistant:
			var parts []geminiPart
			isSameModel := msg.Provider == model.Provider && msg.Model == model.ID
			for _, block := range msg.Content {
				switch block.Type {
				case "text":
					signature := isSameModel && isValidBase64Signature(block.TextSignature)
					if strings.TrimSpace(block.Text) == "" && !signature {
						continue
					}
					p := geminiPart{Text: goai.SanitizeSurrogates(block.Text), TextPresent: signature && block.Text == ""}
					if isSameModel && isValidBase64Signature(block.TextSignature) {
						p.ThoughtSignature = block.TextSignature
					}
					parts = append(parts, p)
				case "thinking":
					signature := isSameModel && isValidBase64Signature(block.ThinkingSignature)
					if strings.TrimSpace(block.Thinking) == "" && !signature {
						continue
					}
					if isSameModel {
						t := true
						p := geminiPart{Thought: &t, Text: goai.SanitizeSurrogates(block.Thinking), TextPresent: signature && block.Thinking == ""}
						if isValidBase64Signature(block.ThinkingSignature) {
							p.ThoughtSignature = block.ThinkingSignature
						}
						parts = append(parts, p)
					} else {
						parts = append(parts, geminiPart{Text: goai.SanitizeSurrogates(block.Thinking)})
					}
				case "toolCall":
					p := geminiPart{
						FunctionCall: &geminiFunctionCall{
							Name: block.Name,
							Args: block.Arguments,
						},
					}
					if p.FunctionCall.Args == nil {
						p.FunctionCall.Args = map[string]interface{}{}
					}
					if requiresToolCallID(model.ID) {
						p.FunctionCall.ID = normalizeGoogleToolCallID(block.ID)
					}
					if isSameModel && isValidBase64Signature(block.ThoughtSignature) {
						p.ThoughtSignature = block.ThoughtSignature
					}
					parts = append(parts, p)
				}
			}
			if len(parts) > 0 {
				contents = append(contents, geminiContent{Role: "model", Parts: parts})
			}

		case goai.RoleToolResult:
			var textParts []string
			var imageParts []geminiPart
			for _, b := range msg.Content {
				if b.Type == "text" {
					textParts = append(textParts, b.Text)
				} else if b.Type == "image" && supportsImages && b.MimeType != "" && b.Data != "" {
					imageParts = append(imageParts, geminiPart{
						InlineData: &geminiInlineData{MimeType: b.MimeType, Data: b.Data},
					})
				}
			}
			hasImages := len(imageParts) > 0
			textResult := strings.Join(textParts, "\n")
			value := ""
			if strings.TrimSpace(textResult) != "" {
				value = goai.SanitizeSurrogates(textResult)
			} else if hasImages {
				value = "(see attached image)"
			}
			resp := map[string]interface{}{}
			if msg.IsError {
				resp["error"] = value
			} else {
				resp["output"] = value
			}

			part := geminiPart{
				FunctionResponse: &geminiFuncResponse{
					Name:     msg.ToolName,
					Response: resp,
				},
			}
			if hasImages && supportsMultimodalFunctionResponse(model.ID) {
				part.FunctionResponse.Parts = imageParts
			}
			if requiresToolCallID(model.ID) {
				part.FunctionResponse.ID = normalizeGoogleToolCallID(msg.ToolCallID)
			}

			// Merge tool results into existing user turn if present
			if len(contents) > 0 {
				last := &contents[len(contents)-1]
				if last.Role == "user" && len(last.Parts) > 0 && last.Parts[0].FunctionResponse != nil {
					last.Parts = append(last.Parts, part)
					if hasImages && !supportsMultimodalFunctionResponse(model.ID) {
						contents = append(contents, geminiContent{Role: "user", Parts: append([]geminiPart{{Text: "Tool result image:"}}, imageParts...)})
					}
					continue
				}
			}
			contents = append(contents, geminiContent{
				Role:  "user",
				Parts: []geminiPart{part},
			})
			if hasImages && !supportsMultimodalFunctionResponse(model.ID) {
				contents = append(contents, geminiContent{Role: "user", Parts: append([]geminiPart{{Text: "Tool result image:"}}, imageParts...)})
			}
		}
	}

	return contents
}

// requiresToolCallID identifies Gemini 3+ and Claude/GPT-OSS models requiring IDs.
func requiresToolCallID(modelID string) bool {
	return strings.HasPrefix(modelID, "claude-") || strings.HasPrefix(modelID, "gpt-oss-") || getGeminiMajorVersion(modelID) >= 3
}

// supportsMultimodalFunctionResponse returns true for Gemini 3+ models which
// support image parts directly in functionResponse.
func supportsGoogleStrictToolSampling(model *goai.Model) bool {
	if compat := model.GoogleCompat; compat != nil && compat.SupportsStrictMode != nil {
		return *compat.SupportsStrictMode
	}
	return getGeminiMajorVersion(model.ID) >= 3
}

func supportsMultimodalFunctionResponse(modelID string) bool {
	v := getGeminiMajorVersion(modelID)
	if v > 0 {
		return v >= 3
	}
	// Non-Gemini models (claude, gpt-oss) default to supporting it
	return true
}

// Gateways may prefix the Gemini name inside a model ID.
var geminiMajorVersionPattern = regexp.MustCompile(`gemini(?:-live)?-([0-9]+)`)

// getGeminiMajorVersion extracts the first Gemini major version in a model ID.
func getGeminiMajorVersion(modelID string) int {
	match := geminiMajorVersionPattern.FindStringSubmatch(strings.ToLower(modelID))
	if match == nil {
		return 0
	}
	n := 0
	for _, c := range match[1] {
		n = n*10 + int(c-'0')
	}
	return n
}

// normalizeGoogleToolCallID sanitizes a tool call ID for the Google API.
func normalizeGoogleToolCallID(id string) string {
	var b strings.Builder
	b.Grow(len(id))
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func isValidBase64Signature(sig string) bool {
	if sig == "" || len(sig)%4 != 0 {
		return false
	}
	data := strings.TrimRight(sig, "=")
	if len(data) == 0 || len(sig)-len(data) > 2 {
		return false
	}
	// Google bytes fields accept both standard and URL-safe base64.
	for _, c := range data {
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '/' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// --- Stream processing ---

// Gemini SSE stream returns JSON chunks with candidates[].content.parts[]
type geminiStreamChunk struct {
	Candidates     []geminiCandidate `json:"candidates,omitempty"`
	UsageMetadata  *geminiUsage      `json:"usageMetadata,omitempty"`
	ResponseID     string            `json:"responseId,omitempty"`
	PromptFeedback json.RawMessage   `json:"promptFeedback,omitempty"`
}

type geminiPromptFeedback struct {
	BlockReason        string `json:"blockReason"`
	BlockReasonMessage string `json:"blockReasonMessage"`
	SafetyRatings      []struct {
		Category    string `json:"category"`
		Probability string `json:"probability"`
	} `json:"safetyRatings"`
}

func (feedback *geminiPromptFeedback) blockError(provider string) string {
	details := []string{provider + " prompt blocked: " + feedback.BlockReason}
	if feedback.BlockReasonMessage != "" {
		details = append(details, feedback.BlockReasonMessage)
	}
	var ratings []string
	for _, rating := range feedback.SafetyRatings {
		if rating.Category == "" {
			continue
		}
		label := rating.Category
		if rating.Probability != "" {
			label += " (" + rating.Probability + ")"
		}
		ratings = append(ratings, label)
	}
	if len(ratings) != 0 {
		label := "Safety ratings: "
		if len(ratings) == 1 {
			label = "Safety rating: "
		}
		details = append(details, label+strings.Join(ratings, ", "))
	}
	return strings.Join(details, ". ")
}

type geminiCandidate struct {
	Content      *geminiContent `json:"content,omitempty"`
	FinishReason string         `json:"finishReason,omitempty"`
}

type geminiUsage struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

func newGoogleStreamMessage(model *goai.Model) *goai.Message {
	return &goai.Message{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, Usage: &goai.Usage{}, StopReason: goai.StopReasonPending}
}

func processStream(body io.Reader, model *goai.Model, send func(goai.Event), options ...*goai.StreamOptions) {
	var opts *goai.StreamOptions
	if len(options) > 0 {
		opts = options[0]
	}
	processStreamContext(context.Background(), body, model, send, opts)
}

func processStreamContext(ctx context.Context, body io.Reader, model *goai.Model, send func(goai.Event), opts *goai.StreamOptions) {
	// Early hook rejection must also stop a parser blocked on its event channel.
	// The transport still owns/closes the response body; caller reads are untouched.
	parseCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	partial := newGoogleStreamMessage(model)
	fail := func(err error) {
		reason := goai.StopReasonError
		if ctx.Err() != nil {
			reason = goai.StopReasonAborted
		}
		partial.StopReason = reason
		partial.ErrorMessage = err.Error()
		send(&goai.ErrorEvent{Reason: reason, Error: partial, Err: err})
	}

	send(&goai.StartEvent{Partial: partial})

	type currentBlock = currentBlockT
	var current *currentBlock
	receivedChunks := 0
	var promptBlockError string
	providerLabel := "Google"
	if model.Api == goai.ApiGoogleVertex {
		providerLabel = "Google Vertex"
	}

	// Google uses the SDK's framing rules, not the shared SSE field grammar.
	for evt := range parseGoogleFrames(parseCtx, body) {
		if evt.Event == googleIncompleteEOF {
			fail(fmt.Errorf("%s", evt.Data))
			return
		}
		if evt.Event == sse.EventError {
			fail(fmt.Errorf("SSE stream error: %s", evt.Data))
			return
		}
		var chunk geminiStreamChunk
		if err := json.Unmarshal([]byte(evt.Data), &chunk); err != nil {
			if _, syntax := err.(*json.SyntaxError); syntax {
				fail(err)
				return
			}
			// Keep typed admission intact; SDK shape/coercion differences need
			// their own review, not promotion of generic observer maps.
			continue
		}
		if opts != nil && opts.OnProviderStreamEvent != nil {
			// Retain typed/lossless stream authority. The callback sees every
			// decoded field, but mutations cannot rewrite the typed chunk.
			var wire map[string]interface{}
			err := json.Unmarshal([]byte(evt.Data), &wire)
			if err == nil {
				err = opts.OnProviderStreamEvent(wire, model)
			}
			if err != nil {
				fail(err)
				return
			}
		}

		receivedChunks++
		if promptBlockError == "" && len(chunk.PromptFeedback) != 0 {
			// Optional feedback must not change typed admission of candidates.
			var feedback geminiPromptFeedback
			if json.Unmarshal(chunk.PromptFeedback, &feedback) == nil && feedback.BlockReason != "" {
				promptBlockError = feedback.blockError(providerLabel)
			}
		}

		// Update response ID
		if partial.ResponseID == "" && chunk.ResponseID != "" {
			partial.ResponseID = chunk.ResponseID
		}

		// Process candidates
		if len(chunk.Candidates) > 0 {
			cand := chunk.Candidates[0]
			if cand.Content != nil {
				for _, part := range cand.Content.Parts {
					isThinking := part.Thought != nil && *part.Thought

					// Text or thinking content
					if part.TextPresent || part.Text != "" {
						if current == nil ||
							(isThinking && current.blockType != "thinking") ||
							(!isThinking && current.blockType != "text") {
							// Close previous block
							if current != nil {
								closeBlock(current, partial, send)
							}
							// Open new block
							if isThinking {
								partial.Content = append(partial.Content, goai.ContentBlock{Type: "thinking"})
								idx := len(partial.Content) - 1
								current = &currentBlock{"thinking", idx}
								send(&goai.ThinkingStartEvent{ContentIndex: idx, Partial: partial})
							} else {
								partial.Content = append(partial.Content, goai.ContentBlock{Type: "text"})
								idx := len(partial.Content) - 1
								current = &currentBlock{"text", idx}
								send(&goai.TextStartEvent{ContentIndex: idx, Partial: partial})
							}
						}

						if isThinking {
							partial.Content[current.index].Thinking += part.Text
							if part.ThoughtSignature != "" {
								partial.Content[current.index].ThinkingSignature = part.ThoughtSignature
							}
							send(&goai.ThinkingDeltaEvent{ContentIndex: current.index, Delta: part.Text, Partial: partial})
						} else {
							partial.Content[current.index].Text += part.Text
							if part.ThoughtSignature != "" {
								partial.Content[current.index].TextSignature = part.ThoughtSignature
							}
							send(&goai.TextDeltaEvent{ContentIndex: current.index, Delta: part.Text, Partial: partial})
						}
					}

					// Function call (delivered atomically, not streamed)
					if part.FunctionCall != nil {
						if current != nil {
							closeBlock(current, partial, send)
							current = nil
						}

						tcID := part.FunctionCall.ID
						if tcID == "" {
							tcID = fmt.Sprintf("%s_%d_%d", part.FunctionCall.Name, time.Now().UnixMilli(), atomic.AddInt64(&toolCallCounter, 1))
						}

						tc := goai.ContentBlock{
							Type:      "toolCall",
							ID:        tcID,
							Name:      part.FunctionCall.Name,
							Arguments: part.FunctionCall.Args,
						}
						if part.ThoughtSignature != "" {
							tc.ThoughtSignature = part.ThoughtSignature
						}

						partial.Content = append(partial.Content, tc)
						idx := len(partial.Content) - 1

						send(&goai.ToolCallStartEvent{ContentIndex: idx, Partial: partial})
						argsJSON, _ := json.Marshal(tc.Arguments)
						send(&goai.ToolCallDeltaEvent{ContentIndex: idx, Delta: string(argsJSON), Partial: partial})
						send(&goai.ToolCallEndEvent{
							ContentIndex: idx,
							ToolCall: goai.ToolCall{
								Type: "toolCall", ID: tcID, Name: tc.Name, Arguments: tc.Arguments,
							},
							Partial: partial,
						})
					}
				}
			}

			// Finish reason
			if cand.FinishReason != "" {
				partial.RawStopReason = cand.FinishReason
				partial.StopReason = mapFinishReason(cand.FinishReason)
				for _, c := range partial.Content {
					if c.Type == "toolCall" && partial.StopReason == goai.StopReasonStop {
						partial.StopReason = goai.StopReasonToolUse
						break
					}
				}
			}
		}

		// Usage
		if chunk.UsageMetadata != nil {
			u := chunk.UsageMetadata
			partial.Usage = &goai.Usage{
				Input:       u.PromptTokenCount - u.CachedContentTokenCount,
				Output:      u.CandidatesTokenCount + u.ThoughtsTokenCount,
				CacheRead:   u.CachedContentTokenCount,
				TotalTokens: u.TotalTokenCount,
			}
			partial.Usage.Cost = goai.CalculateCost(model, partial.Usage)
		}
	}

	// Close any open block
	if current != nil {
		closeBlock(current, partial, send)
	}

	partial.Timestamp = time.Now().UnixMilli()
	if ctx.Err() != nil {
		//lint:ignore ST1005 pinned upstream abort diagnostic is capitalized.
		fail(fmt.Errorf("Request was aborted"))
		return
	}
	if partial.StopReason == goai.StopReasonPending {
		if promptBlockError != "" {
			fail(fmt.Errorf("%s", promptBlockError))
			return
		}
		chunkLabel := "chunks"
		if receivedChunks == 1 {
			chunkLabel = "chunk"
		}
		fail(fmt.Errorf("%s stream ended without a finish reason after receiving %d %s", providerLabel, receivedChunks, chunkLabel))
		return
	}
	if partial.StopReason == "" {
		partial.StopReason = goai.StopReasonStop
	}

	if partial.StopReason == goai.StopReasonError || partial.StopReason == goai.StopReasonAborted {
		// Like upstream's post-stream catch, diagnostics are added only after
		// block-end publication. Earlier error reasons may be superseded.
		partial.ErrorMessage = "An unknown error occurred"
		if partial.RawStopReason != "" {
			partial.ErrorMessage = "Provider stopped with: " + partial.RawStopReason
		}
		send(&goai.ErrorEvent{Reason: partial.StopReason, Error: partial, Err: fmt.Errorf("%s", partial.ErrorMessage)})
		return
	}
	send(&goai.DoneEvent{Reason: partial.StopReason, Message: partial})
}

type currentBlockT struct {
	blockType string
	index     int
}

func closeBlock(current *currentBlockT, partial *goai.Message, send func(goai.Event)) {
	switch current.blockType {
	case "text":
		send(&goai.TextEndEvent{ContentIndex: current.index, Content: partial.Content[current.index].Text, Partial: partial})
	case "thinking":
		send(&goai.ThinkingEndEvent{ContentIndex: current.index, Content: partial.Content[current.index].Thinking, Partial: partial})
	}
}

func mapFinishReason(reason string) goai.StopReason {
	switch reason {
	case "STOP":
		return goai.StopReasonStop
	case "MAX_TOKENS", "CONTINUATION":
		// Do not follow the provider's continuation token with another request.
		return goai.StopReasonLength
	default:
		return goai.StopReasonError
	}
}

// parseStreamingJSON is a local alias for the shared parser.
var _ = jsonparse.ParsePartialJSON

// --- Google thinking config helpers (upstream parity) ---

var (
	gemini3ProRe   = regexp.MustCompile(`(?i)gemini-3(?:\.\d+)?-pro`)
	gemini3FlashRe = regexp.MustCompile(`(?i)gemini-3(?:\.\d+)?-flash`)
	gemma4Re       = regexp.MustCompile(`(?i)gemma-?4`)
)

var gemini4PlusPattern = regexp.MustCompile(`gemini-(?:[4-9]|[1-9][0-9])`)

func isGemini4PlusModel(model *goai.Model) bool {
	return gemini4PlusPattern.MatchString(strings.ToLower(model.ID))
}

func isGemini3ProModel(model *goai.Model) bool {
	return gemini3ProRe.MatchString(model.ID)
}

func isGemini3FlashModel(model *goai.Model) bool {
	id := strings.ToLower(model.ID)
	return gemini3FlashRe.MatchString(id) || id == "gemini-flash-latest" || id == "gemini-flash-lite-latest"
}

func isGemma4Model(model *goai.Model) bool {
	return gemma4Re.MatchString(model.ID)
}

func usesGoogleThinkingLevel(model *goai.Model) bool {
	return isGemini3ProModel(model) || isGemini3FlashModel(model) || isGemma4Model(model) || isGemini4PlusModel(model)
}

func getDisabledThinkingConfig(model *goai.Model) (*geminiThinkingConfig, error) {
	zero := 0
	if !usesGoogleThinkingLevel(model) {
		return &geminiThinkingConfig{ThinkingBudget: &zero}, nil
	}
	fallback := goai.ClampThinkingLevel(model, goai.ModelThinkingLevel(goai.ThinkingOff))
	if fallback == goai.ModelThinkingLevel(goai.ThinkingOff) {
		return &geminiThinkingConfig{ThinkingBudget: &zero}, nil
	}
	level, err := resolveGoogleThinkingLevel(model, fallback)
	if err != nil {
		return nil, err
	}
	return &geminiThinkingConfig{ThinkingLevel: getGoogleThinkingLevel(level, model)}, nil
}

func resolveGoogleThinkingLevel(model *goai.Model, level goai.ModelThinkingLevel) (string, error) {
	resolved := string(level)
	mapping := "undefined"
	if mapped, ok := model.ThinkingLevelMap[level]; ok {
		mapping = "null"
		if mapped != nil {
			mapping = *mapped
			resolved = strings.ToLower(*mapped)
		}
	}
	switch resolved {
	case "minimal", "low", "medium", "high", "xhigh":
		return resolved, nil
	default:
		//lint:ignore ST1005 pinned upstream diagnostic is capitalized.
		return "", fmt.Errorf("Unsupported Google thinking level mapping for %s/%s: %s -> %s", model.Provider, model.ID, level, mapping)
	}
}

func getGoogleThinkingLevel(effort string, model *goai.Model) string {
	// Capability maps already resolve model-specific coercions.

	switch effort {
	case "minimal":
		return "MINIMAL"
	case "low":
		return "LOW"
	case "medium":
		return "MEDIUM"
	case "high":
		return "HIGH"
	default:
		return strings.ToUpper(effort)
	}
}

func getGoogleBudget(model *goai.Model, effort string, custom ...*goai.ThinkingBudgets) int {
	// Budget-based models have no xhigh budget; use high for custom and defaults.
	if effort == "xhigh" {
		effort = "high"
	}
	if len(custom) > 0 && custom[0] != nil {
		var budget *int
		switch effort {
		case "minimal":
			budget = custom[0].Minimal
		case "low":
			budget = custom[0].Low
		case "medium":
			budget = custom[0].Medium
		case "high":
			budget = custom[0].High
		}
		if budget != nil {
			return *budget
		}
	}
	id := model.ID
	if strings.Contains(id, "2.5-pro") {
		switch effort {
		case "minimal":
			return 128
		case "low":
			return 2048
		case "medium":
			return 8192
		case "high":
			return 32768
		}
	}
	if strings.Contains(id, "2.5-flash-lite") {
		switch effort {
		case "minimal":
			return 512
		case "low":
			return 2048
		case "medium":
			return 8192
		case "high":
			return 24576
		}
	}
	if strings.Contains(id, "2.5-flash") {
		switch effort {
		case "minimal":
			return 128
		case "low":
			return 2048
		case "medium":
			return 8192
		case "high":
			return 24576
		}
	}
	return -1
}
