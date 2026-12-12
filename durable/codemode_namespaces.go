package durable

import (
	"context"
	"sort"
)

// ToolNamespace describes the tools of an extension or a single registration.
type ToolNamespace struct {
	Name         string
	Pending      bool // tools may still arrive while a nested call waits
	Description  string
	Instructions string
	Aliases      []string `json:"aliases,omitempty"`
}

func checkedToolNamespace(source *ToolNamespace, l Limits) (*ToolNamespace, error) {
	if source == nil {
		return nil, nil
	}
	ns := *source
	ns.Aliases = append([]string(nil), ns.Aliases...)
	if err := validateCodemodeNamespaces([]CodemodeNamespace{{Name: ns.Name, Pending: ns.Pending, Description: ns.Description, Instructions: ns.Instructions, Aliases: ns.Aliases, Tools: new([]string{})}}, l); err != nil {
		return nil, err
	}
	return &ns, nil
}

func validateCodemodeNamespaces(namespaces []CodemodeNamespace, l Limits) error {
	if len(namespaces) > l.MaxPage {
		return reject("codemode namespace budget")
	}
	names := map[string]bool{}
	identifiers := map[string]bool{}
	prefixes := map[string]bool{}
	members := map[string]bool{}
	for _, ns := range namespaces {
		identifier := CodemodeIdentifier(ns.Name)
		if ns.Pending && !validToolName(ns.Name) {
			return reject("invalid pending namespace name")
		}
		if len(ns.Aliases) > l.MaxPage {
			return reject("codemode namespace alias budget")
		}
		for _, alias := range ns.Aliases {
			if alias == "" || len(alias) > l.MaxStringBytes {
				return reject("invalid codemode namespace alias")
			}
		}
		if ns.Name == "" || len(ns.Name) > l.MaxStringBytes || len(ns.Prefix) > l.MaxStringBytes || len(ns.Description) > l.MaxStringBytes || len(ns.Instructions) > l.MaxStringBytes || names[ns.Name] || identifiers[identifier] {
			return reject("invalid codemode namespace")
		}
		if ns.Tools == nil {
			if ns.Prefix == "" || prefixes[ns.Prefix] {
				return reject("invalid codemode namespace prefix")
			}
			prefixes[ns.Prefix] = true
		} else {
			if ns.Prefix != "" || len(*ns.Tools) > l.MaxPage {
				return reject("invalid codemode namespace membership")
			}
			for _, name := range *ns.Tools {
				if !validToolName(name) || members[name] {
					return reject("invalid codemode namespace member")
				}
				members[name] = true
			}
		}
		names[ns.Name] = true
		identifiers[identifier] = true
	}
	return nil
}

func copyCodemodeNamespaces(in []CodemodeNamespace) []CodemodeNamespace {
	out := append([]CodemodeNamespace(nil), in...)
	for i := range out {
		out[i].Aliases = append([]string(nil), out[i].Aliases...)
		if out[i].Tools != nil {
			members := append([]string{}, (*out[i].Tools)...)
			out[i].Tools = &members
		}
	}
	return out
}

// Keep the first declaration of each namespace and each tool, including tools
// first declared outside any namespace. The phase captures this alongside its
// tool offers, so prompt and execution don't resolve different selections.
type codemodeNamespaceSelection struct {
	declarations []ToolNamespace
	byTool       map[string]string
}

func captureCodemodeNamespaces(extensions []installedExtension) codemodeNamespaceSelection {
	selection := codemodeNamespaceSelection{byTool: map[string]string{}}
	seen := map[string]bool{}
	declare := func(ns *ToolNamespace) {
		if ns != nil && !seen[ns.Name] {
			selection.declarations = append(selection.declarations, *ns)
			seen[ns.Name] = true
		}
	}
	for _, ext := range extensions {
		declare(ext.namespace)
		for _, ns := range ext.namespaces {
			declare(&ns)
		}
		for _, name := range ext.toolOrder {
			own := ext.tools[name].namespace
			declare(own)
			if _, exists := selection.byTool[name]; exists {
				continue
			}
			ns := own
			if ns == nil {
				ns = ext.namespace
			}
			selection.byTool[name] = ""
			if ns != nil {
				selection.byTool[name] = ns.Name
			}
		}
	}
	sort.Slice(selection.declarations, func(i, j int) bool { return selection.declarations[i].Name < selection.declarations[j].Name })
	return selection
}

func (r *TaskRuntime) codemodeNamespaces(ctx context.Context, tools []CodemodeToolDescription, fallback []CodemodeNamespace) ([]CodemodeNamespace, error) {
	resolved, err := r.phaseAgent(ctx)
	if err != nil {
		return nil, err
	}
	selection := resolved.agent.codemodeNamespaces
	if len(selection.declarations) == 0 {
		return copyCodemodeNamespaces(fallback), nil
	}
	members := map[string][]string{}
	for _, tool := range tools {
		if name := selection.byTool[tool.Name]; name != "" {
			members[name] = append(members[name], tool.Name)
		}
	}
	out := make([]CodemodeNamespace, 0, len(selection.declarations))
	for _, declaration := range selection.declarations {
		tools, ok := members[declaration.Name]
		if !ok {
			tools = []string{}
		}
		out = append(out, CodemodeNamespace{Name: declaration.Name, Pending: declaration.Pending, Description: declaration.Description, Instructions: declaration.Instructions, Aliases: append([]string(nil), declaration.Aliases...), Tools: &tools})
	}
	return out, validateCodemodeNamespaces(out, r.harness.session.limits)
}
