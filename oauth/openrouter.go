package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	goai "github.com/rcarmo/go-ai"
)

const (
	openRouterAuthorizeURL = "https://openrouter.ai/auth"
	openRouterTokenURL     = "https://openrouter.ai/api/v1/auth/keys"
)

type OpenRouterProvider struct {
	client       *http.Client
	tokenURL     string
	authorizeURL string
}

func init() { RegisterProvider(NewOpenRouterProvider(nil)) }
func NewOpenRouterProvider(client *http.Client) *OpenRouterProvider {
	if client == nil {
		client = http.DefaultClient
	}
	return &OpenRouterProvider{client: client, tokenURL: openRouterTokenURL, authorizeURL: openRouterAuthorizeURL}
}
func (p *OpenRouterProvider) ID() string   { return string(goai.ProviderOpenRouter) }
func (p *OpenRouterProvider) Name() string { return "OpenRouter" }
func (p *OpenRouterProvider) GetAPIKey(creds *Credentials) string {
	if creds == nil {
		return ""
	}
	return creds.Access
}
func (p *OpenRouterProvider) ModifyModels(models []*goai.Model, creds *Credentials) []*goai.Model {
	return models
}
func (p *OpenRouterProvider) RefreshToken(creds *Credentials) (*Credentials, error) {
	return p.RefreshTokenContext(context.Background(), creds)
}

func (p *OpenRouterProvider) RefreshTokenContext(ctx context.Context, creds *Credentials) (*Credentials, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if creds == nil || creds.Access == "" {
		return nil, fmt.Errorf("OpenRouter OAuth key is missing")
	}
	return creds, nil
}

func (p *OpenRouterProvider) Login(callbacks LoginCallbacks) (*Credentials, error) {
	return p.LoginContext(context.Background(), callbacks)
}

// LoginContext runs OpenRouter's PKCE authorization flow with a one-shot
// loopback callback and a cancellable manual-code fallback. The callback URL is
// bound to a local ephemeral port and is never accepted as a redirect target on
// the public OAuth endpoint.
func (p *OpenRouterProvider) LoginContext(ctx context.Context, callbacks LoginCallbacks) (*Credentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("login cancelled: %w", err)
	}
	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		return nil, err
	}
	var exchangeMu sync.Mutex
	var exchanged bool
	var callbackCredentials *Credentials
	exchange := func(exchangeCtx context.Context, code string) (*Credentials, error) {
		code = strings.TrimSpace(code)
		if code == "" {
			//lint:ignore ST1005 Preserve the pinned upstream public diagnostic.
			return nil, fmt.Errorf("Missing authorization code")
		}
		exchangeMu.Lock()
		if exchanged {
			exchangeMu.Unlock()
			return nil, fmt.Errorf("authorization code already exchanged")
		}
		exchanged = true
		exchangeMu.Unlock()
		return p.exchangeAuthorizationCode(exchangeCtx, code, verifier)
	}

	host := strings.TrimSpace(os.Getenv("PI_OAUTH_CALLBACK_HOST"))
	if host == "" {
		host = "127.0.0.1"
	}
	callback, err := startOAuthCallbackServer(ctx, oauthCallbackOptions{
		ProviderName: "OpenRouter",
		Host:         host,
		Path:         "/oauth/callback/" + goai.UUIDv7(),
		Complete: func(callbackCtx context.Context, callbackURL *url.URL) error {
			credentials, exchangeErr := exchange(callbackCtx, callbackURL.Query().Get("code"))
			if exchangeErr == nil {
				callbackCredentials = credentials
			}
			return exchangeErr
		},
	})
	if err != nil {
		return nil, err
	}
	defer callback.Close()

	authorize, err := url.Parse(p.authorizeURL)
	if err != nil {
		return nil, err
	}
	query := authorize.Query()
	query.Set("callback_url", callback.RedirectURI)
	query.Set("code_challenge", challenge)
	query.Set("code_challenge_method", "S256")
	authorize.RawQuery = query.Encode()
	if callbacks.OnAuth != nil {
		callbacks.OnAuth(AuthInfo{URL: authorize.String(), Instructions: "Authorize OpenRouter in your browser, or paste the returned code."})
	}

	prompt := Prompt{Message: "Authorize OpenRouter, then paste the returned code or redirect URL:", Placeholder: callback.RedirectURI}
	if callbacks.OnPromptContext == nil {
		if callbacks.OnPrompt != nil {
			input, promptErr := callbacks.OnPrompt(prompt)
			if promptErr != nil {
				return nil, promptErr
			}
			code, parseErr := openRouterManualCode(input)
			if parseErr != nil {
				return nil, parseErr
			}
			return exchange(ctx, code)
		}
		if _, waitErr := callback.Wait(); waitErr != nil {
			return nil, waitErr
		}
		if callbackCredentials == nil {
			return nil, fmt.Errorf("OpenRouter OAuth callback completed without credentials")
		}
		return callbackCredentials, nil
	}

	promptCtx, cancelPrompt := context.WithCancel(ctx)
	manualResult := make(chan openRouterLoginAttempt, 1)
	manualDone := make(chan struct{})
	go func() {
		defer close(manualDone)
		input, promptErr := callbacks.OnPromptContext(promptCtx, prompt)
		if promptErr != nil {
			manualResult <- openRouterLoginAttempt{err: promptErr}
			return
		}
		code, parseErr := openRouterManualCode(input)
		if parseErr != nil {
			manualResult <- openRouterLoginAttempt{err: parseErr}
			return
		}
		credentials, exchangeErr := exchange(promptCtx, code)
		manualResult <- openRouterLoginAttempt{credentials: credentials, err: exchangeErr}
	}()
	defer func() { cancelPrompt(); <-manualDone }()

	callbackResult := make(chan error, 1)
	callbackDone := make(chan struct{})
	go func() {
		defer close(callbackDone)
		_, waitErr := callback.Wait()
		callbackResult <- waitErr
	}()
	defer func() { _ = callback.Close(); <-callbackDone }()

	select {
	case waitErr := <-callbackResult:
		if waitErr != nil {
			return nil, waitErr
		}
		if callbackCredentials == nil {
			return nil, fmt.Errorf("OpenRouter OAuth callback completed without credentials")
		}
		return callbackCredentials, nil
	case attempt := <-manualResult:
		return attempt.credentials, attempt.err
	case <-ctx.Done():
		return nil, fmt.Errorf("login cancelled: %w", ctx.Err())
	}
}

type openRouterLoginAttempt struct {
	credentials *Credentials
	err         error
}

func openRouterManualCode(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		//lint:ignore ST1005 Preserve the pinned upstream public diagnostic.
		return "", fmt.Errorf("Missing authorization code")
	}
	parsed, err := url.Parse(input)
	if err == nil && parsed.IsAbs() {
		code := strings.TrimSpace(parsed.Query().Get("code"))
		if code == "" {
			//lint:ignore ST1005 Preserve the pinned upstream public diagnostic.
			return "", fmt.Errorf("Missing authorization code")
		}
		return code, nil
	}
	return input, nil
}

func (p *OpenRouterProvider) exchangeAuthorizationCode(ctx context.Context, code, verifier string) (*Credentials, error) {
	if code == "" {
		return nil, fmt.Errorf("OpenRouter authorization code is missing")
	}
	body, _ := json.Marshal(map[string]string{"code": code, "code_verifier": verifier, "code_challenge_method": "S256"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	client := p.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("Login cancelled")
		}
		return nil, err
	}
	defer resp.Body.Close()
	var decoded map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil && resp.StatusCode < 300 {
		return nil, fmt.Errorf("OpenRouter OAuth returned invalid JSON")
	}
	if decoded == nil {
		decoded = map[string]interface{}{}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("OpenRouter OAuth key exchange failed (HTTP %d): %s", resp.StatusCode, oauthErrorDetail(decoded))
	}
	key, ok := decoded["key"].(string)
	if !ok || key == "" {
		return nil, fmt.Errorf("OpenRouter OAuth response carries no key")
	}
	return &Credentials{Access: key, Refresh: "", Expires: 9_007_199_254_740_991}, nil
}
