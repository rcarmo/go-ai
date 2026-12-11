package durable

import "reflect"

// A large sequence of creates can resolve its owners from this overlay instead
// of reconstructing and validating the entire candidate after each addition.
// A mixed transaction falls back to the regular path; final preparation always
// validates the same Write records, including cross-table identity and cycles.
type newTaskBatch struct {
	seq                        uint64
	tasks                      map[ID]*Task
	bytes, nodes               int
	wrapperBytes, wrapperNodes int
	records                    int
	retained                   int64
}

func (t *Tx) canStageNewTasks() bool {
	if t.limits.MaxWrites <= 1024 || t.state.retained == nil || len(t.taskCandidates) != 0 ||
		t.session != nil && len(t.session.heldDocuments) != 0 {
		return false
	}
	return len(t.writes) == 0 || t.newTasks != nil && t.newTasks.seq == t.state.Seq && len(t.writes) == len(t.newTasks.tasks)
}

func (t *Tx) stageNewTask(write Write) error {
	l := t.limits
	if len(t.writes) >= l.MaxWrites {
		return reject("invalid write count")
	}
	if len(t.writes) >= l.MaxMembers {
		return reject("JSON container limit")
	}
	task := write.Task
	id := task.ID
	if id == 0 || uint64(id) > t.state.HighWater {
		return reject("unreserved ID")
	}
	base := t.state.retained
	for _, kind := range []string{"task", "conversation", "entry", "submission", "document"} {
		if base.records[retainedKey{kind, id}] != 0 {
			return reject("global ID collision or immutable record")
		}
	}
	if err := validateTaskRecordMode(*task, l, false); err != nil {
		return err
	}
	taskJSON, err := encodeBounded(*task, l, l.MaxRecordBytes)
	if err != nil {
		return err
	}
	batch := t.newTasks
	if len(t.writes) == 0 {
		batch = &newTaskBatch{seq: t.state.Seq, tasks: make(map[ID]*Task), records: len(base.records)}
		for _, size := range base.records {
			batch.retained += int64(size)
		}
		for _, sizes := range base.revisions {
			batch.records += len(sizes)
			for _, size := range sizes {
				batch.retained += int64(size)
			}
		}
	}
	if batch.tasks[id] != nil {
		return reject("global ID collision or immutable record")
	}
	if batch.records >= l.MaxRecords {
		return reject("live record limit")
	}
	if batch.retained+int64(len(taskJSON)) > l.MaxRetainedBytes {
		return reject("retained data limit")
	}
	// Use the full record depth for the new write. The wrapper's byte/node
	// charge is paid once, and each following write contributes a comma.
	record := commitRecord{Seq: t.state.Seq + 1, Writes: []Write{write}}
	payload, err := encodeBounded(record, l, l.MaxFramePayloadBytes)
	if err != nil {
		return err
	}
	budget := jsonBudget{l: l, active: map[uintptr]bool{}}
	if err := budget.walk(reflect.ValueOf(record), 1, false); err != nil {
		return err
	}
	bytes, nodes := len(payload), budget.nodes
	if len(t.writes) == 0 {
		record.Writes = []Write{}
		empty, err := encodeBounded(record, l, l.MaxFramePayloadBytes)
		if err != nil {
			return err
		}
		wrapper := jsonBudget{l: l, active: map[uintptr]bool{}}
		if err := wrapper.walk(reflect.ValueOf(record), 1, false); err != nil {
			return err
		}
		batch.wrapperBytes, batch.wrapperNodes = len(empty), wrapper.nodes
	} else {
		bytes += batch.bytes - batch.wrapperBytes + 1
		nodes += batch.nodes - batch.wrapperNodes
	}
	if bytes > l.MaxFramePayloadBytes {
		return reject("encoded JSON byte limit")
	}
	if nodes > l.MaxNodes {
		return reject("JSON node limit")
	}
	batch.bytes, batch.nodes = bytes, nodes
	batch.records++
	batch.retained += int64(len(taskJSON))
	batch.tasks[id] = task
	t.newTasks = batch
	t.writes = append(t.writes, write)
	t.stagedState, t.stagedWrites, t.publicationState = nil, nil, nil
	return nil
}
