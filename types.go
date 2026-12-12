// Package goai — core types for the unified LLM API.
//
// These types target the pinned @earendil-works/pi-ai contracts.
// Complete union/API and serialization acceptance remains open; see
// docs/upstream-v1.5.0/README.md for the current evidence and gaps.
package goai

import (
	"encoding/json"
	"net/http"
)

// --- Enums / string types ---

// Api identifies a provider wire protocol.
type Api string

const (
	ApiOpenAICompletions     Api = "openai-completions"
	ApiOpenAIResponses       Api = "openai-responses"
	ApiAzureOpenAIResponses  Api = "azure-openai-responses"
	ApiOpenAICodexResponses  Api = "openai-codex-responses"
	ApiAnthropicMessages     Api = "anthropic-messages"
	ApiBedrockConverseStream Api = "bedrock-converse-stream"
	ApiGoogleGenerativeAI    Api = "google-generative-ai"
	ApiGoogleInteractions    Api = "google-interactions"
	ApiGoogleGeminiCLI       Api = "google-gemini-cli"
	ApiGoogleVertex          Api = "google-vertex"
	ApiMistralConversations  Api = "mistral-conversations"
	ApiPiMessages            Api = "pi-messages"
)

// Provider identifies a model hosting service.
type Provider string

const (
	ProviderOpenAI                  Provider = "openai"
	ProviderAnthropic               Provider = "anthropic"
	ProviderGoogle                  Provider = "google"
	ProviderGoogleAIUltra           Provider = "google-ai-ultra"
	ProviderGoogleGeminiCLI         Provider = "google-gemini-cli"
	ProviderGoogleAntigravity       Provider = "google-antigravity"
	ProviderGoogleVertex            Provider = "google-vertex"
	ProviderAzureOpenAI             Provider = "azure"
	ProviderOpenAICodex             Provider = "openai-codex"
	ProviderGitHubCopilot           Provider = "github-copilot"
	ProviderAmazonBedrock           Provider = "amazon-bedrock"
	ProviderMistral                 Provider = "mistral"
	ProviderXAI                     Provider = "xai"
	ProviderGroq                    Provider = "groq"
	ProviderCerebras                Provider = "cerebras"
	ProviderOpenRouter              Provider = "openrouter"
	ProviderVercelAIGateway         Provider = "vercel-ai-gateway"
	ProviderZAI                     Provider = "zai"
	ProviderMiniMax                 Provider = "minimax"
	ProviderMiniMaxCN               Provider = "minimax-cn"
	ProviderHuggingFace             Provider = "huggingface"
	ProviderFireworks               Provider = "fireworks"
	ProviderOpenCode                Provider = "opencode"
	ProviderTogether                Provider = "together"
	ProviderOpenCodeGo              Provider = "opencode-go"
	ProviderKimiCoding              Provider = "kimi-coding"
	ProviderMeta                    Provider = "meta"
	ProviderDeepSeek                Provider = "deepseek"
	ProviderCloudflareWorkersAI     Provider = "cloudflare-workers-ai"
	ProviderCloudflareAIGateway     Provider = "cloudflare-ai-gateway"
	ProviderMoonshotAI              Provider = "moonshotai"
	ProviderMoonshotAICN            Provider = "moonshotai-cn"
	ProviderXiaomi                  Provider = "xiaomi"
	ProviderQwenTokenPlan           Provider = "qwen-token-plan"
	ProviderQwenTokenPlanCN         Provider = "qwen-token-plan-cn"
	ProviderQwenTokenPlanIndividual Provider = "qwen-token-plan-individual"
	ProviderXiaomiTokenPlanCN       Provider = "xiaomi-token-plan-cn"
	ProviderXiaomiTokenPlanAMS      Provider = "xiaomi-token-plan-ams"
	ProviderXiaomiTokenPlanSGP      Provider = "xiaomi-token-plan-sgp"
	ProviderAntLing                 Provider = "ant-ling"
	ProviderNvidia                  Provider = "nvidia"
	ProviderBaseten                 Provider = "baseten"
	ProviderZAICodingCN             Provider = "zai-coding-cn"
)

// ThinkingLevel controls the reasoning depth.
type ThinkingLevel string

// ModelThinkingLevel extends ThinkingLevel with "off" for per-model thinking maps.
type ModelThinkingLevel string

const (
	ThinkingOff ModelThinkingLevel = "off"
)

const (
	ThinkingMinimal ThinkingLevel = "minimal"
	ThinkingLow     ThinkingLevel = "low"
	ThinkingMedium  ThinkingLevel = "medium"
	ThinkingHigh    ThinkingLevel = "high"
	ThinkingXHigh   ThinkingLevel = "xhigh"
	ThinkingMax     ThinkingLevel = "max"
)

// Role identifies the sender of a message.
type Role string

const (
	RoleSystem     Role = "system"
	RoleUser       Role = "user"
	RoleAssistant  Role = "assistant"
	RoleToolResult Role = "toolResult"
)

// StopReason indicates why the model stopped generating.
type StopReason string

const (
	StopReasonStop     StopReason = "stop"
	StopReasonLength   StopReason = "length"
	StopReasonToolUse  StopReason = "toolUse"
	StopReasonError    StopReason = "error"
	StopReasonAborted  StopReason = "aborted"
	StopReasonPending  StopReason = "pending"
	StopReasonDeferred StopReason = "deferred"
)

// CacheRetention controls prompt cache lifetime preference.
type CacheRetention string

const (
	CacheRetentionNone  CacheRetention = "none"
	CacheRetentionShort CacheRetention = "short"
	CacheRetentionLong  CacheRetention = "long"
)

// ToolChoice controls model tool-selection policy for providers that expose a
// native tool_choice request field.
type ToolChoice string

const (
	ToolChoiceAuto     ToolChoice = "auto"
	ToolChoiceRequired ToolChoice = "required"
	ToolChoiceNone     ToolChoice = "none"
)

// Transport selects the wire transport.
type Transport string

const (
	TransportSSE             Transport = "sse"
	TransportWebSocket       Transport = "websocket"
	TransportWebSocketCached Transport = "websocket-cached"
	TransportAuto            Transport = "auto"
)

// --- Content types ---

// TextContent represents text in a message.
type TextContent struct {
	Type          string `json:"type"` // always "text"
	Text          string `json:"text"`
	TextSignature string `json:"textSignature,omitempty"`
}

// ThinkingContent represents model reasoning.
type ThinkingContent struct {
	Type              string `json:"type"` // always "thinking"
	Thinking          string `json:"thinking"`
	ThinkingSignature string `json:"thinkingSignature,omitempty"`
	Redacted          bool   `json:"redacted,omitempty"`
}

// ImageContent represents an inline image.
type ImageContent struct {
	Type     string `json:"type"` // always "image"
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// ToolCall represents a function call request from the model.
type ToolCall struct {
	Type                    string `json:"type"` // always "toolCall"
	ID                      string `json:"id"`
	Name                    string `json:"name"`
	Arguments               any    `json:"arguments"`
	ArgumentsError          string `json:"argumentsError,omitempty"`
	ThoughtSignature        string `json:"thoughtSignature,omitempty"`
	ThoughtSignaturePresent bool   `json:"-"`
	Namespace               string `json:"namespace,omitempty"`
	NamespacePresent        bool   `json:"-"`
	streamingArguments      bool
}

// ContentBlock is any content element in a message.
// Use the Type field to discriminate.
type ContentBlock struct {
	// Discriminator: "text", "thinking", "image", "toolCall"
	Type string `json:"type"`

	// Text fields (type == "text")
	Text                 string `json:"text,omitempty"`
	TextSignature        string `json:"textSignature,omitempty"`
	TextSignaturePresent bool   `json:"-"`

	// Thinking fields (type == "thinking")
	Thinking                 string `json:"thinking,omitempty"`
	ThinkingSignature        string `json:"thinkingSignature,omitempty"`
	ThinkingSignaturePresent bool   `json:"-"`
	Redacted                 bool   `json:"redacted,omitempty"`
	RedactedPresent          bool   `json:"-"`

	// Image fields (type == "image")
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`

	// ToolCall fields (type == "toolCall")
	ID                      string                 `json:"id,omitempty"`
	Name                    string                 `json:"name,omitempty"`
	Arguments               map[string]interface{} `json:"arguments,omitempty"`
	ArgumentsError          string                 `json:"argumentsError,omitempty"`
	ThoughtSignature        string                 `json:"thoughtSignature,omitempty"`
	ThoughtSignaturePresent bool                   `json:"-"`
	Namespace               string                 `json:"namespace,omitempty"`
	NamespacePresent        bool                   `json:"-"`
	streamingArguments      bool
	toolArgumentDiagnostic  bool
	toolArgumentTranscript  bool
}

// --- Usage ---

// CostBreakdown holds per-category costs in USD.
type CostBreakdown struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Total      float64 `json:"total"`
	// TotalFromProvider is true for a provider-billed total. False or omission
	// means a catalogue estimate; components remain estimates in either case.
	TotalFromProvider *bool `json:"totalFromProvider,omitempty"`
}

// Usage tracks token counts and costs for a single request.
type Usage struct {
	Input        int           `json:"input"`
	Output       int           `json:"output"`
	CacheRead    int           `json:"cacheRead"`
	CacheWrite   int           `json:"cacheWrite"`
	CacheWrite1h int           `json:"cacheWrite1h,omitempty"`
	Reasoning    int           `json:"reasoning,omitempty"`
	ImageOutput  int           `json:"imageOutput,omitempty"`
	TotalTokens  int           `json:"totalTokens"`
	Cost         CostBreakdown `json:"cost"`
	// Presence flags retain explicitly reported zero optional counters. Nonzero
	// values are always emitted; callers can keep using the integer fields.
	CacheWrite1hSet   bool `json:"-"`
	ReasoningSet      bool `json:"-"`
	ImageOutputSet    bool `json:"-"`
	jsonUnknownFields bool
}

// --- Diagnostics ---

// DiagnosticError captures an error that occurred while producing an assistant
// message without necessarily making the overall request fail.
type DiagnosticError struct {
	Name    string `json:"name,omitempty"`
	Message string `json:"message"`
	Stack   string `json:"stack,omitempty"`
	Code    any    `json:"code,omitempty"`
}

// AssistantMessageDiagnostic records provider/runtime diagnostics attached to
// assistant messages. This mirrors pi-ai's diagnostic side channel for cases
// such as transport fallback.
type AssistantMessageDiagnostic struct {
	Type      string          `json:"type"`
	Timestamp int64           `json:"timestamp"`
	Error     DiagnosticError `json:"error,omitzero"`
	Details   map[string]any  `json:"details,omitempty"`
}

// --- Messages ---

// DeferredHandle identifies a provider-side background/deferred response that
// can be fetched or cancelled later.
type DeferredHandle struct {
	Provider    string `json:"provider"`
	ModelID     string `json:"modelId"`
	Api         string `json:"api"`
	ID          string `json:"id"`
	ExpiresAt   int64  `json:"expiresAt,omitempty"`
	PollAfterMs int    `json:"pollAfterMs,omitempty"`
	Data        any    `json:"data,omitempty"`
}

// DeferredOptions requests a background/deferred response. Window is provider-specific
// and may be "15m", "1h", or "24h" for providers that expose a choice.
type DeferredOptions struct {
	Window      string `json:"window,omitempty"`
	PollAfterMs int    `json:"pollAfterMs,omitempty"`
}

// --- Messages ---

// Message is a single conversation turn.
type Message struct {
	Role      Role           `json:"role"`
	Content   []ContentBlock `json:"content"`
	Timestamp int64          `json:"timestamp"`
	// DurationMs is observed monotonic request/tool execution time. Nil means
	// unobserved (including subsequently fetched deferred completions).
	DurationMs *int64 `json:"durationMs,omitempty"`

	// Assistant-only fields
	Api                   Api                          `json:"api,omitempty"`
	Provider              Provider                     `json:"provider,omitempty"`
	Model                 string                       `json:"model,omitempty"`
	ResponseID            string                       `json:"responseId,omitempty"`
	ResponseModel         string                       `json:"responseModel,omitempty"`
	ProviderThinkingLevel string                       `json:"providerThinkingLevel,omitempty"`
	ThinkingLevel         ModelThinkingLevel           `json:"thinkingLevel,omitempty"`
	Diagnostics           []AssistantMessageDiagnostic `json:"diagnostics,omitempty"`
	Usage                 *Usage                       `json:"usage,omitempty"`
	StopReason            StopReason                   `json:"stopReason,omitempty"`
	Deferred              *DeferredHandle              `json:"deferred,omitempty"`
	RawStopReason         string                       `json:"rawStopReason,omitempty"`
	ErrorMessage          string                       `json:"errorMessage,omitempty"`
	// ErrorMessagePresent distinguishes an explicit empty optional string.
	// Nonempty ErrorMessage values are always present, without this flag.
	ErrorMessagePresent bool  `json:"-"`
	EndTurn             *bool `json:"endTurn,omitempty"`

	// System-only fields for transcript updates.
	Sections map[string]*string `json:"sections,omitempty"`
	// SectionOrder retains JSON property order across transcript projections.
	// It is representation metadata, never a separate wire property.
	SectionOrder []string        `json:"-"`
	ToolsAdded   []Tool          `json:"toolsAdded,omitempty"`
	ToolsRemoved []ToolReference `json:"toolsRemoved,omitempty"`

	// ToolResult-only fields
	ToolCallID     string           `json:"toolCallId,omitempty"`
	ToolName       string           `json:"toolName,omitempty"`
	AddedToolNames []string         `json:"addedToolNames,omitempty"`
	IsError        bool             `json:"isError,omitempty"`
	Details        any              `json:"details,omitempty"`
	NestedCalls    *NestedToolCalls `json:"nestedCalls,omitempty"`
}

// NestedToolCallRecord records bounded metadata for a tool call made inside a tool.
type NestedToolCallRecord struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Arguments      map[string]any `json:"arguments,omitempty"`
	ArgumentsBytes int            `json:"argumentsBytes,omitempty"`
	Status         string         `json:"status"`
	DurationMs     int            `json:"durationMs,omitempty"`
	Error          string         `json:"error,omitempty"`
}

type NestedToolCalls struct {
	Calls    []NestedToolCallRecord `json:"calls"`
	Complete bool                   `json:"complete"`
}

// UserMessage creates a simple text user message.
func UserMessage(text string) Message {
	return Message{
		Role:    RoleUser,
		Content: []ContentBlock{{Type: "text", Text: text}},
	}
}

// --- Tool definition ---

// Tool defines a function the model can call.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"` // JSON Schema
	// ConstrainedSampling requests provider-supported constrained sampling for tool inputs.
	// Type may be "json_schema" or "grammar". Strict is used by json_schema
	// constraints ("prefer" or "require"); Variants carries provider grammar
	// definitions such as "openai_lark" or "openai_regex". The explicit JSON
	// false form uses ToolConstrainedSamplingDisabled.
	ConstrainedSampling *ToolConstrainedSampling `json:"constrainedSampling,omitempty"`
}

type ToolConstrainedSampling struct {
	Type     string            `json:"type"`
	Strict   string            `json:"strict,omitempty"`
	Variants map[string]string `json:"variants,omitempty"`
}

// ToolReference identifies a transcript-level tool removal.
type ToolReference struct {
	Name string `json:"name"`
}

// --- Context ---

// Context holds the conversation state passed to stream/complete.
type Context struct {
	SystemPrompt string    `json:"systemPrompt,omitempty"`
	Messages     []Message `json:"messages"`
	Tools        []Tool    `json:"tools,omitempty"`
}

// --- Model ---

// ModelCost holds per-million-token costs and optional per-image prices.
type ModelCost struct {
	Input       float64            `json:"input"`
	Output      float64            `json:"output"`
	ImageOutput *float64           `json:"imageOutput,omitempty"`
	CacheRead   float64            `json:"cacheRead"`
	CacheWrite  float64            `json:"cacheWrite"`
	Tiers       []ModelCostTier    `json:"tiers,omitempty"`
	PerImage    *ModelPerImageCost `json:"perImage,omitempty"`
}

// ModelPerImageCost describes the per-image price and optional size overrides.
type ModelPerImageCost struct {
	Default float64            `json:"default"`
	BySize  map[string]float64 `json:"bySize,omitempty"`
}

// ModelCostTier overrides model costs when request input usage exceeds a threshold.
type ModelCostTier struct {
	InputTokensAbove int     `json:"inputTokensAbove"`
	Input            float64 `json:"input"`
	Output           float64 `json:"output"`
	CacheRead        float64 `json:"cacheRead"`
	CacheWrite       float64 `json:"cacheWrite"`
}

type ModelImageResizeOptions struct {
	// Native presence flags preserve explicit zero through bounded model DTOs.
	// JSON decoding also infers them from non-null upstream fields.
	MaxWidthSet  bool `json:"maxWidthSet,omitempty"`
	MaxHeightSet bool `json:"maxHeightSet,omitempty"`
	MaxBytesSet  bool `json:"maxBytesSet,omitempty"`
	MaxWidth     int  `json:"maxWidth,omitempty"`
	MaxHeight    int  `json:"maxHeight,omitempty"`
	MaxBytes     int  `json:"maxBytes,omitempty"`
	JPEGQuality  int  `json:"jpegQuality,omitempty"`
}

type ModelImageInputLimits struct {
	Resize        *ModelImageResizeOptions `json:"resize,omitempty"`
	MaxPerMessage int                      `json:"maxPerMessage,omitempty"`
	MaxPerRequest int                      `json:"maxPerRequest,omitempty"`
}

type ModelInputLimits struct {
	MaxRequestBytes int                    `json:"maxRequestBytes,omitempty"`
	Images          *ModelImageInputLimits `json:"images,omitempty"`
}

type ModelPromptCache struct {
	Short int `json:"short,omitempty"`
	Long  int `json:"long,omitempty"`
}

type ModelProviderInfo struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Credential string `json:"credential,omitempty"`
	Source     string `json:"source,omitempty"`
}

// Model identifies a specific LLM endpoint.
type Model struct {
	ID               string                         `json:"id"`
	Type             string                         `json:"type,omitempty"`
	Name             string                         `json:"name"`
	Api              Api                            `json:"api"`
	Provider         Provider                       `json:"provider"`
	BaseURL          string                         `json:"baseUrl"`
	Reasoning        bool                           `json:"reasoning"`
	ThinkingLevelMap map[ModelThinkingLevel]*string `json:"thinkingLevelMap,omitempty"`
	Input            []string                       `json:"input"` // "text", "image"
	InputLimits      *ModelInputLimits              `json:"inputLimits,omitempty"`
	PromptCache      *ModelPromptCache              `json:"promptCache,omitempty"`
	Enabled          *bool                          `json:"enabled,omitempty"`
	Free             *bool                          `json:"free,omitempty"`
	Lab              string                         `json:"lab,omitempty"`
	Providers        []ModelProviderInfo            `json:"providers,omitempty"`
	Cost             ModelCost                      `json:"cost"`
	ContextWindow    int                            `json:"contextWindow"`
	MaxTokens        int                            `json:"maxTokens"`
	// Rank and Label are optional model-picker metadata. Rank zero is valid.
	Rank  *float64 `json:"rank,omitempty"`
	Label string   `json:"label,omitempty"`
	// SamplingParams carries model-default OpenAI-compatible sampling parameters.
	// Request-level StreamOptions.SamplingParams override these per key.
	SamplingParams map[string]any `json:"samplingParams,omitempty"`
	// SamplingParamsByThinkingLevel applies defaults after thinking-level
	// clamping; explicit request parameters override these per key.
	SamplingParamsByThinkingLevel map[ModelThinkingLevel]map[string]any `json:"samplingParamsByThinkingLevel,omitempty"`

	// Optional overrides
	Headers           map[string]string           `json:"headers,omitempty"`
	APIKey            string                      `json:"-"` // never serialized
	CompletionsCompat *OpenAICompletionsCompat    `json:"completionsCompat,omitempty"`
	ResponsesCompat   *OpenAIResponsesCompat      `json:"responsesCompat,omitempty"`
	AnthropicCompat   *AnthropicMessagesCompat    `json:"anthropicCompat,omitempty"`
	MistralCompat     *MistralConversationsCompat `json:"mistralCompat,omitempty"`
	BedrockCompat     *BedrockCompat              `json:"bedrockCompat,omitempty"`
	GoogleCompat      *GoogleCompat               `json:"googleCompat,omitempty"`
}

type ImageApi string

type ImageProvider string

type ImageModel struct {
	ID            string              `json:"id"`
	Type          string              `json:"type,omitempty"`
	Name          string              `json:"name"`
	Api           ImageApi            `json:"api"`
	Provider      ImageProvider       `json:"provider"`
	BaseURL       string              `json:"baseUrl,omitempty"`
	Headers       map[string]string   `json:"headers,omitempty"`
	Input         []string            `json:"input,omitempty"`
	Output        []string            `json:"output,omitempty"`
	InputLimits   *ModelInputLimits   `json:"inputLimits,omitempty"`
	Enabled       *bool               `json:"enabled,omitempty"`
	Lab           string              `json:"lab,omitempty"`
	Providers     []ModelProviderInfo `json:"providers,omitempty"`
	Cost          ModelCost           `json:"cost"`
	ContextWindow int                 `json:"contextWindow,omitempty"`
	MaxTokens     int                 `json:"maxTokens,omitempty"`
}

// --- Stream options ---

// ThinkingBudgets maps thinking levels to token budgets.
type ThinkingBudgets struct {
	Minimal *int `json:"minimal,omitempty"`
	Low     *int `json:"low,omitempty"`
	Medium  *int `json:"medium,omitempty"`
	High    *int `json:"high,omitempty"`
}

// StreamOptions controls a single stream/complete request.
type ProviderEnv map[string]string

// TelemetrySpan adapts an opt-in tracing/metrics backend. Callbacks are optional;
// nil callbacks are no-ops. Value carries a process-local backend context for
// provider hooks. Spans and callbacks are never persisted in request JSON.
type TelemetrySpan struct {
	// Context is the backend's optional, data-only propagation carrier. Populate
	// it when creating the span and keep it immutable afterwards. Durable
	// submissions snapshot it; Value and callbacks always remain process-local.
	// A nil map means absent, while a non-nil empty map is an empty carrier.
	Context TelemetryCarrier `json:"-"`
	// ExtractContext restores a context-only parent/link from an owned carrier.
	// Nil requests the backend root. It must not start or end a span. Durable
	// invokes it outside Session/Harness locks; nil results use the host root.
	ExtractContext func(TelemetryCarrier) *TelemetrySpan                       `json:"-"`
	Value          any                                                         `json:"-"`
	StartSpan      func(name string, attributes map[string]any) *TelemetrySpan `json:"-"`
	// StartRootSpan starts an independent trace linked to the supplied callers.
	// Backends without link support may omit it; callers fall back to StartSpan.
	// Links are process-local span handles, never serialized request content.
	StartRootSpan func(name string, attributes map[string]any, links []*TelemetrySpan) *TelemetrySpan `json:"-"`
	SetAttributes func(attributes map[string]any)                                                     `json:"-"`
	AddEvent      func(name string, attributes map[string]any)                                        `json:"-"`
	// AddLink connects another process-local trace, such as a batched input.
	AddLink   func(link *TelemetrySpan)               `json:"-"`
	SetStatus func(status, errorName, message string) `json:"-"`
	End       func()                                  `json:"-"`
	Metrics   *TelemetryMetrics                       `json:"-"`
}

// TelemetryMetrics receives low-cardinality pi.ai and pi.durable measurements.
// Histogram units are milliseconds; counters report tokens, USD and event counts.
// pi.durable.tasks.active uses signed up/down deltas for live host invocations.
// Content is never recorded.
type TelemetryMetrics struct {
	Histogram func(name string, value float64, attributes map[string]any, span *TelemetrySpan)
	Counter   func(name string, value float64, attributes map[string]any)
}

type StreamOptions struct {
	// HTTPTransport overrides the per-request transport on supported HTTP
	// streaming adapters. It does not replace ambient defaults or change WebSocket dialing.
	HTTPTransport http.RoundTripper `json:"-"`
	Identity      *ClientIdentity   `json:"identity,omitempty"`
	Temperature   *float64          `json:"temperature,omitempty"`
	// SamplingParams is an OpenAI-compatible escape hatch for advanced sampling
	// controls (for example top_p, top_k, min_p, repetition_penalty). Providers
	// that do not support arbitrary request-body parameters ignore it.
	SamplingParams      map[string]any    `json:"samplingParams,omitempty"`
	MaxTokens           *int              `json:"maxTokens,omitempty"`
	APIKey              string            `json:"-"`
	Transport           Transport         `json:"transport,omitempty"`
	CacheRetention      CacheRetention    `json:"cacheRetention,omitempty"`
	SessionID           string            `json:"sessionId,omitempty"`
	DisableContinuation bool              `json:"disableContinuation,omitempty"`
	Headers             map[string]string `json:"headers,omitempty"`
	// SuppressHeaders mirrors upstream ProviderHeaders null values: each name
	// removes a provider/model/default header after normal header merging.
	SuppressHeaders []string       `json:"suppressHeaders,omitempty"`
	MaxRetryDelayMs *int           `json:"maxRetryDelayMs,omitempty"`
	RetryConfig     *RetryConfig   `json:"-"`
	Metadata        map[string]any `json:"metadata,omitempty"`
	Telemetry       *TelemetrySpan `json:"-"`
	Env             ProviderEnv    `json:"env,omitempty"`

	// Provider-specific options that mirror upstream option names where Go has
	// equivalent transport/payload support.
	Region          string            `json:"region,omitempty"`
	Profile         string            `json:"profile,omitempty"`
	BearerToken     string            `json:"bearerToken,omitempty"`
	RequestMetadata map[string]string `json:"requestMetadata,omitempty"`
	Project         string            `json:"project,omitempty"`
	Location        string            `json:"location,omitempty"`
	// ClaudeCodeToolNames disables Anthropic OAuth tool-name mapping when false.
	// Nil preserves the provider default. Non-OAuth naming is unaffected.
	ClaudeCodeToolNames *bool `json:"claudeCodeToolNames,omitempty"`

	// GoogleThinkingLevel sets the raw Google Interactions thinking level.
	GoogleThinkingLevel string           `json:"thinkingLevel,omitempty"`
	TextVerbosity       string           `json:"textVerbosity,omitempty"`
	Deferred            *DeferredOptions `json:"deferred,omitempty"`
	// WaitMs controls fetch-deferred polling wait. Zero checks once.
	WaitMs *int `json:"wait,omitempty"`

	// Azure OpenAI Responses provider-specific options.
	AzureAPIVersion     string `json:"azureApiVersion,omitempty"`
	AzureResourceName   string `json:"azureResourceName,omitempty"`
	AzureBaseURL        string `json:"azureBaseUrl,omitempty"`
	AzureDeploymentName string `json:"azureDeploymentName,omitempty"`

	// SDK-level timeout and retry (for providers that use SDK clients).
	// These are passed through to the underlying SDK client when applicable.
	TimeoutMs                 *int `json:"timeoutMs,omitempty"`
	WebSocketConnectTimeoutMs *int `json:"websocketConnectTimeoutMs,omitempty"`
	MaxRetries                *int `json:"maxRetries,omitempty"`

	// Simple mode
	Reasoning        *ThinkingLevel   `json:"reasoning,omitempty"`
	ThinkingBudgets  *ThinkingBudgets `json:"thinkingBudgets,omitempty"`
	ReasoningSummary string           `json:"reasoningSummary,omitempty"`
	ServiceTier      string           `json:"serviceTier,omitempty"`
	ToolChoice       ToolChoice       `json:"toolChoice,omitempty"`

	// OnProviderStreamEvent observes raw provider events before normalization.
	// Returning an error terminates the stream with that error.
	OnProviderStreamEvent func(event interface{}, model *Model) error `json:"-"`

	// Hooks for request/response interception

	// OnPayload is called with the serialized request body before sending.
	// Return a modified payload to replace it, or nil to keep the original.
	OnPayload func(payload interface{}, model *Model) (interface{}, error) `json:"-"`
	// OnPayloadWithTelemetry is the telemetry-aware form of OnPayload.
	OnPayloadWithTelemetry func(payload interface{}, model *Model, telemetry *TelemetrySpan) (interface{}, error) `json:"-"`

	// OnResponse is called after receiving the HTTP response headers.
	OnResponse func(status int, headers map[string]string, model *Model) `json:"-"`
	// OnResponseWithTelemetry is the telemetry-aware form of OnResponse.
	OnResponseWithTelemetry func(status int, headers map[string]string, model *Model, telemetry *TelemetrySpan) `json:"-"`
}
