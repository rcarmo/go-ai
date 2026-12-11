package durable

import (
	"encoding/json"
	"slices"
	"testing"
)

// pi v1.9.1 packages/codemode/test/ranking.test.ts:49–153.
func TestV191CodemodeRankDocuments(t *testing.T) {
	docs := []SearchDocument{
		{"mcp__github__list_issues", "List issues in a repository. state open or closed"},
		{"mcp__github__create_pull_request", "Open a pull request."},
		{"mcp__linear__search_issues", "Search Linear issues by text."},
		{"mcp__docs__search", "Search the documentation."},
	}
	names := func(query string, documents []SearchDocument, namespace []string, limit int) []string {
		hits := rankDocuments(query, documents, namespace, limit)
		ids := make([]string, 0, len(hits))
		for _, hit := range hits {
			ids = append(ids, hit.ID)
		}
		return ids
	}
	equal := func(got, want []string) {
		if !slices.Equal(got, want) {
			t.Helper()
			t.Errorf("ranking %v; want %v", got, want)
		}
	}
	equal(names("issue", docs, nil, 8), []string{"mcp__linear__search_issues", "mcp__github__list_issues"})
	equal(names("pull requests", docs, nil, 1), []string{"mcp__github__create_pull_request"})
	if len(names("search", docs, nil, 1)) != 1 {
		t.Error("search limit ignored")
	}
	equal(names("closed", docs, nil, 8), []string{"mcp__github__list_issues"})
	for _, q := range []string{"kubernetes", "the", "未知"} {
		equal(names(q, docs, nil, 8), nil)
	}
	equal(names("kubernetes", []SearchDocument{{"mcp__x__run", "Run it."}}, []string{"mcp__x Kubernetes cluster tools"}, 8), []string{"mcp__x__run"})
	named := []SearchDocument{
		{"mcp__app__queue_read", "Read a queued message of this thread."},
		{"mcp__dev-app__thread_read", "Read durable state and a paginated timeline from any thread. The default view returns user messages, assistant messages and plans. Continue with afterPosition until hasMore is false."},
	}
	for _, q := range []string{"thread_read", "dev_app__thread_read", "mcp__dev-app__thread_read", "Thread_Read"} {
		equal(names(q, named, nil, 1), []string{"mcp__dev-app__thread_read"})
	}
	equal(names("read", named, nil, 1), []string{"mcp__app__queue_read"})
	ci := []SearchDocument{{"mcp__ci__status", "Deploy status: last deploy, deploy log, deploy errors."}, {"mcp__ci__deploy_release", "Start a release of the current branch to an environment, run the migrations, switch traffic over, and wait until the new version is live and healthy."}}
	equal(names("deploy", ci, nil, 1), []string{"mcp__ci__deploy_release"})
	peekaboo := []SearchDocument{
		{"mcp__peekaboo__see", "Capture the app window of the peekaboo app and describe the app."},
		{"mcp__peekaboo__menu", "Click a menu item of an app."},
		{"mcp__peekaboo__app", "Launch, quit, relaunch, focus, hide, or switch applications. Targets an application by name, bundle identifier, or process ID, and can wait until it is ready."},
		named[0],
		{named[1].ID, "Read durable state and a paginated timeline from any thread. The default view returns user messages, assistant messages and plans."},
	}
	ns := "mcp__peekaboo Peekaboo controls macOS apps by app name."
	nsText := []string{ns, ns, ns, "", ""}
	equal(names("peekaboo app", peekaboo, nsText, 1), []string{"mcp__peekaboo__app"})
	equal(names("open the peekaboo app tool", peekaboo, nsText, 1), []string{"mcp__peekaboo__app"})
	equal(names("read thread_read state", peekaboo, nsText, 1), []string{"mcp__dev-app__thread_read"})
	equal(names("describe window", peekaboo, nsText, 1), []string{"mcp__peekaboo__see"})
	coverage := []SearchDocument{
		{"mcp__peekaboo__app", "Launch, quit, focus, or switch applications by name or bundle identifier."},
		{"mcp__peekaboo__see", "Capture the app window and describe the UI elements of the app."},
		{"mcp__peekaboo__window", "Move, resize, or close a window of an app."},
		{"mcp__peekaboo__image", "Take a screenshot of the screen, an app, or a window."},
	}
	equal(names("screenshot window", coverage, nil, 1), []string{"mcp__peekaboo__image"})
	equal(names("describe app", coverage, nil, 1), []string{"mcp__peekaboo__see"})
	equal(names("window", coverage, nil, 1), []string{"mcp__peekaboo__window"})
}

// ranking.test.ts:155–207. Native JSON objects are Go maps: property names
// are visited in sorted order, so the exact native text differs in order only.
func TestV191CodemodeRankingSchemaRefs(t *testing.T) {
	for _, tc := range []struct{ name, schema, want string }{
		{"local", `{"type":"object","properties":{"options":{"$ref":"#/$defs/options"}},"$defs":{"options":{"type":"object","properties":{"mode":{"type":"string","description":"reconciliation"}}}}}`, "options mode reconciliation"},
		{"escaped", `{"type":"object","properties":{"range":{"$ref":"#/$defs/date~1range"}},"$defs":{"date/range":{"description":"fiscal period"}}}`, "range fiscal period"},
		{"recursive and shared", `{"type":"object","properties":{"root":{"$ref":"#/$defs/node"},"other":{"$ref":"#/$defs/node"},"self":{"$ref":"#"}},"$defs":{"node":{"description":"tree node","properties":{"children":{"type":"array","items":{"$ref":"#/$defs/node"}}}}}}`, "other tree node children root self"},
		{"unresolved", `{"type":"object","properties":{"remote":{"$ref":"https://example.com/schema.json#/$defs/x"},"missing":{"$ref":"#/$defs/missing"},"malformed":{"$ref":"#/$defs/%E0%A4%A"}},"$defs":{"unused":{"description":"reconciliation"}}}`, "malformed missing remote"},
		{"alias pointers", `{"properties":{"a":{"$ref":"#/$defs/node"},"b":{"$ref":"#/$defs/%6eode"}},"$defs":{"node":{"description":"unique"}}}`, "a unique b"},
		{"blank description", `{"description":"  ","properties":{"field":{"description":""}}}`, "field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var schema any
			if err := json.Unmarshal([]byte(tc.schema), &schema); err != nil {
				t.Fatal(err)
			}
			actual := "Inspect records " + schemaSearchText(schema)
			if actual != "Inspect records "+tc.want {
				t.Fatalf("got %q; want %q", actual, "Inspect records "+tc.want)
			}
		})
	}
}
