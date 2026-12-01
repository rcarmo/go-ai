package durable

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Native source-derived invariants, NOT full upstream test-body ports. Official
// v1.5.0 f9a26365568127461c47a07a37dcb42c140a3ac5 inbox.ts applyBoundary
// supplies the queue-mode oracle; inherited cancellation is a native ownership
// fence for generation-task placeholders, which upstream does not represent.
//
// Conversations/tasks are created through plain Session APIs, then real Open
// and Submit admission creates every input, checkpoint, inbox slot and run.
// Scheduling is sealed BEFORE admission, with no invocations ever dispatched.
// We explicitly clear A's real run (not simulate its completion), optionally
// mark its conversation's parent, and inspect rejected boundary candidates.
// This does not cover automatic abort withdrawal/cascade, model execution,
// settlement, or scheduler-driven boundary timing/publication.
func mainEligibilityHarness(t *testing.T, b sqliteFixture, owned bool, settings *HarnessSettings) (*Harness, *ConversationHandle, ID) {
	t.Helper()
	seedRootConversation(t, b.store)
	plainSession, err := OpenSession(b.store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plainSession.Close(bg) })
	registry := NewRegistry()
	definition := taskDefinition(t, "task.boundary.eligibility.parent", func(context.Context, TaskRecord, *TaskRuntime) error {
		return errors.New("eligibility fixture must not dispatch tasks")
	})
	if _, err := registry.RegisterTask(definition); err != nil {
		t.Fatal(err)
	}
	var conversation, parent ID
	if _, err := plainSession.Commit(bg, func(tx *Tx) (any, error) {
		if owned {
			ownerConversation, err := tx.mintID()
			if err != nil {
				return nil, err
			}
			if err := tx.createConversationRecord(Conversation{ID: ownerConversation}); err != nil {
				return nil, err
			}
			parent, err = tx.CreateTask(definition, nil, TaskOptions{Conversation: ownerConversation, Ownership: TaskOwnership{Kind: "conversation"}})
			if err != nil {
				return nil, err
			}
		}
		var err error
		conversation, err = tx.mintID()
		if err != nil {
			return nil, err
		}
		return nil, tx.createConversationRecord(Conversation{ID: conversation, Owner: parent})
	}); err != nil {
		t.Fatal(err)
	}
	if err := plainSession.Close(bg); err != nil {
		t.Fatal(err)
	}
	h := openHarness(t, utf16ReopenStore(t, b.store), Options{Registry: registry, Settings: settings, OnReport: func(err error) { t.Error("scheduler", err) }})
	// No task can run before the first Submit enables scheduling. Sealing here
	// leaves the real admission and boundary implementations intact, but prevents
	// reconcile from withdrawing B before we can probe either selector directly.
	h.scheduler.sealed.Store(true)
	c, err := h.Conversation(bg, conversation)
	if err != nil {
		t.Fatal(err)
	}
	state, err := h.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	if state.Conversations[conversation].Parent != 0 || state.Conversations[conversation].Owner != parent {
		t.Fatal("expected actual plain-Session root/owned conversation", state.Conversations[conversation])
	}
	if _, exists := agentDocument(state, conversation); exists {
		t.Fatal("plain-Session conversation must have no pi.agent")
	}
	return h, c, parent
}

func mainEligibilityDoc(t *testing.T, state Snapshot, conversation ID, kind string) Document {
	t.Helper()
	var found Document
	count := 0
	for _, doc := range state.Documents {
		if !doc.Retired && doc.Scope == "conversation" && doc.Owner == conversation && doc.Kind == kind {
			found, count = doc, count+1
		}
	}
	if count != 1 {
		t.Fatalf("expected one actual %s document, got %d", kind, count)
	}
	return found
}

func mainEligibilityRunTask(t *testing.T, state Snapshot, conversation ID) Task {
	t.Helper()
	live := mainEligibilityDoc(t, state, conversation, "pi.live")
	id := submissionEntryID(generationObject(live.Value["run"])["taskId"])
	if id == 0 {
		t.Fatal("live run has no generation task")
	}
	return state.Tasks[id]
}

func mainEligibilityTask(t *testing.T, state Snapshot, sub ID, limits Limits) (Task, generationCheckpoint) {
	t.Helper()
	var found Task
	var checkpoint generationCheckpoint
	count := 0
	for _, task := range state.Tasks {
		if task.Kind != "pi.generation" {
			continue
		}
		wire := task.Checkpoint
		if task.Execution != nil && task.Execution.Native != nil {
			// Upstream task checkpoints belong to task.state.checkpoint
			// (harness/generation.ts:181-197); running native tasks intentionally
			// keep the storage envelope's raw checkpoint private/empty.
			wire = taskCheckpointMap(task.Execution.Native.State.Checkpoint)
		}
		var cp generationCheckpoint
		if err := fromObject(wire, &cp, limits); err != nil {
			t.Fatal(err)
		}
		if cp.Submission == sub {
			found, checkpoint, count = task, cp, count+1
		}
	}
	if count != 1 {
		t.Fatalf("expected one real generation for %d, got %d", sub, count)
	}
	return found, checkpoint
}

func mainEligibilityProbe(t *testing.T, h *Harness, probe func(*Tx, Snapshot) error) {
	t.Helper()
	before, err := h.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	refusal := errors.New("discard inspected eligibility candidate")
	visited := false
	value, err := h.session.Commit(bg, func(tx *Tx) (any, error) {
		if len(h.scheduler.invocations) != 0 || !h.scheduler.sealed.Load() {
			t.Fatal("native invariant requires scheduling sealed before any invocation")
		}
		if err := probe(tx, before); err != nil {
			return nil, err
		}
		visited = true
		return nil, refusal
	})
	if !visited || value != nil || !errors.Is(err, refusal) {
		t.Fatal("boundary probe did not reach its deliberate rejection", visited, value, err)
	}
	for _, read := range []func(context.Context) (Snapshot, error){h.Snapshot, testStorageProjection(h.session.store).Snapshot} {
		after, err := read(bg)
		if err != nil {
			t.Fatal(err)
		}
		// Real MintID reservations survive rejection; no table/document may.
		if after.HighWater < before.HighWater {
			t.Fatal("allocator moved backwards")
		}
		after.HighWater = before.HighWater
		left, right := before, after
		left.retained, right.retained = nil, nil
		if !reflect.DeepEqual(left, right) {
			t.Error("candidate probe changed adopted state")
		}
	}
}

func TestMainBoundaryEligibilityInheritedCancellationBeforePlacement(t *testing.T) {
	for _, lane := range []string{"start", "initial-follow-up", "post-tools-steer"} {
		for _, marked := range []bool{false, true} {
			name := "unmarked-positive"
			if marked {
				name = "inherited-abort"
			}
			t.Run(lane+"/"+name, func(t *testing.T) {
				sqliteStore(t, func(t *testing.T, b sqliteFixture) {
					h, c, parent := mainEligibilityHarness(t, b, true, &HarnessSettings{FollowUpMode: "all", SteeringMode: "all"})
					a, err := c.Submit(bg, Input{Content: "A"})
					if err != nil {
						t.Fatal("real A admission", err)
					}
					kind := "follow-up"
					if lane == "post-tools-steer" {
						kind = "steer"
					}
					queued, err := c.Submit(bg, Input{Type: kind, Content: "B"})
					if err != nil {
						t.Fatal("real B admission", err)
					}
					// Explicit end-boundary and adopted-parent-mark controls only.
					if _, err := h.session.Commit(bg, func(tx *Tx) (any, error) {
						live, err := builtin(tx, c.ID(), "pi.live")
						if err != nil {
							return nil, err
						}
						if err := live.Update(func(value JSON) error { delete(value, "run"); return nil }); err != nil {
							return nil, err
						}
						if marked {
							task := markTask(tx.state.Tasks[parent])
							return nil, tx.stage(Write{Op: "put-task", Task: &task})
						}
						return nil, nil
					}); err != nil {
						t.Fatal("prepare native ownership control", err)
					}
					mainEligibilityProbe(t, h, func(tx *Tx, before Snapshot) error {
						ending, cp := mainEligibilityTask(t, before, a.ID(), tx.limits)
						task, queuedCP := mainEligibilityTask(t, before, queued.ID(), tx.limits)
						status := publicSubmission(before.Submissions[queued.ID()])
						inbox := mainEligibilityDoc(t, before, c.ID(), "pi.inbox")
						items, ok := inbox.Value["items"].([]any)
						if status.Status != "queued" || status.Entry != 0 || status.Answer != 0 || queuedCP.Phase != "queued" || queuedCP.InputEntry != 0 || queuedCP.Input != "B" || queuedCP.Submission != queued.ID() || len(queuedCP.Steered) != 0 || !ok || len(items) != 1 || submissionEntryID(generationObject(items[0])["id"]) != queued.ID() {
							t.Fatal("B must be a genuine, unplaced admission in its actual inbox slot", status, queuedCP, inbox.Value)
						}
						if ending.Conversation != c.ID() || cp.InputEntry == 0 || cp.Submission != a.ID() || before.Entries[cp.InputEntry].Conversation != c.ID() || task.Owner != 0 || before.Conversations[c.ID()].Owner != parent || taskAborted(task) || taskHasDecidedOutcome(task) || terminalStatus(task.Status) || taskSelectedFailFastCancellation(before, task.ID) || len(h.scheduler.ownedLive(before, task.ID)) != 0 || taskBelowCancelled(before, task) != marked || taskAborted(before.Tasks[parent]) != marked {
							t.Fatal("inherited parent mark must be the only B eligibility difference", task, queuedCP)
						}
						if lane == "start" {
							if err := h.startQueuedRunBoundary(tx, c.ID(), ending.ID, false); err != nil {
								return err
							}
						} else if err := h.applyQueuedInputs(tx, ending, &cp, lane == "initial-follow-up"); err != nil {
							return err
						}
						candidate, err := tx.current()
						if err != nil {
							return err
						}
						live := mainEligibilityDoc(t, candidate, c.ID(), "pi.live").Value
						afterInbox := mainEligibilityDoc(t, candidate, c.ID(), "pi.inbox").Value
						placed := publicSubmission(candidate.Submissions[queued.ID()])
						if marked {
							if len(candidate.Entries) != len(before.Entries) || !reflect.DeepEqual(candidate.Submissions[queued.ID()], before.Submissions[queued.ID()]) || !reflect.DeepEqual(candidate.Tasks[task.ID], task) || !equalJSONValue(afterInbox, inbox.Value) || len(cp.Steered) != 0 {
								t.Error("inherited cancellation placed/consumed B or changed its placeholder", placed, cp)
							}
						} else {
							entry := candidate.Entries[placed.Entry]
							var message MessageReceipt
							if err := decodeEntryMessage(entry, tx.limits, &message); err != nil {
								return err
							}
							if placed.Status != "placed" || placed.Entry == 0 || placed.Answer != 0 || len(candidate.Entries) != len(before.Entries)+1 || entry.Conversation != c.ID() || !isMessageEntry(entry) || message.Role != "user" || message.ContentText == nil || *message.ContentText != "B" || !equalJSONValue(afterInbox["items"], []any{}) {
								t.Error("unmarked positive control must really place and consume only B", placed, entry, afterInbox)
							}
							_, selected := mainEligibilityTask(t, candidate, queued.ID(), tx.limits)
							if selected.InputEntry != placed.Entry || selected.Submission != queued.ID() || lane == "start" && selected.Phase != "queued" || lane != "start" && (selected.Phase != "terminal" || candidate.Tasks[task.ID].Status != "done" || !reflect.DeepEqual(cp.Steered, []ID{queued.ID()})) {
								t.Error("positive selector lost B's actual checkpoint/input ownership", selected, cp)
							}
						}
						if lane == "start" && !marked {
							want, err := dtoObject(JSON{"task": task.ID, "inputs": []any{queued.ID()}, "first": placed.Entry}, tx.limits)
							if err != nil {
								return err
							}
							if !equalJSONValue(live["run"], want) {
								t.Error("positive early boundary must install B's own run", live)
							}
						} else if _, installed := live["run"]; installed {
							t.Error("cancelled candidate/attachment helper installed a run", live)
						}
						return nil
					})
				})
			})
		}
	}
}

func TestMainBoundaryEligibilityAbsentAgentHostAllModes(t *testing.T) {
	sqliteStore(t, func(t *testing.T, b sqliteFixture) {
		h, c, _ := mainEligibilityHarness(t, b, false, &HarnessSettings{FollowUpMode: "all", SteeringMode: "all"})
		_, err := c.Submit(bg, Input{Content: "A"})
		if err != nil {
			t.Fatal(err)
		}
		var queued []*SubmissionHandle
		for _, input := range []Input{{Type: "follow-up", Content: "B"}, {Type: "follow-up", Content: "C"}, {Type: "steer", Content: "S"}, {Type: "steer", Content: "T"}} {
			sub, err := c.Submit(bg, input)
			if err != nil {
				t.Fatal(err)
			}
			queued = append(queued, sub)
		}
		if _, err := h.session.Commit(bg, func(tx *Tx) (any, error) {
			live, err := builtin(tx, c.ID(), "pi.live")
			if err != nil {
				return nil, err
			}
			return nil, live.Update(func(value JSON) error { delete(value, "run"); return nil })
		}); err != nil {
			t.Fatal(err)
		}
		mainEligibilityProbe(t, h, func(tx *Tx, before Snapshot) error {
			if _, exists := agentDocument(before, c.ID()); exists || before.Conversations[c.ID()].Owner != 0 || before.Conversations[c.ID()].Parent != 0 {
				t.Fatal("host-mode oracle requires an actual agent-absent plain-Session root")
			}
			items, ok := mainEligibilityDoc(t, before, c.ID(), "pi.inbox").Value["items"].([]any)
			if !ok || len(items) != len(queued) {
				t.Fatal("expected four actual queued inputs", items)
			}
			for i, sub := range queued {
				status := publicSubmission(before.Submissions[sub.ID()])
				if status.Status != "queued" || status.Entry != 0 || status.Answer != 0 || submissionEntryID(generationObject(items[i])["id"]) != sub.ID() {
					t.Fatal("real admission must leave all four unplaced in the canonical inbox", status)
				}
			}
			settings := h.resolvedSettings(RequestSettings{})
			boundary, err := prepareCanonicalBoundary(tx, c.ID(), settings)
			if err != nil {
				return err
			}
			users, boundaryFirst, _, err := boundary.apply(tx, true, h.session.now())
			if err != nil {
				return err
			}
			liveDoc, live, err := canonicalGenerationLive(tx, &TaskRuntime{harness: h, conversation: c.ID()})
			if err != nil {
				return err
			}
			if _, err := canonicalStartRun(tx, c.ID(), live, users, boundaryFirst, false); err != nil {
				return err
			}
			if err := liveDoc.Set(live); err != nil {
				return err
			}
			if err := tx.resolveSubmissionChanges(); err != nil {
				return err
			}
			candidate, err := tx.current()
			if err != nil {
				return err
			}
			owner := mainEligibilityRunTask(t, candidate, c.ID())
			checkpoint := taskCheckpointMap(owner.Execution.Native.State.Checkpoint)
			var inputs []any
			var placedFirst ID
			lastPosition := -1
			for i, sub := range queued {
				status := tx.submissions[sub.ID()]
				entry := candidate.Entries[status.Entry]
				if status.Entry == 0 {
					return fmt.Errorf("queued submission %d left unplaced: %+v", sub.ID(), status)
				}
				var message MessageReceipt
				if err := decodeEntryMessage(entry, tx.limits, &message); err != nil {
					return fmt.Errorf("queued entry %d kind=%s: %w", entry.ID, entry.Kind, err)
				}
				wantText := []string{"B", "C", "S", "T"}[i]
				if status.Status != "placed" || status.Entry == 0 || status.Answer != 0 || entry.Conversation != c.ID() || !isMessageEntry(entry) || entry.Seq != before.Seq+1 || int(entry.Position) <= lastPosition || message.Role != "user" || message.ContentText == nil || *message.ContentText != wantText {
					t.Error("host all/all must place every real input in ID order", status, entry)
				}
				lastPosition = int(entry.Position)
				if i == 0 {
					placedFirst = status.Entry
				}
				inputs = append(inputs, sub.ID())
			}
			want, err := dtoObject(JSON{"taskId": owner.ID, "inputs": inputs, "turns": 0, "first": placedFirst}, tx.limits)
			if err != nil {
				return err
			}
			liveState := mainEligibilityDoc(t, candidate, c.ID(), "pi.live").Value
			inbox := mainEligibilityDoc(t, candidate, c.ID(), "pi.inbox").Value
			if checkpoint["phase"] != "prepare" || submissionEntryID(checkpoint["attempt"]) != 1 || !equalJSONValue(liveState["run"], want) || !equalJSONValue(inbox["items"], []any{}) || len(candidate.Entries) != len(before.Entries)+4 {
				t.Error("agent-absent early boundary ignored host all/all or changed run ownership", checkpoint, liveState, inbox)
			}
			if _, exists := agentDocument(candidate, c.ID()); exists {
				t.Error("early placement must not install optional pi.agent")
			}
			return nil
		})
	})
}

// The v1.7 canonical harness owns one generation task for a run, not one
// legacy placeholder task per submission. Queue eligibility is decided by the
// inbox boundary (harness/inbox.ts:43-116, generation.ts:1280-1322). Retain
// the final/held and failFast/allSettled names as compatibility cases, but
// assert the canonical handoff: A's deciding failure places B/C for the next
// real generation, including while A still owns a live child.
func TestMainBoundaryEligibilityLocallyDecidedFailFast(t *testing.T) {
	for _, held := range []bool{false, true} {
		name := "final"
		if held {
			name = "held"
		}
		t.Run(name, func(t *testing.T) {
			for _, policy := range []string{"failFast", "allSettled"} {
				t.Run(policy, func(t *testing.T) {
					sqliteStore(t, func(t *testing.T, b sqliteFixture) {
						aEntered, aRelease := make(chan struct{}), make(chan struct{})
						bEntered, bRelease := make(chan struct{}), make(chan struct{})
						requestB := make(chan []string, 1)
						var calls atomic.Int64
						ref, options := setupFakeAPI(t, func(ctx context.Context, _ *goai.Model, input *goai.Context, _ *goai.StreamOptions) <-chan goai.Event {
							ch := make(chan goai.Event, 1)
							n := calls.Add(1)
							go func() {
								defer close(ch)
								if n == 1 {
									close(aEntered)
									select {
									case <-aRelease:
									case <-ctx.Done():
										return
									}
									msg := terminal("failed").Message
									msg.StopReason, msg.ErrorMessage = goai.StopReasonError, "A locally decided failure"
									ch <- &goai.ErrorEvent{Reason: goai.StopReasonError, Error: msg}
									return
								}
								var users []string
								for _, message := range input.Messages {
									if message.Role != goai.RoleUser {
										continue
									}
									for _, block := range message.Content {
										if block.Type == "text" {
											users = append(users, block.Text)
										}
									}
								}
								requestB <- users
								close(bEntered)
								select {
								case <-bRelease:
									ch <- terminal("B/C answer")
								case <-ctx.Done():
								}
							}()
							return ch
						})
						options.Settings = &HarnessSettings{AfterFailedRun: "continue", FollowUpMode: "all"}
						registry := NewRegistry()
						childEntered := make(chan struct{})
						child := taskDefinition(t, "task.boundary.canonical.held", func(ctx context.Context, _ TaskRecord, _ *TaskRuntime) error {
							close(childEntered)
							<-ctx.Done()
							return ctx.Err()
						})
						if _, err := registry.RegisterTask(child); err != nil {
							t.Fatal(err)
						}
						options.Registry = registry
						h := openHarness(t, b.store, options)
						cleanupTaskGates(t, aRelease, bRelease)
						c := root(t, h, ref)
						a, err := c.Submit(bg, Input{Content: "A"})
						if err != nil {
							t.Fatal(err)
						}
						awaitTaskSignal(t, aEntered)
						if held {
							state, err := h.Snapshot(bg)
							if err != nil {
								t.Fatal(err)
							}
							parent := mainEligibilityRunTask(t, state, c.ID())
							if _, err := h.commitTasks(bg, c.ID(), func(tx *Tx) error {
								_, err := tx.CreateTask(child, nil, TaskOptions{Ownership: TaskOwnership{Kind: "task", Task: parent.ID}})
								return err
							}); err != nil {
								t.Fatal(err)
							}
							awaitTaskSignal(t, childEntered)
						}
						followB, err := c.Submit(bg, Input{Type: "follow-up", Content: "B"})
						if err != nil {
							t.Fatal(err)
						}
						follow, err := c.Submit(bg, Input{Type: "follow-up", Content: "C"})
						if err != nil {
							t.Fatal(err)
						}
						before, err := h.Snapshot(bg)
						if err != nil {
							t.Fatal(err)
						}
						for _, sub := range []*SubmissionHandle{followB, follow} {
							if status := publicSubmission(before.Submissions[sub.ID()]); status.Status != "queued" || status.Entry != 0 {
								t.Fatal("canonical follow-ups must remain in the inbox", status)
							}
						}
						releaseTaskGate(aRelease)
						ended := waitSubmission(t, a)
						if ended.Record.Status != "unanswered" || ended.Record.Reason != "model_error" {
							t.Fatal("real A failure settlement", ended.Record)
						}
						awaitTaskSignal(t, bEntered)
						if got := <-requestB; !reflect.DeepEqual(got, []string{"A", "B", "C"}) {
							t.Fatal("canonical successor provider request lost boundary inputs", got)
						}
						releaseTaskGate(bRelease)
						if settled := waitSubmission(t, followB); settled.Record.Status != "done" {
							t.Fatal("B did not settle with successor", settled)
						}
						if settled := waitSubmission(t, follow); settled.Record.Status != "done" {
							t.Fatal("C did not settle with successor", settled)
						}
						if calls.Load() != 2 {
							t.Fatal("canonical failure boundary dispatched more than one successor", calls.Load())
						}
					})
				})
			}
		})
	}
}
