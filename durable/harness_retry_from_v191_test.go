package durable

import "testing"

// pi v1.9.1 harness/live.ts migrates retry clocks from v1–v3. Reading through
// the view must not write or alter the stored v3 SQLite document.
func TestV191LiveRetryMigrationWithoutReadWrite(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h := openHarness(t, b.store, Options{})
		c, err := h.Conversation(bg, 1)
		if err != nil {
			t.Fatal(err)
		}
		old := JSON{"generation": JSON{"attempt": 2, "retry": JSON{"at": 300, "error": "provider"}}, "compactions": []any{
			JSON{"taskId": 9, "trigger": "manual", "attempt": 1, "retry": JSON{"at": 400, "error": "summary"}},
			JSON{"taskId": 10, "trigger": "manual", "attempt": 2, "retry": JSON{"from": 370, "at": 500, "error": "declared"}},
		}}
		if _, err = h.session.Commit(bg, func(tx *Tx) (any, error) {
			id, e := tx.mintID()
			if e != nil {
				return nil, e
			}
			_, e = tx.createDocumentRecord(Document{ID: id, Kind: "pi.live", Scope: "conversation", Owner: 1, Version: 3, History: "latest", Fork: "initial", Value: old})
			return nil, e
		}); err != nil {
			t.Fatal(err)
		}
		before, err := h.Snapshot(bg)
		if err != nil {
			t.Fatal(err)
		}
		got, exists, err := c.SnapshotDefinition(bg, LiveDoc(), nil)
		if err != nil || !exists {
			t.Fatal(exists, err)
		}
		require := func(value JSON, from, at int) {
			t.Helper()
			r := generationObject(value["retry"])
			if !equalJSONValue(r["from"], from) || !equalJSONValue(r["at"], at) {
				t.Fatalf("retry clock %v want %d–%d", r, from, at)
			}
		}
		value := got.Copy()
		object := generationObject(value)
		require(generationObject(object["generation"]), 300, 300)
		compactions := object["compactions"].([]any)
		require(generationObject(compactions[0]), 400, 400)
		require(generationObject(compactions[1]), 370, 500)
		after, err := h.Snapshot(bg)
		if err != nil || after.Seq != before.Seq {
			t.Fatal("migration mutated SQLite during read", err)
		}
		if _, err = h.session.Commit(bg, func(tx *Tx) (any, error) { _, e := builtin(tx, c.ID(), "pi.live"); return nil, e }); err != nil {
			t.Fatal(err)
		}
		written, err := h.Snapshot(bg)
		if err != nil {
			t.Fatal(err)
		}
		for _, doc := range written.Documents {
			if doc.Kind == "pi.live" {
				if doc.Version != 4 || !equalJSONValue(doc.Value, object) {
					t.Fatalf("write did not persist v4 projection: %+v", doc)
				}
				return
			}
		}
		t.Fatal("stored live document missing")
	})
}
