package durable

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestNativeTaskPatchMatchesFullValidation(t *testing.T) {
	limits := DefaultLimits()
	limits.MaxWrites = 20_002
	def := taskDefinition(t, "test.patch-task", func(context.Context, TaskRecord, *TaskRuntime) error { return nil })
	execution, err := def.initial(nil, limits)
	if err != nil {
		t.Fatal(err)
	}
	base := initialState()
	base.HighWater = 3
	conv := Conversation{ID: 1}
	parent := Task{ID: 2, Conversation: 1, Kind: def.Kind(), Status: "pending", Checkpoint: JSON{}, Execution: &TaskExecution{Tag: nativeTaskTag, Native: execution}}
	child := parent
	child.ID, child.Owner = 3, 2
	base, err = prepare(base, commitRecord{Seq: 1, Writes: []Write{
		{Op: "create-conversation", Conversation: &conv},
		{Op: "put-task", Task: &parent},
		{Op: "put-task", Task: &child},
	}}, limits)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		change   func(*Task)
		reject   string
		fallback bool
	}{
		{name: "completed", change: func(task *Task) {
			task.Status = "done"
			task.Execution.Native.State = *taskDone(nil)
		}},
		{name: "new cancellation source", change: func(task *Task) {
			task.Status = "completing"
			task.Execution.Native.State = TaskState{Status: "completing", Outcome: &TaskOutcome{Status: "failed", Error: &TaskOutcomeError{Message: "broken"}}}
		}},
		{name: "invalid native state", change: func(task *Task) {
			task.Status = "done"
		}, reject: "status"},
		{name: "owner changed", change: func(task *Task) {
			task.Owner = 0
		}, fallback: true},
		{name: "retained limit", change: func(task *Task) {
			task.Execution.Native.Input = &TaskValue{Present: true, Value: strings.Repeat("x", 4096)}
		}, reject: "retained data limit"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			warm := base
			cache := *base.retained
			policy := limits
			if tc.name == "retained limit" {
				policy.MaxRetainedBytes = cache.total + 128
			}
			cache.native = newNativePatchIndex(base, policy)
			warm.retained = &cache
			cold := base
			cold.retained = nil
			changed, err := copyTask(base.Tasks[3], limits)
			if err != nil {
				t.Fatal(err)
			}
			tc.change(&changed)
			r := commitRecord{Seq: base.Seq + 1, Writes: []Write{{Op: "put-task", Task: &changed}}}
			if got := canPatchNativeTasks(warm, r.Writes, policy); got == tc.fallback {
				t.Fatalf("patch selection=%v, fallback=%v", got, tc.fallback)
			}
			got, ge := prepare(warm, r, policy)
			want, we := prepare(cold, r, policy)
			if tc.reject != "" {
				if ge == nil || we == nil || ge.Error() != we.Error() || !strings.Contains(ge.Error(), tc.reject) {
					t.Fatalf("patch error %v, full error %v, want %q", ge, we, tc.reject)
				}
				return
			}
			if ge != nil || we != nil || got.retained.total != want.retained.total {
				t.Fatalf("patch error %v, full error %v", ge, we)
			}
			if mayCancelOwnedTasks(got) != mayCancelOwnedTasks(want) {
				t.Fatal("patch and full validation disagree on cancellation sources")
			}
			scheduler := &taskScheduler{}
			if scheduler.hasOwnedWork(got, 2) != scheduler.hasOwnedWork(want, 2) || !scheduler.hasOwnedWork(base, 2) {
				t.Fatal("patch and full validation disagree on live owned work, or the base hold changed")
			}

			got.retained, want.retained = nil, nil
			if !reflect.DeepEqual(got, want) || base.Tasks[3].Status != "pending" || base.Tasks[3].Owner != 2 {
				t.Fatal("patch differs from full validation or mutated the base image")
			}
		})
	}
}
