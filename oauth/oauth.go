// Package oauth provides OAuth credential management for AI providers.
//
// Handles login flows, token refresh, and credential storage for
// OAuth-based providers: GitHub Copilot, Google Gemini CLI,
// Antigravity, Anthropic, and OpenAI Codex.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"sync"
	"time"

	goai "github.com/rcarmo/go-ai"
)

// Credentials holds OAuth token data.
type Credentials struct {
	Refresh string `json:"refresh"`
	Access  string `json:"access"`
	Expires int64  `json:"expires"` // Unix millis

	// Provider-specific extra fields
	Extra map[string]interface{} `json:"extra,omitempty"`
}

// AuthInfo is passed to the user during login (URL to visit).
type AuthInfo struct {
	URL              string
	Instructions     string
	UserCode         string
	IntervalSeconds  int
	ExpiresInSeconds int
}

// LoginInfo carries disclosure text and links from the OAuth provider.
type LoginInfo struct {
	Message string
	Links   []LoginLink
}

type LoginLink struct {
	Label string
	URL   string
}

// Prompt asks the user for input during login.
type Prompt struct {
	Message     string
	Placeholder string
	AllowEmpty  bool
}

type SelectOption struct {
	Value string
	Label string
}

type SelectPrompt struct {
	Message string
	Options []SelectOption
	Default string
}

// LoginCallbacks are implemented by the host to handle OAuth UI.
type LoginCallbacks struct {
	// AgentName replaces the provider's default agent hint during login.
	// Pointer distinguishes omission from an explicit empty name.
	AgentName *string
	OnAuth    func(info AuthInfo)
	OnPrompt  func(prompt Prompt) (string, error)
	// OnPromptContext lets the browser callback and manual prompt compete. The host must
	// return after cancellation; login cancels and joins it before returning.
	// Legacy OnPrompt remains synchronous and cannot be forcibly cancelled.
	OnPromptContext func(context.Context, Prompt) (string, error)
	OnSelect        func(prompt SelectPrompt) (string, error)
	OnProgress      func(message string)
	OnInfo          func(info LoginInfo)
}

// ProviderInterface defines an OAuth provider's login/refresh contract.
type ProviderInterface interface {
	ID() string
	Name() string
	Login(callbacks LoginCallbacks) (*Credentials, error)
	RefreshToken(creds *Credentials) (*Credentials, error)
	GetAPIKey(creds *Credentials) string
	ModifyModels(models []*goai.Model, creds *Credentials) []*goai.Model
}

// ContextRefreshProvider is implemented by providers that can refresh OAuth
// tokens with caller-owned cancellation/deadline propagation.
type ContextRefreshProvider interface {
	RefreshTokenContext(ctx context.Context, creds *Credentials) (*Credentials, error)
}

// ContextLoginProvider is implemented by providers that need caller-owned
// cancellation while acquiring and polling an interactive credential.
type ContextLoginProvider interface {
	LoginContext(context.Context, LoginCallbacks) (*Credentials, error)
}

// --- Registry ---

var (
	registryMu sync.RWMutex
	providers  = map[string]ProviderInterface{}
)

// RegisterProvider registers an OAuth provider.
func RegisterProvider(p ProviderInterface) {
	registryMu.Lock()
	defer registryMu.Unlock()
	providers[p.ID()] = p
}

// GetProvider returns a registered OAuth provider by ID.
func GetProvider(id string) ProviderInterface {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return providers[id]
}

// ListProviders returns all registered OAuth providers.
func ListProviders() []ProviderInterface {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]ProviderInterface, 0, len(providers))
	for _, p := range providers {
		out = append(out, p)
	}
	return out
}

const defaultOAuthMinimumValidity = 5 * time.Minute

// GetAPIKey returns the API key for a provider, refreshing if needed.
// Returns the (possibly updated) credentials and the API key.
func GetAPIKey(id string, creds *Credentials) (*Credentials, string, error) {
	return GetAPIKeyWithContext(context.Background(), id, creds)
}

func GetAPIKeyWithContext(ctx context.Context, id string, creds *Credentials) (*Credentials, string, error) {
	return GetAPIKeyWithMinValidityContext(ctx, id, creds, defaultOAuthMinimumValidity)
}

func GetAPIKeyWithMinValidity(id string, creds *Credentials, minValidity time.Duration) (*Credentials, string, error) {
	return GetAPIKeyWithMinValidityContext(context.Background(), id, creds, minValidity)
}

func GetAPIKeyWithMinValidityContext(ctx context.Context, id string, creds *Credentials, minValidity time.Duration) (*Credentials, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return creds, "", goai.NewModelsError(goai.ModelsErrorOAuth, fmt.Sprintf("OAuth refresh cancelled for %s", id), err)
	}
	if minValidity < defaultOAuthMinimumValidity {
		minValidity = defaultOAuthMinimumValidity
	}
	p := GetProvider(id)
	if p == nil {
		return nil, "", goai.NewModelsError(goai.ModelsErrorAuth, fmt.Sprintf("OAuth provider %q not registered", id), nil)
	}
	if creds == nil {
		return nil, "", goai.NewModelsError(goai.ModelsErrorAuth, fmt.Sprintf("no credentials for OAuth provider %q", id), nil)
	}

	// Most providers store a skewed expiry. Ultra persists the real expiry and
	// refreshes five minutes early, without increasing the caller's minimum.
	refreshWindow := minValidity
	if id == string(goai.ProviderGoogleAIUltra) {
		refreshWindow = max(refreshWindow, ultraMinimumValidity)
	}
	expiresSoon := creds.Expires > 0 && time.Now().Add(refreshWindow).UnixMilli() >= creds.Expires
	if expiresSoon || (creds.Access == "" && creds.Refresh != "") {
		refreshed, err := refreshTokenWithContext(ctx, p, creds)
		if err != nil {
			return creds, "", goai.NewModelsError(goai.ModelsErrorOAuth, fmt.Sprintf("OAuth refresh failed for %s", id), err)
		}
		if refreshed != nil {
			creds = refreshed
		}
	}
	key := p.GetAPIKey(creds)
	if key == "" {
		return creds, "", goai.NewModelsError(goai.ModelsErrorAuth, fmt.Sprintf("OAuth auth derivation failed for %s", id), fmt.Errorf("provider returned empty API key"))
	}
	if minValidity > defaultOAuthMinimumValidity && creds.Expires > 0 && time.Now().Add(minValidity).UnixMilli() >= creds.Expires {
		return creds, "", goai.NewModelsError(goai.ModelsErrorOAuth, fmt.Sprintf("OAuth refresh returned a token that expires too soon for %s", id), nil)
	}
	return creds, key, nil
}

func refreshTokenWithContext(ctx context.Context, p ProviderInterface, creds *Credentials) (*Credentials, error) {
	if cp, ok := p.(ContextRefreshProvider); ok {
		return cp.RefreshTokenContext(ctx, creds)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return p.RefreshToken(creds)
}

// --- PKCE ---

// GeneratePKCE creates a PKCE code verifier and challenge pair.
func GeneratePKCE() (verifier, challenge string, err error) {
	// Generate 32 random bytes for verifier
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", fmt.Errorf("PKCE: %w", err)
	}
	verifier = base64URLEncode(b)

	// Compute SHA-256 challenge
	hash := sha256.Sum256([]byte(verifier))
	challenge = base64URLEncode(hash[:])

	return verifier, challenge, nil
}

func base64URLEncode(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}
