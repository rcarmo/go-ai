package durable

import (
	"context"
	"fmt"
	goai "github.com/rcarmo/go-ai"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
)

// Harness runs persistent model generations and their owned host tools. Opening never starts
// provider effects. Explicit Submit/Resume/Wait may schedule committed work.
type Harness struct {
	session               *Session
	scheduler             *taskScheduler
	options               Options
	hostSettings          atomic.Pointer[HarnessSettings]
	life                  context.Context
	cancel                context.CancelFunc
	mu                    sync.Mutex
	closing               atomic.Bool
	timerFallbackReported atomic.Bool
	workers               map[ID]bool
	telemetryLoaded       map[ID]bool                // mu-owned first invocation of loaded tasks
	telemetryParents      map[ID]*goai.TelemetrySpan // Session-line owned; live-task ancestry only
	pins                  map[ID]map[string]registeredTool
	closeOnce             sync.Once
	closeDone             chan struct{}
	closeErr              error
	providerSessionsMu    sync.Mutex
	usedProviderSessions  map[string]struct{}
	providerSessionOrder  []string
	changed               chan struct{}
	submissionWaiters     map[ID]map[chan struct{}]bool // Session-line owned; bounded registrations.
}
type ConversationHandle struct {
	h  *Harness
	id ID
}
type agentState struct {
	Compaction      *CompactionSettings     `json:"compaction,omitempty"`
	MaxTurns        *int                    `json:"maxTurns,omitempty"`
	ModelTools      *ExtensionFilter        `json:"modelTools,omitempty"`
	Model           ModelRef                `json:"model"`
	Name            string                  `json:"name"`
	Cwd             string                  `json:"cwd,omitempty"`
	SystemPrompt    string                  `json:"systemPrompt"`
	Instructions    *string                 `json:"instructions,omitempty"`
	Settings        RequestSettings         `json:"settings"`
	ThinkingLevel   goai.ModelThinkingLevel `json:"thinkingLevel,omitempty"`
	Extensions      *[]string               `json:"extensions,omitempty"`
	Tools           *[]string               `json:"tools,omitempty"`
	ExtensionFilter *ExtensionFilter        `json:"extensionFilter,omitempty"`
	ToolsRemoved    *[]string               `json:"toolsRemoved,omitempty"`
	// Process-local defaults are injected only for selection, never persisted.
	defaultExtensions *[]string
	paidModels        bool
}

func (h *Harness) selectionAgent(agent agentState) agentState {
	agent.paidModels = h.options.PaidModels
	agent.defaultExtensions = h.options.Extensions
	if settings := h.hostSettings.Load(); settings != nil {
		agent.defaultExtensions = settings.Extensions
	}
	return agent
}

func Open(ctx context.Context, store Storage, options Options) (*Harness, error) {
	if ctx == nil {
		return nil, reject("nil context")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	identity, err := boundedIdentity(options.Identity, DefaultLimits())
	if err != nil {
		return nil, err
	}
	attribution := goai.PiAttribution()
	options.Identity = goai.MergeClientIdentity(&goai.ClientIdentity{Attribution: &attribution}, identity)
	globals, err := cloneCodemodeGlobals(options.CodemodeGlobals, DefaultLimits())
	if err != nil {
		return nil, err
	}
	options.CodemodeGlobals = globals
	if err := validateCodemodeNamespaces(options.CodemodeNamespaces, DefaultLimits()); err != nil {
		return nil, err
	}
	options.CodemodeNamespaces = copyCodemodeNamespaces(options.CodemodeNamespaces)
	if options.Settings != nil {
		if !validAfterFailedRun(options.Settings.AfterFailedRun) {
			return nil, reject("invalid failed-run policy")
		}
		afterFailedRun := options.Settings.AfterFailedRun
		resolved := (&Harness{options: options}).resolvedSettings(RequestSettings{})
		value, err := cloneSettings(resolved, DefaultLimits())
		if err != nil {
			return nil, err
		}
		var restartLimit *uint64
		if options.Settings.RestartLimit != nil {
			limit := *options.Settings.RestartLimit
			restartLimit = &limit
		}
		enabledRetry, enabledCompact := value.Retry.Enabled, value.Compaction.Enabled
		extensions := options.Settings.Extensions
		if extensions != nil {
			names, err := agentSelectionNames(*extensions)
			if err != nil {
				return nil, err
			}
			extensions = &names
		}
		options.Settings = &HarnessSettings{DocumentRetentionMs: copyTaskTime(value.DocumentRetentionMs), ContextRetentionMs: copyTaskTime(value.ContextRetentionMs), Extensions: extensions, Stream: value, Retry: &RetrySettings{Enabled: &enabledRetry, MaxRetries: &value.Retry.MaxRetries, BaseDelayMs: &value.Retry.BaseDelayMs, MaxDelayMs: &value.Retry.MaxDelayMs}, Compaction: &CompactionSettings{Enabled: &enabledCompact, ReserveTokens: &value.Compaction.ReserveTokens, KeepRecentTokens: &value.Compaction.KeepRecentTokens, BackgroundTokens: &value.Compaction.BackgroundTokens}, ToolExecution: value.ToolExecution, SteeringMode: value.SteeringMode, FollowUpMode: value.FollowUpMode, Progress: mergeProgress(nil, value.Progress)}
		options.Settings.RestartLimit = restartLimit
		options.Settings.AfterFailedRun = afterFailedRun
	}
	if options.Extensions != nil {
		names, err := agentSelectionNames(*options.Extensions)
		if err != nil {
			return nil, err
		}
		options.Extensions = &names
	}
	s, e := OpenSessionWithOptions(store, SessionOptions{ReadOnly: options.ReadOnly, Now: options.Now, SetTimer: options.SetTimer, OnReport: options.OnReport})
	if e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(context.Background())
	if options.Catalog != nil {
		options.Models = options.Catalog.GetModel
	}
	if options.Models == nil {
		options.Models = goai.GetModel
	}
	h := &Harness{session: s, options: options, life: life, cancel: cancel, workers: map[ID]bool{}, pins: map[ID]map[string]registeredTool{}, closeDone: make(chan struct{}), changed: make(chan struct{})}
	if options.Settings != nil && options.Settings.Extensions == nil {
		options.Settings.Extensions = options.Extensions
	}
	h.hostSettings.Store(options.Settings)
	// Session cache timers share Harness reporting, but have no task scope.
	// Construction has not published the Session or armed any cache timer yet.
	s.timerReport = func(err error) {
		h.report(context.Background(), err, ReportInfo{Type: "host_error", Callback: "setTimer"})
	}
	s.clockReport = func(err error) { h.report(context.Background(), err, ReportInfo{Type: "host_error", Callback: "now"}) }
	// Source snapshots the current host's global durability policy at each
	// commit call, independently of request/streaming throttling.
	s.persistWithinMs = func() float64 {
		settings := h.hostSettings.Load()
		if settings != nil && settings.Progress != nil && settings.Progress.PersistWithinMs != nil {
			return *settings.Progress.PersistWithinMs
		}
		return 1000
	}
	s.documentRetentionMs = func() int64 {
		settings := h.resolvedSettings(RequestSettings{})
		if settings.DocumentRetentionMs == nil {
			return 600000
		}
		return *settings.DocumentRetentionMs
	}
	recoveryPending := false
	failOpen := func(primary error) (*Harness, error) {
		cancel()
		s.taskScheduler = nil
		// Owned cleanup must finish despite caller cancellation. Report its
		// secondary error only after Close has returned outside all lines;
		// retain the exact primary Open error and bounded callback policy.
		if closeErr := s.Close(context.Background()); closeErr != nil {
			h.report(ctx, closeErr, ReportInfo{Type: "listener_error"})
		}
		// A failed open cannot publish the scheduler's first wake. Keep the
		// host active when durable recovery was still needed; there must be no
		// balancing inactive wake until a later successful open owns the pass.
		if recoveryPending && options.OnWake != nil {
			func() {
				defer func() {
					if value := recover(); value != nil {
						h.report(context.Background(), fmt.Errorf("OnWake callback panic: %v", value), ReportInfo{Type: "host_error", Callback: "onWake"})
					}
				}()
				options.OnWake(Wake{Active: true})
			}()
		}
		return nil, primary
	}
	if s.readOnly {
		if h.options.Registry == nil {
			h.options.Registry = NewRegistry()
		}
		// Inspection can use a paused index, but no scheduler owns this Session.
		h.scheduler = newTaskScheduler(h)
		return h, nil
	}
	state, e := s.Snapshot(ctx)
	if e != nil {
		return failOpen(e)
	}
	if options.Telemetry != nil {
		h.telemetryLoaded = map[ID]bool{}
		for id, task := range state.Tasks {
			if taskManaged(task) && !terminalStatus(task.Status) {
				h.telemetryLoaded[id] = true
			}
		}
	}
	var recovered []Task
	for _, id := range ids(state.Tasks) {
		task := state.Tasks[id]
		if (task.Kind == "pi.generation" || task.Kind == "pi.tool" || task.Execution != nil && task.Execution.Native != nil) && task.Status == "running" {
			recoveryPending = true
			owned, err := copyTask(task, s.limits)
			if err != nil {
				return failOpen(err)
			}
			task = owned
			if task.Restarts < ^uint64(0) {
				task.Restarts++
			}
			task.Status = "pending"
			if task.Execution != nil && task.Execution.Native != nil {
				task.Execution.Native.State.Status = "pending"
			}
			recovered = append(recovered, task)
		}
	}
	// One confirmed running->pending transition per startup admission in ID
	// order, fitting persisted write/frame budgets without dispatching code.
	// Failure/cancellation closes ownership; already adopted prefix survives.
	// A later Open retries only the remaining running records.
	for _, task := range recovered {
		_, e = s.Commit(ctx, func(tx *Tx) (any, error) { return nil, tx.stage(Write{Op: "put-task", Task: &task}) })
		if e != nil {
			return failOpen(e)
		}
	}
	h.scheduler = newTaskScheduler(h)
	h.scheduler.abandoned = map[ID]bool{}
	for id, task := range state.Tasks {
		if task.AbandonOnRestart && !terminalStatus(task.Status) && !toolKeepsChildren(state.Tasks[task.Owner]) {
			h.scheduler.abandoned[id] = true
		}
	}
	s.taskScheduler = h.scheduler
	if options.Registry == nil {
		h.options.Registry = NewRegistry()
	}
	if err := h.options.Registry.registerBuiltinTask(CompactionTask()); err != nil {
		return failOpen(err)
	}
	anchor, err := backgroundAnchorDefinition()
	if err != nil {
		return failOpen(err)
	}
	if _, err = h.options.Registry.RegisterTask(anchor); err != nil {
		return failOpen(err)
	}
	reporter, err := subagentReporterDefinition()
	if err != nil {
		return failOpen(err)
	}
	if _, err = h.options.Registry.RegisterTask(reporter); err != nil {
		return failOpen(err)
	}
	if _, err := h.options.Registry.RegisterTask(nestedToolDefinition()); err != nil {
		return failOpen(err)
	}
	if h.options.PaidModels {
		if err := installPaidModelTools(h.options.Registry); err != nil {
			return failOpen(err)
		}
	}
	h.scheduler.unsubscribe, e = h.options.Registry.subscribeTasks(func() { h.scheduler.externalKick(); h.session.refreshTaskGraphObservers() })
	if e != nil {
		return failOpen(e)
	}
	go h.scheduler.loop()
	h.scheduler.kick() // Publish initial wake metadata without enabling effects.
	return h, nil
}
func (h *Harness) notify() {
	h.mu.Lock()
	close(h.changed)
	h.changed = make(chan struct{})
	h.mu.Unlock()
}
func (h *Harness) Root(ctx context.Context, change AgentChange) (*ConversationHandle, error) {
	return h.RootWithInit(ctx, change, nil)
}

// RootWithInit initializes the reserved root once. Existing roots ignore both
// the convenience agent change and initializer, matching lazy root acquisition.
func (h *Harness) RootWithInit(ctx context.Context, change AgentChange, init ConversationInit) (*ConversationHandle, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing.Load() {
		return nil, h.closedError()
	}
	if h.session.readOnly {
		if _, found, err := h.session.Conversation(ctx, 1); err != nil {
			return nil, err
		} else if !found {
			return nil, &ReadOnlySession{Operation: "a commit with writes"}
		}
		return &ConversationHandle{h: h, id: 1}, nil
	}
	if e := h.configureLockedWithInit(ctx, 1, change, true, init); e != nil {
		return nil, e
	}
	return &ConversationHandle{h: h, id: 1}, nil
}
func (h *Harness) Conversation(ctx context.Context, id ID) (*ConversationHandle, error) {
	if h.closing.Load() {
		return nil, h.closedError()
	}
	_, found, err := h.session.Conversation(ctx, id)
	if err != nil || !found {
		return nil, err
	}
	return &ConversationHandle{h: h, id: id}, nil
}
func (h *Harness) CreateConversation(ctx context.Context, change AgentChange) (*ConversationHandle, error) {
	return h.createConversation(ctx, change, nil)
}

func (h *Harness) createConversation(ctx context.Context, change AgentChange, init func(*Tx, ID) error) (*ConversationHandle, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing.Load() {
		return nil, h.closedError()
	}
	id, e := h.session.MintID(ctx)
	if e != nil {
		return nil, e
	}
	state, e := h.agent(change)
	if e != nil {
		return nil, e
	}
	_, e = h.session.Commit(ctx, func(tx *Tx) (any, error) {
		if err := tx.touchKeys(ALL_KEYS); err != nil {
			return nil, err
		}
		if h.closing.Load() {
			return nil, h.closedError()
		}
		if e := tx.createConversationRecord(Conversation{ID: id, Name: change.Name}); e != nil {
			return nil, e
		}
		v, e := dtoObject(state, h.session.limits)
		if e != nil {
			return nil, e
		}
		{
			candidate, err := tx.current()
			if err != nil {
				return nil, err
			}
			if existing, ok := agentDocument(candidate, id); ok {
				handle, err := tx.documentRecord(existing.ID)
				if err != nil {
					return nil, err
				}
				e = handle.Set(v)
			} else {
				e = reject("created agent unavailable")
			}
		}
		if e != nil {
			return nil, e
		}
		if err := initializeBuiltins(tx, id); err != nil {
			return nil, err
		}
		if init != nil {
			return nil, callConversationInit(init, tx, id)
		}
		return nil, nil
	})
	if e != nil {
		return nil, e
	}
	return &ConversationHandle{h: h, id: id}, nil
}
func (h *Harness) agent(c AgentChange) (agentState, error) {
	if (c.Model.ID == "") != (c.Model.Provider == "") {
		return agentState{}, reject("incomplete model reference")
	}
	switch c.ThinkingLevel {
	case "", "off", "minimal", "low", "medium", "high", "xhigh":
	default:
		return agentState{}, reject("invalid thinking level")
	}
	settings, e := cloneSettings(c.Settings, h.session.limits)
	if e == nil && (len(c.Model.ID) > h.session.limits.MaxStringBytes || len(c.SystemPrompt) > h.session.limits.MaxStringBytes || len(c.Cwd) > h.session.limits.MaxStringBytes) {
		return agentState{}, reject("agent string limit")
	}
	if err := validateConversationCompaction(c.Compaction); err != nil {
		return agentState{}, err
	}
	state := agentState{Compaction: c.Compaction, ModelTools: c.ModelTools, Model: c.Model, Name: c.Name, Cwd: c.Cwd, SystemPrompt: c.SystemPrompt, Settings: settings, ThinkingLevel: c.ThinkingLevel}
	if c.MaxTurns != nil {
		value := *c.MaxTurns
		if value < 1 {
			return agentState{}, reject("maxTurns must be an integer 1 or more")
		}
		state.MaxTurns = &value
	}
	if c.Instructions != nil {
		if len(*c.Instructions) > h.session.limits.MaxStringBytes {
			return agentState{}, reject("agent string limit")
		}
		value := *c.Instructions
		state.Instructions = &value
	}
	for _, selection := range []struct {
		source *[]string
		target **[]string
	}{{c.Extensions, &state.Extensions}, {c.Tools, &state.Tools}} {
		if selection.source == nil {
			continue
		}
		names, err := agentSelectionNames(*selection.source)
		if err != nil {
			return agentState{}, err
		}
		*selection.target = &names
	}
	if c.Extensions != nil && c.ExtensionFilter != nil || c.Tools != nil && c.ToolsRemoved != nil {
		return agentState{}, reject("conflicting agent selection")
	}
	if c.ExtensionFilter != nil {
		value := *c.ExtensionFilter
		var err error
		value.Add, err = agentSelectionNames(value.Add)
		if err != nil {
			return agentState{}, err
		}
		value.Remove, err = agentSelectionNames(value.Remove)
		if err != nil {
			return agentState{}, err
		}
		state.ExtensionFilter = &value
	}
	if c.ToolsRemoved != nil {
		names, err := agentSelectionNames(*c.ToolsRemoved)
		if err != nil {
			return agentState{}, err
		}
		state.ToolsRemoved = &names
	}
	if c.ModelTools != nil {
		add, e := agentSelectionNames(c.ModelTools.Add)
		if e != nil {
			return agentState{}, e
		}
		remove, e := agentSelectionNames(c.ModelTools.Remove)
		if e != nil {
			return agentState{}, e
		}
		state.ModelTools = &ExtensionFilter{Add: add, Remove: remove}
	}
	return state, e
}
func agentDocument(s Snapshot, id ID) (Document, bool) {
	for _, v := range s.Documents {
		if !v.Retired && v.Scope == "conversation" && v.Owner == id && v.Kind == "pi.agent" && v.Key == "" {
			return v, true
		}
	}
	return Document{}, false
}
func (h *Harness) configureLocked(ctx context.Context, id ID, c AgentChange, initializeOnly bool) error {
	return h.configureLockedWithInit(ctx, id, c, initializeOnly, nil)
}

func (h *Harness) configureLockedWithInit(ctx context.Context, id ID, c AgentChange, initializeOnly bool, init ConversationInit) error {
	s, e := h.session.Snapshot(ctx)
	if e != nil {
		return e
	}
	// Harness.Root bootstraps the reserved root conversation, matching the
	// original tx.createRootConversation() inside the root commit. Storage never
	// fabricates it.
	rootBootstrap := initializeOnly && id == 1
	if _, ok := s.Conversations[id]; !ok && !rootBootstrap {
		return reject("unknown conversation")
	}
	if _, found := agentDocument(s, id); initializeOnly && found {
		return nil
	}
	state, e := h.agent(c)
	if e != nil {
		return e
	}
	value, e := dtoObject(state, h.session.limits)
	if e != nil {
		return e
	}
	_, e = h.session.Commit(ctx, func(tx *Tx) (any, error) {
		if err := tx.touchKeys(ALL_KEYS); err != nil {
			return nil, err
		}
		if h.closing.Load() {
			return nil, h.closedError()
		}
		if _, ok := tx.state.Conversations[id]; !ok {
			if !rootBootstrap {
				return nil, reject("unknown conversation")
			}
			if e := tx.createConversationRecord(Conversation{ID: id}); e != nil {
				return nil, e
			}
			candidate, err := tx.current()
			if err != nil {
				return nil, err
			}
			created, ok := agentDocument(candidate, id)
			if !ok {
				return nil, reject("created agent unavailable")
			}
			handle, err := tx.documentRecord(created.ID)
			if err != nil {
				return nil, err
			}
			if err := handle.Set(value); err != nil {
				return nil, err
			}
			if init != nil {
				return nil, callConversationInit(init, tx, id)
			}
			return nil, nil
		}
		doc, found := agentDocument(tx.state, id)
		firstRoot := initializeOnly && id == 1 && !found
		if firstRoot {
			for _, retained := range tx.state.Documents {
				if retained.Scope == "conversation" && retained.Owner == id && retained.Kind == "pi.agent" {
					firstRoot = false
					break
				}
			}
		}
		if firstRoot {
			if err := h.initializeCreatedConversation(tx, tx.state.Conversations[id]); err != nil {
				return nil, err
			}
			candidate, err := tx.current()
			if err != nil {
				return nil, err
			}
			created, ok := agentDocument(candidate, id)
			if !ok {
				return nil, reject("created agent unavailable")
			}
			handle, err := tx.documentRecord(created.ID)
			if err != nil {
				return nil, err
			}
			if err := handle.Set(value); err != nil {
				return nil, err
			}
			if init != nil {
				return nil, callConversationInit(init, tx, id)
			}
			return nil, nil
		}
		if found {
			if c.Compaction == nil && !c.CompactionSet {
				if prior, ok := doc.Value["compaction"]; ok {
					value["compaction"] = prior
				}
			}
			handle, e := tx.documentRecord(doc.ID)
			if e != nil {
				return nil, e
			}
			return nil, handle.Set(value)
		}
		docID, e := tx.mintID()
		if e != nil {
			return nil, e
		}
		_, e = tx.createDocumentRecord(Document{ID: docID, Scope: "conversation", Owner: id, Kind: "pi.agent", Version: 1, Value: value, History: "rewindable", Fork: "asOf"})
		if e != nil {
			return nil, e
		}
		return nil, initializeBuiltins(tx, id)
	})
	return e
}
func compactionOnly(change AgentChange) bool {
	change.Compaction, change.CompactionSet = nil, false
	return reflect.DeepEqual(change, AgentChange{})
}

func (c *ConversationHandle) ID() ID { return c.id }
func (c *ConversationHandle) Configure(ctx context.Context, change AgentChange) error {
	if (change.Compaction != nil || change.CompactionSet) && compactionOnly(change) {
		patch := AgentPatch{Compaction: change.Compaction}
		if change.Compaction == nil {
			patch.Clear = []string{"compaction"}
		}
		return c.ConfigurePatch(ctx, patch)
	}
	c.h.mu.Lock()
	defer c.h.mu.Unlock()
	if c.h.closing.Load() {
		return c.h.closedError()
	}
	return c.h.configureLocked(ctx, c.id, change, false)
}

// Context returns current or as-of provider context. Zero/omitted at means current.
func (c *ConversationHandle) Context(ctx context.Context, cutoff ...ID) (*goai.Context, error) {
	if len(cutoff) > 1 {
		return nil, reject("multiple context cutoffs")
	}
	var at ID
	if len(cutoff) == 1 {
		at = cutoff[0]
	}
	if c.h.closing.Load() {
		return nil, c.h.closedError()
	}
	var a agentState
	view, e := c.h.session.contextView(ctx, c.id, at, func(state Snapshot) error {
		if _, ok := state.Conversations[c.id]; !ok {
			return reject("unknown conversation")
		}
		if d, ok := agentDocument(state, c.id); ok {
			if err := fromObject(d.Value, &a, c.h.session.limits); err != nil {
				return err
			}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	conv := &goai.Context{SystemPrompt: a.SystemPrompt}
	for _, m := range view.Messages {
		conv.Messages = append(conv.Messages, receiptMessage(m))
	}
	return conv, nil
}
func (c *ConversationHandle) ContextView(ctx context.Context, at ID) (ContextView, error) {
	if c.h.closing.Load() {
		return ContextView{}, c.h.closedError()
	}
	return c.h.session.ContextView(ctx, c.id, at)
}

// Entries pages the fork-visible history using the original ID cursor and
// default descending order. The conversation is bound by the handle.
func (c *ConversationHandle) Entries(ctx context.Context, q EntryQuery, limit int, cursor Cursor) (Page[Entry], error) {
	if q.Conversation != 0 && q.Conversation != c.id {
		return Page[Entry]{}, reject("entry query conversation mismatch")
	}
	q.Conversation = c.id
	if c.h.closing.Load() {
		return Page[Entry]{}, c.h.closedError()
	}
	return c.h.session.ScanEntries(ctx, q, limit, cursor)
}

// Commit binds task/document creation to this conversation without enabling
// scheduling. Committed application changes are allowed while work is live.
func (c *ConversationHandle) Commit(ctx context.Context, callback func(*Tx) (any, error), options ...CommitOptions) (any, error) {
	if callback == nil {
		return nil, reject("nil transaction callback")
	}
	if c.h.options.Telemetry != nil && TelemetryFromContext(ctx) != nil {
		buffer := &durableEventBuffer{}
		ctx = context.WithValue(ctx, telemetryEventsContextKey{}, buffer)
		defer buffer.deliver() // Unlock is registered next and runs first.
	}
	c.h.mu.Lock()
	defer c.h.mu.Unlock()
	var value any
	_, err := c.h.commitTasks(ctx, c.id, func(tx *Tx) error {
		var callbackErr error
		value, callbackErr = callback(tx)
		return callbackErr
	}, options...)
	if err != nil {
		return nil, err
	}
	return value, nil
}
func (h *Harness) Snapshot(ctx context.Context) (Snapshot, error) { return h.session.Snapshot(ctx) }

// Inspect returns live work without scheduling, migration, or callbacks.
// Snapshot is the separate raw storage inspection surface.
func (h *Harness) Inspect(ctx context.Context) (HarnessInspection, error) { return h.InspectTasks(ctx) }
func terminalStatus(status string) bool {
	return status == "done" || status == "failed" || status == "aborted"
}
func (h *Harness) Resume(ctx context.Context) error {
	if ctx == nil {
		return reject("nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.closing.Load() {
		return h.closedError()
	}
	if h.session.readOnly {
		return &ReadOnlySession{Operation: "running tasks"}
	}
	h.scheduler.enable()
	return nil
}

// Closed waits for shutdown without initiating it. The result retains the
// first Storage failure after invocation joins and provider cleanup finish.
func (h *Harness) Closed(ctx context.Context) (SessionEnd, error) {
	return h.session.Closed(ctx)
}

func (h *Harness) Close(ctx context.Context) error {
	if ctx == nil {
		return reject("nil context")
	}
	h.closeOnce.Do(func() {
		h.closing.Store(true)
		if h.session.readOnly {
			h.cancel()
			go func() {
				h.closeErr = h.session.Close(context.Background())
				close(h.closeDone)
			}()
			return
		}
		h.scheduler.sealed.Store(true)
		h.scheduler.unsubscribe()
		h.cancel()
		go func() {
			// A held storage call may own the Session line. Signal invocation-owned
			// cancellation without joining that line, then drain admitted work below.
			h.scheduler.signalClose()
			// Synchronise with an admitted submitter before releasing storage.
			h.mu.Lock()
			//lint:ignore SA2001 The empty section is an intentional mutex barrier.
			h.mu.Unlock()
			<-h.scheduler.done
			var joins []<-chan struct{}
			h.session.taskBookkeeping(func() {
				h.scheduler.notifyWaiters(h.closedError())
				for _, r := range h.scheduler.invocations {
					h.scheduler.endOnLine(r)
					joins = append(joins, r.done)
				}
			})
			h.scheduler.dispatchStops()
			for _, done := range joins {
				<-done
			}
			h.cleanupProviderSessions()
			// Actual host return can publish a retry barrier. Release process-only
			// failure tokens and errors only after all host bookkeeping has joined.
			h.session.taskBookkeeping(func() {
				h.scheduler.failed = map[ID]*TaskDefinition{}
				h.scheduler.failures = map[ID]error{}
				h.scheduler.retryAfter = map[ID]uint64{}
				h.scheduler.reconcileRetry = nil
				h.scheduler.wakeSleeping = nil
				h.scheduler.idleIndex = nil
				h.scheduler.reports = nil
				clear(h.telemetryParents)
			})
			h.mu.Lock()
			h.pins = map[ID]map[string]registeredTool{}
			h.mu.Unlock()
			h.closeErr = h.session.requeueAtClose()
			if closeErr := h.session.Close(context.Background()); h.closeErr == nil {
				h.closeErr = closeErr
			} else if closeErr != nil {
				h.report(context.Background(), closeErr, ReportInfo{Type: "listener_error"})
			}
			close(h.closeDone)
		}()
	})
	select {
	case <-h.closeDone:
		return h.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (h *Harness) WaitForIdle(ctx context.Context) error { return h.waitIdleScope(ctx, 0, nil) }
func contextReceipts(s Snapshot, id ID, l Limits) ([]messageReceipt, error) {
	view, e := deriveContextView(s, id, 0, l)
	return view.Messages, e
}

func builtin(tx *Tx, conversation ID, kind string) (*DocumentHandle, error) {
	for _, definition := range mountedDocumentDefinitions {
		if definition.options.Kind == kind {
			return tx.AcquireDocument(definition, conversation, nil, nil)
		}
	}
	for _, d := range tx.state.Documents {
		if !d.Retired && d.Scope == "conversation" && d.Owner == conversation && d.Kind == kind && d.Key == "" {
			return tx.documentRecord(d.ID)
		}
	}
	// Newly initialized plain-Session conversations have no committed baseline.
	// Build a candidate only for that miss; existing handles read staged edits.
	if len(tx.writes) > 0 {
		candidate, err := tx.current()
		if err != nil {
			return nil, err
		}
		for _, d := range candidate.Documents {
			if !d.Retired && d.Scope == "conversation" && d.Owner == conversation && d.Kind == kind && d.Key == "" {
				return tx.documentRecord(d.ID)
			}
		}
	}
	return nil, reject("builtin document missing")
}
func initializeBuiltins(tx *Tx, conversation ID) error {
	// Source tx.doc() acquires these addresses: it never creates duplicate
	// incarnations and stores a required old-version migration base on write.
	for _, definition := range mountedDocumentDefinitions {
		switch definition.options.Kind {
		case "pi.live", "pi.inbox", "pi.usage":
			if _, err := tx.AcquireDocument(definition, conversation, nil, nil); err != nil {
				return err
			}
		}
	}
	if tx.session != nil && tx.session.taskScheduler != nil {
		_, err := ensureProviderDocument(tx, conversation)
		return err
	}
	return nil
}

// commitTasks binds native task creation to an optional conversation.
// Execution replacements still require private runtime actions.
func (h *Harness) commitTasks(ctx context.Context, conversation ID, callback func(*Tx) error, options ...CommitOptions) (uint64, error) {
	if h.closing.Load() {
		return 0, h.closedError()
	}
	deferred, window, err := h.session.commitPolicy(options)
	if err != nil {
		return 0, err
	}
	return h.session.commitPersistence(ctx, func(tx *Tx) error {
		if h.closing.Load() {
			return h.closedError()
		}
		if conversation != 0 {
			if err := tx.touchKeys(conversationKey(conversation)); err != nil {
				return err
			}
			if _, ok := tx.state.Conversations[conversation]; !ok {
				return reject("unknown conversation")
			}
		}
		tx.taskConversation = conversation
		return callback(tx)
	}, true, 0, deferred, window...)
}
func (h *Harness) Task(ctx context.Context, id ID) (TaskRecord, bool, error) {
	var view TaskRecord
	var ok bool
	err := h.session.readTasks(ctx, func(state Snapshot) error {
		if h.closing.Load() {
			return h.closedError()
		}
		task, found := state.Tasks[id]
		ok = found
		if !found {
			return nil
		}
		var err error
		view, err = CanonicalTask(task, h.session.limits)
		return err
	})
	return view, ok, err
}
func (h *Harness) WaitForTask(ctx context.Context, id ID) (TaskRecord, error) {
	if err := h.Resume(ctx); err != nil {
		return TaskRecord{}, err
	}
	return h.waitTask(ctx, id, nil)
}
func (h *Harness) waitTask(ctx context.Context, id ID, binding *TaskRuntime) (TaskRecord, error) {
	if ctx == nil {
		return TaskRecord{}, reject("nil context")
	}
	wait := &taskWait{signal: make(chan struct{}, 1), target: id, binding: binding}
	defer func() {
		h.session.taskBookkeeping(func() { h.scheduler.releaseWaitClaims(wait); delete(h.scheduler.waiters, wait) })
		h.scheduler.kick()
	}()
	for {
		var view TaskRecord
		var terminal bool
		err := h.session.readTasks(ctx, func(state Snapshot) error {
			if h.closing.Load() {
				return h.closedError()
			}
			if binding != nil {
				if err := binding.check(); err != nil {
					return err
				}
			}
			task, ok := state.Tasks[id]
			if !ok {
				return reject("unknown task")
			}
			var err error
			view, err = CanonicalTask(task, h.session.limits)
			if err != nil {
				return err
			}
			terminal = terminalStatus(task.Status)
			if wait.failure != nil {
				return wait.failure
			}
			if terminal {
				return nil
			}
			if binding != nil {
				if err := h.scheduler.admitBoundWait(state, wait, id); err != nil {
					return err
				}
			}
			if !h.scheduler.waiters[wait] && len(h.scheduler.waiters) >= h.session.limits.MaxPage {
				return reject("task waiter capacity")
			}
			h.scheduler.waiters[wait] = true
			return nil
		})
		if err != nil {
			return TaskRecord{}, err
		}
		if terminal {
			return view, nil
		}
		select {
		case <-ctx.Done():
			return TaskRecord{}, ctx.Err()
		case <-h.life.Done():
			return TaskRecord{}, h.closedError()
		case <-wait.signal:
		}
	}
}
func (h *Harness) AbortTask(ctx context.Context, id ID) (string, error) {
	if ctx == nil {
		return "", reject("nil context")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if h.closing.Load() {
		return "", h.closedError()
	}
	if h.session.readOnly {
		return "", &ReadOnlySession{Operation: "running tasks"}
	}
	// Marking or orphaning a task is a storage operation, not a request to
	// start executing other tasks. Leave paused scheduling to Resume.
	result := "marked"
	var join <-chan struct{}
	var cancel context.CancelFunc
	_, err := h.session.Commit(ctx, func(tx *Tx) (any, error) {
		if err := tx.touchKeys(ALL_KEYS); err != nil {
			return nil, err
		}
		if h.closing.Load() {
			return nil, h.closedError()
		}
		task, ok := tx.state.Tasks[id]
		if !ok {
			return nil, reject("unknown task")
		}
		if terminalStatus(task.Status) {
			result = "terminal"
			return nil, nil
		}
		if !taskManaged(task) {
			return nil, reject("legacy raw task has no abort adapter")
		}
		if r := h.scheduler.invocations[id]; r != nil && !r.abortMode {
			join = r.done
			cancel = r.cancel
		}
		task = markTask(task)
		if settled, err := h.scheduler.orphanBlockedAbort(tx, task); settled || err != nil {
			return nil, err
		}
		return nil, tx.stage(Write{Op: "put-task", Task: &task})
	})
	if err != nil {
		return "", err
	}
	if cancel != nil {
		cancel()
	}
	if join != nil {
		select {
		case <-join:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	h.scheduler.kick()
	return result, nil
}
func (h *Harness) InspectTasks(ctx context.Context) (TaskInspectionView, error) {
	result := TaskInspectionView{Scheduling: "paused", Tasks: []TaskInspection{}, Submissions: []Submission{}}
	err := h.session.readTasks(ctx, func(state Snapshot) error {
		if h.closing.Load() {
			result.Scheduling = "closing"
			return h.closedError()
		}
		if h.scheduler.enabled.Load() {
			result.Scheduling = "running"
		}
		snapshot, err := h.options.Registry.taskSnapshot(h.session.limits)
		if err != nil {
			return err
		}
		for _, id := range ids(state.Submissions) {
			submission := state.Submissions[id]
			if submission.Status == "pending" || submission.Status == "running" {
				copy := submission
				value, err := copyObject(submission.Value, h.session.limits)
				if err != nil {
					return err
				}
				copy.Value = value
				result.Submissions = append(result.Submissions, copy)
			}
		}
		for _, id := range ids(state.Tasks) {
			task := state.Tasks[id]
			if terminalStatus(task.Status) {
				continue
			}
			view, err := CanonicalTask(task, h.session.limits)
			if err != nil {
				return err
			}
			item := TaskInspection{Record: view, Kind: "ready"}
			if r := h.scheduler.invocations[id]; r != nil {
				item.Kind = "running"
			} else if taskHasDecidedOutcome(task) {
				item.Kind = "completing"
			} else {
				// Derive dependencies before definition fit, without migration,
				// dispatch or wake. A mark supersedes stale foreign wait members;
				// bottom-up abort also retains terminal-but-unreturned child hosts.
				if taskAborted(task) {
					item.On = h.scheduler.ownedLive(state, id)
					sort.Slice(item.On, func(i, j int) bool { return item.On[i] < item.On[j] })
				} else if view.State.Status == "waiting" {
					for _, member := range view.State.On {
						if child, exists := state.Tasks[member]; exists && !terminalStatus(child.Status) {
							item.On = append(item.On, member)
						}
					}
				}
				if len(item.On) > 0 {
					item.Kind = "waiting"
				} else if task.Execution != nil && task.Execution.Native != nil {
					if reason := h.scheduler.nativeBlockedReason(task, snapshot); reason != "" {
						item.Kind, item.Reason = "blocked", reason
					} else {
						item.Migrates = snapshot.Task(task.Kind).Version() > view.Version
					}
				} else if definition := snapshot.Task(task.Kind); definition != nil {
					// Raw legacy tasks are inspect-only unless the kind is an actual
					// builtin compatibility adapter. Registered arbitrary task defs do
					// not grant migration authority to a record with no Native execution.
					if task.Kind == "pi.generation" || task.Kind == "pi.tool" {
						item.Migrates = definition.Version() > view.Version
					} else {
						item.Kind = "blocked"
						item.Reason = "legacy_raw_task"
					}
				} else if task.Kind != "pi.generation" && task.Kind != "pi.tool" {
					item.Kind = "blocked"
					item.Reason = "legacy_raw_task"
				}
			}
			if item.Kind == "ready" && !taskAborted(task) && view.State.Status == "sleeping" {
				item.Kind, item.Until = "sleeping", view.State.Until
			}
			result.Tasks = append(result.Tasks, item)
		}
		return nil
	})
	return result, err
}

func (h *Harness) cleanupGeneration(tx *Tx, task *Task, hold *BuiltinTaskHold, value JSON) (bool, error) {
	return h.cleanupAnsweredGeneration(tx, task, hold, value, nil)
}

func (h *Harness) cleanupAnsweredGeneration(tx *Tx, task *Task, hold *BuiltinTaskHold, value JSON, afterRun *RunSummary) (bool, error) {
	var checkpoint generationCheckpoint
	if err := fromObject(task.Checkpoint, &checkpoint, tx.limits); err != nil {
		return false, err
	}
	if pending, err := h.prepareFailedCleanup(tx, task, hold, &checkpoint); pending || err != nil {
		return pending, err
	}
	// Input placement and steering may have happened in this same transaction.
	// Settle the actual candidate, not an earlier baseline that loses entry IDs.
	state, err := tx.current()
	if err != nil {
		return false, err
	}
	sub, ok := state.Submissions[hold.Submission]
	if !ok {
		return false, reject("submission unavailable")
	}
	if !terminalStatus(sub.Status) {
		oldValue := sub.Value
		sub.Status = hold.FinalStatus
		if checkpoint.Reset {
			sub.Status = "aborted" // native envelope projects unanswered/reset
			sub.Value = JSON{"errorCode": "reset", "message": value}
		} else if hold.Action == "generation-no-model" {
			sub.Value = JSON{"errorCode": "no_model"}
		} else if hold.Action == "generation-no-answer" {
			sub.Value = JSON{"errorCode": "nothing_to_answer"}
		} else if hold.Action == "generation-model-failure" {
			sub.Value = JSON{"errorCode": "model_error"}
			if hold.Outcome.Error != nil && hold.Outcome.Error.Detail != nil {
				var reason any
				switch detail := hold.Outcome.Error.Detail.Value.(type) {
				case JSON:
					reason = detail["reason"]
				case map[string]any:
					reason = detail["reason"]
				}
				if reason == "interrupted" || reason == "restart_limit" {
					sub.Value = JSON{"errorCode": reason, "detail": hold.Outcome.Error.Message}
				}
			}
		} else if hold.Action == "generation-abort" {
			sub.Value = JSON{"errorCode": "aborted"}
			if value != nil {
				sub.Value["message"] = value
			}
		} else if hold.Action == "scheduler-generation" {
			sub.Value = JSON{"errorCode": hold.Outcome.Status, "reason": hold.Outcome.Reason}
			if abortHandlerCutoff(hold) {
				sub.Value = JSON{"errorCode": "aborted", "detail": hold.Outcome.Error.Message}
			}
			if hold.Entry != 0 {
				sub.Value["message"] = value
			}
		} else {
			sub.Value = JSON{"message": value}
			if hold.Outcome.Status == "failed" && hold.Outcome.Error != nil && hold.Outcome.Error.Detail != nil {
				var detail map[string]any
				switch value := hold.Outcome.Error.Detail.Value.(type) {
				case JSON:
					detail = value
				case map[string]any:
					detail = value
				}
				if detail["reason"] == "model_error" {
					sub.Value["errorCode"] = "model_error"
				}
			}
		}
		if sub.Value["errorCode"] == "model_error" && hold.Outcome.Error != nil {
			sub.Value["detail"] = hold.Outcome.Error.Message
		}
		sub.Value["taskId"] = task.ID
		answer := hold.Entry
		if sub.Type == "continue" && sub.Status != "done" {
			// A persisted failed assistant is a transcript receipt, not the
			// answer of an unanswered entryless submission.
			answer = 0
		}
		retainSubmissionPlacement(oldValue, sub.Value, answer)
		if err := tx.putSubmissionRecord(sub); err != nil {
			return false, err
		}
	}
	for _, id := range checkpoint.Steered {
		steer, exists := state.Submissions[id]
		if !exists {
			return false, reject("steered submission missing")
		}
		if terminalStatus(steer.Status) {
			continue
		}
		// A run has one settlement for all its inputs. Keep each input's own
		// placed entry while sharing the terminal answer/reason/detail.
		oldValue := steer.Value
		steer.Status = sub.Status
		steer.Value, err = copyObject(sub.Value, tx.limits)
		if err != nil {
			return false, err
		}
		delete(steer.Value, "placedEntry")
		delete(steer.Value, "answerEntry")
		retainSubmissionPlacement(oldValue, steer.Value, hold.Entry)
		if err := tx.putSubmissionRecord(steer); err != nil {
			return false, err
		}
	}
	live, err := builtin(tx, task.Conversation, "pi.live")
	if err != nil {
		return false, err
	}
	current, err := live.Get()
	if err != nil {
		return false, err
	}
	run, _ := current["run"].(map[string]any)
	if afterRun != nil && run != nil && submissionEntryID(run["task"]) == task.ID {
		return false, live.Update(func(value JSON) error {
			held := generationObject(value["run"])
			held["inputs"] = []any{}
			held["afterRun"] = JSON{}
			delete(value, "generation")
			delete(value, "tools")
			delete(value, "nestedTools")
			return nil
		})
	}
	if run == nil || fmt.Sprint(run["task"]) == strconv.FormatUint(uint64(task.ID), 10) {
		if err = live.Update(func(value JSON) error {
			if run != nil {
				if err := recordRunFailure(value, run, *task, sub, hold); err != nil {
					return err
				}
			}
			delete(value, "run")
			delete(value, "generation")
			delete(value, "tools")
			if hold.KeepQueued || failurePolicyApplies(hold) && checkpoint.AfterFailedRun == "keep" {
				value["failedRun"] = true
			} else {
				delete(value, "failedRun")
			}
			return nil
		}); err != nil {
			return false, err
		}
	}
	if !hold.KeepQueued && (run == nil || submissionEntryID(run["task"]) == task.ID) && (!failurePolicyApplies(hold) || checkpoint.AfterFailedRun == "continue") {
		keepFailure := checkpoint.Reset || failurePolicyApplies(hold) && checkpoint.AfterFailedRun == "continue"
		if err := h.startQueuedRunBoundary(tx, task.Conversation, task.ID, keepFailure, boundaryDecision(*task, hold)); err != nil {
			return false, err
		}
	}
	inbox, err := builtin(tx, task.Conversation, "pi.inbox")
	if err != nil {
		return false, err
	}
	return false, inbox.Update(func(value JSON) error {
		items, ok := value["items"].([]any)
		if !ok {
			return reject("inbox shape")
		}
		keep := []any{}
		for _, item := range items {
			object, ok := item.(map[string]any)
			if !ok {
				return reject("inbox item")
			}
			if fmt.Sprint(object["id"]) != strconv.FormatUint(uint64(hold.Submission), 10) {
				keep = append(keep, item)
			}
		}
		value["items"] = keep
		return nil
	})
}
func (h *Harness) finalizeBuiltinHold(tx *Tx, task Task) error {
	owned, err := copyTask(task, tx.limits)
	if err != nil {
		return err
	}
	task = owned
	hold := task.Execution.Builtin.Hold
	if hold == nil || hold.Stage != "held" {
		return reject("builtin hold not finalisable")
	}
	if hold.Action == "generation-receipt" || hold.Action == "generation-no-model" || hold.Action == "generation-no-answer" || hold.Action == "generation-model-failure" {
		var value JSON
		if hold.Entry != 0 {
			entry, ok := tx.state.Entries[hold.Entry]
			if !ok {
				return reject("hold receipt missing")
			}
			var err error
			if value, err = entryMessageValue(entry, tx.limits); err != nil {
				return err
			}
		}
		// Fresh decisions already ran endRun. Only legacy held receipts with
		// pending inputs need boundary cleanup here; repeating it could place
		// writes queued for a later live run.
		if !terminalStatus(tx.state.Submissions[hold.Submission].Status) {
			if pending, err := h.cleanupGeneration(tx, &task, hold, value); err != nil {
				return err
			} else if pending {
				return nil
			}
		}
	}
	if hold.Action == "scheduler-generation" {
		var cp generationCheckpoint
		if err := fromObject(task.Checkpoint, &cp, tx.limits); err != nil {
			return err
		}
		value := JSON{"errorCode": hold.Outcome.Status}
		if hold.Outcome.Status == "orphaned" {
			value["errorCode"] = hold.Outcome.Reason
		}
		if cp.Partial != nil && !abortHandlerCutoff(hold) {
			receipt := *cp.Partial
			receipt.StopReason = goai.StopReasonAborted
			encoded, err := dtoObject(receipt, tx.limits)
			if err != nil {
				return err
			}
			id, err := tx.mintID()
			if err != nil {
				return err
			}
			if err := tx.appendMessage(id, task.Conversation, task.ID, encoded); err != nil {
				return err
			}
			hold.Entry = id
			value = encoded
			usage, err := builtin(tx, task.Conversation, "pi.usage")
			if err != nil {
				return err
			}
			if err := usage.Update(func(v JSON) error { return addModelUsage(v, receipt, tx.limits) }); err != nil {
				return err
			}
			cp.Partial = nil
			checkpoint, err := dtoObject(cp, tx.limits)
			if err != nil {
				return err
			}
			task.Checkpoint = checkpoint
		}
		if _, err := h.cleanupGeneration(tx, &task, hold, value); err != nil {
			return err
		}
	}
	// Stored scheduler-tool holds retain their legacy receipt cleanup. New
	// scheduler-tool-missing holds settle without inventing transcript records;
	// context derivation supplies the missing-result envelope to the provider.
	if hold.Action == "scheduler-tool" {
		var cp toolCheckpoint
		if err := fromObject(task.Checkpoint, &cp, tx.limits); err != nil {
			return err
		}
		code := hold.Outcome.Status
		if hold.Outcome.Status == "orphaned" {
			code = hold.Outcome.Reason
		}
		text := cp.Output
		if text != "" {
			text += "\n"
		}
		text += code
		if len(text) > MaxToolOutputBytes {
			text = code
		}
		receipt := MessageReceipt{Role: goai.RoleToolResult, ToolCallID: cp.CallID, ToolName: cp.Offer.Name, Content: []goai.ContentBlock{{Type: "text", Text: text}}, IsError: true, ErrorCode: code, Details: JSON{}}
		value, err := dtoObject(receipt, tx.limits)
		if err != nil {
			return err
		}
		id, err := tx.mintID()
		if err != nil {
			return err
		}
		if err := tx.appendMessage(id, task.Conversation, task.ID, value); err != nil {
			return err
		}
		hold.Entry = id
		cp.Result = &receipt
		cp.ErrorCode = code
		checkpoint, err := dtoObject(cp, tx.limits)
		if err != nil {
			return err
		}
		task.Checkpoint = checkpoint
	}
	hold.Stage = "final"
	task.Status = hold.FinalStatus
	return tx.stage(Write{Op: "put-task", Task: &task})
}

// taskInScope walks ownership only, stopping at every retained background
// ancestor unless explicitly crossed. Direct conversation starts inside scope.
func taskInScope(state Snapshot, task Task, conversation ID, crossBackground bool) bool {
	if taskBackground(task) && !crossBackground {
		return false
	}
	current := task
	seen := map[ID]bool{}
	for {
		if current.Owner == 0 {
			if conversation == 0 && state.Conversations[current.Conversation].Owner == 0 {
				return true
			}
			if current.Conversation == conversation {
				return true
			}
		}
		owner := current.Owner
		if owner == 0 {
			owner = state.Conversations[current.Conversation].Owner
		}
		if owner == 0 || seen[owner] {
			return false
		}
		seen[owner] = true
		parent, ok := state.Tasks[owner]
		if !ok || taskBackground(parent) && !crossBackground {
			return false
		}
		current = parent
	}
}
func (c *ConversationHandle) WaitForIdle(ctx context.Context) error {
	return c.h.waitIdleScope(ctx, c.id, nil)
}
func (h *Harness) waitIdleScope(ctx context.Context, conversation ID, binding *TaskRuntime) error {
	if ctx == nil {
		return reject("nil context")
	}
	if binding != nil {
		if err := binding.check(); err != nil {
			return err
		}
		// Bound enable is checked and applied within its first idle admission.
		// A capability sealed while queued never creates an external retry epoch.
		return h.waitIdleAdmissionMode(ctx, conversation, binding, true)
	}
	if err := h.Resume(ctx); err != nil {
		return err
	}
	return h.waitIdleAdmission(ctx, conversation, nil)
}

func (h *Harness) waitIdleAdmission(ctx context.Context, conversation ID, binding *TaskRuntime) error {
	return h.waitIdleAdmissionMode(ctx, conversation, binding, false)
}
func (h *Harness) waitIdleAdmissionMode(ctx context.Context, conversation ID, binding *TaskRuntime, enable bool) error {
	rootWait := &taskWait{signal: make(chan struct{}, 1), binding: binding, idleScope: &conversation}
	defer func() {
		h.session.taskBookkeeping(func() {
			h.scheduler.releaseWaitClaims(rootWait)
			delete(h.scheduler.waiters, rootWait)
		})
		h.scheduler.kick()
	}()
	for {
		idle := true
		err := h.session.readTaskView(ctx, func(state Snapshot, published bool) error {
			if h.closing.Load() {
				return h.closedError()
			}
			if binding != nil {
				if err := binding.check(); err != nil {
					return err
				}
			}
			if rootWait.failure != nil {
				return rootWait.failure
			}
			if enable {
				h.scheduler.enable()
				enable = false
			}
			targets := h.scheduler.idleTargetsForView(state, conversation, published)
			idle = len(targets) == 0
			if idle {
				h.scheduler.releaseWaitClaims(rootWait)
				return nil
			}
			if !h.scheduler.waiters[rootWait] && len(h.scheduler.waiters) >= h.session.limits.MaxPage {
				return reject("idle waiter capacity")
			}
			if binding != nil {
				if err := h.scheduler.admitBoundTargets(state, rootWait, targets); err != nil {
					// Admission failed while still holding this original line: no
					// provisional ticket can escape into a reservation pass.
					h.scheduler.releaseWaitClaims(rootWait)
					delete(h.scheduler.waiters, rootWait)
					return err
				}
			}
			h.scheduler.waiters[rootWait] = true
			return nil
		})
		if err != nil {
			return err
		}
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.life.Done():
			return h.closedError()
		case <-rootWait.signal:
		}
	}
}
func (h *Harness) withdrawScopedInputs(tx *Tx, conversation ID, cross bool, cancelledOwners map[ID]bool) error {
	return h.withdrawScopedInputBatch(tx, conversation, cross, cancelledOwners, false)
}
func (h *Harness) withdrawScopedInputBatch(tx *Tx, conversation ID, cross bool, cancelledOwners map[ID]bool, one bool) error {
	affected := map[ID]bool{}
	inboxOnly := map[ID]map[ID]bool{}
	state := tx.state
	var stateErr error
	if len(tx.writes) > 0 {
		state, stateErr = tx.current()
		if stateErr != nil {
			return stateErr
		}
	}
	for _, subID := range ids(state.Submissions) {
		sub := state.Submissions[subID]
		if sub.Type != "follow-up" && sub.Type != "steer" || terminalStatus(sub.Status) {
			continue
		}
		selected := false
		probe := Task{Conversation: sub.Conversation}
		if cancelledOwners == nil {
			selected = taskInScope(tx.state, probe, conversation, cross)
		} else {
			selected = taskBelowCancelled(state, probe)
		}
		if !selected || submissionEntryID(sub.Value["placedEntry"]) != 0 {
			continue
		}
		queued, hasQueuedTask := false, false
		for _, taskID := range ids(tx.state.Tasks) {
			task := tx.state.Tasks[taskID]
			if task.Kind != "pi.generation" {
				continue
			}
			var cp generationCheckpoint
			if fromObject(task.Checkpoint, &cp, tx.limits) != nil {
				continue
			}
			if cp.Submission == sub.ID && cp.Phase == "queued" && cp.InputEntry == 0 {
				queued, hasQueuedTask = true, true
				if len(h.scheduler.ownedLive(state, task.ID)) > 0 {
					// Keep the run/submission live while real descendants join;
					// scheduler abort dispatch later performs terminal cleanup.
					if !taskAborted(task) {
						task = markTask(task)
						if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
							return err
						}
					}
					if one && len(tx.writes) > 0 {
						return nil
					}
					queued = false
					break
				}
				cp.Abort = true
				if err := settleQueuedGenerationAbort(tx, task, cp); err != nil {
					return err
				}
				break
			}
		}
		if !queued {
			if !hasQueuedTask {
				if inboxOnly[sub.Conversation] == nil {
					inboxOnly[sub.Conversation] = map[ID]bool{}
				}
				inboxOnly[sub.Conversation][sub.ID] = true
			}
			continue
		}
		sub.Status = "aborted"
		sub.Value = JSON{"errorCode": "aborted"}
		if err := tx.putSubmissionRecord(sub); err != nil {
			return err
		}
		affected[sub.Conversation] = true
		if one {
			break
		}
	}
	for id := range affected {
		inbox, err := builtin(tx, id, "pi.inbox")
		if err != nil {
			return err
		}
		if err := inbox.Update(func(value JSON) error {
			items, ok := value["items"].([]any)
			if !ok {
				return reject("inbox shape")
			}
			keep := []any{}
			for _, item := range items {
				obj, ok := item.(map[string]any)
				if !ok {
					return reject("inbox item")
				}
				remove := false
				for _, sub := range tx.state.Submissions {
					if sub.Conversation == id && (sub.Type == "follow-up" || sub.Type == "steer") && fmt.Sprint(obj["id"]) == strconv.FormatUint(uint64(sub.ID), 10) {
						current, _ := tx.current()
						if terminalStatus(current.Submissions[sub.ID].Status) {
							remove = true
						}
					}
				}
				if !remove {
					keep = append(keep, item)
				}
			}
			value["items"] = keep
			return nil
		}); err != nil {
			return err
		}
		// Withdrawal is a final boundary too: queued passive writes survive
		// cancellation and are placed after the removed inputs.
		if err := h.placeQueuedWrites(tx, id); err != nil {
			return err
		}
	}
	if len(inboxOnly) == 0 || (one && len(tx.writes) > 0) {
		return nil
	}
	// Canonical follow-ups are queued in the inbox, without a generation
	// task of their own until placement. Settle and remove them atomically.
	for _, id := range ids(state.Documents) {
		doc := state.Documents[id]
		eligible := inboxOnly[doc.Owner]
		if doc.Retired || doc.Scope != "conversation" || doc.Kind != "pi.inbox" || doc.Key != "" || len(eligible) == 0 {
			continue
		}
		changed, err := withdrawInboxInputs(tx, doc.Owner, "aborted", eligible, one)
		if err != nil || (one && changed) {
			return err
		}
	}
	return nil
}
