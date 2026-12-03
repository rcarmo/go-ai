package durable

import "context"

// OwnedTasks returns detached direct live children ordered by ID. Background
// children are included; deeper descendants and terminal tasks are excluded.
func (r *TaskRuntime) OwnedTasks(ctx context.Context) ([]TaskRecord, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	out := []TaskRecord{}
	err := r.harness.session.readTasks(ctx, func(state Snapshot) error {
		if err := r.check(); err != nil {
			return err
		}
		for _, id := range ids(state.Tasks) {
			task := state.Tasks[id]
			if task.Owner != r.taskID || terminalStatus(task.Status) {
				continue
			}
			record, err := CanonicalTask(task, r.harness.session.limits)
			if err != nil {
				return err
			}
			out = append(out, record)
		}
		return nil
	})
	return out, err
}

// AbortOwned marks a direct child and joins its actual terminal settlement.
// It uses invocation-bound waiting/capacity checks and cannot acquire authority
// over an unrelated task merely by knowing its ID.
func (r *TaskRuntime) AbortOwned(ctx context.Context, id ID) error {
	return r.abortOwned(ctx, []ID{id}, false)
}

// abortOwnedNested is the settlement-only cleanup boundary for canonical
// tool tasks. It marks the complete direct nested set in bounded
// invocation-bound commits, then joins each genuine terminal outcome without
// holding the Session line. Existing restart marks remain authoritative.
func (r *TaskRuntime) abortOwnedNested(ctx context.Context, ids []ID) error {
	return r.abortOwned(ctx, ids, true)
}

func (r *TaskRuntime) abortOwned(ctx context.Context, ids []ID, nestedOnly bool) error {
	if err := r.check(); err != nil {
		return err
	}
	if ctx == nil {
		return reject("nil owned abort context")
	}
	linked, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.context, cancel)
	defer func() { stop(); cancel() }()
	unique := make([]ID, 0, len(ids))
	seen := make(map[ID]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	// Keep each mark in its own bounded commit, as runtime.abortOwned does, but
	// finish every mark before the first invocation-bound wait begins.
	for _, id := range unique {
		_, err := r.harness.session.invocationCommit(linked, r.taskID, func(tx *Tx) error {
			if err := r.check(); err != nil {
				return err
			}
			task, ok := tx.state.Tasks[id]
			if !ok || task.Owner != r.taskID {
				return reject("task is not directly owned")
			}
			if terminalStatus(task.Status) {
				return nil
			}
			if nestedOnly && (task.Kind != "pi.tool" || task.Execution == nil || task.Execution.Native == nil || task.Execution.Native.Input == nil || generationObject(task.Execution.Native.Input.Value)["kind"] != "nested") {
				return reject("task is not a directly owned nested tool")
			}
			if task.Execution == nil && task.Kind != "pi.generation" && task.Kind != "pi.tool" {
				return reject("legacy task has no abort adapter")
			}
			if task.AbortReason == "restart" && taskAborted(task) {
				if settled, err := r.harness.scheduler.orphanBlockedAbort(tx, task); settled || err != nil {
					return err
				}
				return nil
			}
			task = markTask(task)
			if settled, err := r.harness.scheduler.orphanBlockedAbort(tx, task); settled || err != nil {
				return err
			}
			return tx.stage(Write{Op: "put-task", Task: &task})
		})
		if err != nil {
			return err
		}
	}
	for _, id := range unique {
		if _, err := r.WaitForTask(linked, id); err != nil {
			return err
		}
	}
	return nil
}
