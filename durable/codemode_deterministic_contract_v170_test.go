package durable_test

import (
	"context"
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
		try { await tools.echo({fail: true}); } catch (error) {
			text(error.message);
			return [found, error instanceof Error, error.message, error.name, error.structuredOutput];
		}
	`, durable.CodemodeStart{
		StartedAt: deterministicStartedAtV170, Seed: 1,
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
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: global, HasValue: true, Value: []string{"found"}}); err != nil {
		t.Fatal(err)
	}
	tool := callV170(t, vm, ctx)
	if tool.ID != 2 || tool.Global || tool.Name != "echo" {
		t.Fatalf("tool call=%+v", tool)
	}
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{
		Seq: 2, Call: tool, Error: "denied", Properties: durable.JSON{"structuredOutput": durable.JSON{"code": 7}},
	}); err != nil {
		t.Fatal(err)
	}
	result := terminalV170(t, vm, ctx)
	want := []any{[]any{"found"}, true, "denied", "Error", durable.JSON{"code": 7}}
	if !reflect.DeepEqual(jsonValueV170(t, result.Value), jsonValueV170(t, want)) || !strings.Contains(result.Output, "==> text 1/2 <==\ndenied") {
		t.Fatalf("caught rejection=%#v", result.Value)
	}
	if !reflect.DeepEqual(result.Calls, []durable.CodemodeCallStatus{{Name: "echo", Status: "error"}}) ||
		result.During == nil || *result.During != (durable.CodemodeWorkerDuring{Seq: 2, Issued: 2}) {
		t.Fatalf("terminal metadata=%+v", result)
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
	value := durable.JSON{"answer": 42}
	if err := vm.Deliver(ctx, durable.CodemodeDelivery{Seq: 1, Call: waiting, HasValue: true, Value: value}); err != nil {
		t.Fatal(err)
	}
	value["answer"] = 0
	result := terminalV170(t, vm, ctx)
	if !reflect.DeepEqual(jsonValueV170(t, result.Value), jsonValueV170(t, durable.JSON{"answer": 42})) {
		t.Fatalf("delivery ownership=%#v", result.Value)
	}
	if state := vm.(durable.CodemodeExecutionFinished); !state.Finished() {
		t.Fatal("terminal execution did not report finished")
	}
	if err := vm.Deliver(nil, durable.CodemodeDelivery{Value: make(chan int)}); err != nil {
		t.Fatal("finished delivery must no-op before DTO/context validation:", err)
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
