package durable

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func v191DiscoveryCall(start CodemodeStart, name string, args ...any) (any, error) {
	return codemodeDiscoveryOutcome(start, CodemodeCall{Name: name, Arguments: JSON{"args": args}})
}

// pi v1.9.1 packages/codemode/test/discovery.test.ts:10–203. The native
// DTO uses sorted Go-map property keys instead of insertion order.
func TestV191CodemodeAPIDiscovery(t *testing.T) {
	obj := func(props JSON, required ...string) JSON {
		return JSON{"type": "object", "properties": props, "required": required}
	}
	str := func(note string) JSON { return JSON{"type": "string", "description": note} }
	content := obj(JSON{"type": JSON{"enum": []any{"text", "image"}}, "text": str("")}, "type")
	content["title"] = "McpContent"
	result := func(structured JSON) JSON {
		return obj(JSON{"content": JSON{"type": "array", "items": content}, "structuredContent": structured}, "content")
	}
	tool := func(name, description string, in, out JSON) CodemodeToolDescription {
		return CodemodeToolDescription{Name: name, Identifier: CodemodeIdentifier(name), Description: description, InputSchema: in, OutputSchema: out}
	}
	s := CodemodeStart{Namespaces: []CodemodeNamespace{
		{Name: "mcp__github", Prefix: "mcp__github__", Description: "GitHub", Instructions: "Repositories are owner/name."},
		{Name: "billing", Description: "Invoices", Aliases: []string{"money"}, Tools: new([]string{"list_invoices"})},
	}, Tools: []CodemodeToolDescription{
		tool("mcp__github__get_release", "Get the latest release of a repository. Drafts are left out.", obj(JSON{"repo": str("Repository, e.g. octo/cat.")}, "repo"), result(obj(JSON{"tag": str(""), "author": obj(JSON{"login": str("")})}))),
		tool("mcp__github__list_issues", "List issues of a repository.", obj(JSON{"repo": str(""), "state": JSON{"enum": []any{"open", "closed"}}}), result(JSON{})),
		tool("list_invoices", "List invoices of an account.\nPages hold 10; pass next_cursor for the next page.", obj(JSON{"account": str("Account slug")}, "account"), obj(JSON{"amount": JSON{"type": "integer", "description": "Cents"}})),
		tool("read", "Read a file.", obj(JSON{"path": str("")}), nil),
	}}
	api := func(start CodemodeStart, args ...any) string {
		t.Helper()
		got, err := v191DiscoveryCall(start, "api", args...)
		text, ok := got.(string)
		if err != nil || !ok {
			t.Errorf("api%v: got %T, %v", args, got, err)
		}
		return text
	}
	contains := func(got, want string) {
		t.Helper()
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	github := api(s, "GitHub")
	if github != api(s, "mcp__github") || strings.Count(github, "type McpContent = ") != 1 {
		t.Error("namespace spelling or shared type declaration")
	}
	contains(github, "// mcp__github\n// Repositories are owner/name.\n// Get the latest release of a repository. Drafts are left out.")
	contains(github, `tools.mcp__github__get_release(args: { repo: string /* Repository, e.g. octo/cat */ }): Promise<{ content: McpContent[]; structuredContent?: { author?: { login?: string }; tag?: string } }>;`)
	contains(api(s, "money"), "tools.list_invoices(")
	invoices := api(s, "billing.list_invoices")
	if invoices != api(s, "list_invoices") {
		t.Error("namespace-qualified name did not select full tool")
	}
	contains(invoices, "// List invoices of an account.\n// Pages hold 10; pass next_cursor for the next page.")
	contains(invoices, "Promise<{ amount?: number /* Cents */ }>")
	contains(api(s, JSON{"query": "invoices account", "limit": 1}), "// List invoices of an account.\n// Pages hold 10; pass next_cursor for the next page.")
	contains(api(s, JSON{"query": "latest release", "limit": 1}), "structuredContent?: { author?: {…}; tag?: string }")
	results := api(s, JSON{"query": "repository issues release invoices file"})
	contains(results, `// best matches for "repository issues release invoices file"`)
	contains(results, `// full signatures: api("<name>")`)
	contains(results, " — ")
	contains(api(s, "latest release"), `// no namespace or tool named "latest release"; searching instead`)
	if api(s, JSON{"namespace": "billing"}) != api(s, "billing") || api(s, JSON{"query": "invoices", "namespace": "billing"}) != api(s, "billing") || api(s, JSON{"query": "x", "namespace": "nope"}) != `// no namespace named "nope"` {
		t.Error("namespace search response differs")
	}
	many := CodemodeStart{Namespaces: []CodemodeNamespace{{Name: "big", Prefix: "big__"}}}
	for i := range 300 {
		many.Tools = append(many.Tools, tool(fmt.Sprintf("big__tool_%d", i), fmt.Sprintf("Tool number %d does a thing with a long description of what exactly it does.", i), obj(JSON{"id": str("")}), nil))
	}
	if !strings.HasPrefix(api(many, "big"), "// big\n// 300 tools, called as tools.big__<name>(args). Signatures, several names at once: api(\"tool_0\", \"tool_1\"); search: api({ query: \"what you want to do\", namespace: \"big\" }).\ntool_0, tool_1, ") {
		t.Error("large namespace did not return the tool index")
	}
	if api(many, JSON{"tool": "tool_7"}) != "// api() takes tool and namespace names, { query, namespace?, limit? } and { namespace }" {
		t.Error("invalid object usage")
	}
	contains(api(many, "tool_7"), "tools.big__tool_7(")
	note := "The item's name, " + strings.Repeat("long ", 40) + "end."
	item := obj(JSON{"name": str(note)})
	item["title"] = "Item"
	shop := CodemodeStart{Tools: []CodemodeToolDescription{tool("shop_create", "Create an item.", obj(JSON{"item": item}), nil)}}
	contains(api(shop, JSON{"query": "create item"}, "shop_create"), strings.TrimSuffix(note, ".")+" */")
	found, err := v191DiscoveryCall(s, "searchTools", "drafts", JSON{"namespace": "github"})
	raw, _ := json.Marshal(found)
	if err != nil || !strings.Contains(string(raw), `"name":"mcp__github__get_release"`) || !strings.Contains(string(raw), "codemode tool declaration:") || strings.Contains(string(raw), `"name":"mcp__github__list_issues"`) {
		t.Errorf("search discovery: %s %v", raw, err)
	}
	found, err = v191DiscoveryCall(s, "searchTools", "owner name", JSON{"namespace": "github"})
	raw, _ = json.Marshal(found)
	if err != nil || string(raw) != "[]" {
		t.Errorf("namespace instructions leaked into scoped search: %s %v", raw, err)
	}
	found, err = v191DiscoveryCall(s, "describeNamespace", "money")
	if err != nil || !reflect.DeepEqual(found, map[string]any{"name": "billing", "description": "Invoices", "tools": []any{"list_invoices"}}) {
		t.Errorf("alias namespace: %#v %v", found, err)
	}
	_, err = v191DiscoveryCall(s, "searchTools", 1)
	if err == nil || err.Error() != "searchTools() expects a query string" {
		t.Errorf("numeric query: %v", err)
	}
}

// pi v1.9.1 discovery.test.ts:205–258.
func TestV191CodemodeDiscoverySection(t *testing.T) {
	tools := []CodemodeToolDescription{}
	for _, row := range [][2]string{{"read_notes", "Read notes."}, {"mcp__github__a", "GitHub a."}, {"mcp__github__b", "GitHub b."}, {"mcp__github__c", "GitHub c."}, {"mcp__docs__search", "Search docs."}, {"mcp__docs__long", strings.Repeat("Long ", 200)}} {
		tools = append(tools, CodemodeToolDescription{Name: row[0], Identifier: row[0], Description: row[1], InputSchema: JSON{"type": "object", "properties": JSON{}}, OutputSchema: JSON{"type": "string"}})
	}
	s := CodemodeStart{Tools: tools, Namespaces: []CodemodeNamespace{{Name: "mcp__github", Prefix: "mcp__github__", Description: "GitHub server", Instructions: "Long usage guide."}, {Name: "mcp__docs", Prefix: "mcp__docs__"}}}
	call := func(s CodemodeStart, budget int, inline map[string]bool) string {
		t.Helper()
		got, err := CodemodeDiscoverySection(s, budget, inline)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	const header = `Namespaces of tools scripts can call; a namespace is not a tool, api("<namespace>") shows its tools:`
	if got := call(s, 0, nil); got != "Tools scripts can call: read_notes\n"+header+"\n- mcp__docs\n- mcp__github: GitHub server" {
		t.Fatalf("zero budget: %q", got)
	}
	got := call(s, 170, nil)
	for _, part := range []string{"### `read_notes`", "- mcp__docs\n\n### `mcp__docs__search`", "- mcp__github: GitHub server\n\n### `mcp__github"} {
		if !strings.Contains(got, part) {
			t.Errorf("missing %q: %s", part, got)
		}
	}
	if strings.Contains(got, "Tools scripts can call:") || strings.Contains(got, "### `mcp__docs__long`") || call(s, 170, nil) != got {
		t.Fatal("wrong selection or unstable section")
	}
	got = call(s, 0, map[string]bool{"mcp__docs__long": true})
	if !strings.Contains(got, "- mcp__docs\n\n### `mcp__docs__long`") || strings.Contains(got, "### `mcp__docs__search`") {
		t.Fatal("inline declaration spent budget")
	}
	var many CodemodeStart
	for i := range 100 {
		many.Namespaces = append(many.Namespaces, CodemodeNamespace{Name: fmt.Sprintf("ns%d", i), Description: strings.Repeat("x", 400)})
	}
	lines := strings.Split(call(many, 0, nil), "\n")[1:]
	if len(lines) != 100 || codemodeTextUnits(strings.Join(lines, "\n")) > 4096 || !strings.HasPrefix(lines[99], "- ns99: x") || !strings.HasSuffix(lines[99], "…") {
		t.Fatal("namespace line budget")
	}
	if call(CodemodeStart{}, 1000, nil) != "" {
		t.Fatal("empty catalogue rendered")
	}
}

func TestV191CodemodeAPIGuestReadsPinnedCatalog(t *testing.T) {
	tool := v160NamespaceTool("mcp__test__lookup", "Look up a fixture.")
	tool.Callers = []string{"tools"}
	ext := &Extension{Name: "lookup", Tools: []ToolRegistration{tool}, Namespace: &ToolNamespace{Name: "mcp__test", Aliases: []string{"lookup_alias"}}}
	h, _, ref := v160NamespaceHarness(t, nil, `const answer=await api("lookup_alias");return answer.includes("tools.mcp__test__lookup(");`, ext)
	c := root(t, h, ref)
	v160NamespaceSystem(t, c)
	result := v160ToolResult(t, bg, c, "membership")
	if result.IsError || !strings.HasSuffix(strings.TrimSpace(v160ToolResultText(result)), "true") {
		t.Fatalf("guest discovery did not resolve captured alias: %s", v160ToolResultText(result))
	}
}
