package goai_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

type observedProviderResponseV170 struct {
	status  int
	headers map[string]string
}

// reflection keeps the unchanged-native baseline runnable: the public callback
// surface is deliberately absent at this point, so the first run proves the
// API gap instead of failing to compile the packet.
func withProviderResponseObserverV170(t *testing.T, callback func(observedProviderResponseV170) error) goai.ProviderRetryOptions {
	t.Helper()
	options := reflect.New(reflect.TypeFor[goai.ProviderRetryOptions]()).Elem()
	field, ok := options.Type().FieldByName("OnErrorResponse")
	if !ok {
		t.Fatal("ProviderRetryOptions.OnErrorResponse is missing")
	}
	if field.Type.Kind() != reflect.Func || field.Type.NumIn() != 1 || field.Type.NumOut() != 1 || field.Type.Out(0) != reflect.TypeFor[error]() {
		t.Fatalf("OnErrorResponse type = %v", field.Type)
	}
	responseType := field.Type.In(0)
	if responseType.Kind() != reflect.Struct {
		t.Fatalf("OnErrorResponse input type = %v", responseType)
	}
	fn := reflect.MakeFunc(field.Type, func(args []reflect.Value) []reflect.Value {
		response := args[0]
		statusField := response.FieldByName("Status")
		headersField := response.FieldByName("Headers")
		if !statusField.IsValid() || statusField.Kind() != reflect.Int || !headersField.IsValid() || headersField.Kind() != reflect.Map {
			t.Fatalf("provider response fields = %v", responseType)
		}
		headers := make(map[string]string, headersField.Len())
		iter := headersField.MapRange()
		for iter.Next() {
			if iter.Key().Kind() != reflect.String || iter.Value().Kind() != reflect.String {
				t.Fatalf("provider header types = %v", headersField.Type())
			}
			headers[iter.Key().String()] = iter.Value().String()
		}
		err := callback(observedProviderResponseV170{status: int(statusField.Int()), headers: headers})
		if err == nil {
			return []reflect.Value{reflect.Zero(field.Type.Out(0))}
		}
		return []reflect.Value{reflect.ValueOf(err)}
	})
	options.FieldByIndex(field.Index).Set(fn)
	return options.Interface().(goai.ProviderRetryOptions)
}

func TestProviderRetryReportsEveryHTTPErrorResponseV170(t *testing.T) {
	var responses []observedProviderResponseV170
	options := withProviderResponseObserverV170(t, func(response observedProviderResponseV170) error {
		responses = append(responses, response)
		return nil
	})
	options.MaxRetries = 2
	attempts := 0
	got, err := goai.RetryProviderRequest(t.Context(), func() (string, error) {
		attempts++
		if attempts <= 2 {
			status := []int{429, 503}[attempts-1]
			return "", &goai.ProviderRequestError{Status: status, Headers: http.Header{"Retry-After-Ms": {"0"}}, Message: "retry"}
		}
		return "ok", nil
	}, options)
	if err != nil || got != "ok" || attempts != 3 {
		t.Fatalf("result=%q attempts=%d err=%v", got, attempts, err)
	}
	want := []observedProviderResponseV170{{429, map[string]string{"retry-after-ms": "0"}}, {503, map[string]string{"retry-after-ms": "0"}}}
	if !reflect.DeepEqual(responses, want) {
		t.Fatalf("responses=%#v want=%#v", responses, want)
	}
}

func TestProviderRetryReportsFinalNonRetryableResponseV170(t *testing.T) {
	var responses []observedProviderResponseV170
	options := withProviderResponseObserverV170(t, func(response observedProviderResponseV170) error {
		responses = append(responses, response)
		return nil
	})
	options.MaxRetries = 2
	marker := &goai.ProviderRequestError{Status: 400, Headers: http.Header{"X-Request-ID": {"req-1"}}, Message: "bad request"}
	_, err := goai.RetryProviderRequest(t.Context(), func() (string, error) { return "", marker }, options)
	if err != marker || !reflect.DeepEqual(responses, []observedProviderResponseV170{{400, map[string]string{"x-request-id": "req-1"}}}) {
		t.Fatalf("err=%v responses=%#v", err, responses)
	}
}

func TestProviderRetryObserverIgnoresStatuslessAndAbortedFailuresV170(t *testing.T) {
	calls := 0
	options := withProviderResponseObserverV170(t, func(observedProviderResponseV170) error { calls++; return nil })
	_, err := goai.RetryProviderRequest(t.Context(), func() (string, error) { return "", errors.New("Connection error.") }, options)
	if err == nil || calls != 0 {
		t.Fatalf("statusless err=%v calls=%d", err, calls)
	}
	ctx, cancel := context.WithCancel(t.Context())
	_, err = goai.RetryProviderRequest(ctx, func() (string, error) {
		cancel()
		return "", &goai.ProviderRequestError{Status: 429}
	}, options)
	if err == nil || !strings.Contains(err.Error(), "aborted") || calls != 0 {
		t.Fatalf("aborted err=%v calls=%d", err, calls)
	}
}

func TestProviderRetryObserverErrorStopsTheRequestV170(t *testing.T) {
	marker := errors.New("callback failed")
	options := withProviderResponseObserverV170(t, func(observedProviderResponseV170) error { return marker })
	options.MaxRetries = 2
	attempts := 0
	_, err := goai.RetryProviderRequest(t.Context(), func() (string, error) {
		attempts++
		return "", &goai.ProviderRequestError{Status: 429, Headers: http.Header{"Retry-After-Ms": {"0"}}}
	}, options)
	if err != marker || attempts != 1 {
		t.Fatalf("err=%v attempts=%d", err, attempts)
	}
}
