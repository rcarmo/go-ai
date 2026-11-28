// Utility functions — hashing, sanitization, and provider-specific helpers.
package goai

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"unicode/utf8"
)

// --- Hashing ---

// ShortHash returns a short deterministic hash of a string.
// Used for normalizing long IDs (e.g., OpenAI Responses tool call IDs).
func ShortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

// --- Unicode sanitization ---

// SanitizeSurrogates removes unpaired Unicode surrogate characters from a string.
// Valid emoji and other properly paired surrogates are preserved.
func SanitizeSurrogates(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for index, r := range text {
		// Range reports RuneError for both malformed bytes and literal U+FFFD.
		// Only malformed bytes (including WTF-8 unpaired surrogates) are removed.
		if r == utf8.RuneError {
			if _, size := utf8.DecodeRuneInString(text[index:]); size == 1 {
				continue
			}
		}
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// --- GitHub Copilot headers ---

// InferCopilotInitiator determines the X-Initiator header value based on the
// last message role: "agent" for non-user-initiated follow-ups, otherwise "user".
func InferCopilotInitiator(messages []Message) string {
	if len(messages) == 0 {
		return "user"
	}
	last := messages[len(messages)-1]
	if last.Role != RoleUser {
		return "agent"
	}
	return "user"
}

// HasCopilotVisionInput reports whether any user or toolResult message contains
// image content (Copilot requires the Copilot-Vision-Request header for images).
func HasCopilotVisionInput(messages []Message) bool {
	for _, msg := range messages {
		if msg.Role == RoleUser || msg.Role == RoleToolResult {
			for _, c := range msg.Content {
				if c.Type == "image" {
					return true
				}
			}
		}
	}
	return false
}

// BuildCopilotDynamicHeaders builds the per-request GitHub Copilot headers
// (X-Initiator, Openai-Intent, and optionally Copilot-Vision-Request).
func BuildCopilotDynamicHeaders(messages []Message) map[string]string {
	headers := map[string]string{
		"X-Initiator":   InferCopilotInitiator(messages),
		"Openai-Intent": "conversation-edits",
	}
	if HasCopilotVisionInput(messages) {
		headers["Copilot-Vision-Request"] = "true"
	}
	return headers
}

// CopilotHeaders returns the standard headers required for GitHub Copilot API calls.
func CopilotHeaders() map[string]string {
	return map[string]string{
		"User-Agent":             "GitHubCopilotChat/0.35.0",
		"Editor-Version":         "vscode/1.107.0",
		"Editor-Plugin-Version":  "copilot-chat/0.35.0",
		"Copilot-Integration-Id": "vscode-chat",
	}
}

// CopilotHeadersWithIntent returns Copilot headers plus an intent header.
func CopilotHeadersWithIntent(intent string) map[string]string {
	h := CopilotHeaders()
	if intent != "" {
		h["openai-intent"] = intent
	}
	return h
}

// HasNonEmptyHeader reports whether headers include name (case-insensitive)
// with a non-empty value.
func HasNonEmptyHeader(headers map[string]string, name string) bool {
	expected := strings.ToLower(name)
	for k, v := range headers {
		if strings.ToLower(k) == expected && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// HasOpenAIAuthHeader reports whether caller/model headers already provide
// OpenAI-compatible authorization.
func HasOpenAIAuthHeader(headers ...map[string]string) bool {
	for _, h := range headers {
		if HasNonEmptyHeader(h, "authorization") || HasNonEmptyHeader(h, "cf-aig-authorization") {
			return true
		}
	}
	return false
}

// MergeProviderHeaders returns the effective provider header map after model
// defaults, caller overrides, and null-equivalent suppressions. Matching is
// case-insensitive for suppressions, mirroring HTTP header semantics.
func MergeProviderHeaders(modelHeaders, optionHeaders map[string]string, suppress []string) map[string]string {
	out := map[string]string{}
	for k, v := range modelHeaders {
		out[k] = v
	}
	for k, v := range optionHeaders {
		for existing := range out {
			if strings.EqualFold(existing, k) && existing != k {
				delete(out, existing)
			}
		}
		out[k] = v
	}
	for _, name := range suppress {
		if strings.TrimSpace(name) == "" {
			continue
		}
		for k := range out {
			if strings.EqualFold(k, name) {
				delete(out, k)
			}
		}
	}
	return out
}

// HasAnthropicAuthHeader reports whether caller/model headers already provide
// Anthropic-compatible authorization.
func HasAnthropicAuthHeader(headers ...map[string]string) bool {
	for _, h := range headers {
		if HasNonEmptyHeader(h, "authorization") || HasNonEmptyHeader(h, "x-api-key") || HasNonEmptyHeader(h, "cf-aig-authorization") {
			return true
		}
	}
	return false
}

// PiUserAgent returns the default pi runtime user-agent used by providers
// that do not need an upstream product-specific user-agent.
func PiUserAgent() string { return FormatUserAgent(nil) }

// PiUserAgentHeader returns a ProviderHeaders-style default User-Agent map.
func PiUserAgentHeader() map[string]string { return map[string]string{"User-Agent": PiUserAgent()} }

// WithOpenCodeSessionHeader returns headers with the v0.87 OpenCode session
// header added when a session id is available and no caller/model header already
// sets it (case-insensitively).
func SessionIDFromOptions(opts *StreamOptions) string {
	if opts == nil {
		return ""
	}
	return opts.SessionID
}

func WithOpenCodeSessionHeader(provider Provider, sessionID string, headers map[string]string, baseURLs ...string) map[string]string {
	baseURL := ""
	if len(baseURLs) > 0 {
		baseURL = baseURLs[0]
	}
	callerSet := false
	for name := range headers {
		if strings.EqualFold(name, "x-opencode-session") {
			callerSet = true
			break
		}
	}
	if !identityIsOpenCode(ClientIdentityTarget{Provider: string(provider), BaseURL: baseURL}) || strings.TrimSpace(sessionID) == "" || callerSet {
		return headers
	}
	out := map[string]string{}
	for k, v := range headers {
		out[k] = v
	}
	out["x-opencode-session"] = sessionID
	return out
}

// ApplyHeaders applies header values to h.
func ApplyHeaders(h http.Header, headers map[string]string) {
	for k, v := range headers {
		h.Set(k, v)
	}
}

// ApplyDefaultHeaders applies header values only when that header key is absent.
// Unlike Header.Get, this treats an explicitly present empty value as present,
// preserving caller overrides that intentionally blank a provider default.
func ApplyDefaultHeaders(h http.Header, headers map[string]string) {
	for k, v := range headers {
		canonical := http.CanonicalHeaderKey(k)
		if _, ok := h[canonical]; !ok {
			h.Set(k, v)
		}
	}
}

// SuppressHeaders deletes headers after normal provider/model/caller merging.
// It is the Go equivalent of upstream ProviderHeaders entries set to null.
func SuppressHeaders(h http.Header, names []string) {
	for _, name := range names {
		if strings.TrimSpace(name) != "" {
			h.Del(name)
		}
	}
}

// --- Cloudflare Workers AI ---

// ResolveCloudflareBaseURL substitutes {VAR} placeholders in a Cloudflare
// base URL from environment variables (e.g., {CLOUDFLARE_ACCOUNT_ID}).
func ResolveCloudflareBaseURL(model *Model, env ...ProviderEnv) string {
	url := model.BaseURL
	if !strings.Contains(url, "{") {
		return url
	}
	result := url
	searchFrom := 0
	for searchFrom < len(result) {
		relStart := strings.Index(result[searchFrom:], "{")
		if relStart < 0 {
			break
		}
		start := searchFrom + relStart
		relEnd := strings.Index(result[start:], "}")
		if relEnd < 0 {
			break
		}
		end := start + relEnd
		name := result[start+1 : end]
		var providerEnv ProviderEnv
		if len(env) > 0 {
			providerEnv = env[0]
		}
		value := GetProviderEnvValue(name, providerEnv)
		if value == "" {
			logWarn("cloudflare base URL placeholder not set", "var", name, "provider", model.Provider)
			value = "{" + name + "}"
		}
		result = result[:start] + value + result[end+1:]
		searchFrom = start + len(value)
	}
	return result
}

// IsCloudflareProvider returns true if the provider is Cloudflare Workers AI.
func IsCloudflareProvider(provider Provider) bool {
	return provider == ProviderCloudflareWorkersAI || provider == ProviderCloudflareAIGateway
}
