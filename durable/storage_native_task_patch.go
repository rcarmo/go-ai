package durable

import "maps"

// A large immutable image of definition-backed tasks can reuse its validated
// ownership topology when a phase replaces an existing record in place. The
// index is private, not part of SQLite or a public Snapshot.
const nativePatchShards = 64

type nativePatchIndex struct {
	limits        Limits
	ids           []ID
	parents       map[ID]ID
	cancelSources int
	undecided     int
	readyHolds    int
	// Only the touched shard is copied. The base sizes and graph stay immutable.
	changedSizes [nativePatchShards]map[ID]int
	liveBranches [nativePatchShards]map[ID]int
}

func nativePatchShard(id ID) int { return int(id % nativePatchShards) }

func nativeTaskUndecided(task Task) bool {
	return !terminalStatus(task.Status) && !taskHasDecidedOutcome(task)
}

func (cache *retainedSizes) recordSize(key retainedKey) int {
	if cache.native != nil && key.kind == "task" {
		if size := cache.native.changedSizes[nativePatchShard(key.id)][key.id]; size != 0 {
			return size
		}
	}
	return cache.records[key]
}

func (x *nativePatchIndex) branches(id ID) int { return x.liveBranches[nativePatchShard(id)][id] }

// A child contributes one live branch if its subtree is live. Propagate a
// change only when the child subtree changes between empty and non-empty.
func (x *nativePatchIndex) updateLiveness(s Snapshot, id ID, delta int) {
	if x.branches(id) != 0 {
		return
	}
	var owned [nativePatchShards]bool
	for parent := x.parents[id]; parent != 0; parent = x.parents[parent] {
		shard := nativePatchShard(parent)
		if !owned[shard] {
			x.liveBranches[shard] = maps.Clone(x.liveBranches[shard])
			if x.liveBranches[shard] == nil {
				x.liveBranches[shard] = make(map[ID]int)
			}
			owned[shard] = true
		}
		before := x.liveBranches[shard][parent]
		after := before + delta
		if after == 0 {
			delete(x.liveBranches[shard], parent)
		} else {
			x.liveBranches[shard][parent] = after
		}
		status := s.Tasks[parent].Status
		if status == "completing" {
			if before == 0 {
				x.readyHolds--
			}
			if after == 0 {
				x.readyHolds++
			}
		}
		if (before != 0 && after != 0) || !terminalStatus(status) {
			break
		}
	}
}

func ordinaryPatchTask(task Task) bool {
	return task.Execution != nil && task.Execution.Native != nil &&
		task.Kind != nestedToolKind && task.Kind != "pi.generation" && task.Kind != "pi.tool" && task.Kind != "pi.compaction"
}

func newNativePatchIndex(s Snapshot, l Limits) *nativePatchIndex {
	// These kinds validate task-specific data across tables. Retain the
	// normal full candidate validation whenever one of them is present.
	for _, doc := range s.Documents {
		switch doc.Kind {
		case codemodeStoreStartKind, codemodeStoreResultKind, codemodeRunKind, codemodeJournalKind:
			return nil
		}
	}
	index := &nativePatchIndex{limits: l, ids: ids(s.Tasks), parents: make(map[ID]ID)}
	for id, task := range s.Tasks {
		if !ordinaryPatchTask(task) {
			return nil
		}
		if taskCanCancelOwnedWork(task) {
			index.cancelSources++
		}
		if nativeTaskUndecided(task) {
			index.undecided++
		}
		if parent := effectiveTaskOwner(s, task); parent != 0 && !taskBackground(task) {
			index.parents[id] = parent
		}
	}
	live := make(map[ID]bool)
	for id, task := range s.Tasks {
		if terminalStatus(task.Status) {
			continue
		}
		for current := id; current != 0 && !live[current]; {
			live[current] = true
			parent := index.parents[current]
			if parent != 0 {
				shard := nativePatchShard(parent)
				if index.liveBranches[shard] == nil {
					index.liveBranches[shard] = make(map[ID]int)
				}
				index.liveBranches[shard][parent]++
			}
			current = parent
		}
	}
	for id, task := range s.Tasks {
		if task.Status == "completing" && index.branches(id) == 0 {
			index.readyHolds++
		}
	}
	return index
}

func canPatchNativeTasks(s Snapshot, writes []Write, l Limits) bool {
	if s.retained == nil || s.retained.native == nil || s.retained.native.limits != l || len(writes) != 1 {
		return false
	}
	write := writes[0]
	if write.Op != "put-task" || write.Task == nil || write.Conversation != nil || write.Entry != nil || write.Submission != nil || write.Document != nil || write.Delta != nil || write.Source != nil {
		return false
	}
	task := *write.Task
	old, ok := s.Tasks[task.ID]
	return ok && task.ID != 0 && uint64(task.ID) <= s.HighWater && ordinaryPatchTask(task) &&
		old.Kind == task.Kind && old.Conversation == task.Conversation && old.Owner == task.Owner &&
		taskBackground(old) == taskBackground(task) && task.Execution.Native.State.Status != "waiting"
}

func patchNativeTasks(s Snapshot, r commitRecord, l Limits) (Snapshot, error) {
	write := r.Writes[0]
	if _, err := encodeBounded(write, l, l.MaxRecordBytes); err != nil {
		return Snapshot{}, err
	}
	task, err := copyTask(*write.Task, l)
	if err != nil {
		return Snapshot{}, err
	}
	if err := validateTaskRecordMode(task, l, false); err != nil {
		return Snapshot{}, err
	}
	encoded, err := encodeBounded(task, l, l.MaxRecordBytes)
	if err != nil {
		return Snapshot{}, err
	}
	key := retainedKey{"task", task.ID}
	cache := *s.retained
	cache.total += int64(len(encoded) - cache.recordSize(key))
	if cache.total > l.MaxRetainedBytes {
		return Snapshot{}, reject("retained data limit")
	}
	index := *cache.native
	old := s.Tasks[task.ID]
	if taskCanCancelOwnedWork(old) {
		index.cancelSources--
	}
	if taskCanCancelOwnedWork(task) {
		index.cancelSources++
	}
	if nativeTaskUndecided(old) {
		index.undecided--
	}
	if nativeTaskUndecided(task) {
		index.undecided++
	}
	if index.branches(task.ID) == 0 {
		if old.Status == "completing" {
			index.readyHolds--
		}
		if task.Status == "completing" {
			index.readyHolds++
		}
	}
	if terminalStatus(old.Status) != terminalStatus(task.Status) {
		delta := 1
		if terminalStatus(task.Status) {
			delta = -1
		}
		index.updateLiveness(s, task.ID, delta)
	}
	shard := nativePatchShard(task.ID)
	index.changedSizes[shard] = maps.Clone(index.changedSizes[shard])
	if index.changedSizes[shard] == nil {
		index.changedSizes[shard] = make(map[ID]int)
	}
	index.changedSizes[shard][task.ID] = len(encoded)
	cache.native = &index
	next := candidateTables(s)
	next.Tasks[task.ID], next.Seq, next.retained = task, r.Seq, &cache
	return next, nil
}
