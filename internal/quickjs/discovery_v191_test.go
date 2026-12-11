package quickjs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// pi v1.9.1 packages/codemode/test/sandbox.test.ts:423–508.
func TestV191SandboxToolAndNamespaceResolution(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	engine, err := NewEngine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close(context.Background())
	constant := func(value string) func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return func(context.Context, json.RawMessage) (json.RawMessage, error) {
			b, _ := json.Marshal(value)
			return b, nil
		}
	}
	echo := Tool{Name: "echo", Execute: constant("echo")}
	search := Tool{Name: "web-search", Execute: constant("found")}
	distinct := Options{Tools: []Tool{echo, search}}
	ambiguous := Options{Tools: []Tool{echo, {Name: "e-cho", Execute: constant("not called")}, search}}
	namespaced := Options{Tools: []Tool{{Name: "mcp__radius__members_list", Execute: constant("members")}, {Name: "mcp__radius__orgs_list", Execute: constant("orgs")}}}
	for _, tc := range []struct {
		name, source, want string
		opts               Options
	}{
		{"aliases", `return [tools.Echo === tools.echo, await tools.WebSearch({})];`, `[true,"found"]`, distinct},
		{"namespace alias", `return await tools.mcp__radius.MembersList();`, `"members"`, namespaced},
		{"custom global", `return await models.Classify();`, `"classified"`, Options{Globals: []Global{{Name: "models.classify", Execute: constant("classified")}}}},
		{"property probes", `return ['echo' in tools, 'nothing' in tools, String(tools.toString), JSON.stringify(tools)];`, `[true,false,"undefined","{}"]`, ambiguous},
		{"namespace traversal", `return [[await tools.mcp__radius.members_list(), await tools.mcp.radius.orgs_list(), await tools.mcp.radius__orgs_list()], Boolean(tools.mcp__radius), tools.mcp__radius === tools.mcp.radius, ['mcp__radius' in tools, Object.keys(tools)], Object.keys(tools.mcp__radius)];`, `[["members","orgs","orgs"],true,true,[false,["mcp__radius__members_list","mcp__radius__orgs_list"]],["members_list","orgs_list"]]`, namespaced},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := engine.Execute(ctx, tc.source, tc.opts)
			if !r.OK || string(r.Value) != tc.want {
				t.Fatalf("got ok=%v value=%s error=%+v; want %s", r.OK, r.Value, r.Error, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name, source, want string
		opts               Options
		exact              bool
	}{
		{"ambiguous alias", `return tools.Echo;`, `tools.Echo does not exist. Did you mean tools.echo, tools.e_cho? ALL_TOOLS lists every tool. Check for a member with "Echo" in tools.`, ambiguous, true},
		{"close match", `return tools.search;`, `Did you mean tools.web_search?`, ambiguous, false},
		{"available", `return tools.nothing;`, `Available: echo, e_cho, web_search.`, ambiguous, false},
		{"with discovery", `return tools.billing;`, `await api("billing") shows the APIs it may mean.`, Options{Tools: []Tool{echo}, Globals: []Global{{Name: "api", Spread: true, Execute: constant("")}}}, false},
		{"namespace typo", `return tools.mcp__radius.member_list;`, `tools.mcp__radius.member_list does not exist. Available: members_list, orgs_list. ALL_TOOLS lists every tool. Check for a member with "member_list" in tools.mcp__radius.`, namespaced, true},
		{"namespace call", `return await tools.mcp__radius({ query: "members" });`, `tools.mcp__radius is a namespace, not a tool: call one of its tools, tools.mcp__radius.members_list(args). ALL_TOOLS lists every tool.`, namespaced, true},
		{"absent namespace", `return tools.mcp__radiu;`, `tools.mcp__radiu does not exist.`, namespaced, false},
		{"shadowed global", `const text = text("a"); return text;`, `text is not initialized: the script declares its own text, which hides the global text; name the variable differently`, Options{}, true},
		{"ordinary local", `const value = later; const later = 1; return value;`, `later is not initialized`, Options{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := engine.Execute(ctx, tc.source, tc.opts)
			if r.OK || r.Error == nil || (tc.exact && r.Error.Message != tc.want) || (!tc.exact && !strings.Contains(r.Error.Message, tc.want)) {
				t.Fatalf("got ok=%v value=%s error=%+v; want %s", r.OK, r.Value, r.Error, tc.want)
			}
		})
	}
}
