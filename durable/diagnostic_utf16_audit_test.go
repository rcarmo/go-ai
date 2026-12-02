package durable

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func TestCanonicalToolMixedDiagnosticUTF16DecoratedReopen(t *testing.T) {
	store, err := newTestSQLite(t)
	if err != nil {
		t.Fatal(err)
	}
	bad := toolUTF16Scalar(t, `"\ud800"`).WTF8()
	registry := NewRegistry()
	if err := registry.Register(ToolRegistration{Definition: goai.Tool{Name: "mixed-diagnostic", Parameters: json.RawMessage(`{"type":"object"}`)}, Implementation: "mixed.diagnostic", Version: 1, ReplaySafe: true, Execute: func(context.Context, any, *ToolAPI) (ToolResult, error) {
		return ToolResult{IsError: true, Content: "ordinary summary", Diagnostics: []ToolDiagnostic{{Severity: "warn", Code: "ordinary", Message: "first summary"}, {Severity: "error", Code: "invalid_arguments", Message: bad, argumentError: true}}}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		if requests == 1 {
			taskHTTPRound(w, []string{"mixed-diagnostic"})
			return
		}
		taskHTTPRound(w, nil)
	}))
	defer server.Close()
	model := fakeModel(goai.ApiOpenAICompletions)
	model.BaseURL = server.URL
	model.Headers = map[string]string{"Authorization": "Bearer durable-test"}
	h := openHarness(t, store, Options{Registry: registry, Models: func(goai.Provider, string) *goai.Model { return model }})
	conversation := root(t, h, ModelRef{model.Provider, model.ID})
	submission, err := conversation.Submit(bg, Input{Content: "mixed"})
	if err != nil {
		t.Fatal(err)
	}
	waitSubmission(t, submission)
	state, err := h.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	var toolID, entryID ID
	for id, task := range state.Tasks {
		if task.Kind != "pi.tool" {
			continue
		}
		toolID = id
		var cp toolCheckpoint
		if err := fromObject(task.Checkpoint, &cp, h.session.limits); err != nil {
			t.Fatal(err)
		}
		if cp.ErrorCode != "ordinary" || cp.Result == nil || cp.Result.ErrorCode != "invalid_arguments" || cp.Result.Diagnostics[1].Message != bad {
			t.Fatal("checkpoint/receipt code split", cp)
		}
	}
	if toolID == 0 {
		t.Fatal("tool task missing")
	}
	if entryID == 0 {
		for id, entry := range state.Entries {
			if entry.ByTask == toolID {
				entryID = id
			}
		}
	}
	path := store.path
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	reopen, err := OpenSQLite(path, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decorated := &utf16ReopenStorage{Storage: reopen}
	s, err := OpenSession(decorated)
	if err != nil {
		_ = reopen.Close(bg)
		t.Fatal(err)
	}
	got, found, err := s.Entry(bg, entryID)
	if err != nil || !found {
		t.Fatal(got, found, err)
	}
	if got.Entry.Model[0].ErrorCode != "invalid_arguments" || len(got.Entry.Model[0].Diagnostics) != 2 || got.Entry.Model[0].Diagnostics[0].Code != "ordinary" || got.Entry.Model[0].Diagnostics[1].Message != bad {
		t.Fatal(got)
	}
	if err := s.Close(bg); err != nil {
		t.Fatal(err)
	}
}

type utf16ReopenStorage struct{ Storage }

func TestNativeEntryDiagnosticIdentityRejectsMismatchedPublicData(t *testing.T) {
	bad := toolUTF16Scalar(t, `"\ud800"`).WTF8()
	entry := Entry{ID: 2, Conversation: 1, Kind: toolResultEntryKind, HasData: true, Data: JSON{"diagnostics": []any{JSON{"severity": "error", "code": "ordinary", "message": bad}}}, Model: []MessageReceipt{{Role: goai.RoleToolResult, ErrorCode: "invalid_arguments", IsError: true, Diagnostics: []ToolDiagnostic{{Severity: "error", Code: "invalid_arguments", Message: bad, argumentError: true}}}}, publicDiagnosticData: true}
	entry = nativeEntryDiagnosticData(entry)
	if entry.Model[0].Diagnostics[0].argumentError != true || entry.Model[0].Diagnostics[0].Message != bad {
		t.Fatal("mismatched Data identity influenced native diagnostic", entry)
	}
	store, err := newTestSQLite(t)
	if err != nil {
		t.Fatal(err)
	}
	seedRootConversation(t, store)
	wire, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var public Entry
	if err := public.UnmarshalJSON(wire); err == nil {
		t.Fatal("mismatched public diagnostic decoded")
	}
	result, err := store.Commit(bg, [][]StorageWrite{{{Type: "entry", Value: public}}}, func(int, uint64) { t.Fatal("refused entry emitted receipt") })
	var refused *StorageRejected
	if err != nil || result.Stored != 0 || !errors.As(result.Refused.AsError(), &refused) {
		t.Fatal(result, result.Refused, err)
	}
	state, err := store.Snapshot(bg)
	if err != nil || len(state.Entries) != 0 {
		t.Fatal(state, err)
	}
}
