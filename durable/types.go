package durable

import (
	"context"
	"errors"
	"fmt"

	goai "github.com/rcarmo/go-ai"
)

// MaxID is the exact-integer ceiling shared with upstream JavaScript records.
const MaxID uint64 = 1<<53 - 1

type ID uint64
type ConversationID = ID
type EntryID = ID
type TaskID = ID
type SubmissionID = ID
type DocumentID = ID

type JSON map[string]any

var (
	ErrClosed           = errors.New("durable: closed")
	ErrReadOnlyStorage  = errors.New("durable: read-only storage")
	ErrPoisoned         = errors.New("durable: uncertain storage outcome; close and reopen required")
	ErrCorrupt          = errors.New("durable: corrupt journal")
	ErrUnsupported      = errors.New("durable: unsupported operation")
	ErrConversationBusy = errors.New("durable: conversation busy")
	ErrConversationIdle = errors.New("durable: conversation idle")
	ErrSealed           = errors.New("durable: transaction sealed")
	ErrConcurrent       = errors.New("durable: overlapping or reentrant transaction method")
	ErrOwned            = errors.New("durable: storage already owned in this process")
)

// ReadAfterWrite is the pinned transaction-table read fence. Documents remain
// accessible after table writes; caller table reads do not expose candidates.
type ReadAfterWrite struct{ Method string }

func (e *ReadAfterWrite) Error() string {
	if e.Method == "submit(tx, draft)" {
		return e.Method + " cannot read tables after the first table write"
	}
	return "Tx." + e.Method + "() cannot read tables after the first table write"
}

// ReadOnlySession reports an operation refused by a read-only Harness.
type ReadOnlySession struct{ Operation string }

func (e *ReadOnlySession) Error() string { return "Read-only Harness: " + e.Operation + " refused" }

// StorageRejected establishes that no write was admitted for this operation.
// Post-admission I/O errors instead poison storage; a failed return never proves
// that such an uncertain frame will be absent after reopen.
type StorageRejected struct{ Reason string }

func (e *StorageRejected) Error() string { return "durable: rejected: " + e.Reason }
func reject(reason string) error         { return &StorageRejected{Reason: reason} }

// StorageRequestError identifies an invalid read with no durable effect. It
// unwraps to the native rejection type for existing error inspection. A commit
// or ID-reservation error is never made recoverable by this type alone.
type StorageRequestError struct{ Reason string }

func (e *StorageRequestError) Error() string { return "durable: invalid storage request: " + e.Reason }
func (e *StorageRequestError) Unwrap() error { return &StorageRejected{Reason: e.Reason} }
func storageRequest(reason string) error     { return &StorageRequestError{Reason: reason} }

// requestValidation classifies caller argument validation at read boundaries.
// Do not apply it to persisted-state materialisation or write validation.
func requestValidation(err error) error {
	var rejected *StorageRejected
	if errors.As(err, &rejected) {
		return storageRequest(rejected.Reason)
	}
	return err
}
func checkReadIDs(values ...ID) error {
	for _, id := range values {
		if uint64(id) > MaxID {
			return storageRequest("read ID outside exact integer bounds")
		}
	}
	return nil
}

// Limits are persisted at journal creation. Zero-valued options select defaults;
// explicit options on reopen must exactly match the persisted policy.
type Limits struct {
	MaxFramePayloadBytes int   `json:"maxFramePayloadBytes"`
	MaxRecordBytes       int   `json:"maxRecordBytes"`
	MaxDocumentBytes     int   `json:"maxDocumentBytes"`
	MaxStringBytes       int   `json:"maxStringBytes"`
	MaxRequestIDBytes    int   `json:"maxRequestIDBytes"`
	MaxDepth             int   `json:"maxDepth"`
	MaxMembers           int   `json:"maxMembers"`
	MaxNodes             int   `json:"maxNodes"`
	MaxWrites            int   `json:"maxWrites"`
	MaxPage              int   `json:"maxPage"`
	MaxRecords           int   `json:"maxRecords"`
	MaxRetainedBytes     int64 `json:"maxRetainedBytes"`
	MaxJournalBytes      int64 `json:"maxJournalBytes"`
}

func DefaultLimits() Limits {
	return Limits{4 << 20, 512 << 10, 256 << 10, 256 << 10, 512, 32, 16 << 10, 131072, 256, 256, 100000, 32 << 20, 256 << 20}
}

// maximumDurableLimits bounds codecs that cannot receive a store-specific
// policy, including encoding/json on public records and crash witnesses.
func maximumDurableLimits() Limits {
	return Limits{16 << 20, 1 << 20, 1 << 20, 512 << 10, 4096, 64, 32768, 1048576, 32768, 4096, 1000000, 128 << 20, 4 << 30}
}
func (l Limits) validate() error {
	max := maximumDurableLimits()
	vals := []int64{int64(l.MaxFramePayloadBytes), int64(l.MaxRecordBytes), int64(l.MaxDocumentBytes), int64(l.MaxStringBytes), int64(l.MaxRequestIDBytes), int64(l.MaxDepth), int64(l.MaxMembers), int64(l.MaxNodes), int64(l.MaxWrites), int64(l.MaxPage), int64(l.MaxRecords), l.MaxRetainedBytes, l.MaxJournalBytes}
	caps := []int64{int64(max.MaxFramePayloadBytes), int64(max.MaxRecordBytes), int64(max.MaxDocumentBytes), int64(max.MaxStringBytes), int64(max.MaxRequestIDBytes), int64(max.MaxDepth), int64(max.MaxMembers), int64(max.MaxNodes), int64(max.MaxWrites), int64(max.MaxPage), int64(max.MaxRecords), max.MaxRetainedBytes, max.MaxJournalBytes}
	for i, v := range vals {
		if v <= 0 || v > caps[i] {
			return reject(fmt.Sprintf("limit %d outside v1 ceiling", i))
		}
	}
	if l.MaxDocumentBytes > l.MaxRecordBytes || l.MaxRecordBytes > l.MaxFramePayloadBytes || l.MaxStringBytes > l.MaxRecordBytes || l.MaxRequestIDBytes > l.MaxStringBytes || int64(l.MaxFramePayloadBytes)+72 > l.MaxJournalBytes {
		return reject("incoherent limits")
	}
	return nil
}

// Conversation has immutable ancestry. ParentAt is the inclusive entry-ID cutoff
// visible through Parent, not a commit sequence (later entries in the same commit
// are excluded). Owner names the creating task, independently of ancestry.
type Conversation struct {
	ID       ID     `json:"id"`
	Owner    ID     `json:"owner,omitempty"`
	Parent   ID     `json:"parent,omitempty"`
	Name     string `json:"name,omitempty"`
	ParentAt ID     `json:"parentAt,omitempty"`
	// OwnerConversation is the owner task's conversation. It is derived from
	// storage on every adoption and never persisted in the native envelope.
	OwnerConversation ID `json:"-"`
}

// StoredEntry is the original Storage.entry result. CommitSeq is the original
// durable sequence, including when Entry is read through a descendant's ancestry.
type StoredEntry struct {
	Entry     Entry  `json:"entry"`
	CommitSeq uint64 `json:"commitSeq"`
}

type Entry struct {
	publicDiagnosticData bool   `json:"-"` // detached public data, not a native placeholder
	ID                   ID     `json:"id"`
	Conversation         ID     `json:"conversation"`
	Kind                 string `json:"kind"`
	Value                JSON   `json:"value"`
	Seq                  uint64 `json:"seq,omitempty"`
	Position             uint64 `json:"position,omitempty"`
	// Head is the first visible entry contributing to active model context.
	// A marker may select itself; zero leaves the preceding marker unchanged.
	Head    ID               `json:"head,omitempty"`
	Data    any              `json:"data,omitempty"`
	HasData bool             `json:"hasData,omitempty"`
	Model   []MessageReceipt `json:"model,omitempty"`
	Edits   []ContextEdit    `json:"edits,omitempty"`
	ByTask  ID               `json:"byTask,omitempty"`
}

// Task retains the original native journal checkpoint envelope. Execution is
// absent in old journals; those records are never guessed into generic tasks.
// New readers accept old records. Old binaries reject new Execution fields.
type Task struct {
	ID           ID             `json:"id"`
	Conversation ID             `json:"conversation"`
	Owner        ID             `json:"owner,omitempty"`
	Kind         string         `json:"kind"`
	Status       string         `json:"status"`
	Checkpoint   JSON           `json:"checkpoint"`
	Execution    *TaskExecution `json:"execution,omitempty"`
	// Trace is an optional data-only TelemetryCarrier or the literal "root".
	Trace any `json:"trace,omitempty"`
	// A pointer preserves absent versus explicitly empty links.
	Links            *[]goai.TelemetryCarrier `json:"links,omitempty"`
	Restarts         uint64                   `json:"restarts,omitempty"`
	AbandonOnRestart bool                     `json:"abandonOnRestart,omitempty"`
	AbortReason      string                   `json:"abortReason,omitempty"` // restart; ordinary cancellation omits it
	// Optional Unix millisecond lifecycle times. Old records keep these absent.
	StartedAt *int64 `json:"startedAt,omitempty"`
	EndedAt   *int64 `json:"endedAt,omitempty"`
}

// TaskValue explicitly distinguishes an absent field from a strict JSON null.
// Present must be true. Value accepts primitive, array, object or null roots;
// executable/custom-marshaler values never cross the task ownership boundary.
type TaskValue struct {
	Present bool `json:"present"`
	Value   any  `json:"value"`
}

type TaskOutcomeError struct {
	Message string     `json:"message"`
	Detail  *TaskValue `json:"detail,omitempty"`
}

type TaskOutcome struct {
	Status            string            `json:"status"`
	Result            *TaskValue        `json:"result,omitempty"`
	Error             *TaskOutcomeError `json:"error,omitempty"`
	Reason            string            `json:"reason,omitempty"`
	wireReasonPresent bool
}

// TaskState is a strict union. Live states own an object checkpoint. Outcomes
// have no checkpoint/memos; waiting additionally owns On and Policy.
// WakeReason records why a suspended task resumed.
type WakeReason struct {
	Reason string `json:"reason"`
	Signal string `json:"signal,omitempty"`
	Key    string `json:"key,omitempty"`
	Ended  []ID   `json:"ended,omitempty"`
}

type TaskState struct {
	checkpoint JSON
	// OpaqueTerminal holds an uninterpreted terminal payload from the storage
	// record. It is not a valid outcome for a task phase to return.
	OpaqueTerminal JSON `json:"opaqueTerminal,omitempty"`
	// Source endedByCrashes marks the returned state, never its stored copy.
	endedByCrashes string
	Until          *int64       `json:"until,omitempty"` // optional epoch-millisecond sleep deadline
	Signals        []SignalKey  `json:"signals,omitempty"`
	Wake           *WakeReason  `json:"wake,omitempty"`
	Status         string       `json:"status"`
	Checkpoint     any          `json:"checkpoint,omitempty"`
	On             []ID         `json:"on,omitempty"`
	Policy         string       `json:"policy,omitempty"`
	Outcome        *TaskOutcome `json:"outcome,omitempty"`
}

type NativeTaskExecution struct {
	Version        uint64                `json:"version"`
	Input          *TaskValue            `json:"input"`
	Background     bool                  `json:"background"`
	AbortRequested bool                  `json:"abortRequested"`
	Memos          map[string]*TaskValue `json:"memos,omitempty"`
	State          TaskState             `json:"state"`
}

// BuiltinTaskHold is a private-adapter disposition, not executable authority.
// Receipt actions identify an already committed receipt and spend; finalising
// them performs deterministic cleanup only, never a host callback or effect.
type BuiltinTaskHold struct {
	Stage        string      `json:"stage"` // held or final
	Action       string      `json:"action"`
	Outcome      TaskOutcome `json:"outcome"`
	FinalStatus  string      `json:"finalStatus"`
	Entry        ID          `json:"entry,omitempty"`
	Submission   ID          `json:"submission,omitempty"`
	Conversation ID          `json:"conversation"`
	Owner        ID          `json:"owner,omitempty"`
	CallID       string      `json:"callId,omitempty"`
	// Answered cutoff retains queued inputs without recording a run failure.
	KeepQueued bool `json:"keepQueued,omitempty"`
}

type BuiltinTaskExecution struct {
	Background     bool                  `json:"background"`
	AbortRequested bool                  `json:"abortRequested"`
	Memos          map[string]*TaskValue `json:"memos,omitempty"`
	Hold           *BuiltinTaskHold      `json:"hold,omitempty"`
}

// Exactly one tag-matched variant may be present. Built-ins keep their single
// live checkpoint in Task.Checkpoint, including legacy cp.Abort/tool joins.
type TaskExecution struct {
	Tag     string                `json:"tag"`
	Native  *NativeTaskExecution  `json:"native,omitempty"`
	Builtin *BuiltinTaskExecution `json:"builtin,omitempty"`
}

// TaskRecord is a detached canonical runtime view. Legacy raw records remain
// available through Snapshot; their absent generic results are not invented.
type TaskRecord struct {
	checkpoint          JSON
	Restarts            uint64
	AbandonOnRestart    bool
	AbortReason         string
	StartedAt           *int64
	EndedAt             *int64
	ID                  ID
	Conversation        ID
	Owner               ID
	Kind                string
	Version             uint64
	Input               *TaskValue
	Background          bool
	AbortRequested      bool
	Memos               map[string]*TaskValue
	State               TaskState
	Trace               any                      `json:"trace,omitempty"`
	Links               *[]goai.TelemetryCarrier `json:"links,omitempty"`
	wireRestartsPresent bool
}

type TaskOwnership struct {
	Kind string // conversation or task; explicitly required
	Task ID
}

type TaskOptions struct {
	// Key is a durable ToolAPI.CreateTask identity, scoped to the calling tool.
	Key string
	// AbandonOnRestartSet distinguishes an explicit false from the ToolAPI default.
	AbandonOnRestartSet bool
	AbandonOnRestart    bool
	Conversation        ID
	Ownership           TaskOwnership
	Background          bool
	// Nil inherits the creating context; "root" explicitly stores no carrier.
	// Other values must be data-only string maps (TelemetryCarrier).
	Trace any                      `json:"trace,omitempty"`
	Links *[]goai.TelemetryCarrier `json:"links,omitempty"`
	// When non-nil, overrides Trace/Links: the first submission supplies the
	// parent (or root), and subsequent available carriers supply the links.
	SubmissionIDs []ID `json:"submissionIds,omitempty"`
}

type TaskInspection struct {
	Record   TaskRecord
	Kind     string // ready, running, waiting, sleeping, completing, blocked
	Until    *int64
	Reason   string
	Migrates bool
	On       []ID
}

type ConversationAbortOptions struct{ Background bool }

type HarnessInspection struct {
	Scheduling string // paused, running, closing
	Tasks      []TaskInspection
	// Native pending/running correspond to reference queued/placed states.
	Submissions []Submission
}

// TaskInspectionView preserves the existing Go helper result name.
type TaskInspectionView = HarnessInspection

// Submission type is follow-up or write. Steering is unsupported in M1a.
// Replacement preserves conversation, request ID and type identity.
type Submission struct {
	ID           ID     `json:"id"`
	Conversation ID     `json:"conversation"`
	RequestID    string `json:"requestId,omitempty"`
	// RequestIDPresent distinguishes a present empty key from absence. It is
	// encoded using the existing requestId field, never an extra storage field.
	RequestIDPresent bool   `json:"-"`
	Type             string `json:"type"`
	Status           string `json:"status"`
	Value            JSON   `json:"value"`
	// Trace is optional data-only propagation metadata; an empty carrier is
	// distinct from absence. Backend span objects are never stored here.
	Trace *goai.TelemetryCarrier `json:"trace,omitempty"`
}

// Document is a detached materialised incarnation at an exact scope/kind/key address.
// Retirement preserves its ID/history metadata but removes the current address.
type Document struct {
	ID      ID     `json:"id"`
	Scope   string `json:"scope"`
	Owner   ID     `json:"owner,omitempty"`
	Kind    string `json:"kind"`
	Key     string `json:"key"`
	Version uint64 `json:"version"`
	Value   JSON   `json:"value"`
	Retired bool   `json:"retired,omitempty"`
	// Family distinguishes a keyed member (including an empty key) from a
	// singleton. Non-empty legacy keys are also treated as family members.
	Family    bool   `json:"family,omitempty"`
	History   string `json:"history,omitempty"` // conversation: latest or rewindable
	Fork      string `json:"fork,omitempty"`    // conversation: initial, current or asOf
	CreatedAt uint64 `json:"createdAt,omitempty"`
	RetiredAt uint64 `json:"retiredAt,omitempty"`
	// DeltasSinceBase is storage-owned and excludes any uncommitted change.
	DeltasSinceBase uint64 `json:"deltasSinceBase,omitempty"`
}

// DocumentRevision is an immutable full base or same-version decoded delta.
// Legacy records with no Kind are bases; retained revisions allow exact point reads.
type DocumentRevision struct {
	// A local synthetic base for a public Storage projection carries its
	// already-materialized delta count, not fabricated storage revisions.
	prefixDeltas uint64
	Seq          uint64 `json:"seq"`
	Version      uint64 `json:"version"`
	Value        JSON   `json:"value,omitempty"`
	// Kind empty is a legacy full base. Delta revisions have Ops, no Value.
	Kind string      `json:"kind,omitempty"`
	Ops  []Operation `json:"ops,omitempty"`
}

// DocumentDelta identifies an existing incarnation, never its mutable policies.
type DocumentDelta struct {
	ID      ID          `json:"id"`
	Version uint64      `json:"version"`
	Ops     []Operation `json:"ops"`
}

// DocumentPoint selects current content or an exact historical commit. The zero
// value selects Seq0 (before the first commit), not current state.
type DocumentPoint struct {
	Current bool   `json:"current,omitempty"`
	Seq     uint64 `json:"seq,omitempty"`
}

func CurrentDocumentPoint() DocumentPoint { return DocumentPoint{Current: true} }

type DocumentCopySource struct {
	ID ID            `json:"id"`
	At DocumentPoint `json:"at"`
}

// Write is an explicit tagged command. Exactly its matching record is allowed.
// Entry/Conversation creations are immutable. Task and Submission are full
// replacements. Documents use explicit full bases, decoded deltas, copies or retirement.
type Write struct {
	copyValue    *Document           // exact historical read from a delegated Storage; never on wire
	Op           string              `json:"op"`
	Conversation *Conversation       `json:"conversation,omitempty"`
	Entry        *Entry              `json:"entry,omitempty"`
	Task         *Task               `json:"task,omitempty"`
	Submission   *Submission         `json:"submission,omitempty"`
	Document     *Document           `json:"document,omitempty"`
	Source       *DocumentCopySource `json:"source,omitempty"` // copy-document only
	Delta        *DocumentDelta      `json:"delta,omitempty"`  // delta-document only
}
type Batch struct {
	Writes []Write `json:"writes"`
}

// Snapshot is a detached, atomic adopted revision, including allocator metadata.
// Mutating its maps never changes storage. It is not a raw authority accessor.
type Snapshot struct {
	Seq               uint64                    `json:"seq"`
	HighWater         uint64                    `json:"highWater"`
	Conversations     map[ID]Conversation       `json:"conversations"`
	Entries           map[ID]Entry              `json:"entries"`
	Tasks             map[ID]Task               `json:"tasks"`
	Submissions       map[ID]Submission         `json:"submissions"`
	Documents         map[ID]Document           `json:"documents"`
	DocumentRevisions map[ID][]DocumentRevision `json:"documentRevisions,omitempty"`
	retained          *retainedSizes            // private immutable encoded-size cache; never persisted
}

type retainedSizes struct {
	records   map[retainedKey]int
	revisions map[ID][]int
	total     int64
	native    *nativePatchIndex
}
type retainedKey struct {
	kind string
	id   ID
}

type Query struct {
	Conversation ID
	Owner        ID
	Status       string
	Kind         string
	Scope        string
	Key          *string
	After        ID
	Limit        int
	// KindSet selects even an empty Kind for document queries.
	KindSet bool
}

// Storage acknowledgements follow append/sync settlement and state adoption.
// Implementations may reject canceled admission; cancellation after admission
// cannot end settlement. Reads reject after poison or close.
// StoragePublicationScope is an optional host capability of Storage. Publishing
// must call publish, synchronously or later, inside the host's own batch/scope.
// Nil completion denotes a synchronous scope ending when Publishing returns.
// An asynchronous host returns a channel closed at the end of its publication
// turn (after the callback and synchronous scope cleanup). This explicit Go
// boundary supplies the microtask boundary implicit in the JS host.
// A stored commit waits for the callback and scope turn before delivering host
// observations/outcomes or publishing the next part.
// Repeated invocation is ignored; a panic is reported and publication still runs
// once, because storage has already made the commit durable.
type StoragePublicationScope interface {
	Publishing(context.Context, func()) <-chan struct{}
}

type Storage interface {
	DocumentHistoryStorage
	MintID(context.Context) (ID, error)
	// Commit is the original public grouped persistence boundary: it stores the
	// batched command union in order and delivers one durability receipt per
	// stored batch before it resolves. It is not Session publication.
	Commit(context.Context, [][]StorageWrite, func(index int, seq uint64)) (CommitResult, error)
	// The 1.1.0 ordered scan contract is required of storage implementations.
	ScanConversations(context.Context, ConversationQuery, int, Cursor) (Page[Conversation], error)
	ScanEntries(context.Context, EntryQuery, int, Cursor) (Page[Entry], error)
	ScanTasks(context.Context, TaskQuery, int, Cursor) (Page[TaskRecord], error)
	ScanSubmissions(context.Context, SubmissionQuery, int, Cursor) (Page[SubmissionRecord], error)
	Conversation(context.Context, ID) (Conversation, bool, error)
	Entry(context.Context, ...ID) (StoredEntry, bool, error)
	FindLatestHeadMarker(context.Context, ID, ID) (Entry, bool, error)
	Task(context.Context, ID) (TaskRecord, bool, error)
	Submission(context.Context, ID) (SubmissionRecord, bool, error)
	SubmissionByRequest(context.Context, ID, string) (SubmissionRecord, bool, error)
	Close(context.Context) error
}
