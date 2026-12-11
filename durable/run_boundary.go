package durable

// startQueuedRunBoundary places the final inbox boundary and admits its next
// run in the same transaction. InputEntry remains each input's own entry;
// first is the first entry actually placed by this boundary, including writes.
func (h *Harness) startQueuedRunBoundary(tx *Tx, conversation, ending ID, keepFailure bool, decisions ...Task) error {
	live, err := builtin(tx, conversation, "pi.live")
	if err != nil {
		return err
	}
	value, err := live.Get()
	if err != nil {
		return err
	}
	if len(generationObject(value["run"])) != 0 {
		return nil
	}
	first, err := h.placeFinalBoundaryWrites(tx, conversation)
	if err != nil {
		return err
	}
	state, err := tx.current()
	if err != nil {
		return err
	}
	selection := boundarySelection(state, decisions)
	for _, id := range ids(state.Tasks) {
		task := state.Tasks[id]
		if id == ending || task.Kind != "pi.generation" || task.Conversation != conversation || terminalStatus(task.Status) || taskHasDecidedOutcome(task) || taskAborted(task) || taskBelowCancelled(selection, task) || taskSelectedFailFastCancellation(selection, id) || h.scheduler.invocations[id] != nil || len(h.scheduler.ownedLive(state, id)) != 0 {
			continue
		}
		var cp generationCheckpoint
		if err := fromObject(task.Checkpoint, &cp, tx.limits); err != nil {
			return err
		}
		sub, ok := state.Submissions[cp.Submission]
		if !ok || cp.Phase != "queued" || terminalStatus(sub.Status) || cp.InputEntry != 0 {
			continue
		}
		now := h.session.now()
		entryID, err := appendQueuedInput(tx, conversation, cp.Submission, now, tx.byTask)
		if err != nil {
			return err
		}
		cp.InputEntry = entryID
		if first == 0 {
			first = entryID
		}
		if err := markSubmissionEntry(tx, cp.Submission, entryID); err != nil {
			return err
		}
		if err := h.applyQueuedInputsAt(tx, task, &cp, true, now, decisions...); err != nil {
			return err
		}
		if err := tx.bindGenerationTrace(&task, cp, false); err != nil {
			return err
		}
		task.Checkpoint, err = dtoObject(cp, tx.limits)
		if err != nil {
			return err
		}
		if err := tx.stage(Write{Op: "put-task", Task: &task}); err != nil {
			return err
		}
		if err := removeRunInputs(tx, conversation, cp); err != nil {
			return err
		}
		inputs := []any{cp.Submission}
		for _, input := range cp.Steered {
			inputs = append(inputs, input)
		}
		return live.Update(func(value JSON) error {
			if len(generationObject(value["run"])) != 0 {
				return reject("generation run ownership changed")
			}
			value["run"] = JSON{"task": task.ID, "inputs": inputs, "first": first}
			if !keepFailure {
				delete(value, "runFailure")
			}
			return nil
		})
	}
	// v1.7 queues input submissions directly in the canonical inbox and does
	// not create one generation placeholder per input. A legacy predecessor
	// therefore needs to hand off to the canonical successor constructor.
	inbox, err := builtin(tx, conversation, "pi.inbox")
	if err != nil {
		return err
	}
	inboxValue, err := inbox.Get()
	if err != nil {
		return err
	}
	items, _ := inboxValue["items"].([]any)
	if itemsEligible, err := h.canonicalBoundaryEligible(tx, conversation, ending, decisions); err != nil {
		return err
	} else if !itemsEligible {
		return nil
	}
	// This fallback executes only after final queued writes and the legacy
	// placeholder loop found no owner. It applies solely to canonical inbox
	// users; upstream scheduler.ts:2818-2831 exposes host settings to this
	// boundary, while Go's existing legacy path additionally honors per-
	// conversation queue-mode overrides (inbox.go:39-45), retained here for
	// compatibility.
	settings := h.resolvedSettings(RequestSettings{})
	candidate, err := tx.current()
	if err != nil {
		return err
	}
	if doc, ok := agentDocument(candidate, conversation); ok {
		var agent agentState
		if err := fromObject(doc.Value, &agent, tx.limits); err != nil {
			return err
		}
		settings = h.resolvedSettings(agent.Settings)
	}
	canonical := &canonicalBoundary{conversation: conversation, inbox: inbox, items: items, head: first, settings: settings}
	if canonical.head == 0 {
		candidate, err := tx.current()
		if err != nil {
			return err
		}
		for _, entry := range candidate.Entries {
			if entry.Conversation == conversation && entry.ID > canonical.head {
				canonical.head = entry.ID
			}
		}
	}
	users, canonicalFirst, _, err := canonical.apply(tx, true, h.session.now())
	if err != nil {
		return err
	}
	if len(users) == 0 {
		return nil
	}
	if first == 0 {
		first = canonicalFirst
	}
	if _, err := canonicalStartRun(tx, conversation, value, users, first, keepFailure); err != nil {
		return err
	}
	return live.Set(value)
}

func (h *Harness) canonicalBoundaryEligible(tx *Tx, conversation, ending ID, decisions []Task) (bool, error) {
	state, err := tx.current()
	if err != nil {
		return false, err
	}
	selection := boundarySelection(state, decisions)
	endingTask, exists := selection.Tasks[ending]
	if !exists {
		endingTask = state.Tasks[ending]
	}
	if endingTask.ID != 0 && (taskAborted(endingTask) || taskBelowCancelled(selection, endingTask) || taskSelectedFailFastCancellation(selection, ending)) {
		return false, nil
	}
	return true, nil
}

func removeRunInputs(tx *Tx, conversation ID, cp generationCheckpoint) error {
	inbox, err := builtin(tx, conversation, "pi.inbox")
	if err != nil {
		return err
	}
	return inbox.Update(func(value JSON) error {
		items, ok := value["items"].([]any)
		if !ok {
			return reject("inbox shape")
		}
		keep := []any{}
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok {
				return reject("inbox item")
			}
			if item["mode"] == "reset" || !generationIncludesSubmission(cp, submissionEntryID(item["id"])) {
				keep = append(keep, raw)
			}
		}
		value["items"] = keep
		return nil
	})
}

// Reset entries and passive writes share one ordered boundary lane. A stale
// write appends nothing and cannot supply first; no historical scan is used.
func (h *Harness) placeFinalBoundaryWrites(tx *Tx, conversation ID) (ID, error) {
	return h.placeBoundaryWrites(tx, conversation, true)
}

func (h *Harness) placeBoundaryWrites(tx *Tx, conversation ID, final bool) (ID, error) {
	inbox, err := builtin(tx, conversation, "pi.inbox")
	if err != nil {
		return 0, err
	}
	value, err := inbox.Get()
	if err != nil {
		return 0, err
	}
	items, ok := value["items"].([]any)
	if !ok {
		return 0, reject("inbox shape")
	}
	var first ID
	keep := []any{}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			return 0, reject("inbox item")
		}
		if item["mode"] == "reset" {
			if !final {
				keep = append(keep, raw)
				continue
			}
			text, _ := item["content"].(string)
			id, err := appendResetEntry(tx, conversation, text)
			if err != nil {
				return 0, err
			}
			if first == 0 {
				first = id
			}
			continue
		}
		if item["mode"] != "write" {
			keep = append(keep, raw)
			continue
		}
		// applyBoundary uses the Inbox draft and queues a placement/settlement.
		// It does not consult a submission payload or suppress an append just
		// because the current submission is terminal. Assembly resolves it.
		draft, ok := item["entry"].(map[string]any)
		if !ok {
			return 0, reject("inbox write entry absent")
		}
		state, err := tx.current()
		if err != nil {
			return 0, err
		}
		view, err := deriveContextView(state, conversation, 0, tx.limits)
		if err != nil {
			return 0, err
		}
		head := submissionEntryID(draft["head"])
		submission := submissionEntryID(item["id"])
		if head != 0 && view.Head != nil && head < view.Head.Head {
			if err := tx.SettleSubmission(submission, SubmissionSettlement{Status: "unanswered", Reason: "stale"}); err != nil {
				return 0, err
			}
			continue
		}
		entry, err := appendInboxEntry(tx, conversation, JSON(draft))
		if err != nil {
			return 0, err
		}
		if err = tx.PlaceSubmission(submission, entry); err != nil {
			return 0, err
		}
		if first == 0 {
			first = entry
		}
	}
	if err := inbox.Update(func(value JSON) error { value["items"] = keep; return nil }); err != nil {
		return 0, err
	}
	return first, nil
}

// A boundary's cancellation predicates must see the locally decided outcome,
// even before the caller's single authoritative task write. This private task
// table copy is selection-only: it never changes the candidate/adopted tables,
// write budget, task timestamps, restart counters or replacement validation.
func boundarySelection(state Snapshot, decisions []Task) Snapshot {
	if len(decisions) == 0 {
		return state
	}
	selection := state
	selection.retained = nil // local decisions are not part of the validated image
	selection.Tasks = make(map[ID]Task, len(state.Tasks))
	for id, task := range state.Tasks {
		selection.Tasks[id] = task
	}
	for _, task := range decisions {
		selection.Tasks[task.ID] = task
	}
	return selection
}

func boundaryDecision(task Task, hold *BuiltinTaskHold) Task {
	metadata := BuiltinTaskExecution{Hold: hold}
	task.Execution = &TaskExecution{Tag: builtinTaskTag, Builtin: &metadata}
	return task
}
