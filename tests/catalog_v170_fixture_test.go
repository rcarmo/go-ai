package goai_test

import (
	"encoding/json"
	"os"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Keep historical request and capability checks independent of today's public
// registry. The records are from the verified v1.7.0 package.
func retiredChatModelV170(t *testing.T, provider goai.Provider, id string) *goai.Model {
	t.Helper()
	data, err := os.ReadFile("testdata/catalog-v170-retired.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows map[string]json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	var row struct {
		goai.Model
		Compat json.RawMessage `json:"compat"`
	}
	if err := json.Unmarshal(rows[string(provider)+"/"+id], &row); err != nil {
		t.Fatal(err)
	}
	if row.Provider != provider || row.ID != id {
		t.Fatalf("wrong model identity: %s/%s", row.Provider, row.ID)
	}
	var target any
	switch row.Api {
	case goai.ApiAnthropicMessages:
		target = &row.AnthropicCompat
	case goai.ApiOpenAICompletions:
		target = &row.CompletionsCompat
	default:
		t.Fatalf("unsupported fixture API: %s", row.Api)
	}
	if len(row.Compat) != 0 {
		if err := json.Unmarshal(row.Compat, target); err != nil {
			t.Fatal(err)
		}
	}
	return &row.Model
}
