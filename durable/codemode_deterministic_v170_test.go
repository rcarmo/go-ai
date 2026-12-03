package durable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rcarmo/go-ai/durable"
)

const deterministicStartedAtV170 int64 = 1768471200000

func startDeterministicV170(t *testing.T, sandbox *durable.QuickJSSandbox, source string, seed uint64) durable.CodemodeExecution {
	return startDeterministicAtV170(t, sandbox, source, seed, deterministicStartedAtV170)
}

func startDeterministicAtV170(t *testing.T, sandbox *durable.QuickJSSandbox, source string, seed uint64, startedAt int64) durable.CodemodeExecution {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	vm, err := sandbox.Start(ctx, source, durable.CodemodeStart{
		StartedAt:     startedAt,
		Seed:          seed,
		ParallelCalls: true,
		Tools: []durable.CodemodeToolDescription{
			{Name: "echo", Identifier: "echo"},
			{Name: "wait", Identifier: "wait"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := vm.Close(); err != nil {
			t.Errorf("close deterministic execution: %v", err)
		}
	})
	return vm
}

func nextDeterministicV170(t *testing.T, vm durable.CodemodeExecution) durable.CodemodeEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	event, err := vm.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func deliverDeterministicV170(t *testing.T, vm durable.CodemodeExecution, seq int, now int64, call durable.CodemodeCall, value any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{
		Seq: seq, Now: now, Call: call, HasValue: true, Value: value,
	}); err != nil {
		t.Fatal(err)
	}
}

func resultDeterministicV170(t *testing.T, event durable.CodemodeEvent) durable.CodemodeResult {
	t.Helper()
	if event.Result == nil || event.Result.Error != "" {
		t.Fatalf("unexpected result event: %+v", event)
	}
	return *event.Result
}

func jsonValueV170(t *testing.T, value any) any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestPublicCodemodeV170DeterministicSeedAndClockBoundaries(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())

	const source = `
		const initial = [Date.now(), performance.now(), Math.random(), Math.random(), new Date().toISOString()];
		const answered = await tools.echo({value: initial});
		return [initial, Date.now(), performance.now(), Math.random(), answered];
	`
	first := startDeterministicV170(t, sandbox, source, 1)
	callEvent := nextDeterministicV170(t, first)
	if callEvent.Call == nil {
		t.Fatalf("missing first call: %+v", callEvent)
	}
	call := *callEvent.Call
	got, ok := jsonValueV170(t, call.Arguments["value"]).([]any)
	if !ok || len(got) != 5 {
		t.Fatalf("initial deterministic values: %#v", call.Arguments["value"])
	}
	if got[0] != json.Number("1768471200000") || got[1] != json.Number("0") ||
		got[2] != json.Number("0.34227450605335275") || got[4] != "2026-01-15T10:00:00.000Z" {
		t.Fatalf("initial deterministic values: %#v", got)
	}

	deliverDeterministicV170(t, first, 1, deterministicStartedAtV170+1000, call, "ok")
	result := resultDeterministicV170(t, nextDeterministicV170(t, first))
	values, ok := result.Value.([]any)
	if !ok || len(values) != 5 {
		t.Fatalf("unexpected result: %#v", result.Value)
	}
	if values[1] != json.Number("1768471201000") || values[2] != json.Number("1000") {
		t.Fatalf("delivery clock: %#v", values)
	}

	replay := startDeterministicV170(t, sandbox, source, 1)
	replayCallEvent := nextDeterministicV170(t, replay)
	if replayCallEvent.Call == nil || !reflect.DeepEqual(jsonValueV170(t, replayCallEvent.Call.Arguments), jsonValueV170(t, call.Arguments)) {
		t.Fatalf("replay call diverged: %+v %+v", call, replayCallEvent.Call)
	}
	deliverDeterministicV170(t, replay, 1, deterministicStartedAtV170+1000, *replayCallEvent.Call, "ok")
	replayResult := resultDeterministicV170(t, nextDeterministicV170(t, replay))
	if !reflect.DeepEqual(jsonValueV170(t, result.Value), jsonValueV170(t, replayResult.Value)) ||
		result.Output != replayResult.Output ||
		!reflect.DeepEqual(result.Calls, replayResult.Calls) ||
		!reflect.DeepEqual(result.During, replayResult.During) {
		t.Fatalf("replay result diverged: %#v %#v", result, replayResult)
	}

	later := startDeterministicAtV170(t, sandbox, source, 1, deterministicStartedAtV170+5000)
	laterCallEvent := nextDeterministicV170(t, later)
	if laterCallEvent.Call == nil {
		t.Fatalf("missing later-start call: %+v", laterCallEvent)
	}
	laterInitial, ok := jsonValueV170(t, laterCallEvent.Call.Arguments["value"]).([]any)
	if !ok || laterInitial[0] != json.Number("1768471205000") ||
		laterInitial[2] != got[2] || laterInitial[3] != got[3] {
		t.Fatalf("later start changed seed or retained clock: %#v", laterInitial)
	}
	deliverDeterministicV170(t, later, 1, deterministicStartedAtV170+6000, *laterCallEvent.Call, "ok")
	_ = resultDeterministicV170(t, nextDeterministicV170(t, later))

	reseeded := startDeterministicV170(t, sandbox, source, 2)
	reseededCallEvent := nextDeterministicV170(t, reseeded)
	if reseededCallEvent.Call == nil {
		t.Fatalf("missing reseeded call: %+v", reseededCallEvent)
	}
	reseededInitial, ok := jsonValueV170(t, reseededCallEvent.Call.Arguments["value"]).([]any)
	if !ok || reseededInitial[2] == got[2] {
		t.Fatalf("new seed retained random stream: %#v", reseededInitial)
	}
	deliverDeterministicV170(t, reseeded, 1, deterministicStartedAtV170+1000, *reseededCallEvent.Call, "ok")
	_ = resultDeterministicV170(t, nextDeterministicV170(t, reseeded))

	// A lagging host delivery is admitted; the VM clock never rewinds.
	lagging := startDeterministicV170(t, sandbox, `await tools.wait({}); return [Date.now(), performance.now()]`, 1)
	laggingCall := nextDeterministicV170(t, lagging)
	if laggingCall.Call == nil {
		t.Fatalf("missing lagging-clock call: %+v", laggingCall)
	}
	deliverDeterministicV170(t, lagging, 1, deterministicStartedAtV170-2000, *laggingCall.Call, "ok")
	laggingResult := resultDeterministicV170(t, nextDeterministicV170(t, lagging))
	if !reflect.DeepEqual(jsonValueV170(t, laggingResult.Value), jsonValueV170(t, []any{deterministicStartedAtV170, 0})) {
		t.Fatalf("lagging clock rewound: %#v", laggingResult.Value)
	}

	zero := startDeterministicV170(t, sandbox, `return [Math.random(), Math.random()]`, 0)
	zeroResult := resultDeterministicV170(t, nextDeterministicV170(t, zero))
	if !reflect.DeepEqual(jsonValueV170(t, zeroResult.Value), jsonValueV170(t, []float64{
		0.6711372530266764, 0.7258461452833667,
	})) {
		t.Fatalf("seed zero: %#v", zeroResult.Value)
	}
}

func TestPublicCodemodeV170DeterministicTextAndDrainBoundaries(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	sandbox.AcknowledgeDrains = true

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	vm, err := sandbox.Start(ctx, `
		const order = [];
		await Promise.all([
			tools.wait({value: "a"}).then(() => { order.push("a"); text(JSON.stringify([Date.now(), performance.now()])); }),
			tools.wait({value: "b"}).then(() => order.push("b")),
		]);
		return order;
	`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1, ParallelCalls: true, DrainAcknowledgements: true,
		Tools: []durable.CodemodeToolDescription{{Name: "wait", Identifier: "wait"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	drainExec := vm.(durable.CodemodeDrainExecution)

	first := nextDeterministicV170(t, vm)
	second := nextDeterministicV170(t, vm)
	if first.Call == nil || second.Call == nil {
		t.Fatalf("missing issued calls: %+v %+v", first, second)
	}
	initial := nextDeterministicV170(t, vm)
	if initial.Drain == nil || *initial.Drain != (durable.CodemodeDrain{DeliveryID: 0, Issued: 2}) {
		t.Fatalf("initial drain=%+v", initial.Drain)
	}
	if err := drainExec.AcknowledgeDrain(ctx, *initial.Drain); err != nil {
		t.Fatal(err)
	}

	// The a result arrives second in transport order but has delivery seq 2.
	// Its seq-1 sibling settles first and emits the only non-final idle drain.
	deliverDeterministicV170(t, vm, 2, deterministicStartedAtV170+2000, *first.Call, nil)
	deliverDeterministicV170(t, vm, 1, deterministicStartedAtV170+1000, *second.Call, nil)
	idle := nextDeterministicV170(t, vm)
	if idle.Drain == nil || *idle.Drain != (durable.CodemodeDrain{DeliveryID: 1, Issued: 2}) {
		t.Fatalf("idle drain=%+v", idle.Drain)
	}
	if err := drainExec.AcknowledgeDrain(ctx, *idle.Drain); err != nil {
		t.Fatal(err)
	}
	final := nextDeterministicV170(t, vm)
	if final.Drain == nil || final.Drain.DeliveryID != 2 || final.Drain.Issued != 2 || !final.Drain.Final {
		t.Fatalf("final drain=%+v", final.Drain)
	}
	if err := drainExec.AcknowledgeDrain(ctx, *final.Drain); err != nil {
		t.Fatal(err)
	}

	got := resultDeterministicV170(t, nextDeterministicV170(t, vm))
	if !reflect.DeepEqual(jsonValueV170(t, got.Value), jsonValueV170(t, []string{"b", "a"})) ||
		got.During == nil || *got.During != (durable.CodemodeWorkerDuring{Seq: 2, Issued: 2}) {
		t.Fatalf("terminal value/during=%#v", got)
	}
	if !strings.Contains(got.Output, "["+fmt.Sprint(deterministicStartedAtV170+2000)+",2000]") {
		t.Fatalf("guest text output missing processed clock: %q", got.Output)
	}
	if len(got.Calls) != 2 || got.Calls[0] != (durable.CodemodeCallStatus{Name: "wait", Status: "ok"}) ||
		got.Calls[1] != (durable.CodemodeCallStatus{Name: "wait", Status: "ok"}) {
		t.Fatalf("terminal calls=%+v", got.Calls)
	}
}

func TestPublicCodemodeV170DeterministicIssuedCallBatches(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	vm, err := sandbox.Start(ctx, `
		await tools.echo({n: 1});
		await Promise.all([tools.echo({n: 2}), tools.echo({n: 3})]);
	`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1, ParallelCalls: true, DrainAcknowledgements: true,
		Tools: []durable.CodemodeToolDescription{{Name: "echo", Identifier: "echo"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	ack := vm.(durable.CodemodeDrainExecution)
	first := callV170(t, vm, ctx)
	initial := nextDeterministicV170(t, vm)
	if first.ID != 1 || first.Global || first.Name != "echo" || first.Arguments["n"] != json.Number("1") ||
		initial.Drain == nil || *initial.Drain != (durable.CodemodeDrain{DeliveryID: 0, Issued: 1}) {
		t.Fatalf("first batch call/drain=%+v %+v", first, initial.Drain)
	}
	if err := ack.AcknowledgeDrain(ctx, *initial.Drain); err != nil {
		t.Fatal(err)
	}
	deliverDeterministicV170(t, vm, 1, deterministicStartedAtV170+1000, first, nil)
	second := callV170(t, vm, ctx)
	third := callV170(t, vm, ctx)
	issued := nextDeterministicV170(t, vm)
	if second.ID != 2 || third.ID != 3 || second.Name != "echo" || third.Name != "echo" ||
		second.Arguments["n"] != json.Number("2") || third.Arguments["n"] != json.Number("3") ||
		issued.Drain == nil || *issued.Drain != (durable.CodemodeDrain{DeliveryID: 1, Issued: 3}) {
		t.Fatalf("second batch calls/drain=%+v %+v %+v", second, third, issued.Drain)
	}
	if err := ack.AcknowledgeDrain(ctx, *issued.Drain); err != nil {
		t.Fatal(err)
	}

	// Deliver result 3 first; the VM must buffer it until result 2.
	deliverDeterministicV170(t, vm, 3, deterministicStartedAtV170+3000, second, nil)
	deliverDeterministicV170(t, vm, 2, deterministicStartedAtV170+2000, third, nil)
	middle := nextDeterministicV170(t, vm)
	if middle.Drain == nil || *middle.Drain != (durable.CodemodeDrain{DeliveryID: 2, Issued: 3}) {
		t.Fatalf("middle drain=%+v", middle.Drain)
	}
	if err := ack.AcknowledgeDrain(ctx, *middle.Drain); err != nil {
		t.Fatal(err)
	}
	final := nextDeterministicV170(t, vm)
	if final.Drain == nil || *final.Drain != (durable.CodemodeDrain{DeliveryID: 3, Issued: 3, Final: true}) {
		t.Fatalf("final drain=%+v", final.Drain)
	}
	if err := ack.AcknowledgeDrain(ctx, *final.Drain); err != nil {
		t.Fatal(err)
	}
	result := resultDeterministicV170(t, nextDeterministicV170(t, vm))
	if result.During == nil || *result.During != (durable.CodemodeWorkerDuring{Seq: 3, Issued: 3}) {
		t.Fatalf("terminal position=%+v", result.During)
	}
}

func TestPublicCodemodeV170DeterministicCallOrderBoundaries(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())

	vm := startDeterministicV170(t, sandbox, `
		const order = [];
		await Promise.all([
			tools.wait({value: "a"}).then(() => order.push("a")),
			tools.wait({value: "b"}).then(() => order.push("b")),
		]);
		return order;
	`, 1)
	first := nextDeterministicV170(t, vm)
	second := nextDeterministicV170(t, vm)
	if first.Call == nil || second.Call == nil {
		t.Fatalf("missing issued calls: %+v %+v", first, second)
	}
	if first.Call.Arguments["value"] != "a" || second.Call.Arguments["value"] != "b" {
		t.Fatalf("unexpected call order: %+v %+v", first.Call, second.Call)
	}

	// b is delivery 1 and a is delivery 2. Deliver seq 2 first: admission is
	// independent of transport arrival, then the VM applies both in seq order.
	deliverDeterministicV170(t, vm, 2, deterministicStartedAtV170+2000, *first.Call, nil)
	deliverDeterministicV170(t, vm, 1, deterministicStartedAtV170+1000, *second.Call, nil)
	result := resultDeterministicV170(t, nextDeterministicV170(t, vm))
	if !reflect.DeepEqual(jsonValueV170(t, result.Value), jsonValueV170(t, []string{"b", "a"})) {
		t.Fatalf("application order: %#v", result.Value)
	}
}
