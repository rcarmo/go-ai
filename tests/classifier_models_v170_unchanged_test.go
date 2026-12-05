package goai_test

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

type v170TypedCatalogProvider struct {
	id          string
	chat        []*goai.Model
	classifiers []*goai.ClassifierModel
}

func (p v170TypedCatalogProvider) ID() string                  { return p.id }
func (p v170TypedCatalogProvider) StaticModels() []*goai.Model { return p.chat }
func (p v170TypedCatalogProvider) StaticModelEntry() *goai.ModelsStoreEntry {
	return &goai.ModelsStoreEntry{Models: p.chat, ClassifierModels: p.classifiers}
}
func (p v170TypedCatalogProvider) RefreshModels(goai.ModelRefreshContext) ([]*goai.Model, error) {
	return p.chat, nil
}
func (p v170TypedCatalogProvider) RefreshModelEntry(goai.ModelRefreshContext) (*goai.ModelsStoreEntry, error) {
	return p.StaticModelEntry(), nil
}

// Pinned unchanged classifier-models.test.ts cases at v1.7.0 through public
// ModelRuntime, typed catalog, Classify and generated catalog paths.
func TestV170ClassifierModelsUnchangedOriginal(t *testing.T) {
	chat := &goai.Model{ID: "shared", Name: "shared", Provider: "v170", Api: "v170-chat", Input: []string{"text"}, Cost: goai.ModelCost{}, ContextWindow: 1000, MaxTokens: 100}
	classifier := &goai.ClassifierModel{ID: "shared", Type: "classifier", Name: "shared", Provider: "v170", Api: "v170-classifier", Input: []string{"text"}, Cost: goai.ModelCost{}, ContextWindow: 1000}
	runtime := goai.NewModelRuntime(nil)
	runtime.SetProvider(v170TypedCatalogProvider{id: "v170", chat: []*goai.Model{chat}, classifiers: []*goai.ClassifierModel{classifier}})
	if runtime.GetModel("v170", "shared").ID != chat.ID || goai.GetModelType(runtime.GetModel("v170", "shared")) != goai.ModelTypeChat {
		t.Fatal("chat lookup")
	}
	if runtime.GetModelOfType(goai.ModelTypeClassifier, "v170", "shared") == nil || len(runtime.GetModelsOfType(goai.ModelTypeClassifier, "v170")) != 1 || len(runtime.GetAllModels("v170")) != 2 {
		t.Fatal("typed lookup separation")
	}

	wrong := *chat
	result, err := goai.Classify((*goai.ClassifierModel)(nil), goai.ClassifierContext{}, nil)
	if err != nil || result == nil || result.StopReason != goai.StopReasonError || result.ErrorMessage != "nil classifier model" {
		t.Fatalf("nil classifier = %#v, %v", result, err)
	}
	_ = wrong

	goai.RegisterBuiltinModels()
	goai.RegisterBuiltinClassifierModels()
	jev := goai.GetClassifierModel(goai.ClassifierProviderTypeSafe, "jev-latest")
	if jev == nil || jev.Type != "classifier" || jev.Api != goai.ClassifierApiTypeSafeSystemOne || jev.ContextWindow != 64000 || goai.GetModel("typesafe", "jev-latest") != nil || !reflect.DeepEqual(goai.ListClassifierModels(goai.ClassifierProviderTypeSafe), []*goai.ClassifierModel{jev}) {
		t.Fatalf("typesafe catalog = %#v", jev)
	}

	t.Run("routes generated classifier models", func(t *testing.T) {
		for _, tc := range []struct {
			provider   goai.ClassifierProvider
			id, path   string
			wantWindow int
			api        goai.ClassifierApi
		}{
			{goai.ClassifierProviderVercelAIGateway, "typesafe-ai/jev", "https://ai-gateway.vercel.sh/typesafe/v1/systemone", 32000, goai.ClassifierApiTypeSafeSystemOne},
			{goai.ClassifierProviderOpenCode, "jev-1.13", "https://opencode.ai/inference/systemone/v1/systemone", 64000, goai.ClassifierApiTypeSafeSystemOne},
			{goai.ClassifierProviderOpenCode, "jev-1.13-free", "https://opencode.ai/inference/systemone/v1/systemone", 64000, goai.ClassifierApiTypeSafeSystemOne},
		} {
			model := goai.GetClassifierModel(tc.provider, tc.id)
			if model == nil || model.Api != tc.api || model.ContextWindow != tc.wantWindow || goai.GetModel(goai.Provider(tc.provider), tc.id) != nil {
				t.Fatalf("%s/%s = %#v", tc.provider, tc.id, model)
			}
			var requestURL, auth string
			result, err := goai.Classify(model, goai.ClassifierContext{State: map[string]any{"text": "yes"}, Questions: map[string]goai.ClassifierQuestion{"approved": {Type: "bool", Instructions: "Does this express approval?", Criteria: goai.ClassifierBoolCriteria{True: "Approval", False: "No approval"}}}}, &goai.ClassifierOptions{APIKey: "secret", HTTPClient: &http.Client{Transport: roundTripFuncV170(func(req *http.Request) (*http.Response, error) {
				requestURL, auth = req.URL.String(), req.Header.Get("Authorization")
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"model":"jev","answers":{"approved":{"type":"noul","noul":0.8}}}`)), Request: req}, nil
			})}})
			if err != nil || result.StopReason != goai.StopReasonStop || result.Answers["approved"].Probability != .8 || requestURL != tc.path || auth != "Bearer secret" {
				t.Fatalf("%s = %#v %v url=%s auth=%s", tc.id, result, err, requestURL, auth)
			}
		}
	})

	luna := goai.GetClassifierModel(goai.ClassifierProviderOpenAI, "gpt-6-luna")
	if luna == nil || luna.Api != goai.ClassifierApiOpenAIDecisions || !reflect.DeepEqual(luna.Input, []string{"text", "image"}) || luna.ContextWindow != 922000 || goai.GetModel(goai.ProviderOpenAI, "gpt-6-luna").Api != goai.ApiOpenAIResponses {
		t.Fatalf("luna = %#v", luna)
	}

	textOnly := &goai.ClassifierModel{ID: "text-only", Provider: "v170", Api: "unregistered", Input: []string{"text"}}
	result, err = goai.Classify(textOnly, goai.ClassifierContext{Images: []goai.ImageContent{{Type: "image", MimeType: "image/png", Data: "aW1hZ2U="}}}, nil)
	if err != nil || result.StopReason != goai.StopReasonError || result.ErrorMessage != "Model v170/text-only does not accept image input" {
		t.Fatalf("image rejection = %#v %v", result, err)
	}
	result, err = goai.Classify(textOnly, goai.ClassifierContext{}, nil)
	if err != nil || result.StopReason != goai.StopReasonError {
		t.Fatalf("without image = %#v %v", result, err)
	}

	request := 0
	result, err = goai.Classify(luna, goai.ClassifierContext{State: map[string]any{"text": "yes"}, Questions: map[string]goai.ClassifierQuestion{"approved": {Type: "bool", Criteria: goai.ClassifierBoolCriteria{True: "yes", False: "no"}}}, Images: []goai.ImageContent{{Type: "image", MimeType: "image/png", Data: "aW1hZ2U="}}}, &goai.ClassifierOptions{APIKey: "secret", HTTPClient: &http.Client{Transport: roundTripFuncV170(func(req *http.Request) (*http.Response, error) {
		request++
		if req.URL.String() != "https://api.openai.com/v1/decisions" {
			t.Errorf("url %s", req.URL)
		}
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"answers":[{"type":"predicate","name":"approved","probability":0.8}]}`)), Request: req}, nil
	})}})
	if err != nil || request != 1 || result.Answers["approved"].Probability != .8 {
		t.Fatalf("decisions=%#v %v requests=%d", result, err, request)
	}
}

type roundTripFuncV170 func(*http.Request) (*http.Response, error)

func (f roundTripFuncV170) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
