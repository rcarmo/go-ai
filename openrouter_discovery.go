package goai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type openRouterDiscoveryRow struct {
	openRouterCatalogEntry
	Name      string   `json:"name"`
	Params    []string `json:"supported_parameters"`
	Endpoints []string `json:"endpoints"`
	Arch      struct {
		Modality string   `json:"modality"`
		Input    []string `json:"input_modalities"`
		Output   []string `json:"output_modalities"`
	} `json:"architecture"`
	Reasoning *struct {
		Mandatory bool     `json:"mandatory"`
		Efforts   []string `json:"supported_efforts"`
	} `json:"reasoning"`
}

// BuildOpenRouterCatalog converts the three OpenRouter model listing arrays
// (default, image and decisions) into independent operation-specific records.
// A nil listing is empty. This function does not fetch models, personalise
// a catalog, or replace the published built-in records.
func BuildOpenRouterCatalog(chat, images, decisions []byte) (*ModelsStoreEntry, error) {
	chatRows, err := decodeOpenRouterDiscoveryList(chat, "chat")
	if err != nil {
		return nil, err
	}
	imageRows, err := decodeOpenRouterDiscoveryList(images, "image")
	if err != nil {
		return nil, err
	}
	decisionRows, err := decodeOpenRouterDiscoveryList(decisions, "decision")
	if err != nil {
		return nil, err
	}
	catalog := &ModelsStoreEntry{Models: []*Model{}, ImageModels: []*ImageModel{}, ClassifierModels: []*ClassifierModel{}}
	for _, row := range chatRows {
		if row.ID == "" || !slices.Contains(row.Params, "tools") {
			continue
		}
		input := []string{"text"}
		if strings.Contains(row.Arch.Modality, "image") {
			input = append(input, "image")
		}
		api, base := ApiOpenAICompletions, openRouterCatalogBaseURL
		if strings.HasPrefix(strings.TrimPrefix(row.ID, "~"), "anthropic/") && !strings.HasSuffix(row.ID, ":batch") {
			api, base = ApiAnthropicMessages, "https://openrouter.ai/api"
		}
		maxTokens := row.Top.MaxTokens
		if maxTokens <= 0 {
			maxTokens = 4096
		}
		catalog.Models = append(catalog.Models, &Model{
			ID: row.ID, Type: "chat", Name: row.Name, Api: api, Provider: ProviderOpenRouter, BaseURL: base,
			Reasoning: slices.Contains(row.Params, "reasoning"), ThinkingLevelMap: row.thinkingLevels(), Input: input,
			Cost: openRouterCatalogCost(row.Pricing), ContextWindow: row.contextWindow(), MaxTokens: maxTokens,
		})
	}
	seenImages := make(map[string]bool)
	for _, row := range imageRows {
		output := openRouterModalities(row.Arch.Output)
		if row.ID == "" || seenImages[row.ID] || !slices.Contains(output, "image") {
			continue
		}
		seenImages[row.ID] = true
		api := ImageApiOpenRouterChat
		if slices.Contains(row.Endpoints, "/api/v1/images") && !slices.Contains(row.Endpoints, "/api/v1/chat/completions") {
			api = ImageApiOpenRouter
		}
		cost := openRouterCatalogCost(row.Pricing)
		if row.Pricing != nil && row.Pricing.ImageOutput != nil {
			var price string
			_ = json.Unmarshal(row.Pricing.ImageOutput, &price)
			cost.ImageOutput = new(openRouterRate(price, cost.Output))
		}
		catalog.ImageModels = append(catalog.ImageModels, &ImageModel{
			ID: row.ID, Type: "image", Name: row.Name, Api: api, Provider: ImageProviderOpenRouter, BaseURL: openRouterCatalogBaseURL,
			Input: row.inputModalities(), Output: output, Cost: cost,
		})
	}
	seenDecisions := make(map[string]bool)
	for _, row := range decisionRows {
		if row.ID == "" || seenDecisions[row.ID] || !slices.Contains(row.Arch.Output, "decisions") {
			continue
		}
		seenDecisions[row.ID] = true
		catalog.ClassifierModels = append(catalog.ClassifierModels, &ClassifierModel{
			ID: row.ID, Type: "classifier", Name: row.Name, Api: ClassifierApiTypeSafeSystemOne, Provider: ClassifierProviderOpenRouter,
			BaseURL: openRouterCatalogBaseURL, Input: row.inputModalities(), Cost: openRouterCatalogCost(row.Pricing), ContextWindow: row.contextWindow(),
			Compat: &SystemOneCompat{ImageInput: "state-image-urls", SendImageOptInHeader: new(false)},
		})
	}
	return catalog, nil
}

func decodeOpenRouterDiscoveryList(raw []byte, kind string) ([]openRouterDiscoveryRow, error) {
	if raw == nil {
		return nil, nil
	}
	if len(raw) > openRouterCatalogByteLimit {
		return nil, fmt.Errorf("OpenRouter %s listing exceeds limit", kind)
	}
	raw = bytes.TrimSpace(raw)
	var rows []openRouterDiscoveryRow
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &rows) != nil {
		return nil, fmt.Errorf("invalid OpenRouter %s listing", kind)
	}
	return rows, nil
}

func openRouterModalities(raw []string) []string {
	var out []string
	for _, m := range raw {
		if (m == "text" || m == "image") && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

func (r openRouterDiscoveryRow) inputModalities() []string {
	if input := openRouterModalities(r.Arch.Input); len(input) > 0 {
		return input
	}
	return []string{"text"}
}

func (r openRouterDiscoveryRow) contextWindow() int {
	if r.Top.Context > 0 {
		return r.Top.Context
	}
	if r.Context > 0 {
		return r.Context
	}
	return 4096
}

func (r openRouterDiscoveryRow) thinkingLevels() map[ModelThinkingLevel]*string {
	if r.Reasoning == nil {
		return nil
	}
	levels := [...]ThinkingLevel{ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}
	out := make(map[ModelThinkingLevel]*string, len(levels)+1)
	known := slices.Contains(r.Reasoning.Efforts, "none")
	for _, level := range levels {
		out[ModelThinkingLevel(level)] = nil
		if slices.Contains(r.Reasoning.Efforts, string(level)) {
			known = true
			out[ModelThinkingLevel(level)] = new(string(level))
		}
	}
	if !known {
		if r.Reasoning.Mandatory {
			return map[ModelThinkingLevel]*string{ThinkingOff: nil}
		}
		return nil
	}
	out[ThinkingOff] = nil
	if !r.Reasoning.Mandatory {
		out[ThinkingOff] = new("none")
	}
	return out
}
