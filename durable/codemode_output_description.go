package durable

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// DescribeCodemodeToolOutput returns a compact non-text result hint. An empty
// string means the tool already resolves to text.
func DescribeCodemodeToolOutput(name string, schema JSON) string {
	typ := codemodeSchemaType(schema, 0)
	if typ == "string" {
		return ""
	}
	fields := codemodeOutputFields(schema, schema, 1)
	if fields == "" {
		root := codemodeOutputFollowRef(schema, schema)
		branches, _ := root["anyOf"].([]any)
		if root["anyOf"] == nil {
			branches, _ = root["oneOf"].([]any)
		}
		parts := make([]string, 0, len(branches))
		for _, branch := range branches {
			part := codemodeOutputFields(branch, schema, 0)
			if part == "" {
				parts = nil
				break
			}
			parts = append(parts, part)
		}
		fields = strings.Join(parts, " | ")
	}
	if fields != "" {
		return "`" + fields + "`"
	}
	if !strings.Contains(typ, "\n") {
		return "`" + typ + "`"
	}
	encoded, _ := json.Marshal(name)
	return "a value; `await api(" + string(encoded) + ")` shows its type"
}

func codemodeOutputFollowRef(value any, root JSON) map[string]any {
	var seen map[string]bool
	object, _ := codemodeSchemaMap(value)
	for object != nil {
		ref, ok := object["$ref"].(string)
		if !ok || seen[ref] {
			break
		}
		target, found := ResolveCodemodeSchemaRef(ref, root)
		next, ok := codemodeSchemaMap(target)
		if !found || !ok {
			break
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		seen[ref] = true
		object = next
	}
	return object
}

func codemodeOutputFields(value any, root JSON, depth int) string {
	object := codemodeOutputFollowRef(value, root)
	properties, ok := codemodeSchemaMap(object["properties"])
	if object["type"] != "object" || !ok {
		return ""
	}
	keys := make([]string, 0, len(properties))
	for name := range properties {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	required, _ := object["required"].([]any)
	for i, name := range keys {
		field := properties[name]
		if !slices.Contains(required, any(name)) {
			keys[i] += "?"
		}
		if constant, ok := codemodeOutputFollowRef(field, root)["const"]; ok {
			if encoded, err := json.Marshal(constant); err == nil {
				keys[i] += ": " + string(encoded)
			}
		} else if depth > 0 {
			if child := codemodeOutputFields(field, root, depth-1); child != "" {
				keys[i] += ": " + child
			}
		}
	}
	return "{ " + strings.Join(keys, ", ") + " }"
}

// CodemodeOfferedToolsLine describes exceptions to text results. It describes
// only the tools supplied by the caller and does not grant discovery or dispatch.
func CodemodeOfferedToolsLine(tools []CodemodeToolDescription) string {
	type entry struct {
		shape string
		calls []string
	}
	var entries []entry
	byShape := map[string]int{}
	for _, tool := range tools {
		shape := DescribeCodemodeToolOutput(tool.Name, tool.OutputSchema)
		if shape == "" {
			continue
		}
		index, ok := byShape[shape]
		if !ok {
			index = len(entries)
			byShape[shape] = index
			entries = append(entries, entry{shape: shape})
		}
		entries[index].calls = append(entries[index].calls, "`tools."+CodemodeIdentifier(tool.Name)+"()`")
	}
	if len(entries) == 0 {
		return ""
	}
	pieces := make([]string, 0, len(entries))
	for _, e := range entries {
		pieces = append(pieces, strings.Join(e.calls, ", ")+" to "+e.shape)
	}
	return "In scripts, the tools you are offered resolve to text, except: " + strings.Join(pieces, "; ") + "."
}
