package durable

import "context"

// canonicalStoredTask refuses legacy envelopes with no canonical input/version;
// Snapshot remains the explicit native-data inspection path for those records.
func canonicalStoredTask(task Task, limits Limits) (TaskRecord, error) {
	record, err := CanonicalTask(task, limits)
	if err != nil {
		return TaskRecord{}, err
	}
	if record.Version == 0 || record.Input == nil || !record.Input.Present {
		return TaskRecord{}, reject("legacy task has no canonical record")
	}
	return record, nil
}

// Task returns a detached canonical record, or found=false for an unused ID.
func (c *storeCore) Task(ctx context.Context, id ID) (TaskRecord, bool, error) {
	if err := c.enter(ctx); err != nil {
		return TaskRecord{}, false, err
	}
	defer c.leave()
	if err := checkReadIDs(id); err != nil {
		return TaskRecord{}, false, err
	}
	task, ok := c.state.Tasks[id]
	if !ok {
		return TaskRecord{}, false, nil
	}
	record, err := canonicalStoredTask(task, c.limits)
	return record, true, err
}

func (s *Session) Task(ctx context.Context, id ID) (record TaskRecord, found bool, err error) {
	if err = s.enter(ctx); err != nil {
		return
	}
	outcome := s.jobOutcome
	defer func() {
		s.leave()
		err = s.deliveredError(outcome, err)
		if err != nil {
			record = TaskRecord{}
			found = false
		}
	}()
	if err = checkReadIDs(id); err != nil {
		return
	}
	if err = s.touch(ctx, taskKey(id)); err != nil {
		return
	}
	if !s.hasAuthoritativeNativeReadImage() {
		return s.guardedStorage().Task(ctx, id)
	}
	var state Snapshot
	state, err = s.taskSnapshot(ctx)
	if err != nil {
		return
	}
	task, ok := state.Tasks[id]
	found = ok
	if !ok {
		if s.delegatedStorage {
			return s.guardedStorage().Task(ctx, id)
		}
		return
	}
	record, err = canonicalStoredTask(task, s.limits)
	return
}

func (t *Tx) Task(id ID) (TaskRecord, bool, error) {
	if err := t.enterTableRead("task", taskKey(id)); err != nil {
		return TaskRecord{}, false, err
	}
	defer t.leave()
	if err := checkReadIDs(id); err != nil {
		return TaskRecord{}, false, err
	}
	if t.session != nil && t.session.delegatedStorage {
		return t.session.guardedStorage().Task(t.ctx, id)
	}
	task, ok := t.state.Tasks[id]
	if !ok {
		if t.session != nil && t.session.delegatedStorage {
			// An absent local projection is not an authoritative negative read.
			// A delegated backend still owns uncached per-key errors and values.
			// The delegated backend owns uncached per-key errors while a writer
			// is still in flight. A cold lookup is read-only and must not wait on
			// the write gate, otherwise the later backend error cannot win first.
			return t.readColdTask(id)
		}
		return TaskRecord{}, false, nil
	}
	record, err := canonicalStoredTask(task, t.limits)
	return record, true, err
}

// The lookup is scoped to this transaction and to its adopted read image;
// misses never become a global negative cache. Detach present records again
// on return so separate reads of a memo cannot alias one another.
func (t *Tx) readColdTask(id ID) (TaskRecord, bool, error) {
	value, cached := t.coldTaskReads[id]
	if !cached {
		record, found, err := t.session.guardedStorage().Task(t.ctx, id)
		if err != nil {
			return TaskRecord{}, false, err
		}
		if found {
			owned, err := nativeTask(record, t.limits)
			if err != nil || owned.ID != id {
				return TaskRecord{}, false, t.session.backendResult(t.ctx, ErrCorrupt, false)
			}
			value = &owned
		}
		if t.coldTaskReads == nil {
			t.coldTaskReads = make(map[ID]*Task)
		}
		t.coldTaskReads[id] = value
	}
	if value == nil {
		return TaskRecord{}, false, nil
	}
	record, err := canonicalStoredTask(*value, t.limits)
	return record, true, err
}

// Conversation returns the original immutable-identity record by global ID.
func (c *storeCore) Conversation(ctx context.Context, id ID) (Conversation, bool, error) {
	if err := c.enter(ctx); err != nil {
		return Conversation{}, false, err
	}
	defer c.leave()
	if err := checkReadIDs(id); err != nil {
		return Conversation{}, false, err
	}
	record, found := c.state.Conversations[id]
	return record, found, nil
}

// Entry implements Storage.entry(id) and Storage.entry(conversationId, id).
func (c *storeCore) Entry(ctx context.Context, ids ...ID) (StoredEntry, bool, error) {
	if err := c.enter(ctx); err != nil {
		return StoredEntry{}, false, err
	}
	defer c.leave()
	return lookupStoredEntry(c.state, c.limits, ids)
}
func lookupStoredEntry(state Snapshot, limits Limits, ids []ID) (StoredEntry, bool, error) {
	if len(ids) != 1 && len(ids) != 2 {
		return StoredEntry{}, false, storageRequest("Storage.entry() requires an entry ID")
	}
	if err := checkReadIDs(ids...); err != nil {
		return StoredEntry{}, false, err
	}
	id := ids[len(ids)-1]
	if len(ids) == 2 {
		if _, found := state.Conversations[ids[0]]; !found {
			return StoredEntry{}, false, storageRequest("Unknown conversation: " + idText(ids[0]))
		}
		if !entryVisible(state, ids[0], id) {
			return StoredEntry{}, false, nil
		}
	}
	record, found := state.Entries[id]
	if !found {
		return StoredEntry{}, false, nil
	}
	sequence := record.Seq
	owned, err := copyEntry(record, limits)
	if err != nil {
		return StoredEntry{}, false, err
	}
	owned.Seq, owned.Position = 0, 0
	owned, err = exposeEntryDiagnostics(owned)
	if err != nil {
		return StoredEntry{}, false, err
	}
	return StoredEntry{Entry: owned, CommitSeq: sequence}, true, nil
}

func (s *Session) Conversation(ctx context.Context, id ID) (record Conversation, found bool, err error) {
	if err = s.enter(ctx); err != nil {
		return
	}
	outcome := s.jobOutcome
	defer func() {
		s.leave()
		err = s.deliveredError(outcome, err)
		if err != nil {
			record = Conversation{}
			found = false
		}
	}()
	if err = checkReadIDs(id); err != nil {
		return
	}
	if err = s.touch(ctx, conversationKey(id)); err != nil {
		return
	}
	if !s.hasAuthoritativeNativeReadImage() {
		return s.guardedStorage().Conversation(ctx, id)
	}
	state, e := s.taskSnapshot(ctx)
	if e != nil {
		err = e
		return
	}
	record, found = state.Conversations[id]
	if !found && s.delegatedStorage {
		return s.guardedStorage().Conversation(ctx, id)
	}
	return
}
func (s *Session) Entry(ctx context.Context, ids ...ID) (record StoredEntry, found bool, err error) {
	if err = s.enter(ctx); err != nil {
		return
	}
	outcome := s.jobOutcome
	defer func() {
		s.leave()
		err = s.deliveredError(outcome, err)
		if err != nil {
			record = StoredEntry{}
			found = false
		}
	}()
	if len(ids) != 1 && len(ids) != 2 {
		return StoredEntry{}, false, storageRequest("Storage.entry() requires an entry ID")
	}
	if err = checkReadIDs(ids...); err != nil {
		return
	}
	if len(ids) == 2 {
		if err = s.touch(ctx, conversationKey(ids[0])); err != nil {
			return
		}
	}
	if err = s.touch(ctx, entryKey(ids[len(ids)-1])); err != nil {
		return
	}
	if s.delegatedStorage || !s.hasAuthoritativeNativeReadImage() {
		return s.guardedStorage().Entry(ctx, ids...)
	}
	state, e := s.taskSnapshot(ctx)
	if e != nil {
		err = e
		return
	}
	return lookupStoredEntry(state, s.limits, ids)
}

func (t *Tx) Conversation(id ID) (Conversation, bool, error) {
	if err := t.enterTableRead("conversation", conversationKey(id)); err != nil {
		return Conversation{}, false, err
	}
	defer t.leave()
	if err := checkReadIDs(id); err != nil {
		return Conversation{}, false, err
	}
	if t.session != nil && t.session.delegatedStorage {
		return t.session.guardedStorage().Conversation(t.ctx, id)
	}
	if t.session != nil && !t.session.hasAuthoritativeNativeReadImage() {
		return t.readColdConversation(id)
	}
	record, found := t.state.Conversations[id]
	if !found && t.session != nil && t.session.delegatedStorage {
		return t.readColdConversation(id)
	}
	return record, found, nil
}

func (t *Tx) readColdConversation(id ID) (Conversation, bool, error) {
	value, cached := t.coldConversationReads[id]
	if !cached {
		record, found, err := t.session.guardedStorage().Conversation(t.ctx, id)
		if err != nil {
			return Conversation{}, false, err
		}
		if found {
			value = &record
		}
		if t.coldConversationReads == nil {
			t.coldConversationReads = make(map[ID]*Conversation)
		}
		t.coldConversationReads[id] = value
	}
	if value == nil {
		return Conversation{}, false, nil
	}
	return *value, true, nil
}

func (t *Tx) Entry(id ID) (Entry, bool, error) {
	if err := t.enterTableRead("entry", entryKey(id)); err != nil {
		return Entry{}, false, err
	}
	defer t.leave()
	if storage := t.delegatedHistoryStorage(); storage != nil {
		stored, found, err := storage.Entry(t.ctx, id)
		return stored.Entry, found, err
	}
	stored, found, err := lookupStoredEntry(t.state, t.limits, []ID{id})
	return stored.Entry, found, err
}

// canonicalStoredSubmission exposes only source lifecycle fields. Private input
// payloads remain in snapshots; old incomplete envelopes are not invented into
// canonical records.
func canonicalStoredSubmission(sub Submission, limits Limits) (SubmissionRecord, error) {
	value, err := copyObject(sub.Value, limits)
	if err != nil {
		return SubmissionRecord{}, err
	}
	sub.Value = value
	record := publicSubmission(sub)
	if err := record.validateWire(); err != nil {
		return SubmissionRecord{}, err
	}
	return record, nil
}
func lookupSubmission(state Snapshot, limits Limits, id ID) (SubmissionRecord, bool, error) {
	if err := checkReadIDs(id); err != nil {
		return SubmissionRecord{}, false, err
	}
	sub, found := state.Submissions[id]
	if !found {
		return SubmissionRecord{}, false, nil
	}
	record, err := canonicalStoredSubmission(sub, limits)
	return record, err == nil, err
}
func lookupSubmissionByRequest(state Snapshot, limits Limits, conversation ID, request string) (SubmissionRecord, bool, error) {
	if err := checkReadIDs(conversation); err != nil {
		return SubmissionRecord{}, false, err
	}
	if len(request) > limits.MaxRequestIDBytes {
		return SubmissionRecord{}, false, storageRequest("invalid request ID")
	}
	// The pinned SQLite request index visits equal keys in rowid order. This is
	// deterministic even for raw duplicate keys; Harness admission deduplicates.
	var candidate ID
	for id, sub := range state.Submissions {
		if sub.Conversation == conversation && sub.hasRequestID() && sub.RequestID == request && (candidate == 0 || id < candidate) {
			candidate = id
		}
	}
	if candidate == 0 {
		return SubmissionRecord{}, false, nil
	}
	return lookupSubmission(state, limits, candidate)
}
func (c *storeCore) Submission(ctx context.Context, id ID) (SubmissionRecord, bool, error) {
	if err := c.enter(ctx); err != nil {
		return SubmissionRecord{}, false, err
	}
	defer c.leave()
	return lookupSubmission(c.state, c.limits, id)
}
func (c *storeCore) SubmissionByRequest(ctx context.Context, conversation ID, request string) (SubmissionRecord, bool, error) {
	if err := c.enter(ctx); err != nil {
		return SubmissionRecord{}, false, err
	}
	defer c.leave()
	return lookupSubmissionByRequest(c.state, c.limits, conversation, request)
}
func (s *Session) Submission(ctx context.Context, id ID) (record SubmissionRecord, found bool, err error) {
	if err = s.enter(ctx); err != nil {
		return
	}
	outcome := s.jobOutcome
	defer func() {
		s.leave()
		err = s.deliveredError(outcome, err)
		if err != nil {
			record = SubmissionRecord{}
			found = false
		}
	}()
	if err = checkReadIDs(id); err != nil {
		return
	}
	if err = s.touch(ctx, submissionKey(id)); err != nil {
		return
	}
	if !s.hasAuthoritativeNativeReadImage() {
		return s.guardedStorage().Submission(ctx, id)
	}
	state, e := s.taskSnapshot(ctx)
	if e != nil {
		err = e
		return
	}
	record, found, err = lookupSubmission(state, s.limits, id)
	if err == nil && !found && s.delegatedStorage {
		return s.guardedStorage().Submission(ctx, id)
	}
	return
}
func (s *Session) SubmissionByRequest(ctx context.Context, conversation ID, request string) (record SubmissionRecord, found bool, err error) {
	if err = s.enter(ctx); err != nil {
		return
	}
	outcome := s.jobOutcome
	defer func() {
		s.leave()
		err = s.deliveredError(outcome, err)
		if err != nil {
			record = SubmissionRecord{}
			found = false
		}
	}()
	if err = checkReadIDs(conversation); err != nil {
		return
	}
	if err = s.touch(ctx, requestKey(conversation, request)); err != nil {
		return
	}
	if !s.hasAuthoritativeNativeReadImage() {
		return s.guardedStorage().SubmissionByRequest(ctx, conversation, request)
	}
	state, e := s.taskSnapshot(ctx)
	if e != nil {
		err = e
		return
	}
	record, found, err = lookupSubmissionByRequest(state, s.limits, conversation, request)
	if err == nil && !found && s.delegatedStorage {
		return s.guardedStorage().SubmissionByRequest(ctx, conversation, request)
	}
	return
}

// Submission looks up a committed submission before the first table write.
// A placed input carries the ID of its transcript entry.
func (t *Tx) Submission(id ID) (SubmissionRecord, bool, error) {
	if err := t.enterTableRead("submission", submissionKey(id)); err != nil {
		return SubmissionRecord{}, false, err
	}
	defer t.leave()
	if t.session != nil && t.session.delegatedStorage {
		return t.session.guardedStorage().Submission(t.ctx, id)
	}
	if t.session != nil && !t.session.hasAuthoritativeNativeReadImage() {
		return t.session.guardedStorage().Submission(t.ctx, id)
	}
	record, found, err := lookupSubmission(t.state, t.limits, id)
	if err == nil && !found && t.session != nil && t.session.delegatedStorage {
		return t.session.guardedStorage().Submission(t.ctx, id)
	}
	return record, found, err
}
func (t *Tx) SubmissionByRequest(conversation ID, request string) (SubmissionRecord, bool, error) {
	if err := t.enterTableRead("submissionByRequest", requestKey(conversation, request)); err != nil {
		return SubmissionRecord{}, false, err
	}
	defer t.leave()
	if t.session != nil && t.session.delegatedStorage {
		return t.session.guardedStorage().SubmissionByRequest(t.ctx, conversation, request)
	}
	if t.session != nil && !t.session.hasAuthoritativeNativeReadImage() {
		return t.session.guardedStorage().SubmissionByRequest(t.ctx, conversation, request)
	}
	record, found, err := lookupSubmissionByRequest(t.state, t.limits, conversation, request)
	if err == nil && !found && t.session != nil && t.session.delegatedStorage {
		return t.session.guardedStorage().SubmissionByRequest(t.ctx, conversation, request)
	}
	return record, found, err
}
