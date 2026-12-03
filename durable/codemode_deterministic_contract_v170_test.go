package durable_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rcarmo/go-ai/durable"
)

func terminalV170(t *testing.T, vm durable.CodemodeExecution, ctx context.Context) durable.CodemodeResult {
	t.Helper()
	event, err := vm.Next(ctx)
	if err != nil || event.Result == nil || event.Call != nil || event.Drain != nil {
		t.Fatalf("terminal event=%+v err=%v", event, err)
	}
	return *event.Result
}

func callV170(t *testing.T, vm durable.CodemodeExecution, ctx context.Context) durable.CodemodeCall {
	t.Helper()
	event, err := vm.Next(ctx)
	if err != nil || event.Call == nil || event.Result != nil || event.Drain != nil {
		t.Fatalf("call event=%+v err=%v", event, err)
	}
	return *event.Call
}

func TestPublicCodemodeV170GlobalDetailsAndRejectionProperties(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	vm, err := sandbox.Start(ctx, `
		const found = await search("x", 2);
		try { await tools.echo({fail: true}); } catch (error) { text(error.message); }
		return found;
	`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1, ParallelCalls: true, DrainAcknowledgements: true,
		Globals: []durable.CodemodeGlobalDescription{{Name: "search", Spread: true}},
		Tools:   []durable.CodemodeToolDescription{{Name: "echo", Identifier: "echo"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	global := callV170(t, vm, ctx)
	if global.ID != 1 || !global.Global || global.Name != "search" ||
		!reflect.DeepEqual(jsonValueV170(t, global.Arguments), jsonValueV170(t, durable.JSON{"args": []any{"x", 2}})) {
		t.Fatalf("global call=%+v", global)
	}
	initial := nextDeterministicV170(t, vm)
	if initial.Drain == nil || *initial.Drain != (durable.CodemodeDrain{DeliveryID: 0, Issued: 1}) {
		t.Fatalf("initial global drain=%+v", initial.Drain)
	}
	if err := vm.(durable.CodemodeDrainExecution).AcknowledgeDrain(ctx, *initial.Drain); err != nil {
		t.Fatal(err)
	}
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: global, HasValue: true, Value: []string{"found"}}); err != nil {
		t.Fatal(err)
	}
	tool := callV170(t, vm, ctx)
	if tool.ID != 2 || tool.Global || tool.Name != "echo" {
		t.Fatalf("tool call=%+v", tool)
	}
	idle := nextDeterministicV170(t, vm)
	if idle.Drain == nil || *idle.Drain != (durable.CodemodeDrain{DeliveryID: 1, Issued: 2}) {
		t.Fatalf("global idle drain=%+v", idle.Drain)
	}
	if err := vm.(durable.CodemodeDrainExecution).AcknowledgeDrain(ctx, *idle.Drain); err != nil {
		t.Fatal(err)
	}
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{Seq: 2, Call: tool, Error: "no"}); err != nil {
		t.Fatal(err)
	}
	finalDrain := nextDeterministicV170(t, vm)
	if finalDrain.Drain == nil || finalDrain.Drain.DeliveryID != 2 || finalDrain.Drain.Issued != 2 || !finalDrain.Drain.Final {
		t.Fatalf("global final drain=%+v", finalDrain.Drain)
	}
	if err := vm.(durable.CodemodeDrainExecution).AcknowledgeDrain(ctx, *finalDrain.Drain); err != nil {
		t.Fatal(err)
	}
	result := terminalV170(t, vm, ctx)
	if !result.HasValue || result.Error != "" ||
		!reflect.DeepEqual(jsonValueV170(t, result.Value), jsonValueV170(t, []string{"found"})) ||
		result.Output != "==> text 1/2 <==\nno\n==> text 2/2 <==\n[\"found\"]" {
		t.Fatalf("global projection=%#v output=%q hasValue=%v error=%q", result.Value, result.Output, result.HasValue, result.Error)
	}
	if !reflect.DeepEqual(result.Calls, []durable.CodemodeCallStatus{{Name: "echo", Status: "error"}}) ||
		result.During == nil || *result.During != (durable.CodemodeWorkerDuring{Seq: 2, Issued: 2}) {
		t.Fatalf("terminal metadata=%+v", result)
	}

	propertiesVM, err := sandbox.Start(ctx, `
		try { await tools.echo({fail: true}); } catch (error) {
			return [error instanceof Error, error.message, error.name, error.structuredOutput];
		}
	`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1,
		Tools: []durable.CodemodeToolDescription{{Name: "echo", Identifier: "echo"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer propertiesVM.Close()
	propertiesCall := callV170(t, propertiesVM, ctx)
	if err := propertiesVM.Deliver(ctx, durable.CodemodeDelivery{
		Seq: 1, Call: propertiesCall, Error: "denied", Properties: durable.JSON{"structuredOutput": durable.JSON{"code": 7}},
	}); err != nil {
		t.Fatal(err)
	}
	properties := terminalV170(t, propertiesVM, ctx)
	wantProperties := []any{true, "denied", "Error", durable.JSON{"code": 7}}
	if !properties.HasValue || properties.Error != "" ||
		!reflect.DeepEqual(jsonValueV170(t, properties.Value), jsonValueV170(t, wantProperties)) {
		t.Fatalf("caught rejection properties=%#v hasValue=%v error=%q", properties.Value, properties.HasValue, properties.Error)
	}
}

func TestPublicCodemodeV170DeliveryOwnershipAndToolNames(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	vm, err := sandbox.Start(ctx, `return await tools.wait({value: 1});`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1,
		Tools: []durable.CodemodeToolDescription{{Name: "wait", Identifier: "wait"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	waiting := callV170(t, vm, ctx)
	if state, ok := vm.(durable.CodemodeExecutionFinished); !ok || state.Finished() {
		t.Fatal("live execution reported finished")
	}
	wrong := waiting
	wrong.ID = 99
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: wrong, HasValue: true, Value: "wrong"}); err == nil {
		t.Fatal("delivery for a non-waiting call was admitted")
	}
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: waiting, HasValue: true, Value: make(chan int)}); err == nil {
		t.Fatal("non-JSON delivery was admitted")
	}
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: waiting, Error: "x", Properties: durable.JSON{"bad": math.NaN()}}); err == nil {
		t.Fatal("non-finite rejection properties were admitted")
	}
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: waiting, HasValue: true, Value: "fine"}); err != nil {
		t.Fatal(err)
	}
	result := terminalV170(t, vm, ctx)
	if result.Value != "fine" {
		t.Fatalf("delivery retry after serialization failure=%#v", result.Value)
	}
	if state := vm.(durable.CodemodeExecutionFinished); !state.Finished() {
		t.Fatal("terminal execution did not report finished")
	}
	//lint:ignore SA1012 This deliberately verifies that a finished execution no-ops before public nil-context/DTO validation.
	if err := vm.Deliver(nil, durable.CodemodeDelivery{Value: make(chan int)}); err != nil {
		t.Fatal("finished delivery must no-op before DTO/context validation:", err)
	}

	ownedVM, err := sandbox.Start(ctx, `return await tools.wait({});`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1,
		Tools: []durable.CodemodeToolDescription{{Name: "wait", Identifier: "wait"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ownedVM.Close()
	ownedCall := callV170(t, ownedVM, ctx)
	value := durable.JSON{"answer": 42}
	if err := ownedVM.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: ownedCall, HasValue: true, Value: value}); err != nil {
		t.Fatal(err)
	}
	value["answer"] = 0
	ownedResult := terminalV170(t, ownedVM, ctx)
	if !reflect.DeepEqual(jsonValueV170(t, ownedResult.Value), jsonValueV170(t, durable.JSON{"answer": 42})) {
		t.Fatalf("delivery ownership=%#v", ownedResult.Value)
	}

	propertyRetry, err := sandbox.Start(ctx, `return await tools.wait({});`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1,
		Tools: []durable.CodemodeToolDescription{{Name: "wait", Identifier: "wait"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer propertyRetry.Close()
	propertyCall := callV170(t, propertyRetry, ctx)
	if err := propertyRetry.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: propertyCall, Error: "x", Properties: durable.JSON{"bad": math.NaN()}}); err == nil {
		t.Fatal("invalid rejection properties were admitted")
	}
	if err := propertyRetry.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: propertyCall, HasValue: true, Value: 1}); err != nil {
		t.Fatal(err)
	}
	propertyResult := terminalV170(t, propertyRetry, ctx)
	if propertyResult.Value != json.Number("1") {
		t.Fatalf("rejection-property retry value=%#v", propertyResult.Value)
	}

	pending, err := sandbox.Start(ctx, `await Promise.all([tools.wait({n: 1}), tools.wait({n: 2})]);`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1, ParallelCalls: true,
		Tools: []durable.CodemodeToolDescription{{Name: "wait", Identifier: "wait"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pending.Close()
	pendingOne := callV170(t, pending, ctx)
	pendingTwo := callV170(t, pending, ctx)
	if err := pending.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: pendingOne, HasValue: true, Value: nil}); err != nil {
		t.Fatal(err)
	}
	if err := pending.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: pendingTwo, HasValue: true, Value: nil}); err == nil {
		t.Fatal("used result number was accepted while a second call was pending")
	}
	if err := pending.Deliver(ctx, durable.CodemodeDelivery{Seq: 0, Call: pendingTwo, HasValue: true, Value: nil}); err == nil {
		t.Fatal("zero result number was accepted while a second call was pending")
	}
	if err := pending.Deliver(ctx, durable.CodemodeDelivery{Seq: 2, Call: pendingTwo, HasValue: true, Value: nil}); err != nil {
		t.Fatal(err)
	}
	pendingResult := terminalV170(t, pending, ctx)
	if pendingResult.Error != "" {
		t.Fatal(pendingResult)
	}

	aliasVM, err := sandbox.Start(ctx, `return [typeof tools.renamed, Object.keys(tools), ALL_TOOLS.map((tool) => tool.name)]`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1,
		Tools: []durable.CodemodeToolDescription{{Name: "my-tool", Identifier: "renamed"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer aliasVM.Close()
	alias := terminalV170(t, aliasVM, ctx)
	if !reflect.DeepEqual(jsonValueV170(t, alias.Value), jsonValueV170(t, []any{"function", []string{"renamed", "my-tool"}, []string{"renamed"}})) {
		t.Fatalf("tool names=%#v", alias.Value)
	}

	collisionVM, err := sandbox.Start(ctx, `return 1`, durable.CodemodeStart{
		Tools: []durable.CodemodeToolDescription{{Name: "a-b"}, {Name: "a_b"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer collisionVM.Close()
	collision := terminalV170(t, collisionVM, ctx)
	if collision.Error == "" {
		t.Fatalf("colliding script names accepted: %+v", collision)
	}
}

func TestPublicCodemodeV170TerminalPositionForSuccessAndThrow(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	immediate, err := sandbox.Start(ctx, `return 1`, durable.CodemodeStart{StartedAt: deterministicStartedAtV170, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer immediate.Close()
	initial := terminalV170(t, immediate, ctx)
	if initial.During == nil || *initial.During != (durable.CodemodeWorkerDuring{Seq: 0, Issued: 0}) {
		t.Fatalf("immediate terminal position=%+v", initial.During)
	}

	returned, err := sandbox.Start(ctx, `await tools.echo({n: 1}); return await tools.echo({n: 2});`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1,
		Tools: []durable.CodemodeToolDescription{{Name: "echo", Identifier: "echo"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer returned.Close()
	returnedOne := callV170(t, returned, ctx)
	deliverDeterministicV170(t, returned, 1, deterministicStartedAtV170+1000, returnedOne, nil)
	returnedTwo := callV170(t, returned, ctx)
	deliverDeterministicV170(t, returned, 2, deterministicStartedAtV170+2000, returnedTwo, 2)
	returnedResult := terminalV170(t, returned, ctx)
	if returnedResult.Value != json.Number("2") || returnedResult.During == nil ||
		*returnedResult.During != (durable.CodemodeWorkerDuring{Seq: 2, Issued: 2}) {
		t.Fatalf("returned terminal position=%+v", returnedResult)
	}

	vm, err := sandbox.Start(ctx, `
		await tools.echo({n: 1});
		await Promise.all([tools.echo({n: 2}), tools.echo({n: 3})]);
		throw new Error("x");
	`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1, ParallelCalls: true,
		Tools: []durable.CodemodeToolDescription{{Name: "echo", Identifier: "echo"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	one := callV170(t, vm, ctx)
	deliverDeterministicV170(t, vm, 1, deterministicStartedAtV170+1000, one, nil)
	two := callV170(t, vm, ctx)
	three := callV170(t, vm, ctx)
	deliverDeterministicV170(t, vm, 3, deterministicStartedAtV170+3000, two, nil)
	deliverDeterministicV170(t, vm, 2, deterministicStartedAtV170+2000, three, nil)
	failed := terminalV170(t, vm, ctx)
	if !strings.Contains(failed.Output, "Error: x") || failed.During == nil ||
		*failed.During != (durable.CodemodeWorkerDuring{Seq: 3, Issued: 3}) ||
		len(failed.Calls) != 3 {
		t.Fatalf("thrown terminal result=%+v", failed)
	}
}

func TestPublicCodemodeV170AbortPreservesDecidedOutcome(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	parent, abort := context.WithCancelCause(context.Background())
	vm, err := sandbox.Start(parent, `
		try { await tools.wait({}); } catch { text("caught"); }
		text("after");
	`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1,
		Tools: []durable.CodemodeToolDescription{{Name: "wait", Identifier: "wait"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	waiting := callV170(t, vm, ctx)
	abort(errors.New("diverged"))
	result := terminalV170(t, vm, ctx)
	if !strings.Contains(result.Error, "diverged") || strings.Contains(result.Output, "caught") || strings.Contains(result.Output, "after") ||
		!reflect.DeepEqual(result.Calls, []durable.CodemodeCallStatus{{Name: "wait", Status: "cancelled"}}) {
		t.Fatalf("abort result=%+v", result)
	}
	if result.During == nil || *result.During != (durable.CodemodeWorkerDuring{Seq: 0, Issued: 1}) {
		t.Fatalf("abort position=%+v", result.During)
	}
	if err := vm.Deliver(context.Background(), durable.CodemodeDelivery{Seq: 1, Call: waiting, HasValue: true, Value: nil}); err != nil {
		t.Fatal("late abort delivery:", err)
	}
}
