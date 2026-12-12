package durable

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestV1100CodemodePendingStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sandbox, err := NewQuickJSSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	for _, parallel := range []bool{false, true} {
		start := CodemodeStart{ParallelCalls: parallel, Namespaces: []CodemodeNamespace{
			{Name: "mcp__docs", Pending: true, Tools: new([]string)},
		}}
		vm, err := sandbox.Start(ctx, `return await tools.MCP.Docs.Find({q:"fixture"})`, start)
		if err != nil {
			t.Fatal(err)
		}
		defer vm.Close()
		event, err := vm.Next(ctx)
		if err != nil || event.Call == nil || event.Call.Name != "mcp__docs__Find" || event.Call.Global || event.Call.ID != 1 || event.Call.Arguments["q"] != "fixture" {
			t.Fatalf("pending call=%+v err=%v", event.Call, err)
		}
		if err := vm.Deliver(ctx, CodemodeDelivery{Call: *event.Call, Seq: 1, HasValue: true, Value: "found"}); err != nil {
			t.Fatal(err)
		}
		event, err = vm.Next(ctx)
		if err != nil || event.Result == nil || event.Result.Value != "found" {
			t.Fatalf("result=%+v err=%v", event.Result, err)
		}
	}
}

func TestV1100CodemodePendingDiscovery(t *testing.T) {
	start := CodemodeStart{Namespaces: []CodemodeNamespace{
		{Name: "mcp__docs", Aliases: []string{"Documentation"}, Pending: true, Tools: new([]string)},
		{Name: "mcp__files", Pending: true, Tools: &[]string{"mcp__files__read"}},
	}, Tools: []CodemodeToolDescription{{Name: "mcp__files__read", Description: "Read a file"}}}
	section, err := CodemodeDiscoverySection(start, 0, nil)
	if err != nil || !strings.Contains(section, "mcp__docs (connecting:") || strings.Contains(section, "mcp__files (connecting:") {
		t.Fatalf("section=%s err=%v", section, err)
	}
	for _, tc := range []struct {
		input any
		want  string
	}{
		{"Documentation", "mcp__docs (connecting:"},
		{map[string]any{"query": "missing"}, "not searched, still connecting: mcp__docs"},
		{map[string]any{"query": "read"}, "not searched, still connecting: mcp__docs"},
	} {
		value, err := v191DiscoveryCall(start, "api", tc.input)
		if err != nil || !strings.Contains(value.(string), tc.want) {
			t.Fatalf("api(%v)=%v err=%v; want %q", tc.input, value, err, tc.want)
		}
	}
	got := CodemodeNamedNamespaces(start, "api", []any{"documentation.render", map[string]any{"namespace": "mcp__files"}}, "documentation")
	if !reflect.DeepEqual(got, []string{"mcp__docs", "mcp__files"}) {
		t.Fatalf("named namespaces=%v", got)
	}
	if got := CodemodeNamedNamespaces(start, "searchTools", "read"); len(got) != 0 {
		t.Fatalf("global search unexpectedly names %v", got)
	}
}
