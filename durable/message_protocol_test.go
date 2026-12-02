package durable

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

func TestAssistantProtocolFieldsSignaturesPresenceContextAndReopen(t *testing.T) {
	for _, explicitRegistry := range []bool{false, true} {
		name := "default-empty-registry"
		if explicitRegistry {
			name = "explicit-empty-registry"
		}
		t.Run(name, func(t *testing.T) { testAssistantProtocolFields(t, explicitRegistry) })
	}
}

func testAssistantProtocolFields(t *testing.T, explicitRegistry bool) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		message := goai.Message{Role: goai.RoleAssistant, StopReason: goai.StopReasonToolUse, ResponseID: "response-id", ResponseModel: "actual-model", ProviderThinkingLevel: "provider-low", ThinkingLevel: "low", RawStopReason: "raw", Content: []goai.ContentBlock{{Type: "text", Text: "text", TextSignature: "signature", TextSignaturePresent: true}, {Type: "thinking", Thinking: "thought", ThinkingSignaturePresent: true, RedactedPresent: true}, {Type: "toolCall", ID: "call", Name: "missing", Arguments: map[string]any{}, ThoughtSignature: "signed", ThoughtSignaturePresent: true, NamespacePresent: true}}}
		calls := 0
		ref, options := setupFakeAPI(t, func(_ context.Context, _ *goai.Model, input *goai.Context, _ *goai.StreamOptions) <-chan goai.Event {
			calls++
			ch := make(chan goai.Event, 1)
			if calls == 1 {
				copy := message
				ch <- &goai.DoneEvent{Reason: message.StopReason, Message: &copy}
			} else {
				found := false
				for _, actual := range input.Messages {
					if actual.Role == goai.RoleAssistant {
						assertProtocolMessage(t, actual, goai.ThinkingOff)
						found = true
					}
				}
				if !found {
					t.Error("assistant missing in successor context")
				}
				ch <- terminal("answer")
			}
			close(ch)
			return ch
		})
		if explicitRegistry {
			options.Registry = NewRegistry()
		}
		h := openHarness(t, b.store, options)
		conversation := root(t, h, ref)
		sub, err := conversation.Submit(bg, Input{Content: "question"})
		if err != nil {
			t.Fatal(err)
		}
		result := waitSubmission(t, sub)
		if result.Message == nil || goai.ContentText(result.Message.Content) != "answer" || calls != 2 {
			t.Fatal("unavailable tool round did not reach the answer", result, calls)
		}
		_, err = h.Commit(bg, func(tx *Tx) (any, error) {
			page, err := tx.ScanTasks(TaskQuery{Conversation: conversation.ID(), Kind: "pi.tool"}, 20, nil)
			if err != nil {
				return nil, err
			}
			var input JSON
			if len(page.Items) == 1 && page.Items[0].Input != nil {
				input = generationObject(page.Items[0].Input.Value)
			}
			if len(page.Items) != 1 || input["callId"] != "call" || input["unoffered"] != true {
				t.Error("unavailable call must retain its own flagged task", page.Items)
			}
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.Close(bg); err != nil {
			t.Fatal(err)
		}
		h = openHarness(t, reopenStoreAfterHarnessClose(t, b.store), options)
		reopened, err := h.Conversation(bg, conversation.ID())
		if err != nil {
			t.Fatal(err)
		}
		view, err := reopened.ContextView(bg, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, actual := range view.Messages {
			if actual.ResponseID == "response-id" {
				assertProtocolMessage(t, receiptMessage(actual), goai.ThinkingOff)
				found = true
			}
		}
		if !found {
			t.Fatal("protocol receipt lost on reopen")
		}
		receipt, err := contributionReceipt(message, DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		value, err := dtoObject(receipt, DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		var owned MessageReceipt
		if err := fromObject(value, &owned, DefaultLimits()); err != nil {
			t.Fatal(err)
		}
		if err := restoreReceiptArguments(&owned, DefaultLimits()); err != nil {
			t.Fatal(err)
		}
		assertProtocolMessage(t, receiptMessage(owned), "low")
	})
}

func TestAssistantProtocolPresenceSourceSQLiteMatrix(t *testing.T) {
	type variant struct {
		name                                                          string
		textSignature, thinkingSignature, thoughtSignature, namespace *string
		redacted                                                      *bool
	}
	emptyS, valueS, signed, namespace := "", "nonempty", "signed", "ns"
	falseB, trueB := false, true
	cases := []variant{
		{name: "explicit-empty", textSignature: &emptyS, thinkingSignature: &emptyS, redacted: &falseB, thoughtSignature: &emptyS, namespace: &emptyS},
		{name: "absent"},
		{name: "nonempty-true", textSignature: &valueS, thinkingSignature: &valueS, redacted: &trueB, thoughtSignature: &signed, namespace: &namespace},
		{name: "mixed", textSignature: &emptyS, thinkingSignature: &valueS, redacted: &falseB, thoughtSignature: &signed, namespace: &emptyS},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "protocol.sqlite")
			store, err := OpenSQLite(path, SQLiteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			seedRootConversation(t, store)
			blocks := []map[string]any{{"type": "text", "text": "text"}, {"type": "thinking", "thinking": "thought"}, {"type": "toolCall", "id": "call", "name": "tool", "arguments": map[string]any{}}}
			setString := func(block map[string]any, key string, value *string) {
				if value != nil {
					block[key] = *value
				}
			}
			setString(blocks[0], "textSignature", tc.textSignature)
			setString(blocks[1], "thinkingSignature", tc.thinkingSignature)
			setString(blocks[2], "thoughtSignature", tc.thoughtSignature)
			setString(blocks[2], "namespace", tc.namespace)
			if tc.redacted != nil {
				blocks[1]["redacted"] = *tc.redacted
			}
			entryWire := map[string]any{"id": 2, "conversationId": 1, "kind": "pi.assistant", "model": []any{map[string]any{"role": "assistant", "content": blocks}}}
			raw, err := json.Marshal(entryWire)
			if err != nil {
				t.Fatal(err)
			}
			var entry Entry
			if err := entry.UnmarshalJSON(raw); err != nil {
				t.Fatal(err)
			}
			result, err := store.Commit(bg, [][]StorageWrite{{{Type: "entry", Value: entry}}}, nil)
			if err != nil || result.Stored != 1 || result.Refused != nil {
				t.Fatal(result, err)
			}
			if err := store.Close(bg); err != nil {
				t.Fatal(err)
			}
			store, err = OpenSQLite(path, SQLiteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			got, found, err := store.Entry(bg, 2)
			if err != nil || !found {
				t.Fatal(got, found, err)
			}
			public, err := got.Entry.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(public, []byte(`"contentPresence"`)) {
				t.Fatal("public witness leaked", string(public))
			}
			var round map[string]any
			if err := json.Unmarshal(public, &round); err != nil {
				t.Fatal(err)
			}
			models := round["model"].([]any)
			content := models[0].(map[string]any)["content"].([]any)
			checks := []struct {
				block    map[string]any
				key      string
				expected any
				present  bool
			}{
				{content[0].(map[string]any), "textSignature", tc.textSignature, tc.textSignature != nil},
				{content[1].(map[string]any), "thinkingSignature", tc.thinkingSignature, tc.thinkingSignature != nil},
				{content[1].(map[string]any), "redacted", tc.redacted, tc.redacted != nil},
				{content[2].(map[string]any), "thoughtSignature", tc.thoughtSignature, tc.thoughtSignature != nil},
				{content[2].(map[string]any), "namespace", tc.namespace, tc.namespace != nil},
			}
			for _, check := range checks {
				value, found := check.block[check.key]
				if found != check.present {
					t.Fatal(check.key, check.present, found, string(public))
				}
				if check.present {
					switch want := check.expected.(type) {
					case *string:
						if value != *want {
							t.Fatal(check.key, value, *want)
						}
					case *bool:
						if value != *want {
							t.Fatal(check.key, value, *want)
						}
					}
				}
			}
			_ = store.Close(bg)
		})
	}
	for _, mutate := range []struct {
		field string
		value any
		block int
	}{{"textSignature", nil, 0}, {"thinkingSignature", nil, 1}, {"redacted", nil, 1}, {"thoughtSignature", nil, 2}, {"namespace", nil, 2}} {
		entryWire := map[string]any{"id": 2, "conversationId": 1, "kind": "pi.assistant", "model": []any{map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "x"}, map[string]any{"type": "thinking", "thinking": "x"}, map[string]any{"type": "toolCall", "id": "c", "name": "n", "arguments": map[string]any{}}}}}}
		blocks := entryWire["model"].([]any)[0].(map[string]any)["content"].([]any)
		blocks[mutate.block].(map[string]any)[mutate.field] = mutate.value
		raw, _ := json.Marshal(entryWire)
		var entry Entry
		err := entry.UnmarshalJSON(raw)
		if err == nil {
			t.Fatal("explicit null accepted", mutate.field)
		}
	}
}

func assertProtocolMessage(t *testing.T, message goai.Message, wantThinking goai.ModelThinkingLevel) {
	t.Helper()
	if message.ResponseID != "response-id" || message.ResponseModel != "actual-model" || message.ProviderThinkingLevel != "provider-low" || message.ThinkingLevel != wantThinking || message.RawStopReason != "raw" || len(message.Content) != 3 {
		t.Errorf("protocol identity changed: response=%q model=%q providerThinking=%q thinking=%q stop=%q content=%d", message.ResponseID, message.ResponseModel, message.ProviderThinkingLevel, message.ThinkingLevel, message.RawStopReason, len(message.Content))
		if len(message.Content) != 3 {
			return
		}
	}
	text, thinking, call := message.Content[0], message.Content[1], message.Content[2]
	if text.TextSignature != "signature" || !text.TextSignaturePresent || !thinking.ThinkingSignaturePresent || thinking.ThinkingSignature != "" || !thinking.RedactedPresent || thinking.Redacted || call.ThoughtSignature != "signed" || !call.ThoughtSignaturePresent || !call.NamespacePresent || call.Namespace != "" || call.Arguments == nil {
		t.Errorf("signature/presence changed text=%q/%v thinking=%q/%v redacted=%v/%v call=%q/%v namespace=%q/%v argsNil=%v", text.TextSignature, text.TextSignaturePresent, thinking.ThinkingSignature, thinking.ThinkingSignaturePresent, thinking.Redacted, thinking.RedactedPresent, call.ThoughtSignature, call.ThoughtSignaturePresent, call.Namespace, call.NamespacePresent, call.Arguments == nil)
	}
}
