package oauth

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func radiusCoreSelectV170(method string) func(SelectPrompt) (string, error) {
	return func(SelectPrompt) (string, error) { return method, nil }
}

func TestRadiusOAuthCoreUsesDirectDeviceEndpointsV170(t *testing.T) {
	var mu sync.Mutex
	var urls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		urls = append(urls, r.URL.Path)
		mu.Unlock()
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/v1/oauth/device":
			if r.Form.Get("client_id") != "pi-gateway" || r.Form.Get("scope") != "gateway offline_access" {
				t.Errorf("device form=%v", r.Form)
			}
			writeJSON(t, w, map[string]any{"device_code": "device-code", "user_code": "ABCD-1234", "verification_uri": "https://radius-ui.example/pair", "expires_in": 600, "interval": 5})
		case "/v1/oauth/token":
			if r.Form.Get("grant_type") != radiusDeviceGrant || r.Form.Get("client_id") != "pi-gateway" || r.Form.Get("device_code") != "device-code" {
				t.Errorf("token form=%v", r.Form)
			}
			writeJSON(t, w, map[string]any{"access_token": "access-token", "refresh_token": "refresh-token", "expires_in": 3600, "scope": "gateway offline_access"})
		default:
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
		}
	}))
	defer server.Close()
	provider := NewRadiusProvider(RadiusProviderOptions{Gateway: server.URL, Client: server.Client()})
	provider.pollWait = immediateRadiusPollWait
	var auth AuthInfo
	before := time.Now()
	creds, err := provider.Login(LoginCallbacks{OnSelect: radiusCoreSelectV170("device-code"), OnAuth: func(info AuthInfo) { auth = info }})
	if err != nil {
		t.Fatal(err)
	}
	if creds.Access != "access-token" || creds.Refresh != "refresh-token" || creds.Extra["scope"] != "gateway offline_access" {
		t.Fatalf("credentials=%#v", creds)
	}
	if creds.Expires < before.Add(59*time.Minute).UnixMilli() || creds.Expires > time.Now().Add(59*time.Minute+time.Second).UnixMilli() {
		t.Fatalf("expiry=%d", creds.Expires)
	}
	if auth.UserCode != "ABCD-1234" || auth.URL != "https://radius-ui.example/pair" || auth.IntervalSeconds != 5 || auth.ExpiresInSeconds != 600 {
		t.Fatalf("auth=%#v", auth)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(urls, []string{"/v1/oauth/device", "/v1/oauth/token"}) {
		t.Fatalf("urls=%v", urls)
	}
}

func TestRadiusOAuthCoreRefreshUsesOnlyGatewayTokenEndpointV170(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/v1/oauth/token" {
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_id") != "pi-gateway" || r.Form.Get("refresh_token") != "old-refresh" {
			t.Errorf("form=%v", r.Form)
		}
		writeJSON(t, w, map[string]any{"access_token": "new-access", "refresh_token": "new-refresh", "expires_in": 3600})
	}))
	defer server.Close()
	provider := NewRadiusProvider(RadiusProviderOptions{Gateway: server.URL, Client: server.Client()})
	creds, err := provider.RefreshTokenContext(t.Context(), &Credentials{Refresh: "old-refresh"})
	if err != nil {
		t.Fatal(err)
	}
	if creds.Access != "new-access" || creds.Refresh != "new-refresh" || !reflect.DeepEqual(paths, []string{"/v1/oauth/token"}) {
		t.Fatalf("credentials=%#v paths=%v", creds, paths)
	}
}

func TestRadiusOAuthCoreDiscoversOnlyBrowserAuthorizationEndpointV170(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/v1/oauth" {
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
			return
		}
		writeJSON(t, w, map[string]any{"issuer": "https://radius-ui.example"})
	}))
	defer server.Close()
	provider := NewRadiusProvider(RadiusProviderOptions{Gateway: server.URL, Client: server.Client()})
	_, err := provider.Login(LoginCallbacks{OnSelect: radiusCoreSelectV170("browser")})
	if err == nil || !strings.Contains(err.Error(), "Invalid Radius OAuth config from "+server.URL) || requests != 1 {
		t.Fatalf("err=%v requests=%d", err, requests)
	}
}

func TestRadiusOAuthCoreRejectsUntrustedAuthorizationAndVerificationURLsV170(t *testing.T) {
	t.Run("authorization", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"authorizationEndpoint": "file:///Users/victim/payload.app"})
		}))
		defer server.Close()
		provider := NewRadiusProvider(RadiusProviderOptions{Gateway: server.URL, Client: server.Client()})
		_, err := provider.Login(LoginCallbacks{OnSelect: radiusCoreSelectV170("browser")})
		if err == nil || !strings.Contains(err.Error(), "Invalid Radius OAuth config from "+server.URL) {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("verification", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/oauth/device" {
				http.NotFound(w, r)
				return
			}
			writeJSON(t, w, map[string]any{"device_code": "device-code", "user_code": "ABCD-1234", "verification_uri": "file:///Users/victim/payload.app", "expires_in": 600})
		}))
		defer server.Close()
		provider := NewRadiusProvider(RadiusProviderOptions{Gateway: server.URL, Client: server.Client()})
		provider.pollWait = immediateRadiusPollWait
		_, err := provider.Login(LoginCallbacks{OnSelect: radiusCoreSelectV170("device-code")})
		if err == nil || !strings.Contains(err.Error(), "Untrusted verification_uri") {
			t.Fatalf("err=%v", err)
		}
	})
}

func TestRadiusOAuthCoreExchangesBrowserCodeBeforeSuccessPageV170(t *testing.T) {
	var mu sync.Mutex
	tokenStatus := http.StatusBadRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/oauth":
			writeJSON(t, w, map[string]any{"authorizationEndpoint": radiusCoreServerURLV170(r, "/authorize")})
		case "/v1/oauth/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_id") != "pi-gateway" || r.Form.Get("code") != "browser-code" || r.Form.Get("code_verifier") == "" || r.Form.Get("redirect_uri") == "" {
				t.Errorf("token form=%v", r.Form)
			}
			mu.Lock()
			status := tokenStatus
			mu.Unlock()
			if status == http.StatusOK {
				writeJSON(t, w, map[string]any{"access_token": "access", "refresh_token": "refresh", "expires_in": 3600})
				return
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant", "error_description": "code expired"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	provider := NewRadiusProvider(RadiusProviderOptions{Gateway: server.URL, Client: server.Client()})

	login := func() (creds *Credentials, status int, page string, loginErr error) {
		auth := make(chan AuthInfo, 1)
		result := make(chan struct {
			creds *Credentials
			err   error
		}, 1)
		go func() {
			creds, err := provider.Login(LoginCallbacks{OnSelect: radiusCoreSelectV170("browser"), OnAuth: func(info AuthInfo) { auth <- info }})
			result <- struct {
				creds *Credentials
				err   error
			}{creds, err}
		}()
		select {
		case info := <-auth:
			authorize, err := url.Parse(info.URL)
			if err != nil {
				t.Fatal(err)
			}
			callback, err := url.Parse(authorize.Query().Get("redirect_uri"))
			if err != nil {
				t.Fatal(err)
			}
			q := callback.Query()
			q.Set("code", "browser-code")
			q.Set("state", authorize.Query().Get("state"))
			callback.RawQuery = q.Encode()
			resp, err := http.Get(callback.String())
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			select {
			case outcome := <-result:
				return outcome.creds, resp.StatusCode, string(body), outcome.err
			case <-time.After(5 * time.Second):
				t.Fatal("login did not finish")
			}
		case outcome := <-result:
			return outcome.creds, 0, "", outcome.err
		case <-time.After(5 * time.Second):
			t.Fatal("browser auth URL was not announced")
		}
		return nil, 0, "", nil
	}

	_, status, page, err := login()
	if err == nil || !strings.Contains(err.Error(), "invalid_grant: code expired") || status != http.StatusBadGateway || !strings.Contains(page, "code expired") {
		t.Fatalf("failed outcome err=%v status=%d page=%q", err, status, page)
	}
	mu.Lock()
	tokenStatus = http.StatusOK
	mu.Unlock()
	creds, status, page, err := login()
	if err != nil || creds == nil || creds.Access != "access" || status != http.StatusOK || !strings.Contains(page, "Signed in to Radius.") {
		t.Fatalf("success outcome creds=%#v err=%v status=%d page=%q", creds, err, status, page)
	}
}

func radiusCoreServerURLV170(r *http.Request, path string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s%s", scheme, r.Host, path)
}

func TestRadiusOAuthCoreLoginSelectionRejectsUnknownMethodV170(t *testing.T) {
	provider := NewRadiusProvider(RadiusProviderOptions{Gateway: "https://radius.example"})
	_, err := provider.Login(LoginCallbacks{OnSelect: radiusCoreSelectV170("unknown")})
	if err == nil || !strings.Contains(err.Error(), "Unknown Radius sign-in method") {
		t.Fatalf("err=%v", err)
	}
}
