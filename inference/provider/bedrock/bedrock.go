// Package bedrock implements the Amazon Bedrock ConverseStream API provider.
//
// Uses the AWS SDK v2 for Go with SigV4 signing. Supports Claude, Nova, Mistral,
// and other models hosted on Bedrock. Handles thinking/reasoning, tool calling,
// prompt caching, and image content.
package bedrock

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	bedrockdoc "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/aws/smithy-go"
	bearer "github.com/aws/smithy-go/auth/bearer"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/internal/jsonparse"
)

func init() {
	goai.RegisterApi(&goai.ApiProvider{
		Api:          goai.ApiBedrockConverseStream,
		Stream:       streamBedrock,
		StreamSimple: streamBedrockSimple,
	})
}

func streamBedrockSimple(ctx context.Context, model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	return streamBedrock(ctx, model, convCtx, opts)
}

func streamBedrock(ctx context.Context, model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	ch := make(chan goai.Event, 32)
	send := goai.NewAssistantEventSender(ch)

	go func() {
		defer close(ch)

		goai.GetLogger().Debug("stream start", "api", "bedrock-converse-stream", "provider", model.Provider, "model", model.ID)

		// The AWS SDK owns the request handler; do not silently drop an override.
		if opts != nil && opts.HTTPTransport != nil {
			//lint:ignore ST1005 Preserve the pinned provider diagnostic.
			err := errors.New("Custom fetch is not supported by the Amazon Bedrock adapter")
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: bedrockErrorMessage(model, err), Err: err})
			return
		}

		strictSessionID := ""
		if opts != nil {
			strictSessionID = opts.SessionID
		}
		requestContext := convCtx
		if hasBedrockStrictToolLimitRejection(strictSessionID) {
			requestContext = withoutPreferredBedrockStrictTools(convCtx, model)
		}
		tools := requestContext.Tools
		if opts != nil && opts.ToolChoice == goai.ToolChoiceNone {
			tools = nil
		}
		hasPreferredStrict, err := validateBedrockStrictTools(model, tools)
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}

		// Resolve region/config, matching upstream's precedence: ARN-embedded >
		// scoped/process env > explicit endpoint region when pinned > us-east-1.
		env := goai.ProviderEnvFromOptions(opts)
		configuredRegion := getConfiguredBedrockRegion(model, opts, env)
		ambientProfile := goai.GetProviderEnvValue("AWS_PROFILE", nil) != ""
		endpointRegion := getStandardBedrockEndpointRegion(model.BaseURL)
		useExplicitEndpoint := shouldUseExplicitBedrockEndpoint(model.BaseURL, configuredRegion, ambientProfile)
		region := bedrockARNRegion(model.ID)
		if region == "" {
			region = configuredRegion
		}
		if region == "" && endpointRegion != "" && useExplicitEndpoint {
			region = endpointRegion
		}
		if region == "" && !ambientProfile {
			region = "us-east-1"
		}

		var loadOpts []func(*config.LoadOptions) error
		if region != "" {
			loadOpts = append(loadOpts, config.WithRegion(region))
		}
		profile := goai.GetProviderEnvValue("AWS_PROFILE", env)
		scopedProfile := false
		if env != nil && env["AWS_PROFILE"] != "" {
			scopedProfile = true
		}
		if opts != nil && opts.Profile != "" {
			profile = opts.Profile
			scopedProfile = true
		}
		if profile != "" {
			loadOpts = append(loadOpts, config.WithSharedConfigProfile(profile))
		}
		if !scopedProfile {
			if creds := getConfiguredBedrockCredentials(env); creds != nil {
				loadOpts = append(loadOpts, config.WithCredentialsProvider(creds))
			}
		}
		if goai.GetProviderEnvValue("AWS_BEDROCK_SKIP_AUTH", env) == "1" {
			loadOpts = append(loadOpts, config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("dummy-access-key", "dummy-secret-key", "")))
		}

		// Load AWS config
		awsCfg, err := config.LoadDefaultConfig(ctx, loadOpts...)
		if err != nil {
			goai.GetLogger().Warn("AWS config error", "error", err)
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: fmt.Errorf("AWS config: %w", err)})
			return
		}

		// Create client
		clientOpts := []func(*bedrockruntime.Options){func(o *bedrockruntime.Options) {
			o.APIOptions = append(o.APIOptions, awsmiddleware.AddRawResponseToMetadata, addBedrockErrorBodyCapture)
		}}
		if model.BaseURL != "" && useExplicitEndpoint {
			clientOpts = append(clientOpts, func(o *bedrockruntime.Options) {
				o.BaseEndpoint = aws.String(model.BaseURL)
			})
		}
		token := goai.GetProviderEnvValue("AWS_BEARER_TOKEN_BEDROCK", env)
		if opts != nil {
			if opts.BearerToken != "" {
				token = opts.BearerToken
			} else if opts.APIKey != "" {
				token = opts.APIKey
			}
		}
		if token != "" && goai.GetProviderEnvValue("AWS_BEDROCK_SKIP_AUTH", env) != "1" {
			clientOpts = append(clientOpts, func(o *bedrockruntime.Options) {
				o.BearerAuthTokenProvider = bearer.StaticTokenProvider{Token: bearer.Token{Value: token}}
				o.AuthSchemePreference = []string{"httpBearerAuth"}
			})
		}
		if goai.GetProviderEnvValue("AWS_BEDROCK_FORCE_HTTP1", env) == "1" {
			clientOpts = append(clientOpts, func(o *bedrockruntime.Options) {
				o.HTTPClient = &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: false}}
			})
		}
		clientOpts = append(clientOpts, func(o *bedrockruntime.Options) {
			var identity *goai.ClientIdentity
			if opts != nil {
				identity = opts.Identity
			}
			if identity != nil && identity.UserAgent != nil && identity.UserAgent.Custom != nil {
				o.APIOptions = append(o.APIOptions, awsmiddleware.AddUserAgentKey(*identity.UserAgent.Custom))
			} else if identity != nil && identity.UserAgent != nil && identity.UserAgent.Mode == "short" {
				o.APIOptions = append(o.APIOptions, awsmiddleware.AddUserAgentKey("pi"))
			} else {
				o.APIOptions = append(o.APIOptions, awsmiddleware.AddUserAgentKeyValue("pi", goai.GetClientVersion(identity)))
			}
		})
		if opts != nil && (len(opts.Headers) > 0 || len(opts.SuppressHeaders) > 0) {
			headers := cloneStringMap(opts.Headers)
			suppress := append([]string(nil), opts.SuppressHeaders...)
			clientOpts = append(clientOpts, func(o *bedrockruntime.Options) {
				o.APIOptions = append(o.APIOptions, addCustomHeadersMiddleware(headers, suppress))
			})
		}
		client := bedrockruntime.NewFromConfig(awsCfg, clientOpts...)

		// Build request
		input := buildConverseInput(model, requestContext, opts)
		payload, err := goai.InvokeOnPayload(opts, input, model)
		if err != nil {
			send(&goai.ErrorEvent{Reason: goai.StopReasonError, Err: err})
			return
		}
		if replaced, ok := payload.(*bedrockruntime.ConverseStreamInput); ok && replaced != nil {
			input = replaced
		}

		// Only pre-stream validation failures may downgrade preferred schemas.
		var fallbackDiagnostics []goai.AssistantMessageDiagnostic
		resp, err := client.ConverseStream(ctx, input)
		if err != nil && ctx.Err() == nil && hasPreferredStrict && bedrockStrictLimit(err) {
			rememberBedrockStrictToolLimitRejection(strictSessionID)
			fallbackDiagnostics = append(fallbackDiagnostics, goai.AssistantMessageDiagnostic{Type: "bedrock_strict_tools_fallback", Timestamp: time.Now().UnixMilli(), Error: goai.DiagnosticError{Message: err.Error()}, Details: map[string]any{"reason": "strict_tool_limits_exceeded"}})
			retryInput := *input
			retryInput.ToolConfig = buildBedrockToolConfig(model, requestContext.Tools, true, opts)
			payload, hookErr := goai.InvokeOnPayload(opts, &retryInput, model)
			if hookErr != nil {
				msg := bedrockErrorMessage(model, hookErr)
				msg.Diagnostics = append(msg.Diagnostics, fallbackDiagnostics...)
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: msg, Err: hookErr})
				return
			}
			if replaced, ok := payload.(*bedrockruntime.ConverseStreamInput); ok && replaced != nil {
				input = replaced
			} else {
				input = &retryInput
			}
			resp, err = client.ConverseStream(ctx, input)
		}
		if err != nil {
			if ctx.Err() != nil {
				msg := bedrockErrorMessage(model, ctx.Err())
				msg.StopReason = goai.StopReasonAborted
				msg.Diagnostics = append(msg.Diagnostics, fallbackDiagnostics...)
				send(&goai.ErrorEvent{Reason: goai.StopReasonAborted, Error: msg, Err: ctx.Err()})
			} else {
				goai.GetLogger().Warn("Bedrock API error", "provider", model.Provider, "model", model.ID, "error", err)
				msg := bedrockErrorMessage(model, err)
				msg.Diagnostics = append(msg.Diagnostics, fallbackDiagnostics...)
				appendBedrockFailureDiagnostic(msg, err, "")
				send(&goai.ErrorEvent{Reason: goai.StopReasonError, Error: msg, Err: fmt.Errorf("bedrock: %w", err)})
			}
			return
		}

		invokeBedrockResponseHook(opts, resp, model)
		processBedrockStream(ctx, resp, model, opts, send, fallbackDiagnostics...)
	}()

	return ch
}

func invokeBedrockResponseHook(opts *goai.StreamOptions, resp *bedrockruntime.ConverseStreamOutput, model *goai.Model) {
	if resp == nil {
		return
	}
	response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}}
	if raw, ok := awsmiddleware.GetRawResponse(resp.ResultMetadata).(*smithyhttp.Response); ok && raw != nil && raw.Response != nil {
		response.StatusCode = raw.StatusCode
		response.Header = raw.Header.Clone()
		if response.Header == nil {
			response.Header = http.Header{}
		}
	}
	if requestID, _ := awsmiddleware.GetRequestIDMetadata(resp.ResultMetadata); requestID != "" && response.Header.Get("X-Amzn-Requestid") == "" {
		response.Header.Set("X-Amzn-Requestid", requestID)
	}
	goai.InvokeOnResponse(opts, response, model)
}

var standardBedrockEndpointRe = regexp.MustCompile(`^bedrock-runtime(?:-fips)?\.([a-z0-9-]+)\.amazonaws\.com(?:\.cn)?$`)

const (
	interleavedThinkingBeta     = "interleaved-thinking-2025-05-14"
	thinkingBindingControlsBeta = "thinking-binding-controls-2026-08-01"
)

func getConfiguredBedrockRegion(model *goai.Model, opts *goai.StreamOptions, env goai.ProviderEnv) string {
	if r := bedrockARNRegion(model.ID); r != "" {
		return r
	}
	if opts != nil && opts.Region != "" {
		return opts.Region
	}
	if r := goai.GetProviderEnvValue("AWS_REGION", env); r != "" {
		return r
	}
	return goai.GetProviderEnvValue("AWS_DEFAULT_REGION", env)
}

func getConfiguredBedrockCredentials(env goai.ProviderEnv) aws.CredentialsProvider {
	accessKeyID := goai.GetProviderEnvValue("AWS_ACCESS_KEY_ID", env)
	secretAccessKey := goai.GetProviderEnvValue("AWS_SECRET_ACCESS_KEY", env)
	if accessKeyID == "" || secretAccessKey == "" {
		return nil
	}
	sessionToken := goai.GetProviderEnvValue("AWS_SESSION_TOKEN", env)
	return credentials.NewStaticCredentialsProvider(accessKeyID, secretAccessKey, sessionToken)
}

func bedrockARNRegion(modelID string) string {
	parts := strings.Split(modelID, ":")
	if len(parts) >= 4 && strings.HasPrefix(parts[0], "arn") && strings.HasPrefix(parts[2], "bedrock") {
		return parts[3]
	}
	return ""
}

func extractRegionFromURL(baseURL string) string {
	return getStandardBedrockEndpointRegion(baseURL)
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func isReservedBedrockHeader(key string) bool {
	lower := strings.ToLower(key)
	return lower == "authorization" || lower == "host" || strings.HasPrefix(lower, "x-amz-")
}

func applyBedrockCustomHeaders(req *smithyhttp.Request, headers map[string]string, suppressHeaders []string) {
	if req == nil {
		return
	}
	for k, v := range headers {
		if !isReservedBedrockHeader(k) {
			req.Header.Set(k, v)
		}
	}
	for _, name := range suppressHeaders {
		if !isReservedBedrockHeader(name) {
			req.Header.Del(name)
		}
	}
}

func addCustomHeadersMiddleware(headers map[string]string, suppressHeaders []string) func(*middleware.Stack) error {
	return func(stack *middleware.Stack) error {
		return stack.Build.Add(middleware.BuildMiddlewareFunc("go-ai-custom-headers", func(ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler) (out middleware.BuildOutput, metadata middleware.Metadata, err error) {
			if req, ok := in.Request.(*smithyhttp.Request); ok {
				applyBedrockCustomHeaders(req, headers, suppressHeaders)
			}
			return next.HandleBuild(ctx, in)
		}), middleware.After)
	}
}

func getStandardBedrockEndpointRegion(baseURL string) string {
	if baseURL == "" {
		return ""
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	m := standardBedrockEndpointRe.FindStringSubmatch(strings.ToLower(u.Hostname()))
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func shouldUseExplicitBedrockEndpoint(baseURL, configuredRegion string, hasAmbientConfiguredProfile bool) bool {
	endpointRegion := getStandardBedrockEndpointRegion(baseURL)
	if endpointRegion == "" {
		return baseURL != ""
	}
	return configuredRegion == "" && !hasAmbientConfiguredProfile
}

// isGovCloudBedrockTarget checks if the model targets a GovCloud region.
func isGovCloudBedrockTarget(model *goai.Model, opts *goai.StreamOptions, env goai.ProviderEnv) bool {
	region := getConfiguredBedrockRegion(model, opts, env)
	if strings.HasPrefix(strings.ToLower(region), "us-gov-") {
		return true
	}
	id := strings.ToLower(model.ID)
	return strings.HasPrefix(id, "us-gov.") || strings.HasPrefix(id, "arn:aws-us-gov:")
}

// --- Request building ---

func buildConverseInput(model *goai.Model, convCtx *goai.Context, opts *goai.StreamOptions) *bedrockruntime.ConverseStreamInput {
	input := &bedrockruntime.ConverseStreamInput{
		ModelId: aws.String(model.ID),
	}

	// Resolve cache retention
	cacheRetention := ""
	if opts != nil && opts.CacheRetention != "" {
		cacheRetention = string(opts.CacheRetention)
	}
	if cacheRetention == "" {
		if goai.GetProviderEnvValue("PI_CACHE_RETENTION", goai.ProviderEnvFromOptions(opts)) == "long" {
			cacheRetention = "long"
		} else {
			cacheRetention = "short"
		}
	}

	// System prompt
	if convCtx.SystemPrompt != "" {
		input.System = []types.SystemContentBlock{
			&types.SystemContentBlockMemberText{
				Value: goai.SanitizeSurrogates(convCtx.SystemPrompt),
			},
		}
		if cacheRetention != "none" && supportsPromptCaching(model, goai.ProviderEnvFromOptions(opts)) {
			cp := types.CachePointBlock{Type: types.CachePointTypeDefault}
			if cacheRetention == "long" {
				cp.Ttl = types.CacheTTLOneHour
			}
			input.System = append(input.System, &types.SystemContentBlockMemberCachePoint{
				Value: cp,
			})
		}
	}

	// Messages
	input.Messages = convertMessages(convCtx, model, cacheRetention, goai.ProviderEnvFromOptions(opts))

	// Inference config
	inferenceConfig := &types.InferenceConfiguration{}
	hasConfig := false
	if opts != nil && opts.MaxTokens != nil {
		inferenceConfig.MaxTokens = aws.Int32(int32(goai.ClampStreamMaxTokens(model, convCtx, opts)))
		hasConfig = true
	}
	if opts != nil && opts.Temperature != nil {
		temp := float32(*opts.Temperature)
		inferenceConfig.Temperature = &temp
		hasConfig = true
	}
	if hasConfig {
		input.InferenceConfig = inferenceConfig
	}
	if opts != nil && len(opts.RequestMetadata) > 0 {
		input.RequestMetadata = opts.RequestMetadata
	}

	if opts == nil || opts.ToolChoice != goai.ToolChoiceNone {
		input.ToolConfig = buildBedrockToolConfig(model, convCtx.Tools, false, opts)
	}

	// Thinking config for Claude models. Newer Claude models on Bedrock support
	// adaptive thinking with native effort strings; older models use token budgets.
	isClaude := isAnthropicClaudeModel(model)
	if model.Reasoning && opts != nil && opts.Reasoning != nil && isClaude {
		var addFields map[string]interface{}
		govCloud := isGovCloudBedrockTarget(model, opts, goai.ProviderEnvFromOptions(opts))
		if supportsAdaptiveThinking(model) {
			thinkingField := map[string]interface{}{"type": "adaptive"}
			if !govCloud {
				thinkingField["display"] = "summarized"
			}
			useBlockBinding := !govCloud && supportsThinkingBlockBinding(model)
			if useBlockBinding {
				thinkingField["block_binding"] = map[string]interface{}{"prefix_mismatch_behavior": "drop_block"}
			}
			addFields = map[string]interface{}{
				"thinking":      thinkingField,
				"output_config": map[string]interface{}{"effort": mapThinkingLevelToEffort(model, *opts.Reasoning)},
			}
			if useBlockBinding {
				addFields["anthropic_beta"] = []string{thinkingBindingControlsBeta}
			}
		} else {
			budget := goai.GetThinkingBudget(*opts.Reasoning, opts.ThinkingBudgets)
			thinkingField := map[string]interface{}{
				"type":          "enabled",
				"budget_tokens": budget,
			}
			if !govCloud {
				thinkingField["display"] = "summarized"
			}
			addFields = map[string]interface{}{
				"thinking":       thinkingField,
				"anthropic_beta": []string{interleavedThinkingBeta},
			}
		}
		input.AdditionalModelRequestFields = mustDocument(mustJSON(addFields))
	}

	if model.Reasoning && !isClaude {
		isGPT, isGPTOSS := false, false
		for _, candidate := range getModelMatchCandidates(model.ID, model.Name) {
			isGPT = isGPT || strings.Contains(candidate, "gpt-")
			isGPTOSS = isGPTOSS || strings.Contains(candidate, "gpt-oss")
		}
		if !isGPT {
			// Other families send only explicit mappings, including off when present.
			level := goai.ThinkingOff
			if opts != nil && opts.Reasoning != nil {
				level = goai.ModelThinkingLevel(*opts.Reasoning)
			}
			if effort := model.ThinkingLevelMap[level]; effort != nil {
				input.AdditionalModelRequestFields = mustDocument(mustJSON(map[string]any{"reasoning_effort": *effort}))
			}
			return input
		}
		if opts == nil || opts.Reasoning == nil {
			return input
		}

		level := *opts.Reasoning
		effort := string(level)
		if level == goai.ThinkingMinimal {
			effort = "low"
		}
		if isGPTOSS {
			if level == goai.ThinkingXHigh || level == goai.ThinkingMax {
				effort = "high"
			}
			input.AdditionalModelRequestFields = mustDocument(mustJSON(map[string]any{"reasoning_effort": effort}))
		} else {
			if mapped, ok := model.ThinkingLevelMap[goai.ModelThinkingLevel(level)]; ok && mapped != nil {
				effort = *mapped
			}
			input.AdditionalModelRequestFields = mustDocument(mustJSON(map[string]any{"reasoning": map[string]any{"effort": effort}}))
		}
	}
	return input
}

func bedrockToolResultText(text string) string {
	text = goai.SanitizeSurrogates(text)
	if strings.TrimSpace(text) == "" {
		return "<empty>"
	}
	return text
}

func convertMessages(convCtx *goai.Context, model *goai.Model, cacheRetention string, env goai.ProviderEnv) []types.Message {
	var result []types.Message
	transformed := goai.TransformMessages(convCtx.Messages, model)

	for i := 0; i < len(transformed); i++ {
		msg := transformed[i]
		switch msg.Role {
		case goai.RoleUser:
			var content []types.ContentBlock
			for _, b := range msg.Content {
				switch b.Type {
				case "text":
					text := goai.SanitizeSurrogates(b.Text)
					if strings.TrimSpace(text) == "" {
						continue
					}
					content = append(content, &types.ContentBlockMemberText{Value: text})
				case "image":
					content = append(content, createImageBlock(b.MimeType, b.Data))
				}
			}
			if len(content) == 0 {
				content = append(content, &types.ContentBlockMemberText{Value: "<empty>"})
			}
			result = append(result, types.Message{
				Role:    types.ConversationRoleUser,
				Content: content,
			})

		case goai.RoleAssistant:
			var content []types.ContentBlock
			for _, b := range msg.Content {
				switch b.Type {
				case "text":
					text := goai.SanitizeSurrogates(b.Text)
					if strings.TrimSpace(text) == "" {
						continue
					}
					content = append(content, &types.ContentBlockMemberText{Value: text})
				case "toolCall":
					content = append(content, &types.ContentBlockMemberToolUse{
						Value: types.ToolUseBlock{
							ToolUseId: aws.String(b.ID),
							Name:      aws.String(b.Name),
							Input:     mustDocument(mustJSON(sanitizeBedrockDocumentValue(b.Arguments))),
						},
					})
				case "thinking":
					if compat := model.BedrockCompat; compat != nil && compat.SupportsReasoningReplay != nil && !*compat.SupportsReasoningReplay {
						continue
					}
					if b.Redacted {
						if decoded, err := base64.StdEncoding.DecodeString(b.ThinkingSignature); err == nil && len(decoded) > 0 {
							content = append(content, &types.ContentBlockMemberReasoningContent{Value: &types.ReasoningContentBlockMemberRedactedContent{Value: decoded}})
						}
						continue
					}
					if strings.TrimSpace(b.Thinking) == "" {
						continue
					}
					text := goai.SanitizeSurrogates(b.Thinking)
					reasoning := types.ReasoningTextBlock{Text: &text}
					if supportsThinkingSignature(model) {
						// Claude rejects unsigned reasoning blocks; keep the plain-text fallback.
						if b.ThinkingSignature == "" {
							content = append(content, &types.ContentBlockMemberText{Value: text})
							continue
						}
						reasoning.Signature = aws.String(b.ThinkingSignature)
					}
					content = append(content, &types.ContentBlockMemberReasoningContent{
						Value: &types.ReasoningContentBlockMemberReasoningText{Value: reasoning},
					})
				}
			}
			if len(content) > 0 {
				result = append(result, types.Message{
					Role:    types.ConversationRoleAssistant,
					Content: content,
				})
			}

		case goai.RoleToolResult:
			var results []types.ContentBlock
			var trailing []types.ContentBlock
			for ; i < len(transformed) && transformed[i].Role == goai.RoleToolResult; i++ {
				result := transformed[i]
				var content []types.ToolResultContentBlock
				var images []types.ContentBlock
				text := ""
				for _, block := range result.Content {
					if block.Type == "text" {
						text += block.Text
					}
				}
				text = bedrockToolResultText(text)
				content = append(content, &types.ToolResultContentBlockMemberText{Value: text})
				imageRun := false
				for _, block := range result.Content {
					if block.Type != "image" {
						imageRun = false
						continue
					}
					image := createImageBlock(block.MimeType, block.Data).(*types.ContentBlockMemberImage).Value
					if result.IsError && strings.Contains(strings.ToLower(model.ID), "anthropic") {
						if !imageRun {
							content = append(content, &types.ToolResultContentBlockMemberText{Value: "(image attached after the tool results)"})
						}
						imageRun = true
						images = append(images, &types.ContentBlockMemberImage{Value: image})
					} else {
						content = append(content, &types.ToolResultContentBlockMemberImage{Value: image})
					}
				}
				status := types.ToolResultStatusSuccess
				if result.IsError {
					status = types.ToolResultStatusError
				}
				results = append(results, &types.ContentBlockMemberToolResult{Value: types.ToolResultBlock{ToolUseId: aws.String(result.ToolCallID), Content: content, Status: status}})
				if len(images) > 0 {
					trailing = append(trailing, &types.ContentBlockMemberText{Value: "Images from tool result " + result.ToolCallID + ":"})
					trailing = append(trailing, images...)
				}
			}
			i--
			result = append(result, types.Message{Role: types.ConversationRoleUser, Content: append(results, trailing...)})
		}
	}

	// Add cache point to last user message for supported models
	if cacheRetention != "none" && supportsPromptCaching(model, env) && len(result) > 0 {
		last := &result[len(result)-1]
		if last.Role == types.ConversationRoleUser && last.Content != nil {
			cp := types.CachePointBlock{Type: types.CachePointTypeDefault}
			if cacheRetention == "long" {
				cp.Ttl = types.CacheTTLOneHour
			}
			last.Content = append(last.Content, &types.ContentBlockMemberCachePoint{Value: cp})
		}
	}

	return result
}

// getModelMatchCandidates returns lowercased and normalized variants of model ID/name
// for matching. Normalizes separators (spaces, underscores, dots, colons) to hyphens.
func getModelMatchCandidates(modelID string, modelName string) []string {
	values := []string{modelID}
	if modelName != "" {
		values = append(values, modelName)
	}
	var candidates []string
	for _, v := range values {
		lower := strings.ToLower(v)
		candidates = append(candidates, lower)
		// Normalize separators to hyphens
		normalized := strings.NewReplacer(" ", "-", "_", "-", ".", "-", ":", "-").Replace(lower)
		if normalized != lower {
			candidates = append(candidates, normalized)
		}
	}
	return candidates
}

func supportsAdaptiveThinking(model *goai.Model) bool {
	if model == nil {
		return false
	}
	for _, s := range getModelMatchCandidates(model.ID, model.Name) {
		if strings.Contains(s, "opus-4-6") || strings.Contains(s, "opus-4-7") ||
			strings.Contains(s, "opus-4-8") || strings.Contains(s, "opus-5") ||
			strings.Contains(s, "sonnet-4-6") || strings.Contains(s, "sonnet-5") ||
			strings.Contains(s, "fable-5") || strings.Contains(s, "haiku-5") {
			return true
		}
	}
	return false
}

func supportsNativeXhighEffort(model *goai.Model) bool {
	if model == nil {
		return false
	}
	for _, s := range getModelMatchCandidates(model.ID, model.Name) {
		if strings.Contains(s, "opus-4-7") || strings.Contains(s, "opus-4-8") ||
			strings.Contains(s, "opus-5") || strings.Contains(s, "sonnet-5") ||
			strings.Contains(s, "fable-5") || strings.Contains(s, "haiku-5") {
			return true
		}
	}
	return false
}

func supportsThinkingBlockBinding(model *goai.Model) bool {
	if model == nil {
		return false
	}
	for _, s := range getModelMatchCandidates(model.ID, model.Name) {
		if strings.Contains(s, "opus-4-7") || strings.Contains(s, "opus-4-8") ||
			strings.Contains(s, "opus-5") || strings.Contains(s, "sonnet-5") ||
			strings.Contains(s, "fable-5") || strings.Contains(s, "haiku-5") {
			return true
		}
	}
	return false
}

// isAnthropicClaudeModel checks if the model is a Claude model on Bedrock.
func isAnthropicClaudeModel(model *goai.Model) bool {
	if model == nil {
		return false
	}
	for _, s := range getModelMatchCandidates(model.ID, model.Name) {
		if strings.Contains(s, "claude") {
			return true
		}
	}
	return false
}

// supportsPromptCaching returns true for Bedrock Claude models that support cache points.
func supportsPromptCaching(model *goai.Model, env goai.ProviderEnv) bool {
	candidates := getModelMatchCandidates(model.ID, model.Name)
	hasClaudeRef := false
	for _, s := range candidates {
		if strings.Contains(s, "claude") {
			hasClaudeRef = true
			break
		}
	}
	if !hasClaudeRef {
		return goai.GetProviderEnvValue("AWS_BEDROCK_FORCE_CACHE", env) == "1"
	}
	// Claude 4.x models
	for _, s := range candidates {
		if strings.Contains(s, "-4-") || strings.Contains(s, "haiku-5") {
			return true
		}
	}
	// Claude 3.7 Sonnet
	for _, s := range candidates {
		if strings.Contains(s, "claude-3-7-sonnet") {
			return true
		}
	}
	// Claude 3.5 Haiku
	for _, s := range candidates {
		if strings.Contains(s, "claude-3-5-haiku") {
			return true
		}
	}
	return false
}

// supportsThinkingSignature returns true for models that support reasoning signatures.
func supportsThinkingSignature(model *goai.Model) bool {
	return isAnthropicClaudeModel(model)
}

func mapThinkingLevelToEffort(model *goai.Model, level goai.ThinkingLevel) string {
	if level == goai.ThinkingXHigh && supportsNativeXhighEffort(model) {
		return "xhigh"
	}
	if mapped, ok := goai.MapThinkingLevel(model, goai.ModelThinkingLevel(level)); ok {
		return mapped
	}
	switch level {
	case goai.ThinkingMinimal, goai.ThinkingLow:
		return "low"
	case goai.ThinkingHigh, goai.ThinkingXHigh:
		return "high"
	default:
		return "medium"
	}
}

func createImageBlock(mimeType, data string) types.ContentBlock {
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		decoded = []byte(data)
	}

	var format types.ImageFormat
	switch strings.ToLower(mimeType) {
	case "image/jpeg", "image/jpg":
		format = types.ImageFormatJpeg
	case "image/png":
		format = types.ImageFormatPng
	case "image/gif":
		format = types.ImageFormatGif
	case "image/webp":
		format = types.ImageFormatWebp
	default:
		format = types.ImageFormatPng
	}

	return &types.ContentBlockMemberImage{
		Value: types.ImageBlock{
			Source: &types.ImageSourceMemberBytes{Value: decoded},
			Format: format,
		},
	}
}

func sanitizeBedrockDocumentValue(value interface{}) interface{} {
	switch v := value.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(v))
		for key, nested := range v {
			if key == "" {
				continue
			}
			out[key] = sanitizeBedrockDocumentValue(nested)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(v))
		for i, nested := range v {
			out[i] = sanitizeBedrockDocumentValue(nested)
		}
		return out
	default:
		return value
	}
}

func mustDocument(data json.RawMessage) bedrockdoc.Interface {
	var v interface{}
	json.Unmarshal(data, &v)
	return bedrockdoc.NewLazyDocument(v)
}

func mustJSON(v interface{}) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func finalizeBedrockThinkingBlock(block *goai.ContentBlock, redacted []byte) {
	if block == nil || block.Type != "thinking" || !block.Redacted || len(redacted) == 0 {
		return
	}
	block.ThinkingSignature = base64.StdEncoding.EncodeToString(redacted)
}

// --- Stream processing ---

func processConverseStream(resp *bedrockruntime.ConverseStreamOutput, model *goai.Model, send func(goai.Event), diagnostics ...goai.AssistantMessageDiagnostic) {
	processBedrockStream(context.Background(), resp, model, nil, send, diagnostics...)
}

func processBedrockStream(ctx context.Context, resp *bedrockruntime.ConverseStreamOutput, model *goai.Model, opts *goai.StreamOptions, send func(goai.Event), diagnostics ...goai.AssistantMessageDiagnostic) {
	responseRequestID, _ := awsmiddleware.GetRequestIDMetadata(resp.ResultMetadata)
	partial := &goai.Message{
		Role:        goai.RoleAssistant,
		Api:         model.Api,
		Provider:    model.Provider,
		Model:       model.ID,
		Usage:       &goai.Usage{},
		StopReason:  goai.StopReasonPending,
		Diagnostics: diagnostics,
	}

	// Track content blocks by their Bedrock index
	type blockState struct {
		contentIdx int
		arguments  *jsonparse.ToolCallArgumentsStream
		redacted   []byte
	}
	blockMap := map[int]*blockState{}
	// Only redacted bytes need finalisation for blocks that never stopped.
	// Unfinished tools keep their preview; EOF must not fabricate an end event.
	flushOpenBlocks := func() {
		for index, bs := range blockMap {
			finalizeBedrockThinkingBlock(&partial.Content[bs.contentIdx], bs.redacted)
			delete(blockMap, index)
		}
	}

	fail := func(err error) {
		flushOpenBlocks()
		reason := goai.StopReasonError
		if ctx.Err() != nil {
			reason = goai.StopReasonAborted
			err = ctx.Err()
		}
		partial.StopReason = reason
		partial.ErrorMessage = formatBedrockError(err)
		partial.Timestamp = time.Now().UnixMilli()
		if reason != goai.StopReasonAborted {
			appendBedrockFailureDiagnostic(partial, err, responseRequestID)
		}
		send(&goai.ErrorEvent{Reason: reason, Error: partial, Err: err})
	}
	stream := resp.GetStream()
	if stream == nil {
		//lint:ignore ST1005 Provider name is a proper noun; preserve the public diagnostic.
		fail(fmt.Errorf("Bedrock response missing event stream"))
		return
	}
	defer stream.Close()
	events := stream.Events()
consume:
	for {
		var event types.ConverseStreamOutput
		select {
		case <-ctx.Done():
			fail(ctx.Err())
			return
		case next, ok := <-events:
			if !ok {
				break consume
			}
			event = next
		}
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		if opts != nil && opts.OnProviderStreamEvent != nil {
			if err := opts.OnProviderStreamEvent(event, model); err != nil {
				fail(err)
				return
			}
		}
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		switch e := event.(type) {
		case *types.ConverseStreamOutputMemberMessageStart:
			if e.Value.Role != types.ConversationRoleAssistant {
				//lint:ignore ST1005 upstream pi-ai exact error string starts with a capital letter.
				fail(fmt.Errorf("Unexpected assistant message start but got user message start instead"))
				return
			}
			send(&goai.StartEvent{Partial: partial})

		case *types.ConverseStreamOutputMemberContentBlockStart:
			idx := 0
			if e.Value.ContentBlockIndex != nil {
				idx = int(*e.Value.ContentBlockIndex)
			}
			start := e.Value.Start
			if start != nil {
				switch s := start.(type) {
				case *types.ContentBlockStartMemberToolUse:
					partial.Content = append(partial.Content, goai.ContentBlock{
						Type:      "toolCall",
						ID:        aws.ToString(s.Value.ToolUseId),
						Name:      aws.ToString(s.Value.Name),
						Arguments: map[string]any{},
					})
					ci := len(partial.Content) - 1
					blockMap[idx] = &blockState{contentIdx: ci, arguments: &jsonparse.ToolCallArgumentsStream{}}
					send(&goai.ToolCallStartEvent{ContentIndex: ci, Partial: partial})
				}
			}

		case *types.ConverseStreamOutputMemberContentBlockDelta:
			idx := 0
			if e.Value.ContentBlockIndex != nil {
				idx = int(*e.Value.ContentBlockIndex)
			}
			delta := e.Value.Delta

			switch d := delta.(type) {
			case *types.ContentBlockDeltaMemberText:
				bs, ok := blockMap[idx]
				if !ok {
					// New text block
					partial.Content = append(partial.Content, goai.ContentBlock{Type: "text"})
					ci := len(partial.Content) - 1
					bs = &blockState{contentIdx: ci}
					blockMap[idx] = bs
					send(&goai.TextStartEvent{ContentIndex: ci, Partial: partial})
				}
				if partial.Content[bs.contentIdx].Type != "text" {
					continue
				}
				partial.Content[bs.contentIdx].Text += d.Value
				send(&goai.TextDeltaEvent{ContentIndex: bs.contentIdx, Delta: d.Value, Partial: partial})

			case *types.ContentBlockDeltaMemberToolUse:
				bs, ok := blockMap[idx]
				if !ok {
					continue
				}
				if partial.Content[bs.contentIdx].Type != "toolCall" || bs.arguments == nil {
					continue
				}
				input := aws.ToString(d.Value.Input)
				partial.Content[bs.contentIdx].Arguments = bs.arguments.Append(input)
				send(&goai.ToolCallDeltaEvent{ContentIndex: bs.contentIdx, Delta: input, Partial: partial})

			case *types.ContentBlockDeltaMemberReasoningContent:
				bs, ok := blockMap[idx]
				if !ok {
					partial.Content = append(partial.Content, goai.ContentBlock{Type: "thinking"})
					ci := len(partial.Content) - 1
					bs = &blockState{contentIdx: ci}
					blockMap[idx] = bs
					send(&goai.ThinkingStartEvent{ContentIndex: ci, Partial: partial})
				}
				if partial.Content[bs.contentIdx].Type != "thinking" {
					continue
				}
				// ReasoningContentBlockDelta is a union type
				switch rc := d.Value.(type) {
				case *types.ReasoningContentBlockDeltaMemberText:
					partial.Content[bs.contentIdx].Thinking += rc.Value
					send(&goai.ThinkingDeltaEvent{ContentIndex: bs.contentIdx, Delta: rc.Value, Partial: partial})
				case *types.ReasoningContentBlockDeltaMemberSignature:
					if !partial.Content[bs.contentIdx].Redacted {
						partial.Content[bs.contentIdx].ThinkingSignature += rc.Value
					}
				case *types.ReasoningContentBlockDeltaMemberRedactedContent:
					if !partial.Content[bs.contentIdx].Redacted {
						partial.Content[bs.contentIdx].Redacted = true
						partial.Content[bs.contentIdx].Thinking = "[Reasoning redacted]"
						partial.Content[bs.contentIdx].ThinkingSignature = ""
						send(&goai.ThinkingDeltaEvent{ContentIndex: bs.contentIdx, Delta: "[Reasoning redacted]", Partial: partial})
					}
					bs.redacted = append(bs.redacted, rc.Value...)
				}
			}

		case *types.ConverseStreamOutputMemberContentBlockStop:
			idx := 0
			if e.Value.ContentBlockIndex != nil {
				idx = int(*e.Value.ContentBlockIndex)
			}
			bs, ok := blockMap[idx]
			if !ok {
				continue
			}
			delete(blockMap, idx)
			ci := bs.contentIdx
			block := partial.Content[ci]
			switch block.Type {
			case "text":
				send(&goai.TextEndEvent{ContentIndex: ci, Content: block.Text, Partial: partial})
			case "thinking":
				finalizeBedrockThinkingBlock(&partial.Content[ci], bs.redacted)
				send(&goai.ThinkingEndEvent{ContentIndex: ci, Content: partial.Content[ci].Thinking, Partial: partial})
			case "toolCall":
				args, argumentsError := bs.arguments.Finish()
				if args == nil {
					args = map[string]interface{}{}
				}
				partial.Content[ci].Arguments = args
				partial.Content[ci].ArgumentsError = argumentsError
				send(&goai.ToolCallEndEvent{
					ContentIndex: ci,
					ToolCall: goai.ToolCall{
						Type: "toolCall", ID: block.ID, Name: block.Name, Arguments: args, ArgumentsError: argumentsError,
					},
					Partial: partial,
				})
			}

		case *types.ConverseStreamOutputMemberMessageStop:
			partial.RawStopReason = string(e.Value.StopReason)
			partial.StopReason = mapStopReason(e.Value.StopReason)
			if partial.StopReason == goai.StopReasonError {
				partial.ErrorMessage = "Provider stopped with: " + string(e.Value.StopReason)
			}

		case *types.ConverseStreamOutputMemberMetadata:
			if e.Value.Usage != nil {
				u := e.Value.Usage
				partial.Usage = &goai.Usage{
					Input:       int(aws.ToInt32(u.InputTokens)),
					Output:      int(aws.ToInt32(u.OutputTokens)),
					TotalTokens: int(aws.ToInt32(u.TotalTokens)),
				}
				if partial.Usage.TotalTokens == 0 {
					partial.Usage.TotalTokens = partial.Usage.Input + partial.Usage.Output
				}
				// Missing/null details omit the optional one-hour counter; an
				// explicitly present empty list reports zero, matching optional reduce.
				partial.Usage.CacheWrite1hSet = u.CacheDetails != nil
				for _, detail := range u.CacheDetails {
					if detail.Ttl == types.CacheTTLOneHour {
						partial.Usage.CacheWrite1h += int(aws.ToInt32(detail.InputTokens))
					}
				}
				// Cache tokens if available
				if u.CacheReadInputTokens != nil {
					partial.Usage.CacheRead = int(*u.CacheReadInputTokens)
				}
				if u.CacheWriteInputTokens != nil {
					partial.Usage.CacheWrite = int(*u.CacheWriteInputTokens)
				}
				partial.Usage.Cost = goai.CalculateCost(model, partial.Usage)
			}
		}
	}

	if ctx.Err() != nil {
		fail(ctx.Err())
		return
	}
	if err := stream.Err(); err != nil {
		fail(err)
		return
	}

	flushOpenBlocks()

	partial.Timestamp = time.Now().UnixMilli()
	if partial.StopReason == goai.StopReasonPending {
		fail(fmt.Errorf("bedrock stream ended without a stop reason"))
		return
	}
	if partial.StopReason == "" {
		partial.StopReason = goai.StopReasonStop
	}

	send(&goai.DoneEvent{Reason: partial.StopReason, Message: partial})
}

func mapStopReason(reason types.StopReason) goai.StopReason {
	switch reason {
	case types.StopReasonEndTurn, types.StopReasonStopSequence:
		return goai.StopReasonStop
	case types.StopReasonMaxTokens:
		return goai.StopReasonLength
	case types.StopReasonToolUse:
		return goai.StopReasonToolUse
	default:
		return goai.StopReasonError
	}
}

const maxBedrockDiagnosticValueChars = 200

func bedrockErrorMessage(model *goai.Model, err error) *goai.Message {
	msg := &goai.Message{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, Usage: &goai.Usage{}, StopReason: goai.StopReasonError, ErrorMessage: formatBedrockError(err), Timestamp: time.Now().UnixMilli()}
	return msg
}

func appendBedrockFailureDiagnostic(message *goai.Message, err error, fallbackRequestID string) {
	details := map[string]any{}
	if status := extractBedrockHTTPStatus(err); status != 0 {
		details["status"] = status
	}
	if code := extractBedrockErrorCode(err); code != "" {
		details["errorCode"] = code
	}
	requestID := normalizeBedrockDiagnosticValue(extractBedrockRequestID(err, ""))
	if requestID == "" {
		requestID = normalizeBedrockDiagnosticValue(fallbackRequestID)
	}
	if requestID != "" {
		details["requestId"] = requestID
	}
	if len(details) == 0 {
		return
	}
	goai.AppendAssistantMessageDiagnostic(message, goai.AssistantMessageDiagnostic{Type: "bedrock_response_failure", Timestamp: time.Now().UnixMilli(), Details: details})
}

func extractBedrockHTTPStatus(err error) int {
	var responseErr *awshttp.ResponseError
	if errors.As(err, &responseErr) && responseErr.HTTPStatusCode() > 0 {
		return responseErr.HTTPStatusCode()
	}
	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) && statusErr.HTTPStatusCode() > 0 {
		return statusErr.HTTPStatusCode()
	}
	return 0
}

func extractBedrockRequestID(err error, fallback string) string {
	var responseErr *awshttp.ResponseError
	if errors.As(err, &responseErr) {
		if id := responseErr.ServiceRequestID(); id != "" {
			return id
		}
	}
	if fallback != "" {
		return fallback
	}
	return ""
}

func extractBedrockErrorCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := normalizeBedrockDiagnosticValue(apiErr.ErrorCode())
		if strings.HasSuffix(code, "Exception") {
			return code
		}
	}
	var named interface{ ErrorCode() string }
	if errors.As(err, &named) {
		code := normalizeBedrockDiagnosticValue(named.ErrorCode())
		if strings.HasSuffix(code, "Exception") {
			return code
		}
	}
	var nameErr interface{ ErrorName() string }
	if errors.As(err, &nameErr) {
		code := normalizeBedrockDiagnosticValue(nameErr.ErrorName())
		if code != "" && code != "Unknown" && strings.HasSuffix(code, "Exception") {
			return code
		}
	}
	return ""
}

func normalizeBedrockDiagnosticValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxBedrockDiagnosticValueChars {
		return ""
	}
	return value
}
