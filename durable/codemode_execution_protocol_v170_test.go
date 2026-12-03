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

type heldTerminalRemoteV170 struct {
	published chan struct{}
	release   chan struct{}
	trailing  error
}

func (r heldTerminalRemoteV170) Execute(ctx context.Context, _ string, _ CodemodeStart, exchange func(context.Context, CodemodeEvent) (CodemodeRemoteReply, error), _ func(context.Context) (CodemodeDelivery, error)) error {
	if _, err := exchange(ctx, CodemodeEvent{Result: &CodemodeResult{Error: "terminal"}}); err != nil {
		return err
	}
	close(r.published)
	<-r.release
	return r.trailing
}

func TestCodemodeV170RemoteFinishedWaitsForTransportReturn(t *testing.T) {
	for _, trailing := range []error{nil, errors.New("transport failed after result")} {
		name := "accepted"
		if trailing != nil {
			name = "trailing-failure"
		}
		t.Run(name, func(t *testing.T) {
			published, release := make(chan struct{}), make(chan struct{})
			sandbox := &RemoteCodemodeSandbox{Remote: heldTerminalRemoteV170{published: published, release: release, trailing: trailing}, Identity: "held-terminal-v170"}
			vm, err := sandbox.Start(context.Background(), "", CodemodeStart{})
			if err != nil {
				t.Fatal(err)
			}
			defer vm.Close()
			select {
			case <-published:
			case <-time.After(3 * time.Second):
				t.Fatal("transport did not publish result")
			}
			state := vm.(CodemodeExecutionFinished)
			if state.Finished() {
				close(release)
				t.Fatal("execution finished before transport acceptance")
			}
			if err := vm.Deliver(context.Background(), CodemodeDelivery{Seq: 1, Call: CodemodeCall{ID: 1, Name: "late", Arguments: JSON{}}, HasValue: true, Value: nil}); err == nil {
				close(release)
				t.Fatal("delivery was silently ignored while transport remained unaccepted")
			}
			close(release)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			event, err := vm.Next(ctx)
			if trailing == nil {
				if err != nil || event.Result == nil || event.Result.Error != "terminal" {
					t.Fatalf("accepted terminal=%+v err=%v", event, err)
				}
			} else if !errors.Is(err, trailing) {
				t.Fatalf("trailing failure=%v", err)
			}
			if !state.Finished() {
				t.Fatal("finished remained false after transport terminal publication")
			}
			started := time.Now()
			if _, err := vm.Next(ctx); err == nil {
				t.Fatal("Next accepted a stale event after terminal completion")
			} else if errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 100*time.Millisecond {
				t.Fatal("healthy duplicate Next waited for deadline:", err)
			}
		})
	}
}

type cancelJoinRemoteV170 struct {
	cancelled chan struct{}
	release   chan struct{}
	joined    chan struct{}
}

func (r cancelJoinRemoteV170) Execute(ctx context.Context, _ string, _ CodemodeStart, _ func(context.Context, CodemodeEvent) (CodemodeRemoteReply, error), _ func(context.Context) (CodemodeDelivery, error)) error {
	<-ctx.Done()
	close(r.cancelled)
	<-r.release
	close(r.joined)
	return ctx.Err()
}

func TestCodemodeV170RemoteNextPreservesJoinedCancelCause(t *testing.T) {
	for _, hostClose := range []bool{false, true} {
		name := "caller-cancel"
		if hostClose {
			name = "host-close"
		}
		t.Run(name, func(t *testing.T) {
			remote := cancelJoinRemoteV170{cancelled: make(chan struct{}), release: make(chan struct{}), joined: make(chan struct{})}
			sandbox := &RemoteCodemodeSandbox{Remote: remote, Identity: "cancel-join-v170"}
			parent, cancel := context.WithCancel(context.Background())
			vm, err := sandbox.Start(parent, "", CodemodeStart{})
			if err != nil {
				t.Fatal(err)
			}
			defer vm.Close()
			if hostClose {
				closed := make(chan error, 1)
				go func() { closed <- vm.Close() }()
				<-remote.cancelled
				close(remote.release)
				<-remote.joined
				if err := <-closed; err != nil {
					t.Fatal(err)
				}
				if _, err := vm.Next(context.Background()); !errors.Is(err, errCodemodeHostCutoff) {
					t.Fatalf("host close cause=%v", err)
				}
				cancel()
				return
			}
			cancel()
			<-remote.cancelled
			close(remote.release)
			<-remote.joined
			if _, err := vm.Next(context.Background()); !errors.Is(err, context.Canceled) {
				t.Fatalf("caller cancellation cause=%v", err)
			}
		})
	}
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
