package oauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

type callbackAcceptWitness struct {
	net.Listener
	accepted chan struct{}
}

func (l callbackAcceptWitness) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err == nil {
		select {
		case l.accepted <- struct{}{}:
		default:
		}
	}
	return conn, err
}

// pi v1.8.0 oauth-callback-server.test.ts #12724: closing a successful
// login must send its page, disconnect a spare browser socket and free the port.
func TestOAuthCallbackClosesBrowserPreconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	accepted := make(chan struct{}, 1)
	first, err := startOAuthCallbackServer(ctx, oauthCallbackOptions{
		ProviderName: "Example", State: "state-1", Host: "127.0.0.1", Path: "/callback",
		Listen: func(network, address string) (net.Listener, error) {
			listener, err := net.Listen(network, address)
			if err != nil {
				return nil, err
			}
			return callbackAcceptWitness{listener, accepted}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	parsed, err := url.Parse(first.RedirectURI)
	if err != nil {
		t.Fatal(err)
	}
	spare, err := (&net.Dialer{}).DialContext(ctx, "tcp", parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer spare.Close()
	select {
	case <-accepted:
	case <-ctx.Done():
		t.Fatal("server did not accept the unused connection")
	}
	finished := make(chan error, 1)
	go func() {
		callback, err := first.Wait()
		if err == nil && callback.Query().Get("code") != "first" {
			err = fmt.Errorf("first callback code = %q", callback.Query().Get("code"))
		}
		finished <- errors.Join(err, first.Close())
	}()

	transport := &http.Transport{DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	readPage := func(server *oauthCallbackServer, query string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.RedirectURI+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		page, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(page), "Signed in to Example.") {
			t.Fatalf("callback did not deliver success page: status=%d err=%v", response.StatusCode, err)
		}
	}
	readPage(first, "?code=first&state=state-1")
	select {
	case err = <-finished:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err != nil {
		t.Errorf("close after successful callback: %v", err)
	}
	deadline, _ := ctx.Deadline()
	if err := spare.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	n, err := spare.Read(one[:])
	if n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("spare connection read = %d, %v; want EOF", n, err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	second, err := startOAuthCallbackServer(ctx, oauthCallbackOptions{
		ProviderName: "Example", State: "state-2", Host: "127.0.0.1", Port: port, Path: "/callback",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	readPage(second, "?code=second&state=state-2")
	callback, err := second.Wait()
	if err != nil || callback.Query().Get("code") != "second" {
		t.Fatalf("second callback = %v, %v", callback, err)
	}
}
