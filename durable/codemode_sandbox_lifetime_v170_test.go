package durable_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rcarmo/go-ai/durable"
)

func TestPublicCodemodeV170SandboxClosedBeforeStart(t *testing.T) {
	sandbox, err := durable.NewQuickJSSandbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var acquired, started atomic.Int64
	sandbox.AcquireWorker = func() (func(), error) {
		acquired.Add(1)
		return func() {}, nil
	}
	sandbox.OnWorkerStarted = func(<-chan struct{}) error {
		started.Add(1)
		return nil
	}
	if err := sandbox.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	vm, err := sandbox.Start(ctx, `text("guest-ran"); return 1`, durable.CodemodeStart{})
	if err != nil {
		t.Fatal("closed Start must retain the async result envelope:", err)
	}
	defer vm.Close()
	event, err := vm.Next(ctx)
	if err != nil || event.Result == nil || event.Call != nil || event.Drain != nil {
		t.Fatalf("closed terminal event=%+v err=%v", event, err)
	}
	if event.Result.Error == "" || !strings.Contains(event.Result.Error, "closed") ||
		event.Result.HasValue || strings.Contains(event.Result.Output, "guest-ran") {
		t.Fatalf("closed result=%+v", event.Result)
	}
	if acquired.Load() != 0 || started.Load() != 0 {
		t.Fatalf("closed sandbox admitted work: acquired=%d started=%d", acquired.Load(), started.Load())
	}
}
