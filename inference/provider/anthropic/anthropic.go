// Package anthropic implements the Anthropic Messages API provider.
package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/internal/jsonparse"
	"github.com/rcarmo/go-ai/transports/sse"
)

const defaultBaseURL = "https://api.anthropic.com/v1"
const apiVersion = "2023-06-01"
const fineGrainedToolStreamingBeta = "fine-grained-tool-streaming-2025-05-14"
const interleavedThinkingBeta = "interleaved-thinking-2025-05-14"
const serverSideFallbackBeta = "server-side-fallback-2026-07-01"
const midConversationOutputConfigBeta = "mid-conversation-output-config-2026-07-01"
const thinkingBindingControlsBeta = "thinking-binding-controls-2026-08-01"
const inlineToolsBeta = "inline-tools-2026-09-15"
const claudeCodeVersion = "2.1.280"

var anthropicStrictUnsupportedKeywords = map[string]struct{}{
	"minimum":          {},
	"maximum":          {},
	"exclusiveMinimum": {},
	"exclusiveMaximum": {},
	"multipleOf":       {},
	"maxItems":         {},
	"uniqueItems":      {},
	"minContains":      {},
	"maxContains":      {},
	"minProperties":    {},
	"maxProperties":    {},
}

var anthropicStrictStringFormats = map[string]struct{}{
	"date-time": {},
	"time":      {},
	"date":      {},
	"duration":  {},
	"email":     {},
	"hostname":  {},
	"uri":       {},
	"ipv4":      {},
	"ipv6":      {},
	"uuid":      {},
}

func isAnthropicStrictUnsupportedKeyword(key string, value interface{}) bool {
	if _, ok := anthropicStrictUnsupportedKeywords[key]; ok {
		return true
	}
	if key == "minItems" {
		switch v := value.(type) {
		case float64:
			return v != 0 && v != 1
		case int:
			return v != 0 && v != 1
		}
		return true
	}
	if key == "format" {
		format, ok := value.(string)
		if !ok {
			return true
		}
		_, supported := anthropicStrictStringFormats[format]
		return !supported
	}
	return false
}

var claudeCodeToolCanonicalNames = map[string]string{
	"read":            "Read",
	"write":           "Write",
	"edit":            "Edit",
	"bash":            "Bash",
	"grep":            "Grep",
	"glob":            "Glob",
	"askuserquestion": "AskUserQuestion",
	"enterplanmode":   "EnterPlanMode",
	"exitplanmode":    "ExitPlanMode",
	"killshell":       "KillShell",
	"notebookedit":    "NotebookEdit",
	"skill":           "Skill",
	"task":            "Task",
	"taskoutput":      "TaskOutput",
	"todowrite":       "TodoWrite",
	"webfetch":        "WebFetch",
	"websearch":       "WebSearch",
}

type anthropicCompat struct {
	supportsEagerToolInputStreaming bool
	supportsLongCacheRetention      bool
	supportsCacheControlOnTools     bool
	supportsToolReferences          bool
	supportsStrictTools             bool
	forceAdaptiveThinking           bool
	supportsMidConvoEffort          bool
	supportsMidConvoSystemMessages  bool
	supportsMidConvoToolChanges     bool
	allowEmptySignature             bool
	allowedFallbackModels           []goai.AnthropicAllowedFallbackModel
}

func getAnthropicCompat(model *goai.Model) anthropicCompat {
	c := anthropicCompat{
		supportsEagerToolInputStreaming: true,
		supportsLongCacheRetention:      true,
		supportsCacheControlOnTools:     true,
		supportsToolReferences:          strings.Contains(model.ID, "opus-4-6") || strings.Contains(model.ID, "opus-4-7") || strings.Contains(model.ID, "opus-4-8"),
	}
	if model.AnthropicCompat != nil {
		if model.AnthropicCompat.SupportsEagerToolInputStreaming != nil {
			c.supportsEagerToolInputStreaming = *model.AnthropicCompat.SupportsEagerToolInputStreaming
		}
		if model.AnthropicCompat.SupportsCacheControlOnTools != nil {
			c.supportsCacheControlOnTools = *model.AnthropicCompat.SupportsCacheControlOnTools
		}
		if model.AnthropicCompat.SupportsLongCacheRetention != nil {
			c.supportsLongCacheRetention = *model.AnthropicCompat.SupportsLongCacheRetention
		}
		if model.AnthropicCompat.SupportsToolReferences != nil {
			c.supportsToolReferences = *model.AnthropicCompat.SupportsToolReferences
		}
		if model.AnthropicCompat.SupportsStrictTools != nil {
			c.supportsStrictTools = *model.AnthropicCompat.SupportsStrictTools
		}
		if model.AnthropicCompat.ForceAdaptiveThinking != nil {
			c.forceAdaptiveThinking = *model.AnthropicCompat.ForceAdaptiveThinking
		}
		if model.AnthropicCompat.SupportsMidConvoEffort != nil {
			c.supportsMidConvoEffort = *model.AnthropicCompat.SupportsMidConvoEffort
		}
		if model.AnthropicCompat.SupportsMidConvoSystemMessages != nil {
			c.supportsMidConvoSystemMessages = *model.AnthropicCompat.SupportsMidConvoSystemMessages
		}
		if model.AnthropicCompat.SupportsMidConvoToolChanges != nil {
			c.supportsMidConvoToolChanges = *model.AnthropicCompat.SupportsMidConvoToolChanges
		}
		if model.AnthropicCompat.AllowEmptySignature != nil {
			c.allowEmptySignature = *model.AnthropicCompat.AllowEmptySignature
		}
		if len(model.AnthropicCompat.AllowedFallbackModels) > 0 {
			c.allowedFallbackModels = model.AnthropicCompat.AllowedFallbackModels
		}
	}
	return c
}

// resolveCacheControl returns the cache_control annotation to use, or nil if caching is disabled.
func resolveCacheControl(model *goai.Model, opts *goai.StreamOptions) *cacheControl {
	retention := ""
	if opts != nil && opts.CacheRetention != "" {
		retention = string(opts.CacheRetention)
	}
	if retention == "" {
		if goai.GetProviderEnvValue("PI_CACHE_RETENTION", goai.ProviderEnvFromOptions(opts)) == "long" {
			retention = "long"
		} else {
			retention = "short"
		}
	}
	if retention == "none" {
		return nil
	}
	compat := getAnthropicCompat(model)
	cc := &cacheControl{Type: "ephemeral"}
	if retention == "long" && compat.supportsLongCacheRetention {
		cc.TTL = "1h"
	}
	return cc
}

func joinBetas(betas []string) string {
	result := ""
	for i, b := range betas {
		if i > 0 {
			result += ","
		}
		result += b
	}
	return result
}

func hasAnthropicBetaHeader(headers ...map[string]string) bool {
	for _, h := range headers {
		for name := range h {
			if strings.EqualFold(name, "Anthropic-Beta") {
				return true
			}
		}
	}
	return false
}

func init() { goai.RegisterApi(NewAPI(Settings{})) }

// Settings supplies defaults for both Anthropic Messages stream modes.
type Settings struct {
	ClaudeCodeToolNames *bool
}

// NewAPI creates an Anthropic Messages adapter. A request's explicit setting
// takes precedence; neither the request nor the settings are mutated.
func NewAPI(settings Settings) *goai.ApiProvider {
	var defaultNames *bool
	if settings.ClaudeCodeToolNames != nil {
		value := *settings.ClaudeCodeToolNames
		defaultNames = &value
	}
	stream := func(ctx context.Context, model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
		if defaultNames != nil && (opts == nil || opts.ClaudeCodeToolNames == nil) {
			var owned goai.StreamOptions
			if opts != nil {
				owned = *opts
			}
			owned.ClaudeCodeToolNames = defaultNames
			opts = &owned
		}
		return streamAnthropic(ctx, model, convCtx, opts)
	}
	return &goai.ApiProvider{Api: goai.ApiAnthropicMessages, Stream: stream, StreamSimple: stream}
}

func usesClaudeCodeToolNames(model *goai.Model) bool {
	return model != nil && model.Provider == goai.ProviderGitHubCopilot
}

func toClaudeCodeToolName(name string, model *goai.Model) string {
	if usesClaudeCodeToolNames(model) {
		if canonical, ok := claudeCodeToolCanonicalNames[strings.ToLower(name)]; ok {
			return canonical
		}
	}
	return name
}

func fromClaudeCodeToolName(name string, tools []goai.Tool, model *goai.Model) string {
	if usesClaudeCodeToolNames(model) && len(tools) > 0 {
		lower := strings.ToLower(name)
		for _, tool := range tools {
			if strings.ToLower(tool.Name) == lower {
				return tool.Name
			}
		}
	}
	return name
}

func anthropicToolInputSchema(tool goai.Tool, supportsStrictTools bool) (json.RawMessage, bool) {
	if strict, err := goai.ResolveJSONSchemaStrictSamplingWithUnsupportedKeyword(tool, supportsStrictTools, isAnthropicStrictUnsupportedKeyword); err == nil && strict != nil && *strict {
		if strictParameters, err := goai.JSONSchemaToolParametersWithUnsupportedKeyword(tool, true, isAnthropicStrictUnsupportedKeyword); err == nil {
			return strictParameters, true
		}
	}
	return legacyAnthropicToolInputSchema(tool.Parameters), false
}

func legacyAnthropicToolInputSchema(parameters json.RawMessage) json.RawMessage {
	var schema map[string]json.RawMessage
	if err := json.Unmarshal(parameters, &schema); err != nil {
		return parameters
	}
	legacy := map[string]json.RawMessage{"type": json.RawMessage(`"object"`)}
	if properties, ok := schema["properties"]; ok {
		legacy["properties"] = properties
	} else {
		legacy["properties"] = json.RawMessage(`{}`)
	}
	if required, ok := schema["required"]; ok {
		legacy["required"] = required
	} else {
		legacy["required"] = json.RawMessage(`[]`)
	}
	// Keep the declared dialect for nested syntax such as draft-07 tuples.
	// Keep definitions for property references and the extra-argument policy.
	for _, key := range []string{"$schema", "$defs", "definitions", "additionalProperties"} {
		if value, ok := schema[key]; ok {
			legacy[key] = value
		}
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		return parameters
	}
	return data
}

func normalizeAnthropicBaseURL(baseURL string) string {
	if baseURL == "" {
		return defaultBaseURL
	}
	normalized := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(normalized, "/v1") {
		return normalized
	}
	return normalized + "/v1"
}

func applySessionAffinity(headers http.Header, model *goai.Model, opts *goai.StreamOptions, env goai.ProviderEnv) {
	if opts == nil || opts.SessionID == "" || goai.ResolveCacheRetention(opts.CacheRetention, env) == goai.CacheRetentionNone {
		return
	}
	isOpenRouter := model.Provider == goai.ProviderOpenRouter || strings.Contains(model.BaseURL, "openrouter.ai")
	send := isOpenRouter
	if compat := model.AnthropicCompat; compat != nil && compat.SendSessionAffinityHeaders != nil {
		send = *compat.SendSessionAffinityHeaders
	}
	if !send {
		return
	}
	name := "X-Session-Affinity"
	if isOpenRouter {
		name = "X-Session-Id"
	}
	// A model header has precedence, including an explicitly empty value.
	// The caller can still replace or suppress either header afterwards.
	if _, present := headers[name]; !present {
		headers.Set(name, opts.SessionID)
	}
}

func streamAnthropic(ctx context.Context, model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	ch := make(chan goai.Event, 32)
	send := goai.NewAssistantEventSender(ch)

	go func() {
		defer close(ch)

		goai.GetLogger().Debug("stream start", "api", "anthropic-messages", "provider", model.Provider, "model", model.ID)

		apiKey := goai.ResolveAPIKey(model, opts)
		authToken := ""
		env := goai.ProviderEnvFromOptions(opts)
		if model.Provider == goai.ProviderAnthropic {
			authToken = goai.GetProviderEnvValue("ANTHROPIC_AUTH_TOKEN", env)
		}
		var optHeaders map[string]string
		var suppressHeaders []string
		if opts != nil {
			optHeaders = opts.Headers
			suppressHeaders = opts.SuppressHeaders
		}
		mergedHeaders := goai.MergeProviderHeaders(model.Headers, optHeaders, suppressHeaders)
		hasExplicitAuth := goai.HasAnthropicAuthHeader(mergedHeaders)
		baseURL := model.BaseURL
		if goai.IsCloudflareProvider(model.Provider) {
			baseURL = goai.ResolveCloudflareBaseURL(model, env)
		}
		baseURL = normalizeAnthropicBaseURL(baseURL)
		federation, hasFederation := getAnthropicFederationConfig(model, env, baseURL)
		if apiKey == "" && authToken == "" && !hasExplicitAuth && !hasFederation {
			//lint:ignore ST1005 upstream pi-ai exact error string starts with a capital letter.
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: fmt.Errorf("No API key for provider: %s", model.Provider)})
			return
		}

		compat := getAnthropicCompat(model)
		strictSessionID := ""
		if opts != nil {
			strictSessionID = opts.SessionID
		}
		remembered := hasStrictToolLimitRejection(strictSessionID)
		requestContext := convCtx
		if remembered {
			requestContext, _ = withoutPreferredStrictTools(convCtx, compat.supportsStrictTools)
		}
		buildPayload := func(input *goai.Context) ([]byte, error) {
			payload, err := goai.InvokeOnPayload(opts, buildRequest(model, input, opts), model)
			if err != nil {
				return nil, err
			}
			return marshalStreamingPayload(payload)
		}
		bodyJSON, err := buildPayload(requestContext)
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}

		req, err := http.NewRequestWithContext(ctx, "POST", baseURL+"/messages", bytes.NewReader(bodyJSON))
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Anthropic-Version", apiVersion)
		req.Header.Set("Accept", "text/event-stream")
		isAnthropicOAuthToken := model.Provider == goai.ProviderAnthropic && strings.Contains(apiKey, "sk-ant-oat")
		if !hasExplicitAuth {
			if authToken != "" || isAnthropicOAuthToken {
				bearer := authToken
				if bearer == "" {
					bearer = apiKey
				}
				req.Header.Set("Authorization", "Bearer "+bearer)
				req.Header.Set("User-Agent", "claude-cli/"+claudeCodeVersion)
				req.Header.Set("x-app", "cli")
			} else if apiKey != "" {
				if model.Provider == goai.ProviderGitHubCopilot {
					req.Header.Set("Authorization", "Bearer "+apiKey)
					for k, v := range goai.CopilotHeaders() {
						req.Header.Set(k, v)
					}
					for k, v := range goai.BuildCopilotDynamicHeaders(convCtx.Messages) {
						req.Header.Set(k, v)
					}
				} else if model.Provider == goai.ProviderCloudflareAIGateway {
					req.Header.Set("cf-aig-authorization", "Bearer "+apiKey)
				} else {
					req.Header.Set("X-Api-Key", apiKey)
				}
			} else if hasFederation {
				retryCfg := goai.RetryConfigFromOptions(opts)
				client := retryCfg.NewHTTPClient()
				bearer, err := getAnthropicFederationBearer(ctx, client, federation)
				if err != nil {
					send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
					return
				}
				req.Header.Set("Authorization", "Bearer "+bearer)
			}
		}

		// Beta features
		var betas []string
		threadSession := anthropicThreadSession(model, opts)
		if !hasAnthropicBetaHeader(model.Headers, optHeaders) {
			if model.Reasoning && anthropicThinkingRequested(opts) && !compat.forceAdaptiveThinking {
				betas = append(betas, interleavedThinkingBeta)
			}
			if isAnthropicOAuthToken {
				betas = append(betas, anthropicFederationOAuthBeta)
			}
			if !compat.supportsEagerToolInputStreaming && len(convCtx.Tools) > 0 {
				betas = append(betas, fineGrainedToolStreamingBeta)
			}
			if len(compat.allowedFallbackModels) > 0 {
				betas = append(betas, serverSideFallbackBeta)
			}
			if compat.supportsMidConvoEffort {
				betas = append(betas, midConversationOutputConfigBeta, thinkingBindingControlsBeta)
			}
			_, nativeToolChanges := nativeInlineToolChanges(convCtx, compat)
			if nativeToolChanges {
				betas = append(betas, inlineToolsBeta)
			}
			if threadSession != "" {
				betas = append(betas, messageThreadsBeta)
			}
			if len(betas) > 0 {
				req.Header.Set("Anthropic-Beta", joinBetas(betas))
			}
		}

		goai.ApplyDefaultHeaders(req.Header, model.Headers)
		applySessionAffinity(req.Header, model, opts, env)
		goai.ApplyDefaultHeaders(req.Header, goai.RequestIdentityHeaders(model, opts))
		if opts != nil {
			goai.ApplyHeaders(req.Header, goai.WithOpenCodeSessionHeader(model.Provider, opts.SessionID, opts.Headers))
			goai.SuppressHeaders(req.Header, opts.SuppressHeaders)
		}

		retryCfg := goai.RetryConfigFromOptions(opts)
		client := retryCfg.NewHTTPClient()
		if opts != nil && opts.HTTPTransport != nil {
			client.Transport = opts.HTTPTransport
		}
		goai.GetLogger().Debug("HTTP request", "url", req.URL.String(), "provider", model.Provider, "model", model.ID, "retries", retryCfg.MaxRetries)
		var thread *anthropicThreadRequest
		var threadDiagnostics []goai.AssistantMessageDiagnostic
		sendPayload := func(payload []byte) (*http.Response, error) {
			attempt := req.Clone(ctx)
			attempt.Body = io.NopCloser(bytes.NewReader(payload))
			attempt.ContentLength = int64(len(payload))
			attempt.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
			return goai.DoObservedProviderStreamRequest(ctx, client, attempt, retryCfg, opts, func(response *http.Response) {
				goai.InvokeOnResponse(opts, response, model)
			})
		}
		sendRequest := func(full []byte) (*http.Response, error) {
			thread = nil
			if threadSession == "" || opts.DisableContinuation {
				return sendPayload(full)
			}
			var attempt []byte
			thread, attempt = prepareAnthropicThread(model, threadSession, req.Header.Get("Anthropic-Beta"), full)
			response, err := sendPayload(attempt)
			if err != nil || thread == nil {
				return response, err
			}
			var diagnostic *goai.AssistantMessageDiagnostic
			response, thread, diagnostic, err = retryRejectedAnthropicThread(ctx, response, thread, full, sendPayload)
			if diagnostic != nil {
				threadDiagnostics = append(threadDiagnostics, *diagnostic)
			}
			return response, err
		}
		failureMessage := func(reason goai.StopReason, err error) *goai.Message {
			if len(threadDiagnostics) == 0 && reason != goai.StopReasonAborted {
				return nil
			}
			message := &goai.Message{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID,
				Timestamp: time.Now().UnixMilli(), StopReason: reason, Usage: &goai.Usage{}, Diagnostics: threadDiagnostics}
			if reason != goai.StopReasonAborted {
				message.ErrorMessage = err.Error()
			}
			return message
		}
		resp, err := sendRequest(bodyJSON)
		if err != nil {
			if ctx.Err() != nil {
				goai.GetLogger().Debug("request aborted", "provider", model.Provider, "model", model.ID)
				send(&goai.ErrorEvent{Reason: goai.StopReasonAborted, Error: failureMessage(goai.StopReasonAborted, ctx.Err()), Err: ctx.Err()})
			} else {
				goai.GetLogger().Warn("network error", "provider", model.Provider, "model", model.ID, "error", err)
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: failureMessage(goai.StopReasonError, err), Err: err})
			}
			return
		}
		var fallbackDiagnostic *goai.AssistantMessageDiagnostic
		if resp.StatusCode == http.StatusBadRequest && ctx.Err() == nil && !remembered {
			fallbackContext, hasPreferred := withoutPreferredStrictTools(convCtx, compat.supportsStrictTools)
			if hasPreferred {
				original, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				if strictLimitError(original) {
					goai.InvokeOnResponse(opts, resp, model)
					if err := ctx.Err(); err != nil {
						send(&goai.ErrorEvent{Reason: goai.StopReasonAborted, Error: failureMessage(goai.StopReasonAborted, err), Err: err})
						return
					}
					rememberStrictToolLimitRejection(strictSessionID)
					bodyJSON, err = buildPayload(fallbackContext)
					if err != nil {
						send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: failureMessage(goai.StopReasonError, err), Err: err})
						return
					}
					resp, err = sendRequest(bodyJSON)
					if err != nil {
						reason := goai.StopReasonError
						if ctx.Err() != nil {
							reason = goai.StopReasonAborted
							err = ctx.Err()
						}
						send(&goai.ErrorEvent{Reason: reason, Error: failureMessage(reason, err), Err: err})
						return
					}
					fallbackDiagnostic = &goai.AssistantMessageDiagnostic{Type: "anthropic_strict_tools_fallback", Timestamp: time.Now().UnixMilli(), Error: goai.DiagnosticError{Message: string(original)}, Details: map[string]any{"reason": "strict_tool_limits_exceeded"}}
				} else {
					resp.Body = io.NopCloser(bytes.NewReader(original))
				}
			}
		}
		defer resp.Body.Close()

		goai.InvokeOnResponse(opts, resp, model)

		if resp.StatusCode != 200 {
			goai.GetLogger().Warn("HTTP error response", "status", resp.StatusCode, "provider", model.Provider, "model", model.ID)
			bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			err := fmt.Errorf("HTTP %d: %s", resp.StatusCode, bodyBytes)
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: failureMessage(goai.StopReasonError, err), Err: err})
			return
		}

		providerThinkingLevel := ""
		if compat.supportsMidConvoEffort && !anthropicThinkingDisabled(model, opts) {
			providerThinkingLevel = anthropicEffortForOptions(model, opts)
		}
		if fallbackDiagnostic != nil {
			threadDiagnostics = append(threadDiagnostics, *fallbackDiagnostic)
		}
		if len(threadDiagnostics) != 0 {
			originalSend := send
			send = func(event goai.Event) {
				switch e := event.(type) {
				case *goai.StartEvent:
					if e.Partial != nil {
						e.Partial.Diagnostics = append(e.Partial.Diagnostics, threadDiagnostics...)
					}
				}
				originalSend(event)
			}
		}
		if thread != nil {
			originalSend := send
			send = func(event goai.Event) {
				if done, ok := event.(*goai.DoneEvent); ok {
					thread.recordReply(model, opts, done.Message)
				}
				originalSend(event)
			}
		}
		processAnthropicStreamWithOptions(resp.Body, model, goai.ResolveContext(convCtx, false).Tools, providerThinkingLevel, opts, send, anthropicOAuthNames(model, opts))
	}()

	return ch
}

// --- Request ---

func marshalStreamingPayload(payload any) ([]byte, error) {
	if request, ok := payload.(anthropicRequest); ok {
		request.Stream = true
		return json.Marshal(request)
	}
	// Payload hooks can replace the request with an object, but the consumer
	// still expects an SSE response. Keep all other fields as raw JSON.
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) == 0 || raw[0] != '{' {
		return raw, err
	}
	var replacement map[string]json.RawMessage
	if err := json.Unmarshal(raw, &replacement); err != nil {
		return nil, err
	}
	replacement["stream"] = json.RawMessage(`true`)
	return json.Marshal(replacement)
}

type anthropicRequest struct {
	Model        string              `json:"model"`
	MaxTokens    int                 `json:"max_tokens"`
	System       json.RawMessage     `json:"system,omitempty"`
	Messages     []anthropicMessage  `json:"messages"`
	Stream       bool                `json:"stream"`
	Tools        []anthropicTool     `json:"tools,omitempty"`
	Temperature  *float64            `json:"temperature,omitempty"`
	Thinking     *anthropicThinking  `json:"thinking,omitempty"`
	OutputConfig *anthropicOutput    `json:"output_config,omitempty"`
	Fallbacks    []anthropicFallback `json:"fallbacks,omitempty"`
}

type anthropicFallback struct {
	Model string `json:"model"`
}

type anthropicThinking struct {
	Type         string                 `json:"type"`
	BudgetTokens int                    `json:"budget_tokens,omitempty"`
	Display      string                 `json:"display,omitempty"`
	BlockBinding *anthropicBlockBinding `json:"block_binding,omitempty"`
}

type anthropicBlockBinding struct {
	PrefixMismatchBehavior string `json:"prefix_mismatch_behavior"`
}

type anthropicOutput struct {
	Effort string `json:"effort,omitempty"`
}

func boolPtr(b bool) *bool { return &b }

type anthropicMessage struct {
	Role         string           `json:"role"`
	Content      interface{}      `json:"content"` // string or []anthropicContentBlock
	OutputConfig *anthropicOutput `json:"output_config,omitempty"`
}

type anthropicContentBlock struct {
	Type         string          `json:"type"`
	Text         string          `json:"text,omitempty"`
	ID           string          `json:"id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Input        json.RawMessage `json:"input,omitempty"`
	Tool         interface{}     `json:"tool,omitempty"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	Content      interface{}     `json:"content,omitempty"`
	IsError      *bool           `json:"is_error,omitempty"`
	CacheControl *cacheControl   `json:"cache_control,omitempty"`
	Thinking     string          `json:"thinking,omitempty"`
	Signature    *string         `json:"signature,omitempty"`

	// Image
	Source *anthropicImageSource `json:"source,omitempty"`
}

func anthropicImageBlock(block goai.ContentBlock) anthropicContentBlock {
	return anthropicContentBlock{Type: "image", Source: &anthropicImageSource{Type: "base64", MediaType: block.MimeType, Data: block.Data}}
}

type anthropicImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type cacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

type anthropicTool struct {
	Name                string          `json:"name"`
	Description         string          `json:"description"`
	InputSchema         json.RawMessage `json:"input_schema"`
	Strict              bool            `json:"strict,omitempty"`
	CacheControl        *cacheControl   `json:"cache_control,omitempty"`
	EagerInputStreaming *bool           `json:"eager_input_streaming,omitempty"`
	DeferLoading        bool            `json:"defer_loading,omitempty"`
}

func buildRequest(model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) anthropicRequest {
	compat := getAnthropicCompat(model)
	initialTools, nativeToolChanges := nativeInlineToolChanges(convCtx, compat)
	convCtx = goai.ResolveContext(convCtx, compat.supportsMidConvoSystemMessages)
	maxTokens := goai.ClampStreamMaxTokens(model, convCtx, opts)
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	req := anthropicRequest{
		Model:     model.ID,
		MaxTokens: maxTokens,
		Stream:    true,
	}
	if compat := getAnthropicCompat(model); len(compat.allowedFallbackModels) > 0 {
		for _, fallback := range compat.allowedFallbackModels {
			req.Fallbacks = append(req.Fallbacks, anthropicFallback{Model: fallback.Model})
		}
	}

	initialSystemText := convCtx.SystemPrompt

	// Temperature: gate on supportsTemperature and not-thinking (upstream parity)
	thinkingEnabled := anthropicThinkingRequested(opts)
	thinkingDisabled := anthropicThinkingDisabled(model, opts)
	useEffortMessages := compat.supportsMidConvoEffort && !thinkingDisabled
	supportsTemp := true
	if model.AnthropicCompat != nil && model.AnthropicCompat.SupportsTemperature != nil {
		supportsTemp = *model.AnthropicCompat.SupportsTemperature
	}

	// Configure thinking mode
	if opts != nil && opts.Temperature != nil && !thinkingEnabled && !compat.supportsMidConvoEffort && supportsTemp {
		req.Temperature = opts.Temperature
	}
	if thinkingDisabled {
		req.Thinking = &anthropicThinking{Type: "disabled"}
	} else if useEffortMessages {
		req.Thinking = &anthropicThinking{
			Type:         "adaptive",
			Display:      "summarized",
			BlockBinding: &anthropicBlockBinding{PrefixMismatchBehavior: "drop_block"},
		}
		// Per-message markers set each turn's effort. Keep the cached envelope
		// fixed at low so an organization effort cap cannot reject it.
		req.OutputConfig = &anthropicOutput{Effort: "low"}
	} else if model.Reasoning {
		if thinkingEnabled {
			if compat.forceAdaptiveThinking {
				req.Thinking = &anthropicThinking{Type: "adaptive", Display: "summarized"}
				if opts != nil && opts.Reasoning != nil {
					if effort, ok := goai.MapThinkingLevel(model, goai.ModelThinkingLevel(*opts.Reasoning)); ok && effort != "" {
						req.OutputConfig = &anthropicOutput{Effort: effort}
					}
				}
			} else {
				// Budget-based thinking: adjust max_tokens to accommodate thinking budget
				adjustedMax, budget := goai.AdjustMaxTokensForThinking(maxTokens, model.MaxTokens, *opts.Reasoning, opts.ThinkingBudgets)
				req.MaxTokens = adjustedMax
				req.Thinking = &anthropicThinking{Type: "enabled", BudgetTokens: budget, Display: "summarized"}
			}
		} else {
			// Explicitly disable thinking if the model supports an off state. Some
			// upstream model metadata marks off as unsupported with a nil mapping; in
			// that case omit the thinking block entirely.
			if off, ok := model.ThinkingLevelMap[goai.ThinkingOff]; !ok || off != nil {
				req.Thinking = &anthropicThinking{Type: "disabled"}
			}
		}
	}

	// The leading system message supplies request-level prompt/tools only.
	// Later positional system updates remain in the conversation.
	conversationMessages := convCtx.Messages
	if len(conversationMessages) > 0 && conversationMessages[0].Role == goai.RoleSystem {
		initial := conversationMessages[0]
		text := goai.RenderSystemMessageText(initial)
		if len(initial.ToolsAdded) > 0 || text != "" {
			if text != "" {
				initialSystemText = text
			}
			conversationMessages = conversationMessages[1:]
		}
	}
	systemCache := resolveCacheControl(model, opts)
	var system []anthropicContentBlock
	if anthropicOAuthToken(model, opts) {
		system = append(system, anthropicContentBlock{Type: "text", Text: "You are Claude Code, Anthropic's official CLI for Claude.", CacheControl: systemCache})
	}
	if initialSystemText != "" {
		system = append(system, anthropicContentBlock{Type: "text", Text: goai.SanitizeSurrogates(initialSystemText), CacheControl: systemCache})
	}
	if len(system) > 0 {
		req.System, _ = json.Marshal(system)
	}
	// Convert messages with cross-provider normalization
	transformed := goai.TransformMessages(conversationMessages, model)
	compatForDeferred := getAnthropicCompat(model)
	canonicalizeOAuthTools := anthropicOAuthNames(model, opts)
	namingModel := model
	if canonicalizeOAuthTools {
		copyModel := *model
		copyModel.Provider = goai.ProviderGitHubCopilot
		namingModel = &copyModel
	}
	deferredPlan := goai.PlanDeferredTools(convCtx, compatForDeferred.supportsToolReferences, canonicalizeOAuthTools)
	toolCallIDMap := make(map[string]string) // original → normalized
	toolResultGroup := -1
	var pendingInlineUpdates []anthropicMessage
	for _, m := range transformed {
		if m.Role != goai.RoleToolResult {
			toolResultGroup = -1
		}
		switch m.Role {
		case goai.RoleSystem:
			var blocks []anthropicContentBlock
			if text := goai.RenderSystemMessageText(m); strings.TrimSpace(text) != "" {
				blocks = append(blocks, anthropicContentBlock{Type: "text", Text: goai.SanitizeSurrogates(text)})
			}
			if nativeToolChanges {
				addedNames := map[string]bool{}
				for _, tool := range m.ToolsAdded {
					addedNames[tool.Name] = true
				}
				for _, removed := range m.ToolsRemoved {
					if addedNames[removed.Name] {
						continue
					}
					name := toClaudeCodeToolName(removed.Name, model)
					if canonicalizeOAuthTools {
						name = toClaudeCodeToolName(removed.Name, &goai.Model{Provider: goai.ProviderGitHubCopilot})
					}
					blocks = append(blocks, anthropicContentBlock{Type: "tool_removal", Tool: map[string]interface{}{"type": "tool_reference", "name": name}})
				}
				for _, added := range m.ToolsAdded {
					blocks = append(blocks, anthropicContentBlock{Type: "tool_addition", Tool: map[string]interface{}{"type": "tool_definition", "definition": convertInlineTool(added, compat, canonicalizeOAuthTools, model)}})
				}
			}
			if len(blocks) > 0 {
				update := anthropicMessage{Role: "system", Content: blocks}
				if nativeToolChanges {
					// Keep native updates before the next reply, not before
					// the user or tool results that precede that reply.
					pendingInlineUpdates = append(pendingInlineUpdates, update)
				} else {
					req.Messages = append(req.Messages, update)
				}
			}

		case goai.RoleUser:
			// Check for image content
			hasImages := false
			for _, b := range m.Content {
				if b.Type == "image" {
					hasImages = true
					break
				}
			}
			if hasImages {
				var blocks []anthropicContentBlock
				for _, b := range m.Content {
					switch b.Type {
					case "text":
						blocks = append(blocks, anthropicContentBlock{Type: "text", Text: goai.SanitizeSurrogates(b.Text)})
					case "image":
						blocks = append(blocks, anthropicContentBlock{
							Type: "image",
							Source: &anthropicImageSource{
								Type:      "base64",
								MediaType: b.MimeType,
								Data:      b.Data,
							},
						})
					}
				}
				req.Messages = append(req.Messages, anthropicMessage{Role: "user", Content: blocks})
			} else {
				text := goai.SanitizeSurrogates(extractText(m.Content))
				if resolveCacheControl(model, opts) != nil {
					req.Messages = append(req.Messages, anthropicMessage{Role: "user", Content: []anthropicContentBlock{{Type: "text", Text: text}}})
				} else {
					req.Messages = append(req.Messages, anthropicMessage{
						Role:    "user",
						Content: text,
					})
				}
			}
		case goai.RoleAssistant:
			var blocks []anthropicContentBlock
			compat := getAnthropicCompat(model)
			for _, c := range m.Content {
				switch c.Type {
				case "thinking":
					if strings.TrimSpace(c.Thinking) == "" {
						continue
					}
					if c.ThinkingSignature == "" || strings.TrimSpace(c.ThinkingSignature) == "" {
						if compat.allowEmptySignature {
							empty := ""
							blocks = append(blocks, anthropicContentBlock{Type: "thinking", Thinking: goai.SanitizeSurrogates(c.Thinking), Signature: &empty})
						} else {
							blocks = append(blocks, anthropicContentBlock{Type: "text", Text: goai.SanitizeSurrogates(c.Thinking)})
						}
					} else {
						signature := c.ThinkingSignature
						blocks = append(blocks, anthropicContentBlock{Type: "thinking", Thinking: goai.SanitizeSurrogates(c.Thinking), Signature: &signature})
					}
				case "text":
					blocks = append(blocks, anthropicContentBlock{Type: "text", Text: c.Text})
				case "toolCall":
					inputJSON, _ := json.Marshal(c.Arguments)
					normID := normalizeAnthropicToolCallID(c.ID)
					if normID != c.ID {
						toolCallIDMap[c.ID] = normID
					}
					blocks = append(blocks, anthropicContentBlock{
						Type:  "tool_use",
						ID:    normID,
						Name:  toClaudeCodeToolName(c.Name, namingModel),
						Input: inputJSON,
					})
				}
			}
			if len(blocks) > 0 && len(pendingInlineUpdates) > 0 {
				req.Messages = append(req.Messages, pendingInlineUpdates...)
				pendingInlineUpdates = pendingInlineUpdates[:0]
			}
			if useEffortMessages && m.Api == goai.ApiAnthropicMessages && m.Provider == model.Provider && isAnthropicEffort(m.ProviderThinkingLevel) && len(blocks) > 0 {
				req.Messages = append(req.Messages, anthropicMessage{Role: "system", Content: []anthropicContentBlock{}, OutputConfig: &anthropicOutput{Effort: m.ProviderThinkingLevel}})
			}
			req.Messages = append(req.Messages, anthropicMessage{Role: "assistant", Content: blocks})
		case goai.RoleToolResult:
			toolUseID := m.ToolCallID
			if mapped, ok := toolCallIDMap[toolUseID]; ok {
				toolUseID = mapped
			}
			refs := goai.DeferredToolsForMarker(deferredPlan, m.AddedToolNames, canonicalizeOAuthTools)
			var resultContent interface{}
			var trailing []anthropicContentBlock
			if len(refs) > 0 {
				var refBlocks []map[string]string
				for _, t := range refs {
					refBlocks = append(refBlocks, map[string]string{"type": "tool_reference", "tool_name": toClaudeCodeToolName(t.Name, namingModel)})
				}
				resultContent = refBlocks
				for _, block := range m.Content {
					switch block.Type {
					case "text":
						if strings.TrimSpace(block.Text) != "" {
							trailing = append(trailing, anthropicContentBlock{Type: "text", Text: block.Text})
						}
					case "image":
						trailing = append(trailing, anthropicImageBlock(block))
					}
				}
			} else {
				var content []anthropicContentBlock
				plainText, imageRun := true, false
				for _, block := range m.Content {
					switch block.Type {
					case "text":
						plainText = plainText && !block.TextSignaturePresent && block.TextSignature == ""
						content = append(content, anthropicContentBlock{Type: "text", Text: block.Text})
						imageRun = false
					case "image":
						plainText = false
						if m.IsError {
							if !imageRun {
								content = append(content, anthropicContentBlock{Type: "text", Text: "(image attached after the tool results)"})
							}
							imageRun = true
							trailing = append(trailing, anthropicImageBlock(block))
						} else {
							content = append(content, anthropicImageBlock(block))
						}
					default:
						plainText = false
					}
				}
				if len(trailing) > 0 {
					trailing = append([]anthropicContentBlock{{Type: "text", Text: fmt.Sprintf("Images from tool result %s:", m.ToolCallID)}}, trailing...)
				}
				if len(content) == 0 {
					resultContent = ""
				} else if plainText {
					text := make([]string, len(content))
					for i, block := range content {
						text[i] = goai.SanitizeSurrogates(block.Text)
					}
					resultContent = strings.Join(text, "\n")
				} else {
					resultContent = content
				}
			}
			resultBlock := anthropicContentBlock{Type: "tool_result", ToolUseID: toolUseID, Content: resultContent, IsError: boolPtr(m.IsError)}
			if toolResultGroup < 0 {
				req.Messages = append(req.Messages, anthropicMessage{Role: "user", Content: []anthropicContentBlock{resultBlock}})
				toolResultGroup = len(req.Messages) - 1
			} else {
				existing := req.Messages[toolResultGroup].Content.([]anthropicContentBlock)
				index := 0
				for index < len(existing) && existing[index].Type == "tool_result" {
					index++
				}
				existing = append(existing, anthropicContentBlock{})
				copy(existing[index+1:], existing[index:])
				existing[index] = resultBlock
				req.Messages[toolResultGroup].Content = existing
			}
			req.Messages[toolResultGroup].Content = append(req.Messages[toolResultGroup].Content.([]anthropicContentBlock), trailing...)
		}
	}
	req.Messages = append(req.Messages, pendingInlineUpdates...)

	// Convert tools
	cc := resolveCacheControl(model, opts)
	compatForTools := getAnthropicCompat(model)
	activeTools := append([]goai.Tool{}, deferredPlan.Immediate...)
	if nativeToolChanges {
		activeTools = append([]goai.Tool{}, initialTools...)
	} else {
		activeTools = append(activeTools, deferredPlan.Deferred...)
	}
	if len(activeTools) == 0 {
		activeTools = convCtx.Tools
	}
	deferredNames := map[string]bool{}
	for _, t := range deferredPlan.Deferred {
		deferredNames[t.Name] = true
	}
	for i, t := range activeTools {
		parameters, strictTool := anthropicToolInputSchema(t, compatForTools.supportsStrictTools)
		tool := anthropicTool{
			Name:        toClaudeCodeToolName(t.Name, namingModel),
			Description: t.Description,
			InputSchema: parameters,
			Strict:      strictTool,
		}
		if compatForTools.supportsEagerToolInputStreaming {
			tool.EagerInputStreaming = boolPtr(true)
		}
		if !nativeToolChanges && deferredNames[t.Name] {
			tool.DeferLoading = true
		}
		if cc != nil && compatForTools.supportsCacheControlOnTools && i == len(activeTools)-1 {
			tool.CacheControl = cc
		}
		req.Tools = append(req.Tools, tool)
	}

	if nativeToolChanges {
		req.Tools = append(req.Tools, anthropicTool{
			Name:         "__pi_deferred_placeholder__",
			Description:  "Reserved placeholder. Never available. Never call this.",
			InputSchema:  json.RawMessage(`{"type":"object","properties":{},"required":[]}`),
			DeferLoading: true,
		})
	}

	// Cache the final eligible user/system content block, never an inline tool definition.
	if cc != nil && len(req.Messages) > 0 {
		last := &req.Messages[len(req.Messages)-1]
		if last.Role == "user" || last.Role == "system" {
			if blocks, ok := last.Content.([]anthropicContentBlock); ok && len(blocks) > 0 {
				switch blocks[len(blocks)-1].Type {
				case "text", "image", "tool_result", "tool_addition", "tool_removal":
					blocks[len(blocks)-1].CacheControl = cc
					last.Content = blocks
				}
			}
		}
	}
	if useEffortMessages {
		// The empty effort control is not cacheable content. Append it only
		// after the existing cache policy has examined the conversation.
		req.Messages = append(req.Messages, anthropicMessage{Role: "system", Content: []anthropicContentBlock{}, OutputConfig: &anthropicOutput{Effort: anthropicEffortForOptions(model, opts)}})
	}

	return req
}

func anthropicThinkingRequested(opts *goai.StreamOptions) bool {
	return opts != nil && opts.Reasoning != nil && *opts.Reasoning != "" && *opts.Reasoning != "off"
}

// A nil reasoning option retains managed-effort defaults. An explicit off
// request disables thinking unless the model advertises off as unsupported.
func anthropicThinkingDisabled(model *goai.Model, opts *goai.StreamOptions) bool {
	if !model.Reasoning || opts == nil || opts.Reasoning == nil {
		return false
	}
	level := string(*opts.Reasoning)
	if level != "" && level != "off" {
		return false
	}
	if mapped, ok := model.ThinkingLevelMap[goai.ThinkingOff]; ok && mapped == nil {
		return false
	}
	return true
}

func anthropicEffortForOptions(model *goai.Model, opts *goai.StreamOptions) string {
	if opts != nil && opts.Reasoning != nil {
		if effort, ok := goai.MapThinkingLevel(model, goai.ModelThinkingLevel(*opts.Reasoning)); ok && isAnthropicEffort(effort) {
			return effort
		}
	}
	return "high"
}

func isAnthropicEffort(value string) bool {
	switch value {
	case "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func extractText(blocks []goai.ContentBlock) string {
	for _, b := range blocks {
		if b.Type == "text" {
			return b.Text
		}
	}
	return ""
}

// --- SSE processing ---

func processAnthropicStream(body io.Reader, model *goai.Model, tools []goai.Tool, providerThinkingLevel string, send func(goai.Event), oauthNames ...bool) {
	processAnthropicStreamWithOptions(body, model, tools, providerThinkingLevel, nil, send, oauthNames...)
}

func processAnthropicStreamWithOptions(body io.Reader, model *goai.Model, tools []goai.Tool, providerThinkingLevel string, opts *goai.StreamOptions, send func(goai.Event), oauthNames ...bool) {
	namingModel := model
	if len(oauthNames) > 0 && oauthNames[0] {
		copyModel := *model
		copyModel.Provider = goai.ProviderGitHubCopilot
		namingModel = &copyModel
	}
	partial := &goai.Message{
		Role:       goai.RoleAssistant,
		Api:        model.Api,
		Provider:   model.Provider,
		Model:      model.ID,
		Usage:      &goai.Usage{},
		StopReason: goai.StopReasonPending,
	}
	if providerThinkingLevel != "" {
		partial.ProviderThinkingLevel = providerThinkingLevel
	}

	send(&goai.StartEvent{Partial: partial})

	usageModel := model
	toolStreams := map[int]*jsonparse.ToolCallArgumentsStream{}
	var inputTransformations []map[string]any
	sawMessageStart := false
	sawMessageStop := false
	events := sse.Parse(body)
	for evt := range events {
		if evt.Event == sse.EventError {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: fmt.Errorf("SSE stream error: %s", evt.Data)})
			return
		}
		if !isAnthropicMessageEvent(evt.Event) {
			continue
		}
		if opts != nil && opts.OnProviderStreamEvent != nil {
			var providerEvent map[string]any
			if err := unmarshalAnthropicSSE(evt.Data, &providerEvent); err == nil {
				if err := opts.OnProviderStreamEvent(providerEvent, model); err != nil {
					send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: err})
					return
				}
			}
		}
		switch evt.Event {
		case "content_block_start":
			var data struct {
				Index        int `json:"index"`
				ContentBlock struct {
					Type      string `json:"type"`
					ID        string `json:"id,omitempty"`
					Name      string `json:"name,omitempty"`
					Text      string `json:"text,omitempty"`
					Thinking  string `json:"thinking,omitempty"`
					Signature string `json:"signature,omitempty"`
				} `json:"content_block"`
			}
			if err := unmarshalAnthropicSSE(evt.Data, &data); err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: anthropicSSEParseError(evt, err)})
				return
			}
			if data.ContentBlock.Type == "fallback" {
				if len(partial.Content) > 0 {
					partial.StopReason = goai.StopReasonError
					partial.ErrorMessage = "Anthropic performed an unsupported mid-output model fallback"
					send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: fmt.Errorf("%s", partial.ErrorMessage)})
					return
				}
				continue
			}
			switch data.ContentBlock.Type {
			case "text":
				partial.Content = append(partial.Content, goai.ContentBlock{Type: "text", Text: data.ContentBlock.Text})
				send(&goai.TextStartEvent{ContentIndex: data.Index, Partial: partial})
			case "thinking":
				partial.Content = append(partial.Content, goai.ContentBlock{Type: "thinking", Thinking: data.ContentBlock.Thinking, ThinkingSignature: data.ContentBlock.Signature})
				send(&goai.ThinkingStartEvent{ContentIndex: data.Index, Partial: partial})
			case "tool_use":
				partial.Content = append(partial.Content, goai.ContentBlock{
					Type: "toolCall",
					ID:   data.ContentBlock.ID,
					Name: fromClaudeCodeToolName(data.ContentBlock.Name, tools, namingModel),
				})
				send(&goai.ToolCallStartEvent{ContentIndex: data.Index, Partial: partial})
			}

		case "content_block_delta":
			var data struct {
				Index int `json:"index"`
				Delta struct {
					Type        string                 `json:"type"`
					Text        string                 `json:"text,omitempty"`
					Thinking    string                 `json:"thinking,omitempty"`
					Signature   string                 `json:"signature,omitempty"`
					PartialJSON jsonparse.ArgumentText `json:"partial_json,omitempty"`
				} `json:"delta"`
			}
			if err := unmarshalAnthropicSSE(evt.Data, &data); err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: anthropicSSEParseError(evt, err)})
				return
			}
			idx := data.Index
			if idx >= len(partial.Content) {
				continue
			}
			switch data.Delta.Type {
			case "text_delta":
				partial.Content[idx].Text += data.Delta.Text
				send(&goai.TextDeltaEvent{ContentIndex: idx, Delta: data.Delta.Text, Partial: partial})
			case "thinking_delta":
				partial.Content[idx].Thinking += data.Delta.Thinking
				send(&goai.ThinkingDeltaEvent{ContentIndex: idx, Delta: data.Delta.Thinking, Partial: partial})
			case "signature_delta":
				partial.Content[idx].ThinkingSignature += data.Delta.Signature
			case "input_json_delta":
				stream := toolStreams[idx]
				if stream == nil {
					stream = &jsonparse.ToolCallArgumentsStream{}
					toolStreams[idx] = stream
				}
				partial.Content[idx].SetStreamingArguments(stream.Append(string(data.Delta.PartialJSON)), "")
				send(&goai.ToolCallDeltaEvent{ContentIndex: idx, Delta: string(data.Delta.PartialJSON), Partial: partial})
			}

		case "content_block_stop":
			var data struct {
				Index int `json:"index"`
			}
			if err := unmarshalAnthropicSSE(evt.Data, &data); err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: anthropicSSEParseError(evt, err)})
				return
			}
			idx := data.Index
			if idx >= len(partial.Content) {
				continue
			}
			c := partial.Content[idx]
			switch c.Type {
			case "text":
				send(&goai.TextEndEvent{ContentIndex: idx, Content: c.Text, Partial: partial})
			case "thinking":
				send(&goai.ThinkingEndEvent{ContentIndex: idx, Content: c.Thinking, Partial: partial})
			case "toolCall":
				if stream := toolStreams[idx]; stream != nil {
					args, diagnostic := stream.Finish()
					partial.Content[idx].SetStreamingArguments(args, diagnostic)
				}
				call := goai.ToolCall{Type: "toolCall", ID: c.ID, Name: c.Name, Arguments: partial.Content[idx].Arguments, ArgumentsError: partial.Content[idx].ArgumentsError}
				if partial.Content[idx].HasStreamingArguments() {
					call.SetStreamingArguments(call.Arguments, call.ArgumentsError)
				}
				send(&goai.ToolCallEndEvent{
					ContentIndex: idx,
					ToolCall:     call,
					Partial:      partial,
				})
			}

		case "message_delta":
			var data struct {
				InputTransformations []map[string]any `json:"input_transformations"`
				Delta                struct {
					StopReason  string `json:"stop_reason"`
					StopDetails struct {
						Explanation string `json:"explanation"`
					} `json:"stop_details"`
				} `json:"delta"`
				Usage *anthropicUsage `json:"usage"`
			}
			if err := unmarshalAnthropicSSE(evt.Data, &data); err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: anthropicSSEParseError(evt, err)})
				return
			}
			if data.InputTransformations != nil {
				inputTransformations = data.InputTransformations
			}
			applyAnthropicUsage(partial.Usage, data.Usage, usageModel, false)
			if data.Delta.StopReason != "" {
				partial.RawStopReason = data.Delta.StopReason
			}

			switch data.Delta.StopReason {
			case "end_turn", "pause_turn", "stop_sequence":
				partial.StopReason = goai.StopReasonStop
			case "max_tokens":
				partial.StopReason = goai.StopReasonLength
			case "tool_use":
				partial.StopReason = goai.StopReasonToolUse
			case "refusal":
				partial.StopReason = goai.StopReasonError
				if data.Delta.StopDetails.Explanation != "" {
					partial.ErrorMessage = data.Delta.StopDetails.Explanation
				} else {
					partial.ErrorMessage = "The model refused to complete the request"
				}
			case "sensitive":
				partial.StopReason = goai.StopReasonError
				partial.ErrorMessage = "Provider stopped with: sensitive"
			}

		case "message_start":
			sawMessageStart = true
			var data struct {
				Message struct {
					ID                   string           `json:"id"`
					Model                string           `json:"model"`
					Usage                anthropicUsage   `json:"usage"`
					InputTransformations []map[string]any `json:"input_transformations"`
				} `json:"message"`
			}
			if err := unmarshalAnthropicSSE(evt.Data, &data); err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: anthropicSSEParseError(evt, err)})
				return
			}
			partial.ResponseID = data.Message.ID
			if data.Message.InputTransformations != nil {
				inputTransformations = data.Message.InputTransformations
			}
			if data.Message.Model != "" && data.Message.Model != model.ID {
				partial.ResponseModel = data.Message.Model
				for _, fallback := range getAnthropicCompat(model).allowedFallbackModels {
					if fallback.Provider == model.Provider && fallback.Model == data.Message.Model {
						copy := *model
						copy.ID = data.Message.Model
						copy.Cost = fallback.Cost
						usageModel = &copy
						break
					}
				}
			}
			applyAnthropicUsage(partial.Usage, &data.Message.Usage, usageModel, true)

		case "message_stop":
			sawMessageStop = true
		}
	}

	if sawMessageStart && !sawMessageStop {
		send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: fmt.Errorf("anthropic stream ended before message_stop")})
		return
	}

	partial.Timestamp = time.Now().UnixMilli()

	if partial.StopReason == goai.StopReasonPending {
		partial.StopReason = goai.StopReasonError
		partial.ErrorMessage = "Anthropic stream ended without a stop reason"
		send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: fmt.Errorf("anthropic stream ended without a stop reason")})
		return
	}
	if partial.StopReason == goai.StopReasonError {
		send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: fmt.Errorf("%s", partial.ErrorMessage)})
		return
	}
	if len(inputTransformations) > 0 {
		transformations := make([]any, 0, len(inputTransformations))
		for _, transformation := range inputTransformations {
			transformations = append(transformations, map[string]any{
				"type": transformation["type"], "path": transformation["path"], "reason": transformation["reason"],
			})
		}
		partial.Diagnostics = append(partial.Diagnostics, goai.AssistantMessageDiagnostic{
			Type: "anthropic_input_transformations", Timestamp: time.Now().UnixMilli(),
			Details: map[string]any{"transformations": transformations},
		})
	}

	send(&goai.DoneEvent{Reason: partial.StopReason, Message: partial})
}

func isAnthropicMessageEvent(event string) bool {
	switch event {
	case "message_start", "message_delta", "message_stop", "content_block_start", "content_block_delta", "content_block_stop":
		return true
	default:
		return false
	}
}

func unmarshalAnthropicSSE(data string, target any) error {
	originalErr := json.Unmarshal([]byte(data), target)
	if originalErr == nil {
		return nil
	}
	repaired := repairAnthropicSSEJSON(data)
	if repaired == data {
		return originalErr
	}
	return json.Unmarshal([]byte(repaired), target)
}

func repairAnthropicSSEJSON(data string) string {
	var repaired strings.Builder
	inString := false
	for i := 0; i < len(data); i++ {
		char := data[i]
		if !inString {
			repaired.WriteByte(char)
			if char == '"' {
				inString = true
			}
			continue
		}
		if char == '"' {
			repaired.WriteByte(char)
			inString = false
			continue
		}
		if char == '\\' && i+1 >= len(data) {
			repaired.WriteString(`\\`)
			continue
		}
		if char == '\\' {
			next := data[i+1]
			if strings.ContainsRune("\"\\/bfnrt", rune(next)) {
				repaired.WriteByte(char)
				repaired.WriteByte(next)
				i++
				continue
			}
			if next == 'u' && i+5 < len(data) {
				valid := true
				for _, digit := range data[i+2 : i+6] {
					if !strings.ContainsRune("0123456789abcdefABCDEF", rune(digit)) {
						valid = false
						break
					}
				}
				if valid {
					repaired.WriteString(data[i : i+6])
					i += 5
					continue
				}
			}
			repaired.WriteString(`\\`)
			continue
		}
		switch char {
		case '\b':
			repaired.WriteString(`\b`)
		case '\f':
			repaired.WriteString(`\f`)
		case '\n':
			repaired.WriteString(`\n`)
		case '\r':
			repaired.WriteString(`\r`)
		case '\t':
			repaired.WriteString(`\t`)
		default:
			if char < 0x20 {
				fmt.Fprintf(&repaired, `\u%04x`, char)
			} else {
				repaired.WriteByte(char)
			}
		}
	}
	return repaired.String()
}

func anthropicSSEParseError(evt sse.SSEEvent, err error) error {
	raw := strings.Join(evt.Raw, `\n`)
	if raw == "" {
		raw = "data: " + evt.Data
	}
	//lint:ignore ST1005 upstream pi-ai exact error string starts with a capital letter.
	return fmt.Errorf("Could not parse Anthropic SSE event %s: %s; data=%s; raw=%s", evt.Event, err.Error(), evt.Data, raw)
}

func computeCosts(usage *goai.Usage, model *goai.Model) {
	usage.Cost = goai.CalculateCost(model, usage)
}

// normalizeAnthropicToolCallID sanitizes tool call IDs for Anthropic's requirements:
// ^[a-zA-Z0-9_-]+$ max 64 characters.
var anthropicToolCallIDRegex = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func normalizeAnthropicToolCallID(id string) string {
	normalized := anthropicToolCallIDRegex.ReplaceAllString(id, "_")
	if len(normalized) > 64 {
		normalized = normalized[:64]
	}
	return normalized
}

func nativeInlineToolChanges(ctx *goai.Context, compat anthropicCompat) ([]goai.Tool, bool) {
	if ctx == nil || !compat.supportsMidConvoSystemMessages || !compat.supportsMidConvoToolChanges {
		return nil, false
	}
	transcript := goai.NormalizeContext(ctx)
	if len(transcript.Messages) == 0 || transcript.Messages[0].Role != goai.RoleSystem {
		return nil, false
	}
	initial := transcript.Messages[0].ToolsAdded
	return initial, len(initial) > 0
}

func convertInlineTool(tool goai.Tool, compat anthropicCompat, oauth bool, model *goai.Model) anthropicTool {
	parameters, strict := anthropicToolInputSchema(tool, compat.supportsStrictTools)
	name := toClaudeCodeToolName(tool.Name, model)
	if oauth {
		name = toClaudeCodeToolName(tool.Name, &goai.Model{Provider: goai.ProviderGitHubCopilot})
	}
	definition := anthropicTool{Name: name, Description: tool.Description, InputSchema: parameters, Strict: strict}
	if compat.supportsEagerToolInputStreaming {
		definition.EagerInputStreaming = boolPtr(true)
	}
	return definition
}

func anthropicOAuthNames(model *goai.Model, opts *goai.StreamOptions) bool {
	if model.Provider != goai.ProviderAnthropic {
		return usesClaudeCodeToolNames(model)
	}
	return (opts == nil || opts.ClaudeCodeToolNames == nil || *opts.ClaudeCodeToolNames) && anthropicOAuthToken(model, opts)
}

func anthropicOAuthToken(model *goai.Model, opts *goai.StreamOptions) bool {
	if model.Provider != goai.ProviderAnthropic {
		return false
	}
	env := goai.ProviderEnvFromOptions(opts)
	token := goai.GetProviderEnvValue("ANTHROPIC_AUTH_TOKEN", env)
	if token != "" {
		return strings.Contains(token, "sk-ant-oat")
	}
	return strings.Contains(goai.ResolveAPIKey(model, opts), "sk-ant-oat")
}
