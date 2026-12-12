package durable

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
)

const codemodeAPIHelp = "// api() takes tool and namespace names, { query, namespace?, limit? } and { namespace }"
const codemodeAPINamespaceBudget = 6000
const codemodeAPIMaxAnswer = 64 << 10

func codemodeLooseName(name string) string {
	return strings.TrimPrefix(strings.ToLower(CodemodeIdentifier(strings.NewReplacer(".", "__", "/", "__").Replace(strings.TrimSpace(name)))), "mcp__")
}

func codemodeFindNamespaces(s CodemodeStart, name string) []CodemodeNamespace {
	wanted := codemodeLooseName(name)
	var out []CodemodeNamespace
	for _, ns := range s.Namespaces {
		if codemodeLooseName(ns.Name) == wanted || slices.ContainsFunc(ns.Aliases, func(a string) bool { return codemodeLooseName(a) == wanted }) {
			out = append(out, ns)
		}
	}
	return out
}

func codemodeFindTools(s CodemodeStart, name string) []CodemodeToolDescription {
	want := codemodeLooseName(name)
	var full, scoped, suffix []CodemodeToolDescription
	for _, t := range s.Tools {
		id := codemodeLooseName(t.Name)
		ns := CodemodeNamespaceOf(t.Name, s.Namespaces)
		switch {
		case id == want:
			full = append(full, t)
		case ns != nil && codemodeLooseName(ns.Name)+"__"+id == want:
			scoped = append(scoped, t)
		case len(suffix) < 5 && strings.HasSuffix(id, "__"+want):
			suffix = append(suffix, t)
		}
	}
	if len(full) > 0 {
		return full
	}
	if len(scoped) > 0 {
		return scoped
	}
	return suffix
}

// CodemodeNamedNamespaces returns the namespaces explicitly named by a
// discovery call. A search across the catalogue names no namespace.
func CodemodeNamedNamespaces(s CodemodeStart, global string, args ...any) []string {
	var names []string
	seen := map[string]bool{}
	byName := func(value any) {
		name, ok := value.(string)
		if !ok {
			return
		}
		wanted := codemodeLooseName(name)
		for _, ns := range s.Namespaces {
			matches := func(candidate string) bool {
				candidate = codemodeLooseName(candidate)
				return wanted == candidate || strings.HasPrefix(wanted, candidate+"__")
			}
			if !seen[ns.Name] && (matches(ns.Name) || slices.ContainsFunc(ns.Aliases, matches)) {
				names = append(names, ns.Name)
				seen[ns.Name] = true
			}
		}
	}
	object := func(value any) {
		if o, ok := codemodeSchemaMap(value); ok {
			byName(o["namespace"])
		}
	}
	switch global {
	case "api":
		for _, arg := range args {
			if list, ok := arg.([]any); ok {
				for _, item := range list {
					byName(item)
					object(item)
				}
			} else {
				byName(arg)
				object(arg)
			}
		}
	case "searchTools":
		if len(args) > 1 {
			object(args[1])
		}
	case "describeTool", "describeNamespace":
		if len(args) > 0 {
			byName(args[0])
		}
	}
	return names
}

// A non-nil selection denotes scoped search, including an unknown namespace.
func codemodeDiscoverySearch(s CodemodeStart, query string, limit int, scope map[string]bool) []CodemodeToolDescription {
	docs := make([]SearchDocument, 0, len(s.Tools))
	nsText := make([]string, 0, len(s.Tools))
	tools := make(map[string]CodemodeToolDescription, len(s.Tools))
	for _, tool := range s.Tools {
		ns := CodemodeNamespaceOf(tool.Name, s.Namespaces)
		if scope != nil && (ns == nil || !scope[ns.Name]) {
			continue
		}
		text := ""
		if ns != nil && scope == nil {
			text = ns.Name + " " + ns.Description + " " + ns.Instructions
		}
		nsText = append(nsText, text)
		docs = append(docs, SearchDocument{ID: tool.Name, Text: tool.Description + " " + schemaSearchText(tool.InputSchema)})
		tools[tool.Name] = tool
	}
	hits := rankDocuments(query, docs, nsText, limit)
	out := make([]CodemodeToolDescription, 0, len(hits))
	for _, h := range hits {
		out = append(out, tools[h.ID])
	}
	return out
}

func codemodeNamespaceScope(namespaces []CodemodeNamespace) map[string]bool {
	out := make(map[string]bool, len(namespaces))
	for _, ns := range namespaces {
		out[ns.Name] = true
	}
	return out
}

func codemodeAPI(s CodemodeStart, args []json.RawMessage) (string, error) {
	if len(args) > 256 {
		return "", fmt.Errorf("too many api() arguments")
	}
	a := codemodeAPIAnswer{catalog: s, headers: map[string]bool{}}
	for _, raw := range args {
		if len(raw) > 0 && raw[0] == '{' {
			var opts map[string]any
			if err := decodeQuickJSValue(raw, &opts); err != nil {
				return "", err
			}
			query, _ := opts["query"].(string)
			query = strings.TrimSpace(query)
			namespace, hasNamespace := opts["namespace"].(string)
			limit := 6
			if n, ok := opts["limit"].(json.Number); ok {
				if f, e := n.Float64(); e == nil && f > 0 {
					limit = int(min(4096, math.Ceil(f)))
				}
			}
			switch {
			case query != "":
				a.search(query, namespace, hasNamespace, limit)
			case hasNamespace:
				found := codemodeFindNamespaces(s, namespace)
				if len(found) == 0 {
					a.add("// no namespace named " + codemodeAPIQuote(namespace))
				}
				for _, ns := range found {
					a.namespace(ns)
				}
			default:
				a.add(codemodeAPIHelp)
			}
		} else {
			var name string
			if json.Unmarshal(raw, &name) != nil || string(raw) == "null" {
				name = string(raw)
			}
			if namespaces := codemodeFindNamespaces(s, name); len(namespaces) > 0 {
				for _, ns := range namespaces {
					a.namespace(ns)
				}
			} else if tools := codemodeFindTools(s, name); len(tools) > 0 {
				var parts []string
				for _, tool := range tools {
					parts = append(parts, a.headerFor(tool), a.signature(tool, "full"))
				}
				a.add(joinCodemodeAPILines(parts...))
			} else {
				a.add("// no namespace or tool named " + codemodeAPIQuote(name) + "; searching instead")
				a.search(name, "", false, 6)
			}
		}
		if a.size >= codemodeAPIMaxAnswer {
			break
		}
	}
	return truncateCodemodeAPI(strings.Join(append(a.types.declarations(), a.blocks...), "\n\n"), codemodeAPIMaxAnswer), nil
}

type codemodeAPIAnswer struct {
	catalog CodemodeStart
	headers map[string]bool
	types   codemodeAPITypeWriter
	blocks  []string
	size    int
}

func (a *codemodeAPIAnswer) add(block string) {
	if block == "" || a.size >= codemodeAPIMaxAnswer {
		return
	}
	block = truncateCodemodeAPI(block, codemodeAPIMaxAnswer-a.size)
	a.size += codemodeTextUnits(block) + 2
	a.blocks = append(a.blocks, block)
}

func (a *codemodeAPIAnswer) headerFor(tool CodemodeToolDescription) string {
	if ns := CodemodeNamespaceOf(tool.Name, a.catalog.Namespaces); ns != nil {
		return a.header(*ns)
	}
	return ""
}
func (a *codemodeAPIAnswer) header(ns CodemodeNamespace) string {
	if a.headers[ns.Name] {
		return ""
	}
	a.headers[ns.Name] = true
	name := "// " + codemodeAPIOneLine(ns.Name)
	if ns.Pending && len(a.namespaceTools(ns.Name)) == 0 {
		name += " (" + codemodePendingNote + ")"
	}
	instructions := codemodeAPIOneLine(ns.Instructions)
	if instructions == "" {
		return name
	}
	if codemodeTextUnits(instructions) > 400 {
		return name + " (instructions: describeNamespace(" + codemodeAPIQuote(ns.Name) + "))"
	}
	return name + "\n// " + codemodeAPIComment(instructions)
}

func (a *codemodeAPIAnswer) namespaceTools(ns string) []CodemodeToolDescription {
	var out []CodemodeToolDescription
	for _, t := range a.catalog.Tools {
		if matched := CodemodeNamespaceOf(t.Name, a.catalog.Namespaces); matched != nil && matched.Name == ns {
			out = append(out, t)
		}
	}
	return out
}

func (a *codemodeAPIAnswer) fitting(ns CodemodeNamespace, detail string) bool {
	prev := a.types
	a.types = a.types.fork()
	shown := a.headers[ns.Name]
	parts := []string{a.header(ns)}
	size := codemodeTextUnits(parts[0])
	for _, tool := range a.namespaceTools(ns.Name) {
		sig := a.signature(tool, detail)
		size += codemodeTextUnits(sig) + 1
		if size > codemodeAPINamespaceBudget {
			a.types = prev
			if !shown {
				delete(a.headers, ns.Name)
			}
			return false
		}
		parts = append(parts, sig)
	}
	a.add(joinCodemodeAPILines(parts...))
	return true
}

func (a *codemodeAPIAnswer) namespace(ns CodemodeNamespace) {
	if a.fitting(ns, "full") || a.fitting(ns, "summary") {
		return
	}
	tools := a.namespaceTools(ns.Name)
	prefix := ns.Name + "__"
	allPrefixed := true
	names := make([]string, 0, len(tools))
	var examples []string
	for i, t := range tools {
		name, ok := strings.CutPrefix(t.Name, prefix)
		allPrefixed = allPrefixed && ok
		names = append(names, name)
		if i < 2 {
			examples = append(examples, codemodeAPIQuote(name))
		}
	}
	call := ""
	if allPrefixed {
		call = ", called as tools." + CodemodeIdentifier(prefix) + "<name>(args)"
	}
	line := fmt.Sprintf("// %d tools%s. Signatures, several names at once: api(%s); search: api({ query: \"what you want to do\", namespace: %s }).", len(tools), call, strings.Join(examples, ", "), codemodeAPIQuote(ns.Name))
	a.add(joinCodemodeAPILines(a.header(ns), line, strings.Join(names, ", ")))
}

func (a *codemodeAPIAnswer) search(query, namespace string, within bool, limit int) {
	var scope map[string]bool
	where := ""
	if within {
		namespaces := codemodeFindNamespaces(a.catalog, namespace)
		if len(namespaces) == 0 {
			a.add("// no namespace named " + codemodeAPIQuote(namespace))
			return
		}
		// Render the complete small namespace in a scratch answer. A failed trial
		// must not consume headers or named type declarations in the real answer.
		trial := *a
		trial.headers = map[string]bool{}
		for k, v := range a.headers {
			trial.headers[k] = v
		}
		trial.blocks = nil
		allFit := true
		for _, ns := range namespaces {
			if !trial.fitting(ns, "full") {
				allFit = false
				break
			}
		}
		if allFit {
			a.headers, a.types = trial.headers, trial.types
			for _, part := range trial.blocks {
				a.add(part)
			}
			return
		}
		scope = codemodeNamespaceScope(namespaces)
		where = " in " + codemodeAPIOneLine(namespace)
	}
	hits := codemodeDiscoverySearch(a.catalog, query, limit, scope)
	if len(hits) == 0 {
		a.add("// nothing matches " + codemodeAPIQuote(query) + where)
		a.unsearched(scope)
		return
	}
	parts := []string{"// best matches for " + codemodeAPIQuote(query) + where}
	for i, tool := range hits {
		if i < 2 {
			parts = append(parts, a.headerFor(tool), a.signature(tool, "hit"))
		} else {
			props, _ := codemodeSchemaMap(tool.InputSchema["properties"])
			keys := codemodeAPIKeys(props)
			for i, k := range keys {
				if !codemodeAPIRequired(tool.InputSchema["required"], k) {
					keys[i] += "?"
				}
			}
			parts = append(parts, CodemodeIdentifier(tool.Name)+"("+strings.Join(keys, ", ")+") — "+codemodeAPIFirstSentence(tool.Description))
		}
	}
	if len(hits) > 2 {
		parts = append(parts, `// full signatures: api("<name>")`)
	}
	a.add(joinCodemodeAPILines(parts...))
	a.unsearched(scope)
}

func (a *codemodeAPIAnswer) unsearched(scope map[string]bool) {
	var connecting []string
	for _, namespace := range a.catalog.Namespaces {
		if namespace.Pending && (scope == nil || scope[namespace.Name]) && len(a.namespaceTools(namespace.Name)) == 0 {
			connecting = append(connecting, codemodeAPIOneLine(namespace.Name))
		}
	}
	if len(connecting) != 0 {
		a.add("// not searched, still connecting: " + strings.Join(connecting, ", ") + "; look again in a later script, or call a tool by name")
	}
}

func (a *codemodeAPIAnswer) signature(tool CodemodeToolDescription, detail string) string {
	desc := strings.TrimSpace(tool.Description)
	var lines []string
	if detail == "full" || (detail == "hit" && codemodeTextUnits(desc) <= 600) {
		for line := range strings.SplitSeq(desc, "\n") {
			if s := strings.TrimSuffix(line, "\r"); strings.TrimSpace(s) != "" {
				lines = append(lines, "// "+codemodeAPIComment(s))
			}
		}
	} else if first := codemodeAPIFirstSentence(desc); first != "" {
		if len(first) < len(desc) {
			first += " …"
		}
		lines = append(lines, "// "+codemodeAPIComment(first))
	}
	input, output := a.types.render(tool.InputSchema, detail, true), a.types.render(tool.OutputSchema, detail, false)
	return strings.Join(append(lines, "tools."+CodemodeIdentifier(tool.Name)+"(args: "+input+"): Promise<"+output+">;"), "\n")
}

func codemodeAPIFirstSentence(s string) string {
	s = strings.TrimSpace(s)
	for i, c := range s {
		if c == '\n' {
			return strings.TrimSpace(s[:i])
		}
		if c == '.' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' || s[i+1] == '\n' || s[i+1] == '\r') {
			return s[:i+1]
		}
	}
	return s
}
func codemodeAPIOneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
func codemodeAPIComment(s string) string { return strings.ReplaceAll(s, "*/", `*\/`) }
func joinCodemodeAPILines(lines ...string) string {
	return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), "\n")
}
func truncateCodemodeAPI(s string, units int) string {
	if codemodeTextUnits(s) <= units {
		return s
	}
	if units < 1 {
		return ""
	}
	used := 0
	for i, r := range s {
		used++
		if r > 0xffff {
			used++
		}
		if used > units-1 {
			return strings.TrimSpace(s[:i]) + "…"
		}
	}
	return s
}
