package goai

import (
	"sort"
	"sync"
)

type ClassifierApi string

type ClassifierProvider string

const (
	ClassifierApiOpenAIDecisions          ClassifierApi      = "openai-decisions"
	ClassifierApiPiDecision               ClassifierApi      = "pi-decision"
	ClassifierProviderOpenAI              ClassifierProvider = "openai"
	ClassifierApiTypeSafeSystemOne        ClassifierApi      = "typesafe-system-one"
	ClassifierApiCloudflareWorkersAI      ClassifierApi      = "cloudflare-workers-ai-system-one"
	ClassifierApiLlamaCPP                 ClassifierApi      = "llama-cpp-classify"
	ClassifierProviderTypeSafe            ClassifierProvider = "typesafe"
	ClassifierProviderOpenRouter          ClassifierProvider = "openrouter"
	ClassifierProviderCloudflareWorkersAI ClassifierProvider = "cloudflare-workers-ai"
	ClassifierProviderVercelAIGateway     ClassifierProvider = "vercel-ai-gateway"
	ClassifierProviderOpenCode            ClassifierProvider = "opencode"
	ClassifierProviderOpenCodeGo          ClassifierProvider = "opencode-go"
	ClassifierProviderBaseten             ClassifierProvider = "baseten"
)

// SystemOneCompat overrides service defaults for classifier image transport.
type SystemOneCompat struct {
	ImageInput           string `json:"imageInput,omitempty"` // assets, images, or state-image-urls
	SendImageOptInHeader *bool  `json:"sendImageOptInHeader,omitempty"`
}

type ClassifierModel struct {
	ID            string              `json:"id"`
	Type          string              `json:"type,omitempty"`
	Name          string              `json:"name"`
	Api           ClassifierApi       `json:"api"`
	Provider      ClassifierProvider  `json:"provider"`
	BaseURL       string              `json:"baseUrl,omitempty"`
	Headers       map[string]string   `json:"headers,omitempty"`
	Input         []string            `json:"input,omitempty"`
	Enabled       *bool               `json:"enabled,omitempty"`
	Lab           string              `json:"lab,omitempty"`
	Providers     []ModelProviderInfo `json:"providers,omitempty"`
	Cost          ModelCost           `json:"cost"`
	ContextWindow int                 `json:"contextWindow"`
	MaxTokens     int                 `json:"maxTokens,omitempty"`
	Compat        *SystemOneCompat    `json:"compat,omitempty"`
}

var (
	classifierRegistryMu sync.RWMutex
	classifierModels     = map[string]*ClassifierModel{}
)

func ClearClassifierModels() {
	classifierRegistryMu.Lock()
	defer classifierRegistryMu.Unlock()
	for key := range classifierModels {
		delete(classifierModels, key)
	}
}

func RegisterClassifierModel(m *ClassifierModel) {
	if m == nil || m.Provider == "" || m.ID == "" {
		return
	}
	classifierRegistryMu.Lock()
	defer classifierRegistryMu.Unlock()
	classifierModels[string(m.Provider)+"/"+m.ID] = cloneClassifierModel(m)
}

func GetClassifierModel(provider ClassifierProvider, id string) *ClassifierModel {
	if entries, known := runtimeClassifierCatalogs(provider)[provider]; known {
		for _, model := range entries {
			if model.ID == id {
				return model
			}
		}
		return nil
	}
	classifierRegistryMu.RLock()
	defer classifierRegistryMu.RUnlock()
	return cloneClassifierModel(classifierModels[string(provider)+"/"+id])
}

func ListClassifierModels(provider ClassifierProvider) []*ClassifierModel {
	catalogs := runtimeClassifierCatalogs(provider)
	out := []*ClassifierModel{}
	for _, models := range catalogs {
		out = append(out, models...)
	}
	classifierRegistryMu.RLock()
	defer classifierRegistryMu.RUnlock()
	for _, model := range classifierModels {
		if _, overridden := catalogs[model.Provider]; !overridden && (provider == "" || model.Provider == provider) {
			out = append(out, cloneClassifierModel(model))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider == out[j].Provider {
			return out[i].ID < out[j].ID
		}
		return out[i].Provider < out[j].Provider
	})
	return out
}

func ListClassifierProviders() []ClassifierProvider {
	seen := map[ClassifierProvider]bool{}
	for _, model := range ListClassifierModels("") {
		seen[model.Provider] = true
	}
	out := make([]ClassifierProvider, 0, len(seen))
	for provider := range seen {
		out = append(out, provider)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func cloneClassifierModel(model *ClassifierModel) *ClassifierModel {
	if model == nil {
		return nil
	}
	copy := *model
	if model.Compat != nil {
		compat := *model.Compat
		if compat.SendImageOptInHeader != nil {
			value := *compat.SendImageOptInHeader
			compat.SendImageOptInHeader = &value
		}
		copy.Compat = &compat
	}
	copy.Input = append([]string{}, model.Input...)
	if model.Enabled != nil {
		copy.Enabled = new(*model.Enabled)
	}
	copy.Providers = append([]ModelProviderInfo(nil), model.Providers...)
	copy.Cost = cloneModelCost(model.Cost)
	if model.Headers != nil {
		copy.Headers = map[string]string{}
		for key, value := range model.Headers {
			copy.Headers[key] = value
		}
	}
	return &copy
}
