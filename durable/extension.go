package durable

// Extension publishes a named group of tools, tasks and prompt sections as one
// immutable registry revision. Replacing a name retains its installation order.
type Extension struct {
	Namespace       *ToolNamespace
	Namespaces      []ToolNamespace // declarations in addition to the extension and tool namespaces
	Name            string
	Tools           []ToolRegistration
	Tasks           []*TaskDefinition
	Sections        []PromptSection
	Hooks           GenerationHooks
	ToolHooks       ToolHooks
	CompactionHooks CompactionHooks
	// Wraps run in declaration order after selected definitions compose, before
	// tool filtering. Callbacks must be pure; failures drop only their target.
	Wraps     []ExtensionWrap
	TaskHooks []TaskHookRegistration
}

// ExtensionWrap specifies exactly one tool or prompt-section wrapper. Wrapped
// definitions must retain their target name/key and satisfy registration rules.
type ExtensionWrap struct {
	Tool        string
	Section     string
	WrapTool    func(ToolRegistration) (ToolRegistration, error)
	WrapSection func(PromptSection) (PromptSection, error)
}
type installedExtension struct {
	source          *Extension
	namespace       *ToolNamespace
	namespaces      []ToolNamespace
	name            string
	tools           map[string]registeredTool
	toolOrder       []string
	tasks           map[string]*TaskDefinition
	sections        []PromptSection
	hooks           GenerationHooks
	toolHooks       ToolHooks
	compactionHooks CompactionHooks
	wraps           []ExtensionWrap
	taskHooks       []TaskHookRegistration
}

func (r *Registry) effectiveToolsLocked() map[string]registeredTool {
	tools := make(map[string]registeredTool, len(r.tools))
	for name, tool := range r.tools {
		tools[name] = tool
	}
	for _, ext := range r.extensions {
		for name, tool := range ext.tools {
			tools[name] = tool
		}
	}
	return tools
}
func (r *Registry) effectiveTasksLocked() map[string]*TaskDefinition {
	tasks := make(map[string]*TaskDefinition, len(r.tasks))
	for name, task := range r.tasks {
		tasks[name] = task
	}
	for _, ext := range r.extensions {
		for name, task := range ext.tasks {
			tasks[name] = task
		}
	}
	return tasks
}
func (r *Registry) Install(extension *Extension) error {
	if r == nil || extension == nil || !validKind(extension.Name) {
		return reject("invalid extension")
	}
	prepared := installedExtension{source: extension, name: extension.Name, tools: map[string]registeredTool{}, tasks: map[string]*TaskDefinition{}, sections: append([]PromptSection(nil), extension.Sections...), hooks: extension.Hooks, toolHooks: extension.ToolHooks, compactionHooks: extension.CompactionHooks}
	namespace, err := checkedToolNamespace(extension.Namespace, DefaultLimits())
	if err != nil {
		return err
	}
	prepared.namespace = namespace
	if len(extension.Namespaces) > DefaultLimits().MaxPage {
		return reject("extension namespace limit")
	}
	for _, source := range extension.Namespaces {
		owned, err := checkedToolNamespace(&source, DefaultLimits())
		if err != nil {
			return err
		}
		prepared.namespaces = append(prepared.namespaces, *owned)
	}
	prepared.wraps = append([]ExtensionWrap(nil), extension.Wraps...)
	if len(prepared.wraps) > DefaultLimits().MaxPage {
		return reject("extension wrapper limit")
	}
	for _, wrap := range prepared.wraps {
		tool := wrap.Section == "" && wrap.WrapTool != nil && wrap.WrapSection == nil && validToolName(wrap.Tool)
		section := wrap.Section != "" && wrap.Tool == "" && wrap.WrapSection != nil && wrap.WrapTool == nil && validPromptKey(wrap.Section)
		if !tool && !section {
			return reject("invalid extension wrapper")
		}
	}
	if len(extension.TaskHooks) > DefaultLimits().MaxPage {
		return reject("extension task hook limit")
	}
	for _, registration := range extension.TaskHooks {
		if !validKind(registration.Task) || len(registration.Handlers) > DefaultLimits().MaxMembers {
			return reject("invalid task hook registration")
		}
		owned := TaskHookRegistration{Task: registration.Task, Handlers: map[string]TaskHook{}}
		for name, handler := range registration.Handlers {
			if !validKind(name) || handler == nil {
				return reject("invalid task hook handler")
			}
			owned.Handlers[name] = handler
		}
		prepared.taskHooks = append(prepared.taskHooks, owned)
	}
	trial := NewRegistry()
	for _, tool := range extension.Tools {
		if _, exists := prepared.tools[tool.Definition.Name]; exists {
			return reject("duplicate extension tool")
		}
		if err := trial.Register(tool); err != nil {
			return err
		}
		registration := trial.tools[tool.Definition.Name]
		registration.extension = prepared.name
		prepared.tools[tool.Definition.Name] = registration
		prepared.toolOrder = append(prepared.toolOrder, tool.Definition.Name)
	}
	for _, task := range extension.Tasks {
		if task == nil || !task.constructed {
			return reject("invalid extension task")
		}
		if task.options.Kind == "pi.compaction" || task.options.Kind == nestedToolKind {
			return reject("builtin task cannot be replaced")
		}
		if _, exists := prepared.tasks[task.Kind()]; exists {
			return reject("duplicate extension task")
		}
		prepared.tasks[task.Kind()] = task
	}
	keys := map[string]bool{}
	for _, section := range prepared.sections {
		if !validPromptSection(section) || section.Key == "instructions" || keys[section.Key] {
			return reject("invalid extension section")
		}
		keys[section.Key] = true
	}
	r.mu.Lock()
	index := -1
	for i, ext := range r.extensions {
		if ext.name == prepared.name {
			index = i
			continue
		}
		for name := range prepared.tasks {
			if ext.tasks[name] != nil {
				r.mu.Unlock()
				return reject("extension task collision")
			}
		}
	}
	for name := range prepared.tasks {
		if r.tasks[name] != nil {
			r.mu.Unlock()
			return reject("extension task collision")
		}
	}
	next := append([]installedExtension(nil), r.extensions...)
	if index < 0 {
		next = append(next, prepared)
	} else {
		next[index] = prepared
	}
	if len(next) > DefaultLimits().MaxPage {
		r.mu.Unlock()
		return reject("extension registry capacity")
	}
	toolNames, taskNames := map[string]bool{}, map[string]bool{}
	for name := range r.tools {
		toolNames[name] = true
	}
	for name := range r.tasks {
		taskNames[name] = true
	}
	for _, extension := range next {
		for name := range extension.tools {
			toolNames[name] = true
		}
		for name := range extension.tasks {
			taskNames[name] = true
		}
	}
	if len(toolNames) > MaxTools || len(taskNames) > DefaultLimits().MaxPage {
		r.mu.Unlock()
		return reject("extension resource capacity")
	}
	r.extensions = next
	wake := r.taskListenersLocked()
	r.mu.Unlock()
	for _, notify := range wake {
		notify()
	}
	return nil
}
func (r *Registry) Uninstall(extension *Extension) {
	if r == nil || extension == nil {
		return
	}
	r.mu.Lock()
	found := false
	for i, ext := range r.extensions {
		if ext.name == extension.Name {
			r.extensions = append(r.extensions[:i], r.extensions[i+1:]...)
			found = true
			break
		}
	}
	wake := r.taskListenersLocked()
	r.mu.Unlock()
	if found {
		for _, notify := range wake {
			notify()
		}
	}
}
func (r *Registry) Installed() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, len(r.extensions))
	for i, ext := range r.extensions {
		names[i] = ext.name
	}
	return names
}
func (r *Registry) PromptSections() []PromptSection {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	sections := []PromptSection{}
	for _, ext := range r.extensions {
		sections = append(sections, ext.sections...)
	}
	return sections
}
