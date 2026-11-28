// HTTP retry logic with exponential backoff, jitter, and configurable limits.
package goai

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	retryutil "github.com/rcarmo/go-ai/internal/retry"
)

// RetryConfig controls retry behavior with exponential backoff.
//
// Backoff formula: delay = min(InitialDelay * BackoffMultiplier^attempt * jitter, MaxDelay)
// where jitter is uniformly distributed in [1-JitterFraction, 1+JitterFraction].
type RetryConfig struct {
	MaxRetries        int                                                // max retry attempts (default: 3). 0 disables retries.
	InitialDelay      time.Duration                                      // base delay before first retry (default: 1s)
	MaxDelay          time.Duration                                      // cap on computed backoff (default: 60s)
	BackoffMultiplier float64                                            // exponential base (default: 2.0). 1.0 = constant interval.
	JitterFraction    float64                                            // jitter range as fraction (default: 0.25 = ±25%). 0 = none.
	MaxRetryDelayMs   int                                                // cap on server Retry-After delay. 0 = no cap. (default: 60000)
	ConnectTimeout    time.Duration                                      // TCP connection timeout (default: 30s)
	RequestTimeout    time.Duration                                      // full request timeout (default: 10m)
	RetryableStatuses []int                                              // override retryable codes (default: [429,500,502,503,504])
	OnRetry           func(attempt int, delay time.Duration, status int) // called before each retry
	ProxyEnv          ProviderEnv                                        // provider-scoped proxy environment overrides
}

// DefaultRetryConfig returns production-ready defaults.
func DefaultRetryConfig() RetryConfig {
	return RetryConfig{
		MaxRetries:        3,
		InitialDelay:      time.Second,
		MaxDelay:          60 * time.Second,
		BackoffMultiplier: 2.0,
		JitterFraction:    0.25,
		MaxRetryDelayMs:   60000,
		ConnectTimeout:    30 * time.Second,
		RequestTimeout:    10 * time.Minute,
	}
}

// NoRetryConfig returns a config that disables retries entirely.
func NoRetryConfig() RetryConfig {
	return RetryConfig{
		MaxRetries:     0,
		ConnectTimeout: 30 * time.Second,
		RequestTimeout: 10 * time.Minute,
	}
}

func (cfg *RetryConfig) applyDefaults() {
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.InitialDelay <= 0 {
		cfg.InitialDelay = time.Second
	}
	if cfg.MaxDelay <= 0 {
		cfg.MaxDelay = 60 * time.Second
	}
	if cfg.BackoffMultiplier <= 0 {
		cfg.BackoffMultiplier = 2.0
	}
	if cfg.JitterFraction < 0 {
		cfg.JitterFraction = 0
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 30 * time.Second
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 10 * time.Minute
	}
}

// NewHTTPClient creates an http.Client with the timeout settings from this config.
func (cfg *RetryConfig) NewHTTPClient() *http.Client {
	cfg.applyDefaults()
	transport := &http.Transport{}
	if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = defaultTransport.Clone()
	}
	transport.Proxy = proxyFromProviderEnvironment(cfg.ProxyEnv)
	transport.DialContext = (&net.Dialer{Timeout: cfg.ConnectTimeout}).DialContext
	transport.TLSHandshakeTimeout = cfg.ConnectTimeout
	transport.ResponseHeaderTimeout = cfg.ConnectTimeout
	return &http.Client{
		Timeout:   cfg.RequestTimeout,
		Transport: transport,
	}
}

// RetryConfigFromOptions resolves per-request retry behavior from StreamOptions.
//
// By default, requests do not retry unless RetryConfig is provided or legacy
// MaxRetryDelayMs is set.
const UnsupportedProxyProtocolMessage = "Unsupported proxy protocol. SOCKS and PAC proxy URLs are not supported; use an HTTP or HTTPS proxy URL."

func proxyFromProviderEnvironment(env ProviderEnv) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil || req.URL.Host == "" {
			return nil, fmt.Errorf("nil proxy target request")
		}
		if !shouldProxyTarget(req.URL, env) {
			return nil, nil
		}
		proxy := providerProxyEnv(strings.ToLower(req.URL.Scheme)+"_proxy", env)
		if proxy == "" {
			proxy = providerProxyEnv("all_proxy", env)
		}
		if proxy == "" {
			return nil, nil
		}
		if !strings.Contains(proxy, "://") {
			proxy = req.URL.Scheme + "://" + proxy
		}
		parsed, err := url.Parse(proxy)
		if err != nil {
			//lint:ignore ST1005 Preserve the pinned upstream diagnostic.
			return nil, fmt.Errorf("Invalid proxy URL %q: %w", proxy, err)
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return nil, fmt.Errorf("%s Got %s", UnsupportedProxyProtocolMessage, parsed.Scheme)
		}
		return parsed, nil
	}
}

func shouldProxyTarget(target *url.URL, env ProviderEnv) bool {
	noProxy := strings.ToLower(providerProxyEnv("no_proxy", env))
	if noProxy == "*" {
		return false
	}
	host := strings.Trim(strings.ToLower(target.Hostname()), "[]")
	port := proxyTargetPort(target)
	for _, raw := range strings.FieldsFunc(noProxy, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		entryHost, entryPort := parseNoProxyEntry(raw)
		if entryPort != 0 && entryPort != port {
			continue
		}
		entryHost = strings.TrimLeft(entryHost, "*.")
		entryHost = strings.Trim(entryHost, "[]")
		if entryHost != "" && (host == entryHost || strings.HasSuffix(host, "."+entryHost)) {
			return false
		}
	}
	return true
}

func parseNoProxyEntry(value string) (string, int) {
	value = strings.ToLower(strings.TrimSpace(value))
	if strings.HasPrefix(value, "[") {
		if end := strings.IndexByte(value, ']'); end >= 0 {
			host := value[1:end]
			rest := value[end+1:]
			if strings.HasPrefix(rest, ":") {
				port, _ := strconv.Atoi(rest[1:])
				return host, port
			}
			return host, 0
		}
	}
	if strings.Count(value, ":") > 1 {
		return value, 0
	}
	if colon := strings.LastIndexByte(value, ':'); colon >= 0 {
		if port, err := strconv.Atoi(value[colon+1:]); err == nil {
			return value[:colon], port
		}
	}
	return value, 0
}

func proxyTargetPort(target *url.URL) int {
	if port, err := strconv.Atoi(target.Port()); err == nil {
		return port
	}
	return map[string]int{"ftp": 21, "gopher": 70, "http": 80, "https": 443, "ws": 80, "wss": 443}[target.Scheme]
}

func providerProxyEnv(name string, env ProviderEnv) string {
	lower, upper := strings.ToLower(name), strings.ToUpper(name)
	if env != nil {
		if value := env[lower]; value != "" {
			return value
		}
		if value := env[upper]; value != "" {
			return value
		}
	}
	if value := os.Getenv(lower); value != "" {
		return value
	}
	return os.Getenv(upper)
}

func RetryConfigFromOptions(opts *StreamOptions) RetryConfig {
	if opts == nil {
		return NoRetryConfig()
	}
	if opts.RetryConfig != nil {
		cfg := *opts.RetryConfig
		cfg.ProxyEnv = opts.Env
		if opts.MaxRetryDelayMs != nil && cfg.MaxRetryDelayMs == 0 {
			cfg.MaxRetryDelayMs = *opts.MaxRetryDelayMs
		}
		return cfg
	}
	if opts.MaxRetryDelayMs != nil {
		cfg := DefaultRetryConfig()
		cfg.ProxyEnv = opts.Env
		cfg.MaxRetryDelayMs = *opts.MaxRetryDelayMs
		return cfg
	}
	cfg := NoRetryConfig()
	cfg.ProxyEnv = opts.Env
	return cfg
}

// boundedRetryCap converts a positive millisecond cap without duration wrap.
// Nonpositive values disable the cap; unrepresentably large caps saturate.
func boundedRetryCap(ms int) time.Duration {
	if ms <= 0 {
		return 0
	}
	if int64(ms) > math.MaxInt64/int64(time.Millisecond) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ms) * time.Millisecond
}

// DoWithRetry executes an HTTP request with retry logic.
//
// If all retries are exhausted on HTTP status responses, the final response is
// returned with a nil error so callers can inspect the provider error payload;
// callers remain responsible for closing resp.Body. Network/setup failures are
// returned as errors.
func DoWithRetry(ctx context.Context, client *http.Client, req *http.Request, cfg RetryConfig) (*http.Response, error) {
	cfg.applyDefaults()
	if client == nil {
		client = cfg.NewHTTPClient()
	}
	if req == nil {
		return nil, fmt.Errorf("nil request")
	}
	if req.Body != nil && req.GetBody == nil && cfg.MaxRetries > 0 {
		return nil, fmt.Errorf("retry requires request.GetBody for replayable request body")
	}

	var lastErr error
	for attempt := 0; attempt <= cfg.MaxRetries; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		attemptReq := req.Clone(ctx)
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, fmt.Errorf("clone request body: %w", err)
			}
			attemptReq.Body = body
		}

		resp, err := client.Do(attemptReq)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt < cfg.MaxRetries {
				delay := retryutil.ComputeBackoff(attempt, cfg.InitialDelay, cfg.MaxDelay, cfg.BackoffMultiplier, cfg.JitterFraction)
				logWarn("network error, retrying", "attempt", attempt+1, "maxRetries", cfg.MaxRetries, "delay", delay, "error", err)
				if cfg.OnRetry != nil {
					cfg.OnRetry(attempt, delay, 0)
				}
				sleep(ctx, delay)
				continue
			}
			logWarn("max retries exceeded", "kind", "network", "maxRetries", cfg.MaxRetries, "error", lastErr)
			return nil, fmt.Errorf("max retries exceeded (network): %w", lastErr)
		}

		if !cfg.isRetryable(resp.StatusCode) {
			return resp, nil
		}

		delay := retryutil.ParseRetryAfter(resp.Header)
		if delay <= 0 {
			delay = retryutil.ComputeBackoff(attempt, cfg.InitialDelay, cfg.MaxDelay, cfg.BackoffMultiplier, cfg.JitterFraction)
		}

		logWarn("retryable HTTP status", "status", resp.StatusCode, "attempt", attempt+1, "maxRetries", cfg.MaxRetries, "delay", delay)

		if cfg.MaxRetryDelayMs > 0 && delay > boundedRetryCap(cfg.MaxRetryDelayMs) {
			logWarn("retry delay exceeds cap", "status", resp.StatusCode, "delay", delay, "capMs", cfg.MaxRetryDelayMs)
			resp.Body.Close()
			return nil, fmt.Errorf("server requested retry delay of %v exceeds cap of %dms (HTTP %d)",
				delay, cfg.MaxRetryDelayMs, resp.StatusCode)
		}

		lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		if attempt < cfg.MaxRetries {
			resp.Body.Close()
			if cfg.OnRetry != nil {
				cfg.OnRetry(attempt, delay, resp.StatusCode)
			}
			sleep(ctx, delay)
			continue
		}

		logWarn("max retries exhausted; returning final response", "status", resp.StatusCode, "maxRetries", cfg.MaxRetries)
		return resp, nil
	}

	// Defensive fallback for future loop changes; current HTTP status paths
	// return either a non-retryable response or the final retryable response.
	logWarn("max retries exceeded", "kind", "http", "maxRetries", cfg.MaxRetries, "error", lastErr)
	return nil, fmt.Errorf("max retries exceeded: %w", lastErr)
}

func (cfg *RetryConfig) isRetryable(code int) bool {
	if cfg.RetryableStatuses != nil {
		for _, s := range cfg.RetryableStatuses {
			if s == code {
				return true
			}
		}
		return false
	}
	return retryutil.IsRetryableStatus(code)
}

func sleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}
