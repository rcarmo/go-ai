package durable

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// harness-sleep.test.ts:283–307 makes clock advancement wait for a report so
// a loaded machine cannot miss the fallback arm by reaching the due time early.
func TestV180SleepDeclinedForegroundTimerReportsOnce(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		var clock, resumed, attempts atomic.Int64
		clock.Store(1000)
		entered := make(chan *TaskRuntime, 2)
		def := sleepDefinition140(t, 1010, &resumed, entered, nil)
		type report struct {
			err  error
			info ReportInfo
		}
		reports := make(chan report, 16)
		h := taskTestHarnessOptions(t, b.store, Options{
			Now: clock.Load,
			SetTimer: func(_ func(), _ time.Duration, mode TimerOptions) func() {
				if !mode.Background {
					attempts.Add(1)
				}
				return nil
			},
			OnReportWithInfo: func(_ context.Context, err error, info ReportInfo) {
				reports <- report{err, info}
			},
		}, def)
		first := createPublicTask(t, h, def, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		second := createPublicTask(t, h, def, nil, TaskOptions{Ownership: TaskOwnership{Kind: "conversation"}})
		if err := h.Resume(bg); err != nil {
			t.Fatal(err)
		}
		got := watchReceive(t, reports)
		if got.err == nil || !strings.Contains(got.err.Error(), "declined a timer that paces work; using time.AfterFunc") ||
			got.info.Type != "host_error" || got.info.Callback != "setTimer" || attempts.Load() == 0 {
			t.Fatalf("foreground fallback report=%+v, arms=%d", got, attempts.Load())
		}
		awaitSleeping140(t, h, first)
		awaitSleeping140(t, h, second)
		if resumed.Load() != 0 {
			t.Fatal("an undued nap crossed the fixed clock")
		}
		clock.Store(2000)
		for _, id := range []ID{first, second} {
			result, err := h.WaitForTask(bg, id)
			if err != nil || result.State.Outcome == nil || result.State.Outcome.Status != "completed" {
				t.Fatalf("task %d did not finish via the fallback: %+v %v", id, result.State, err)
			}
		}
		if err := h.Close(bg); err != nil {
			t.Fatal(err)
		}
		if resumed.Load() != 2 || len(reports) != 0 {
			t.Fatalf("resumed=%d extra reports=%d", resumed.Load(), len(reports))
		}
	})
}
