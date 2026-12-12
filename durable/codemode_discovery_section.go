package durable

import (
	"cmp"
	"slices"
	"strings"
)

const codemodeNamespaceLinesBudget = 4096
const codemodePendingNote = "connecting: its tools are not listed yet; a call to one by name waits for it"

type codemodeSectionEntry struct {
	name, text string
	cost       int
}

// CodemodeDiscoverySection renders the v1.9.1 catalogue: unlisted tool names,
// namespace summaries and affordable declarations. inline names never spend
// the shared declaration budget. It does not change callable membership.
func CodemodeDiscoverySection(s CodemodeStart, budget int, inline map[string]bool) (string, error) {
	if budget < 0 {
		return "", reject("negative codemode budget")
	}
	if len(s.Tools) == 0 && len(s.Namespaces) == 0 {
		return "", nil
	}
	ns := slices.Clone(s.Namespaces)
	slices.SortStableFunc(ns, func(a, b CodemodeNamespace) int { return cmp.Compare(a.Name, b.Name) })
	groups := make([][]codemodeSectionEntry, len(ns)+1)
	positions := map[string]int{}
	for i, n := range ns {
		positions[n.Name] = i + 1
	}
	for _, t := range s.Tools {
		g := 0
		if n := CodemodeNamespaceOf(t.Name, ns); n != nil {
			g = positions[n.Name]
		}
		id := CodemodeIdentifier(t.Name)
		head := "### `" + id + "`"
		if id != t.Name {
			head += " (`" + t.Name + "`)"
		}
		text := head + "\n" + strings.TrimSpace(RenderCodemodeToolSample(t))
		groups[g] = append(groups[g], codemodeSectionEntry{t.Name, text, (codemodeTextUnits(text) + 3) / 4})
	}
	shown := selectCodemodeSections(groups, budget, inline)
	var lines []string
	declarations := func(entries []codemodeSectionEntry) {
		for _, e := range entries {
			if shown[e.name] {
				lines = append(lines, "\n"+e.text+"\n")
			}
		}
	}
	declarations(groups[0])
	var names []string
	for _, e := range groups[0] {
		if !shown[e.name] {
			names = append(names, CodemodeIdentifier(e.name))
		}
	}
	if len(names) > 0 {
		lines = append(lines, "Tools scripts can call: "+strings.Join(names, ", "))
	}
	if len(ns) > 0 {
		lines = append(lines, `Namespaces of tools scripts can call; a namespace is not a tool, api("<namespace>") shows its tools:`)
	}
	chars := 0
	heads := make([]string, len(ns))
	for i, n := range ns {
		heads[i] = n.Name
		if n.Pending && len(groups[i+1]) == 0 {
			heads[i] += " (" + codemodePendingNote + ")"
		}
		chars += codemodeTextUnits(heads[i]) + 3
	}
	per := (codemodeNamespaceLinesBudget-chars)/max(len(ns), 1) - 2
	for i, n := range ns {
		line := "- " + heads[i]
		description := codemodeAPIOneLine(n.Description)
		if description != "" && codemodeTextUnits(description) <= per {
			line += ": " + description
		} else if description != "" && per > 1 {
			line += ": " + truncateCodemodeAPI(description, per)
		}
		lines = append(lines, line)
		declarations(groups[i+1])
	}
	return strings.Join(lines, "\n"), nil
}

func selectCodemodeSections(groups [][]codemodeSectionEntry, budget int, inline map[string]bool) map[string]bool {
	shown := map[string]bool{}
	queues := make([][]codemodeSectionEntry, 0, len(groups))
	for _, group := range groups {
		var queue []codemodeSectionEntry
		for _, e := range group {
			if inline[e.name] {
				shown[e.name] = true
			} else {
				queue = append(queue, e)
			}
		}
		if len(queue) > 0 {
			slices.SortStableFunc(queue, func(a, b codemodeSectionEntry) int { return cmp.Compare(a.cost, b.cost) })
			queues = append(queues, queue)
		}
	}
	for len(queues) > 0 {
		next := queues[:0]
		for _, q := range queues {
			e := q[0]
			if e.cost > budget {
				continue
			}
			budget -= e.cost
			shown[e.name] = true
			if len(q) > 1 {
				next = append(next, q[1:])
			}
		}
		queues = next
	}
	return shown
}
