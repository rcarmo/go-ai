package oauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	goai "github.com/rcarmo/go-ai"
)

const (
	ultraName            = "Google AI Ultra plan"
	ultraQuotaScope      = "https://www.googleapis.com/auth/generative-language.peruserquota"
	ultraCallbackPath    = "/oauth2callback"
	ultraTermsURL        = "https://ai.google.dev/gemini-api/terms#unpaid-services"
	ultraNotice          = "Requests on the Google AI Ultra plan follow Google's Unpaid Services terms: Google may log and review prompts and responses."
	ultraMinimumValidity = 5 * time.Minute
)

// GoogleAIUltraProvider signs in with an application's Google-approved Desktop
// app client. Register it explicitly with RegisterProvider to use the OAuth registry.
// The model adapter sends the access token as Bearer; only token requests use DPoP.
type GoogleAIUltraProvider struct {
	clientID, clientSecret string
	httpClient             *http.Client
}

// NewGoogleAIUltraProvider requires the host application's own OAuth client.
// go-ai does not ship a Google AI Ultra client ID or secret.
func NewGoogleAIUltraProvider(clientID, clientSecret string) (*GoogleAIUltraProvider, error) {
	if strings.TrimSpace(clientID) == "" || strings.TrimSpace(clientSecret) == "" {
		return nil, errors.New("an app client ID and secret are required for Google AI Ultra")
	}
	return &GoogleAIUltraProvider{clientID: clientID, clientSecret: clientSecret}, nil
}

func (*GoogleAIUltraProvider) ID() string            { return string(goai.ProviderGoogleAIUltra) }
func (*GoogleAIUltraProvider) Name() string          { return ultraName }
func (*GoogleAIUltraProvider) IsSubscription() bool  { return true }
func (*GoogleAIUltraProvider) LoginLabel() string    { return "Sign in with Google (AI Ultra)" }
func (*GoogleAIUltraProvider) SignedInLabel() string { return "Google AI Ultra plan connected" }
func (*GoogleAIUltraProvider) GetAPIKey(c *Credentials) string {
	if c == nil {
		return ""
	}
	return c.Access
}
func (*GoogleAIUltraProvider) ModifyModels(models []*goai.Model, _ *Credentials) []*goai.Model {
	var selected []*goai.Model
	for _, m := range models {
		if m != nil && m.Provider == goai.ProviderGoogleAIUltra {
			selected = append(selected, m)
		}
	}
	return selected
}

func (p *GoogleAIUltraProvider) Login(callbacks LoginCallbacks) (*Credentials, error) {
	return p.LoginContext(context.Background(), callbacks)
}

func (p *GoogleAIUltraProvider) LoginContext(ctx context.Context, callbacks LoginCallbacks) (*Credentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		return nil, err
	}
	state, nonce := ultraRandom(32), ultraRandom(32)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	var redirect string
	ready := make(chan struct{})
	var once sync.Once
	var credentials *Credentials
	var exchangeErr error
	finish := func(code string) (*Credentials, error) {
		<-ready
		once.Do(func() { credentials, exchangeErr = p.exchangeUltraCode(ctx, code, verifier, nonce, redirect, key) })
		return credentials, exchangeErr
	}
	callback, err := startOAuthCallbackServer(ctx, oauthCallbackOptions{
		ProviderName: ultraName, Host: "127.0.0.1", Path: ultraCallbackPath, State: state,
		Complete: func(_ context.Context, u *url.URL) error { _, err := finish(u.Query().Get("code")); return err },
	})
	if err != nil {
		return nil, err
	}
	defer callback.Close()
	redirect = callback.RedirectURI
	close(ready)
	auth := AuthInfo{URL: googleAuthURL + "?" + url.Values{
		"client_id": {p.clientID}, "redirect_uri": {redirect}, "response_type": {"code"}, "scope": {"openid email profile " + ultraQuotaScope},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {state}, "nonce": {nonce},
	}.Encode()}
	if callbacks.OnInfo == nil && callbacks.OnProgress == nil {
		auth.Instructions = ultraNotice + " Unpaid Services terms: " + ultraTermsURL
	}
	if callbacks.OnAuth != nil {
		callbacks.OnAuth(auth)
	}
	if callbacks.OnInfo != nil {
		callbacks.OnInfo(LoginInfo{Message: ultraNotice, Links: []LoginLink{{Label: "Unpaid Services terms", URL: ultraTermsURL}}})
	} else if callbacks.OnProgress != nil {
		callbacks.OnProgress(ultraNotice + " Unpaid Services terms: " + ultraTermsURL)
	}

	prompt := Prompt{Message: "Continue with Google in your browser. If the browser is on another machine, paste the final URL from its address bar here:", Placeholder: redirect}
	manual, err := waitUltraAuthorization(ctx, callback, callbacks, prompt)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !manual.pasted {
		return credentials, nil
	} // The callback validated the state and finished the exchange.
	u, err := url.Parse(strings.TrimSpace(manual.input))
	if err != nil || !u.IsAbs() {
		return nil, errors.New("invalid Google sign-in redirect URL")
	}
	query := u.Query()
	if query.Get("state") != state {
		return nil, errUltraStateMismatch
	}
	if reason := query.Get("error"); reason != "" {
		if reason == "access_denied" {
			return nil, errUltraLoginCancelled
		}
		return nil, fmt.Errorf("%s: %s", ultraLoginFailed, safeUltraErrorCode(reason))
	}
	code := query.Get("code")
	if code == "" {
		return nil, errUltraMissingCode
	}
	if callbacks.OnProgress != nil {
		callbacks.OnProgress("Finishing sign-in...")
	}
	return finish(code)
}

const ultraLoginFailed = "Google sign-in failed"

var (
	//lint:ignore ST1005 Keep the pinned Google OAuth diagnostic.
	errUltraStateMismatch = errors.New("Sign-in state mismatch")
	//lint:ignore ST1005 Keep the pinned Google OAuth diagnostic.
	errUltraLoginCancelled = errors.New("Sign-in was canceled")
	//lint:ignore ST1005 Keep the pinned Google OAuth diagnostic.
	errUltraMissingCode = errors.New("Missing authorization code")
)

type ultraAuthorization struct {
	pasted bool
	input  string
	err    error
}

func waitUltraAuthorization(ctx context.Context, callback *oauthCallbackServer, cb LoginCallbacks, prompt Prompt) (ultraAuthorization, error) {
	if cb.OnPromptContext == nil {
		if cb.OnPrompt != nil {
			input, err := cb.OnPrompt(prompt)
			return ultraAuthorization{pasted: true, input: input}, err
		}
		_, err := callback.Wait()
		return ultraAuthorization{}, err
	}
	promptCtx, cancelPrompt := context.WithCancel(ctx)
	pasted := make(chan ultraAuthorization, 1)
	browser := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Go(func() {
		input, err := cb.OnPromptContext(promptCtx, prompt)
		pasted <- ultraAuthorization{pasted: true, input: input, err: err}
	})
	wg.Go(func() { _, err := callback.Wait(); browser <- err })
	defer func() { cancelPrompt(); _ = callback.Close(); wg.Wait() }()
	select {
	case got := <-pasted:
		return got, got.err
	case err := <-browser:
		return ultraAuthorization{}, err
	case <-ctx.Done():
		return ultraAuthorization{}, ctx.Err()
	}
}

func ultraRandom(n int) string {
	raw := make([]byte, n)
	_, _ = rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func (p *GoogleAIUltraProvider) exchangeUltraCode(ctx context.Context, code, verifier, nonce, redirect string, key *ecdsa.PrivateKey) (*Credentials, error) {
	hashed := sha256.Sum256([]byte(code))
	proof, err := signUltraProof(key, base64.RawURLEncoding.EncodeToString(hashed[:]), "", time.Now().Unix())
	if err != nil {
		return nil, err
	}
	r, err := p.postUltraToken(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirect}}, proof)
	if err != nil {
		return nil, err
	}
	if r.status != 200 || r.token.Access == "" || r.token.Refresh == "" {
		return nil, r.failure(ultraLoginFailed)
	}
	if !slices.Contains(strings.Fields(r.token.Scope), ultraQuotaScope) {
		return nil, errUltraScopeMissing
	}
	if err := checkUltraIDToken(r.token.IDToken, nonce, p.clientID); err != nil {
		return nil, err
	}
	raw, err := key.Bytes()
	if err != nil {
		return nil, err
	}
	jwk := ultraPublicJWK(key)
	jwk.D = base64.RawURLEncoding.EncodeToString(raw)
	return &Credentials{Access: r.token.Access, Refresh: r.token.Refresh, Expires: r.token.expiry(), Extra: map[string]any{"dpopKey": jwk}}, nil
}

var (
	//lint:ignore ST1005 Keep the pinned Google OAuth diagnostic.
	errUltraScopeMissing = errors.New("Google did not grant access to the Google AI Ultra plan. Try signing in again.")
	//lint:ignore ST1005 Keep the pinned Google OAuth diagnostic.
	errUltraIDMissing = errors.New("Google sign-in returned no ID token")
	//lint:ignore ST1005 Keep the pinned Google OAuth diagnostic.
	errUltraIDInvalid = errors.New("Google sign-in returned an ID token that failed validation")
	//lint:ignore ST1005 Keep the pinned Google OAuth diagnostic.
	errUltraSignInAgain = errors.New("Your Google AI Ultra plan sign-in is no longer valid. Run /login to sign in again.")
)

func checkUltraIDToken(token, nonce, clientID string) error {
	if token == "" {
		return errUltraIDMissing
	}
	// OIDC Core 3.1.3.7 permits trusting TLS with the known token endpoint
	// for a token obtained by code exchange. The claims still need validation.
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errUltraIDInvalid
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Issuer   string `json:"iss"`
		Audience string `json:"aud"`
		Exp      int64  `json:"exp"`
		Nonce    string `json:"nonce"`
	}
	if err != nil || json.Unmarshal(body, &c) != nil || (c.Issuer != "https://accounts.google.com" && c.Issuer != "accounts.google.com") || c.Audience != clientID || c.Nonce != nonce || c.Exp <= time.Now().Add(-time.Minute).Unix() {
		return errUltraIDInvalid
	}
	return nil
}

func (p *GoogleAIUltraProvider) RefreshToken(c *Credentials) (*Credentials, error) {
	return p.RefreshTokenContext(context.Background(), c)
}

func (p *GoogleAIUltraProvider) RefreshTokenContext(ctx context.Context, c *Credentials) (*Credentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err := loadUltraKey(c)
	if err != nil {
		return nil, err
	}
	nonce, _ := c.Extra["dpopNonce"].(string)
	var serverTime time.Time
	for attempt := 0; ; attempt++ {
		iat := time.Now().Unix()
		if !serverTime.IsZero() {
			iat = serverTime.Unix()
		}
		proof, err := signUltraProof(key, ultraRandom(24), nonce, iat)
		if err != nil {
			return nil, err
		}
		r, err := p.postUltraToken(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.Refresh}}, proof)
		if err != nil {
			return nil, err
		}
		if r.status == 200 && r.token.Access != "" {
			next := *c
			next.Extra = maps.Clone(c.Extra)
			next.Access, next.Expires = r.token.Access, r.token.expiry()
			if r.nonce != "" {
				nonce = r.nonce
			}
			if nonce != "" {
				next.Extra["dpopNonce"] = nonce
			}
			return &next, nil
		}
		switch {
		case r.token.Error == "invalid_grant" || r.token.Error == "unauthorized_client":
			return nil, errUltraSignInAgain
		case attempt < 2 && r.token.Error == "use_dpop_nonce" && r.nonce != "" && r.nonce != nonce:
			nonce = r.nonce
		case attempt < 2 && r.token.Error == "invalid_dpop_proof" && serverTime.IsZero() && !r.serverTime.IsZero():
			serverTime = r.serverTime
		default:
			return nil, r.failure("Google token refresh failed")
		}
	}
}

type ultraJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	D   string `json:"d,omitempty"`
}

func ultraPublicJWK(key *ecdsa.PrivateKey) ultraJWK {
	enc := base64.RawURLEncoding.EncodeToString
	return ultraJWK{Kty: "EC", Crv: "P-256", X: enc(key.X.FillBytes(make([]byte, 32))), Y: enc(key.Y.FillBytes(make([]byte, 32)))}
}

func loadUltraKey(c *Credentials) (*ecdsa.PrivateKey, error) {
	if c == nil || c.Refresh == "" {
		return nil, errUltraSignInAgain
	}
	encoded, err := json.Marshal(c.Extra["dpopKey"])
	var jwk ultraJWK
	if err != nil || len(encoded) > 1024 || json.Unmarshal(encoded, &jwk) != nil || jwk.Kty != "EC" || jwk.Crv != "P-256" {
		return nil, errUltraSignInAgain
	}
	raw, err := base64.RawURLEncoding.DecodeString(jwk.D)
	if err != nil {
		return nil, errUltraSignInAgain
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, errUltraSignInAgain
	}
	pub := ultraPublicJWK(key)
	if pub.X != jwk.X || pub.Y != jwk.Y {
		return nil, errUltraSignInAgain
	}
	return key, nil
}

func signUltraProof(key *ecdsa.PrivateKey, jti, nonce string, iat int64) (string, error) {
	head := struct {
		Typ string   `json:"typ"`
		Alg string   `json:"alg"`
		JWK ultraJWK `json:"jwk"`
	}{"dpop+jwt", "ES256", ultraPublicJWK(key)}
	payload := struct {
		JTI    string `json:"jti"`
		Nonce  string `json:"nonce,omitempty"`
		Method string `json:"htm"`
		Target string `json:"htu"`
		IAT    int64  `json:"iat"`
	}{jti, nonce, http.MethodPost, googleTokenURL, iat}
	// The proof header and claims contain only JSON-safe scalar fields.
	encodedHead, _ := json.Marshal(head)
	encodedPayload, _ := json.Marshal(payload)
	enc := base64.RawURLEncoding.EncodeToString
	input := enc(encodedHead) + "." + enc(encodedPayload)
	hash := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
	if err != nil {
		return "", err
	}
	var signature [64]byte
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return input + "." + enc(signature[:]), nil
}

type ultraToken struct {
	Access      string `json:"access_token"`
	Refresh     string `json:"refresh_token"`
	Expires     *int64 `json:"expires_in"`
	Scope       string `json:"scope"`
	IDToken     string `json:"id_token"`
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

func (t ultraToken) expiry() int64 {
	ttl := int64(3599)
	if t.Expires != nil {
		ttl = *t.Expires
	}
	now := time.Now().UnixMilli()
	if ttl < 0 {
		return now
	}
	if ttl > (math.MaxInt64-now)/1000 {
		return math.MaxInt64
	}
	return now + ttl*1000
}

type ultraTokenResult struct {
	status     int
	token      ultraToken
	nonce      string
	serverTime time.Time
}

func (r ultraTokenResult) failure(prefix string) error {
	return errors.New(strings.TrimSpace(fmt.Sprintf("%s: %d %s %s", prefix, r.status, safeUltraErrorCode(r.token.Error), r.token.Description)))
}

func safeUltraErrorCode(code string) string {
	if len(code) > 64 || strings.ContainsFunc(code, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_')
	}) {
		return "unrecognised_error"
	}
	return code
}

func (p *GoogleAIUltraProvider) postUltraToken(ctx context.Context, form url.Values, proof string) (ultraTokenResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	form.Set("client_id", p.clientID)
	form.Set("client_secret", p.clientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return ultraTokenResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("DPoP", proof)
	client := p.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	httpClient := *client
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	secrets := []string{p.clientSecret, form.Get("code"), form.Get("code_verifier"), form.Get("refresh_token"), proof}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ultraTokenResult{}, ctx.Err()
		}
		return ultraTokenResult{}, errors.New(redactUltra(err.Error(), secrets))
	}
	defer resp.Body.Close()
	const maxBody = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return ultraTokenResult{}, ctx.Err()
		}
		return ultraTokenResult{}, errors.New("could not read Google token response")
	}
	out := ultraTokenResult{status: resp.StatusCode, nonce: resp.Header.Get("DPoP-Nonce")}
	out.serverTime, _ = http.ParseTime(resp.Header.Get("Date"))
	if len(data) > maxBody || json.Unmarshal(data, &out.token) != nil {
		out.token = ultraToken{Description: "invalid token response"}
	} else {
		secrets = append(secrets, out.token.Access, out.token.Refresh, out.token.IDToken)
		out.token.Description = redactUltra(out.token.Description, secrets)
		if redactUltra(out.token.Error, secrets) != out.token.Error {
			out.token.Error = "unrecognised_error"
		}
	}
	return out, nil
}

func redactUltra(text string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
			text = strings.ReplaceAll(text, url.QueryEscape(secret), "[redacted]")
		}
	}
	return text
}
