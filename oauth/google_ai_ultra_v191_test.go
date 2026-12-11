package oauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
)

type ultraTestTransport func(*http.Request) (*http.Response, error)

func (f ultraTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func ultraTestResponse(status int, content string, headers http.Header) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(content)), Header: headers}
}
func ultraTestProvider(t *testing.T, f ultraTestTransport) *GoogleAIUltraProvider {
	t.Helper()
	p, err := NewGoogleAIUltraProvider("app-client", "app-secret")
	if err != nil {
		t.Fatal(err)
	}
	p.httpClient = &http.Client{Transport: f}
	return p
}

type ultraProof struct {
	JTI    string `json:"jti"`
	Nonce  string `json:"nonce"`
	IAT    int64  `json:"iat"`
	Method string `json:"htm"`
	Target string `json:"htu"`
}

// Verify the signature as well as reading the claims. Go must send a compact
// ES256 JWS with raw 32-byte R and S, not an ASN.1 signature.
func verifyUltraProof(t *testing.T, token string) (ultraProof, *ecdsa.PublicKey) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("invalid DPoP JWS")
	}
	decode := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal("not base64url")
		}
		return b
	}
	var head struct {
		Typ, Alg string
		JWK      map[string]string
	}
	var claims ultraProof
	if json.Unmarshal(decode(parts[0]), &head) != nil || json.Unmarshal(decode(parts[1]), &claims) != nil {
		t.Fatal("invalid DPoP JSON")
	}
	if head.Typ != "dpop+jwt" || head.Alg != "ES256" || len(head.JWK) != 4 || head.JWK["kty"] != "EC" || head.JWK["crv"] != "P-256" || claims.Method != "POST" || claims.Target != "https://oauth2.googleapis.com/token" || claims.JTI == "" {
		t.Fatalf("wrong DPoP header or claims: %+v %+v", head, claims)
	}
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, decode(head.JWK["x"])...), decode(head.JWK["y"])...))
	if err != nil {
		t.Fatal("invalid DPoP public key")
	}
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig := decode(parts[2])
	if len(sig) != 64 || !ecdsa.Verify(key, hash[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("invalid ES256 proof signature")
	}
	return claims, key
}

// pi v1.9.1 google-ai-ultra-oauth.test.ts:46–106.
func TestV191UltraManualLogin(t *testing.T) {
	for _, tc := range []struct {
		name, state, err string
		requests         int
	}{
		{"missing state", "", "Sign-in state mismatch", 0},
		{"wrong state", "other", "Sign-in state mismatch", 0},
		{"matching state", "match", "Google sign-in failed: 400 invalid_grant", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests int
			var auth *url.URL
			p := ultraTestProvider(t, func(r *http.Request) (*http.Response, error) {
				requests++
				if r.Method != "POST" || r.URL.String() != "https://oauth2.googleapis.com/token" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.ParseForm() != nil {
					t.Fatal("bad token request")
				}
				f := r.PostForm
				if f.Get("code") != "4/0Aabc" || f.Get("grant_type") != "authorization_code" || f.Get("client_id") != "app-client" || f.Get("client_secret") != "app-secret" || f.Get("redirect_uri") != auth.Query().Get("redirect_uri") {
					t.Fatal("bad authorization-code form")
				}
				hash := sha256.Sum256([]byte(f.Get("code_verifier")))
				if base64.RawURLEncoding.EncodeToString(hash[:]) != auth.Query().Get("code_challenge") {
					t.Fatal("PKCE mismatch")
				}
				claims, _ := verifyUltraProof(t, r.Header.Get("DPoP"))
				codeHash := sha256.Sum256([]byte("4/0Aabc"))
				if claims.JTI != base64.RawURLEncoding.EncodeToString(codeHash[:]) || claims.Nonce != "" {
					t.Fatal("code exchange DPoP claims")
				}
				return ultraTestResponse(400, `{"error":"invalid_grant"}`, nil), nil
			})
			var events []string
			got, err := p.LoginContext(context.Background(), LoginCallbacks{
				OnAuth: func(i AuthInfo) { auth, _ = url.Parse(i.URL); events = append(events, "auth_url") },
				OnInfo: func(i LoginInfo) {
					events = append(events, "info")
					if len(i.Links) != 1 || i.Links[0] != (LoginLink{Label: "Unpaid Services terms", URL: "https://ai.google.dev/gemini-api/terms#unpaid-services"}) || !strings.Contains(i.Message, "Google may log and review prompts and responses.") {
						t.Fatalf("notice: %+v", i)
					}
				},
				OnPrompt: func(p Prompt) (string, error) {
					events = append(events, "prompt")
					v := auth.Query()
					u, e := url.Parse(v.Get("redirect_uri"))
					if e != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "/oauth2callback" || v.Get("nonce") == "" || v.Get("state") == "" || v.Get("code_challenge_method") != "S256" {
						t.Fatal("bad sign-in URL")
					}
					state := tc.state
					if state == "match" {
						state = v.Get("state")
					}
					raw := p.Placeholder + "?code=4%2F0Aabc"
					if state != "" {
						raw += "&state=" + url.QueryEscape(state)
					}
					return raw, nil
				},
			})
			if got != nil || err == nil || err.Error() != tc.err || requests != tc.requests || !reflect.DeepEqual(events, []string{"auth_url", "info", "prompt"}) {
				t.Fatalf("login: err=%v requests=%d events=%v", err, requests, events)
			}
		})
	}
}

// pi v1.9.1 google-ai-ultra-oauth.test.ts:109–198.
func TestV191UltraRefresh(t *testing.T) {
	const date = "Wed, 25 Nov 2026 12:00:00 GMT"
	serverTime, _ := http.ParseTime(date)
	success := func(nonce string) *http.Response {
		return ultraTestResponse(200, `{"access_token":"new","expires_in":3599}`, http.Header{"Dpop-Nonce": {nonce}})
	}
	failure := func(code, nonce string, clock bool) *http.Response {
		h := make(http.Header)
		if nonce != "" {
			h.Set("DPoP-Nonce", nonce)
		}
		if clock {
			h.Set("Date", date)
		}
		return ultraTestResponse(400, fmt.Sprintf(`{"error":%q}`, code), h)
	}
	for _, tc := range []struct {
		name, initial, nonce, err string
		responses                 []*http.Response
		wantNonces                []string
		clockIndex                int
	}{
		{"clock only", "", "n1", "", []*http.Response{failure("invalid_dpop_proof", "", true), success("n1")}, []string{"", ""}, 1},
		{"nonce then clock", "", "n1", "", []*http.Response{failure("use_dpop_nonce", "n1", true), failure("invalid_dpop_proof", "", true), success("")}, []string{"", "n1", "n1"}, 2},
		{"clock then nonce", "", "n1", "", []*http.Response{failure("invalid_dpop_proof", "", true), failure("use_dpop_nonce", "n1", false), success("")}, []string{"", "", "n1"}, 1},
		{"stale nonce", "n1", "n2", "", []*http.Response{failure("use_dpop_nonce", "n2", false), success("")}, []string{"n1", "n2"}, -1},
		{"revoked grant", "", "", "Run /login to sign in again.", []*http.Response{failure("invalid_grant", "", false)}, []string{""}, -1},
		{"blocked client", "", "", "Run /login to sign in again.", []*http.Response{failure("unauthorized_client", "", false)}, []string{""}, -1},
		{"clock twice", "", "", "Google token refresh failed: 400 invalid_dpop_proof", []*http.Response{failure("invalid_dpop_proof", "", true), failure("invalid_dpop_proof", "", true)}, []string{"", ""}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			d, err := key.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			enc := base64.RawURLEncoding.EncodeToString
			keyJSON := map[string]any{"kty": "EC", "crv": "P-256", "x": enc(key.X.FillBytes(make([]byte, 32))), "y": enc(key.Y.FillBytes(make([]byte, 32))), "d": enc(d)}
			old := &Credentials{Access: "old", Refresh: "refresh-token", Extra: map[string]any{"dpopKey": keyJSON, "dpopNonce": tc.initial}}
			var seen []string
			jtis := map[string]bool{}
			p := ultraTestProvider(t, func(r *http.Request) (*http.Response, error) {
				call := len(seen)
				if call >= len(tc.responses) {
					return nil, fmt.Errorf("unexpected token request %d", call+1)
				}
				if r.ParseForm() != nil || r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != "refresh-token" {
					t.Fatal("wrong refresh form")
				}
				claims, pub := verifyUltraProof(t, r.Header.Get("DPoP"))
				if !pub.Equal(&key.PublicKey) || jtis[claims.JTI] {
					t.Fatal("wrong key or repeated proof ID")
				}
				jtis[claims.JTI] = true
				if tc.clockIndex >= 0 && call >= tc.clockIndex && claims.IAT != serverTime.Unix() {
					t.Fatalf("proof %d used iat %d", call, claims.IAT)
				}
				seen = append(seen, claims.Nonce)
				return tc.responses[call], nil
			})
			got, err := p.RefreshTokenContext(context.Background(), old)
			if !reflect.DeepEqual(seen, tc.wantNonces) {
				t.Fatalf("proof nonces %v, want %v", seen, tc.wantNonces)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) || got != nil {
					t.Fatalf("refresh error=%v", err)
				}
				return
			}
			if err != nil || got == nil || got.Access != "new" || got.Refresh != old.Refresh || got.Expires < time.Now().Add(59*time.Minute).UnixMilli() || got.Extra["dpopNonce"] != tc.nonce || old.Access != "old" || old.Extra["dpopNonce"] != tc.initial {
				t.Fatalf("refresh state incorrect; err=%v", err)
			}
		})
	}
}

func TestV191UltraRuntimeAuthorization(t *testing.T) {
	p := ultraTestProvider(t, func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("unexpected refresh") })
	RegisterProvider(p)
	t.Cleanup(func() { registryMu.Lock(); delete(providers, p.ID()); registryMu.Unlock() })
	credential := &Credentials{Access: "fresh", Expires: time.Now().Add(time.Hour).UnixMilli()}
	runtime, err := RuntimeForProvider(p.ID(), credential)
	if err != nil || runtime == nil || runtime.StreamOptions().Headers["Authorization"] != "Bearer fresh" || len(runtime.Models) != 4 {
		t.Fatalf("Ultra runtime: %v", err)
	}
	for _, m := range runtime.Models {
		if m.Provider != goai.ProviderGoogleAIUltra || m.Api != goai.ApiGoogleInteractions {
			t.Fatal("Ultra runtime contains unrelated model")
		}
	}
}

// Native controls for browser completion, ID-token checks, storage roundtrip,
// the proactive refresh window and failure-page credential isolation.
func TestV191UltraLoopback(t *testing.T) {
	for _, tc := range []struct {
		name, scope, nonce string
		wantStatus         int
	}{
		{"success", ultraQuotaScope, "", 200},
		{"missing scope", "openid", "", 502},
		{"wrong nonce", ultraQuotaScope, "not-ours", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make(chan string, 2)
			nonce := ""
			p := ultraTestProvider(t, func(r *http.Request) (*http.Response, error) {
				if err := r.ParseForm(); err != nil {
					return nil, err
				}
				calls <- r.Header.Get("DPoP")
				if r.PostForm.Get("grant_type") == "refresh_token" {
					if r.PostForm.Get("refresh_token") != "r-fixture" {
						return nil, fmt.Errorf("invalid fixture refresh")
					}
					return ultraTestResponse(200, `{"access_token":"renewed","expires_in":3599}`, http.Header{"Dpop-Nonce": {"saved"}}), nil
				}
				claimNonce := nonce
				if tc.nonce != "" {
					claimNonce = tc.nonce
				}
				claims, _ := json.Marshal(map[string]any{"iss": "https://accounts.google.com", "aud": "app-client", "nonce": claimNonce, "exp": time.Now().Add(time.Hour).Unix()})
				id := "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".fixture"
				body, _ := json.Marshal(map[string]any{"id_token": id, "scope": tc.scope, "access_token": "a-fixture", "refresh_token": "r-fixture", "expires_in": 3599})
				return ultraTestResponse(200, string(body), http.Header{"Dpop-Nonce": {"exchange-only"}}), nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			got, err := p.LoginContext(ctx, LoginCallbacks{OnAuth: func(i AuthInfo) {
				auth, e := url.Parse(i.URL)
				if e != nil {
					t.Fatal(e)
				}
				q := auth.Query()
				nonce = q.Get("nonce")
				callback := q.Get("redirect_uri")
				// A bad state never reaches the exchange, and does not claim the callback.
				bad, e := http.NewRequestWithContext(ctx, "GET", callback+"?state=bad&code=x", nil)
				if e != nil {
					t.Fatal(e)
				}
				wrong, e := http.DefaultClient.Do(bad)
				if e != nil {
					t.Fatal(e)
				}
				wrong.Body.Close()
				if wrong.StatusCode != 400 || len(calls) != 0 {
					t.Fatalf("bad state: status=%d exchanges=%d", wrong.StatusCode, len(calls))
				}
				request, e := http.NewRequestWithContext(ctx, "GET", callback+"?state="+url.QueryEscape(q.Get("state"))+"&code=4%2F0Aabc", nil)
				if e != nil {
					t.Fatal(e)
				}
				r, e := http.DefaultClient.Do(request)
				if e != nil {
					t.Fatal(e)
				}
				defer r.Body.Close()
				page, e := io.ReadAll(r.Body)
				if e != nil || r.StatusCode != tc.wantStatus || strings.Contains(string(page), "a-fixture") || strings.Contains(string(page), "r-fixture") {
					t.Fatalf("unsafe or invalid callback response: %d %v", r.StatusCode, e)
				}
			}})
			if len(calls) != 1 {
				t.Fatalf("exchanges: %d", len(calls))
			}
			_, public := verifyUltraProof(t, <-calls)
			if tc.wantStatus != 200 {
				if got != nil || err == nil {
					t.Fatal("invalid scope or ID token accepted")
				}
				return
			}
			if got == nil || err != nil || got.Access != "a-fixture" || got.Refresh != "r-fixture" || got.Extra["dpopNonce"] != nil {
				t.Fatalf("login success or discarded code nonce missing: %v", err)
			}
			stored, e := json.Marshal(got)
			if e != nil {
				t.Fatal("could not store credential")
			}
			var disk Credentials
			if json.Unmarshal(stored, &disk) != nil {
				t.Fatal("could not restore credential")
			}
			disk.Expires = time.Now().Add(4 * time.Minute).UnixMilli()
			RegisterProvider(p)
			t.Cleanup(func() { registryMu.Lock(); delete(providers, p.ID()); registryMu.Unlock() })
			next, access, e := GetAPIKeyWithContext(ctx, p.ID(), &disk)
			if e != nil || access != "renewed" || next.Refresh != "r-fixture" || next.Extra["dpopNonce"] != "saved" || len(calls) != 1 {
				t.Fatalf("restored credential did not refresh: %v", e)
			}
			_, refreshedPublic := verifyUltraProof(t, <-calls)
			if !refreshedPublic.Equal(public) {
				t.Fatal("DPoP key changed on refresh")
			}
		})
	}
}

func TestV191UltraRedactionAndCancel(t *testing.T) {
	t.Run("token error redaction", func(t *testing.T) {
		p := ultraTestProvider(t, func(r *http.Request) (*http.Response, error) {
			proof := r.Header.Get("DPoP")
			return ultraTestResponse(400, fmt.Sprintf(`{"error":"invalid_grant","error_description":%q}`, "app-secret 4/0Aabc "+proof), nil), nil
		})
		var query url.Values
		_, err := p.Login(LoginCallbacks{OnAuth: func(info AuthInfo) { u, _ := url.Parse(info.URL); query = u.Query() }, OnPrompt: func(p Prompt) (string, error) {
			return p.Placeholder + "?state=" + url.QueryEscape(query.Get("state")) + "&code=4%2F0Aabc", nil
		}})
		if err == nil || err.Error() != "Google sign-in failed: 400 invalid_grant [redacted] [redacted] [redacted]" {
			t.Fatalf("token error was not correctly redacted")
		}
	})
	t.Run("cancel context prompt", func(t *testing.T) {
		p := ultraTestProvider(t, func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("unexpected token request") })
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var done bool
		_, err := p.LoginContext(ctx, LoginCallbacks{OnPromptContext: func(promptCtx context.Context, _ Prompt) (string, error) {
			cancel()
			<-promptCtx.Done()
			done = true
			return "", promptCtx.Err()
		}})
		if err == nil || !done {
			t.Fatal("context prompt outlived login")
		}
	})
}

func TestV191UltraLoginLabels(t *testing.T) {
	p, err := NewGoogleAIUltraProvider("app-client", "app-secret")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "Google AI Ultra plan" || !p.IsSubscription() || p.LoginLabel() != "Sign in with Google (AI Ultra)" || p.SignedInLabel() != "Google AI Ultra plan connected" {
		t.Fatal("incorrect Ultra provider labels")
	}
}
