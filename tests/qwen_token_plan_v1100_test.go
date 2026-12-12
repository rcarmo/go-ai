package goai_test

import (
	"slices"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// pi v1.10.0 qwen-token-plan-models.test.ts:355–391.
func TestV1100QwenThinkingToggleAndBudget(t *testing.T) {
	for _, provider := range []goai.Provider{goai.ProviderQwenTokenPlan, goai.ProviderQwenTokenPlanCN, goai.ProviderQwenTokenPlanIndividual, goai.Provider("qwen-token-plan-individual-cn")} {
		for _, id := range []string{"qwen3.8-flash", "qwen3.8-max"} {
			t.Run(string(provider)+"/"+id, func(t *testing.T) {
				model := requireModel(t, provider, id)
				if got := goai.ClampThinkingLevel(model, goai.ThinkingOff); got != goai.ThinkingOff {
					t.Fatalf("off clamps to %q", got)
				}
				off := qwenStreamPayload(t, provider, id, goai.ThinkingLevel(goai.ThinkingOff))
				assertCompletionsPayloadField(t, off, "enable_thinking", "false")
				assertCompletionsPayloadField(t, off, "reasoning_effort", "")
				assertCompletionsPayloadField(t, off, "thinking_budget", "")
				medium := qwenStreamPayload(t, provider, id, goai.ThinkingMedium)
				assertCompletionsPayloadField(t, medium, "reasoning_effort", `"medium"`)
				assertCompletionsPayloadField(t, medium, "thinking_budget", "")
			})
		}
	}
	for _, id := range []string{"glm-5.2", "glm-5.3"} {
		if slices.Contains(goai.GetSupportedThinkingLevels(requireModel(t, goai.ProviderQwenTokenPlanIndividual, id)), goai.ThinkingOff) {
			t.Errorf("%s unexpectedly supports off", id)
		}
	}
	for _, id := range []string{"qwen3.6-flash", "qwen3.7-max", "qwen3.7-plus"} {
		t.Run(id, func(t *testing.T) {
			payload := qwenStreamPayload(t, goai.ProviderQwenTokenPlanIndividual, id, goai.ThinkingMedium)
			assertCompletionsPayloadField(t, payload, "enable_thinking", "true")
			assertCompletionsPayloadField(t, payload, "thinking_budget", "8192")
			assertCompletionsPayloadField(t, payload, "reasoning_effort", "")
		})
	}
}
