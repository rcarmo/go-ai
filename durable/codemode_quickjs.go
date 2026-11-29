package durable

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	goai "github.com/rcarmo/go-ai"
	"sync"
	"sync/atomic"

	"github.com/rcarmo/go-ai/internal/quickjs"
)

// QuickJSSandbox implements codemode in WASM. Close the sandbox after all
// executions finish. NewQuickJSSandbox enables concurrent drain-admitted calls.
type QuickJSSandbox struct {
	// Lifecycle hooks reserve host VM capacity until actual module exit.
	AcquireWorker   func() (func(), error)
	OnWorkerStarted func(<-chan struct{}) error
	engine          *quickjs.Engine
	// AcknowledgeDrains enables persisted drain admission in RunCodemode.
	// Set before use; concurrent configuration changes are unsupported.
	AcknowledgeDrains bool
	// ParallelCalls implies drain admission and defaults to true in the
	// constructor. Set false before use to select the serial protocol.
	ParallelCalls bool
}

func (*QuickJSSandbox) RuntimeIdentity() string { return quickjs.Identity() }

// SupportsInlineOmittedToolArguments advertises the projection for new starts.
func (*QuickJSSandbox) SupportsInlineOmittedToolArguments() bool { return true }

func NewQuickJSSandbox(ctx context.Context) (*QuickJSSandbox, error) {
	engine, err := quickjs.NewEngine(ctx)
	if err != nil {
		return nil, err
	}
	return &QuickJSSandbox{engine: engine, ParallelCalls: true}, nil
}
func (s *QuickJSSandbox) Close(ctx context.Context) error { return s.engine.Close(ctx) }

type queuedCodemodeDelivery struct {
	delivery CodemodeDelivery
	response chan CodemodeDelivery
}

type quickjsExecution struct {
	ctx             context.Context
	cancel          context.CancelFunc
	events          chan CodemodeEvent
	deliveries      chan CodemodeDelivery
	done            chan struct{}
	pending         atomic.Bool
	sequence        atomic.Uint64
	deliveryMu      sync.Mutex
	awaiting        *CodemodeCall
	drain           *CodemodeDrain
	delivered       int
	deliveryActive  bool
	waiting         map[int]CodemodeCall
	responses       map[int]chan CodemodeDelivery
	usedDeliveries  map[int]bool
	queued          map[int]queuedCodemodeDelivery
	drainAck        chan struct{}
	startedAt       int64
	lastDeliveryNow int64
	hasDeliveryNow  bool
}

func (s *QuickJSSandbox) Start(ctx context.Context, code string, start CodemodeStart) (CodemodeExecution, error) {
	if ctx == nil {
		return nil, reject("nil QuickJS context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.engine == nil {
		return nil, reject("nil QuickJS engine")
	}
	if start.RuntimeIdentity != "" && start.RuntimeIdentity != s.RuntimeIdentity() {
		return nil, reject("QuickJS runtime identity mismatch")
	}
	// Version zero is a direct standalone call rather than a saved start.
	allowOmittedToolArgs := start.Version == 0 || start.InlineOmittedToolArguments
	linked, cancel := context.WithCancel(ctx)
	execution := &quickjsExecution{ctx: linked, cancel: cancel, events: make(chan CodemodeEvent, 1), deliveries: make(chan CodemodeDelivery), done: make(chan struct{}), startedAt: start.StartedAt}
	var clock atomic.Int64
	clock.Store(start.StartedAt)
	memoryLimit := start.MemoryLimitBytes
	if memoryLimit == 0 {
		memoryLimit = DefaultCodemodeMemoryLimitBytes
	}
	if memoryLimit < 1 || memoryLimit > 256<<20 {
		cancel()
		return nil, reject("invalid codemode memory limit")
	}
	opts := quickjs.Options{AcquireWorker: s.AcquireWorker, OnWorkerStarted: s.OnWorkerStarted, InterruptBudget: start.InterruptBudget, SerialCalls: !start.ParallelCalls, Clock: clock.Load, StartedAt: start.StartedAt, Seed: start.Seed, MemoryLimitBytes: memoryLimit, Store: map[string]json.RawMessage{}}
	var published chan struct{}
	if start.ParallelCalls {
		execution.usedDeliveries = map[int]bool{}
		execution.queued = map[int]queuedCodemodeDelivery{}
	}
	if start.DrainAcknowledgements {
		published = make(chan struct{}, 1)
		execution.drainAck = make(chan struct{})
	}
	if start.ParallelCalls || start.DrainAcknowledgements {
		observed := 0
		opts.OnDrain = func(ctx context.Context, id, issued int) error {
			if start.ParallelCalls {
				execution.advanceQueuedDelivery(id != 0)
			}
			if !start.DrainAcknowledgements {
				return nil
			}
			for !start.ParallelCalls && observed < issued {
				select {
				case <-published:
					observed++
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			drain := CodemodeDrain{DeliveryID: id, Issued: issued}
			execution.deliveryMu.Lock()
			execution.drainAck = make(chan struct{})
			execution.drain = &drain
			ack := execution.drainAck
			execution.deliveryMu.Unlock()
			eventDrain := drain
			select {
			case execution.events <- CodemodeEvent{Drain: &eventDrain}:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case <-ack:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	for key, value := range start.Store {
		limits := DefaultLimits()
		limits.MaxStringBytes = 1 << 20
		raw, err := encodeBounded(value, limits, 1<<20)
		if err != nil {
			cancel()
			return nil, err
		}
		opts.Store[key] = raw
	}
	callHost := func(name string, global bool) func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return func(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
			if !execution.pending.CompareAndSwap(false, true) {
				return nil, errors.New("parallel codemode calls unsupported")
			}
			defer execution.pending.Store(false)
			arguments, undefined, err := decodeQuickJSCallArguments(args, global, allowOmittedToolArgs)
			if err != nil {
				return nil, err
			}
			id := execution.sequence.Add(1)
			call := CodemodeCall{StreamingArguments: !global, UndefinedArgument: undefined, ID: int(id), Global: global, Name: name, Arguments: arguments}
			// Keep admission identity separate from caller-visible event maps.
			expectedArgs, err := ownCodemodeArguments(call, DefaultLimits())
			if err != nil {
				return nil, err
			}
			expected := call
			expected.Arguments = expectedArgs
			execution.deliveryMu.Lock()
			execution.awaiting = &expected
			execution.deliveryMu.Unlock()
			select {
			case execution.events <- CodemodeEvent{Call: &call}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if published != nil && !start.ParallelCalls {
				select {
				case published <- struct{}{}:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			var delivery CodemodeDelivery
			select {
			case delivery = <-execution.deliveries:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if delivery.Call.ID != int(id) {
				return nil, errors.New("QuickJS delivery identity mismatch")
			}
			// Replayed deliveries cannot rewind the deterministic clock.
			if delivery.Now > clock.Load() {
				clock.Store(delivery.Now)
			}
			if delivery.Error != "" {
				return nil, codemodeRejectedDelivery(delivery)
			}
			if !delivery.HasValue {
				return nil, nil
			}
			return json.Marshal(delivery.Value)
		}
	}
	if start.ParallelCalls {
		opts.PrepareCall = func(ctx context.Context, id int, global bool, name string, args json.RawMessage) (func(context.Context) (json.RawMessage, error), error) {
			arguments, undefined, err := decodeQuickJSCallArguments(args, global, allowOmittedToolArgs)
			if err != nil {
				return nil, err
			}
			call := CodemodeCall{StreamingArguments: !global, UndefinedArgument: undefined, ID: id, Global: global, Name: name, Arguments: arguments}
			owned, err := ownCodemodeArguments(call, DefaultLimits())
			if err != nil {
				return nil, err
			}
			expected := call
			expected.Arguments = owned
			response := make(chan CodemodeDelivery, 1)
			execution.deliveryMu.Lock()
			if execution.waiting == nil {
				execution.waiting = map[int]CodemodeCall{}
				execution.responses = map[int]chan CodemodeDelivery{}
			}
			execution.waiting[id] = expected
			execution.responses[id] = response
			execution.deliveryMu.Unlock()
			select {
			case execution.events <- CodemodeEvent{Call: &call}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if published != nil && !start.ParallelCalls {
				select {
				case published <- struct{}{}:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return func(ctx context.Context) (json.RawMessage, error) {
				select {
				case delivery := <-response:
					if delivery.Now > clock.Load() {
						clock.Store(delivery.Now)
					}
					if delivery.Error != "" {
						return nil, codemodeRejectedDelivery(delivery)
					}
					if !delivery.HasValue {
						return nil, nil
					}
					return json.Marshal(delivery.Value)
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}, nil
		}
	}
	for _, tool := range start.Tools {
		opts.Tools = append(opts.Tools, quickjs.Tool{Name: tool.Name, JSName: tool.Identifier, Description: tool.Description, Execute: callHost(tool.Name, false)})
	}
	globals := []string{"searchTools", "describeTool", "describeNamespace"}
	if start.PaidModels {
		globals = append(globals, "models.classify", "models.generateImages", "models.getModelsOfType", "models.getAvailableOfType", "models.getModelOfType")
	}
	for _, name := range globals {
		opts.Globals = append(opts.Globals, quickjs.Global{Name: name, Spread: true, Execute: callHost(name, true)})
	}
	for _, global := range start.Globals {
		opts.Globals = append(opts.Globals, quickjs.Global{Name: global.Name, Spread: global.Spread, Execute: callHost(global.Name, true)})
	}
	go func() {
		defer close(execution.done)
		result := s.engine.ExecuteStart(linked, code, opts)
		out := CodemodeResult{StoreWrites: JSON{}}
		for _, item := range result.Output {
			if item.Type == "image" {
				out.Images = append(out.Images, goai.ImageContent{Type: "image", Data: item.Data, MimeType: item.MimeType})
			}
		}
		var formatErr error
		out.Output, formatErr = formatQuickJSText(result)
		if formatErr != nil {
			out.Error = formatErr.Error()
		}
		if result.Error != nil {
			out.Error = result.Error.Error()
		}
		out.StoreDeletes = append([]string(nil), result.StoreWrites.Delete...)
		if result.Value != nil {
			out.HasValue = true
			if err := decodeQuickJSValue(result.Value, &out.Value); err != nil {
				out.Error = "invalid QuickJS return value"
			}
		}
		for key, raw := range result.StoreWrites.Set {
			var value any
			if err := decodeQuickJSValue(raw, &value); err != nil {
				out.Error = "invalid QuickJS store value"
				break
			}
			out.StoreWrites[key] = value
		}
		if out.Error != "" {
			out.Value = nil
			out.HasValue = false
		}
		select {
		case execution.events <- CodemodeEvent{Result: &out}:
		case <-linked.Done():
		}
	}()
	return execution, nil
}
func (e *quickjsExecution) Next(ctx context.Context) (CodemodeEvent, error) {
	select {
	case event := <-e.events:
		return event, nil
	case <-ctx.Done():
		return CodemodeEvent{}, ctx.Err()
	case <-e.ctx.Done():
		return CodemodeEvent{}, e.ctx.Err()
	}
}
func (e *quickjsExecution) Deliver(ctx context.Context, delivery CodemodeDelivery) error {
	if ctx == nil {
		return reject("nil delivery context")
	}
	// Detach JSON before handoff: the callback marshals the value after this
	// method returns, and callers retain ownership of their original maps.
	// Validate before encoding so caller marshalers cannot execute at handoff.
	limits := DefaultLimits()
	limits.MaxStringBytes = 1 << 20
	limits.MaxRecordBytes = MaxCodemodeFullOutputBytes
	raw, err := encodeBounded(delivery, limits, MaxCodemodeFullOutputBytes)
	if err != nil || len(raw) > MaxCodemodeFullOutputBytes {
		return reject("invalid or oversized delivery JSON")
	}
	var owned CodemodeDelivery
	if err = decodeStrict(raw, limits, MaxCodemodeFullOutputBytes, &owned); err != nil {
		return reject("invalid delivery JSON")
	}
	delivery = owned
	if delivery.Now < e.startedAt || e.hasDeliveryNow && delivery.Now < e.lastDeliveryNow {
		return reject("invalid QuickJS delivery clock")
	}
	e.deliveryMu.Lock()
	defer e.deliveryMu.Unlock()
	select {
	case <-e.done:
		return nil
	default:
	}
	if e.drainAck != nil {
		select {
		case <-e.drainAck:
		default:
			return reject("codemode drain not acknowledged")
		}
	}
	if e.responses != nil {
		call, ok := e.waiting[delivery.Call.ID]
		if delivery.Seq < 1 || e.usedDeliveries[delivery.Seq] || !ok || delivery.Call.Name != call.Name || delivery.Call.Global != call.Global || !codemodeArgumentModeCompatible(delivery.Call, call) || !equalJSONValue(delivery.Call.Arguments, call.Arguments) || uint64(delivery.Now) > MaxID || delivery.Properties != nil && delivery.Error == "" || delivery.HasValue && delivery.Error != "" || !delivery.HasValue && delivery.Value != nil {
			return reject("invalid QuickJS parallel delivery")
		}
		e.usedDeliveries[delivery.Seq] = true
		e.lastDeliveryNow = delivery.Now
		e.hasDeliveryNow = true
		response := e.responses[call.ID]
		e.queued[delivery.Seq] = queuedCodemodeDelivery{delivery: delivery, response: response}
		delete(e.responses, call.ID)
		delete(e.waiting, call.ID)
		e.releaseQueuedDeliveryLocked()
		return nil
	}
	call := e.awaiting
	if call == nil || delivery.Seq != call.ID || delivery.Call.ID != call.ID || delivery.Call.Name != call.Name || delivery.Call.Global != call.Global || !codemodeArgumentModeCompatible(delivery.Call, *call) || !equalJSONValue(delivery.Call.Arguments, call.Arguments) || uint64(delivery.Now) > MaxID || delivery.Properties != nil && delivery.Error == "" || !delivery.HasValue && delivery.Value != nil || delivery.Error != "" && (delivery.HasValue || delivery.Value != nil) {
		return reject("invalid QuickJS delivery")
	}
	e.lastDeliveryNow = delivery.Now
	e.hasDeliveryNow = true
	select {
	case e.deliveries <- delivery:
		e.awaiting = nil
		if e.drainAck != nil {
			e.drainAck = make(chan struct{})
		}
		return nil
	case <-e.done:
		// A fatal VM boundary may end before an admitted host call settles.
		// The caller still journals/joins that call; no live promise remains.
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-e.ctx.Done():
		return e.ctx.Err()
	}
}
func (e *quickjsExecution) advanceQueuedDelivery(completed bool) {
	e.deliveryMu.Lock()
	if completed && e.deliveryActive {
		e.deliveryActive = false
		e.delivered++
	}
	e.releaseQueuedDeliveryLocked()
	e.deliveryMu.Unlock()
}

func (e *quickjsExecution) releaseQueuedDeliveryLocked() {
	if e.deliveryActive {
		return
	}
	queued, ok := e.queued[e.delivered+1]
	if !ok {
		return
	}
	delete(e.queued, e.delivered+1)
	e.deliveryActive = true
	queued.response <- queued.delivery
}

func (e *quickjsExecution) Close() error { e.cancel(); <-e.done; return nil }

func decodeQuickJSCallArguments(raw []byte, global, allowOmittedToolArgs bool) (JSON, bool, error) {
	if raw == nil && (global || allowOmittedToolArgs) {
		return JSON{}, global, nil
	}
	if !global {
		// Explicit null, numbers, arrays and malformed JSON still do not
		// meet the Durable tool-object argument contract.
		arguments, err := decodeQuickJSToolArguments(raw)
		return arguments, false, err
	}
	var value any
	if err := decodeQuickJSValue(raw, &value); err != nil {
		return nil, false, err
	}
	return JSON{"args": value}, false, nil
}

func decodeQuickJSValue(raw []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode(value)
}

func (e *quickjsExecution) AcknowledgeDrain(ctx context.Context, drain CodemodeDrain) error {
	if ctx == nil {
		return reject("nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.deliveryMu.Lock()
	defer e.deliveryMu.Unlock()
	if err := e.ctx.Err(); err != nil {
		return err
	}
	if e.drain == nil || *e.drain != drain {
		return reject("invalid QuickJS drain acknowledgement")
	}
	close(e.drainAck)
	e.drain = nil
	return nil
}

func (s *QuickJSSandbox) SupportsDrainAcknowledgements() bool {
	return s.AcknowledgeDrains || s.ParallelCalls
}

func (s *QuickJSSandbox) SupportsParallelCalls() bool { return s.ParallelCalls }
