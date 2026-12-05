package goai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/images"
	_ "github.com/rcarmo/go-ai/images/openrouter"
)

const v180OpenRouterChat images.ImagesApi = "openrouter-chat-images"
const v180ImageURL = `data:image/png;base64,ZmFrZS1wbmc=`
const v180ImageResult = `{"id":"img-1","usage":{"prompt_tokens":12,"completion_tokens":34,"prompt_tokens_details":{"cached_tokens":0}},"choices":[{"finish_reason":"stop","message":{"content":"Here is your image.","images":[{"image_url":"` + v180ImageURL + `"}]}}]}`

func v180ImageModel(api images.ImagesApi, id string, output ...string) images.ImagesModel {
	return images.ImagesModel{ID: id, Api: api, Provider: images.ImagesProviderOpenRouter, Input: []string{"text", "image"}, Output: output,
		Cost: goai.ModelCost{Input: .3, Output: 2.5, CacheRead: .03, CacheWrite: .083333}}
}

func v180ImageCall(t *testing.T, model images.ImagesModel, input []images.ImageInput, opts images.ImagesOptions, path string, status int, response string) (*images.AssistantImages, map[string]any, int32) {
	t.Helper()
	var calls atomic.Int32
	requests := make(chan map[string]any, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != path || r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected image request: %s %s headers=%v", r.Method, r.URL, r.Header)
		}
		if value := model.Headers["HTTP-Referer"]; value != "" && r.Header.Get("HTTP-Referer") != value {
			t.Error("model referer was dropped")
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode image request: %v", err)
		}
		select {
		case requests <- request:
		default:
			t.Error("too many image requests")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)
	model.BaseURL = server.URL + "/api/v1/"
	opts.HTTPClient, opts.APIKey = server.Client(), "test"
	result, err := images.GenerateImages(&model, images.ImagesContext{Input: input}, &opts)
	if err != nil || result == nil {
		t.Fatalf("generateImages: result=%+v err=%v", result, err)
	}
	var request map[string]any
	select {
	case request = <-requests:
	default:
	}
	return result, request, calls.Load()
}

func v180ImageText(text string) []images.ImageInput {
	return []images.ImageInput{{Type: "text", Text: text}}
}

func TestV180OpenRouterChatImages(t *testing.T) {
	const path = "/api/v1/chat/completions"
	call := func(t *testing.T, model images.ImagesModel, prompt string, opts images.ImagesOptions, response string) (*images.AssistantImages, map[string]any) {
		t.Helper()
		out, body, calls := v180ImageCall(t, model, v180ImageText(prompt), opts, path, 200, response)
		if calls != 1 {
			t.Errorf("generateImages HTTP calls=%d, want 1", calls)
		}
		return out, body
	}
	t.Run("text-and-image", func(t *testing.T) {
		model := v180ImageModel(v180OpenRouterChat, "google/gemini-3.1-flash-image-preview", "text", "image")
		model.Headers = map[string]string{"HTTP-Referer": "https://example.com"}
		out, request := call(t, model, "Generate a dog", images.ImagesOptions{}, v180ImageResult)
		want := []images.ImageOutput{{Type: "text", Text: "Here is your image."}, {Type: "image", MimeType: "image/png", Data: "ZmFrZS1wbmc="}}
		if out.StopReason != goai.StopReasonStop || out.ResponseID != "img-1" || !reflect.DeepEqual(out.Output, want) {
			t.Fatalf("unexpected result: %+v", out)
		}
		wantRequest := map[string]any{"model": model.ID, "stream": false, "modalities": []any{"image", "text"}, "messages": []any{map[string]any{
			"role": "user", "content": []any{map[string]any{"type": "text", "text": "Generate a dog"}},
		}}}
		if !reflect.DeepEqual(request, wantRequest) {
			t.Fatalf("chat wire: %#v", request)
		}
	})
	t.Run("abort", func(t *testing.T) { v180ImagesAbort(t, v180OpenRouterChat, path) })
	t.Run("image-only", func(t *testing.T) {
		out, request := call(t, v180ImageModel(v180OpenRouterChat, "black-forest-labs/flux.2-pro", "image"), "Generate a dog", images.ImagesOptions{}, v180ImageResult)
		if out.StopReason != goai.StopReasonStop || len(out.Output) != 2 || out.Output[1].Type != "image" || !reflect.DeepEqual(request["modalities"], []any{"image"}) {
			t.Fatalf("image-only response=%+v request=%v", out, request)
		}
		if _, present := request["image_config"]; present {
			t.Fatal("empty image_config was sent")
		}
	})
	t.Run("image-config", func(t *testing.T) {
		model := v180ImageModel(v180OpenRouterChat, "google/gemini-2.5-flash-image", "image", "text")
		out, request := call(t, model, "A landscape", images.ImagesOptions{AspectRatio: new("16:9"), Size: new("2K")}, v180ImageResult)
		if out.StopReason != goai.StopReasonStop || !reflect.DeepEqual(request["image_config"], map[string]any{"aspect_ratio": "16:9", "image_size": "2K"}) {
			t.Fatalf("image config response=%+v request=%v", out, request)
		}
	})
	t.Run("error-and-zero-cost", func(t *testing.T) {
		model := v180ImageModel(v180OpenRouterChat, "openai/gpt-5-image", "image", "text")
		out, _ := call(t, model, "A compass rose", images.ImagesOptions{}, `{"id":"gen-err-1","usage":{"prompt_tokens":12,"completion_tokens":556,"cost":0,"is_byok":false,"cost_details":{"upstream_inference_cost":0.00568,"upstream_inference_prompt_cost":0.00012,"upstream_inference_completions_cost":0.00556}},"choices":[{"finish_reason":"error","native_finish_reason":null,"message":{"role":"assistant","content":null}}]}`)
		if out.StopReason != goai.StopReasonError || out.ErrorMessage != "Provider finish_reason: error" || len(out.Output) != 0 || out.ResponseID != "gen-err-1" || out.Usage == nil || out.Usage.Cost.Total != 0 || out.Usage.Cost.TotalFromProvider == nil || !*out.Usage.Cost.TotalFromProvider {
			t.Fatalf("error accounting: %+v usage=%+v", out, out.Usage)
		}
	})
	t.Run("missing-choice-and-choice-errors", func(t *testing.T) {
		model := v180ImageModel(v180OpenRouterChat, "openai/gpt-5-image", "image", "text")
		for _, tc := range []struct{ name, response, want string }{
			{"missing", `{"id":"gen-empty","error":{"message":null,"code":null},"choices":[]}`, "Provider returned no choices"},
			{"fallback", `{"id":"gen-choice-err","error":{"code":503,"message":"Top-level error"},"choices":[{"finish_reason":"error","error":{"message":"   ","code":""},"message":{"role":"assistant","content":null}}]}`, "Top-level error"},
			{"native-reason", `{"id":"gen-native-reason","choices":[{"finish_reason":"error","native_finish_reason":"IMAGE_SAFETY","message":{"role":"assistant","content":null}}]}`, "Provider finish_reason: error (native_finish_reason: IMAGE_SAFETY)"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out, _ := call(t, model, "A compass rose", images.ImagesOptions{}, tc.response)
				if out.StopReason != goai.StopReasonError || out.ErrorMessage != tc.want {
					t.Fatalf("response=%+v, want %q", out, tc.want)
				}
			})
		}
	})
	t.Run("reported-cost", func(t *testing.T) {
		out, _ := call(t, v180ImageModel(v180OpenRouterChat, "google/gemini-2.5-flash-image", "image", "text"), "A compass rose", images.ImagesOptions{}, `{"id":"gen-ok-1","usage":{"prompt_tokens":15,"completion_tokens":1290,"cost":0.042,"is_byok":false,"cost_details":null},"choices":[{"finish_reason":"stop","message":{"content":null,"images":[{"image_url":"`+v180ImageURL+`"}]}}]}`)
		u := out.Usage
		if out.StopReason != goai.StopReasonStop || u == nil || u.Cost.Total != .042 || u.Cost.TotalFromProvider == nil || !*u.Cost.TotalFromProvider || u.Reasoning != 0 || !u.ReasoningSet || u.ImageOutputSet {
			t.Fatalf("success accounting: %+v usage=%+v", out, u)
		}
	})
	t.Run("token-subsets", func(t *testing.T) {
		model := v180ImageModel(v180OpenRouterChat, "google/gemini-3-pro-image", "image", "text")
		model.Cost = goai.ModelCost{Input: 2, Output: 12, ImageOutput: new(float64(120)), CacheRead: .2, CacheWrite: .375}
		out, _ := call(t, model, "A compass rose", images.ImagesOptions{}, `{"id":"gen-reasoning-1","usage":{"prompt_tokens":15,"completion_tokens":2290,"completion_tokens_details":{"reasoning_tokens":1000,"image_tokens":1120}},"choices":[{"finish_reason":"stop","message":{"content":null,"images":[{"image_url":"`+v180ImageURL+`"}]}}]}`)
		u := out.Usage
		if out.StopReason != goai.StopReasonStop || u == nil || u.Output != 2290 || u.Reasoning != 1000 || u.ImageOutput != 1120 || !u.ImageOutputSet || u.TotalTokens != 2305 ||
			math.Abs(u.Cost.Output-(1120*120.0+1170*12.0)/1_000_000) > 1e-9 || (u.Cost.TotalFromProvider == nil || *u.Cost.TotalFromProvider) {
			t.Fatalf("subset accounting: %+v usage=%+v", out, u)
		}
	})
	t.Run("does-not-retry-by-default", func(t *testing.T) {
		model := v180ImageModel(v180OpenRouterChat, "google/gemini-2.5-flash-image", "image", "text")
		out, _, calls := v180ImageCall(t, model, v180ImageText("A compass rose"), images.ImagesOptions{}, path, 500, `{"error":{"message":"Upstream error"}}`)
		if out.StopReason != goai.StopReasonError || calls != 1 {
			t.Fatalf("failure result=%+v attempts=%d", out, calls)
		}
	})
}

func v180ImagesAbort(t *testing.T, api images.ImagesApi, path string) {
	t.Helper()
	model := v180ImageModel(api, "black-forest-labs/flux.2-pro", "image")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	out, _, calls := v180ImageCall(t, model, v180ImageText("Generate a dog"), images.ImagesOptions{Signal: cancelled}, path, 200, v180ImageResult)
	if out.StopReason != goai.StopReasonAborted || out.ErrorMessage != "Request aborted" || calls != 0 {
		t.Fatalf("pre-cancelled result=%+v attempts=%d", out, calls)
	}
	// Go's already-cancelled transport makes no request. Also test a real
	// server observing cancellation of the request context after admission.
	entered, peerStopped := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			t.Errorf("wrong cancellation route: %s", r.URL.Path)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
		close(peerStopped)
	}))
	defer server.Close()
	model.BaseURL = server.URL + "/api/v1/"
	result := make(chan error, 1)
	go func() {
		got, err := images.GenerateImages(&model, images.ImagesContext{Input: v180ImageText("Generate a dog")}, &images.ImagesOptions{APIKey: "test", HTTPClient: server.Client(), Signal: ctx})
		if err != nil || got == nil || got.StopReason != goai.StopReasonAborted || got.ErrorMessage != "Request aborted" {
			result <- fmt.Errorf("in-flight cancellation: result=%+v err=%v", got, err)
			return
		}
		result <- nil
	}()
	select {
	case <-entered:
		cancel()
	case err := <-result:
		t.Fatalf("request did not start: %v", err)
	case <-ctx.Done():
		t.Fatal("request did not reach server")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled call did not return")
	}
	select {
	case <-peerStopped:
	case <-time.After(5 * time.Second):
		t.Fatal("request cancellation did not reach server")
	}
}

func TestV180OpenRouterDirectImages(t *testing.T) {
	const path = "/api/v1/images"
	model := v180ImageModel(images.ImagesApiOpenRouter, "black-forest-labs/flux-3-image", "image")
	t.Run("request-and-result", func(t *testing.T) {
		input := append(v180ImageText("Generate a dog"), images.ImageInput{Type: "image", MimeType: "image/jpeg", Data: "/9j/4AAQ"})
		opts := images.ImagesOptions{AspectRatio: new("16:9"), Size: new("2K"), OnPayload: func(payload map[string]any, _ *images.ImagesModel) (map[string]any, error) {
			payload["provider"] = map[string]any{"data_collection": "deny"}
			return payload, nil
		}}
		out, request, calls := v180ImageCall(t, model, input, opts, path, 200, `{"created":1790885807,"data":[{"b64_json":"ZmFrZS1wbmc=","media_type":"image/png"}],"usage":{"prompt_tokens":12,"completion_tokens":4175,"total_tokens":4187,"cost":0.041}}`)
		want := map[string]any{"model": model.ID, "prompt": "Generate a dog", "response_format": "b64_json", "aspect_ratio": "16:9", "resolution": "2K",
			"input_references": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/jpeg;base64,/9j/4AAQ"}}}, "provider": map[string]any{"data_collection": "deny"}}
		if calls != 1 || !reflect.DeepEqual(request, want) {
			t.Fatalf("direct wire: %#v (%d calls)", request, calls)
		}
		u := out.Usage
		if out.StopReason != goai.StopReasonStop || !reflect.DeepEqual(out.Output, []images.ImageOutput{{Type: "image", MimeType: "image/png", Data: "ZmFrZS1wbmc="}}) ||
			u == nil || u.Input != 12 || u.Output != 4175 || u.TotalTokens != 4187 || u.Cost.Total != .041 || u.Cost.TotalFromProvider == nil || !*u.Cost.TotalFromProvider || u.ImageOutputSet {
			t.Fatalf("direct result=%+v usage=%+v", out, u)
		}
	})
	t.Run("missing-prompt", func(t *testing.T) {
		input := []images.ImageInput{{Type: "text", Text: " \n\t"}, {Type: "image", MimeType: "image/jpeg", Data: "/9j/4AAQ"}}
		out, _, calls := v180ImageCall(t, model, input, images.ImagesOptions{}, path, 200, "{}")
		if calls != 0 || out.StopReason != goai.StopReasonError || out.ErrorMessage != "Image generation request requires a text prompt" {
			t.Fatalf("result=%+v calls=%d", out, calls)
		}
	})
	t.Run("abort", func(t *testing.T) { v180ImagesAbort(t, images.ImagesApiOpenRouter, path) })
	t.Run("refusals", func(t *testing.T) {
		for _, tc := range []struct {
			name, body, want string
			status           int
		}{
			{"http-error", `{"error":{"message":"Resolution not supported"}}`, "Resolution not supported", 500},
			{"no-images", `{"data":[]}`, "Provider returned no images", 200},
			{"missing-media-type", `{"data":[{"b64_json":"ZmFrZS1wbmc="}]}`, "Provider returned an image without a media type", 200},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out, _, calls := v180ImageCall(t, model, v180ImageText("A compass rose"), images.ImagesOptions{}, path, tc.status, tc.body)
				if calls != 1 || out.StopReason != goai.StopReasonError || len(out.Output) != 0 {
					t.Fatalf("result=%+v calls=%d", out, calls)
				}
				if tc.status == http.StatusInternalServerError {
					if !strings.Contains(out.ErrorMessage, "500") || !strings.Contains(out.ErrorMessage, tc.want) {
						t.Fatalf("HTTP failure lost its status or body: %q", out.ErrorMessage)
					}
				} else if out.ErrorMessage != tc.want {
					t.Fatalf("error=%q want=%q", out.ErrorMessage, tc.want)
				}
			})
		}
	})
}

// Source: published v1.8.0 provider data, independently of output modality.
func TestV180OpenRouterImageCatalogRoutes(t *testing.T) {
	goai.RegisterBuiltinImageModels()
	images.RegisterBuiltinImageModels()
	for _, tc := range []struct {
		id, api, path, response string
	}{
		{"google/gemini-3.1-flash-image", string(v180OpenRouterChat), "/api/v1/chat/completions", v180ImageResult},
		{"black-forest-labs/flux-3-image", "openrouter-images", "/api/v1/images", `{"data":[{"b64_json":"ZmFrZS1wbmc=","media_type":"image/png"}]}`},
	} {
		t.Run(tc.id, func(t *testing.T) {
			typed := goai.GetImageModel(goai.ImageProviderOpenRouter, tc.id)
			compat := images.GetImageModel(images.ImagesProviderOpenRouter, tc.id)
			if typed == nil || compat == nil || string(typed.Api) != tc.api || string(compat.Api) != tc.api {
				t.Fatalf("want %q; typed=%+v compat=%+v", tc.api, typed, compat)
			}
			out, _, calls := v180ImageCall(t, *compat, []images.ImageInput{{Type: "text", Text: "draw"}}, images.ImagesOptions{}, tc.path, 200, tc.response)
			if calls != 1 || out.StopReason != goai.StopReasonStop || len(out.Output) == 0 || out.Output[len(out.Output)-1].MimeType != "image/png" {
				t.Fatalf("calls=%d out=%+v", calls, out)
			}
		})
	}
}

func TestV180BuiltinImageCatalogSnapshotIsDetached(t *testing.T) {
	get := func() *goai.ImageModel {
		for _, model := range goai.BuiltinImageModels() {
			if model.Provider == "radius" && model.ID == "flux-3-image" {
				return model
			}
		}
		t.Fatal("missing bundled Radius image model")
		return nil
	}
	m := get()
	if m.Api != goai.ImageApiPiImage || m.Enabled == nil || !*m.Enabled || m.Lab != "Black Forest Labs" || len(m.Providers) != 1 || m.Providers[0].ID != "openrouter" || m.Cost.PerImage == nil || m.Cost.PerImage.Default != .048 || m.Cost.PerImage.BySize["2k"] != .1 {
		t.Fatalf("bundled metadata: %+v", m)
	}
	*m.Enabled = false
	m.Providers[0].ID = "changed"
	m.Cost.PerImage.Default = -1
	m.Cost.PerImage.BySize["2k"] = -1
	fresh := get()
	if !*fresh.Enabled || fresh.Providers[0].ID != "openrouter" || fresh.Cost.PerImage.Default != .048 || fresh.Cost.PerImage.BySize["2k"] != .1 {
		t.Fatalf("mutating a catalog snapshot changed the next read: %+v", fresh)
	}
}
