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
	ctx            context.Context
	cancel         context.CancelFunc
	events         chan CodemodeEvent
	terminal       chan CodemodeResult
	finished       atomic.Bool
	deliveries     chan CodemodeDelivery
	done           chan struct{}
	pending        atomic.Bool
	sequence       atomic.Uint64
	deliveryMu     sync.Mutex
	awaiting       *CodemodeCall
	drain          *CodemodeDrain
	delivered      int
	deliveryActive bool
	activeDelivery int
	during         CodemodeWorkerDuring
	waiting        map[int]CodemodeCall
	responses      map[int]chan CodemodeDelivery
	usedDeliveries map[int]bool
	queued         map[int]queuedCodemodeDelivery
	drainAck       chan struct{}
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
	execution := &quickjsExecution{ctx: linked, cancel: cancel, events: make(chan CodemodeEvent, 1), terminal: make(chan CodemodeResult, 1), deliveries: make(chan CodemodeDelivery), done: make(chan struct{})}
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
	execution.usedDeliveries = map[int]bool{}
	if start.ParallelCalls {
		execution.queued = map[int]queuedCodemodeDelivery{}
	}
	if start.DrainAcknowledgements {
		published = make(chan struct{}, 1)
		execution.drainAck = make(chan struct{})
	}
	observed := 0
	sequenceDrains := start.SequenceDrains || start.Version == 0
	opts.OnTerminalPosition = func(id, issued int) {
		duringID := id
		execution.deliveryMu.Lock()
		if start.ParallelCalls && id != 0 && execution.deliveryActive {
			duringID = execution.activeDelivery
			execution.deliveryActive = false
			execution.delivered++
			execution.activeDelivery = 0
		}
		execution.during = CodemodeWorkerDuring{Seq: duringID, Issued: issued}
		execution.deliveryMu.Unlock()
	}
	opts.OnDrain = func(ctx context.Context, id, issued int, final bool) error {
		deliveryID := id
		duringID := id
		execution.deliveryMu.Lock()
		if start.ParallelCalls && id != 0 {
			sequence := execution.advanceQueuedDeliveryLocked()
			duringID = sequence
			if sequenceDrains {
				deliveryID = sequence
			}
		} else if start.ParallelCalls {
			execution.releaseQueuedDeliveryLocked()
		}
		execution.during = CodemodeWorkerDuring{Seq: duringID, Issued: issued}
		execution.deliveryMu.Unlock()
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
		drain := CodemodeDrain{DeliveryID: deliveryID, Issued: issued, Final: final}
		execution.deliveryMu.Lock()
		execution.drainAck = make(chan struct{})
		execution.drain = &drain
		ack := execution.drainAck
		execution.deliveryMu.Unlock()
		eventDrain := drain
		if err := execution.publish(ctx, CodemodeEvent{Drain: &eventDrain}); err != nil {
			return err
		}
		select {
		case <-ack:
			return nil
		case <-ctx.Done():
			return ctx.Err()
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
			if err := execution.publish(ctx, CodemodeEvent{Call: &call}); err != nil {
				return nil, err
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
			if err := execution.publish(ctx, CodemodeEvent{Call: &call}); err != nil {
				return nil, err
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
	for _, namespace := range start.Namespaces {
		if namespace.Pending {
			opts.PendingNamespaces = append(opts.PendingNamespaces, CodemodeIdentifier(namespace.Name))
		}
	}
	opts.ExecutePending = func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
		return callHost(name, false)(ctx, args)
	}
	for _, tool := range start.Tools {
		opts.Tools = append(opts.Tools, quickjs.Tool{Name: tool.Name, JSName: tool.Identifier, Description: tool.Description, Execute: callHost(tool.Name, false)})
	}
	globals := append([]string(nil), codemodeDiscoveryNames[:]...)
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
		for _, call := range result.Calls {
			out.Calls = append(out.Calls, CodemodeCallStatus{Name: call.Name, Status: call.Status})
		}
		execution.deliveryMu.Lock()
		during := execution.during
		out.During = &during
		execution.deliveryMu.Unlock()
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
		execution.finished.Store(true)
		execution.terminal <- out
	}()
	return execution, nil
}
func (e *quickjsExecution) publish(ctx context.Context, event CodemodeEvent) error {
	if e.finished.Load() {
		return reject("codemode execution finished")
	}
	select {
	case e.events <- event:
		return nil
	case <-e.done:
		return reject("codemode execution finished")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *quickjsExecution) resultAfterQueuedEvents(result CodemodeResult) CodemodeEvent {
	select {
	case event := <-e.events:
		// Result is a separate channel only so an already-cancelled execution
		// can still publish it. Requeue it behind any older event.
		e.terminal <- result
		return event
	default:
		return CodemodeEvent{Result: &result}
	}
}

func (e *quickjsExecution) Next(ctx context.Context) (CodemodeEvent, error) {
	if ctx == nil {
		return CodemodeEvent{}, reject("nil execution context")
	}
	for {
		// Result publication is terminal, but older Call/Drain events always
		// precede it even when both channels are readable.
		select {
		case event := <-e.events:
			return event, nil
		default:
		}
		select {
		case event := <-e.events:
			return event, nil
		case result := <-e.terminal:
			return e.resultAfterQueuedEvents(result), nil
		case <-e.done:
			select {
			case result := <-e.terminal:
				return e.resultAfterQueuedEvents(result), nil
			default:
				return CodemodeEvent{}, reject("codemode execution finished")
			}
		case <-ctx.Done():
			return CodemodeEvent{}, ctx.Err()
		case <-e.ctx.Done():
			// Do not wait unboundedly for startup/admission hooks held by a host.
			// The caller's Next context remains authoritative while the execution
			// is cancelling; a published terminal result still wins if available.
			select {
			case event := <-e.events:
				return event, nil
			case result := <-e.terminal:
				return e.resultAfterQueuedEvents(result), nil
			case <-e.done:
				select {
				case result := <-e.terminal:
					return e.resultAfterQueuedEvents(result), nil
				default:
					return CodemodeEvent{}, e.ctx.Err()
				}
			case <-ctx.Done():
				return CodemodeEvent{}, ctx.Err()
			}
		}
	}
}
func (e *quickjsExecution) Deliver(ctx context.Context, delivery CodemodeDelivery) error {
	if e.finished.Load() {
		return nil
	}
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
	// Upstream v1.7 vm.ts clamps the virtual clock with Math.max: a resumed
	// host may report a time behind startedAt or an earlier delivery, and the
	// guest clock simply does not rewind. Only unsafe integers are rejected.
	e.deliveryMu.Lock()
	defer e.deliveryMu.Unlock()
	if e.finished.Load() {
		return nil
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
		response := e.responses[call.ID]
		e.queued[delivery.Seq] = queuedCodemodeDelivery{delivery: delivery, response: response}
		delete(e.responses, call.ID)
		delete(e.waiting, call.ID)
		e.releaseQueuedDeliveryLocked()
		return nil
	}
	call := e.awaiting
	if call == nil || e.usedDeliveries[delivery.Seq] || delivery.Seq != call.ID || delivery.Call.ID != call.ID || delivery.Call.Name != call.Name || delivery.Call.Global != call.Global || !codemodeArgumentModeCompatible(delivery.Call, *call) || !equalJSONValue(delivery.Call.Arguments, call.Arguments) || uint64(delivery.Now) > MaxID || delivery.Properties != nil && delivery.Error == "" || !delivery.HasValue && delivery.Value != nil || delivery.Error != "" && (delivery.HasValue || delivery.Value != nil) {
		return reject("invalid QuickJS delivery")
	}
	select {
	case e.deliveries <- delivery:
		e.awaiting = nil
		e.usedDeliveries[delivery.Seq] = true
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
func (e *quickjsExecution) advanceQueuedDeliveryLocked() int {
	completed := e.activeDelivery
	if e.deliveryActive {
		e.deliveryActive = false
		e.delivered++
	}
	e.activeDelivery = 0
	e.releaseQueuedDeliveryLocked()
	return completed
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
	e.activeDelivery = queued.delivery.Seq
	queued.response <- queued.delivery
}

func (e *quickjsExecution) Finished() bool { return e.finished.Load() }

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
func (*QuickJSSandbox) SupportsSequenceDrains() bool { return true }

func (s *QuickJSSandbox) SupportsParallelCalls() bool { return s.ParallelCalls }
