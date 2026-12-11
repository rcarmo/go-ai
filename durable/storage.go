package durable

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"sync"
	"sync/atomic"
)

// storeCore owns the only mutation line. Every admitted append settles while
// holding it, irrespective of the admission caller's later cancellation.
type storeCore struct {
	line                chan struct{}
	closing             atomic.Bool
	closeOnce           sync.Once
	closeDone           chan struct{}
	closeErr            error
	poisoned            bool
	sessionOwned        bool
	delegateSession     bool
	delegateCloseAccess bool
	// ownershipMu also protects poison and the reservation scalar for Session
	// read admission. It is never held across backend work.
	ownershipMu          sync.Mutex
	readHighWater        uint64
	state                Snapshot
	limits               Limits
	ordinal              uint64
	appendFrame          func(byte, uint64, uint64, []byte) error
	appendFrames         func([]storageFrame) error
	finish               func() error
	volatileReservations bool // canonical SQLite commits the allocator with accepted writes
	readOnly             bool
	refreshRead          func() error
}

// initialState is the original raw Storage state: it holds no records. The
// allocator starts at the reserved root ID so minting never reuses it, but the
// reserved root conversation is bootstrapped by its owner (Harness.Root), not
// fabricated by Storage.
func initialState() Snapshot {
	return Snapshot{HighWater: 1, Conversations: map[ID]Conversation{}, Entries: map[ID]Entry{}, Tasks: map[ID]Task{}, Submissions: map[ID]Submission{}, Documents: map[ID]Document{}}
}
func newCore(l Limits) *storeCore {
	c := &storeCore{line: make(chan struct{}, 1), closeDone: make(chan struct{}), state: initialState(), limits: l, ordinal: 1}
	c.line <- struct{}{}
	return c
}
func (c *storeCore) enter(ctx context.Context) error {
	if ctx == nil {
		return reject("nil context")
	}
	if c.closing.Load() {
		return ErrClosed
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.line:
	}
	if c.closing.Load() {
		c.leave()
		return ErrClosed
	}
	if c.poisoned {
		c.leave()
		return ErrPoisoned
	}
	if err := ctx.Err(); err != nil {
		c.leave()
		return err
	}
	if c.refreshRead != nil {
		if err := c.refreshRead(); err != nil {
			c.leave()
			return err
		}
	}
	return nil
}
func (c *storeCore) leave() { c.line <- struct{}{} }

// sessionReadAdmission checks native health without joining the storage writer.
// The caller owns the Session line and reads only its immutable publication
// image. Raw storage readers and wrappers retain ordinary writer admission.
func (c *storeCore) sessionReadAdmission(ctx context.Context) (uint64, error) {
	if ctx == nil {
		return 0, reject("nil context")
	}
	c.ownershipMu.Lock()
	defer c.ownershipMu.Unlock()
	if c.closing.Load() {
		return 0, ErrClosed
	}
	if c.poisoned {
		return 0, ErrPoisoned
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return c.readHighWater, nil
}

// poison is called with the storage line held. Native Session read admission
// must observe the same failure without acquiring that line.
func (c *storeCore) poison() {
	c.ownershipMu.Lock()
	c.poisoned = true
	c.ownershipMu.Unlock()
}
func (c *storeCore) Limits() (Limits, error) {
	if err := c.enter(context.Background()); err != nil {
		return Limits{}, err
	}
	defer c.leave()
	return c.limits, nil
}
func (c *storeCore) claim() error {
	if err := c.enter(context.Background()); err != nil {
		return err
	}
	defer c.leave()
	c.ownershipMu.Lock()
	defer c.ownershipMu.Unlock()
	if c.closing.Load() {
		return ErrClosed
	}
	if c.sessionOwned || c.delegateSession {
		return ErrOwned
	}
	c.sessionOwned = true
	// Recovery and image import finish before claim. Subsequent reservations
	// update this scalar only after successful settlement.
	c.readHighWater = c.state.HighWater
	return nil
}

func (c *storeCore) claimDelegate() error {
	c.ownershipMu.Lock()
	defer c.ownershipMu.Unlock()
	if c.closing.Load() {
		return ErrClosed
	}
	if c.sessionOwned || c.delegateSession {
		return ErrOwned
	}
	c.delegateSession = true
	return nil
}

func (c *storeCore) authorizeDelegateClose() {
	c.ownershipMu.Lock()
	c.delegateCloseAccess = true
	c.ownershipMu.Unlock()
}

func (c *storeCore) releaseDelegate() {
	c.ownershipMu.Lock()
	c.delegateCloseAccess = false
	c.delegateSession = false
	c.ownershipMu.Unlock()
}

func (c *storeCore) Close(ctx context.Context) error { return c.close(ctx, false) }
func (c *storeCore) close(ctx context.Context, owned bool) error {
	if ctx == nil {
		return reject("nil context")
	}
	// Close must work even after poison, while the writer capability stays private.
	// Seal before waiting for admitted writes, on a separate ownership fence.
	c.ownershipMu.Lock()
	if !owned && (c.sessionOwned || c.delegateSession && !c.delegateCloseAccess) {
		c.ownershipMu.Unlock()
		return ErrOwned
	}
	c.closing.Store(true)
	c.ownershipMu.Unlock()
	c.closeOnce.Do(func() {
		c.closing.Store(true)
		go func() {
			<-c.line
			if c.finish != nil {
				c.closeErr = c.finish()
			}
			close(c.closeDone)
			c.leave()
		}()
	})
	select {
	case <-c.closeDone:
		return c.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *storeCore) settle(typ byte, high uint64, payload []byte) error {
	if c.ordinal >= MaxID {
		return reject("frame ordinal exhausted")
	}
	if c.appendFrame != nil {
		if err := c.appendFrame(typ, c.ordinal+1, high, payload); err != nil {
			return c.settlementError(err)
		}
	}
	c.ordinal++
	return nil
}

// confirmedSQLiteAbort separates unsettled writes from failures that did not
// begin or were rolled back by SQLite. Only the caller needs the cause.
type confirmedSQLiteAbort struct{ cause error }

func (e *confirmedSQLiteAbort) Error() string { return e.cause.Error() }

func (c *storeCore) settlementError(err error) error {
	var aborted *confirmedSQLiteAbort
	if errors.As(err, &aborted) {
		return aborted.cause
	}
	var rejected *StorageRejected
	if errors.As(err, &rejected) {
		return err
	}
	c.poison()
	// The store is poisoned, but the value the append reported is still the
	// failure the original would have thrown. It stays reachable through the error
	// chain next to the poison marker, without changing the diagnostic text.
	return &poisonedSettlement{cause: err, failure: asFailure(err)}
}

// poisonedSettlement reports an uncertain append settlement. It matches
// ErrPoisoned as before and also carries the reported failure value, so a caller
// can recover the original value without any change to the message.
type poisonedSettlement struct {
	cause   error
	failure *Failure
}

func (e *poisonedSettlement) Error() string {
	return ErrPoisoned.Error() + ": append settlement failed"
}
func (e *poisonedSettlement) Unwrap() []error { return []error{ErrPoisoned, e.failure} }
func (e *poisonedSettlement) Failure() *Failure {
	if e == nil {
		return nil
	}
	return e.failure
}
func (c *storeCore) MintID(ctx context.Context) (ID, error) { return c.mintID(ctx, false) }
func (c *storeCore) mintID(ctx context.Context, owned bool) (ID, error) {
	if err := c.enter(ctx); err != nil {
		return 0, err
	}
	defer c.leave()
	if c.readOnly {
		return 0, ErrReadOnlyStorage
	}
	if c.sessionOwned && !owned {
		return 0, ErrOwned
	}
	if c.state.HighWater >= MaxID || c.ordinal >= MaxID {
		return 0, reject("allocator exhausted")
	}
	id := c.state.HighWater + 1
	p, err := encodeBounded(reservation{First: id, Last: id}, c.limits, c.limits.MaxFramePayloadBytes)
	if err != nil {
		return 0, err
	}
	if !c.volatileReservations {
		if err := c.settle(1, id, p); err != nil {
			return 0, err
		}
	}
	c.ownershipMu.Lock()
	c.state.HighWater = id
	c.readHighWater = id
	c.ownershipMu.Unlock()
	return ID(id), nil
}
func (c *storeCore) Apply(ctx context.Context, b Batch) (uint64, error) {
	return c.apply(ctx, b, false)
}
func (c *storeCore) apply(ctx context.Context, b Batch, owned bool) (uint64, error) {
	result, err := c.commitBatches(ctx, []Batch{b}, nil, owned)
	if err != nil {
		return 0, err
	}
	if err := result.refusalError(); err != nil {
		return 0, err
	}
	return result.lastSeq, nil
}

type reservation struct {
	First uint64 `json:"first"`
	Last  uint64 `json:"last"`
}
type commitRecord struct {
	Seq    uint64  `json:"seq"`
	Writes []Write `json:"writes"`
}

// Public low-level batches have the same strict object ownership policy as Tx;
// accepting a struct through the trusted DTO envelope must not grant document
// input a custom native representation or marshaler authority.
func validateBatchJSON(b Batch, l Limits) error {
	if b.Writes == nil || len(b.Writes) > l.MaxWrites {
		return reject("invalid write count")
	}
	for _, w := range b.Writes {
		switch w.Op {
		case "create-conversation", "append-entry", "put-task", "put-submission", "put-document", "retire-document", "copy-document", "delta-document":
		default:
			return ErrUnsupported
		}
		if w.Delta != nil {
			if _, err := ownOperations(w.Delta.Ops, l); err != nil {
				return err
			}
		}
		var value JSON
		switch {
		case w.Entry != nil:
			if _, e := copyEntry(*w.Entry, l); e != nil {
				return e
			}
			continue
		case w.Task != nil:
			if _, e := copyTask(*w.Task, l); e != nil {
				return e
			}
			continue
		case w.Submission != nil:
			value = w.Submission.Value
		case w.Document != nil && w.Op != "retire-document" && w.Op != "copy-document":
			value = w.Document.Value
		default:
			continue
		}
		if _, e := copyObject(value, l); e != nil {
			return e
		}
	}
	return nil
}

// candidateTables is private copy-on-write preparation over an already-owned
// immutable base. Every table is copied; unchanged nested JSON stays read-only.
// New writes have been detached by Apply/Tx before reaching prepare. Updating a
// record replaces its copied DTO; no preparation path mutates a shared value.
// Never return this candidate through a public read or retained memory image.
func candidateTables(s Snapshot) Snapshot {
	n := Snapshot{Seq: s.Seq, HighWater: s.HighWater, retained: s.retained, Conversations: make(map[ID]Conversation, len(s.Conversations)), Entries: make(map[ID]Entry, len(s.Entries)), Tasks: maps.Clone(s.Tasks), Submissions: make(map[ID]Submission, len(s.Submissions)), Documents: make(map[ID]Document, len(s.Documents))}
	for id, v := range s.Conversations {
		n.Conversations[id] = v
	}
	for id, v := range s.Entries {
		n.Entries[id] = v
	}
	if n.Tasks == nil {
		n.Tasks = make(map[ID]Task)
	}
	for id, v := range s.Submissions {
		n.Submissions[id] = v
	}
	for id, v := range s.Documents {
		n.Documents[id] = v
	}
	n.DocumentRevisions = make(map[ID][]DocumentRevision, len(s.DocumentRevisions))
	for id, revisions := range s.DocumentRevisions {
		n.DocumentRevisions[id] = revisions // immutable until replaced, never appended in place
	}
	return n
}

// cloneState is the strict deep-detachment boundary for public reads and images.
// Original SQLite retains retired document identity without a current value
// or version. Rewindable revisions, if any, remain a separate history.
func documentMetadataOnly(d Document) bool {
	return d.Retired && d.Value == nil && d.Version == 0
}

func cloneState(s Snapshot, l Limits) (Snapshot, error) {
	n := candidateTables(s)
	n.retained = nil // detached public maps cannot retain a trusted immutable cache
	for id, v := range s.Entries {
		owned, e := copyEntry(v, l)
		if e != nil {
			return Snapshot{}, e
		}
		n.Entries[id] = owned
	}
	for id, v := range s.Tasks {
		owned, e := copyTaskReplay(v, l)
		if e != nil {
			return Snapshot{}, e
		}
		n.Tasks[id] = owned
	}
	for id, v := range s.Submissions {
		x, e := copyObject(v.Value, l)
		if e != nil {
			return Snapshot{}, e
		}
		v.Value = x
		v.Trace = copyTelemetryCarrier(v.Trace)
		n.Submissions[id] = v
	}
	for id, v := range s.Documents {
		if !documentMetadataOnly(v) {
			x, e := copyObject(v.Value, l)
			if e != nil {
				return Snapshot{}, e
			}
			v.Value = x
		}
		n.Documents[id] = v
	}
	for id, revisions := range s.DocumentRevisions {
		owned := make([]DocumentRevision, len(revisions))
		for i, revision := range revisions {
			if revision.Kind == "delta" {
				x, e := ownOperations(revision.Ops, l)
				if e != nil {
					return Snapshot{}, e
				}
				revision.Ops = x
			} else {
				x, e := copyObject(revision.Value, l)
				if e != nil {
					return Snapshot{}, e
				}
				revision.Value = x
			}
			owned[i] = revision
		}
		n.DocumentRevisions[id] = owned
	}
	return n, nil
}
func (c *storeCore) Snapshot(ctx context.Context) (Snapshot, error) {
	if err := c.enter(ctx); err != nil {
		return Snapshot{}, err
	}
	defer c.leave()
	return cloneState(c.state, c.limits)
}

func prepare(s Snapshot, r commitRecord, l Limits) (Snapshot, error) {
	return prepareWithReferences(s, r, l, true)
}
func prepareWithReferences(s Snapshot, r commitRecord, l Limits, final bool) (Snapshot, error) {
	return prepareRecord(s, r, l, final, false, true)
}

// prepareExplicit is the raw Storage rule from pi-durable v1.5.0: an unused
// explicit ID in the safe-integer domain is accepted and the allocator rises
// to the highest such ID in the same atomic commit. Session-owned writers keep
// native reservation through prepare/prepareWithReferences.
func prepareExplicit(s Snapshot, r commitRecord, l Limits) (Snapshot, error) {
	return prepareRecord(s, r, l, true, true, true)
}
func prepareReplay(s Snapshot, r commitRecord, l Limits) (Snapshot, error) {
	return prepareRecordMode(s, r, l, true, true, true, true)
}
func prepareRecord(s Snapshot, r commitRecord, l Limits, final, explicit, contiguous bool) (Snapshot, error) {
	return prepareRecordMode(s, r, l, final, explicit, contiguous, false)
}
func prepareRecordMode(s Snapshot, r commitRecord, l Limits, final, explicit, contiguous, replay bool) (Snapshot, error) {
	if r.Seq <= s.Seq || r.Seq > MaxID || (contiguous && r.Seq != s.Seq+1) {
		return Snapshot{}, reject("invalid commit sequence")
	}
	if r.Writes == nil || len(r.Writes) > l.MaxWrites {
		return Snapshot{}, reject("invalid write count")
	}
	if !replay && canPatchNativeTasks(s, r.Writes, l) {
		return patchNativeTasks(s, r, l)
	}
	resolved, err := resolveDocumentCopies(s, r.Writes, l, final)
	if err != nil {
		return Snapshot{}, err
	}
	r.Writes = resolved
	n := candidateTables(s)
	n.Seq = r.Seq
	used := map[ID]string{}
	for id := range n.Conversations {
		used[id] = "conversation"
	}
	for id := range n.Entries {
		used[id] = "entry"
	}
	for id := range n.Tasks {
		used[id] = "task"
	}
	for id := range n.Submissions {
		used[id] = "submission"
	}
	for id := range n.Documents {
		used[id] = "document"
	}
	retirements := map[ID]Document{}
	deltaContent := map[ID]bool{}
	baseContent := map[ID]bool{}
	for i, w := range r.Writes {
		if _, err = encodeBounded(w, l, l.MaxRecordBytes); err != nil {
			return Snapshot{}, err
		}
		count := 0
		for _, present := range []bool{w.Conversation != nil, w.Entry != nil, w.Task != nil, w.Submission != nil, w.Document != nil, w.Delta != nil} {
			if present {
				count++
			}
		}
		if count != 1 || w.Source != nil {
			return Snapshot{}, reject("write union requires one record")
		}
		var id ID
		var kind string
		var replace bool
		switch w.Op {
		case "create-conversation":
			if w.Conversation == nil {
				return Snapshot{}, reject("write union mismatch")
			}
			id = w.Conversation.ID
			kind = "conversation"
		case "append-entry":
			if w.Entry == nil {
				return Snapshot{}, reject("write union mismatch")
			}
			id = w.Entry.ID
			kind = "entry"
		case "put-task":
			if w.Task == nil {
				return Snapshot{}, reject("write union mismatch")
			}
			id = w.Task.ID
			kind = "task"
			replace = true
		case "put-submission":
			if w.Submission == nil {
				return Snapshot{}, reject("write union mismatch")
			}
			id = w.Submission.ID
			kind = "submission"
			replace = true
		case "delta-document":
			if w.Delta == nil {
				return Snapshot{}, reject("write union mismatch")
			}
			id, kind, replace = w.Delta.ID, "document", true
		case "put-document", "retire-document":
			if w.Document == nil {
				return Snapshot{}, reject("write union mismatch")
			}
			id = w.Document.ID
			kind = "document"
			replace = true
		default:
			return Snapshot{}, fmt.Errorf("%w: command", ErrUnsupported)
		}
		if id < 1 || uint64(id) > MaxID || (!explicit && uint64(id) > s.HighWater) {
			return Snapshot{}, reject("unreserved ID")
		}
		if uint64(id) > n.HighWater {
			n.HighWater = uint64(id)
		}
		old, exists := used[id]
		if exists && (!replace || old != kind) {
			return Snapshot{}, reject("global ID collision or immutable record")
		}
		used[id] = kind
		switch w.Op {
		case "create-conversation":
			v := *w.Conversation
			if v.Parent != 0 && v.ParentAt == 0 {
				return Snapshot{}, fmt.Errorf("%w: fork requires an entry cutoff", ErrUnsupported)
			}
			n.Conversations[id] = v
		case "append-entry":
			v := *w.Entry
			if v.Seq != 0 || v.Position != 0 {
				return Snapshot{}, reject("entry placement is storage-owned")
			}
			v.Seq = r.Seq
			v.Position = uint64(i + 1)
			n.Entries[id] = v
		case "put-task":
			v, e := copyTaskMode(*w.Task, l, replay)
			if e != nil {
				return Snapshot{}, e
			}
			if old, ok := n.Tasks[id]; ok {
				// Canonical records replace completely. Legacy private-runtime
				// capability restrictions are checked by Tx, not raw storage.
				canonical := old.Execution != nil && old.Execution.Native != nil && v.Execution != nil && v.Execution.Native != nil
				if !canonical {
					if e = validateTaskReplacement(old, v, l); e != nil {
						return Snapshot{}, e
					}
				}
			}
			n.Tasks[id] = v
		case "put-submission":
			v := *w.Submission
			if old, ok := n.Submissions[id]; !explicit && ok && (old.Conversation != v.Conversation || old.RequestID != v.RequestID || old.hasRequestID() != v.hasRequestID() || old.Type != v.Type) {
				return Snapshot{}, reject("submission identity changed")
			}
			n.Submissions[id] = v
		case "delta-document":
			if deltaContent[id] || baseContent[id] {
				return Snapshot{}, reject("delta has multiple content commands")
			}
			deltaContent[id] = true
			delta := w.Delta
			v, ok := n.Documents[id]
			if !ok || v.Retired || delta.Version != v.Version || len(delta.Ops) == 0 {
				return Snapshot{}, reject("delta requires a live same-version base and nonempty ops")
			}
			value, e := ApplyOperations(v.Value, delta.Ops, l)
			if e != nil {
				return Snapshot{}, e
			}
			object, ok := value.(map[string]any)
			if !ok {
				return Snapshot{}, reject("delta document root must be object")
			}
			if (v.Kind == codemodeStoreStartKind || v.Kind == codemodeStoreResultKind) && !equalJSONValue(v.Value, JSON(object)) {
				return Snapshot{}, reject("codemode store part changed")
			}
			if v.Kind == codemodeRunKind || v.Kind == codemodeJournalKind || v.Kind == codemodeImageChunkKind {
				next := v
				next.Value = JSON(object)
				if err := validateGroupedCodemodeJournalSeal(n, v, next, l); err != nil {
					return Snapshot{}, err
				}
				if err := validateCodemodeReplacement(v, next, l); err != nil {
					return Snapshot{}, err
				}
			}
			if v.Kind == nestedCallDocument && !canonicalToolRecord(n.Tasks[v.Owner]) {
				next := v
				next.Value = JSON(object)
				if err := validateNestedDocumentReplacement(v, next, l); err != nil {
					return Snapshot{}, err
				}
			}
			v.Value = JSON(object)
			if v.DeltasSinceBase >= MaxID {
				return Snapshot{}, reject("delta count exhausted")
			}
			v.DeltasSinceBase++
			n.Documents[id] = v
			revisions := append([]DocumentRevision(nil), n.DocumentRevisions[id]...)
			if len(revisions) == 0 {
				// A public Storage projection can see the current value and its
				// count without access to the individual revisions behind it.
				old := s.Documents[id]
				revisions = append(revisions, DocumentRevision{Seq: s.Seq, Version: old.Version, Value: old.Value, prefixDeltas: old.DeltasSinceBase})
			}
			n.DocumentRevisions[id] = append(revisions, DocumentRevision{Seq: r.Seq, Version: v.Version, Kind: "delta", Ops: delta.Ops})
		case "put-document":
			if deltaContent[id] {
				return Snapshot{}, reject("delta has multiple content commands")
			}
			baseContent[id] = true
			v := *w.Document
			if v.DeltasSinceBase != 0 {
				return Snapshot{}, reject("delta count is storage-owned")
			}
			v.DeltasSinceBase = 0
			if v.Retired {
				return Snapshot{}, reject("use explicit retirement")
			}
			if err := validDocumentPolicy(v); err != nil {
				return Snapshot{}, err
			}
			if old, ok := n.Documents[id]; ok {
				if (old.Kind == codemodeStoreStartKind || old.Kind == codemodeStoreResultKind) && !equalJSONValue(old.Value, v.Value) {
					return Snapshot{}, reject("codemode store part changed")
				}
				if old.Kind == codemodeRunKind || old.Kind == codemodeJournalKind || old.Kind == codemodeImageChunkKind {
					if err := validateGroupedCodemodeJournalSeal(n, old, v, l); err != nil {
						return Snapshot{}, err
					}
					if err := validateCodemodeReplacement(old, v, l); err != nil {
						return Snapshot{}, err
					}
				}
				if old.Kind == nestedCallDocument && !canonicalToolRecord(n.Tasks[v.Owner]) {
					if err := validateNestedDocumentReplacement(old, v, l); err != nil {
						return Snapshot{}, err
					}
				}
				if old.Retired || !sameAddress(old, v) || documentHistory(old) != documentHistory(v) || documentFork(old) != documentFork(v) || (v.CreatedAt != 0 && v.CreatedAt != old.CreatedAt) || v.RetiredAt != 0 {
					return Snapshot{}, reject("document identity changed or retired")
				}
				v.CreatedAt = old.CreatedAt
			} else {
				if v.CreatedAt != 0 || v.RetiredAt != 0 {
					return Snapshot{}, reject("document lifecycle is storage-owned")
				}
				v.CreatedAt = r.Seq
			}
			n.Documents[id] = v
			revision := DocumentRevision{Seq: r.Seq, Version: v.Version, Value: v.Value}
			if documentHistory(v) == "rewindable" {
				revisions := append([]DocumentRevision(nil), n.DocumentRevisions[id]...)
				if len(revisions) > 0 && revisions[len(revisions)-1].Seq == r.Seq {
					revisions = revisions[:len(revisions)-1]
				}
				n.DocumentRevisions[id] = append(revisions, revision)
			} else {
				// A checkpoint discards only a latest-only tail. Keep its newest
				// full base so later delta count/replay is storage-derived.
				if _, retained := n.DocumentRevisions[id]; retained {
					n.DocumentRevisions[id] = []DocumentRevision{revision}
				}
			}
		case "retire-document":
			if _, duplicate := retirements[id]; duplicate {
				return Snapshot{}, reject("duplicate retirement")
			}
			retirements[id] = *w.Document
		}
	}
	// Retirement and content form one lifecycle action, independent of write
	// order. Preserve original entry positions while stamping empty lifetimes.
	for id, retirement := range retirements {
		v, ok := n.Documents[id]
		if !ok || v.Retired || !sameAddress(v, retirement) {
			return Snapshot{}, reject("unknown document incarnation")
		}
		v.Retired, v.RetiredAt = true, r.Seq
		n.Documents[id] = v
		if documentHistory(v) != "rewindable" {
			delete(n.DocumentRevisions, id)
		}
	}
	created := map[ID]bool{}
	for _, w := range r.Writes {
		if w.Op == "create-conversation" && w.Conversation != nil {
			created[w.Conversation.ID] = true
		}
	}
	deriveConversationOwners(&n, created)
	if err = validateStateMode(&n, l, final, s, r.Writes, !explicit, explicit, replay); err != nil {
		return Snapshot{}, err
	}
	return n, nil
}
func sameAddress(a, b Document) bool {
	return documentAddress(a) == documentAddress(b)
}
func validKind(s string) bool {
	if len(s) < 1 || len(s) > 128 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}
func validStatus(s string) bool {
	switch s {
	case "pending", "running", "waiting", "sleeping", "completing", "done", "failed", "aborted":
		return true
	}
	return false
}
func validateStateMode(candidate *Snapshot, l Limits, final bool, prior Snapshot, writes []Write, runtimeTasks, rawLinks, replay bool) error {
	s := *candidate
	changed := map[retainedKey]bool{}
	for _, write := range writes {
		switch {
		case write.Conversation != nil:
			changed[retainedKey{"conversation", write.Conversation.ID}] = true
		case write.Entry != nil:
			changed[retainedKey{"entry", write.Entry.ID}] = true
		case write.Task != nil:
			changed[retainedKey{"task", write.Task.ID}] = true
		case write.Submission != nil:
			changed[retainedKey{"submission", write.Submission.ID}] = true
		case write.Document != nil:
			changed[retainedKey{"document", write.Document.ID}] = true
		case write.Delta != nil:
			changed[retainedKey{"document", write.Delta.ID}] = true
		}
	}
	// Unchanged records have already passed their JSON/shape/history checks.
	// Global references and retained budgets still run for every candidate.
	changedEntries, changedTasks, changedDocuments := map[ID]bool{}, map[ID]bool{}, map[ID]bool{}
	for _, write := range writes {
		if write.Entry != nil {
			changedEntries[write.Entry.ID] = true
		}
		if write.Task != nil {
			changedTasks[write.Task.ID] = true
		}
		if write.Document != nil {
			changedDocuments[write.Document.ID] = true
		}
		if write.Delta != nil {
			changedDocuments[write.Delta.ID] = true
		}
	}
	revisionCount := 0
	for _, revisions := range s.DocumentRevisions {
		revisionCount += len(revisions)
	}
	if len(s.Conversations)+len(s.Entries)+len(s.Tasks)+len(s.Submissions)+len(s.Documents)+revisionCount > l.MaxRecords {
		return reject("live record limit")
	}
	existsConv := func(id ID) bool { _, ok := s.Conversations[id]; return ok }
	existsTask := func(id ID) bool { _, ok := s.Tasks[id]; return ok }
	for _, v := range s.Conversations {
		if uint64(v.Owner) > MaxID || (final && v.Owner != 0 && !existsTask(v.Owner)) {
			return reject("conversation owner missing")
		}
	}
	if err := validateAncestry(s, final); err != nil {
		return err
	}
	// Storage treats entry links as raw IDs; only Session owns their
	// visibility and referential checks.
	checkEntryLinks := final && !rawLinks
	for _, v := range s.Entries {
		// EntryRecord.kind is any string, including empty. Only defineEntry's
		// typed token requires a non-empty kind. model/data are optional and
		// there is no required native Value payload.
		if uint64(v.Conversation) > MaxID || uint64(v.Head) > MaxID || (checkEntryLinks && !existsConv(v.Conversation)) {
			return reject("invalid entry")
		}
		if prior.retained == nil || changedEntries[v.ID] {
			if _, e := copyEntry(v, l); e != nil {
				return e
			}
		}
		if uint64(v.ByTask) > MaxID || (checkEntryLinks && v.ByTask != 0 && !existsTask(v.ByTask)) {
			return reject("entry task missing")
		}
		for _, edit := range v.Edits {
			if checkEntryLinks && (!entryVisible(s, v.Conversation, edit.Target) || edit.Target > v.ID) {
				return reject("context edit target not visible")
			}
		}
		if !rawLinks && v.Head != 0 && (v.Head > v.ID || (final && !entryVisible(s, v.Conversation, v.Head))) {
			return reject("entry head is not visible at marker")
		}
	}
	var ownerValidation ownershipValidation
	for _, v := range s.Tasks {
		if final && (!rawLinks || v.Execution == nil || v.Execution.Native == nil) && (!existsConv(v.Conversation) || (v.Owner != 0 && !existsTask(v.Owner))) {
			return reject("invalid task")
		}
		if prior.retained == nil || changedTasks[v.ID] {
			if err := validateTaskRecordMode(v, l, replay); err != nil {
				return err
			}
		}
		if final && v.Execution != nil && (runtimeTasks || v.Execution.Native == nil) {
			if err := validateTaskReferences(s, v, l); err != nil {
				return err
			}
			if err := ownerValidation.combined(s, v.ID); err != nil {
				return err
			}
		}
	}
	// Ownership edges cannot contain cycles, including forward same-batch edges.
	var taskEdges ownershipValidation
	for id := range s.Tasks {
		if err := taskEdges.walk(ownershipNode{task: true, id: id}, func(node ownershipNode) (ownershipNode, error) {
			return ownershipNode{task: true, id: s.Tasks[node.id].Owner}, nil
		}, "task ownership cycle"); err != nil {
			return err
		}
	}
	for _, v := range s.Submissions {
		if uint64(v.Conversation) > MaxID || (final && !rawLinks && !existsConv(v.Conversation)) || (v.Type != "follow-up" && v.Type != "steer" && v.Type != "write" && v.Type != "continue") || !validStatus(v.Status) || v.Value == nil || len(v.RequestID) > l.MaxRequestIDBytes {
			return reject("invalid submission")
		}
		if v.Trace != nil && *v.Trace == nil {
			return reject("submission trace must be an object of strings")
		}
		if v.Type == "continue" {
			if err := validateContinueSubmission(v); err != nil {
				return err
			}
		}
		if raw, present := v.Value["taskId"]; present {
			number, ok := exactNumber(raw)
			if !ok || !number.IsInt() || number.Sign() <= 0 || !number.Num().IsUint64() || number.Num().Uint64() > MaxID || !terminalStatus(v.Status) {
				return reject("submission outcome task id")
			}
			if final {
				task, ok := s.Tasks[ID(number.Num().Uint64())]
				if !ok || task.Kind != "pi.generation" || task.Conversation != v.Conversation {
					return reject("submission outcome task missing")
				}
			}
		}
	}
	addresses := map[DocumentAddress]ID{}
	for _, v := range s.Documents {
		// A commit may carry forward a metadata-only tombstone loaded from
		// SQLite, but cannot create one or introduce one via a frame checkpoint.
		old := prior.Documents[v.ID]
		metadataOnly := documentMetadataOnly(v) && documentMetadataOnly(old) && v.RetiredAt == old.RetiredAt && v.CreatedAt == old.CreatedAt && sameAddress(v, old)
		if !validDocumentKind(v.Kind) || (!metadataOnly && (v.Version < 1 || v.Version > MaxID || v.Value == nil)) || v.CreatedAt == 0 || v.CreatedAt > s.Seq || v.RetiredAt > s.Seq || (v.Retired != (v.RetiredAt != 0)) || (v.RetiredAt != 0 && v.RetiredAt < v.CreatedAt) {
			return reject("invalid document")
		}
		if err := validDocumentPolicy(v); err != nil {
			return err
		}
		switch v.Scope {
		case "session":
			if v.Owner != 0 {
				return reject("session scope owner")
			}
		case "conversation":
			if uint64(v.Owner) > MaxID || (final && !rawLinks && !existsConv(v.Owner)) {
				return reject("conversation document owner missing")
			}
		case "task":
			if uint64(v.Owner) > MaxID || (final && !rawLinks && !existsTask(v.Owner)) {
				return reject("task document owner missing")
			}
		default:
			return reject("invalid scope")
		}
		if final && (v.Kind == codemodeStoreStartKind || v.Kind == codemodeStoreResultKind) {
			if err := validateCodemodeStorePart(s, v, l); err != nil {
				return err
			}
		}
		if final && !metadataOnly && (v.Kind == codemodeRunKind || v.Kind == codemodeJournalKind) {
			if err := validateCodemodeDocuments(s, v, l); err != nil {
				return err
			}
		}
		if !metadataOnly && (prior.retained == nil || changedDocuments[v.ID]) {
			if _, err := encodeBounded(v.Value, l, l.MaxDocumentBytes); err != nil {
				return err
			}
		}
		if !v.Retired {
			key := documentAddress(v)
			if _, ok := addresses[key]; ok {
				return reject("Document address already has a current incarnation")
			}
			addresses[key] = v.ID
		}
	}
	var retained int64
	cache := &retainedSizes{records: map[retainedKey]int{}, revisions: map[ID][]int{}}
	add := func(v any, size int) (int, error) {
		if size == 0 {
			p, e := encodeBounded(v, l, l.MaxRecordBytes)
			if e != nil {
				return 0, e
			}
			size = len(p)
		}
		retained += int64(size)
		if retained > l.MaxRetainedBytes {
			return 0, reject("retained data limit")
		}
		return size, nil
	}
	addRecord := func(kind string, id ID, value any) error {
		key := retainedKey{kind, id}
		size := 0
		if prior.retained != nil && !changed[key] {
			size = prior.retained.recordSize(key)
		}
		n, err := add(value, size)
		if err == nil {
			cache.records[key] = n
		}
		return err
	}
	for id, v := range s.Conversations {
		if e := addRecord("conversation", id, v); e != nil {
			return e
		}
	}
	for id, v := range s.Entries {
		if e := addRecord("entry", id, v); e != nil {
			return e
		}
	}
	for id, v := range s.Tasks {
		if e := addRecord("task", id, v); e != nil {
			return e
		}
	}
	for id, v := range s.Submissions {
		if e := addRecord("submission", id, v); e != nil {
			return e
		}
	}
	for id, v := range s.Documents {
		if e := addRecord("document", id, v); e != nil {
			return e
		}
	}
	for id, revisions := range s.DocumentRevisions {
		if _, ok := s.Documents[id]; !ok {
			return reject("revision document missing")
		}
		sizes := make([]int, len(revisions))
		addRevision := func(index int, revision DocumentRevision) error {
			size := 0
			// Rewindable histories append without modifying earlier revisions.
			if prior.retained != nil && (!changedDocuments[id] || documentHistory(s.Documents[id]) == "rewindable") && index < len(prior.retained.revisions[id]) {
				size = prior.retained.revisions[id][index]
			}
			n, err := add(revision, size)
			if err == nil {
				sizes[index] = n
			}
			return err
		}
		cache.revisions[id] = sizes
		if prior.retained != nil && !changedDocuments[id] && len(prior.DocumentRevisions[id]) == len(revisions) {
			for index, revision := range revisions {
				if e := addRevision(index, revision); e != nil {
					return e
				}
			}
			continue
		}
		var previous uint64
		var version uint64
		var count uint64
		var value JSON
		for index, revision := range revisions {
			if revision.Seq == 0 || revision.Seq <= previous || revision.Seq > s.Seq || revision.Version == 0 || revision.Version > MaxID || (revision.Kind != "delta" && revision.Value == nil) {
				return reject("invalid document revision")
			}
			previous = revision.Seq
			if revision.Kind == "delta" {
				if revision.Value != nil || len(revision.Ops) == 0 {
					return reject("invalid delta revision")
				}
				if value == nil || revision.Version != version {
					return reject("delta revision requires a same-version base")
				}
				applied, e := ApplyOperations(value, revision.Ops, l)
				if e != nil {
					return e
				}
				object, ok := applied.(map[string]any)
				if !ok {
					return reject("delta revision root must be object")
				}
				value = JSON(object)
				count++
			} else {
				if revision.Kind != "" && revision.Kind != "base" || len(revision.Ops) != 0 {
					return reject("invalid base revision")
				}
				if _, e := encodeBounded(revision.Value, l, l.MaxDocumentBytes); e != nil {
					return e
				}
				value, version, count = revision.Value, revision.Version, revision.prefixDeltas
			}
			if e := addRevision(index, revision); e != nil {
				return e
			}
		}
		if d := s.Documents[id]; len(revisions) > 0 && !documentMetadataOnly(d) {
			left, e := ownJSONValue(d.Value, l)
			if e != nil {
				return e
			}
			right, e := ownJSONValue(value, l)
			if e != nil {
				return e
			}
			if version != d.Version || count != d.DeltasSinceBase || !equalDeltaJSON(left, right) {
				return reject("document materialisation/count disagrees with revisions")
			}
		}
	}
	cache.total = retained
	if final && !rawLinks && l.MaxWrites > 1024 && len(s.Tasks) >= 1024 {
		cache.native = newNativePatchIndex(s, l)
	}
	candidate.retained = cache
	return nil
}

// Continue is the only entryless placed lifecycle. Keep its narrow payload
// checks separate from the existing input/write compatibility envelopes.
func validateContinueSubmission(sub Submission) error {
	for _, field := range []string{"placedEntry", "entry", "answer"} {
		if _, present := sub.Value[field]; present {
			return reject("continue submission has no entry or legacy receipt")
		}
	}
	answer, hasAnswer := sub.Value["answerEntry"]
	if sub.Status == "done" {
		id := submissionEntryID(answer)
		if id == 0 {
			return reject("continue submission answer is not visible")
		}
	} else if hasAnswer {
		return reject("only done continue submissions have an answer")
	}
	reason, hasReason := sub.Value["errorCode"]
	_, hasDetail := sub.Value["detail"]
	if terminalStatus(sub.Status) && sub.Status != "done" {
		if _, ok := reason.(string); !ok {
			return reject("unanswered continue submission requires a reason")
		}
	} else if hasReason || hasDetail {
		return reject("continue submission reason/detail requires unanswered status")
	}
	return nil
}

func checkPage(l Limits, n int) error {
	if n < 1 || n > l.MaxPage {
		return storageRequest("page limit outside persisted bounds")
	}
	return nil
}
func ids[V any](m map[ID]V) []ID {
	r := make([]ID, 0, len(m))
	for id := range m {
		r = append(r, id)
	}
	sort.Slice(r, func(i, j int) bool { return r[i] < r[j] })
	return r
}
func (c *storeCore) Documents(ctx context.Context, q Query) ([]Document, error) {
	if e := checkReadIDs(q.Conversation, q.Owner, q.After); e != nil {
		return nil, e
	}
	s, e := c.Snapshot(ctx)
	if e != nil {
		return nil, e
	}
	if e = checkPage(c.limits, q.Limit); e != nil {
		return nil, e
	}
	r := []Document{}
	for _, id := range ids(s.Documents) {
		v := s.Documents[id]
		if id <= q.After || v.Retired || (q.Scope != "" && v.Scope != q.Scope) || (q.Owner != 0 && v.Owner != q.Owner) || ((q.KindSet || q.Kind != "") && v.Kind != q.Kind) || (q.Key != nil && v.Key != *q.Key) {
			continue
		}
		r = append(r, v)
		if len(r) == q.Limit {
			break
		}
	}
	return r, nil
}
