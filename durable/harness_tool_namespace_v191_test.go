package durable

import (
	"strings"
	"testing"
)

// v1.9.1 codemode-describe.test.ts: per-tool namespaces override their
// extension, with the same captured membership in the prompt and guest.
func TestV191ToolNamespaceOverridesExtension(t *testing.T) {
	github := &ToolNamespace{Name: "mcp__github", Description: "GitHub MCP server", Aliases: []string{"issues_server"}}
	slack := &ToolNamespace{Name: "mcp__slack", Description: "Slack MCP server"}
	issues := v160NamespaceTool("list_issues", "List issues.")
	issues.Namespace = github
	channels := v160NamespaceTool("list_channels", "List channels.")
	channels.Namespace = slack
	other := v160NamespaceTool("other", "Another tool.")
	ext := &Extension{Name: "mcp", Namespace: &ToolNamespace{Name: "mcp", Description: "MCP"}, Tools: []ToolRegistration{issues, channels, other}}
	const script = `return [(await describeNamespace("issues_server")).tools,(await describeNamespace("mcp__slack")).tools,(await describeNamespace("mcp")).tools];`
	budget := 0
	h, _, ref := v160NamespaceHarness(t, &budget, script, ext)
	github.Description = "mutated"
	github.Aliases[0] = "changed"
	c := root(t, h, ref)
	section := v160NamespaceSystem(t, c).Sections["codemode"]
	if section == nil {
		t.Fatal("missing Codemode section")
	}
	for _, part := range []string{"- mcp: MCP", "- mcp__github: GitHub MCP server", "- mcp__slack: Slack MCP server"} {
		if !strings.Contains(*section, part) {
			t.Errorf("missing namespace line %q", part)
		}
	}
	if strings.Contains(*section, "mutated") {
		t.Fatal("prompt retained mutable namespace")
	}
	result := v160ToolResult(t, bg, c, "membership")
	if result.IsError || !strings.HasSuffix(strings.TrimSpace(v160ToolResultText(result)), `[["list_issues"],["list_channels"],["other"]]`) {
		t.Fatalf("guest namespace membership: %s", v160ToolResultText(result))
	}
}
