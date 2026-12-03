package durable

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestCodemodeV170NextKeepsQueuedEventBeforeResult(t *testing.T) {
	for i := 0; i < 100; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		execution := &quickjsExecution{
			ctx: ctx, cancel: cancel, events: make(chan CodemodeEvent, 1), terminal: make(chan CodemodeResult, 1), done: make(chan struct{}),
		}
		call := CodemodeCall{ID: 1, Name: "leaf", Arguments: JSON{}}
		execution.events <- CodemodeEvent{Call: &call}
		execution.finished.Store(true)
		execution.terminal <- CodemodeResult{HasValue: true, Value: "done"}
		close(execution.done)
		first, err := execution.Next(context.Background())
		if err != nil || first.Call == nil || first.Result != nil {
			t.Fatalf("iteration %d first=%+v err=%v", i, first, err)
		}
		second, err := execution.Next(context.Background())
		if err != nil || second.Result == nil || second.Result.Value != "done" || second.Call != nil {
			t.Fatalf("iteration %d second=%+v err=%v", i, second, err)
		}
		if _, err := execution.Next(context.Background()); err == nil {
			t.Fatalf("iteration %d stale event accepted after result", i)
		}
		cancel()
	}
}

func TestCodemodeV170FinishedRejectsLatePublication(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	execution := &quickjsExecution{ctx: ctx, cancel: cancel, events: make(chan CodemodeEvent, 1), terminal: make(chan CodemodeResult, 1), done: make(chan struct{})}
	execution.finished.Store(true)
	if err := execution.publish(context.Background(), CodemodeEvent{Call: &CodemodeCall{ID: 1}}); err == nil {
		t.Fatal("stale post-result call was admitted")
	}
	select {
	case event := <-execution.events:
		t.Fatalf("stale event published: %+v", event)
	default:
	}
}

func TestCodemodeV170NextDeadlineWhileAcquireHookIsHeld(t *testing.T) {
	sandbox, err := NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	entered := make(chan struct{})
	release := make(chan struct{})
	var starts atomic.Int64
	sandbox.AcquireWorker = func() (func(), error) {
		close(entered)
		<-release
		return func() {}, nil
	}
	sandbox.OnWorkerStarted = func(<-chan struct{}) error {
		starts.Add(1)
		return nil
	}
	parent, cancel := context.WithCancel(context.Background())
	vm, err := sandbox.Start(parent, `return 1`, CodemodeStart{})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("acquire hook was not entered")
	}
	cancel()
	ctx, stop := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer stop()
	_, err = vm.Next(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatalf("Next ignored its deadline under held cancellation: %v", err)
	}
	if starts.Load() != 0 {
		close(release)
		t.Fatal("held acquire hook started a VM")
	}
	close(release)
}

func TestCodemodeV170NextDeadlineWhileStartHookIsHeld(t *testing.T) {
	sandbox, err := NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close(context.Background())
	entered := make(chan struct{})
	release := make(chan struct{})
	sandbox.OnWorkerStarted = func(<-chan struct{}) error {
		close(entered)
		<-release
		return nil
	}
	parent, cancel := context.WithCancel(context.Background())
	vm, err := sandbox.Start(parent, `return 1`, CodemodeStart{})
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("start hook was not entered")
	}
	cancel()
	ctx, stop := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer stop()
	if _, err = vm.Next(ctx); !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatalf("Next ignored its deadline under held start hook: %v", err)
	}
	close(release)
}
