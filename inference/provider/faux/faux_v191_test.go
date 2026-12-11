package faux

import (
	"encoding/json"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// pi v1.9.1 src/providers/faux.ts publishes rank and label as optional model metadata.
func TestV191FauxModelRankLabel(t *testing.T) {
	rank := 0.0
	const provider = "faux-rank-v191"
	r := Register(&Options{Api: provider, Provider: provider, Models: []ModelDef{{ID: "first", Rank: &rank, Label: "preset"}, {ID: "second"}}})
	defer r.Unregister()
	rank = 99 // Registration must own the copied scalar.
	for _, row := range []*goai.Model{r.GetModel("first"), goai.GetModel(provider, "first")} {
		data, err := json.Marshal(row)
		var fields map[string]any
		if err != nil || json.Unmarshal(data, &fields) != nil || fields["rank"] != 0.0 || fields["label"] != "preset" {
			t.Fatalf("rank/label not preserved: %s (%v)", data, err)
		}
	}
	data, err := json.Marshal(r.GetModel("second"))
	var fields map[string]any
	if err != nil || json.Unmarshal(data, &fields) != nil {
		t.Fatal("could not marshal optional metadata")
	}
	if _, ok := fields["rank"]; ok {
		t.Fatal("rank present for an unranked model")
	}
	if _, ok := fields["label"]; ok {
		t.Fatal("label present for an unlabelled model")
	}
}
