package durable

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/rcarmo/go-ai/internal/quickjs"
)

var codemodeDiscoveryNames = [...]string{"api", "searchTools", "describeTool", "describeNamespace"}

func quickjsDiscoveryGlobals(start CodemodeStart) []quickjs.Global {
	globals := make([]quickjs.Global, 0, len(codemodeDiscoveryNames))
	for _, name := range codemodeDiscoveryNames {
		globals = append(globals, quickjs.Global{Name: name, Spread: true, Execute: func(_ context.Context, raw json.RawMessage) (json.RawMessage, error) {
			var args []json.RawMessage
			if err := json.Unmarshal(raw, &args); err != nil {
				return nil, fmt.Errorf("invalid %s arguments", name)
			}
			if name == "api" {
				text, err := codemodeAPI(start, args)
				if err != nil {
					return nil, err
				}
				return json.Marshal(text)
			}
			var query string
			if len(args) == 0 || len(args[0]) == 0 || args[0][0] != '"' || json.Unmarshal(args[0], &query) != nil {
				switch name {
				case "searchTools":
					return nil, fmt.Errorf("searchTools() expects a query string")
				case "describeTool":
					return nil, fmt.Errorf("describeTool() expects a tool name")
				default:
					return nil, fmt.Errorf("describeNamespace() expects a namespace name")
				}
			}
			switch name {
			case "describeTool":
				if len(args) != 1 {
					return nil, fmt.Errorf("invalid describeTool arguments")
				}
				for _, tool := range start.Tools {
					if tool.Name == query || tool.Identifier == query {
						return json.Marshal(RenderCodemodeToolSample(tool))
					}
				}
			case "describeNamespace":
				if len(args) != 1 {
					return nil, fmt.Errorf("invalid describeNamespace arguments")
				}
				id := CodemodeIdentifier(query)
				for _, ns := range start.Namespaces {
					if CodemodeIdentifier(ns.Name) != id && !slices.ContainsFunc(ns.Aliases, func(name string) bool { return CodemodeIdentifier(name) == id }) {
						continue
					}
					names := []string{}
					for _, t := range start.Tools {
						if selected := CodemodeNamespaceOf(t.Name, start.Namespaces); selected != nil && selected.Name == ns.Name {
							names = append(names, t.Identifier)
						}
					}
					value := JSON{"name": ns.Name, "tools": names}
					if ns.Description != "" {
						value["description"] = ns.Description
					}
					if ns.Instructions != "" {
						value["instructions"] = ns.Instructions
					}
					return json.Marshal(value)
				}
			case "searchTools":
				limit, scope, err := codemodeDiscoverySearchOptions(start, args[1:])
				if err != nil {
					return nil, err
				}
				matches := codemodeDiscoverySearch(start, query, limit, scope)
				out := make([]JSON, 0, len(matches))
				for _, t := range matches {
					out = append(out, JSON{"name": t.Identifier, "description": RenderCodemodeToolSample(t)})
				}
				return json.Marshal(out)
			}
			return nil, nil
		}})
	}
	return globals
}

func codemodeDiscoverySearchOptions(start CodemodeStart, args []json.RawMessage) (int, map[string]bool, error) {
	limit := DefaultToolSearchLimit
	if len(args) == 0 {
		return limit, nil, nil
	}
	var fields map[string]json.RawMessage
	if len(args) != 1 || json.Unmarshal(args[0], &fields) != nil || fields == nil {
		return 0, nil, fmt.Errorf("invalid searchTools options")
	}
	if raw, ok := fields["limit"]; ok {
		if string(raw) == "null" || json.Unmarshal(raw, &limit) != nil || limit < 1 || limit > 4096 {
			return 0, nil, fmt.Errorf("searchTools() limit must be a positive integer no greater than 4096")
		}
	}
	if raw, ok := fields["namespace"]; ok {
		var name string
		if string(raw) == "null" || json.Unmarshal(raw, &name) != nil {
			return 0, nil, fmt.Errorf("searchTools() namespace must be a string")
		}
		if name != "" {
			return limit, codemodeNamespaceScope(codemodeFindNamespaces(start, name)), nil
		}
	}
	return limit, nil, nil
}

func codemodeDiscoveryName(name string) bool { return slices.Contains(codemodeDiscoveryNames[:], name) }
func codemodeDiscoveryOutcome(start CodemodeStart, call CodemodeCall) (any, error) {
	raw, err := json.Marshal(call.Arguments["args"])
	if err != nil {
		return nil, err
	}
	for _, global := range quickjsDiscoveryGlobals(start) {
		if global.Name == call.Name {
			out, err := global.Execute(context.Background(), raw)
			if err != nil {
				return nil, err
			}
			if len(out) == 0 {
				return CodemodeUndefined, nil
			}
			var value any
			if err = decodeQuickJSValue(out, &value); err != nil {
				return nil, err
			}
			return value, nil
		}
	}
	return nil, fmt.Errorf("unknown codemode global %s", call.Name)
}
