package durable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	goai "github.com/rcarmo/go-ai"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Registry cardinality follows the native record/page budget, not an arbitrary
// 16-tool runtime policy. Generation rounds are bounded by storage admission.
const MaxTools = 256
const MaxToolOutputBytes = 50 << 10

// ToolRegistration is copied at registration. Version/Implementation identify
// code selected for an intent. ReplaySafe defaults false; external idempotency
// remains the host's responsibility even when both replay policies permit it.
type ToolRegistration struct {
	paidModel              bool           // private reserved adapter registration authority
	describeCodemodeModels bool           // private, host-permission-gated presentation only
	StructuredOutputSchema JSON           // optional native schema for nested structured results
	Namespace              *ToolNamespace // Codemode presentation; overrides the extension's namespace
	Deferred               bool
	Callers                []string // nil permits model and tools; explicit empty permits neither
	Definition             goai.Tool
	Implementation         string
	Version                uint64
	ReplaySafe             bool
	ExecutionMode          string
	// PrepareArguments repairs detached model arguments before validation. Its
	// result is persisted as intent; it never reruns for a started recovery.
	PrepareArguments func(context.Context, any) (any, error)
	// Nil uses 50KiB/2000-line head retention. Configured limits select a
	// bounded head/tail window and report discarded progress counts.
	OutputLimits *ToolOutputLimits
	// Validator is a legacy native callback without a pinned source export.
	// Shared schema validation still runs after it. Source callers use
	// PrepareArguments; removal of this extra native API remains open.
	Validator func(context.Context, any) (any, error)
	Execute   func(context.Context, any, *ToolAPI) (ToolResult, error)
	// Cancel cleans up external work after a park. It does not produce a result.
	Cancel func(context.Context, any, *ToolAPI) error
}
type toolOffer struct {
	ConstrainedSampling    *goai.ToolConstrainedSampling `json:"constrainedSampling,omitempty"`
	StructuredOutputSchema JSON                          `json:"structuredOutputSchema,omitempty"`
	Deferred               bool                          `json:"deferred,omitempty"`
	Callers                *[]string                     `json:"callers,omitempty"`
	Name                   string                        `json:"name"`
	Description            string                        `json:"description"`
	Schema                 JSON                          `json:"schema"`
	Implementation         string                        `json:"implementation"`
	Version                uint64                        `json:"version"`
	ReplaySafe             bool                          `json:"replaySafe"`
	HostValidation         bool                          `json:"hostValidation,omitempty"`
	ExecutionMode          string                        `json:"executionMode,omitempty"`
	ArgumentPreparation    bool                          `json:"argumentPreparation,omitempty"`
	OutputLimits           *ToolOutputLimits             `json:"outputLimits,omitempty"`
}
type registeredTool struct {
	composite              bool
	extension              string // process-local installer, never an intent field
	namespace              *ToolNamespace
	paidModel              bool
	describeCodemodeModels bool
	offer                  toolOffer
	execute                func(context.Context, any, *ToolAPI) (ToolResult, error)
	cancel                 func(context.Context, any, *ToolAPI) error
	validator              func(context.Context, any) (any, error)
	prepare                func(context.Context, any) (any, error)
}
type Registry struct {
	mu                   sync.RWMutex
	publication          atomic.Uint64
	tools                map[string]registeredTool
	toolOrder            []string
	tasks                map[string]*TaskDefinition
	taskRegistrations    map[string]uint64
	nextTaskRegistration uint64
	listeners            map[uint64]func()
	nextListener         uint64
	extensions           []installedExtension
}

// Source tools use string map keys, including empty strings. Retain the JSON
// string ownership budget without applying document/section identifier rules.
func validToolName(s string) bool {
	return utf8.ValidString(s) && len(s) <= DefaultLimits().MaxStringBytes
}

func NewRegistry() *Registry {
	return &Registry{tools: map[string]registeredTool{}, tasks: map[string]*TaskDefinition{"pi.compaction": CompactionTask(), "pi.tool": ToolTask(), "pi.generation": GenerationTask()}}
}
func (r *Registry) Register(reg ToolRegistration) error {
	if (reg.Definition.Name == classifierToolName || reg.Definition.Name == imagesToolName) && !reg.paidModel {
		return reject("reserved paid model tool")
	}
	for _, caller := range reg.Callers {
		if caller != "model" && caller != "tools" {
			return reject("invalid tool caller")
		}
	}
	if r == nil {
		return reject("nil registry")
	}
	l := DefaultLimits()
	namespace, err := checkedToolNamespace(reg.Namespace, l)
	if err != nil {
		return err
	}
	if reg.ExecutionMode != "" && reg.ExecutionMode != "parallel" && reg.ExecutionMode != "sequential" {
		return reject("invalid tool execution mode")
	}
	if !validToolName(reg.Definition.Name) || !validToolName(reg.Implementation) || reg.Version < 1 || reg.Version > MaxID || reg.Execute == nil {
		return reject("invalid tool registration")
	}
	var schema JSON
	if e := decodeStrict(reg.Definition.Parameters, l, l.MaxDocumentBytes, &schema); e != nil {
		return e
	}
	schema, e := copyObject(schema, l)
	if e != nil {
		return e
	}
	var output *ToolOutputLimits
	if reg.OutputLimits != nil {
		copy := *reg.OutputLimits
		if err := validateOutputLimits(copy); err != nil {
			return err
		}
		output = &copy
	}
	offer := toolOffer{Name: reg.Definition.Name, Description: reg.Definition.Description, Schema: schema, Implementation: reg.Implementation, Version: reg.Version, ReplaySafe: reg.ReplaySafe, ExecutionMode: reg.ExecutionMode, ArgumentPreparation: reg.PrepareArguments != nil, OutputLimits: output, Deferred: reg.Deferred}
	offer.ConstrainedSampling, e = copyToolConstraints(reg.Definition.ConstrainedSampling, l)
	if e != nil {
		return e
	}
	if reg.Callers != nil {
		callers := append([]string{}, reg.Callers...)
		offer.Callers = &callers
	}
	if reg.StructuredOutputSchema != nil {
		outputSchema, err := copyObject(reg.StructuredOutputSchema, l)
		if err != nil {
			return err
		}
		if err = validateSchema(outputSchema, 0); err != nil {
			return err
		}
		offer.StructuredOutputSchema = outputSchema
	}
	if _, e = dtoObject(offer, l); e != nil {
		return e
	}
	r.mu.Lock()
	if r.tools == nil {
		r.tools = map[string]registeredTool{}
	}
	if _, exists := r.tools[offer.Name]; !exists && len(r.tools) >= MaxTools {
		r.mu.Unlock()
		return reject("tool registry limit")
	}
	if _, exists := r.tools[offer.Name]; !exists {
		r.toolOrder = append(r.toolOrder, offer.Name)
	}
	r.tools[offer.Name] = registeredTool{namespace: namespace, paidModel: reg.paidModel, describeCodemodeModels: reg.describeCodemodeModels, offer: offer, execute: reg.Execute, cancel: reg.Cancel, validator: reg.Validator, prepare: reg.PrepareArguments}
	wake := r.taskListenersLocked()
	r.mu.Unlock()
	for _, notify := range wake {
		notify()
	}
	return nil
}
func (r *Registry) Remove(name string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	_, existed := r.tools[name]
	delete(r.tools, name)
	if existed {
		for index, item := range r.toolOrder {
			if item == name {
				r.toolOrder = append(r.toolOrder[:index], r.toolOrder[index+1:]...)
				break
			}
		}
	}
	wake := r.taskListenersLocked()
	r.mu.Unlock()
	if existed {
		for _, notify := range wake {
			notify()
		}
	}
}
func (r *Registry) current(name string) (registeredTool, bool) {
	if r == nil {
		return registeredTool{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.effectiveToolsLocked()[name]
	return v, ok
}
func protocolTools(offers []toolOffer, l Limits) ([]goai.Tool, error) {
	tools := make([]goai.Tool, 0, len(offers))
	for _, v := range offers {
		p, e := encodeBounded(v.Schema, l, l.MaxDocumentBytes)
		if e != nil {
			return nil, e
		}
		constraints, e := copyToolConstraints(v.ConstrainedSampling, l)
		if e != nil {
			return nil, e
		}
		tools = append(tools, goai.Tool{Name: v.Name, Description: v.Description, Parameters: json.RawMessage(p), ConstrainedSampling: constraints})
	}
	return tools, nil
}

func validateSchema(s JSON, depth int) error {
	if depth > 16 {
		return reject("schema depth limit")
	}
	if s != nil && len(s) == 0 {
		return nil
	} // source unknown() schema
	if raw, exists := s["anyOf"]; exists {
		// A union is a standalone schema in the native structured-output
		// subset. Do not ignore sibling constraints when checking it.
		choices, ok := raw.([]any)
		if !ok || len(choices) == 0 || len(s) != 1 {
			return reject("invalid structured output union")
		}
		for _, choice := range choices {
			branch, ok := choice.(map[string]any)
			if !ok {
				return reject("invalid structured output union branch")
			}
			if err := validateSchema(branch, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	typ, ok := s["type"].(string)
	if !ok {
		return reject("schema type required")
	}
	allowed := map[string]bool{"type": true, "description": true, "enum": true}
	switch typ {
	case "object":
		allowed["properties"] = true
		allowed["required"] = true
		allowed["additionalProperties"] = true
	case "array":
		allowed["items"] = true
		allowed["minItems"] = true
		allowed["maxItems"] = true
	case "string":
		allowed["minLength"] = true
		allowed["maxLength"] = true
		allowed["pattern"] = true
	case "number", "integer":
		allowed["minimum"] = true
		allowed["maximum"] = true
	case "boolean", "null":
	default:
		return reject("unsupported schema type")
	}
	unsupported := false
	for key := range s {
		if !allowed[key] {
			unsupported = true
		}
	}
	if v, ok := s["description"]; ok {
		if _, ok = v.(string); !ok {
			return reject("schema description")
		}
	}
	if v, ok := s["enum"]; ok {
		values, ok := v.([]any)
		if !ok || len(values) == 0 {
			return reject("schema enum")
		}
		for _, v := range values {
			if !schemaType(v, typ) {
				return reject("schema enum type")
			}
		}
	}
	number := func(key string, integer bool) error {
		if v, ok := s[key]; ok {
			n, ok := asNumber(v)
			rat, exact := exactNumber(v)
			if !ok || !exact || math.IsNaN(n) || math.IsInf(n, 0) || (integer && (!rat.IsInt() || n < 0 || n > 65536)) {
				return reject("schema numeric constraint")
			}
		}
		return nil
	}
	switch typ {
	case "object":
		props := map[string]any{}
		if v, ok := s["properties"]; ok {
			var valid bool
			props, valid = v.(map[string]any)
			if !valid {
				return reject("schema properties")
			}
		}
		for _, v := range props {
			obj, ok := v.(map[string]any)
			if !ok {
				return reject("schema property")
			}
			if e := validateSchema(JSON(obj), depth+1); e != nil {
				return e
			}
		}
		if v, ok := s["required"]; ok {
			required, ok := v.([]any)
			if !ok {
				return reject("schema required")
			}
			seen := map[string]bool{}
			for _, v := range required {
				name, ok := v.(string)
				if !ok || seen[name] {
					return reject("schema required key")
				}
				if _, ok = props[name]; !ok {
					return reject("schema required unknown property")
				}
				seen[name] = true
			}
		}
		if v, ok := s["additionalProperties"]; ok {
			if _, ok = v.(bool); !ok {
				return reject("schema additionalProperties")
			}
		}
	case "array":
		v, ok := s["items"].(map[string]any)
		if !ok {
			return reject("schema items required")
		}
		if e := validateSchema(JSON(v), depth+1); e != nil {
			return e
		}
		if e := number("minItems", true); e != nil {
			return e
		}
		if e := number("maxItems", true); e != nil {
			return e
		}
	case "string":
		if e := number("minLength", true); e != nil {
			return e
		}
		if e := number("maxLength", true); e != nil {
			return e
		}
		if v, ok := s["pattern"]; ok {
			p, ok := v.(string)
			if !ok || len(p) > 4096 {
				return reject("schema pattern")
			}
			if _, e := regexp.Compile(p); e != nil {
				return reject("schema pattern")
			}
		}
	case "number", "integer":
		if e := number("minimum", false); e != nil {
			return e
		}
		if e := number("maximum", false); e != nil {
			return e
		}
	}
	for _, pair := range [][2]string{{"minimum", "maximum"}, {"minLength", "maxLength"}, {"minItems", "maxItems"}} {
		ar, aok := exactNumber(s[pair[0]])
		br, bok := exactNumber(s[pair[1]])
		if aok && bok && ar.Cmp(br) > 0 {
			return reject("incoherent schema bounds")
		}
	}
	if unsupported {
		return ErrUnsupported
	}
	return nil
}
func asNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		x, e := n.Float64()
		return x, e == nil && math.Abs(x) <= float64(MaxID)
	case float64:
		return n, math.Abs(n) <= float64(MaxID)
	case int:
		return float64(n), n >= -int(MaxID) && n <= int(MaxID)
	}
	return 0, false
}
func schemaType(v any, typ string) bool {
	switch typ {
	case "object":
		switch v.(type) {
		case JSON, map[string]any:
			return true
		}
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		switch v.(type) {
		case string, goai.UTF16String:
			return true
		}
		return false
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	case "number", "integer":
		n, ok := asNumber(v)
		rat, exact := exactNumber(v)
		return ok && !math.IsNaN(n) && !math.IsInf(n, 0) && exact && (typ != "integer" || rat.IsInt())
	}
	return false
}
func checkSchema(s JSON, v any, depth int) error {
	if depth > 16 {
		return reject("tool arguments schema type")
	}
	if s != nil && len(s) == 0 {
		return nil
	}
	if raw, exists := s["anyOf"]; exists {
		choices, ok := raw.([]any)
		if !ok || len(choices) == 0 || len(s) != 1 {
			return reject("invalid structured output union")
		}
		for _, choice := range choices {
			if branch, ok := choice.(map[string]any); ok && checkSchema(branch, v, depth+1) == nil {
				return nil
			}
		}
		return reject("structured output does not match any union branch")
	}
	if !schemaType(v, s["type"].(string)) {
		return reject("tool arguments schema type")
	}
	if enum, ok := s["enum"].([]any); ok {
		found := false
		for _, candidate := range enum {
			if equalJSONValue(candidate, v) {
				found = true
				break
			}
		}
		if !found {
			return reject("tool arguments enum")
		}
	}
	bound := func(key string, n float64, lower bool) error {
		if limit, ok := asNumber(s[key]); ok && ((lower && n < limit) || (!lower && n > limit)) {
			return reject("tool arguments bounds")
		}
		return nil
	}
	switch s["type"] {
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			obj = map[string]any(v.(JSON))
		}
		props, _ := s["properties"].(map[string]any)
		if required, ok := s["required"].([]any); ok {
			for _, name := range required {
				if _, ok = obj[name.(string)]; !ok {
					return reject("tool arguments required")
				}
			}
		}
		for key, value := range obj {
			schema, known := props[key]
			if !known {
				if allow, ok := s["additionalProperties"].(bool); ok && !allow {
					return reject("tool arguments extra property")
				}
				continue
			}
			if e := checkSchema(JSON(schema.(map[string]any)), value, depth+1); e != nil {
				return e
			}
		}
	case "array":
		items := v.([]any)
		if e := bound("minItems", float64(len(items)), true); e != nil {
			return e
		}
		if e := bound("maxItems", float64(len(items)), false); e != nil {
			return e
		}
		for _, value := range items {
			if e := checkSchema(JSON(s["items"].(map[string]any)), value, depth+1); e != nil {
				return e
			}
		}
	case "string":
		n := float64(schemaStringLength(v))
		if e := bound("minLength", n, true); e != nil {
			return e
		}
		if e := bound("maxLength", n, false); e != nil {
			return e
		}
		if pattern, ok := s["pattern"].(string); ok {
			matched := schemaStringMatches(pattern, v)
			if !matched {
				return reject("tool arguments pattern")
			}
		}
	case "number", "integer":
		n, ok := exactNumber(v)
		if !ok {
			return reject("tool arguments number")
		}
		for _, constraint := range []string{"minimum", "maximum"} {
			if raw, exists := s[constraint]; exists {
				limit, ok := exactNumber(raw)
				if !ok {
					return reject("schema number")
				}
				cmp := n.Cmp(limit)
				if constraint == "minimum" && cmp < 0 || constraint == "maximum" && cmp > 0 {
					return reject("tool arguments bounds")
				}
			}
		}
	}
	return nil
}

// ToolResult application updates and usage are adopted with the tool outcome.
// Commit callbacks do not escape invocation scope. Error text is a fixed code.
type ToolResult struct {
	nestedStructured *bool // a canonical nested receipt distinguishes structured data from collapsed text/images
	// Park suspends execution instead of producing a terminal result.
	Park                *ToolPark
	StructuredOutput    any
	HasStructuredOutput bool // distinguishes explicit JSON null from absence
	Content             string
	// Blocks adds strict text/image content to the tool receipt. Content remains
	// the backwards-compatible text field; streamed prefixes precede Blocks.
	imageChunks  []receiptImageChunks
	Blocks       []goai.ContentBlock
	Details      JSON // Object-valued convenience form.
	DetailsValue any
	HasDetails   bool
	// Diagnostics are model/UI remarks, separate from application details.
	Diagnostics []ToolDiagnostic
	IsError     bool
	Control     *ToolControl
	Usage       *goai.Usage
	// DurationMs is the recorded elapsed time returned by a canonical nested call.
	// Nil means its result has no duration; a measured zero is still present.
	DurationMs              *int64
	Commit                  func(*Tx) error
	usesRetainedOutput      bool
	usesReportedDiagnostics bool
	structuredFromContent   bool
	harnessResult           bool // final hook result, independent of the failed task ending
	outcomeFallback         bool // set only after rejection of the application outcome
	thrownError             string
}

// WithStructuredContent asks the runtime to project the declared structured
// value from the detached text or image content. An explicit structured value
// takes precedence. Failed results are not projected.
func (r ToolResult) WithStructuredContent() ToolResult {
	r.structuredFromContent = true
	return r
}

type toolCheckpoint struct {
	StreamingArguments bool      `json:"streamingArguments,omitempty"`
	UTF16Arguments     []string  `json:"utf16Arguments,omitempty"`
	DurationMs         *int64    `json:"durationMs,omitempty"`
	Offer              toolOffer `json:"offer"`
	CallID             string    `json:"callId"`
	// Assistant is the source ToolTask model input's tool-calling entry.
	Assistant      ID     `json:"assistant,omitempty"`
	Arguments      JSON   `json:"arguments"`
	ArgumentsError string `json:"argumentsError,omitempty"`
	Started        bool   `json:"started"`
	Abort          bool   `json:"abort,omitempty"`
	ErrorCode      string `json:"errorCode,omitempty"`
	CutoffMessage  string `json:"cutoffMessage,omitempty"`
	ReportedError  bool   `json:"reportedError,omitempty"`
	// Present for final results that have passed afterTool. Older receipts
	// derive their error flag from ErrorCode/ReportedError.
	FinalIsError     *bool            `json:"finalIsError,omitempty"`
	Output           string           `json:"output"`
	Details          any              `json:"details,omitempty"`
	HasDetails       bool             `json:"hasDetails,omitempty"`
	DroppedBytes     uint64           `json:"droppedBytes,omitempty"`
	DroppedLines     uint64           `json:"droppedLines,omitempty"`
	OutputRaw        string           `json:"outputRaw,omitempty"`
	OutputFull       bool             `json:"outputFull,omitempty"`
	OutputBytes      uint64           `json:"outputBytes,omitempty"`
	OutputNewlines   uint64           `json:"outputNewlines,omitempty"`
	OutputTerminated bool             `json:"outputTerminated,omitempty"`
	Diagnostics      []ToolDiagnostic `json:"diagnostics,omitempty"`
	Control          *ToolControl     `json:"control,omitempty"`
	Result           *MessageReceipt  `json:"result,omitempty"`
}

// ToolAPI publishes only bounded committed prefixes while the invocation lives.
// Output is fenced after return/abort; application mutation belongs to Commit.
type ToolAPI struct {
	// Wake and Checkpoint are supplied when executing a previously parked call.
	Wake                *WakeReason
	Checkpoint          any
	cancelling          bool
	baseParks           map[*ToolPark]struct{}
	canonicalInput      canonicalToolInput
	nested              bool
	mu                  sync.Mutex
	h                   *Harness
	task                Task
	checkpoint          toolCheckpoint
	active              bool
	ctx                 context.Context
	runtime             *TaskRuntime
	environment         ExecutionEnvironment
	environmentErr      error
	environmentResolved bool
	outputDecoder       outputDecoder
	progress            *toolProgress
	pendingProgress     []progressWaiter
}

func (a *ToolAPI) OutputBytes(chunk []byte) error {
	return a.updateProgress(func(cp *toolCheckpoint, l Limits) error {
		decoder := a.outputDecoder
		text := decoder.decode(chunk, false)
		if err := appendToolProgress(cp, text); err != nil {
			return err
		}
		a.outputDecoder = decoder
		return nil
	})
}
func (a *ToolAPI) Output(text string) error {
	return a.updateProgress(func(cp *toolCheckpoint, l Limits) error {
		decoder := a.outputDecoder
		text = decoder.end() + text
		if err := appendToolProgress(cp, text); err != nil {
			return err
		}
		a.outputDecoder = decoder
		return nil
	})
}

// OutputWindow advertises the retained tail to remote/environment adapters.
// Nil means every decoded chunk must be delivered. Returned policy is detached.
func (a *ToolAPI) OutputWindow() *ShellOutputWindow {
	limits := resolvedToolOutputLimits(a.checkpoint.Offer.OutputLimits)
	if limits.Retain != "tail" {
		return nil
	}
	interval := int64(100)
	if progress := a.h.resolvedSettings(RequestSettings{}).Progress; progress.OutputIntervalMs != nil {
		interval = *progress.OutputIntervalMs
	}
	return &ShellOutputWindow{MaxBytes: limits.MaxBytes, MaxLines: limits.MaxLines, MinIntervalMs: interval, BytesPerSecond: 100 * 1024}
}

// OutputSkipped is the tail-only native counterpart of output(chunk, skipped).
// Omitted decoded data contributes raw counters but never retained text.
func (a *ToolAPI) OutputSkipped(text string, skipped *ShellOutputSkip) error {
	return a.updateProgress(func(cp *toolCheckpoint, l Limits) error {
		limits := resolvedToolOutputLimits(cp.Offer.OutputLimits)
		if skipped != nil {
			decoder := a.outputDecoder
			if flushed := decoder.end(); flushed != "" {
				if err := retainToolOutput(cp, flushed, limits, false); err != nil {
					return err
				}
			}
			a.outputDecoder = decoder
			if limits.Retain != "tail" || skipped.Bytes < 0 || skipped.Newlines < 0 || skipped.Newlines > skipped.Bytes {
				return reject("invalid skipped tool output")
			}
			bytes, lines := uint64(skipped.Bytes), uint64(skipped.Newlines)
			if ^uint64(0)-cp.OutputBytes < bytes || ^uint64(0)-cp.OutputNewlines < lines {
				return reject("tool output count overflow")
			}
			cp.OutputBytes += bytes
			cp.OutputNewlines += lines
			if bytes > 0 {
				cp.OutputRaw = ""
			}
			if bytes > 0 {
				cp.OutputTerminated = skipped.EndsWithNewline
			}
		}
		return retainToolOutput(cp, text, limits, false)
	})
}

func appendToolProgress(cp *toolCheckpoint, text string) error {
	return retainToolOutput(cp, text, resolvedToolOutputLimits(cp.Offer.OutputLimits), false)
}

// SetOutput replaces a retained output window; it is bounded and fenced like
// Output, and does not change the final ToolResult contract.
func (a *ToolAPI) SetOutput(text string) error {
	return a.updateProgress(func(cp *toolCheckpoint, l Limits) error {
		return retainToolOutput(cp, text, resolvedToolOutputLimits(cp.Offer.OutputLimits), true)
	})
}

// Details commits detached UI metadata. Nil explicitly clears earlier details.
func (a *ToolAPI) Details(value any) error {
	return a.updateProgressWait(func(cp *toolCheckpoint, l Limits) error {
		owned, err := ownJSONValue(value, l)
		if err != nil {
			return err
		}
		cp.Details, cp.HasDetails = owned, true
		return nil
	})
}

// Diagnostic records a detached model/UI remark in committed progress.
func (a *ToolAPI) Diagnostic(diagnostic ToolDiagnostic) error {
	return a.updateProgress(func(cp *toolCheckpoint, l Limits) error {
		if err := validateToolDiagnostics([]ToolDiagnostic{diagnostic}, l); err != nil {
			return err
		}
		if len(cp.Diagnostics) >= l.MaxMembers {
			return reject("tool diagnostic limit")
		}
		cp.Diagnostics = append(append([]ToolDiagnostic{}, cp.Diagnostics...), diagnostic)
		return nil
	})
}
func (a *ToolAPI) updateProgress(change func(*toolCheckpoint, Limits) error) error {
	return a.updateProgressMode(change, false)
}
func (a *ToolAPI) updateProgressWait(change func(*toolCheckpoint, Limits) error) error {
	return a.updateProgressMode(change, true)
}
func (a *ToolAPI) updateProgressMode(change func(*toolCheckpoint, Limits) error, wait bool) error {
	if a.progress != nil {
		a.mu.Lock()
		if !a.active {
			a.mu.Unlock()
			return ErrSealed
		}
		if a.h.closing.Load() {
			a.mu.Unlock()
			return ErrClosed
		}
		if err := a.ctx.Err(); err != nil {
			a.mu.Unlock()
			return err
		}
		// Progress changes replace scalar/owned fields; keep the immutable offer
		// and result shared rather than serialising the entire call on each chunk.
		candidate := a.checkpoint
		decoder := a.outputDecoder
		err := change(&candidate, a.h.session.limits)
		if err == nil {
			_, err = dtoObject(candidate, a.h.session.limits)
		}
		if err != nil {
			a.outputDecoder = decoder
			a.mu.Unlock()
			return err
		}
		a.checkpoint = candidate
		waiter := a.progress.mark(wait)
		a.mu.Unlock()
		if waiter != nil {
			select {
			case err := <-waiter:
				return err
			case <-a.ctx.Done():
				return a.ctx.Err()
			}
		}
		return nil
	}
	return a.updateProgressSync(change)
}
func (a *ToolAPI) updateProgressSync(change func(*toolCheckpoint, Limits) error) error {
	if a.nested {
		return a.updateNestedProgress(change)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.active {
		return ErrSealed
	}
	if e := a.ctx.Err(); e != nil {
		return e
	}
	decoderBefore := a.outputDecoder
	var task Task
	var candidate toolCheckpoint
	_, e := a.h.session.invocationCommit(context.Background(), a.task.ID, func(tx *Tx) error {
		if err := a.runtime.check(); err != nil {
			return err
		}
		if a.h.closing.Load() {
			return ErrClosed
		}
		current, ok := tx.state.Tasks[a.task.ID]
		if !ok || current.Status != "running" || taskHasDecidedOutcome(current) {
			return ErrSealed
		}
		if taskAborted(current) {
			return reject("tool aborted")
		}
		var err error
		task, err = copyTask(current, tx.limits)
		if err != nil {
			return err
		}
		if err := fromObject(task.Checkpoint, &candidate, tx.limits); err != nil {
			return err
		}
		if err := change(&candidate, tx.limits); err != nil {
			return err
		}
		task.Checkpoint, err = dtoObject(candidate, tx.limits)
		if err != nil {
			return err
		}
		return tx.stage(Write{Op: "put-task", Task: &task})
	})
	if e == nil {
		a.checkpoint = candidate
		a.task = task
	} else {
		a.outputDecoder = decoderBefore
	}
	return e
}
func (a *ToolAPI) seal() error {
	if a.progress != nil {
		a.mu.Lock()
		decoder := a.outputDecoder
		err := appendToolProgress(&a.checkpoint, decoder.end())
		if err == nil {
			a.outputDecoder = decoder
		}
		a.active = false
		a.mu.Unlock()
		pending := a.progress.stop()
		a.pendingProgress = pending
		return err
	}
	a.mu.Lock()
	pending := a.outputDecoder.pending != ""
	if !pending {
		a.active = false
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()
	err := a.updateProgress(func(cp *toolCheckpoint, l Limits) error {
		decoder := a.outputDecoder
		if err := appendToolProgress(cp, decoder.end()); err != nil {
			return err
		}
		a.outputDecoder = decoder
		return nil
	})
	a.mu.Lock()
	a.active = false
	a.mu.Unlock()
	return err
}
func (a *ToolAPI) TaskID() ID { a.mu.Lock(); defer a.mu.Unlock(); return a.task.ID }

// Commit returns its callback's host value through this invocation's runtime.
// ToolResult.Commit remains the separate atomic final-result callback; execution
// replacement stays private even inside these transactions.
func (a *ToolAPI) Commit(ctx context.Context, callback func(*Tx) (any, error), options ...CommitOptions) (any, error) {
	if callback == nil {
		return nil, reject("nil tool commit callback")
	}
	var value any
	err := a.runtime.Commit(ctx, func(tx *Tx, _ TaskRecord) (*TaskState, error) {
		var callbackErr error
		value, callbackErr = callback(tx)
		return nil, callbackErr
	}, options...)
	if err != nil {
		return nil, err
	}
	return value, nil
}
func (a *ToolAPI) CreateTask(ctx context.Context, def *TaskDefinition, input any, options TaskOptions) (ID, error) {
	if err := a.checkToolStarts(options.Key == ""); err != nil {
		return 0, err
	}
	a.mu.Lock()
	callID, replaySafe := a.checkpoint.CallID, a.checkpoint.Offer.ReplaySafe
	a.mu.Unlock()
	if a.canonicalInput.Kind != "" && options.Ownership.Kind == "task" && !replaySafe && !options.AbandonOnRestartSet {
		options.AbandonOnRestart = true
	}
	if options.Key != "" && (!validNestedKey(options.Key) || len(options.Key) > a.h.session.limits.MaxRequestIDBytes) {
		return 0, reject("invalid nested call key/name")
	}
	var id ID
	_, err := a.Commit(ctx, func(tx *Tx) (any, error) {
		var err error
		if options.Key == "" {
			id, err = tx.CreateTask(def, input, options)
		} else {
			id, err = createKeyedToolTask(tx, a.task.ID, callID, def, input, options)
		}
		return nil, err
	})
	return id, err
}
func (a *ToolAPI) WaitForTask(ctx context.Context, id ID) (TaskRecord, error) {
	return a.runtime.WaitForTask(ctx, id)
}
func (a *ToolAPI) Task(ctx context.Context, id ID) (TaskRecord, bool, error) {
	return a.runtime.Task(ctx, id)
}
func (a *ToolAPI) Memo(ctx context.Context, name string) (any, bool, error) {
	return a.runtime.Memo(ctx, name)
}
func (a *ToolAPI) MemoCandidate(ctx context.Context, name string, value any) (any, error) {
	return a.runtime.MemoCandidate(ctx, name, value)
}
func (a *ToolAPI) Conversation(ctx context.Context, id ID) (*InvocationConversation, error) {
	return a.runtime.Conversation(ctx, id)
}
func (a *ToolAPI) WatchDefinition(ctx context.Context, def *DocumentDefinition, owner ID, key *string) (*DocumentWatch, error) {
	return a.runtime.WatchDefinition(ctx, def, owner, key)
}
func (a *ToolAPI) SnapshotDefinition(ctx context.Context, def *DocumentDefinition, owner ID, key *string) (ReadonlyValue, bool, error) {
	return a.runtime.SnapshotDefinition(ctx, def, owner, key)
}
func (a *ToolAPI) SnapshotDefinitionAsOf(ctx context.Context, def *DocumentDefinition, owner ID, key *string, at ID) (ReadonlyValue, bool, error) {
	return a.runtime.SnapshotDefinitionAsOf(ctx, def, owner, key, at)
}

func sameImplementation(a, b toolOffer) bool {
	return reflect.DeepEqual(a.StructuredOutputSchema, b.StructuredOutputSchema) && a.Deferred == b.Deferred && reflect.DeepEqual(a.Callers, b.Callers) && a.Name == b.Name && a.Implementation == b.Implementation && a.Version == b.Version && reflect.DeepEqual(a.Schema, b.Schema) && a.HostValidation == b.HostValidation && a.ExecutionMode == b.ExecutionMode && a.ArgumentPreparation == b.ArgumentPreparation && reflect.DeepEqual(a.OutputLimits, b.OutputLimits)
}

// Recover only application validation code; argument detachment, schema checks
// and durable admissions execute outside this host callback fence.
func callToolValidator(validate func(context.Context, any) (any, error), ctx context.Context, args any) (owned any, err error) {
	defer func() {
		if recover() != nil {
			owned = nil
			err = reject("tool validator callback panic")
		}
	}()
	return validate(ctx, args)
}

func validateArguments(ctx context.Context, reg registeredTool, args JSON, l Limits) (JSON, error) {
	return validateObjectScopedArguments(ctx, reg, args, l, false)
}

// Retired object-only execution DTOs cannot carry a source value union. Public
// canonical Tool3 execution calls validateScopedArguments directly.
func validateObjectScopedArguments(ctx context.Context, reg registeredTool, args any, l Limits, native bool) (JSON, error) {
	value, err := validateScopedArguments(ctx, reg, args, l, native)
	if err != nil {
		return nil, err
	}
	object, ok := value.(JSON)
	if !ok {
		return nil, reject("object arguments required by object DTO")
	}
	return object, nil
}
func validateScopedArguments(ctx context.Context, reg registeredTool, args any, l Limits, native bool) (any, error) {
	owned, e := copyScopedToolValue(args, native, l)
	if e != nil {
		return nil, e
	}
	if reg.prepare != nil {
		owned, e = callToolValidator(reg.prepare, ctx, owned)
		if e != nil {
			// Source prepare() returns the thrown error's original text.
			return nil, e
		}
		owned, e = copyScopedToolValue(owned, native, l)
		if e != nil {
			return nil, e
		}
	}
	if reg.validator != nil {
		owned, e = callToolValidator(reg.validator, ctx, owned)
		if e != nil {
			return nil, reject("tool validation failed")
		}
		owned, e = copyScopedToolValue(owned, native, l)
		if e != nil {
			return nil, e
		}
	}
	parameters, e := encodeBounded(reg.offer.Schema, l, l.MaxDocumentBytes)
	if e != nil {
		return nil, e
	}
	call := goai.ToolCall{Name: reg.offer.Name, Arguments: toolCallArgumentValue(owned)}
	if native {
		call.SetStreamingArguments(call.Arguments, "")
	}
	validated, e := goai.ValidateToolArguments(&goai.Tool{Name: reg.offer.Name, Parameters: parameters}, call)
	if e != nil {
		return nil, e
	}
	return copyScopedToolValue(validated, native, l)
}

func (h *Harness) acceptTools(parent Task, cp generationCheckpoint, message messageReceipt) error {
	calls := []goai.ContentBlock{}
	seen := map[string]bool{}
	for _, call := range message.Content {
		if call.Type != "toolCall" {
			continue
		}
		if seen[call.ID] {
			return h.finish(parent, cp, messageReceipt{Role: goai.RoleAssistant, Content: []goai.ContentBlock{}, Usage: message.Usage, StopReason: goai.StopReasonError, ErrorCode: "duplicate_tool_call"}, false)
		}
		seen[call.ID] = true
		calls = append(calls, call)
	}
	if len(calls) == 0 {
		error := errorReceipt("invalid_tool_round")
		error.Usage = message.Usage
		return h.finish(parent, cp, error, false)
	}
	prepared := make([]toolCheckpoint, 0, len(calls))
	cp.Sequential = cp.Agent.Settings.ToolExecution == "sequential"
	cp.ToolExecution = cp.Agent.Settings.ToolExecution
	if cp.ToolExecution == "" {
		cp.ToolExecution = "parallel"
	}
	for _, call := range calls {
		var offer toolOffer
		found := false
		for _, candidate := range cp.Offered {
			if candidate.Name == call.Name {
				if candidate.ExecutionMode == "sequential" {
					cp.Sequential = true
				}
				offer = candidate
				found = true
				break
			}
		}
		tc := toolCheckpoint{Offer: offer, CallID: call.ID, Arguments: JSON(call.Arguments), ArgumentsError: call.ArgumentsError, StreamingArguments: call.HasStreamingArguments()}
		// ContentBlock omits empty arguments on JSON round-trip; the validated
		// empty object remains an object, never an absent argument authority.
		if tc.Arguments == nil {
			tc.Arguments = JSON{}
		}
		if !found {
			tc.Offer.Name = call.Name
			tc.ErrorCode = "tool_not_offered"
		}
		// Argument preparation and validation are call-phase host work, not
		// assistant admission work. Sequential pending calls remain untouched.
		prepared = append(prepared, tc)
	}
	// Preserve the model's original bounded call arguments in the transcript.
	// Final validated/repaired execution arguments belong only to child intent;
	// they are independently detached by validateArguments and never overwrite
	// model provenance or change the call seen by the successor request.
	value, e := dtoObject(message, h.session.limits)
	if e != nil {
		return e
	}
	cp.Phase = "tools"
	cp.Round++
	cp.Children = nil
	parent.Status = "completing"
	_, e = h.session.invocationCommit(context.Background(), parent.ID, func(tx *Tx) error {
		current := tx.state.Tasks[parent.ID]
		var latest generationCheckpoint
		if e := fromObject(current.Checkpoint, &latest, h.session.limits); e != nil {
			return e
		}
		if latest.Abort {
			return reject("generation abort admitted")
		}
		entryID, e := tx.mintID()
		if e != nil {
			return e
		}
		if e = tx.appendMessage(entryID, parent.Conversation, parent.ID, value); e != nil {
			return e
		}
		cp.AssistantEntry = entryID
		cp.PendingTools = nil
		cp.UnstartedCalls = nil
		for _, tool := range prepared {
			if tool.ErrorCode == "tool_not_offered" {
				receipt := MessageReceipt{Role: goai.RoleToolResult, ToolCallID: tool.CallID, ToolName: tool.Offer.Name, Content: []goai.ContentBlock{{Type: "text", Text: "Tool " + tool.Offer.Name + " was not offered"}}, IsError: true, ErrorCode: "tool_unavailable", Diagnostics: []ToolDiagnostic{{Severity: "error", Code: "tool_unavailable", Message: "Tool " + tool.Offer.Name + " was not offered"}}, Details: JSON{}}
				id, err := tx.mintID()
				if err != nil {
					return err
				}
				value, err := dtoObject(receipt, tx.limits)
				if err != nil {
					return err
				}
				if err := tx.appendMessage(id, parent.Conversation, parent.ID, value); err != nil {
					return err
				}
				cp.UnstartedCalls = append(cp.UnstartedCalls, tool.CallID)
				continue
			}
			tool.Assistant = entryID
			if cp.Sequential && len(cp.Children) > 0 {
				cp.PendingTools = append(cp.PendingTools, tool)
				continue
			}
			id, e := tx.mintID()
			if e != nil {
				return e
			}
			checkpoint, e := dtoObject(tool, h.session.limits)
			if e != nil {
				return e
			}
			child := Task{ID: id, Conversation: parent.Conversation, Owner: parent.ID, Kind: "pi.tool", Status: "pending", Checkpoint: checkpoint}
			if e = tx.bindTaskTrace(&child, TaskOptions{}); e != nil {
				return e
			}
			if e = tx.putTaskRecord(child); e != nil {
				return e
			}
			cp.Children = append(cp.Children, id)
		}
		checkpoint, e := dtoObject(cp, h.session.limits)
		if e != nil {
			return e
		}
		owned, err := copyTask(current, tx.limits)
		if err != nil {
			return err
		}
		owned.Status = parent.Status
		parent = owned
		parent.Checkpoint = checkpoint
		if e = tx.stage(Write{Op: "put-task", Task: &parent}); e != nil {
			return e
		}
		usage, e := builtin(tx, parent.Conversation, "pi.usage")
		if e != nil {
			return e
		}
		return usage.Update(func(v JSON) error { return addModelUsage(v, message, h.session.limits) })
	})
	return e
}
func (h *Harness) runOwnedTools(runtime *TaskRuntime, parent *Task, cp *generationCheckpoint) error {
	if len(cp.PendingTools) > 0 {
		return h.startNextSequentialTool(runtime, *parent)
	}
	for _, id := range cp.Children {
		s, e := h.session.Snapshot(context.Background())
		if e != nil {
			return e
		}
		current := s.Tasks[parent.ID]
		var latest generationCheckpoint
		if e = fromObject(current.Checkpoint, &latest, h.session.limits); e != nil {
			return e
		}
		if latest.Abort {
			return h.drainAborted(current, latest)
		}
		child, ok := s.Tasks[id]
		if !ok || child.Owner != parent.ID {
			return reject("owned child missing")
		}
		if terminalStatus(child.Status) {
			continue
		}
		if h.life.Err() != nil {
			return context.Canceled
		}
		// Independent shared reservations own execution. This adapter only
		// continues once every ordered child and its real host return drained.
		return reject("owned tool still live")
	}
	if h.life.Err() != nil {
		return context.Canceled
	}
	s, e := h.session.Snapshot(context.Background())
	if e != nil {
		return e
	}
	current := s.Tasks[parent.ID]
	var latest generationCheckpoint
	if e = fromObject(current.Checkpoint, &latest, h.session.limits); e != nil {
		return e
	}
	if latest.Abort {
		return h.drainAborted(current, latest)
	}
	// The tool-round wait includes work already owned before this phase.
	// Hooks run only after that wait; new work created by them may hold the
	// resulting generation outcome without blocking successor creation.
	if len(h.scheduler.ownedLive(s, current.ID)) != 0 {
		return reject("tool drain incomplete")
	}
	hooks := runtime.phaseSelection().selectedHooks(h.selectionAgent(latest.Agent))
	// The reference passes committed assistant/result entry identities in
	// call order, including calls answered without a tool task. Faulted tools
	// with no receipt contribute no entry; synthetic context results are not
	// committed hook authority.
	var assistant MessageReceipt
	assistant, err := entryMessage(s.Entries[latest.AssistantEntry], h.session.limits)
	if err != nil {
		return err
	}
	producers := map[ID]bool{current.ID: true}
	for _, id := range latest.Children {
		producers[id] = true
	}
	byCall := map[string]ID{}
	for _, id := range ids(s.Entries) {
		entry := s.Entries[id]
		if id <= latest.AssistantEntry || entry.Conversation != current.Conversation || !isMessageEntry(entry) || !producers[entry.ByTask] {
			continue
		}
		receipt, err := entryMessage(entry, h.session.limits)
		if err != nil {
			return err
		}
		if receipt.Role == goai.RoleToolResult {
			byCall[receipt.ToolCallID] = id
		}
	}
	results, resultEntries := []MessageReceipt{}, []ID{}
	for _, call := range assistant.Content {
		if call.Type != "toolCall" {
			continue
		}
		if id, ok := byCall[call.ID]; ok {
			receipt, err := entryMessage(s.Entries[id], h.session.limits)
			if err != nil {
				return err
			}
			results, resultEntries = append(results, receipt), append(resultEntries, id)
		}
	}
	for _, hook := range hooks {
		if hook.AfterTools != nil {
			copy, err := detachReceipts(results, h.session.limits)
			if err != nil {
				return err
			}
			if err = callAfterTools(runtime.context, hook.AfterTools, copy, runtime); err != nil {
				if runtime.context.Err() != nil {
					return runtime.context.Err()
				}
				runtime.reportExtensionError(err, hook.extension)
			}
		}
		if hook.AfterToolEntries != nil {
			if err := callAfterToolEntries(runtime.context, hook.AfterToolEntries, latest.AssistantEntry, resultEntries, runtime); err != nil {
				if runtime.context.Err() != nil {
					return runtime.context.Err()
				}
				runtime.reportExtensionError(err, hook.extension)
			}
		}
	}
	var afterRun *RunSummary
	for _, hook := range hooks {
		if hook.AfterRun != nil {
			last := latest.AssistantEntry
			for _, id := range resultEntries {
				if id > last {
					last = id
				}
			}
			afterRun = &RunSummary{Reason: "terminate", Answer: latest.AssistantEntry, Last: last}
			break
		}
	}
	_, e = h.session.invocationCommit(context.Background(), parent.ID, func(tx *Tx) error {
		// This is a NEW continuation, never the received-result Close exception.
		// Recheck after actual line acquisition, then use the latest full record
		// and ordered round; off-line snapshots cannot authorise this transition.
		if h.closing.Load() || h.scheduler.sealed.Load() {
			return ErrClosed
		}
		if err := runtime.check(); err != nil {
			return err
		}
		if err := runtime.context.Err(); err != nil {
			return err
		}
		current, exists := tx.state.Tasks[parent.ID]
		if !exists || current.Status != "running" || taskHasDecidedOutcome(current) || h.scheduler.invocations[parent.ID] != runtime {
			return ErrSealed
		}
		if taskAborted(current) || taskBelowCancelled(tx.state, current) || taskSelectedFailFastCancellation(tx.state, current.ID) {
			h.scheduler.endOnLine(runtime)
			return ErrSealed
		}
		var latest generationCheckpoint
		if err := fromObject(current.Checkpoint, &latest, tx.limits); err != nil {
			return err
		}
		if latest.Phase != "tools" || latest.Abort {
			return reject("generation continuation phase changed")
		}
		children, err := h.scheduler.toolRoundChildren(tx.state, current, latest)
		if err != nil {
			return err
		}
		for _, child := range children {
			if !terminalStatus(child.Status) || h.scheduler.invocations[child.ID] != nil {
				return reject("ordered tool round still live")
			}
		}
		// The ordered tool tasks have drained. Work created by afterTools
		// belongs to this generation and may hold its decided outcome while a
		// conversation-owned successor proceeds, as in finishToolRound.
		terminal, err := h.applyToolControls(tx, current, &latest, children, afterRun)
		if err != nil {
			return err
		}
		if terminal {
			return nil
		}
		if h.hasQueuedReset(tx.state, current.Conversation) {
			return h.resetToolsRun(tx, current, latest)
		}
		if err := h.applySteeringBoundary(tx, current, &latest); err != nil {
			return err
		}
		state := tx.state
		if len(tx.writes) > 0 {
			state, err = tx.current()
			if err != nil {
				return err
			}
		}
		messages, err := contextReceipts(state, current.Conversation, tx.limits)
		if err != nil {
			return err
		}
		latest.Messages = messages
		successor, next, err := h.handoffToolGeneration(tx, current, latest)
		if err != nil {
			return err
		}
		*parent, *cp = successor, next
		return nil
	})
	return e
}
func (h *Harness) executeTool(task Task, runtime *TaskRuntime) (finalErr error) {
	var cp toolCheckpoint
	if e := fromObject(task.Checkpoint, &cp, h.session.limits); e != nil {
		return e
	}
	runtime.toolTelemetry(cp.Offer.Name, cp.CallID)
	var parentCheckpoint generationCheckpoint
	if err := h.session.readTasks(context.Background(), func(state Snapshot) error {
		if err := runtime.check(); err != nil {
			return err
		}
		var err error
		cp, err = toolPresentation(state, task, cp, h.session.limits)
		if err != nil {
			return err
		}
		parent, ok := state.Tasks[task.Owner]
		if !ok {
			return reject("tool parent missing")
		}
		if err := fromObject(parent.Checkpoint, &parentCheckpoint, h.session.limits); err != nil {
			return err
		}
		// Configuration is resolved at first phase use. Registrations below come
		// from the invocation's captured snapshot, not a later registry change.
		if doc, ok := agentDocument(state, task.Conversation); ok {
			parentCheckpoint.Agent = agentState{}
			return fromObject(doc.Value, &parentCheckpoint.Agent, h.session.limits)
		}
		return reject("tool agent missing")
	}); err != nil {
		return err
	}
	if task.Restarts > 0 && task.Restarts >= h.RestartLimit() && !cp.Abort {
		return h.endToolCutoff(task, cp, runtime, parentCheckpoint.Agent)
	}
	registry := runtime.registry.selection
	if registry == nil {
		registry = NewRegistry()
	}
	_, selectedPins, _, _, err := registry.selectedGeneration(h.selectionAgent(parentCheckpoint.Agent), h.session.limits, runtime.reportError)
	if err != nil {
		return err
	}
	reg, current := selectedPins[cp.Offer.Name]
	// Model-issued durable intents retain their original caller authority.
	if current && !toolCallerAllowed(cp.Offer, "model") {
		current = false
	}
	code := cp.ErrorCode
	if cp.Abort {
		code = "aborted"
	} else if code == "" {
		if cp.Started && (!current || !cp.Offer.ReplaySafe || !reg.offer.ReplaySafe) {
			code = "interrupted"
		} else if !current {
			code = "tool_unavailable"
		}
	}
	if code != "" {
		return h.finishTool(task, cp, ToolResult{}, code)
	}
	if !cp.Started {
		if cp.ArgumentsError != "" {
			return h.finishTool(task, cp, ToolResult{IsError: true, Diagnostics: []ToolDiagnostic{{Severity: "error", Code: "invalid_arguments", Message: fmt.Sprintf(`Invalid arguments for tool "%s": %s`, cp.Offer.Name, cp.ArgumentsError), argumentError: true}}}, "invalid_arguments")
		}
		cp.Arguments, err = validateObjectScopedArguments(runtime.context, reg, cp.Arguments, h.session.limits, cp.StreamingArguments)
		if err != nil {
			return h.finishTool(task, cp, ToolResult{}, "invalid_arguments")
		}
		cp.Offer = reg.offer
	}
	hooks := registry.selectedToolHooks(h.selectionAgent(parentCheckpoint.Agent))
	if !cp.Started {
		for _, hook := range hooks {
			if hook.BeforeTool == nil {
				continue
			}
			args, err := copyScopedToolArguments(cp.Arguments, cp.StreamingArguments, h.session.limits)
			if err != nil {
				return err
			}
			decision, err := callBeforeTool(runtime.context, hook.BeforeTool, cp.argumentCall(args), runtime)
			if err != nil {
				if runtime.context.Err() != nil {
					return runtime.context.Err()
				}
				code = "blocked"
				break
			}
			if decision == nil {
				continue
			}
			if decision.Block != "" {
				code = "blocked"
				break
			}
			if decision.Sleep != nil {
				// A pre-v4 call must not bypass a gate that requests a sleep.
				// Only the canonical call phase can persist and recheck the gate.
				code = "blocked"
				break
			}
			if decision.Arguments != nil {
				cp.Arguments, err = copyScopedToolArguments(decision.Arguments, cp.StreamingArguments, h.session.limits)
				if err != nil {
					code = "invalid_arguments"
					break
				}
			}
		}
		if code == "" {
			// Revalidate hook-rewritten arguments, without rerunning prepare.
			checked := reg
			checked.prepare = nil
			cp.Arguments, err = validateObjectScopedArguments(runtime.context, checked, cp.Arguments, h.session.limits, cp.StreamingArguments)
			if err != nil {
				code = "invalid_arguments"
			}
		}
		if code != "" {
			return h.finishTool(task, cp, ToolResult{}, code)
		}
	}
	// Final args are recorded before execution; beforeTool never reruns on recovery.
	replaying := cp.Started
	h.mu.Lock()
	admission, admissionErr := h.session.Snapshot(context.Background())
	if admissionErr != nil {
		h.mu.Unlock()
		return admissionErr
	}
	var admitted toolCheckpoint
	if admissionErr = fromObject(admission.Tasks[task.ID].Checkpoint, &admitted, h.session.limits); admissionErr != nil {
		h.mu.Unlock()
		return admissionErr
	}
	if admitted.Abort {
		h.mu.Unlock()
		return h.finishTool(task, admitted, ToolResult{}, "aborted")
	}
	if h.closing.Load() {
		h.mu.Unlock()
		return context.Canceled
	}
	ctx := runtime.context
	h.mu.Unlock()
	cp.Started = true
	task.Status = "running"
	value, e := dtoObject(cp, h.session.limits)
	if e != nil {
		return e
	}
	task.Checkpoint = value
	_, e = h.session.invocationCommit(context.Background(), task.ID, func(tx *Tx) error {
		current := tx.state.Tasks[task.ID]
		if err := runtime.check(); err != nil {
			return err
		}
		if current.Status != "running" || taskHasDecidedOutcome(current) {
			return ErrSealed
		}
		var latest toolCheckpoint
		if e := fromObject(current.Checkpoint, &latest, h.session.limits); e != nil {
			return e
		}
		if h.closing.Load() || taskAborted(current) || taskBelowCancelled(tx.state, current) || taskSelectedFailFastCancellation(tx.state, current.ID) {
			h.scheduler.endOnLine(runtime)
			return ErrSealed
		}
		owned, err := copyTask(current, tx.limits)
		if err != nil {
			return err
		}
		if replaying {
			if err := clearToolPresentation(tx, current, latest.CallID); err != nil {
				return err
			}
			latest.DurationMs = nil
			latest.Output = ""
			latest.Details = nil
			latest.HasDetails = false
			latest.DroppedBytes, latest.DroppedLines = 0, 0
			latest.OutputRaw = ""
			latest.OutputFull = false
			latest.OutputBytes, latest.OutputNewlines = 0, 0
			latest.OutputTerminated = false
			latest.Diagnostics = nil
		}
		latest.Started = true
		latest.Arguments = cp.Arguments
		owned.Checkpoint, err = dtoObject(latest, tx.limits)
		if err != nil {
			return err
		}
		owned.Status = "running"
		task, cp = owned, latest
		return tx.stage(Write{Op: "put-task", Task: &task})
	})
	if e != nil {
		return e
	}
	if ctx.Err() != nil {
		return nil
	}
	currentState, e := h.session.Snapshot(context.Background())
	if e != nil {
		return e
	}
	var dispatchState toolCheckpoint
	if e = fromObject(currentState.Tasks[task.ID].Checkpoint, &dispatchState, h.session.limits); e != nil {
		return e
	}
	if dispatchState.Abort {
		return h.finishTool(task, dispatchState, ToolResult{}, "aborted")
	}
	if err := h.session.readTasks(context.Background(), func(state Snapshot) error {
		current := state.Tasks[task.ID]
		if h.closing.Load() || taskAborted(current) || taskBelowCancelled(state, current) || taskSelectedFailFastCancellation(state, current.ID) {
			h.scheduler.endOnLine(runtime)
			return ErrSealed
		}
		return runtime.check()
	}); err != nil {
		return err
	}
	api := &ToolAPI{h: h, task: task, checkpoint: cp, active: true, ctx: ctx, runtime: runtime}
	interval := int64(100)
	if settings := h.resolvedSettings(RequestSettings{}).Progress; settings.OutputIntervalMs != nil {
		interval = *settings.OutputIntervalMs
	}
	api.progress = newRuntimeToolProgress(api.publishProgress, func(err error) {
		if ctx.Err() == nil {
			runtime.reportError(err)
		}
	}, runtime, progressInterval(interval))
	defer func() { settleProgress(api.pendingProgress, finalErr) }()
	var result ToolResult
	resultExtension := reg.extension
	var executionError error
	var durationMs *int64
	func() {
		defer func() {
			if value := recover(); value != nil {
				executionError = fmt.Errorf("%v", value)
			}
		}()
		api.environment, api.environmentErr = resolveInvocationEnvironment(ctx, h, runtime, task.Conversation, true)
		api.environmentResolved = true
		if api.environmentErr != nil {
			executionError = api.environmentErr
			return
		}
		args, err := copyScopedToolArguments(cp.Arguments, cp.StreamingArguments, h.session.limits)
		if err != nil {
			executionError = err
			return
		}
		// Measure only this execute attempt, excluding env/args/hooks/settlement.
		started := time.Now()
		defer func() {
			elapsed := int64(math.Round(float64(time.Since(started)) / float64(time.Millisecond)))
			durationMs = &elapsed
		}()
		result, executionError = reg.execute(ctx, args, api)
	}()
	if err := api.seal(); err != nil && executionError == nil {
		executionError = err
	}
	cp = api.checkpoint
	cp.DurationMs = durationMs
	if executionError != nil && ctx.Err() == nil && h.life.Err() == nil {
		result = ToolResult{Content: cp.Output, usesRetainedOutput: true, IsError: true, Usage: result.Usage, Diagnostics: []ToolDiagnostic{{Severity: "error", Code: "tool_error", Message: executionError.Error()}}}
	}
	// Resolve omitted content before afterTool, including thrown error results.
	if ctx.Err() == nil && h.life.Err() == nil {
		if result.Content == "" && result.Blocks == nil {
			result.Content = cp.Output
			result.usesRetainedOutput = true
		}
		result.Diagnostics = append(append([]ToolDiagnostic{}, cp.Diagnostics...), result.Diagnostics...)
		result.usesReportedDiagnostics = true
		if result.Details == nil && !result.HasDetails && cp.HasDetails {
			result.DetailsValue, result.HasDetails = cp.Details, true
			switch value := cp.Details.(type) {
			case JSON:
				result.Details = value
			case map[string]any:
				result.Details = JSON(value)
			}
		}
	}
	if ctx.Err() == nil && h.life.Err() == nil {
		for _, hook := range hooks {
			if hook.AfterTool == nil {
				continue
			}
			copy, err := detachToolResult(result, h.session.limits)
			if err != nil {
				return &invalidToolResult{reason: "invalid_tool_result"}
			}
			callArgs, err := copyScopedToolArguments(cp.Arguments, cp.StreamingArguments, h.session.limits)
			if err != nil {
				executionError = err
				break
			}
			next, err := callAfterTool(ctx, hook.AfterTool, cp.argumentCall(callArgs), copy, runtime)
			if err != nil {
				if ctx.Err() != nil {
					executionError = ctx.Err()
					break
				}
				runtime.reportExtensionError(err, hook.extension)
				continue
			}
			if next != nil {
				resultExtension = hook.extension
				next.usesRetainedOutput = result.usesRetainedOutput && next.Content == result.Content && equalJSONValue(next.Blocks, result.Blocks)
				next.usesReportedDiagnostics = result.usesReportedDiagnostics
				result, err = detachToolResult(*next, h.session.limits)
				if err != nil {
					return &invalidToolResult{reason: "invalid_tool_result"}
				}
			}
		}
	}
	snapshot, e := h.session.Snapshot(context.Background())
	if e != nil {
		return e
	}
	var latest toolCheckpoint
	if e = fromObject(snapshot.Tasks[task.ID].Checkpoint, &latest, h.session.limits); e != nil {
		return e
	}
	if latest.Abort {
		cp.Abort = true
		return h.finishTool(task, cp, ToolResult{Usage: result.Usage}, "aborted")
	}
	// Close is non-aborting. An unfinished canceled executor leaves its persisted
	// intent; a returned result is settled before storage ownership is released.
	if h.life.Err() != nil && executionError != nil {
		return nil
	}
	if executionError != nil {
		result.thrownError = fmt.Sprintf("Tool %s threw", cp.Offer.Name)
		return h.finishTool(task, cp, result, "tool_error", func(err error) { runtime.reportExtensionError(err, resultExtension) })
	}
	if len(result.imageChunks) == 0 {
		result.Blocks, result.imageChunks, e = runtime.chunkTranscriptImages(runtime.context, result.Blocks)
		if e != nil {
			return e
		}
	}
	return h.finishTool(task, cp, result, "", func(err error) { runtime.reportExtensionError(err, resultExtension) })
}

type invalidToolResult struct{ reason string }

func (e *invalidToolResult) Error() string { return "durable: invalid tool result: " + e.reason }

func (h *Harness) finishTool(task Task, cp toolCheckpoint, result ToolResult, code string, reports ...func(error)) error {
	// Detach and validate known usage before any app callback/outcome staging.
	// Invalid receipts settle once with no usage/app mutation; fallback never
	// recycles the invalid pointer into another failing outcome.
	if result.Usage != nil {
		if !validUsage(result.Usage) {
			code = "invalid_usage"
			result.Usage = nil
			result.Commit = nil
		} else {
			value, e := dtoObject(result.Usage, h.session.limits)
			if e != nil {
				code = "invalid_usage"
				result.Usage = nil
				result.Commit = nil
			} else {
				var owned goai.Usage
				if e = fromObject(value, &owned, h.session.limits); e != nil {
					code = "invalid_usage"
					result.Usage = nil
					result.Commit = nil
				} else {
					result.Usage = &owned
				}
			}
		}
	}
	// Returned content replaces streamed progress; omitted content uses the
	// retained buffer. Bound all final blocks once, as reference finalResult.
	text := result.Content
	if code != "" && !result.harnessResult {
		// Reference harness errors keep the durable partial output and add an
		// error diagnostic, rendered separately from returned content.
		if code != "tool_error" || result.thrownError == "" {
			text = cp.Output
		}
		found := false
		for _, diagnostic := range result.Diagnostics {
			if diagnostic.Severity == "error" && diagnostic.Code == code {
				found = true
				break
			}
		}
		if !found && code != "tool_error" {
			result.Diagnostics = append(result.Diagnostics, ToolDiagnostic{Severity: "error", Code: code, Message: toolErrorMessage(cp.Offer.Name, code)})
		}
		if cp.DroppedBytes > 0 {
			result.Diagnostics = append(result.Diagnostics, truncatedToolOutput(cp.DroppedBytes, cp.DroppedLines, resolvedToolOutputLimits(cp.Offer.OutputLimits).Retain))
		}
	}
	details := result.Details
	var detailsValue any
	hasDetailsValue := result.HasDetails
	if hasDetailsValue {
		detailsValue = result.DetailsValue
	} else if details == nil && cp.HasDetails {
		detailsValue, hasDetailsValue = cp.Details, true
	}
	if details == nil && !hasDetailsValue && cp.HasDetails && cp.Details != nil {
		switch value := cp.Details.(type) {
		case map[string]any:
			details = JSON(value)
		case JSON:
			details = value
		default:
			code = "invalid_details"
			text = code
			result.Commit = nil
		}
	}
	if hasDetailsValue {
		var err error
		detailsValue, err = ownJSONValue(detailsValue, h.session.limits)
		if err != nil {
			code = "invalid_details"
			text = code
			result.Commit = nil
			detailsValue = nil
		}
		if object, ok := detailsValue.(map[string]any); ok {
			details = JSON(object)
			hasDetailsValue = false
		}
		if object, ok := detailsValue.(JSON); ok {
			details = object
			hasDetailsValue = false
		}
	}
	var owned JSON
	var e error
	if details != nil {
		owned, e = copyObject(details, h.session.limits)
		if e != nil {
			code = "invalid_details"
			result.Commit = nil
			text = code
		}
	}
	if !validUsage(result.Usage) {
		code = "invalid_usage"
		text = code
		result.Usage = nil
		result.Commit = nil
	}
	content := []goai.ContentBlock{{Type: "text", Text: text}}
	if text == "" && code != "" {
		// A harness error with no stored output has diagnostics only, not a
		// fabricated empty text contribution (upstream fromSlot/harnessError).
		content = nil
	}
	if (code == "" || result.harnessResult) && len(result.Blocks) > 0 {
		blocks, err := contributionReceipt(goai.Message{Role: goai.RoleToolResult, Content: result.Blocks}, h.session.limits)
		if err != nil {
			code, text = "invalid_content", "invalid_content"
			result.Commit = nil
			content = []goai.ContentBlock{{Type: "text", Text: text}}
		} else {
			if text == "" {
				content = nil
			}
			content = append(content, blocks.Content...)
		}
	}
	var truncations []ToolDiagnostic
	if code == "" || result.harnessResult {
		limits := resolvedToolOutputLimits(cp.Offer.OutputLimits)
		if result.usesRetainedOutput && cp.DroppedBytes > 0 {
			truncations = append(truncations, truncatedToolOutput(cp.DroppedBytes, cp.DroppedLines, limits.Retain))
		}
		var joined strings.Builder
		for _, block := range content {
			if block.Type == "text" {
				joined.WriteString(block.Text)
			}
		}
		original := joined.String()
		bounded := boundToolText(original, limits)
		if len(bounded) < len(original) {
			truncations = append(truncations, truncatedToolOutput(uint64(len(original)-len(bounded)), outputLines(original)-outputLines(bounded), limits.Retain))
		}
		content = boundToolBlocks(content, limits)
	}
	diagnostics := append([]ToolDiagnostic{}, result.Diagnostics...)
	if !result.usesReportedDiagnostics {
		diagnostics = append(append([]ToolDiagnostic{}, cp.Diagnostics...), diagnostics...)
	}
	diagnostics = append(diagnostics, truncations...)
	if err := validateToolDiagnostics(diagnostics, h.session.limits); err != nil {
		code = "invalid_diagnostics"
		result.Commit = nil
		diagnostics = nil
		content = []goai.ContentBlock{{Type: "text", Text: code}}
	}
	report := func(err error) {
		h.report(context.Background(), err, ReportInfo{Type: "extension_error", Task: &ReportTask{ID: task.ID, Kind: task.Kind, ConversationID: task.Conversation}})
	}
	if len(reports) > 0 && reports[0] != nil {
		report = reports[0]
	}
	result = h.validateModelStructuredResult(result, cp.Offer, report)
	if err := validateToolControl(result.Control, h.session.limits); err != nil {
		code = "invalid_control"
		result.Control = nil
		result.Commit = nil
		content = []goai.ContentBlock{{Type: "text", Text: code}}
	}
	if code == "invalid_usage" || code == "invalid_details" || code == "invalid_content" || code == "invalid_diagnostics" || code == "invalid_control" {
		return &invalidToolResult{reason: code}
	}
	if len(diagnostics) > 0 {
		block := goai.ContentBlock{Type: "text", Text: renderToolDiagnostics(diagnostics)}
		for _, d := range diagnostics {
			if d.argumentError {
				block.SetToolArgumentDiagnostic(block.Text)
				break
			}
		}
		content = append(content, block)
	}
	receipt := messageReceipt{Role: goai.RoleToolResult, DurationMs: copyTaskTime(cp.DurationMs), Content: content, ToolCallID: cp.CallID, ToolName: cp.Offer.Name, IsError: (code != "" && result.thrownError == "" && !result.harnessResult) || result.IsError, ErrorCode: code, Diagnostics: diagnostics, Details: owned, DetailsValue: detailsValue, HasDetails: hasDetailsValue, Usage: result.Usage}
	receipt.ImageChunks = result.imageChunks
	value, e := dtoObject(receipt, h.session.limits)
	if e != nil {
		return &invalidToolResult{reason: "invalid_tool_result"}
	}
	cp.HasDetails = hasDetailsValue || owned != nil
	cp.Details = nil
	if hasDetailsValue {
		cp.Details = detailsValue
	} else if owned != nil {
		cp.Details = owned
	}
	cp.FinalIsError = &receipt.IsError
	cp.Result = &receipt
	cp.ReportedError = result.IsError
	cp.Diagnostics = diagnostics
	cp.Control = nil
	if code == "" && result.Control != nil {
		control := *result.Control
		control.AddTools = append([]string(nil), control.AddTools...)
		if control.Handoff != nil {
			value := *control.Handoff
			control.Handoff = &value
		}
		cp.Control = &control
	}
	cp.ErrorCode = code
	task.Status = "done"
	if code == "aborted" {
		task.Status = "aborted"
	}
	checkpoint, e := dtoObject(cp, h.session.limits)
	if e != nil {
		return e
	}
	task.Checkpoint = checkpoint
	_, e = h.session.invocationCommit(context.Background(), task.ID, func(tx *Tx) error {
		existing := tx.state.Tasks[task.ID]
		if terminalStatus(existing.Status) || taskHasDecidedOutcome(existing) {
			return nil
		}
		var latest toolCheckpoint
		if e := fromObject(existing.Checkpoint, &latest, h.session.limits); e != nil {
			return e
		}
		if latest.Abort && code != "aborted" {
			return reject("tool abort precedes outcome")
		}
		if code == "" && result.Commit != nil {
			if e := callToolOutcome(result.Commit, tx); e != nil {
				return reject("application outcome callback failed")
			}
			// Invocation outcome callbacks may mutate application documents only,
			// never task authority/transcript/built-in lifecycle state.
			for _, write := range tx.writes {
				if (write.Op != "put-document" && write.Op != "retire-document") || write.Document == nil || strings.HasPrefix(write.Document.Kind, "pi.") || write.Document.Scope != "conversation" || write.Document.Owner != task.Conversation {
					return reject("tool application mutation outside scope")
				}
			}
		}
		id, e := tx.mintID()
		if e != nil {
			return e
		}
		if e = tx.appendMessage(id, task.Conversation, task.ID, value); e != nil {
			return e
		}
		// Source ToolTaskResult for a model call: control only on completion.
		settled := &TaskValue{Present: true, Value: JSON{"kind": "model", "entryId": id}}
		completed := settled
		if cp.Control != nil {
			control, err := dtoObject(*cp.Control, tx.limits)
			if err != nil {
				return err
			}
			completed = &TaskValue{Present: true, Value: JSON{"kind": "model", "entryId": id, "control": control}}
		}
		outcome := TaskOutcome{Status: "completed", Result: completed}
		if code != "" && !toolCallCompletedError(code) {
			message := code
			if code == "tool_error" && result.thrownError != "" {
				message = result.thrownError
			} else if code == "tool_error" {
				for _, diagnostic := range diagnostics {
					if diagnostic.Code == code && diagnostic.Severity == "error" {
						message = diagnostic.Message
						break
					}
				}
			}
			outcome = TaskOutcome{Status: "failed", Error: &TaskOutcomeError{Message: message}, Result: settled}
		}
		if code == "restart_limit" {
			outcome.Error.Message = cp.CutoffMessage
			outcome.Error.Detail = &TaskValue{Present: true, Value: JSON{"reason": code}}
		}
		if code == "aborted" {
			outcome = TaskOutcome{Status: "aborted", Result: settled}
		}
		hold := &BuiltinTaskHold{Stage: "final", Action: "tool-receipt", Outcome: outcome, FinalStatus: task.Status, Entry: id, Conversation: task.Conversation, Owner: task.Owner, CallID: cp.CallID}
		metadata := &BuiltinTaskExecution{}
		if existing.Execution != nil {
			*metadata = *existing.Execution.Builtin
		}
		metadata.AbortRequested = cp.Abort || taskAborted(existing)
		metadata.Memos = nil
		metadata.Hold = hold
		task.Execution = &TaskExecution{Tag: builtinTaskTag, Builtin: metadata}
		candidate, err := tx.current()
		if err != nil {
			return err
		}
		if len(h.scheduler.ownedLive(candidate, task.ID)) > 0 {
			hold.Stage = "held"
			task.Status = "completing"
		}
		if e = tx.stage(Write{Op: "put-task", Task: &task}); e != nil {
			return e
		}
		if result.Usage != nil {
			usage, e := builtin(tx, task.Conversation, "pi.usage")
			if e != nil {
				return e
			}
			return usage.Update(func(v JSON) error { return addToolUsage(v, cp.Offer.Name, result.Usage, h.session.limits) })
		}
		return nil
	})
	if e != nil && code == "" {
		var rejected *StorageRejected
		if errors.As(e, &rejected) {
			// One bounded deciding/fallback sequence retains a genuine external
			// wake arriving during either preparation/storage attempt.
			h.session.taskBookkeeping(func() {
				if r := h.scheduler.invocations[task.ID]; r != nil {
					epoch := r.admissionEpoch
					r.fallbackEpoch = &epoch
				}
			})
			fallbackErr := h.finishTool(task, cp, ToolResult{Usage: result.Usage}, "tool_outcome_rejected")
			h.session.taskBookkeeping(func() {
				if r := h.scheduler.invocations[task.ID]; r != nil {
					r.fallbackEpoch = nil
				}
			})
			return fallbackErr
		}
	}
	if e == nil {
		h.notify()
	}
	return e
}
func callToolOutcome(callback func(*Tx) error, tx *Tx) (err error) {
	defer func() {
		if recover() != nil {
			err = reject("application outcome callback panic")
		}
	}()
	return callback(tx)
}
func addToolUsage(state JSON, name string, usage *goai.Usage, l Limits) error {
	tools, ok := state["tools"].(map[string]any)
	if !ok {
		return reject("usage document shape")
	}
	// Share arithmetic checks without changing the public tools[name] address.
	models := map[string]any{}
	if prior, ok := tools[name]; ok {
		models["/"+name] = prior
	}
	tmp := JSON{"models": models}
	if e := addModelUsage(tmp, messageReceipt{Model: name, Usage: usage}, l); e != nil {
		return e
	}
	tools[name] = models["/"+name]
	return nil
}

func (c *ConversationHandle) Abort(ctx context.Context) error {
	return c.AbortWithOptions(ctx, ConversationAbortOptions{})
}
func (c *ConversationHandle) AbortWithOptions(ctx context.Context, options ConversationAbortOptions) error {
	return c.abortBound(ctx, options, nil)
}
func (c *ConversationHandle) abortBound(ctx context.Context, options ConversationAbortOptions, binding *TaskRuntime) error {
	if binding != nil {
		if err := binding.check(); err != nil {
			return err
		}
	}
	return c.abortAdmission(ctx, options, binding)
}

func (c *ConversationHandle) abortAdmission(ctx context.Context, options ConversationAbortOptions, binding *TaskRuntime) error {
	h := c.h
	if binding == nil {
		if err := h.Resume(ctx); err != nil {
			return err
		}
	}
	var reached []ID
	var cancels []context.CancelFunc
	_, err := h.session.taskCommit(ctx, func(tx *Tx) error {
		if h.closing.Load() {
			return ErrClosed
		}
		if binding != nil {
			if err := binding.check(); err != nil {
				return err
			}
			own := tx.state.Tasks[binding.taskID]
			if taskInScope(tx.state, own, c.id, options.Background) {
				return &InvocationWaitRequiresYield{Task: binding.taskID}
			}
			// Enabling belongs to the lifetime/self-scope admission; a sealed
			// or self-dependent capability cannot donate an external retry epoch.
			h.scheduler.enable()
		}
		for _, id := range ids(tx.state.Tasks) {
			task := tx.state.Tasks[id]
			if terminalStatus(task.Status) || !options.Background && taskBackground(task) || !taskInScope(tx.state, task, c.id, options.Background) {
				continue
			}
			reached = append(reached, id)
			if r := h.scheduler.invocations[id]; r != nil && !r.abortMode {
				cancels = append(cancels, r.cancel)
			}
			task = markTask(task)
			if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
				return err
			}
		}
		return h.withdrawScopedInputs(tx, c.id, options.Background, nil)
	})
	if err != nil {
		return err
	}
	for _, cancel := range cancels {
		cancel()
	}
	h.scheduler.kick()
	for _, id := range reached {
		var err error
		if binding != nil {
			_, err = binding.WaitForTask(ctx, id)
		} else {
			_, err = h.WaitForTask(ctx, id)
		}
		if err != nil {
			return err
		}
	}
	return h.waitIdleScope(ctx, c.id, binding)
}
func (h *Harness) drainAborted(parent Task, cp generationCheckpoint, observed ...messageReceipt) error {
	s, e := h.session.Snapshot(context.Background())
	if e != nil {
		return e
	}
	// Children (generic or built-in) are never decoded/dispatched here. Shared
	// reservations settle them in cp.Children order and bottom-up ownership.
	if len(observed) == 0 && len(taskOwnedLive(s, parent.ID)) > 0 {
		return reject("abort descendants still live")
	}
	if len(cp.PendingTools) > 0 {
		if err := h.abortPendingSequentialTools(parent, &cp); err != nil {
			return err
		}
	}
	return h.finishAbortedGeneration(parent, cp)
}

func exactNumber(v any) (*big.Rat, bool) {
	var spelling string
	switch n := v.(type) {
	case json.Number:
		spelling = string(n)
	case float64:
		spelling = strconv.FormatFloat(n, 'g', -1, 64)
	case int:
		spelling = strconv.Itoa(n)
	default:
		return nil, false
	}
	if len(spelling) > 128 {
		return nil, false
	}
	if i := strings.IndexAny(spelling, "eE"); i >= 0 {
		e, err := strconv.Atoi(spelling[i+1:])
		if err != nil || e > 64 || e < -64 {
			return nil, false
		}
	}
	n, ok := new(big.Rat).SetString(spelling)
	if !ok {
		return nil, false
	}
	limit := new(big.Rat).SetInt(new(big.Int).SetUint64(MaxID))
	if new(big.Rat).Abs(n).Cmp(limit) > 0 {
		return nil, false
	}
	return n, true
}
func equalJSONValue(a, b any) bool {
	if same, handled := equalUTF16Values(a, b); handled {
		return same
	}
	if an, ok := exactNumber(a); ok {
		bn, ok := exactNumber(b)
		return ok && an.Cmp(bn) == 0
	}
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok {
			if m, yes := b.(JSON); yes {
				bv = map[string]any(m)
				ok = true
			}
		}
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, v := range av {
			other, ok := bv[k]
			if !ok || !equalJSONValue(v, other) {
				return false
			}
		}
		return true
	case JSON:
		return equalJSONValue(map[string]any(av), b)
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i, v := range av {
			if !equalJSONValue(v, bv[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}
