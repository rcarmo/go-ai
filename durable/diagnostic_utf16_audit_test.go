package durable

import (
	"encoding/json"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func TestCanonicalToolMixedDiagnosticUTF16DecoratedReopen(t *testing.T) {
	store, err := newTestSQLite(t)
	if err != nil {
		t.Fatal(err)
	}
	seedRootConversation(t, store)
	ordinary := ToolDiagnostic{Severity: "warn", Code: "ordinary", Message: "first summary"}
	invalid := ToolDiagnostic{Severity: "error", Code: "invalid_arguments", Message: toolUTF16Scalar(t, `"\ud800"`).WTF8(), argumentError: true}
	block := goai.ContentBlock{}
	block.SetToolArgumentDiagnostic(invalid.Message)
	receipt := MessageReceipt{Role: goai.RoleToolResult, ToolCallID: "call", ToolName: "mixed", Content: []goai.ContentBlock{block}, IsError: true, ErrorCode: "invalid_arguments", Diagnostics: []ToolDiagnostic{ordinary, invalid}}
	wire, err := dtoObject(receipt, store.limits)
	if err != nil {
		t.Fatal(err)
	}
	var storedReceipt MessageReceipt
	if err := fromObject(wire, &storedReceipt, store.limits); err != nil {
		t.Fatal(err)
	}
	entryID, err := store.MintID(bg)
	if err != nil {
		t.Fatal(err)
	}
	entry := Entry{ID: entryID, Conversation: 1, Kind: toolResultEntryKind, Model: []MessageReceipt{storedReceipt}, Data: JSON{"diagnostics": []any{JSON{"severity": "warn", "code": "ordinary", "message": "first summary"}, JSON{"severity": "error", "code": "invalid_arguments", "message": ""}}}, HasData: true, Value: wire}
	if _, err := store.Apply(bg, Batch{Writes: []Write{{Op: "append-entry", Entry: &entry}}}); err != nil {
		t.Fatal(err)
	}
	path := store.path
	if err := store.Close(bg); err != nil {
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
	if err != nil {
		t.Fatal(err)
	}
	if !found || got.Entry.Model[0].ErrorCode != "invalid_arguments" || len(got.Entry.Model[0].Diagnostics) != 2 || got.Entry.Model[0].Diagnostics[0].Code != "ordinary" || got.Entry.Model[0].Diagnostics[1].Message != invalid.Message {
		t.Fatal(got, found)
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
	data := generationObject(entry.Data)
	if entry.Model[0].Diagnostics[0].argumentError != true || entry.Model[0].Diagnostics[0].Message != bad || generationObject(data["diagnostics"].([]any)[0])["message"] != bad {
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
		t.Fatal("mismatched public diagnostic was accepted")
	}
}
