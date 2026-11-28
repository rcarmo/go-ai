package main

import (
	"regexp"
	"strings"
	"testing"
)

// Source: pi v1.7.0 packages/ai/test/opencode-model-generation.test.ts.
// The Go generator consumes the published models.generated.js rather than the
// upstream models.dev preprocessor; this verifies the published protocol/base
// choices survive the public native generation path.
func TestSourceV170OpenCodePublishedProtocolProjection(t *testing.T) {
	base := "https://example.test/zen"
	entries := map[string]map[string]modelEntry{"opencode": {
		"chat":      {ID: "chat", Name: "chat", Provider: "opencode", Type: "chat", Api: "openai-completions", BaseURL: base + "/openai/v1"},
		"responses": {ID: "responses", Name: "responses", Provider: "opencode", Type: "chat", Api: "openai-responses", BaseURL: base + "/openai/v1"},
		"messages":  {ID: "messages", Name: "messages", Provider: "opencode", Type: "chat", Api: "anthropic-messages", BaseURL: base + "/anthropic"},
		"gemini":    {ID: "gemini", Name: "gemini", Provider: "opencode", Type: "chat", Api: "google-generative-ai", BaseURL: base + "/google/v1beta"},
		"both":      {ID: "both", Name: "both", Provider: "opencode", Type: "chat", Api: "anthropic-messages", BaseURL: base + "/anthropic"},
	}}
	generated := generateGoSource(entries, 5, "chat")
	for id, endpoint := range map[string][2]string{
		"chat":      {"openai-completions", base + "/openai/v1"},
		"responses": {"openai-responses", base + "/openai/v1"},
		"messages":  {"anthropic-messages", base + "/anthropic"},
		"gemini":    {"google-generative-ai", base + "/google/v1beta"},
		"both":      {"anthropic-messages", base + "/anthropic"},
	} {
		match := regexp.MustCompile(`ID:\s+"` + regexp.QuoteMeta(id) + `"`).FindStringIndex(generated)
		if match == nil {
			t.Fatalf("generated model %q absent", id)
		}
		start := match[0]
		end := strings.Index(generated[start:], "\n\t}")
		if end < 0 {
			t.Fatalf("generated model %q row unterminated", id)
		}
		row := generated[start : start+end]
		apiMatches := regexp.MustCompile(`Api:\s+"` + regexp.QuoteMeta(endpoint[0]) + `"`).MatchString(row)
		baseMatches := regexp.MustCompile(`BaseURL:\s+"` + regexp.QuoteMeta(endpoint[1]) + `"`).MatchString(row)
		if !apiMatches || !baseMatches {
			t.Fatalf("model %q endpoint row=%s", id, row)
		}
	}
}
