package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	goai "github.com/rcarmo/go-ai"
)

const (
	DefaultRadiusGateway        = "https://radius.pi.dev"
	radiusExpirySkew            = time.Minute
	radiusDeviceGrant           = "urn:ietf:params:oauth:grant-type:device_code"
	radiusBrowserLoginMethod    = "browser"
	radiusDeviceCodeLoginMethod = "device-code"
	radiusBrowserCallbackHost   = "127.0.0.1"
	radiusBrowserCallbackPort   = 1456
	radiusBrowserCallbackPath   = "/oauth/callback"
)

// RadiusProvider implements OAuth for Radius pi-messages gateways.
type RadiusProvider struct {
	id       string
	name     string
	gateway  string
	client   *http.Client
	listen   func(string, string) (net.Listener, error)
	pollWait func(context.Context, time.Duration) error
	mu       sync.RWMutex
	creds    *Credentials
}

// RadiusProviderOptions configures a Radius OAuth provider.
type RadiusProviderOptions struct {
	ID      string
	Name    string
	Gateway string
	Client  *http.Client
}

// RadiusGatewayModel is the model shape served by Radius /v1/config.
type RadiusGatewayModel struct {
	ID               string                              `json:"id"`
	Name             string                              `json:"name"`
	Reasoning        bool                                `json:"reasoning"`
	ThinkingLevelMap map[goai.ModelThinkingLevel]*string `json:"thinkingLevelMap,omitempty"`
	Input            []string                            `json:"input"`
	Cost             goai.ModelCost                      `json:"cost"`
	ContextWindow    int                                 `json:"contextWindow"`
	MaxTokens        int                                 `json:"maxTokens"`
}

// RadiusGatewayConfig is cached on credentials after login/refresh.
type RadiusGatewayConfig struct {
	BaseURL  string                  `json:"baseUrl"`
	Models   []RadiusGatewayModel    `json:"models"`
	Images   []RadiusGatewayImage    `json:"images,omitempty"`
	Decision []RadiusGatewayDecision `json:"decision,omitempty"`
}

type radiusOAuthConfig struct {
	Issuer                            string `json:"issuer"`
	AuthorizationEndpoint             string `json:"authorizationEndpoint"`
	TokenEndpoint                     string `json:"tokenEndpoint"`
	DeviceAuthorizationEndpoint       string `json:"deviceAuthorizationEndpoint"`
	DeviceAuthorizationEventsEndpoint string `json:"deviceAuthorizationEventsEndpoint"`
	VerificationEndpoint              string `json:"verificationEndpoint"`
	ClientID                          string `json:"clientId"`
	Scope                             string `json:"scope"`
	DeviceCodeGrantType               string `json:"deviceCodeGrantType"`
}

type radiusDeviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// OAuthResponseError preserves Radius OAuth error status and code.
type OAuthResponseError struct {
	Status     int
	OAuthError string
	Detail     string
	Message    string
}

func (e *OAuthResponseError) Error() string {
	detail := e.Detail
	if e.OAuthError != "" {
		if detail != "" {
			detail = e.OAuthError + ": " + detail
		} else {
			detail = e.OAuthError
		}
	}
	if detail == "" {
		detail = fmt.Sprint(e.Status)
	}
	return e.Message + ": " + detail
}

func init() { RegisterProvider(NewRadiusProvider(RadiusProviderOptions{})) }

// NewRadiusProvider creates a Radius OAuth provider. Zero options register the default radius gateway.
func NewRadiusProvider(options RadiusProviderOptions) *RadiusProvider {
	id := strings.TrimSpace(options.ID)
	if id == "" {
		id = "radius"
	}
	name := strings.TrimSpace(options.Name)
	if name == "" {
		name = "Radius"
	}
	gateway := normalizeRadiusGatewayURL(options.Gateway)
	if gateway == "" {
		gateway = DefaultRadiusGateway
	}
	client := options.Client
	if client == nil {
		client = http.DefaultClient
	}
	return &RadiusProvider{id: id, name: name, gateway: gateway, client: client, pollWait: waitRadiusPollInterval}
}

func (p *RadiusProvider) ID() string   { return p.id }
func (p *RadiusProvider) Name() string { return p.name }

func (p *RadiusProvider) Login(callbacks LoginCallbacks) (*Credentials, error) {
	method := radiusDeviceCodeLoginMethod
	if callbacks.OnSelect != nil {
		selected, err := callbacks.OnSelect(SelectPrompt{
			Message: "Sign in to " + p.name + ":",
			Options: []SelectOption{
				{Value: radiusBrowserLoginMethod, Label: "Sign in with browser (recommended)"},
				{Value: radiusDeviceCodeLoginMethod, Label: "Sign in with device code (when signing in from another device)"},
			},
			Default: radiusBrowserLoginMethod,
		})
		if err != nil {
			return nil, err
		}
		if selected != "" {
			method = selected
		}
	}
	switch method {
	case radiusDeviceCodeLoginMethod:
		return p.loginWithDeviceCode(context.Background(), p.directOAuthConfig(), callbacks)
	case radiusBrowserLoginMethod:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		return p.loginWithBrowser(ctx, callbacks)
	default:
		//lint:ignore ST1005 The pinned OAuth diagnostic is capitalized.
		return nil, fmt.Errorf("Unknown %s sign-in method: %s", p.name, method)
	}
}

func (p *RadiusProvider) RefreshToken(creds *Credentials) (*Credentials, error) {
	return p.RefreshTokenContext(context.Background(), creds)
}

func (p *RadiusProvider) RefreshTokenContext(ctx context.Context, creds *Credentials) (*Credentials, error) {
	if creds == nil || creds.Refresh == "" {
		return nil, fmt.Errorf("radius OAuth refresh token is missing")
	}
	oauthCfg := p.directOAuthConfig()
	return p.requestToken(ctx, oauthCfg, url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {oauthCfg.ClientID},
		"refresh_token": {creds.Refresh},
	})
}

func (p *RadiusProvider) GetAPIKey(creds *Credentials) string {
	if creds == nil {
		return ""
	}
	return creds.Access
}

func (p *RadiusProvider) ModifyModels(models []*goai.Model, creds *Credentials) []*goai.Model {
	config, ok := radiusCredentialConfig(creds)
	if !ok {
		return models
	}
	// A known account catalog replaces this provider's baseline, including
	// explicit empty lists and organisation-disabled models. Other providers
	// retain their own catalogs.
	out := make([]*goai.Model, 0, len(models)+len(config.Models))
	for _, model := range models {
		if model != nil && model.Provider != goai.Provider(p.id) {
			out = append(out, model)
		}
	}
	out = append(out, p.modelsFromGatewayConfig(config)...)
	return out
}

func (p *RadiusProvider) StaticModels() []*goai.Model {
	if entry := p.StaticModelEntry(); entry != nil {
		return entry.Models
	}
	return nil
}

func (p *RadiusProvider) StaticModelEntry() *goai.ModelsStoreEntry {
	p.mu.RLock()
	creds := cloneCredentials(p.creds)
	p.mu.RUnlock()
	if cfg, ok := radiusCredentialConfig(creds); ok {
		entry := p.catalogFromGatewayConfig(cfg)
		entry.OwnerFingerprint = p.credentialOwnerFingerprint(creds)
		return entry
	}
	return nil
}

func (p *RadiusProvider) OwnsModelCacheEntry(entry *goai.ModelsStoreEntry) bool {
	if entry == nil {
		return false
	}
	p.mu.RLock()
	creds := cloneCredentials(p.creds)
	p.mu.RUnlock()
	owner := p.credentialOwnerFingerprint(creds)
	return owner != "" && entry.OwnerFingerprint == owner
}

func (p *RadiusProvider) SetRuntimeCredentials(creds *Credentials) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.creds = cloneCredentials(creds)
	if cfg, ok := radiusCredentialConfig(p.creds); ok && cfg != nil {
		p.creds.Extra["gatewayConfig"] = cloneRadiusGatewayConfig(cfg)
	}
}

func (p *RadiusProvider) RefreshModels(ctx goai.ModelRefreshContext) ([]*goai.Model, error) {
	entry, err := p.RefreshModelEntry(ctx)
	if err != nil {
		return nil, err
	}
	return entry.Models, nil
}

func (p *RadiusProvider) RefreshModelEntry(ctx goai.ModelRefreshContext) (*goai.ModelsStoreEntry, error) {
	p.mu.RLock()
	creds := cloneCredentials(p.creds)
	p.mu.RUnlock()
	if creds == nil || creds.Access == "" {
		return nil, fmt.Errorf("radius dynamic model refresh requires OAuth credentials")
	}
	owner := p.credentialOwnerFingerprint(creds)
	var cached *goai.ModelsStoreEntry
	if stored, _ := ctx.Store.Read(goai.Provider(p.id)); p.ownsCredentialCatalog(stored, owner) {
		cached = stored
	}
	// A legacy chat-only snapshot cannot prove that a 304 would retain typed
	// image/decision rows. Fetch it without validators so typed discovery gets
	// an authoritative response.
	validators := cached
	if cached != nil && (cached.ImageModels == nil || cached.ClassifierModels == nil) {
		validators = nil
	}
	cfg, resp, err := p.loadGatewayConfigWithValidators(ctx.Signal, creds.Access, validators)
	if err != nil {
		return nil, err
	}
	if resp != nil && resp.StatusCode == http.StatusNotModified {
		if cached == nil || cached.ImageModels == nil || cached.ClassifierModels == nil {
			cfg, resp, err = p.loadGatewayConfigWithValidators(ctx.Signal, creds.Access, nil)
			if err != nil {
				return nil, err
			}
			if resp != nil && resp.StatusCode == http.StatusNotModified {
				return nil, fmt.Errorf("radius config returned 304 without an owned typed catalog")
			}
		} else {
			cached.CheckedAt = time.Now().UnixMilli()
			goai.UpdateModelCatalogValidators(cached, resp)
			return cached, nil
		}
	}
	entry := p.catalogFromGatewayConfig(cfg)
	entry.CheckedAt = time.Now().UnixMilli()
	entry.OwnerFingerprint = owner
	goai.UpdateModelCatalogValidators(entry, resp)
	return entry, nil
}

func (p *RadiusProvider) modelsFromGatewayConfig(config *RadiusGatewayConfig) []*goai.Model {
	if config == nil {
		return nil
	}
	out := make([]*goai.Model, 0, len(config.Models))
	for _, gatewayModel := range config.Models {
		if gatewayModel.ID == "" {
			continue
		}
		out = append(out, &goai.Model{
			ID:               gatewayModel.ID,
			Name:             gatewayModel.Name,
			Api:              goai.ApiPiMessages,
			Provider:         goai.Provider(p.id),
			BaseURL:          config.BaseURL,
			Reasoning:        gatewayModel.Reasoning,
			ThinkingLevelMap: gatewayModel.ThinkingLevelMap,
			Input:            append([]string{}, gatewayModel.Input...),
			Cost:             gatewayModel.Cost,
			ContextWindow:    gatewayModel.ContextWindow,
			MaxTokens:        gatewayModel.MaxTokens,
		})
	}
	return out
}

func (p *RadiusProvider) directOAuthConfig() *radiusOAuthConfig {
	return &radiusOAuthConfig{Issuer: p.gateway, TokenEndpoint: p.gateway + "/v1/oauth/token", DeviceAuthorizationEndpoint: p.gateway + "/v1/oauth/device", VerificationEndpoint: p.gateway + "/v1/oauth", ClientID: "pi-gateway", Scope: "gateway offline_access", DeviceCodeGrantType: radiusDeviceGrant}
}

func (p *RadiusProvider) loadBrowserOAuthConfig(ctx context.Context) (string, error) {
	var discovery struct {
		AuthorizationEndpoint string `json:"authorizationEndpoint"`
	}
	if err := p.getJSON(ctx, p.gateway+"/v1/oauth", p.name+" OAuth config", "", &discovery); err != nil {
		return "", err
	}
	if !trustedHTTPURL(discovery.AuthorizationEndpoint) {
		//lint:ignore ST1005 The pinned OAuth diagnostic is capitalized.
		return "", fmt.Errorf("Invalid Radius OAuth config from %s", p.gateway)
	}
	return discovery.AuthorizationEndpoint, nil
}

func (p *RadiusProvider) loginWithBrowser(ctx context.Context, callbacks LoginCallbacks) (*Credentials, error) {
	authorizationEndpoint, err := p.loadBrowserOAuthConfig(ctx)
	if err != nil {
		return nil, err
	}
	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		return nil, err
	}
	state, err := openAIChatGPTRandomValue()
	if err != nil {
		return nil, err
	}
	var credentials *Credentials
	callback, err := startOAuthCallbackServer(ctx, oauthCallbackOptions{
		ProviderName:          p.name,
		Host:                  radiusBrowserCallbackHost,
		Port:                  radiusBrowserCallbackPort,
		Path:                  radiusBrowserCallbackPath,
		State:                 state,
		Listen:                p.listen,
		ExposeCompletionError: true,
		Complete: func(callbackCtx context.Context, callbackURL *url.URL) error {
			credentials, err = p.requestToken(callbackCtx, p.directOAuthConfig(), url.Values{
				"grant_type":    {"authorization_code"},
				"client_id":     {"pi-gateway"},
				"redirect_uri":  {"http://127.0.0.1:1456/oauth/callback"},
				"code":          {callbackURL.Query().Get("code")},
				"code_verifier": {verifier},
			})
			return err
		},
	})
	if err != nil {
		return nil, fmt.Errorf("callback server: %w", err)
	}
	defer callback.Close()
	authorizeURL, err := url.Parse(authorizationEndpoint)
	if err != nil {
		return nil, err
	}
	authorizeURL.RawQuery = url.Values{
		"response_type":         {"code"},
		"client_id":             {"pi-gateway"},
		"redirect_uri":          {callback.RedirectURI},
		"scope":                 {"gateway offline_access"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"handoff":               {"url"},
		"state":                 {state},
	}.Encode()
	if callbacks.OnProgress != nil {
		callbacks.OnProgress("Listening for OAuth callback on " + callback.RedirectURI)
	}
	if callbacks.OnAuth != nil {
		callbacks.OnAuth(AuthInfo{URL: authorizeURL.String(), Instructions: "Continue in your browser."})
	}
	if _, err = callback.Wait(); err != nil {
		return nil, err
	}
	if credentials == nil {
		//lint:ignore ST1005 The pinned OAuth diagnostic includes terminal punctuation.
		return nil, fmt.Errorf("OAuth callback did not complete.")
	}
	return credentials, nil
}

func (p *RadiusProvider) loadOAuthConfig(ctx context.Context) (*radiusOAuthConfig, error) {
	var cfg radiusOAuthConfig
	if err := p.getJSON(ctx, p.gateway+"/v1/oauth", "Radius OAuth config", "", &cfg); err != nil {
		return nil, err
	}
	if cfg.TokenEndpoint == "" || cfg.DeviceAuthorizationEndpoint == "" || cfg.ClientID == "" {
		return nil, fmt.Errorf("invalid Radius OAuth config from %s", p.gateway)
	}
	if cfg.DeviceCodeGrantType == "" {
		cfg.DeviceCodeGrantType = radiusDeviceGrant
	}
	return &cfg, nil
}

func (p *RadiusProvider) credentialOwnerFingerprint(creds *Credentials) string {
	if creds == nil || creds.Access == "" {
		return ""
	}
	parts := strings.Split(creds.Access, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Issuer  string `json:"iss"`
		Subject string `json:"sub"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Subject == "" {
		return ""
	}
	issuer := claims.Issuer
	if issuer == "" {
		issuer = p.gateway
	}
	sum := sha256.Sum256([]byte(issuer + "\x00" + claims.Subject))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (p *RadiusProvider) ownsCredentialCatalog(entry *goai.ModelsStoreEntry, owner string) bool {
	return entry != nil && owner != "" && entry.OwnerFingerprint == owner
}

func (p *RadiusProvider) loadGatewayConfigWithValidators(ctx context.Context, apiKey string, cached *goai.ModelsStoreEntry) (*RadiusGatewayConfig, *http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.gateway+"/v1/config", nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	goai.ApplyModelCatalogRevalidationHeaders(req, cached)
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode == http.StatusNotModified {
		resp.Body.Close()
		return nil, resp, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, resp, readRadiusOAuthResponseError(resp, "Radius config failed")
	}
	var cfg RadiusGatewayConfig
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		return nil, resp, err
	}
	cfg.Models = sanitizeRadiusGatewayModels(cfg.Models)
	if cfg.BaseURL == "" || cfg.Models == nil {
		return nil, resp, fmt.Errorf("invalid Radius config from %s", p.gateway)
	}
	return &cfg, resp, nil
}

func (p *RadiusProvider) getJSON(ctx context.Context, endpoint, label, apiKey string, out interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("radius OAuth cancelled: %w", ctx.Err())
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("could not load %s from %s: %d: %s", label, endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (p *RadiusProvider) requestToken(ctx context.Context, oauthCfg *radiusOAuthConfig, body url.Values) (*Credentials, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, oauthCfg.TokenEndpoint, strings.NewReader(body.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("login cancelled: %w", ctx.Err())
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, readRadiusOAuthResponseError(resp, "Radius OAuth token request failed")
	}
	var data struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	if data.AccessToken == "" {
		return nil, fmt.Errorf("radius OAuth token response is missing access_token")
	}
	expires := int64(0)
	if data.ExpiresIn > 0 {
		expires = time.Now().Add(time.Duration(data.ExpiresIn)*time.Second - radiusExpirySkew).UnixMilli()
	}
	return &Credentials{Access: data.AccessToken, Refresh: data.RefreshToken, Expires: expires, Extra: map[string]interface{}{"scope": data.Scope}}, nil
}

func (p *RadiusProvider) loginWithDeviceCode(ctx context.Context, oauthCfg *radiusOAuthConfig, callbacks LoginCallbacks) (*Credentials, error) {
	device, err := p.requestDeviceAuthorization(ctx, oauthCfg)
	if err != nil {
		return nil, err
	}
	verification := device.VerificationURIComplete
	if verification == "" {
		verification = device.VerificationURI
	}
	if verification == "" {
		verification = oauthCfg.VerificationEndpoint
	}
	if callbacks.OnAuth != nil {
		callbacks.OnAuth(AuthInfo{
			URL:              verification,
			Instructions:     fmt.Sprintf("Enter code: %s", device.UserCode),
			UserCode:         device.UserCode,
			IntervalSeconds:  device.Interval,
			ExpiresInSeconds: device.ExpiresIn,
		})
	}
	return p.pollDeviceToken(ctx, oauthCfg, device)
}

func (p *RadiusProvider) requestDeviceAuthorization(ctx context.Context, oauthCfg *radiusOAuthConfig) (*radiusDeviceAuthorization, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, oauthCfg.DeviceAuthorizationEndpoint, strings.NewReader(url.Values{"client_id": {oauthCfg.ClientID}, "scope": {oauthCfg.Scope}}.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("login cancelled: %w", ctx.Err())
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, readRadiusOAuthResponseError(resp, "Radius OAuth device authorization failed")
	}
	var device radiusDeviceAuthorization
	if err := json.NewDecoder(resp.Body).Decode(&device); err != nil {
		return nil, err
	}
	if device.DeviceCode == "" || device.UserCode == "" || device.ExpiresIn == 0 || device.VerificationURI == "" {
		return nil, fmt.Errorf("radius OAuth device authorization response is missing required fields")
	}
	if !trustedHTTPURL(device.VerificationURI) {
		//lint:ignore ST1005 The pinned OAuth diagnostic is capitalized.
		return nil, fmt.Errorf("Untrusted verification_uri in Radius OAuth device authorization response")
	}
	if device.VerificationURIComplete != "" && !trustedHTTPURL(device.VerificationURIComplete) {
		//lint:ignore ST1005 The pinned OAuth diagnostic is capitalized.
		return nil, fmt.Errorf("Untrusted verification_uri in Radius OAuth device authorization response")
	}
	return &device, nil
}

func (p *RadiusProvider) pollDeviceToken(ctx context.Context, oauthCfg *radiusOAuthConfig, device *radiusDeviceAuthorization) (*Credentials, error) {
	deadline := time.Now().Add(time.Duration(device.ExpiresIn) * time.Second)
	interval := normalizeDeviceCodePollInterval(device.Interval)
	for time.Now().Before(deadline) {
		wait := p.pollWait
		if wait == nil {
			wait = waitRadiusPollInterval
		}
		if err := wait(ctx, interval); err != nil {
			return nil, fmt.Errorf("login cancelled: %w", err)
		}
		creds, err := p.requestToken(ctx, oauthCfg, url.Values{"grant_type": {oauthCfg.DeviceCodeGrantType}, "client_id": {oauthCfg.ClientID}, "device_code": {device.DeviceCode}})
		if err == nil {
			return creds, nil
		}
		var oauthErr *OAuthResponseError
		if !errors.As(err, &oauthErr) {
			return nil, err
		}
		switch oauthErr.OAuthError {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			continue
		case "expired_token":
			return nil, fmt.Errorf("device authorization expired")
		case "access_denied":
			return nil, fmt.Errorf("device authorization was denied")
		default:
			return nil, err
		}
	}
	return nil, fmt.Errorf("device flow timed out")
}

func waitRadiusPollInterval(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func normalizeRadiusGatewayURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		value = "https://" + value
	}
	return strings.TrimRight(value, "/")
}

func sanitizeRadiusGatewayModels(models []RadiusGatewayModel) []RadiusGatewayModel {
	out := make([]RadiusGatewayModel, 0, len(models))
	for _, model := range models {
		if model.ID == "" || model.Name == "" || len(model.Input) == 0 || model.ContextWindow == 0 || model.MaxTokens == 0 {
			continue
		}
		out = append(out, model)
	}
	return out
}

func radiusCredentialConfig(creds *Credentials) (*RadiusGatewayConfig, bool) {
	if creds == nil || creds.Extra == nil {
		return nil, false
	}
	switch cfg := creds.Extra["gatewayConfig"].(type) {
	case *RadiusGatewayConfig:
		return cfg, true
	case RadiusGatewayConfig:
		return &cfg, true
	case map[string]interface{}:
		b, _ := json.Marshal(cfg)
		var decoded RadiusGatewayConfig
		if json.Unmarshal(b, &decoded) == nil {
			decoded.Models = sanitizeRadiusGatewayModels(decoded.Models)
			if decoded.BaseURL != "" && decoded.Models != nil {
				return &decoded, true
			}
		}
	}
	return nil, false
}

func cloneExtra(extra map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func cloneCredentials(creds *Credentials) *Credentials {
	if creds == nil {
		return nil
	}
	copy := *creds
	copy.Extra = cloneExtra(creds.Extra)
	return &copy
}

func readRadiusOAuthResponseError(resp *http.Response, message string) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	text := strings.TrimSpace(string(body))
	oauthErr := ""
	detail := text
	if text != "" {
		var data struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		if json.Unmarshal(body, &data) == nil {
			oauthErr = data.Error
			detail = data.ErrorDescription
		}
	}
	return &OAuthResponseError{Status: resp.StatusCode, OAuthError: oauthErr, Detail: detail, Message: message}
}
