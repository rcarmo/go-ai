package googleinteractions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	goai "github.com/rcarmo/go-ai"
)

func init() {
	goai.RegisterApi(&goai.ApiProvider{Api: goai.ApiGoogleInteractions, Stream: stream, StreamSimple: streamSimple})
}

func stream(ctx context.Context, model *goai.Model, conv *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	return startStream(ctx, model, conv, opts, false)
}

func streamSimple(ctx context.Context, model *goai.Model, conv *goai.Context, opts *goai.StreamOptions) <-chan goai.Event {
	return startStream(ctx, model, conv, opts, true)
}

func startStream(ctx context.Context, model *goai.Model, conv *goai.Context, opts *goai.StreamOptions, simple bool) <-chan goai.Event {
	events := make(chan goai.Event, 16)
	send := goai.NewAssistantEventSender(events)
	go func() {
		defer close(events)
		if opts == nil {
			opts = &goai.StreamOptions{}
		}
		msg := &goai.Message{Role: goai.RoleAssistant, Api: model.Api, Provider: model.Provider, Model: model.ID, Content: []goai.ContentBlock{}, Usage: &goai.Usage{}, Timestamp: time.Now().UnixMilli(), StopReason: "pending"}
		headers := make(http.Header)
		goai.ApplyHeaders(headers, goai.RequestIdentityHeaders(model, opts))
		headers.Set("Accept", "text/event-stream")
		headers.Set("Content-Type", "application/json")
		goai.ApplyHeaders(headers, opts.Headers)
		goai.SuppressHeaders(headers, opts.SuppressHeaders)
		err := run(ctx, model, conv, opts, simple, headers, msg, send)
		if ctx.Err() != nil {
			msg.StopReason = goai.StopReasonAborted
			err = ctx.Err()
		}
		if err != nil {
			if msg.StopReason != goai.StopReasonAborted {
				msg.StopReason = goai.StopReasonError
			}
			authorization := headers.Get("Authorization")
			msg.ErrorMessage = redactAuthorization(goai.FormatProviderError(goai.NormalizeProviderError(err)), authorization)
			if safe := redactAuthorization(err.Error(), authorization); safe != err.Error() {
				err = errors.New(safe)
			}
			send(&goai.ErrorEvent{Reason: msg.StopReason, Error: msg, Err: err})
			return
		}
		send(&goai.DoneEvent{Reason: msg.StopReason, Message: msg})
	}()
	return events
}

func redactAuthorization(message, authorization string) string {
	if authorization == "" {
		return message
	}
	message = strings.ReplaceAll(message, authorization, "[redacted]")
	if _, token, found := strings.Cut(authorization, " "); found && token != "" {
		message = strings.ReplaceAll(message, token, "[redacted]")
	}
	return message
}

func run(ctx context.Context, model *goai.Model, conv *goai.Context, opts *goai.StreamOptions, simple bool, headers http.Header, msg *goai.Message, send func(goai.Event)) error {
	if headers.Get("Authorization") == "" {
		//lint:ignore ST1005 Keep the pinned credential diagnostic.
		return fmt.Errorf("No credentials for provider: %s", model.Provider)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	payload, err := buildRequest(model, conv, opts, simple)
	if err != nil {
		return err
	}
	replaced, err := goai.InvokeOnPayload(opts, payload, model)
	if err != nil {
		return err
	}
	body, err := json.Marshal(replaced)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(model.BaseURL, "/") + "/interactions:createPerUserQuota"
	cfg := goai.RetryConfigFromOptions(opts)
	client := cfg.NewHTTPClient()
	// The request deadline only covers the response headers. A caller deadline
	// and cancellation still apply while reading the body.
	client.Timeout = 0
	if opts.HTTPTransport != nil {
		client.Transport = opts.HTTPTransport
	} else {
		if opts.TimeoutMs != nil && *opts.TimeoutMs > 0 {
			client.Transport.(*http.Transport).ResponseHeaderTimeout = 0
		}
		defer client.CloseIdleConnections()
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if req.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	var retry goai.ProviderRetryOptions
	if opts.RetryConfig != nil {
		retry.MaxRetries = cfg.MaxRetries
	}
	if opts.MaxRetries != nil {
		retry.MaxRetries = *opts.MaxRetries
	}
	if opts.MaxRetryDelayMs != nil || cfg.MaxRetryDelayMs != 0 {
		ms := cfg.MaxRetryDelayMs
		if opts.MaxRetryDelayMs != nil {
			ms = *opts.MaxRetryDelayMs
		}
		retry.MaxRetryDelay = durationMS(ms)
		retry.DisableDelayCap = ms <= 0
	}
	attempt, err := goai.RetryProviderRequest(ctx, func() (httpBody, error) {
		return request(ctx, client, endpoint, headers, body, model, opts)
	}, retry)
	if err != nil {
		return err
	}
	defer attempt.close()
	send(&goai.StartEvent{Partial: msg})
	return processStream(ctx, attempt.body, model, opts, msg, send)
}

type httpBody struct {
	body  io.ReadCloser
	close func()
}

func request(ctx context.Context, client *http.Client, endpoint string, headers http.Header, body []byte, model *goai.Model, opts *goai.StreamOptions) (out httpBody, err error) {
	attempt, cancel := context.WithCancelCause(ctx)
	defer func() {
		if out.close == nil {
			cancel(nil)
		}
	}()
	req, err := http.NewRequestWithContext(attempt, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header = headers.Clone()
	var timeout *time.Timer
	var fired chan struct{}
	if opts.TimeoutMs != nil && *opts.TimeoutMs > 0 {
		ms := *opts.TimeoutMs
		fired = make(chan struct{})
		timeout = time.AfterFunc(durationMS(ms), func() {
			//lint:ignore ST1005 Keep the pinned timeout diagnostic.
			cancel(fmt.Errorf("Google response headers timed out after %dms", ms))
			close(fired)
		})
	}
	resp, err := client.Do(req)
	if timeout != nil && !timeout.Stop() {
		<-fired
	}
	if err != nil {
		if cause := context.Cause(attempt); cause != nil {
			return out, cause
		}
		return out, err
	}
	if cause := context.Cause(attempt); cause != nil {
		resp.Body.Close()
		return out, cause
	}
	closeBody := sync.OnceFunc(func() { _ = resp.Body.Close() })
	stopClose := context.AfterFunc(attempt, closeBody)
	closeAttempt := func() {
		stopClose()
		cancel(nil)
		closeBody()
	}
	goai.InvokeOnResponse(opts, resp, model)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer closeAttempt()
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if readErr != nil {
			return out, readErr
		}
		classified := classifyError(resp.StatusCode, resp.Header, string(data), model.ID)
		if classified.final {
			return out, errors.New(classified.message)
		}
		return out, &goai.ProviderRequestError{Status: resp.StatusCode, Headers: resp.Header, Message: classified.message}
	}
	return httpBody{body: resp.Body, close: closeAttempt}, nil
}

func durationMS(ms int) time.Duration {
	if ms <= 0 {
		return 0
	}
	if int64(ms) > math.MaxInt64/int64(time.Millisecond) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ms) * time.Millisecond
}
