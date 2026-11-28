package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type openRouterParityTransport func(*http.Request) (*http.Response, error)

func (f openRouterParityTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func openRouterParityJSON(status int, body any) *http.Response {
	payload, _ := json.Marshal(body)
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(payload)))}
}

func openRouterParityCallback(t *testing.T, authURL string) string {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	callback := u.Query().Get("callback_url")
	if callback == "" {
		t.Fatal("OpenRouter authorization URL omitted callback_url")
	}
	return callback
}

func TestSourceV170OpenRouterOAuthLoopbackPKCE(t *testing.T) {
	var body map[string]string
	var exchanges int
	client := &http.Client{Transport: openRouterParityTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != openRouterTokenURL {
			t.Errorf("token URL = %q", req.URL)
		}
		exchanges++
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		return openRouterParityJSON(http.StatusOK, map[string]string{"key": "sk-or-test"}), nil
	})}
	provider := NewOpenRouterProvider(client)
	var authURL string
	callbackResponse := make(chan *http.Response, 1)
	creds, err := provider.LoginContext(t.Context(), LoginCallbacks{
		OnAuth: func(info AuthInfo) {
			authURL = info.URL
			callback, _ := url.Parse(openRouterParityCallback(t, info.URL))
			query := callback.Query()
			query.Set("code", "authorization-code")
			callback.RawQuery = query.Encode()
			go func() {
				response, getErr := http.Get(callback.String())
				if getErr != nil {
					callbackResponse <- nil
					return
				}
				callbackResponse <- response
			}()
		},
		OnPromptContext: func(ctx context.Context, _ Prompt) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	response := <-callbackResponse
	if response == nil {
		t.Fatal("loopback callback request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || exchanges != 1 {
		t.Fatalf("callback status=%d exchanges=%d", response.StatusCode, exchanges)
	}
	if creds.Access != "sk-or-test" || creds.Refresh != "" || creds.Expires != 9_007_199_254_740_991 {
		t.Fatalf("credentials=%#v", creds)
	}
	authorize, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	if authorize.Scheme != "https" || authorize.Host != "openrouter.ai" || authorize.Path != "/auth" || authorize.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("authorization URL=%q", authURL)
	}
	callback, _ := url.Parse(openRouterParityCallback(t, authURL))
	if callback.Hostname() != "127.0.0.1" || !strings.HasPrefix(callback.Path, "/oauth/callback/") {
		t.Fatalf("callback URL=%q", callback)
	}
	if body["code"] != "authorization-code" || body["code_challenge_method"] != "S256" || body["code_verifier"] == "" {
		t.Fatalf("exchange body=%#v", body)
	}
	digest := sha256.Sum256([]byte(body["code_verifier"]))
	if authorize.Query().Get("code_challenge") != base64.RawURLEncoding.EncodeToString(digest[:]) {
		t.Fatal("PKCE challenge does not match verifier")
	}
}

func TestSourceV170OpenRouterOAuthFailuresAndSingleClaim(t *testing.T) {
	t.Run("callback exchange failure reaches page and login", func(t *testing.T) {
		client := &http.Client{Transport: openRouterParityTransport(func(*http.Request) (*http.Response, error) {
			return openRouterParityJSON(http.StatusForbidden, map[string]any{"error": map[string]string{"message": "invalid code"}}), nil
		})}
		provider := NewOpenRouterProvider(client)
		callbackResponse := make(chan int, 1)
		_, err := provider.LoginContext(t.Context(), LoginCallbacks{
			OnAuth: func(info AuthInfo) {
				callback := openRouterParityCallback(t, info.URL) + "?code=bad-code"
				go func() {
					response, getErr := http.Get(callback)
					if getErr != nil {
						callbackResponse <- 0
						return
					}
					defer response.Body.Close()
					callbackResponse <- response.StatusCode
				}()
			},
			OnPromptContext: func(ctx context.Context, _ Prompt) (string, error) { <-ctx.Done(); return "", ctx.Err() },
		})
		if err == nil || !strings.Contains(err.Error(), "OpenRouter OAuth key exchange failed (HTTP 403): invalid code") {
			t.Fatalf("login error=%v", err)
		}
		if status := <-callbackResponse; status != http.StatusBadGateway {
			t.Fatalf("callback status=%d", status)
		}
	})

	t.Run("one callback claim", func(t *testing.T) {
		var exchanges int
		entered := make(chan struct{})
		release := make(chan struct{})
		client := &http.Client{Transport: openRouterParityTransport(func(*http.Request) (*http.Response, error) {
			exchanges++
			close(entered)
			<-release
			return openRouterParityJSON(http.StatusOK, map[string]string{"key": "sk-or-test"}), nil
		})}
		provider := NewOpenRouterProvider(client)
		var first chan int
		creds, err := provider.LoginContext(t.Context(), LoginCallbacks{
			OnAuth: func(info AuthInfo) {
				callback := openRouterParityCallback(t, info.URL) + "?code=once"
				first = make(chan int, 1)
				go func() {
					response, getErr := http.Get(callback)
					if getErr != nil {
						first <- 0
						return
					}
					defer response.Body.Close()
					first <- response.StatusCode
				}()
				<-entered
				second, getErr := http.Get(callback)
				if getErr != nil {
					t.Errorf("second callback request failed: %v", getErr)
				} else {
					second.Body.Close()
					if second.StatusCode != http.StatusConflict {
						t.Errorf("second callback status=%d", second.StatusCode)
					}
				}
				close(release)
			},
			OnPromptContext: func(ctx context.Context, _ Prompt) (string, error) { <-ctx.Done(); return "", ctx.Err() },
		})
		if err != nil || creds.Access != "sk-or-test" {
			t.Fatalf("credentials=%#v err=%v", creds, err)
		}
		if status := <-first; status != http.StatusOK || exchanges != 1 {
			t.Fatalf("first status=%d exchanges=%d", status, exchanges)
		}
	})

	for _, tc := range []struct {
		name   string
		body   any
		status int
		want   string
	}{
		{"missing key", map[string]string{"user_id": "user-1"}, http.StatusOK, `OpenRouter OAuth response carries no key`},
		{"invalid JSON", "not-json", http.StatusOK, `OpenRouter OAuth returned invalid JSON`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := NewOpenRouterProvider(&http.Client{Transport: openRouterParityTransport(func(*http.Request) (*http.Response, error) {
				if tc.name == "invalid JSON" {
					return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("not-json"))}, nil
				}
				return openRouterParityJSON(tc.status, tc.body), nil
			})})
			_, err := provider.LoginContext(t.Context(), LoginCallbacks{OnPromptContext: func(context.Context, Prompt) (string, error) { return "manual-code", nil }})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestSourceV170OpenRouterOAuthManualAndCancellation(t *testing.T) {
	for _, mode := range []string{"redirect", "bare", "empty", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			var exchanges int
			provider := NewOpenRouterProvider(&http.Client{Transport: openRouterParityTransport(func(req *http.Request) (*http.Response, error) {
				exchanges++
				var body map[string]string
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					return nil, err
				}
				if body["code"] != "manual-code" {
					t.Errorf("manual exchange code=%q", body["code"])
				}
				return openRouterParityJSON(http.StatusOK, map[string]string{"key": "sk-or-manual"}), nil
			})})
			ctx, cancel := context.WithCancel(t.Context())
			var callback string
			callbacks := LoginCallbacks{
				OnAuth: func(info AuthInfo) { callback = openRouterParityCallback(t, info.URL) },
				OnPromptContext: func(promptCtx context.Context, _ Prompt) (string, error) {
					switch mode {
					case "redirect":
						return callback + "?code=manual-code", nil
					case "bare":
						return "  manual-code  ", nil
					case "empty":
						return "   ", nil
					default:
						cancel()
						<-promptCtx.Done()
						return "", errors.New("Login cancelled")
					}
				},
			}
			creds, err := provider.LoginContext(ctx, callbacks)
			if mode == "redirect" || mode == "bare" {
				if err != nil || creds.Access != "sk-or-manual" || exchanges != 1 {
					t.Fatalf("credentials=%#v err=%v exchanges=%d", creds, err, exchanges)
				}
				if mode == "redirect" {
					if response, getErr := http.Get(callback); getErr == nil {
						response.Body.Close()
						t.Fatal("callback server remained open after manual login")
					}
				}
				return
			}
			if err == nil {
				t.Fatal("manual failure unexpectedly succeeded")
			}
			if mode == "empty" && !strings.Contains(err.Error(), "Missing authorization code") {
				t.Fatalf("empty input error=%v", err)
			}
			if exchanges != 0 {
				t.Fatalf("failed manual login exchanged %d codes", exchanges)
			}
		})
	}

	t.Run("already cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		provider := NewOpenRouterProvider(nil)
		called := false
		_, err := provider.LoginContext(ctx, LoginCallbacks{OnAuth: func(AuthInfo) { called = true }})
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "cancel") || called {
			t.Fatalf("error=%v OnAuth=%v", err, called)
		}
	})

	t.Run("configured callback host", func(t *testing.T) {
		t.Setenv("PI_OAUTH_CALLBACK_HOST", "localhost")
		ctx, cancel := context.WithCancel(t.Context())
		provider := NewOpenRouterProvider(nil)
		_, err := provider.LoginContext(ctx, LoginCallbacks{
			OnAuth: func(info AuthInfo) {
				callback, _ := url.Parse(openRouterParityCallback(t, info.URL))
				if callback.Hostname() != "localhost" {
					t.Errorf("callback hostname=%q", callback.Hostname())
				}
				cancel()
			},
			OnPromptContext: func(promptCtx context.Context, _ Prompt) (string, error) {
				<-promptCtx.Done()
				return "", promptCtx.Err()
			},
		})
		if err == nil {
			t.Fatal("cancelled host test unexpectedly succeeded")
		}
	})
}

func TestSourceV170OpenRouterOAuthProviderRegistration(t *testing.T) {
	provider := GetProvider("openrouter")
	if provider == nil || provider.GetAPIKey(&Credentials{Access: "stored"}) != "stored" {
		t.Fatal("OpenRouter OAuth key provider is unavailable")
	}
}

func TestSourceV170OpenRouterOAuthCancellationDoesNotLeakPrompt(t *testing.T) {
	var mu sync.Mutex
	finished := false
	provider := NewOpenRouterProvider(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := provider.LoginContext(ctx, LoginCallbacks{
		OnPromptContext: func(promptCtx context.Context, _ Prompt) (string, error) {
			<-promptCtx.Done()
			mu.Lock()
			finished = true
			mu.Unlock()
			return "", promptCtx.Err()
		},
	})
	if err == nil {
		t.Fatal("timed out login unexpectedly succeeded")
	}
	mu.Lock()
	defer mu.Unlock()
	if !finished {
		t.Fatal("cancellable prompt did not finish before login returned")
	}
}
