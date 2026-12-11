package durable

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
)

var codemodeAPIIdentifier = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

type codemodeAPITypeWriter struct {
	named map[string]string
	order []string
	size  int
}

func (w codemodeAPITypeWriter) fork() codemodeAPITypeWriter {
	w.named = maps.Clone(w.named)
	w.order = slices.Clone(w.order)
	return w
}
func (w codemodeAPITypeWriter) declarations() []string {
	out := make([]string, 0, len(w.order))
	for _, name := range w.order {
		out = append(out, "type "+name+" = "+w.named[name]+";")
	}
	return out
}

type codemodeAPITypeContext struct {
	root                               JSON
	active                             map[string]bool
	refs, nodes, noteLimit, depthLimit int
}

func (w *codemodeAPITypeWriter) render(schema JSON, detail string, input bool) string {
	if schema == nil {
		return "unknown"
	}
	nodes, bytes := 4096, 65536
	if !codemodeSchemaInputBudget(schema, 0, &nodes, &bytes) {
		return "unknown"
	}
	ctx := codemodeAPITypeContext{root: schema, active: map[string]bool{}, refs: 32, nodes: 2048, noteLimit: -1, depthLimit: 32}
	if detail != "full" {
		if input {
			ctx.noteLimit = 120
		} else {
			ctx.noteLimit, ctx.depthLimit = 0, 2
		}
	}
	trial := w.fork()
	rendered := trial.typ(schema, 0, &ctx)
	if codemodeTextUnits(rendered) > DefaultCodemodeSchemaMaxChars {
		return "unknown"
	}
	*w = trial
	return rendered
}

func (w *codemodeAPITypeWriter) typ(value any, depth int, ctx *codemodeAPITypeContext) string {
	ctx.nodes--
	if ctx.nodes < 0 || depth > 32 {
		return "unknown"
	}
	if value == false {
		return "never"
	}
	s, ok := codemodeSchemaMap(value)
	if !ok || s == nil {
		return "unknown"
	}
	if ref, ok := s["$ref"].(string); ok {
		if ctx.refs <= 0 || ctx.active[ref] {
			return "unknown"
		}
		target, ok := ResolveCodemodeSchemaRef(ref, ctx.root)
		if !ok {
			return "unknown"
		}
		ctx.active[ref] = true
		ctx.refs--
		typ := w.typ(target, depth, ctx)
		delete(ctx.active, ref)
		return typ
	}
	if c, ok := s["const"]; ok {
		return codemodeAPIJSON(c)
	}
	if variants, ok := s["enum"].([]any); ok {
		types := make([]string, 0, len(variants))
		for _, v := range variants {
			types = append(types, codemodeAPIJSON(v))
		}
		return codemodeAPIUnion(types)
	}
	for _, keyword := range []string{"anyOf", "oneOf", "allOf"} {
		if branches, ok := s[keyword].([]any); ok {
			types := make([]string, 0, len(branches))
			for _, branch := range branches {
				typ := w.typ(branch, depth, ctx)
				if keyword == "allOf" {
					if typ == "unknown" {
						continue
					}
					if codemodeAPICompound(typ) {
						typ = "(" + typ + ")"
					}
				}
				types = append(types, typ)
			}
			if keyword != "allOf" {
				return codemodeAPIUnion(types)
			}
			if len(types) == 0 {
				return "unknown"
			}
			return strings.Join(types, " & ")
		}
	}
	if variants, ok := s["type"].([]any); ok {
		types := make([]string, 0, len(variants))
		c := maps.Clone(s)
		for _, v := range variants {
			if text, ok := v.(string); ok {
				c["type"] = text
				types = append(types, w.typ(c, depth, ctx))
			}
		}
		return codemodeAPIUnion(types)
	}
	kind, _ := s["type"].(string)
	if kind == "" {
		if _, ok := s["properties"]; ok {
			kind = "object"
		} else if _, ok := s["additionalProperties"]; ok {
			kind = "object"
		} else if _, ok := s["items"]; ok {
			kind = "array"
		}
	}
	switch kind {
	case "integer":
		return "number"
	case "string", "number", "boolean", "null":
		return kind
	case "array":
		item := w.typ(s["items"], depth, ctx)
		if codemodeAPICompound(item) {
			item = "(" + item + ")"
		}
		return item + "[]"
	case "object":
		return w.object(s, depth, ctx)
	default:
		return "unknown"
	}
}

func (w *codemodeAPITypeWriter) object(s map[string]any, depth int, ctx *codemodeAPITypeContext) string {
	props, hasProps := codemodeSchemaMap(s["properties"])
	if len(props) == 0 {
		if add, ok := codemodeSchemaMap(s["additionalProperties"]); ok {
			return "Record<string, " + w.typ(add, depth+1, ctx) + ">"
		}
		if hasProps && s["additionalProperties"] != true {
			return "{}"
		}
		return "object"
	}
	if depth >= ctx.depthLimit {
		return "{…}"
	}
	var fields []string
	for _, name := range codemodeAPIKeys(props) {
		property := props[name]
		key := name
		if !codemodeAPIIdentifier.MatchString(key) {
			key = codemodeAPIQuote(key)
		}
		if !codemodeAPIRequired(s["required"], name) {
			key += "?"
		}
		typ := w.typ(property, depth+1, ctx)
		note := ""
		if ctx.noteLimit != 0 {
			if obj, ok := codemodeSchemaMap(property); ok {
				text, _ := obj["description"].(string)
				text = strings.TrimSuffix(codemodeAPIOneLine(text), ".")
				if ctx.noteLimit > 0 {
					text = truncateCodemodeAPI(text, ctx.noteLimit)
				}
				if text != "" {
					note = " /* " + codemodeAPIComment(text) + " */"
				}
			}
		}
		fields = append(fields, key+": "+typ+note)
	}
	text := "{ " + strings.Join(fields, "; ") + " }"
	title, _ := s["title"].(string)
	if depth == 0 || ctx.depthLimit != 32 || !codemodeAPIIdentifier.MatchString(title) {
		return text
	}
	if previous, ok := w.named[title]; ok {
		if previous == text {
			return title
		}
		return text // Preserve the actual schema/detail of this use.
	}
	cost := codemodeTextUnits(title) + codemodeTextUnits(text) + 10
	if w.size+cost > codemodeAPIMaxAnswer/2 {
		return text
	}
	if w.named == nil {
		w.named = map[string]string{}
	}
	w.named[title] = text
	w.order = append(w.order, title)
	w.size += cost
	return title
}

func codemodeAPIKeys(obj map[string]any) []string { return slices.Sorted(maps.Keys(obj)) }
func codemodeAPIRequired(required any, name string) bool {
	switch values := required.(type) {
	case []string:
		return slices.Contains(values, name)
	case []any:
		return slices.Contains(values, any(name))
	}
	return false
}
func codemodeAPIJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "unknown"
	}
	return string(data)
}
func codemodeAPIQuote(s string) string { return codemodeAPIJSON(s) }
func codemodeAPIUnion(types []string) string {
	if len(types) == 0 {
		return "never"
	}
	seen := map[string]bool{}
	unique := types[:0]
	for _, typ := range types {
		if typ == "unknown" {
			return "unknown"
		}
		if !seen[typ] {
			seen[typ] = true
			unique = append(unique, typ)
		}
	}
	return strings.Join(unique, " | ")
}
func codemodeAPICompound(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case '{', '(', '[', '<':
			depth++
		case '}', ')', ']', '>':
			depth--
		case '|', '&':
			if depth == 0 {
				return true
			}
		}
	}
	return false
}
