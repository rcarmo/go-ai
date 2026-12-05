package goai

import "slices"

// Model snapshots may outlive the caller's catalog and its credential scope.
// Copy optional scalars rather than treating a nil flag as false.
func cloneCompatBools(fields ...**bool) {
	for _, field := range fields {
		if *field != nil {
			*field = new(**field)
		}
	}
}

func cloneCompletionsCompat(source *OpenAICompletionsCompat) *OpenAICompletionsCompat {
	if source == nil {
		return nil
	}
	copy := *source
	cloneCompatBools(
		&copy.SupportsStore,
		&copy.SupportsDeveloperRole,
		&copy.SupportsReasoningEffort,
		&copy.SupportsUsageInStreaming,
		&copy.SupportsFinishReason,
		&copy.RequiresToolResultName,
		&copy.RequiresAssistantAfterToolResult,
		&copy.RequiresNonNullAssistantContent,
		&copy.RequiresToolsWithToolHistory,
		&copy.RequiresThinkingAsText,
		&copy.RequiresReasoningContentOnAssistantMessages,
		&copy.SupportsThinkingTokenBudget,
		&copy.ZaiToolStream,
		&copy.SupportsStrictMode,
		&copy.SupportsMidConvoSystemMessages,
		&copy.SupportsMidConvoToolAdditions,
		&copy.SupportsOpenAIGrammarTools,
		&copy.SendSessionAffinityHeaders,
		&copy.SupportsLongCacheRetention,
		&copy.SupportsTemperature,
	)
	if source.VLLMPriority != nil {
		copy.VLLMPriority = new(*source.VLLMPriority)
	}
	copy.OpenRouterRouting = cloneSamplingParams(source.OpenRouterRouting)
	copy.VercelGatewayRouting = cloneSamplingParams(source.VercelGatewayRouting)
	copy.ChatTemplateArgs = cloneTemplateValues(source.ChatTemplateArgs)
	copy.ChatTemplateKwargs = cloneTemplateValues(source.ChatTemplateKwargs)
	return &copy
}

func cloneTemplateValues(source map[string]ChatTemplateKwargValue) map[string]ChatTemplateKwargValue {
	if source == nil {
		return nil
	}
	out := make(map[string]ChatTemplateKwargValue, len(source))
	for k, v := range source {
		v.Value = cloneSamplingValue(v.Value)
		out[k] = v
	}
	return out
}

func cloneAnthropicCompat(source *AnthropicMessagesCompat) *AnthropicMessagesCompat {
	if source == nil {
		return nil
	}
	copy := *source
	cloneCompatBools(
		&copy.SupportsMessageThreads,
		&copy.SupportsToolReferences,
		&copy.SupportsEagerToolInputStreaming,
		&copy.SupportsLongCacheRetention,
		&copy.AllowEmptySignature,
		&copy.SupportsStrictTools,
		&copy.SupportsCacheControlOnTools,
		&copy.SendSessionAffinityHeaders,
		&copy.SupportsTemperature,
		&copy.ForceAdaptiveThinking,
		&copy.SupportsMidConvoEffort,
		&copy.SupportsMidConvoSystemMessages,
		&copy.SupportsMidConvoToolChanges,
	)
	copy.AllowedFallbackModels = slices.Clone(source.AllowedFallbackModels)
	for i := range copy.AllowedFallbackModels {
		copy.AllowedFallbackModels[i].Cost = cloneModelCost(copy.AllowedFallbackModels[i].Cost)
	}
	return &copy
}
