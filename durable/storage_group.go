package durable

import "context"

// These are internal control values, never durable JSON. Presence is the pointer
// in commitGroupResult: nil/null and undefined/falsy values are still refusals.
type commitUndefinedValue struct{}
type commitRefusal struct{ value any }

func (r *commitRefusal) Error() string { return "durable: batch refused" }
func (r *commitRefusal) Unwrap() error {
	err, _ := r.value.(error)
	return err
}

type commitGroupResult struct {
	stored  int
	lastSeq uint64
	refused *commitRefusal
}

// Refusal is the public view of one refused batch. The original boundary types
// the refusal as `refused?: unknown`, so both presence and the refused value are
// observable: a nil *Refusal means no batch was refused, while a present one may
// carry null, undefined, any falsy value or an error whose identity is retained.
type Refusal struct{ refusal *commitRefusal }

// NewRefusal represents a present Storage.Commit refusal. Value may be nil or
// any falsy value; callers can implement public Storage decorators without
// relying on private constructors or losing an original error identity.
func NewRefusal(value any) *Refusal {
	return &Refusal{refusal: &commitRefusal{value: value}}
}

func newCommitRefusal(value any) *Refusal { return NewRefusal(value) }

// Value returns the refused value exactly as the store reported it.
func (r *Refusal) Value() any {
	if r == nil || r.refusal == nil {
		return nil
	}
	return r.refusal.value
}

// AsError gives the refusal a Go error view without losing the original cause:
// an error value is returned as itself, and any other value is represented by a
// non-nil error so a present refusal is never mistaken for an absent one.
func (r *Refusal) AsError() error {
	if r == nil || r.refusal == nil {
		return nil
	}
	return commitGroupResult{refused: r.refusal}.refusalError()
}

// refusalError preserves legacy native diagnostics while representing a
// present null/undefined/falsy refusal with a non-nil error at Go boundaries.
func (r commitGroupResult) refusalError() error {
	if r.refused == nil {
		return nil
	}
	if original := r.refused.Unwrap(); original != nil {
		return original
	}
	return r.refused
}

type storageFrame struct {
	kind    byte
	ordinal uint64
	high    uint64
	payload []byte
}

// commitReceipt carries one detached part, never a later raw image. The
// native backend supplies a frame; public Storage receipts supply the sequence
// and replay the admitted writes, without predicting a physical frame or seq.
type commitReceipt struct {
	index  int
	seq    uint64
	frame  storageFrame
	public *publicCommitPart
}

type publicCommitPart struct {
	batch Batch
	high  uint64
}

// checkNext validates the receipt header against the published prefix. Both
// trusted native candidates and frame reconstruction must pass this check.
func (r commitReceipt) checkNext(base Snapshot) error {
	if r.public != nil {
		if r.index < 0 || r.seq <= base.Seq || r.seq > MaxID || r.public.high > MaxID {
			return reject("invalid public Storage receipt")
		}
		return nil
	}
	if r.index < 0 || base.Seq >= MaxID || r.seq != base.Seq+1 || r.frame.kind != 2 || r.frame.ordinal == 0 || r.frame.ordinal > MaxID || r.frame.high > MaxID {
		return reject("invalid publication receipt")
	}
	return nil
}

// nextImage reconstructs just this prefix without entering storage (receipt
// delivery owns the core gate). It leaves base unchanged. Replay intentionally
// reuses strict decoding/preparation until a separately verified trusted patch
// path can avoid that work; it does not retain all prepared prefix images.
func (r commitReceipt) nextImage(base Snapshot, l Limits) (Snapshot, error) {
	if err := r.checkNext(base); err != nil {
		return Snapshot{}, err
	}
	if r.public != nil {
		base.HighWater = max(base.HighWater, r.public.high)
		return prepareRecord(base, commitRecord{Seq: r.seq, Writes: r.public.batch.Writes}, l, true, false, false)
	}
	var record commitRecord
	if err := decodeStrict(r.frame.payload, l, l.MaxFramePayloadBytes, &record); err != nil {
		return Snapshot{}, err
	}
	if record.Seq != r.seq {
		return Snapshot{}, reject("publication receipt sequence mismatch")
	}
	if r.frame.high > base.HighWater {
		base.HighWater = r.frame.high
	}
	return prepare(base, record, l)
}

// prepareCommit detaches input and validates against an immutable candidate.
// It neither writes nor changes the live image/allocator/ordinal.
func (c *storeCore) prepareCommit(base Snapshot, b Batch, ordinal uint64, owned bool) (storageFrame, Snapshot, error) {
	return c.prepareCommitMode(base, b, ordinal, owned, false)
}

func (c *storeCore) prepareCommitMode(base Snapshot, b Batch, ordinal uint64, owned, public bool) (storageFrame, Snapshot, error) {
	if !public {
		conversations := make(map[ID]bool, len(base.Conversations)+len(b.Writes))
		for id := range base.Conversations {
			conversations[id] = true
		}
		for _, write := range b.Writes {
			switch write.Op {
			case "create-conversation":
				if write.Conversation != nil {
					conversations[write.Conversation.ID] = true
				}
			case "append-entry":
				if write.Entry != nil && !conversations[write.Entry.Conversation] {
					return storageFrame{}, Snapshot{}, reject("conversation absent")
				}
			}
		}
	}
	if base.Seq >= MaxID || ordinal >= MaxID {
		return storageFrame{}, Snapshot{}, reject("sequence exhausted")
	}
	if err := validateBatchJSON(b, c.limits); err != nil {
		return storageFrame{}, Snapshot{}, err
	}
	payload, err := encodeBounded(commitRecord{Seq: base.Seq + 1, Writes: b.Writes}, c.limits, c.limits.MaxFramePayloadBytes)
	if err != nil {
		return storageFrame{}, Snapshot{}, err
	}
	var record commitRecord
	if err := decodeStrict(payload, c.limits, c.limits.MaxFramePayloadBytes, &record); err != nil {
		return storageFrame{}, Snapshot{}, err
	}
	prepareFor := prepare
	if !owned && !c.sessionOwned {
		prepareFor = prepareExplicit
	}
	next, err := prepareFor(base, record, c.limits)
	if err != nil {
		return storageFrame{}, Snapshot{}, err
	}
	// The frame records the post-commit allocator so replay restores explicit
	// raw IDs atomically with the records that introduced them.
	return storageFrame{kind: 2, ordinal: ordinal + 1, high: next.HighWater, payload: payload}, next, nil
}

// commitBatches owns one storage admission through all settlement/receipts. The
// receipt sink is internal, synchronous and must not reenter storage. Its error
// rejects the call without undoing durability or earlier receipts. No Session
// publication or optional-interface dispatch is performed here.
//
// SQLite can settle the prepared prefix atomically. Memory/journal settle one
// batch at a time; an error preserves their confirmed prefix. Total encoded
// payload is bounded by the existing per-call frame cap, and batch count by
// MaxWrites. Once admitted, cancellation cannot abandon settlement.
func (c *storeCore) commitBatches(ctx context.Context, batches []Batch, receive func(int, uint64) error, owned bool) (commitGroupResult, error) {
	var sink func(commitReceipt) error
	if receive != nil {
		sink = func(receipt commitReceipt) error { return receive(receipt.index, receipt.seq) }
	}
	return c.commitParts(ctx, batches, sink, owned)
}

// commitParts is the frame-bearing internal settlement path. Legacy sinks keep
// their index/seq contract through commitBatches; neither path is exported or
// dispatched through wrappers. Callers must treat receipt payloads as immutable.
func (c *storeCore) commitParts(ctx context.Context, batches []Batch, receive func(commitReceipt) error, owned bool) (commitGroupResult, error) {
	return c.commitPartsAt(ctx, batches, receive, owned, nil)
}

// commitPartsAt checks a prepared caller's global baseline while owning core
// admission, before preparation or persistence. Nil retains raw storage Apply
// semantics. This is a conservative barrier, not keyed/disjoint admission.
func (c *storeCore) commitPartsAt(ctx context.Context, batches []Batch, receive func(commitReceipt) error, owned bool, expectedSeq *uint64) (commitGroupResult, error) {
	return c.commitResolvedParts(ctx, len(batches), func(_ Snapshot, index int) (Batch, error) { return batches[index], nil }, receive, owned, expectedSeq, nil, false)
}

// commitGroupBackend settles a staged public group before the core publishes
// its accepted prefix. A backend may distinguish logical and I/O failures
// that an in-memory refusal alone could not observe.
type commitGroupBackend struct {
	begin  func() (func() error, error)
	settle func([]storageFrame, Snapshot, *Batch) (refusal error, failure error)
}

// commitResolvedParts is commitPartsAt with a per-batch resolver evaluated while
// the core line is held, so a caller-supplied command union can consult the
// running base image (for example to fill a document address from the stored
// incarnation a change applies to). The resolver must not reenter storage.
func (c *storeCore) commitResolvedParts(ctx context.Context, count int, resolve func(Snapshot, int) (Batch, error), receive func(commitReceipt) error, owned bool, expectedSeq *uint64, backend *commitGroupBackend, public bool) (result commitGroupResult, err error) {
	if err := c.enter(ctx); err != nil {
		return commitGroupResult{}, err
	}
	defer c.leave()
	if c.readOnly {
		return commitGroupResult{}, ErrReadOnlyStorage
	}
	if c.sessionOwned && !owned {
		return commitGroupResult{}, ErrOwned
	}
	if expectedSeq != nil && c.state.Seq != *expectedSeq {
		return commitGroupResult{}, reject("stale prepared storage baseline")
	}
	result = commitGroupResult{lastSeq: c.state.Seq}
	if count > c.limits.MaxWrites {
		result.refused = &commitRefusal{reject("invalid batch count")}
		return result, nil
	}
	if backend != nil {
		finish, beginErr := backend.begin()
		if beginErr != nil {
			return commitGroupResult{}, c.settlementError(beginErr)
		}
		defer func() {
			if endErr := finish(); endErr != nil {
				result = commitGroupResult{}
				err = c.settlementError(endErr)
			}
		}()
	}
	if count == 0 {
		return result, nil
	}
	atomicGroup := backend != nil || c.appendFrames != nil && count > 1
	base, ordinal := c.state, c.ordinal
	var frames []storageFrame
	var refusedBatch *Batch
	var bytes int
	for index := 0; index < count; index++ {
		batch, err := resolve(base, index)
		resolved := err == nil
		var frame storageFrame
		var next Snapshot
		if err == nil {
			frame, next, err = c.prepareCommitMode(base, batch, ordinal, owned, public)
		}
		if err == nil && len(frame.payload) > c.limits.MaxFramePayloadBytes-bytes {
			err = reject("group payload limit exceeded")
		}
		if err != nil {
			result.refused = &commitRefusal{err}
			if resolved && backend != nil {
				refusedBatch = &batch
			}
			break
		}
		bytes += len(frame.payload)
		if atomicGroup {
			frames = append(frames, frame)
		} else {
			if err := c.settle(frame.kind, frame.high, frame.payload); err != nil {
				return commitGroupResult{}, err
			}
			c.state = next
			if c.delegateBacking != nil {
				c.delegateBacking.state, c.delegateBacking.ordinal = next, frame.ordinal
				c.delegateBacking.ownershipMu.Lock()
				c.delegateBacking.readHighWater = next.HighWater
				c.delegateBacking.ownershipMu.Unlock()
			}
			if receive != nil {
				if err := receive(commitReceipt{index: index, seq: next.Seq, frame: frame}); err != nil {
					return commitGroupResult{}, err
				}
			}
		}
		base, ordinal = next, frame.ordinal
		result.stored++
		result.lastSeq = next.Seq
	}
	if backend != nil {
		refusal, failure := backend.settle(frames, base, refusedBatch)
		if failure != nil {
			return commitGroupResult{}, c.settlementError(failure)
		}
		if refusal != nil {
			result.refused = &commitRefusal{refusal}
		}
	}
	if atomicGroup && len(frames) != 0 {
		if backend == nil {
			if err := c.appendFrames(frames); err != nil {
				return commitGroupResult{}, c.settlementError(err)
			}
		}
		c.state, c.ordinal = base, ordinal
		if c.delegateBacking != nil {
			c.delegateBacking.state, c.delegateBacking.ordinal = base, ordinal
			c.delegateBacking.ownershipMu.Lock()
			c.delegateBacking.readHighWater = base.HighWater
			c.delegateBacking.ownershipMu.Unlock()
		}
		if receive != nil {
			firstSeq := base.Seq - uint64(len(frames)) + 1
			for index := range frames {
				if err := receive(commitReceipt{index: index, seq: firstSeq + uint64(index), frame: frames[index]}); err != nil {
					return commitGroupResult{}, err
				}
			}
		}
	}
	return result, nil
}
