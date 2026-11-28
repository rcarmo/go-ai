// Package openairesponses implements the OpenAI Responses API provider.
//
// This handles the newer OpenAI Responses API (used by GPT-5.x, o-series, Codex).
// Also serves as the base for Azure OpenAI Responses.
package openairesponses

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	urlpkg "net/url"
	"strconv"
	"strings"
	"time"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/internal/jsonparse"
	"github.com/rcarmo/go-ai/internal/responsestream"
	"github.com/rcarmo/go-ai/transports/sse"
)

const chatGPTUsageURL = "https://chatgpt.com/settings/usage"

func init() {
	goai.RegisterApi(&goai.ApiProvider{
		Api:          goai.ApiOpenAIResponses,
		Stream:       streamResponses,
		StreamSimple: streamResponsesSimple,
	})
	goai.RegisterApi(&goai.ApiProvider{
		Api:          goai.ApiAzureOpenAIResponses,
		Stream:       streamResponses,
		StreamSimple: streamResponsesSimple,
	})
}

func streamResponsesSimple(ctx context.Context, model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	return streamResponses(ctx, model, convCtx, opts)
}

func streamResponses(ctx context.Context, model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	ch := make(chan goai.Event, 32)
	send := goai.NewAssistantEventSender(ch)

	go func() {
		defer close(ch)

		goai.GetLogger().Debug("stream start", "api", "openai-responses", "provider", model.Provider, "model", model.ID)

		apiKey := goai.ResolveAPIKey(model, opts)
		var optHeaders map[string]string
		var suppressHeaders []string
		if opts != nil {
			optHeaders = opts.Headers
			suppressHeaders = opts.SuppressHeaders
		}
		if apiKey == "" && !hasResponsesAuthHeader(model, goai.MergeProviderHeaders(model.Headers, optHeaders, suppressHeaders)) {
			//lint:ignore ST1005 upstream pi-ai exact error string starts with a capital letter.
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: fmt.Errorf("No API key for provider: %s", model.Provider)})
			return
		}

		baseURL := model.BaseURL
		requestModelID := model.ID
		var azureAPIVersion string
		if model.Api == goai.ApiAzureOpenAIResponses {
			var err error
			baseURL, requestModelID, azureAPIVersion, err = resolveAzureResponsesConfig(model, opts)
			if err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
				return
			}
		} else if goai.IsCloudflareProvider(model.Provider) {
			baseURL = goai.ResolveCloudflareBaseURL(model, goai.ProviderEnvFromOptions(opts))
		}

		compat := getResponsesCompat(model)
		transcriptPlan := newResponsesTranscriptPlan(convCtx, compat)
		declarations := convCtx.Tools
		if transcriptPlan != nil {
			declarations = transcriptPlan.declarations()
		}
		for _, tool := range declarations {
			if _, err := convertResponsesTool(tool, compat.supportsStrictMode, compat.supportsGrammarTools); err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
				return
			}
		}
		if err := validateResponsesGrammarContext(convCtx, compat.supportsGrammarTools); err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}
		body := buildRequest(model, convCtx, opts, transcriptPlan)
		body.Model = requestModelID
		if body.buildError != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: body.buildError})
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

		url := strings.TrimRight(baseURL, "/") + "/responses"
		if model.Api == goai.ApiAzureOpenAIResponses && azureAPIVersion != "" {
			url += "?api-version=" + urlpkg.QueryEscape(azureAPIVersion)
		}
		req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyJSON))
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}

		req.Header.Set("Content-Type", "application/json")
		applyResponsesAuthHeaders(req, model, apiKey)
		req.Header.Set("Accept", "text/event-stream")
		// Retention none suppresses generated affinity, not caller headers.
		if model.Api != goai.ApiAzureOpenAIResponses && opts != nil && opts.SessionID != "" &&
			goai.ResolveCacheRetention(opts.CacheRetention, opts.Env) != goai.CacheRetentionNone {
			compat := getResponsesCompat(model)
			switch compat.sessionAffinityFormat {
			case "openrouter":
				req.Header.Set("x-session-id", opts.SessionID)
			default:
				if compat.sessionAffinityFormat == "openai" {
					req.Header.Set("session-id", opts.SessionID)
				}
				req.Header.Set("x-client-request-id", opts.SessionID)
			}
		}

		// Dynamic Copilot headers
		if model.Api != goai.ApiAzureOpenAIResponses && model.Provider == goai.ProviderGitHubCopilot {
			for k, v := range goai.BuildCopilotDynamicHeaders(convCtx.Messages) {
				req.Header.Set(k, v)
			}
		}

		if opts != nil {
			goai.ApplyHeaders(req.Header, goai.WithOpenCodeSessionHeader(model.Provider, opts.SessionID, opts.Headers))
		}
		goai.ApplyDefaultHeaders(req.Header, goai.WithOpenCodeSessionHeader(model.Provider, goai.SessionIDFromOptions(opts), model.Headers, model.BaseURL))
		goai.ApplyDefaultHeaders(req.Header, goai.RequestIdentityHeaders(model, opts))
		if opts != nil {
			goai.SuppressHeaders(req.Header, opts.SuppressHeaders)
		}

		retryCfg := goai.RetryConfigFromOptions(opts)
		client := retryCfg.NewHTTPClient()
		if opts != nil && opts.HTTPTransport != nil {
			client.Transport = opts.HTTPTransport
		}
		protectAzureAPIKeyRedirects(client, req, model)
		goai.GetLogger().Debug("HTTP request", "url", req.URL.String(), "provider", model.Provider, "model", model.ID, "retries", retryCfg.MaxRetries)
		resp, err := goai.DoObservedProviderStreamRequest(ctx, client, req, retryCfg, opts, func(response *http.Response) {
			goai.InvokeOnResponse(opts, response, model)
		})
		if err != nil {
			if ctx.Err() != nil {
				goai.GetLogger().Debug("request aborted", "provider", model.Provider, "model", model.ID)
				send(&goai.ErrorEvent{Reason: goai.StopReasonAborted, Err: ctx.Err()})
			} else {
				goai.GetLogger().Warn("network error", "provider", model.Provider, "model", model.ID, "error", err)
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			}
			return
		}
		defer resp.Body.Close()

		goai.InvokeOnResponse(opts, resp, model)

		if resp.StatusCode != 200 {
			goai.GetLogger().Warn("HTTP error response", "status", resp.StatusCode, "provider", model.Provider, "model", model.ID)
			bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			message := fmt.Sprintf("%s API error (%d): %s", model.Provider, resp.StatusCode, addChatGPTUsageGuidance(string(bodyBytes)))
			failure := &goai.Message{
				Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID,
				Content: []goai.ContentBlock{}, Usage: &goai.Usage{}, StopReason: goai.StopReasonError,
				ErrorMessage: message, ErrorMessagePresent: true, Timestamp: time.Now().UnixMilli(),
			}
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: failure, Err: fmt.Errorf("%s", message)})
			return
		}

		view := buildResponsesToolView(convCtx, getResponsesCompat(model).supportsGrammarTools)
		view.providerThinkingLevel = responsesConfigurationEffort(model, opts)
		processStreamWithOptions(resp.Body, model, opts, send, view)
	}()

	return ch
}

// --- Request ---

type responsesRequest struct {
	buildError           error
	Model                string                 `json:"model"`
	Input                json.RawMessage        `json:"input"`
	Stream               bool                   `json:"stream"`
	Store                bool                   `json:"store"`
	Tools                []toolDef              `json:"tools,omitempty"`
	Temperature          *float64               `json:"temperature,omitempty"`
	MaxOutputTokens      *int                   `json:"max_output_tokens,omitempty"`
	Reasoning            *reasoningConfig       `json:"reasoning,omitempty"`
	Include              []string               `json:"include,omitempty"`
	PromptCacheKey       string                 `json:"prompt_cache_key,omitempty"`
	PromptCacheRetention string                 `json:"prompt_cache_retention,omitempty"`
	PromptCacheOptions   map[string]interface{} `json:"prompt_cache_options,omitempty"`
	ServiceTier          string                 `json:"service_tier,omitempty"`
	ToolChoice           string                 `json:"tool_choice,omitempty"`
	SamplingParams       map[string]interface{} `json:"-"`
}

func (r responsesRequest) MarshalJSON() ([]byte, error) {
	type alias responsesRequest
	raw := alias(r)
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var obj map[string]interface{}
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	for k, v := range r.SamplingParams {
		obj[k] = v
	}
	return json.Marshal(obj)
}

type reasoningConfig struct {
	Effort  string `json:"effort"`
	Summary string `json:"summary,omitempty"`
}

type toolDef struct {
	Type         string                 `json:"type"`
	Name         string                 `json:"name"`
	Description  string                 `json:"description,omitempty"`
	Parameters   json.RawMessage        `json:"parameters,omitempty"`
	Strict       *bool                  `json:"strict,omitempty"`
	Format       map[string]interface{} `json:"format,omitempty"`
	DeferLoading bool                   `json:"defer_loading,omitempty"`
}

type responsesToolView struct {
	providerThinkingLevel      string
	grammarToolInputProperties map[string]string
}

type responsesGrammarTool struct {
	syntax        string
	definition    string
	inputProperty string
}

func resolveResponsesGrammarTool(t goai.Tool, supportsGrammar bool) (*responsesGrammarTool, error) {
	cfg := t.ConstrainedSampling
	if cfg == nil || cfg.Type != "grammar" || !supportsGrammar {
		return nil, nil
	}
	definition := cfg.Variants["openai_lark"]
	syntax := "lark"
	if strings.TrimSpace(definition) == "" {
		definition = cfg.Variants["openai_regex"]
		syntax = "regex"
	}
	if strings.TrimSpace(definition) == "" {
		//lint:ignore ST1005 Match the pinned pi diagnostic casing and punctuation.
		return nil, fmt.Errorf("Tool %q cannot use grammar constrained sampling: no supported grammar variant was provided.", t.Name)
	}
	inputProperty, err := inferGrammarInputProperty(t)
	if err != nil {
		return nil, fmt.Errorf("tool %q cannot use grammar constrained sampling: %w", t.Name, err)
	}
	return &responsesGrammarTool{syntax: syntax, definition: definition, inputProperty: inputProperty}, nil
}

func buildResponsesToolView(convCtx *goai.Context, supportsGrammar bool) responsesToolView {
	return buildResponsesToolViewFromTools(responsesTranscriptTools(convCtx), supportsGrammar)
}
func responsesTranscriptTools(convCtx *goai.Context) []goai.Tool {
	toolsByName := map[string]goai.Tool{}
	order := make([]string, 0)
	add := func(tool goai.Tool) {
		if tool.Name == "" {
			return
		}
		if _, ok := toolsByName[tool.Name]; !ok {
			order = append(order, tool.Name)
		}
		toolsByName[tool.Name] = tool
	}
	if convCtx != nil {
		for _, msg := range convCtx.Messages {
			if msg.Role != goai.RoleSystem {
				continue
			}
			for _, tool := range msg.ToolsAdded {
				add(tool)
			}
		}
		for _, tool := range convCtx.Tools {
			if _, ok := toolsByName[tool.Name]; !ok {
				add(tool)
			}
		}
	}
	declaredTools := make([]goai.Tool, 0, len(order))
	for _, name := range order {
		declaredTools = append(declaredTools, toolsByName[name])
	}
	return declaredTools
}

func buildResponsesToolViewFromTools(tools []goai.Tool, supportsGrammar bool) responsesToolView {
	grammarToolInputProperties := make(map[string]string)
	for _, tool := range tools {
		grammar, err := resolveResponsesGrammarTool(tool, supportsGrammar)
		if err != nil || grammar == nil {
			continue
		}
		grammarToolInputProperties[tool.Name] = grammar.inputProperty
	}
	return responsesToolView{grammarToolInputProperties: grammarToolInputProperties}
}

func (v responsesToolView) grammarToolInputProperty(name string) (string, bool) {
	if v.grammarToolInputProperties == nil {
		return "", false
	}
	inputProperty, ok := v.grammarToolInputProperties[name]
	return inputProperty, ok
}

func convertResponsesTool(t goai.Tool, supportsStrictMode, supportsGrammar bool) (toolDef, error) {
	out := toolDef{Type: "function", Name: t.Name, Description: t.Description, Parameters: t.Parameters}
	grammar, err := resolveResponsesGrammarTool(t, supportsGrammar)
	if err != nil {
		return out, err
	}
	if grammar != nil {
		out.Type = "custom"
		out.Parameters = nil
		out.Format = map[string]interface{}{"type": "grammar", "syntax": grammar.syntax, "definition": grammar.definition}
		return out, nil
	}

	strict, err := goai.ResolveJSONSchemaStrictSampling(t, supportsStrictMode)
	if err != nil {
		return out, err
	}
	if strict != nil && *strict {
		parameters, err := goai.JSONSchemaToolParameters(t, true)
		if err != nil {
			return out, err
		}
		out.Parameters = parameters
	}
	if supportsStrictMode {
		v := strict != nil && *strict
		out.Strict = &v
	}
	return out, nil
}

func convertResponsesToolWithDefer(t goai.Tool, supportsStrictMode, supportsGrammar, deferLoading bool) (toolDef, error) {
	out, err := convertResponsesTool(t, supportsStrictMode, supportsGrammar)
	if err != nil {
		return out, err
	}
	out.DeferLoading = deferLoading
	return out, nil
}

func inferGrammarInputProperty(t goai.Tool) (string, error) {
	var schema struct {
		Type       string                            `json:"type"`
		Required   []string                          `json:"required"`
		Properties map[string]map[string]interface{} `json:"properties"`
	}
	if err := json.Unmarshal(t.Parameters, &schema); err != nil {
		return "", err
	}
	if schema.Type != "object" {
		return "", fmt.Errorf("grammar constrained sampling requires an object parameter schema")
	}
	if len(schema.Required) != 1 {
		return "", fmt.Errorf("grammar constrained sampling requires exactly one required string property")
	}
	name := schema.Required[0]
	prop := schema.Properties[name]
	if prop == nil {
		return "", fmt.Errorf("grammar constrained sampling requires a properties entry for %s", name)
	}
	if prop["type"] != "string" {
		return "", fmt.Errorf("grammar constrained sampling property %s must have type string", name)
	}
	return name, nil
}

func resolveAzureResponsesConfig(model *goai.Model, opts *goai.StreamOptions) (baseURL string, deploymentName string, apiVersion string, err error) {
	// OpenAI's Azure v1 client treats the normalized root as the API base and
	// sends the deployment in the request model field. Keep that wire contract
	// rather than constructing the legacy /deployments endpoint here.
	return goai.ResolveAzureConfig(model, opts)
}

func mergeSamplingParams(model *goai.Model, opts *goai.StreamOptions) map[string]interface{} {
	level := goai.ThinkingOff
	var overrides map[string]any
	if opts != nil {
		if opts.Reasoning != nil {
			level = goai.ModelThinkingLevel(*opts.Reasoning)
		}
		// Summary-only Responses requests enable medium effort; sampling defaults
		// must use that same effective level rather than the disabled/off defaults.
		if opts.ReasoningSummary != "" && (opts.Reasoning == nil || *opts.Reasoning == "") {
			level = goai.ModelThinkingLevel(goai.ThinkingMedium)
		}
		overrides = opts.SamplingParams
	}
	return goai.ResolveSamplingParams(model, level, overrides)
}

func responsesConfigurationEffort(model *goai.Model, opts *goai.StreamOptions) string {
	compat := getResponsesCompat(model)
	if opts == nil || opts.Reasoning == nil || *opts.Reasoning == "" || !compat.supportsMidConvoEffort || isChatGPTSignIn(model, opts) {
		return ""
	}
	effort, _ := goai.MapThinkingLevel(model, goai.ModelThinkingLevel(*opts.Reasoning))
	return effort
}

func buildRequest(model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions, plans ...*responsesTranscriptPlan) responsesRequest {
	compat := getResponsesCompat(model)
	chatGPTSignIn := isChatGPTSignIn(model, opts)
	configurationEffort := responsesConfigurationEffort(model, opts)
	var transcriptPlan *responsesTranscriptPlan
	if len(plans) > 0 {
		transcriptPlan = plans[0]
	} else {
		transcriptPlan = newResponsesTranscriptPlan(convCtx, compat)
	}
	if transcriptPlan != nil {
		convCtx = transcriptPlan.context
	} else {
		convCtx = goai.ResolveContext(convCtx, compat.supportsMidConvoSystemMessages)
	}
	req := responsesRequest{
		Model:          model.ID,
		Stream:         true,
		Store:          false,
		SamplingParams: mergeSamplingParams(model, opts),
	}

	if opts != nil {
		if !chatGPTSignIn {
			req.Temperature = opts.Temperature
		}
		if compat.supportsMaxOutputTokens && !chatGPTSignIn && (transcriptPlan == nil || !transcriptPlan.needsWireBudget()) {
			req.MaxOutputTokens = goai.ClampStreamMaxTokensPtr(model, convCtx, opts)
		}
	}

	deferredMode := ""
	if compat.supportsMidConvoSystemMessages && compat.supportsAdditionalTools {
		deferredMode = "additional-tools"
	} else if compat.supportsToolSearch {
		deferredMode = "tool-search"
	}
	deferredPlan := goai.PlanDeferredTools(convCtx, deferredMode != "", false)

	// Convert messages to Responses API input format
	input := convertResponsesInput(model, convCtx, deferredPlan, deferredMode, compat, configurationEffort, transcriptPlan)
	if model.Api == goai.ApiAzureOpenAIResponses {
		limited := goai.ApplyToolCallLimit(input, goai.DefaultToolCallLimitConfig())
		input = limited.Messages
	}
	inputJSON, inputError := json.Marshal(input)
	req.buildError = inputError
	req.Input = inputJSON

	// Convert tools
	activeTools := deferredPlan.Immediate
	if transcriptPlan != nil {
		activeTools = transcriptPlan.tools
	} else if len(activeTools) == 0 && !deferredPlan.HasDeferred() {
		activeTools = convCtx.Tools
	}
	for _, t := range activeTools {
		tool, err := convertResponsesTool(t, compat.supportsStrictMode, compat.supportsGrammarTools)
		if err != nil {
			inputJSON, _ := json.Marshal([]map[string]interface{}{{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": err.Error()}}}})
			req.Input = inputJSON
			continue
		}
		req.Tools = append(req.Tools, tool)
	}

	if opts != nil && transcriptPlan != nil && transcriptPlan.needsWireBudget() && compat.supportsMaxOutputTokens && !chatGPTSignIn {
		budget := &goai.Context{Messages: []goai.Message{goai.UserMessage(string(inputJSON))}}
		if len(req.Tools) > 0 {
			toolsJSON, _ := json.Marshal(req.Tools)
			budget.Messages = append(budget.Messages, goai.UserMessage(string(toolsJSON)))
		}
		req.MaxOutputTokens = goai.ClampStreamMaxTokensPtr(model, budget, opts)
	}

	// Reasoning — match pi-ai's Responses format. Explicit reasoning requests
	// include summaries/encrypted content; otherwise newer OpenAI models with an
	// off mapping send effort:"none" while models with off explicitly unsupported
	// omit reasoning entirely.
	if model.Reasoning {
		explicitReasoning := opts != nil && (opts.ReasoningSummary != "" || (opts.Reasoning != nil && *opts.Reasoning != "" && *opts.Reasoning != goai.ThinkingLevel(goai.ThinkingOff)))
		if explicitReasoning {
			effort := "medium"
			if opts.Reasoning != nil && *opts.Reasoning != "" {
				if mapped, ok := goai.MapThinkingLevel(model, goai.ModelThinkingLevel(*opts.Reasoning)); ok {
					effort = mapped
				}
			}
			if configurationEffort != "" {
				effort = "medium"
			}
			summary := "auto"
			if opts.ReasoningSummary != "" {
				summary = opts.ReasoningSummary
			}
			req.Reasoning = &reasoningConfig{Effort: effort, Summary: summary}
			req.Include = []string{"reasoning.encrypted_content"}
		} else if model.Api == goai.ApiAzureOpenAIResponses || model.Provider != goai.ProviderGitHubCopilot {
			if off, ok := model.ThinkingLevelMap[goai.ThinkingOff]; !ok || off != nil {
				effort := "none"
				if off != nil {
					effort = *off
				}
				req.Reasoning = &reasoningConfig{Effort: effort}
			}
		}
	}
	if model.Api != goai.ApiAzureOpenAIResponses && model.Reasoning && model.Provider == goai.ProviderXAI && len(req.Include) == 0 {
		req.Include = []string{"reasoning.encrypted_content"}
	}

	// Cache retention (compat-driven)
	cacheRetention := goai.CacheRetentionShort
	if opts != nil {
		cacheRetention = goai.ResolveCacheRetention(opts.CacheRetention, opts.Env)
	}
	if opts != nil && opts.SessionID != "" && cacheRetention != goai.CacheRetentionNone && compat.promptCacheKeyMode != "disabled" {
		req.PromptCacheKey = goai.ClampOpenAIPromptCacheKey(opts.SessionID)
	}
	if model.Api != goai.ApiAzureOpenAIResponses && cacheRetention == goai.CacheRetentionLong && compat.supportsLongCacheRetention && !compat.supportsExplicitPromptCacheMode && !chatGPTSignIn {
		req.PromptCacheRetention = "24h"
	}
	// Keep native cache-none handling pending the Azure source-policy decision.
	if compat.supportsExplicitPromptCacheMode && !chatGPTSignIn && (model.Api != goai.ApiAzureOpenAIResponses || cacheRetention == goai.CacheRetentionNone) {
		switch {
		case cacheRetention == goai.CacheRetentionNone:
			req.PromptCacheOptions = map[string]interface{}{"mode": "explicit"}
		case cacheRetention == goai.CacheRetentionLong && compat.supportsLongCacheRetention:
			req.PromptCacheOptions = map[string]interface{}{"ttl": "30m"}
		}
	}
	if opts != nil {
		if opts.ServiceTier != "" {
			req.ServiceTier = opts.ServiceTier
		}
		if opts.ToolChoice != "" {
			req.ToolChoice = string(opts.ToolChoice)
		}
	}

	return req
}

type responsesCompat struct {
	promptCacheKeyMode              string
	supportsMidConvoEffort          bool
	sessionAffinityFormat           string
	supportsLongCacheRetention      bool
	supportsMidConvoSystemMessages  bool
	supportsAdditionalTools         bool
	supportsToolSearch              bool
	supportsStrictMode              bool
	supportsGrammarTools            bool
	supportsExplicitPromptCacheMode bool
	supportsMaxOutputTokens         bool
}

const chatGPTWorkspaceLimitHint = "You've reached your ChatGPT workspace's usage limit. Ask your workspace admin to increase it at admin.openai.com → Workspace → Usage limits."

func addChatGPTUsageGuidance(message string) string {
	if strings.Contains(message, "subscription_sharing_usage_limit_exceeded") && !strings.Contains(message, chatGPTUsageURL) {
		return message + " Check your ChatGPT usage: " + chatGPTUsageURL
	}
	if strings.Contains(message, "subscription_sharing_workplace_individual_usage_limit_exceeded") && !strings.Contains(message, chatGPTWorkspaceLimitHint) {
		return message + "\n" + chatGPTWorkspaceLimitHint
	}
	return message
}

func isChatGPTSignIn(model *goai.Model, opts *goai.StreamOptions) bool {
	if model == nil || opts == nil || model.Provider != goai.ProviderOpenAI || strings.TrimRight(model.BaseURL, "/") != "https://api.openai.com/v1" || opts.APIKey == "" {
		return false
	}
	return !strings.HasPrefix(opts.APIKey, "sk-")
}

func getResponsesCompat(model *goai.Model) responsesCompat {
	c := responsesCompat{
		sessionAffinityFormat:      "openai",
		supportsLongCacheRetention: true,
		supportsToolSearch:         model != nil && (model.ID == "gpt-5.4" || strings.HasPrefix(model.ID, "gpt-5.4-")),
		supportsStrictMode:         model != nil && model.Api == goai.ApiAzureOpenAIResponses,
		supportsMaxOutputTokens:    true,
	}
	if model == nil {
		return c
	}
	if model.Provider == goai.ProviderOpenRouter || strings.Contains(model.BaseURL, "openrouter.ai") {
		c.sessionAffinityFormat = "openrouter"
	}
	if goai.IsCloudflareProvider(model.Provider) {
		c.supportsLongCacheRetention = false
	}
	if model.ResponsesCompat != nil {
		c.promptCacheKeyMode = model.ResponsesCompat.PromptCacheKeyMode
		if model.ResponsesCompat.SupportsMidConvoEffort != nil {
			c.supportsMidConvoEffort = *model.ResponsesCompat.SupportsMidConvoEffort
		}
		if model.ResponsesCompat.SupportsMidConvoSystemMessages != nil {
			c.supportsMidConvoSystemMessages = *model.ResponsesCompat.SupportsMidConvoSystemMessages
		}
		if model.ResponsesCompat.SupportsAdditionalTools != nil {
			c.supportsAdditionalTools = *model.ResponsesCompat.SupportsAdditionalTools
		}
		if model.ResponsesCompat.SupportsStrictMode != nil {
			c.supportsStrictMode = *model.ResponsesCompat.SupportsStrictMode
		}
		if model.ResponsesCompat.SupportsOpenAIGrammarTools != nil {
			c.supportsGrammarTools = *model.ResponsesCompat.SupportsOpenAIGrammarTools
		}
		if model.ResponsesCompat.SessionAffinityFormat != "" {
			c.sessionAffinityFormat = model.ResponsesCompat.SessionAffinityFormat
		} else if model.ResponsesCompat.SendSessionIdHeader != nil && !*model.ResponsesCompat.SendSessionIdHeader {
			c.sessionAffinityFormat = "openai-nosession"
		}
		if model.ResponsesCompat.SupportsLongCacheRetention != nil {
			c.supportsLongCacheRetention = *model.ResponsesCompat.SupportsLongCacheRetention
		}
		if model.ResponsesCompat.SupportsToolSearch != nil {
			c.supportsToolSearch = *model.ResponsesCompat.SupportsToolSearch
		}
		if model.ResponsesCompat.SupportsExplicitPromptCacheMode != nil {
			c.supportsExplicitPromptCacheMode = *model.ResponsesCompat.SupportsExplicitPromptCacheMode
		}
		if model.ResponsesCompat.SupportsMaxOutputTokens != nil {
			c.supportsMaxOutputTokens = *model.ResponsesCompat.SupportsMaxOutputTokens
		}
	}
	return c
}

// convertMessages builds the Responses API input array.
func convertMessages(model *goai.Model, convCtx *goai.Context) []interface{} {
	return convertMessagesWithDeferred(model, convCtx, goai.DeferredToolPlan{}, "", responsesCompat{})
}

func convertMessagesWithDeferred(model *goai.Model, convCtx *goai.Context, deferredPlan goai.DeferredToolPlan, deferredMode string, compat responsesCompat, configurationEfforts ...string) []interface{} {
	effort := ""
	if len(configurationEfforts) > 0 {
		effort = configurationEfforts[0]
	}
	return convertResponsesInput(model, convCtx, deferredPlan, deferredMode, compat, effort, nil)
}

func convertResponsesInput(model *goai.Model, convCtx *goai.Context, deferredPlan goai.DeferredToolPlan, deferredMode string, compat responsesCompat, effort string, transcriptPlan *responsesTranscriptPlan) []interface{} {
	var input []interface{}
	toolView := buildResponsesToolView(convCtx, compat.supportsGrammarTools)

	// System prompt
	if convCtx.SystemPrompt != "" {
		role := "developer"
		if !model.Reasoning {
			role = "system"
		}
		input = append(input, map[string]interface{}{
			"role":    role,
			"content": goai.SanitizeSurrogates(convCtx.SystemPrompt),
		})
	}

	transformed := goai.TransformMessages(convCtx.Messages, model)

	state := responsestream.SystemToolState{}
	if transcriptPlan != nil {
		state.Mode = transcriptPlan.mode
		state.Folded = transcriptPlan.folded
	}
	messageIndex := 0
	for sourceIndex, msg := range transformed {
		msgIndex := sourceIndex
		if transcriptPlan != nil {
			msgIndex = messageIndex
		}
		switch msg.Role {
		case goai.RoleSystem:
			role := "developer"
			if !model.Reasoning {
				role = "system"
			}
			if transcriptPlan != nil {
				text := responsestream.SystemMessageText(msg, sourceIndex != 0)
				input = append(input, state.SystemItems(msg, role, fmt.Sprintf("system:%d", msgIndex), text, func(tools []goai.Tool, deferLoading bool) any {
					converted := make([]toolDef, 0, len(tools))
					for _, tool := range tools {
						definition, err := convertResponsesToolWithDefer(tool, compat.supportsStrictMode, compat.supportsGrammarTools, deferLoading)
						if err == nil {
							converted = append(converted, definition)
						}
					}
					return converted
				})...)
			} else {
				if text := goai.RenderSystemMessageText(msg); strings.TrimSpace(text) != "" {
					input = append(input, map[string]interface{}{"role": role, "content": goai.SanitizeSurrogates(text)})
				}
				// The legacy immediate/deferred plan already owns the initial declarations.
				// Re-emitting that header would advertise deferred tools before their marker.
				if msgIndex > 0 && len(msg.ToolsAdded) > 0 {
					input = append(input, buildDeferredToolsInputItems(msgIndex, msg, msg.ToolsAdded, deferredMode, compat)...)
				}

			}
		case goai.RoleUser:
			content := buildUserContent(msg)
			if len(content) > 0 {
				input = append(input, map[string]interface{}{
					"role":    "user",
					"content": content,
				})
			}

		case goai.RoleAssistant:
			if effort != "" && msg.Model == model.ID && msg.Provider == model.Provider && msg.Api == model.Api && msg.ProviderThinkingLevel != "" {
				input = append(input, map[string]interface{}{"type": "configuration_update", "reasoning": map[string]interface{}{"effort": msg.ProviderThinkingLevel}})
			}
			items := buildAssistantItemsWithToolView(msgIndex, msg, model, toolView)
			input = append(input, items...)

		case goai.RoleToolResult:
			callID := msg.ToolCallID
			if idx := strings.Index(callID, "|"); idx >= 0 {
				callID = callID[:idx]
			}
			callID = normalizeResponsesIDPart(callID)
			outputType := "function_call_output"
			if _, custom := toolView.grammarToolInputProperty(msg.ToolName); custom {
				outputType = "custom_tool_call_output"
			}
			input = append(input, map[string]interface{}{
				"type":    outputType,
				"call_id": callID,
				"output":  responsestream.ToolResultOutput(model, msg.Content),
			})
			deferredTools := goai.DeferredToolsForMarker(deferredPlan, msg.AddedToolNames, false)
			if len(deferredTools) > 0 {
				input = append(input, buildDeferredToolsInputItems(msgIndex, msg, deferredTools, deferredMode, compat)...)
			}
		}
		if !(sourceIndex == 0 && msg.Role == goai.RoleSystem) {
			messageIndex++
		}
	}

	if effort != "" {
		input = append(input, map[string]interface{}{"type": "configuration_update", "reasoning": map[string]interface{}{"effort": effort}})
	}
	return input
}

func buildDeferredToolsInputItems(msgIndex int, msg goai.Message, tools []goai.Tool, mode string, compat responsesCompat) []interface{} {
	if len(tools) == 0 || mode == "" {
		return nil
	}
	converted := make([]toolDef, 0, len(tools))
	for _, t := range tools {
		tool, err := convertResponsesToolWithDefer(t, compat.supportsStrictMode, compat.supportsGrammarTools, mode == "tool-search")
		if err != nil {
			continue
		}
		converted = append(converted, tool)
	}
	if len(converted) == 0 {
		return nil
	}
	if mode == "additional-tools" {
		return []interface{}{map[string]interface{}{"type": "additional_tools", "role": "developer", "tools": converted}}
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	callID := fmt.Sprintf("pi_tool_load_%x", crc32.ChecksumIEEE([]byte(fmt.Sprintf("%s:%d:%s", msg.ToolCallID, msgIndex, strings.Join(names, ",")))))
	return []interface{}{
		map[string]interface{}{"type": "tool_search_call", "call_id": callID, "execution": "client", "status": "completed", "arguments": map[string]interface{}{"query": strings.Join(names, " "), "limit": len(names)}},
		map[string]interface{}{"type": "tool_search_output", "call_id": callID, "execution": "client", "status": "completed", "tools": converted},
	}
}

func buildUserContent(msg goai.Message) []map[string]interface{} {
	var content []map[string]interface{}
	for _, block := range msg.Content {
		switch block.Type {
		case "text":
			content = append(content, map[string]interface{}{
				"type": "input_text",
				"text": goai.SanitizeSurrogates(block.Text),
			})
		case "image":
			content = append(content, map[string]interface{}{
				"type":      "input_image",
				"detail":    "auto",
				"image_url": fmt.Sprintf("data:%s;base64,%s", block.MimeType, block.Data),
			})
		}
	}
	return content
}

func buildAssistantItems(msgIndex int, msg goai.Message, model *goai.Model, tools []goai.Tool) []interface{} {
	return buildAssistantItemsWithToolView(msgIndex, msg, model, buildResponsesToolViewFromTools(tools, getResponsesCompat(model).supportsGrammarTools))
}

func buildAssistantItemsWithToolView(msgIndex int, msg goai.Message, model *goai.Model, toolView responsesToolView) []interface{} {
	// Check if this assistant message came from a different model variant.
	// When replaying cross-model messages, omit item IDs to avoid OpenAI's
	// reasoning/tool-call pairing validation.
	isDifferentModel := msg.Model != "" && msg.Model != model.ID &&
		msg.Provider == model.Provider &&
		msg.Api == model.Api

	var items []interface{}
	textBlockIndex := 0
	for _, block := range msg.Content {
		switch block.Type {
		case "thinking":
			if block.ThinkingSignature != "" {
				// Replay the original reasoning item verbatim
				var item interface{}
				if json.Unmarshal([]byte(block.ThinkingSignature), &item) == nil {
					items = append(items, item)
				}
			} else if model.AnthropicCompat != nil && model.AnthropicCompat.AllowEmptySignature != nil && *model.AnthropicCompat.AllowEmptySignature {
				items = append(items, map[string]interface{}{
					"type":      "reasoning",
					"signature": "",
				})
			}
		case "text":
			fallbackMessageID := fmt.Sprintf("msg_pi_%d", msgIndex)
			if textBlockIndex > 0 {
				fallbackMessageID = fmt.Sprintf("msg_pi_%d_%d", msgIndex, textBlockIndex)
			}
			textBlockIndex++
			item := map[string]interface{}{
				"type":    "message",
				"id":      fallbackMessageID,
				"role":    "assistant",
				"content": []map[string]interface{}{{"type": "output_text", "text": goai.SanitizeSurrogates(block.Text)}},
				"status":  "completed",
			}
			// Include id from TextSignature for proper replay
			if block.TextSignature != "" {
				msgID, phase := responsestream.ParseTextSignature(block.TextSignature)
				if msgID == "" {
					msgID = fallbackMessageID
				} else if len(msgID) > 64 {
					msgID = fmt.Sprintf("msg_%x", crc32Hash(msgID))
				}
				item["id"] = msgID
				if phase != "" {
					item["phase"] = phase
				}
			}
			items = append(items, item)
		case "toolCall":
			callID := block.ID
			itemID := ""
			if idx := strings.Index(callID, "|"); idx >= 0 {
				itemID = callID[idx+1:]
				callID = callID[:idx]
			}
			// Normalize callID for API compatibility
			callID = normalizeResponsesIDPart(callID)
			customInputProperty, customSelected := toolView.grammarToolInputProperty(block.Name)
			itemType := "function_call"
			expectedItemPrefix := "fc_"
			if customSelected {
				itemType = "custom_tool_call"
				expectedItemPrefix = "ctc_"
			}
			// Foreign histories normalize item IDs to function-call IDs before
			// the selected replay type's prefix gate, matching upstream.
			if itemID != "" && (msg.Provider != model.Provider || msg.Api != model.Api) {
				itemID = "fc_" + shortHash(itemID)
			}
			if isDifferentModel || !strings.HasPrefix(itemID, expectedItemPrefix) {
				itemID = ""
			} else {
				itemID = normalizeResponsesIDPart(itemID)
			}
			item := map[string]interface{}{
				"type":    itemType,
				"call_id": callID,
				"name":    block.Name,
				"status":  "completed",
			}
			if !customSelected {
				item["arguments"] = mustJSON(block.Arguments)
			} else {
				customInput, _ := responsesGrammarInput(block, customInputProperty)
				item["input"] = goai.SanitizeSurrogates(customInput)
			}
			if namespace, present := responsestream.ReplayToolNamespace(block, msg, model); present {
				item["namespace"] = namespace
			}
			if itemID != "" {
				item["id"] = itemID
			}
			items = append(items, item)
		}
	}
	return items
}

func mustJSON(v interface{}) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func crc32Hash(s string) uint32 {
	return crc32.ChecksumIEEE([]byte(s))
}

func shortHash(str string) string {
	h1 := uint32(0xdeadbeef)
	h2 := uint32(0x41c6ce57)
	for _, r := range str {
		ch := uint32(r)
		h1 = bitsMul(h1^ch, 2654435761)
		h2 = bitsMul(h2^ch, 1597334677)
	}
	h1 = bitsMul(h1^(h1>>16), 2246822507) ^ bitsMul(h2^(h2>>13), 3266489909)
	h2 = bitsMul(h2^(h2>>16), 2246822507) ^ bitsMul(h1^(h1>>13), 3266489909)
	return strings.ToLower(strconv.FormatUint(uint64(h2), 36) + strconv.FormatUint(uint64(h1), 36))
}

func bitsMul(a, b uint32) uint32 { return uint32(uint64(a) * uint64(b)) }

// normalizeResponsesIDPart sanitizes an ID part for the OpenAI Responses API.
// Replaces characters not matching [a-zA-Z0-9_-] with '_', truncates to 64 chars,
// and trims trailing underscores.
func normalizeResponsesIDPart(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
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
	out = strings.TrimRight(out, "_")
	return out
}

// --- Stream processing ---

func processStream(body io.Reader, model *goai.Model, send func(goai.Event)) {
	processStreamWithOptions(body, model, nil, send)
}

func processStreamWithOptions(body io.Reader, model *goai.Model, opts *goai.StreamOptions, send func(goai.Event), views ...responsesToolView) {
	toolView := responsesToolView{}
	if len(views) > 0 {
		toolView = views[0]
	}
	partial := &goai.Message{
		Role:       goai.RoleAssistant,
		Api:        model.Api,
		Provider:   model.Provider,
		Model:      model.ID,
		Usage:      &goai.Usage{},
		StopReason: goai.StopReasonPending,
	}

	partial.ProviderThinkingLevel = toolView.providerThinkingLevel

	send(&goai.StartEvent{Partial: partial})

	type activeItem struct {
		itemType       string // "reasoning", "message", "function_call", "custom_tool_call"
		contentIdx     int
		argumentStream jsonparse.ToolCallArgumentsStream
		customInput    *responsestream.CustomInput
	}
	var current *activeItem
	var slots responsestream.Slots[activeItem]
	unfinished := map[int]bool{}
	var reasoning responsestream.ReasoningIndex
	createSlot := func(encodedItem json.RawMessage, outputIndex *int) (*activeItem, error) {
		var created *activeItem
		created = nil
		var item struct {
			Type      string                 `json:"type"`
			ID        string                 `json:"id"`
			CallID    string                 `json:"call_id"`
			Name      string                 `json:"name"`
			Args      jsonparse.ArgumentText `json:"arguments"`
			Namespace *string                `json:"namespace"`
		}
		if err := json.Unmarshal(encodedItem, &item); err != nil {
			item.Namespace = nil
		}

		switch item.Type {
		case "reasoning":
			partial.Content = append(partial.Content, goai.ContentBlock{Type: "thinking"})
			idx := len(partial.Content) - 1
			reasoning.Track(item.ID, idx)
			created = &activeItem{itemType: "reasoning", contentIdx: idx}
			slots.Add(outputIndex, created)
			send(&goai.ThinkingStartEvent{ContentIndex: idx, Partial: partial})

		case "message":
			if responsestream.IsFinalAnswer(encodedItem) {
				partial.StopReason = goai.StopReasonStop
			}
			partial.Content = append(partial.Content, goai.ContentBlock{Type: "text"})
			idx := len(partial.Content) - 1
			created = &activeItem{itemType: "message", contentIdx: idx}
			slots.Add(outputIndex, created)
			send(&goai.TextStartEvent{ContentIndex: idx, Partial: partial})

		case "function_call", "custom_tool_call":
			partial.Content = append(partial.Content, goai.ContentBlock{
				Type: "toolCall",
				ID:   fmt.Sprintf("%s|%s", item.CallID, item.ID),
				Name: item.Name,
			})
			idx := len(partial.Content) - 1
			responsestream.SetToolNamespace(&partial.Content[idx], item.Namespace)
			property, ok := toolView.grammarToolInputProperty(item.Name)
			if !ok {
				property = "input"
			}
			created = &activeItem{itemType: item.Type, contentIdx: idx}
			if item.Type == "function_call" {
				// Initial arguments are part of the same stream as later deltas.
				// Install the parsed preview before publishing toolcall_start.
				partial.Content[idx].SetStreamingArguments(created.argumentStream.Append(string(item.Args)), "")
			}
			if item.Type == "custom_tool_call" {
				custom, err := responsestream.NewCustomInput(encodedItem, property)
				if err != nil {
					return nil, err
				}
				created.customInput = custom
				partial.Content[created.contentIdx].SetStreamingArguments(custom.Arguments(), "")
			}
			slots.Add(outputIndex, created)
			send(&goai.ToolCallStartEvent{ContentIndex: idx, Partial: partial})
		}

		if created != nil && (created.itemType == "function_call" || created.itemType == "custom_tool_call") {
			unfinished[created.contentIdx] = true
		}
		return created, nil
	}

	updateCustom := func(raw []byte, close bool) error {
		var delta string
		var err error
		if close {
			delta, err = current.customInput.Close(raw)
		} else {
			delta, err = current.customInput.Append(raw)
		}
		if err != nil {
			return err
		}
		partial.Content[current.contentIdx].SetStreamingArguments(current.customInput.Arguments(), "")
		if delta != "" {
			send(&goai.ToolCallDeltaEvent{ContentIndex: current.contentIdx, Delta: delta, Partial: partial})
		}
		return nil
	}

	terminalResponseSeen := false

	events := sse.Parse(body)
	for evt := range events {
		if evt.Event == sse.EventError {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: fmt.Errorf("SSE stream error: %s", evt.Data)})
			return
		}
		if evt.Data == "[DONE]" {
			break
		}

		data := []byte(evt.Data)
		var providerEvent map[string]interface{}
		if json.Unmarshal(data, &providerEvent) != nil {
			continue
		}
		if opts != nil && opts.OnProviderStreamEvent != nil {
			if err := opts.OnProviderStreamEvent(providerEvent, model); err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: err})
				return
			}
		}
		if model.Api == goai.ApiAzureOpenAIResponses && !responsesToolArgumentEvent(providerEvent) {
			providerEvent = goai.NormalizeAzureReasoningEvent(providerEvent)
			if normalized, err := json.Marshal(providerEvent); err == nil {
				data = normalized
			}
		}

		var raw struct {
			OutputIndex *int            `json:"output_index"`
			Type        string          `json:"type"`
			Item        json.RawMessage `json:"item,omitempty"`
			Response    json.RawMessage `json:"response,omitempty"`
			Delta       string          `json:"delta,omitempty"`
			Arguments   string          `json:"arguments,omitempty"`
			Input       string          `json:"input,omitempty"`
			Part        json.RawMessage `json:"part,omitempty"`
			Code        string          `json:"code,omitempty"`
			Message     string          `json:"message,omitempty"`
		}
		if json.Unmarshal(data, &raw) != nil {
			continue
		}

		if raw.Type == "response.function_call_arguments.delta" || raw.Type == "response.function_call_arguments.done" {
			var argumentWire struct {
				Delta     jsonparse.ArgumentText `json:"delta"`
				Arguments jsonparse.ArgumentText `json:"arguments"`
			}
			if err := json.Unmarshal(data, &argumentWire); err != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: err})
				return
			}
			raw.Delta = string(argumentWire.Delta)
			raw.Arguments = string(argumentWire.Arguments)
		}

		if raw.Type != "response.output_item.added" {
			current = slots.Get(raw.OutputIndex)
		}
		switch raw.Type {
		case "response.created":
			var resp struct {
				ID string `json:"id"`
			}
			json.Unmarshal(raw.Response, &resp)
			partial.ResponseID = resp.ID

		case "response.output_item.added":
			slot, slotErr := createSlot(raw.Item, raw.OutputIndex)
			current = slot
			if slotErr != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: slotErr})
				return
			}

		case "response.reasoning_text.delta":
			if current != nil && current.itemType == "reasoning" {
				partial.Content[current.contentIdx].Thinking += raw.Delta
				send(&goai.ThinkingDeltaEvent{ContentIndex: current.contentIdx, Delta: raw.Delta, Partial: partial})
			}

		case "response.reasoning_summary_part.added":
			// Part initialization — no content emitted yet

		case "response.reasoning_summary_text.delta":
			if current != nil && current.itemType == "reasoning" {
				partial.Content[current.contentIdx].Thinking += raw.Delta
				send(&goai.ThinkingDeltaEvent{ContentIndex: current.contentIdx, Delta: raw.Delta, Partial: partial})
			}

		case "response.reasoning_summary_part.done":
			if current != nil && current.itemType == "reasoning" {
				partial.Content[current.contentIdx].Thinking += "\n\n"
				send(&goai.ThinkingDeltaEvent{ContentIndex: current.contentIdx, Delta: "\n\n", Partial: partial})
			}

		case "response.output_text.delta":
			if current != nil && current.itemType == "message" {
				partial.Content[current.contentIdx].Text += raw.Delta
				send(&goai.TextDeltaEvent{ContentIndex: current.contentIdx, Delta: raw.Delta, Partial: partial})
			}

		case "response.refusal.delta":
			if current != nil && current.itemType == "message" {
				partial.Content[current.contentIdx].Text += raw.Delta
				send(&goai.TextDeltaEvent{ContentIndex: current.contentIdx, Delta: raw.Delta, Partial: partial})
			}

		case "response.function_call_arguments.delta":
			if current != nil && current.itemType == "function_call" {
				partial.Content[current.contentIdx].SetStreamingArguments(current.argumentStream.Append(raw.Delta), "")
				send(&goai.ToolCallDeltaEvent{ContentIndex: current.contentIdx, Delta: raw.Delta, Partial: partial})
			}

		case "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
			if current != nil && current.itemType == "custom_tool_call" {
				if err := updateCustom(data, raw.Type == "response.custom_tool_call_input.done"); err != nil {
					send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: err})
					return
				}
			}

		case "response.function_call_arguments.done":
			if current != nil && current.itemType == "function_call" {
				replaced := current.argumentStream.Replace(raw.Arguments)
				partial.Content[current.contentIdx].SetStreamingArguments(replaced.Arguments, "")
				delta := responsesArgumentDelta(replaced.Delta)
				if delta != "" {
					send(&goai.ToolCallDeltaEvent{ContentIndex: current.contentIdx, Delta: delta, Partial: partial})
				}
			}

		case "response.output_item.done":
			if current == nil {
				slot, slotErr := createSlot(raw.Item, raw.OutputIndex)
				current = slot
				if slotErr != nil {
					send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: slotErr})
					return
				}
			}
			if current == nil {
				continue
			}
			if !responsestream.MatchesItem(raw.Item, current.itemType) {
				continue
			}
			var doneItem struct {
				Arguments jsonparse.ArgumentText `json:"arguments"`
				Input     string                 `json:"input"`
				Namespace *string                `json:"namespace"`
			}
			if err := json.Unmarshal(raw.Item, &doneItem); err != nil {
				doneItem.Namespace = nil
			}
			idx := current.contentIdx
			text, thinking, hasText := responsestream.FinalText(raw.Item)
			if hasText {
				partial.Content[idx].Text = text
			}
			if thinking != "" {
				partial.Content[idx].Thinking = thinking
			}

			responsestream.SetToolNamespace(&partial.Content[idx], doneItem.Namespace)
			if current.itemType == "message" && responsestream.IsFinalAnswer(raw.Item) {
				partial.StopReason = goai.StopReasonStop
			}
			switch current.itemType {
			case "reasoning":
				// Store the full item as thinkingSignature for replay
				partial.Content[idx].ThinkingSignature = string(raw.Item)
				send(&goai.ThinkingEndEvent{ContentIndex: idx, Content: partial.Content[idx].Thinking, Partial: partial})
			case "message":
				partial.Content[idx].TextSignature = responsestream.MessageTextSignature(raw.Item)
				send(&goai.TextEndEvent{ContentIndex: idx, Content: partial.Content[idx].Text, Partial: partial})
			case "custom_tool_call":
				if err := updateCustom(raw.Item, true); err != nil {
					send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: err})
					return
				}
				call := goai.ToolCall{Type: "toolCall", ID: partial.Content[idx].ID, Name: partial.Content[idx].Name, Namespace: partial.Content[idx].Namespace, NamespacePresent: partial.Content[idx].NamespacePresent}
				call.SetStreamingArguments(current.customInput.Arguments(), "")
				send(&goai.ToolCallEndEvent{ContentIndex: idx, ToolCall: call, Partial: partial})
			case "function_call":
				if doneItem.Arguments != "" {
					current.argumentStream.Replace(string(doneItem.Arguments))
				}
				args, diagnostic := current.argumentStream.Finish()
				partial.Content[idx].SetStreamingArguments(args, diagnostic)
				call := goai.ToolCall{Type: "toolCall", ID: partial.Content[idx].ID, Name: partial.Content[idx].Name, Namespace: partial.Content[idx].Namespace, NamespacePresent: partial.Content[idx].NamespacePresent}
				call.SetStreamingArguments(args, diagnostic)
				send(&goai.ToolCallEndEvent{ContentIndex: idx, ToolCall: call, Partial: partial})
			}
			delete(unfinished, current.contentIdx)
			slots.Delete(raw.OutputIndex)
			current = nil

		case "response.completed", "response.incomplete":
			terminalResponseSeen = true
			var resp struct {
				ID                   string                   `json:"id"`
				Status               string                   `json:"status"`
				EndTurn              *bool                    `json:"end_turn"`
				ServiceTier          *string                  `json:"service_tier"`
				IncompleteDetails    *struct{ Reason string } `json:"incomplete_details"`
				InputTransformations json.RawMessage          `json:"input_transformations"`
				Output               []json.RawMessage        `json:"output"`
				Usage                *struct {
					InputTokens  int `json:"input_tokens"`
					OutputTokens int `json:"output_tokens"`
					TotalTokens  int `json:"total_tokens"`
					InputDetails *struct {
						CachedTokens     int `json:"cached_tokens"`
						CacheWriteTokens int `json:"cache_write_tokens"`
					} `json:"input_tokens_details"`
					OutputDetails *struct {
						Reasoning *int `json:"reasoning_tokens"`
					} `json:"output_tokens_details"`
				} `json:"usage"`
			}
			json.Unmarshal(raw.Response, &resp)
			responsestream.AppendInputTransformations(partial, resp.InputTransformations)

			if resp.ID != "" {
				partial.ResponseID = resp.ID
			}
			if resp.EndTurn != nil {
				partial.EndTurn = resp.EndTurn
			}
			reasoning.Backfill(partial.Content, resp.Output)
			if resp.Usage != nil {
				cached := 0
				cacheWrite := 0
				if resp.Usage.InputDetails != nil {
					cached = resp.Usage.InputDetails.CachedTokens
					cacheWrite = resp.Usage.InputDetails.CacheWriteTokens
				}
				input := resp.Usage.InputTokens - cached - cacheWrite
				if input < 0 {
					input = 0
				}
				partial.Usage = &goai.Usage{
					Input:       input,
					Output:      resp.Usage.OutputTokens,
					CacheRead:   cached,
					CacheWrite:  cacheWrite,
					TotalTokens: resp.Usage.TotalTokens,
				}
				if resp.Usage.OutputDetails != nil && resp.Usage.OutputDetails.Reasoning != nil {
					partial.Usage.Reasoning = *resp.Usage.OutputDetails.Reasoning
					partial.Usage.ReasoningSet = true
				}
				partial.Usage.Cost = goai.CalculateCost(model, partial.Usage)
				applyServiceTierPricing(partial.Usage, resolveServiceTier(resp.ServiceTier, opts), model)
			}

			incompleteReason := ""
			if resp.IncompleteDetails != nil {
				incompleteReason = resp.IncompleteDetails.Reason
			}
			partial.RawStopReason = resp.Status
			if incompleteReason != "" {
				partial.RawStopReason += "." + incompleteReason
			}
			var statusErr error
			partial.StopReason, partial.ErrorMessage, statusErr = responsestream.TerminalStatus(resp.Status, incompleteReason)
			if statusErr != nil {
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: statusErr})
				return
			}
			// If we have tool calls and status is "stop", upgrade to "toolUse"
			for _, c := range partial.Content {
				if c.Type == "toolCall" && partial.StopReason == goai.StopReasonStop {
					partial.StopReason = goai.StopReasonToolUse
					break
				}
			}

		case "error":
			err := fmt.Errorf("API error %s: %s", raw.Code, addChatGPTUsageGuidance(raw.Message))
			partial.StopReason = goai.StopReasonError
			partial.ErrorMessage = err.Error()
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: err})
			return

		case "response.failed":
			terminalResponseSeen = true
			var resp struct {
				Status string `json:"status"`
				Error  *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
				IncompleteDetails *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
			}
			json.Unmarshal(raw.Response, &resp)
			var msg string
			if resp.Error != nil {
				msg = fmt.Sprintf("%s: %s", resp.Error.Code, resp.Error.Message)
			} else if resp.IncompleteDetails != nil && resp.IncompleteDetails.Reason != "" {
				msg = "incomplete: " + resp.IncompleteDetails.Reason
			} else {
				msg = "Unknown error (no error details in response)"
			}
			partial.RawStopReason = resp.Status
			msg = addChatGPTUsageGuidance(msg)
			partial.ErrorMessage = msg
			partial.StopReason = goai.StopReasonError
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: fmt.Errorf("%s", msg)})
			return
		}
	}

	partial.Timestamp = time.Now().UnixMilli()
	if !terminalResponseSeen {
		partial.StopReason = goai.StopReasonError
		partial.ErrorMessage = "OpenAI Responses stream ended before a terminal response event"
		send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: fmt.Errorf("openai responses stream ended before a terminal response event")})
		return
	}
	if partial.StopReason == "" {
		partial.StopReason = goai.StopReasonStop
	}

	if partial.StopReason == goai.StopReasonToolUse && len(unfinished) > 0 {
		for idx, call := range partial.Content {
			if !unfinished[idx] {
				continue
			}
			err := fmt.Errorf("OpenAI Responses stream completed with an unfinished tool call: %s (%s)", call.Name, call.ID)
			partial.StopReason = goai.StopReasonError
			partial.ErrorMessage = err.Error()
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: partial, Err: err})
			return
		}
	}
	if err := responsestream.TerminalFailure(partial); err != nil {
		send(&goai.ErrorEvent{Reason: partial.StopReason, Error: partial, Err: err})
		return
	}
	send(&goai.DoneEvent{Reason: partial.StopReason, Message: partial})
}

func resolveServiceTier(responseTier *string, opts *goai.StreamOptions) string {
	if responseTier != nil {
		return *responseTier
	}
	if opts != nil {
		return opts.ServiceTier
	}
	return ""
}

func serviceTierCostMultiplier(model *goai.Model, tier string) float64 {
	if tier == "fast" {
		tier = "priority"
	}
	id := ""
	if model != nil {
		id = model.ID
	}
	return responsestream.ServiceTierMultiplier(id, tier)
}
func applyServiceTierPricing(usage *goai.Usage, tier string, model *goai.Model) {
	responsestream.ApplyServiceTierMultiplier(usage, serviceTierCostMultiplier(model, tier))
}
