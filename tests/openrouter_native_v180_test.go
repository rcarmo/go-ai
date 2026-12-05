package goai_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func mixedOpenRouterCatalog() *goai.ModelsStoreEntry {
	entry := &goai.ModelsStoreEntry{
		ImageModels:      []*goai.ImageModel{{ID: "image", Type: "image", Api: goai.ImageApiOpenRouterChat, Provider: goai.ImageProviderOpenRouter, Input: []string{"text"}, Output: []string{"image"}, Cost: goai.ModelCost{ImageOutput: new(60.0)}}},
		ClassifierModels: []*goai.ClassifierModel{{ID: "classifier", Type: "classifier", Api: goai.ClassifierApiTypeSafeSystemOne, Provider: goai.ClassifierProviderOpenRouter, Input: []string{"text"}, Compat: &goai.SystemOneCompat{ImageInput: "state-image-urls"}}},
	}
	for _, id := range []string{"listed", "no-limits", "router", "blocked"} {
		entry.Models = append(entry.Models, &goai.Model{ID: id, Api: goai.ApiOpenAICompletions, Provider: goai.ProviderOpenRouter, Input: []string{"text"}, ContextWindow: 200_000, MaxTokens: 50_000, Providers: []goai.ModelProviderInfo{}, Cost: goai.ModelCost{Input: 1, Output: 2, CacheRead: .1}})
	}
	return entry
}

// Source: v1.8.0 openrouter-user-models.test.ts:64–110.
func TestV180NativeOpenRouterPersonalizeTyped(t *testing.T) {
	for _, status := range []int{200, 401, 403, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.URL.Path != "/api/v1/models/user" || r.Header.Get("Authorization") != "Bearer sk-or-test" || r.Header.Get("Accept") != "application/json" {
					t.Errorf("unexpected regional request: %s %s %v", r.Method, r.URL, r.Header)
				}
				w.WriteHeader(status)
				if status == 200 {
					_, _ = io.WriteString(w, `{"data":[{"id":"listed","context_length":1000000,"top_provider":{"context_length":262144,"max_completion_tokens":32768},"pricing":{"prompt":"0.000003","completion":"0.000015"}},{"id":"no-limits","context_length":0,"top_provider":{"context_length":null,"max_completion_tokens":null}},{"id":"router","pricing":{"prompt":"-1","completion":"-1"}}]}`)
				}
			}))
			defer server.Close()
			baseline := mixedOpenRouterCatalog()
			got, err := goai.PersonalizeOpenRouterModelEntry(t.Context(), server.Client(), server.URL+"/api/v1/", "sk-or-test", baseline)
			if err != nil || got == nil || calls.Load() != 1 {
				t.Fatalf("result=%#v, err=%v, requests=%d", got, err, calls.Load())
			}
			want := mixedOpenRouterCatalog()
			if status == 200 {
				want.Models = want.Models[:3]
				want.Models[0].ContextWindow, want.Models[0].MaxTokens = 262_144, 32_768
				want.Models[0].Cost = goai.ModelCost{Input: 3, Output: 15}
				want.Models[2].Cost = goai.ModelCost{}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("catalog mismatch: got %+v want %+v", got, want)
			}
			got.Models[0].Input[0] = "mutated"
			*got.ImageModels[0].Cost.ImageOutput = -1
			got.ClassifierModels[0].Compat.ImageInput = "mutated"
			if !reflect.DeepEqual(baseline, mixedOpenRouterCatalog()) {
				t.Fatal("personalisation leaked ownership of input catalog")
			}
		})
	}
}

func TestV180NativeOpenRouterTypedCache(t *testing.T) {
	store := goai.NewInMemoryModelsStore()
	baseline := mixedOpenRouterCatalog()
	var fail atomic.Bool
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			w.WriteHeader(500)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"listed"}]}`)
	}))
	defer server.Close()
	opts := goai.OpenRouterCatalogOptions{BaseURL: server.URL + "/region", Client: server.Client(), Store: store, AllowNetwork: true}
	resolve := func(key string, baseline *goai.ModelsStoreEntry) *goai.ModelsStoreEntry {
		t.Helper()
		got, err := goai.ResolveOpenRouterModelEntry(t.Context(), key, baseline, opts)
		if err != nil || got == nil {
			t.Fatalf("result=%#v err=%v", got, err)
		}
		return got
	}
	wantCached := mixedOpenRouterCatalog()
	wantCached.Models = wantCached.Models[:1]
	sameRows := func(got, want *goai.ModelsStoreEntry) bool {
		return reflect.DeepEqual(got.Models, want.Models) && reflect.DeepEqual(got.ImageModels, want.ImageModels) && reflect.DeepEqual(got.ClassifierModels, want.ClassifierModels)
	}
	if got := resolve("one", baseline); !sameRows(got, wantCached) {
		t.Fatal("fresh typed result did not preserve catalog rows")
	}
	// The legacy API may refresh chat but must not overwrite previously cached non-chat rows.
	if _, err := goai.ResolveOpenRouterCatalog(t.Context(), "one", baseline.Models, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := goai.ResolveOpenRouterCatalog(t.Context(), "legacy", baseline.Models, opts); err != nil {
		t.Fatal(err)
	}
	opts.AllowNetwork = false
	if got := resolve("one", &goai.ModelsStoreEntry{}); !sameRows(got, wantCached) {
		t.Fatal("typed rows missing from cache after a legacy refresh")
	}
	if got := resolve("legacy", baseline); !sameRows(got, wantCached) {
		t.Fatal("legacy cache shadowed the baseline non-chat catalog")
	}
	if got := resolve("other", baseline); !sameRows(got, baseline) {
		t.Fatal("a different credential saw a filtered cache")
	}
	opts.BaseURL += "-different"
	if got := resolve("one", baseline); !sameRows(got, baseline) {
		t.Fatal("a different endpoint saw a filtered cache")
	}
	opts.BaseURL = strings.TrimSuffix(opts.BaseURL, "-different") + "/"
	fail.Store(true)
	opts.AllowNetwork = true
	if _, err := goai.ResolveOpenRouterModelEntry(t.Context(), "one", baseline, opts); err == nil {
		t.Fatal("failed refresh accepted")
	}
	opts.AllowNetwork = false
	if got := resolve("one", &goai.ModelsStoreEntry{}); !sameRows(got, wantCached) {
		t.Fatal("failed refresh changed the typed cache")
	}
	if calls.Load() != 4 {
		t.Fatalf("cache-only read unexpectedly used transport: %d calls", calls.Load())
	}
}

// Source: v1.8.0 image-model-data.test.ts:47–131. The same published selector
// strings are checked here on raw listing data rather than generated records.
func TestV180NativeOpenRouterBuildCatalog(t *testing.T) {
	const imageOnly = `{"id":"example/image-model","name":"Example Image Model","architecture":{"input_modalities":["text","image"],"output_modalities":["image"]},"pricing":{"prompt":"0.000001","completion":"0.000002"}}`
	const chatWithImage = `{"id":"example/multimodal","name":"Example Multimodal","supported_parameters":["tools"],"architecture":{"modality":"text+image->text+image","input_modalities":["text","image"],"output_modalities":["text","image"]},"context_length":32000}`
	const chatOnly = `{"id":"example/chat","name":"Example Chat","supported_parameters":["tools"],"architecture":{"modality":"text->text","output_modalities":["text"]}}`
	const decision = `{"id":"typesafe/jev-1.13","name":"TypeSafe: Jev 1.13","supported_parameters":[],"architecture":{"modality":"text->decisions","input_modalities":["text"],"output_modalities":["decisions"]},"pricing":{"prompt":"0.000000042","completion":"0"},"context_length":32000,"top_provider":{"context_length":32000,"max_completion_tokens":28800}}`
	const api = "https://openrouter.ai/api/v1"
	build := func(t *testing.T, chat, images, decisions string) *goai.ModelsStoreEntry {
		t.Helper()
		got, err := goai.BuildOpenRouterCatalog([]byte(chat), []byte(images), []byte(decisions))
		if err != nil || got == nil {
			t.Fatalf("catalog=%+v err=%v", got, err)
		}
		return got
	}
	t.Run("separate image output rate", func(t *testing.T) {
		priced := strings.Replace(imageOnly, `"prompt":"0.000001","completion":"0.000002"`, `"prompt":"0.0000005","completion":"0.000003","image_output":"0.00006"`, 1)
		got := build(t, "[]", "["+priced+"]", "[]")
		if len(got.ImageModels) != 1 || !reflect.DeepEqual(got.ImageModels[0].Cost, goai.ModelCost{Input: .5, Output: 3, ImageOutput: new(60.0)}) {
			t.Fatalf("images=%+v", got.ImageModels)
		}
	})
	t.Run("no endpoint defaults to chat", func(t *testing.T) {
		got := build(t, "[]", "["+imageOnly+"]", "[]")
		want := []*goai.ImageModel{{ID: "example/image-model", Name: "Example Image Model", Type: "image", Provider: "openrouter", BaseURL: api, Api: goai.ImageApiOpenRouterChat, Input: []string{"text", "image"}, Output: []string{"image"}, Cost: goai.ModelCost{Input: 1, Output: 2}}}
		if len(got.Models) != 0 || !reflect.DeepEqual(got.ImageModels, want) {
			t.Fatalf("image list=%+v", got)
		}
	})
	t.Run("only the images-only endpoint uses direct", func(t *testing.T) {
		for _, tc := range []struct {
			endpoints string
			want      goai.ImageApi
		}{
			{`["/api/v1/chat/completions","/api/v1/images"]`, goai.ImageApiOpenRouterChat},
			{`["/api/v1/chat/completions"]`, goai.ImageApiOpenRouterChat},
			{`["/api/v1/images"]`, goai.ImageApiOpenRouter},
		} {
			raw := strings.TrimSuffix(chatWithImage, "}") + `,"endpoints":` + tc.endpoints + `}`
			got := build(t, "[]", "["+raw+"]", "[]")
			if len(got.ImageModels) != 1 || got.ImageModels[0].ID != "example/multimodal" || got.ImageModels[0].Api != tc.want {
				t.Errorf("endpoints=%s models=%+v", tc.endpoints, got.ImageModels)
			}
		}
	})
	t.Run("same identity separate typed operations", func(t *testing.T) {
		got := build(t, "["+chatWithImage+","+chatOnly+"]", "["+chatWithImage+","+imageOnly+"]", "[]")
		if len(got.Models) != 2 || len(got.ImageModels) != 2 || got.Models[0].ID != "example/multimodal" || got.Models[1].ID != "example/chat" || got.ImageModels[0].ID != got.Models[0].ID || got.ImageModels[1].ID != "example/image-model" {
			t.Fatalf("operation catalog=%+v", got)
		}
		for _, row := range got.Models {
			if row.Type != "chat" {
				t.Fatalf("chat model type=%q", row.Type)
			}
		}
		for i, row := range got.ImageModels {
			want := [][]string{{"text", "image"}, {"image"}}[i]
			if row.Type != "image" || row.Api != goai.ImageApiOpenRouterChat || !reflect.DeepEqual(row.Output, want) {
				t.Fatalf("bad image record=%+v", row)
			}
		}
	})
	t.Run("skip unqualified listings", func(t *testing.T) {
		got := build(t, "["+strings.Replace(chatOnly, `["tools"]`, `[]`, 1)+"]", "["+strings.Replace(imageOnly, `"output_modalities":["image"]`, `"output_modalities":["text"]`, 1)+"]", "["+strings.Replace(decision, `"output_modalities":["decisions"]`, `"output_modalities":["text"]`, 1)+"]")
		if len(got.Models)+len(got.ImageModels)+len(got.ClassifierModels) != 0 {
			t.Fatalf("unqualified entries in result=%+v", got)
		}
	})
	t.Run("deduplicate decision models with exact routing metadata", func(t *testing.T) {
		got := build(t, "[]", "[]", "["+decision+","+decision+"]")
		want := []*goai.ClassifierModel{{ID: "typesafe/jev-1.13", Name: "TypeSafe: Jev 1.13", Type: "classifier", Api: goai.ClassifierApiTypeSafeSystemOne, Provider: "openrouter", BaseURL: api, Input: []string{"text"}, Cost: goai.ModelCost{Input: .042}, ContextWindow: 32000, Compat: &goai.SystemOneCompat{ImageInput: "state-image-urls", SendImageOptInHeader: new(false)}}}
		if len(got.Models) != 0 || !reflect.DeepEqual(got.ClassifierModels, want) {
			t.Fatalf("classifier list=%+v", got)
		}
	})
}

func TestV180NativeOpenRouterExplicitEmptyTypedCache(t *testing.T) {
	store := goai.NewInMemoryModelsStore()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	defer server.Close()
	options := goai.OpenRouterCatalogOptions{BaseURL: server.URL, Client: server.Client(), Store: store, AllowNetwork: true}
	baseline := mixedOpenRouterCatalog()
	if _, err := goai.ResolveOpenRouterModelEntry(t.Context(), "one", baseline, options); err != nil {
		t.Fatal(err)
	}
	empty := &goai.ModelsStoreEntry{ImageModels: []*goai.ImageModel{}, ClassifierModels: []*goai.ClassifierModel{}}
	if _, err := goai.ResolveOpenRouterModelEntry(t.Context(), "one", empty, options); err != nil {
		t.Fatal(err)
	}
	options.AllowNetwork = false
	cached, err := goai.ResolveOpenRouterModelEntry(t.Context(), "one", baseline, options)
	if err != nil || cached == nil || cached.ImageModels == nil || len(cached.ImageModels) != 0 || cached.ClassifierModels == nil || len(cached.ClassifierModels) != 0 {
		t.Fatalf("explicit empty lists lost on reopen: %#v %v", cached, err)
	}
}

// Supplemental source-derived cases and native decoder safety boundaries.
func TestV180NativeOpenRouterCatalogAliasesLimitsAndValidation(t *testing.T) {
	chat := []byte(`[
		{"id":"~anthropic/claude-latest","name":"Alias","supported_parameters":["tools","reasoning"],"context_length":40000,"top_provider":{"context_length":32000,"max_completion_tokens":4096},"reasoning":{"mandatory":true,"supported_efforts":["high","default"]}},
		{"id":"anthropic/claude:batch","name":"Batch","supported_parameters":["tools"],"reasoning":{"supported_efforts":["high"]}}
	]`)
	rows, err := goai.BuildOpenRouterCatalog(chat, nil, nil)
	if err != nil || len(rows.Models) != 2 {
		t.Fatalf("build: %+v %v", rows, err)
	}
	a, b := rows.Models[0], rows.Models[1]
	if a.Api != goai.ApiAnthropicMessages || a.BaseURL != "https://openrouter.ai/api" || a.ContextWindow != 32000 || a.MaxTokens != 4096 || !a.Reasoning ||
		b.Api != goai.ApiOpenAICompletions || b.BaseURL != "https://openrouter.ai/api/v1" || b.ContextWindow != 4096 || b.MaxTokens != 4096 {
		t.Fatalf("alias/batch routing or limits: %+v %+v", a, b)
	}
	if off, ok := a.ThinkingLevelMap[goai.ThinkingOff]; !ok || off != nil || a.ThinkingLevelMap[goai.ModelThinkingLevel(goai.ThinkingHigh)] == nil || *a.ThinkingLevelMap[goai.ModelThinkingLevel(goai.ThinkingHigh)] != "high" {
		t.Fatalf("mandatory thinking capability: %v", a.ThinkingLevelMap)
	}
	if off := b.ThinkingLevelMap[goai.ThinkingOff]; off == nil || *off != "none" {
		t.Fatalf("thinking off capability: %v", b.ThinkingLevelMap)
	}
	for _, tc := range []struct{ raw, errorText string }{
		{`{"data":[]}`, "invalid OpenRouter decision listing"},
		{`null`, "invalid OpenRouter decision listing"},
		{`[true]`, "invalid OpenRouter decision listing"},
		{strings.Repeat(" ", 8<<20) + "[]", "OpenRouter decision listing exceeds limit"},
	} {
		if result, err := goai.BuildOpenRouterCatalog(chat, nil, []byte(tc.raw)); result != nil || err == nil || err.Error() != tc.errorText {
			t.Fatalf("malformed listing returned result=%+v err=%v", result, err)
		}
	}
}
