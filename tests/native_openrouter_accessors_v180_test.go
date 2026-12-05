package goai_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/images"
)

// pi v1.8.0 images-models.test.ts:389–418. Go exposes typed registries
// and injectable request environments rather than a Models.getAuth method.
func TestV180NativePublishedOpenRouterTypedAccessAndAuth(t *testing.T) {
	goai.RegisterBuiltinModels()
	goai.RegisterBuiltinImageModels()
	images.RegisterBuiltinImageModels()
	const provider = "openrouter"
	const id = "google/gemini-3-pro-image"
	chatModels := goai.ListTypedModels(goai.ModelTypeChat, provider)
	if len(chatModels) == 0 {
		t.Fatal("chat catalog empty")
	}
	for _, model := range chatModels {
		if !goai.IsModelType(model, goai.ModelTypeChat) {
			t.Fatalf("chat registry returned %T", model)
		}
	}
	imageModels := goai.ListImageModels(goai.ImageProviderOpenRouter)
	if len(imageModels) == 0 {
		t.Fatal("image catalog empty")
	}
	for _, m := range imageModels {
		if !goai.IsModelType(m, goai.ModelTypeImage) || (m.Api != "openrouter-chat-images" && m.Api != "openrouter-images") {
			t.Fatalf("unexpected OpenRouter image selector: %s (%s)", m.ID, m.Api)
		}
	}
	for _, m := range goai.ListImageModels("") {
		if (m.Api == "openrouter-chat-images" || m.Api == "openrouter-images") && m.Provider != goai.ImageProviderOpenRouter {
			t.Fatalf("OpenRouter selector used by %s/%s", m.Provider, m.ID)
		}
	}
	chat := goai.GetModel(goai.ProviderOpenRouter, id)
	image, ok := goai.GetTypedModel(goai.TypedModelRef{Type: goai.ModelTypeImage, Provider: provider, ID: id}).(*goai.ImageModel)
	if chat == nil || chat.Api != goai.ApiOpenAICompletions || !ok || image == nil || image.Api != "openrouter-chat-images" {
		t.Fatalf("same-ID typed lookups: chat=%+v image=%+v", chat, image)
	}
	env := goai.ProviderEnv{"OPENROUTER_API_KEY": "or-key"}
	if key := goai.ResolveAPIKey(chat, &goai.StreamOptions{Env: env}); key != "or-key" {
		t.Fatal("chat did not resolve its injected provider credential")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer or-key" {
			t.Errorf("unexpected route or bearer: %s %s", r.Method, r.URL.Path)
		}
		var request struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != id {
			t.Errorf("unexpected model: %q, %v", request.Model, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(v180ImageResult))
	}))
	defer server.Close()
	compat := images.GetImageModel(images.ImagesProviderOpenRouter, id)
	if compat == nil {
		t.Fatal("compatible image lookup missing")
	}
	model := *compat
	model.BaseURL = server.URL + "/api/v1"
	out, err := images.GenerateImages(&model, images.ImagesContext{Input: v180ImageText("draw")}, &images.ImagesOptions{Env: env, HTTPClient: server.Client()})
	if err != nil || out == nil || out.StopReason != goai.StopReasonStop || len(out.Output) == 0 || out.Output[len(out.Output)-1].Type != "image" {
		t.Fatalf("image route did not generate with the injected credential: %+v, %v", out, err)
	}
}
