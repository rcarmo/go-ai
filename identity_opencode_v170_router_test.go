package goai

import (
	"reflect"
	"testing"
)

// Source: pi v1.7.0 packages/ai/test/opencode-provider-headers.test.ts.
func TestSourceV170OpenCodeSessionHeaderOverrides(t *testing.T) {
	for _, headers := range []map[string]string{
		{"X-OpenCode-Session": "caller-value"},
		{"X-OpenCode-Session": ""},
	} {
		got := WithOpenCodeSessionHeader(ProviderOpenCode, "conversation-1", headers)
		if !reflect.DeepEqual(got, headers) {
			t.Fatalf("caller override changed: got %#v, want %#v", got, headers)
		}
	}
	generated := WithOpenCodeSessionHeader(ProviderOpenCode, "conversation-1", nil)
	if !reflect.DeepEqual(generated, map[string]string{"x-opencode-session": "conversation-1"}) {
		t.Fatalf("generated header=%#v", generated)
	}
	custom := map[string]string{"x-custom": "value"}
	if got := WithOpenCodeSessionHeader(ProviderOpenCode, "", custom); !reflect.DeepEqual(got, custom) {
		t.Fatalf("absent session changed headers: %#v", got)
	}
	if got := WithOpenCodeSessionHeader(ProviderOpenAI, "conversation-1", custom, "https://opencode.ai/zen"); got["x-opencode-session"] != "conversation-1" {
		t.Fatalf("OpenCode endpoint did not receive session header: %#v", got)
	}
}
