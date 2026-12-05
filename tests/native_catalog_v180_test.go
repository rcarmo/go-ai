package goai_test

import (
	"reflect"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func TestV180NativeCatalogAliasesAndRemovals(t *testing.T) {
	goai.RegisterBuiltinModels()
	for _, id := range []string{"claude-haiku-4-5", "claude-haiku-4-5-20251001"} {
		m := requireModel(t, goai.ProviderAnthropic, id)
		if m.ID != id || m.Api != goai.ApiAnthropicMessages || m.ContextWindow != 200000 || m.MaxTokens != 64000 || !m.Reasoning {
			t.Fatalf("Haiku alias %s: %#v", id, m)
		}
	}
	for _, tc := range []struct {
		provider goai.Provider
		id       string
	}{
		{goai.ProviderAnthropic, "claude-sonnet-4-5"},
		{goai.ProviderAnthropic, "claude-sonnet-4-5-20250929"},
		{goai.ProviderOpenCodeGo, "kimi-k2.7-code"},
		{goai.ProviderBaseten, "zai-org/GLM-5.2-Fast"},
		{goai.ProviderZAICodingCN, "glm-4.6v"},
	} {
		if m := goai.GetModel(tc.provider, tc.id); m != nil {
			t.Errorf("removed model %s/%s remains: %#v", tc.provider, tc.id, m)
		}
	}
}

// Source: packages/ai/test/providers.test.ts and zai-coding-plan-models.test.ts.
func TestV180NativeCatalogCapabilitiesAndReferencePrices(t *testing.T) {
	goai.RegisterBuiltinModels()
	flash := requireModel(t, goai.ProviderDeepSeek, "deepseek-flash")
	pro := requireModel(t, goai.ProviderDeepSeek, "deepseek-v4-pro")
	sonnet := requireModel(t, goai.ProviderAnthropic, "claude-sonnet-4-6")
	if flash.CompletionsCompat == nil || flash.CompletionsCompat.SupportsMidConvoSystemMessages == nil || !*flash.CompletionsCompat.SupportsMidConvoSystemMessages ||
		pro.CompletionsCompat == nil || pro.CompletionsCompat.SupportsMidConvoSystemMessages != nil ||
		(sonnet.AnthropicCompat != nil && sonnet.AnthropicCompat.SupportsMidConvoSystemMessages != nil) {
		t.Fatal("mid-conversation system capability differs from the published catalog")
	}
	cnFlash := requireModel(t, goai.ProviderZAICodingCN, "glm-5.3-flash")
	if cnFlash.Api != goai.ApiOpenAICompletions || cnFlash.BaseURL != "https://open.bigmodel.cn/api/coding/paas/v4" || !cnFlash.Reasoning || !reflect.DeepEqual(cnFlash.Input, []string{"text", "image"}) || cnFlash.ContextWindow != 1_000_000 || cnFlash.MaxTokens != 131_072 || cnFlash.Cost.Input != .15 || cnFlash.Cost.Output != .5 || cnFlash.Cost.CacheRead != .03 || cnFlash.Cost.CacheWrite != 0 {
		t.Fatalf("GLM-5.3 Flash: %#v", cnFlash)
	}
	for _, provider := range []goai.Provider{goai.ProviderZAI, goai.ProviderZAICodingCN} {
		for _, id := range []string{"glm-5.3", "glm-5.4"} {
			m := requireModel(t, provider, id)
			if m.Cost.Input != 1.4 || m.Cost.Output != 4.4 || m.Cost.CacheRead != .26 || m.Cost.CacheWrite != 0 {
				t.Errorf("%s/%s reference price: %+v", provider, id, m.Cost)
			}
		}
	}
}

func TestV180NativeClassifierCatalogMetadataIsDetached(t *testing.T) {
	goai.RegisterBuiltinClassifierModels()
	for i := 0; i < 2; i++ {
		row := goai.GetClassifierModel("radius", "jev")
		if row == nil || row.Api != goai.ClassifierApiPiDecision || row.Enabled == nil || !*row.Enabled || row.Lab != "TypeSafe" || row.ContextWindow != 262144 || !reflect.DeepEqual(row.Providers, []goai.ModelProviderInfo{{ID: "openrouter", Name: "OpenRouter", Credential: "radius", Source: "radius"}}) {
			t.Fatalf("Radius Jev metadata: %#v", row)
		}
		*row.Enabled = false
		row.Providers[0].ID = "changed"
	}
}
