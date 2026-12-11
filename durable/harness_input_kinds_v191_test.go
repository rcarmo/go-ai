package durable

import (
	"context"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// v1.9.1 harness-input-entries.test.ts:139–150. Custom pi-prefixed metadata
// is not authority to write a native control entry.
func TestV191InputCustomPiKind(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		ref, opts := setupFakeAPI(t, func(context.Context, *goai.Model, *goai.Context, *goai.StreamOptions) <-chan goai.Event {
			ch := make(chan goai.Event, 1)
			ch <- terminal("hi")
			close(ch)
			return ch
		})
		h := openHarness(t, b.store, opts)
		c := root(t, h, ref)
		for _, kind := range []string{"", "pi.system", "pi.compaction", "pi.reset"} {
			if _, err := c.Submit(bg, Input{Content: "no", Entry: &Entry{Kind: kind}}); err == nil {
				t.Errorf("invalid metadata kind admitted: %q", kind)
			}
		}
		sub, err := c.Submit(bg, Input{Content: "hi", Entry: &Entry{Kind: "pi.harness.input", Data: JSON{"author": "ann"}, HasData: true}})
		if err != nil {
			t.Fatal(err)
		}
		settled, err := sub.Wait(bg)
		if err != nil || settled.Record.Status != "done" || settled.Record.Entry == 0 {
			t.Fatal(settled.Record, err)
		}
		page, err := c.Entries(bg, EntryQuery{}, 100, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Items {
			if row.ID == settled.Record.Entry {
				if row.Kind != "pi.harness.input" || !row.HasData || !equalJSONValue(row.Data, JSON{"author": "ann"}) || len(row.Model) != 1 || row.Model[0].Role != goai.RoleUser {
					t.Fatal(row)
				}
				return
			}
		}
		t.Fatal("settlement input entry not found")
	})
}

func TestV191HookCustomPiTaskKind(t *testing.T) {
	if afterRunBuiltinKind("pi.application") {
		t.Fatal("custom task classified as built-in")
	}
	for _, kind := range []string{"pi.generation", "pi.tool", "pi.compaction", nestedToolKind, "task.pi.subagent-reporter"} {
		if !afterRunBuiltinKind(kind) {
			t.Errorf("built-in %q would be admitted", kind)
		}
	}
}
