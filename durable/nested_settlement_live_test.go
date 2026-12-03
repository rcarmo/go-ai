package durable

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/internal/jsonparse"
)

func TestNestedSettlementLiveSummaryAndScopedPrune(t *testing.T) {
	registry := NewRegistry()
	usage := &goai.Usage{Input: 1, Output: 2, TotalTokens: 3}
	register := func(name string, result ToolResult) {
		reg := wrapRegistration(name)
		reg.Callers = []string{"tools"}
		reg.Deferred = true
		reg.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) { return result, nil }
		if err := registry.Register(reg); err != nil {
			t.Fatal(err)
		}
	}
	register("grandchild", ToolResult{Content: "hidden"})
	echo := wrapRegistration("echo")
	echo.Callers = []string{"tools"}
	echo.Deferred = true
	echo.Execute = func(ctx context.Context, _ any, api *ToolAPI) (ToolResult, error) {
		if _, err := api.CallTool(ctx, "child", "grandchild", JSON{}); err != nil {
			return ToolResult{}, err
		}
		return ToolResult{Content: "ok"}, nil
	}
	if err := registry.Register(echo); err != nil {
		t.Fatal(err)
	}
	register("paid", ToolResult{Usage: usage})
	register("broken", ToolResult{Blocks: []goai.ContentBlock{{Type: "text", Text: "bad image"}, {Type: "image", Data: "AAAA", MimeType: "image/png"}}, IsError: true})
	register("verbose", ToolResult{Content: "ignored", IsError: true, Diagnostics: []ToolDiagnostic{{Severity: "error", Message: strings.Repeat("e", 600)}}})

	checked := make(chan struct{})
	releaseCaller := make(chan struct{})
	var checkedOnce sync.Once
	batch := wrapRegistration("batch")
	batch.Callers = []string{"model"}
	batch.Execute = func(ctx context.Context, _ any, api *ToolAPI) (ToolResult, error) {
		for _, name := range []string{"echo", "missing", "paid", "broken", "verbose"} {
			if _, err := api.CallToolAuto(ctx, name, JSON{}); err != nil {
				return ToolResult{}, err
			}
		}
		checkedOnce.Do(func() { close(checked) })
		<-releaseCaller
		return ToolResult{Content: "done"}, nil
	}
	if err := registry.Register(batch); err != nil {
		t.Fatal(err)
	}

	var requests int
	var roundHeldOnce sync.Once
	roundHeld := make(chan struct{})
	releaseRound := make(chan struct{})
	ref, options := setupFakeAPI(t, func(_ context.Context, _ *goai.Model, _ *goai.Context, _ *goai.StreamOptions) <-chan goai.Event {
		ch := make(chan goai.Event, 1)
		requests++
		if requests == 1 {
			ch <- toolAnswer("caller", "batch", JSON{})
			close(ch)
			return ch
		}
		go func() {
			roundHeldOnce.Do(func() { close(roundHeld) })
			<-releaseRound
			ch <- terminal("finished")
			close(ch)
		}()
		return ch
	})
	options.Registry = registry
	directory := t.TempDir()
	store, err := openSQLiteTestDirectory(directory, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	h := openHarness(t, store, options)
	cleanupTaskGates(t, releaseCaller, releaseRound)

	var mu sync.Mutex
	var settlementSeq, callerSettlementSeq uint64
	guard, err := h.ObserveCommits(CommitObserver{
		Advance: func(_ context.Context, publication CommitPublication) error {
			terminal, modelTerminal, nestedDoc, liveSummary, usageDoc, unrelatedSurvived := false, false, false, false, false, false
			for i := range publication.Changes.Len() {
				change, _ := publication.Changes.Index(i)
				record := generationObject(change.Copy())
				value := generationObject(record["value"])
				switch record["type"] {
				case "task":
					inputKind, _ := generationObject(value["input"])["kind"].(string)
					terminalState := generationObject(value["state"])["status"] == "terminal"
					if inputKind == "nested" && terminalState {
						terminal = true
					} else if inputKind == "model" && terminalState {
						modelTerminal = true
					}
				case "document":
					docValue := value
					switch generationObject(record["record"])["kind"] {
					case nestedCallDocument:
						if _, found := docValue["result"]; found {
							nestedDoc = true
						}
					case "pi.usage":
						usageDoc = true
					case "pi.live":
						items, _ := docValue["nestedTools"].([]any)
						unrelatedSurvived = len(items) == 1 && generationObject(items[0])["callId"] == "other-round"
						for _, raw := range items {
							if _, found := generationObject(generationObject(raw)["summary"])["usage"]; found {
								liveSummary = true
							}
						}
					}
				}
			}
			if terminal && nestedDoc && liveSummary && usageDoc {
				mu.Lock()
				settlementSeq = publication.Seq
				mu.Unlock()
			}
			if modelTerminal && unrelatedSurvived {
				mu.Lock()
				callerSettlementSeq = publication.Seq
				mu.Unlock()
			}
			return nil
		},
		End: func(WatchEnd) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Detach()

	conversation := root(t, h, ref)
	submission, err := conversation.Submit(bg, Input{Content: "nested"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-checked:
	case <-time.After(3 * time.Second):
		t.Fatal("nested calls did not settle")
	}

	state, err := h.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	var callerTask ID
	for _, task := range state.Tasks {
		record, err := CanonicalTask(task, h.session.limits)
		if err == nil && record.Kind == "pi.tool" && record.Input != nil && generationObject(record.Input.Value)["kind"] == "model" {
			callerTask = record.ID
		}
	}
	if callerTask == 0 {
		t.Fatal("caller tool task missing")
	}
	_, err = h.session.Commit(bg, func(tx *Tx) (any, error) {
		live, err := builtin(tx, 1, "pi.live")
		if err != nil {
			return nil, err
		}
		return nil, live.Update(func(value JSON) error {
			items, _ := value["nestedTools"].([]any)
			value["nestedTools"] = append(items,
				JSON{"callId": "earlier-attempt", "parentTaskId": callerTask, "taskId": ID(9000001), "status": "done"},
				JSON{"callId": "other-round", "parentTaskId": ID(9000002), "taskId": ID(9000003), "status": "running"})
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err = h.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	live := snapshotLive(t, state)
	items, _ := live["nestedTools"].([]any)
	if len(items) != 7 {
		t.Fatalf("nested slots=%d: %#v", len(items), live)
	}
	wantCalls := []string{"caller/1", "caller/2", "caller/3", "caller/4", "caller/5"}
	for i, raw := range items[:5] {
		slot := generationObject(raw)
		if slot["callId"] != wantCalls[i] || slot["status"] != "done" {
			t.Fatalf("slot %d: %#v", i, slot)
		}
		for _, progress := range []string{"output", "details", "diagnostics", "droppedBytes", "droppedLines"} {
			if _, found := slot[progress]; found {
				t.Fatalf("settled slot retained %s: %#v", progress, slot)
			}
		}
	}
	wantErrors := []any{nil, "Tool missing is not available", nil, "bad image", strings.Repeat("e", 500)}
	wantError := []bool{false, true, false, true, true}
	for i, raw := range items[:5] {
		summary := generationObject(generationObject(raw)["summary"])
		if summary["isError"] != wantError[i] {
			t.Fatalf("summary %d isError: %#v", i, summary)
		}
		if _, found := summary["durationMs"]; !found {
			t.Fatalf("summary %d lost measured duration: %#v", i, summary)
		}
		if wantErrors[i] == nil {
			if _, found := summary["error"]; found {
				t.Fatalf("success summary %d has error: %#v", i, summary)
			}
		} else if summary["error"] != wantErrors[i] {
			t.Fatalf("summary %d error=%#v", i, summary)
		}
		if i == 2 {
			var got goai.Usage
			if err := fromObject(generationObject(summary["usage"]), &got, h.session.limits); err != nil || !reflect.DeepEqual(got, *usage) {
				t.Fatalf("paid summary usage=%#v err=%v", got, err)
			}
		} else if _, found := summary["usage"]; found {
			t.Fatalf("summary %d invented usage: %#v", i, summary)
		}
	}
	for _, task := range state.Tasks {
		if task.Kind != "pi.tool" {
			continue
		}
		record, err := CanonicalTask(task, h.session.limits)
		if err != nil {
			t.Fatal(err)
		}
		if record.Input != nil && generationObject(record.Input.Value)["kind"] == "nested" {
			if record.State.Outcome == nil || record.State.Outcome.Result == nil {
				t.Fatalf("nested result unusable: record=%#v", record)
			}
		}
	}
	mu.Lock()
	seq := settlementSeq
	mu.Unlock()
	if seq == 0 {
		t.Fatal("paid nested settlement did not atomically publish task, result, live summary, and usage")
	}

	close(releaseCaller)
	select {
	case <-roundHeld:
	case <-time.After(3 * time.Second):
		t.Fatal("caller did not settle into the next round")
	}
	state, err = h.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	callerSeq := callerSettlementSeq
	mu.Unlock()
	if callerSeq == 0 {
		t.Fatal("caller settlement unlinked an unrelated live slot")
	}
	if _, found := snapshotLive(t, state)["nestedTools"]; found {
		t.Fatal("caller settlement retained descendant slots")
	}
	for _, task := range state.Tasks {
		if task.Kind == "pi.tool" {
			record, err := CanonicalTask(task, h.session.limits)
			if err != nil {
				t.Fatal(err)
			}
			if record.Input != nil && generationObject(record.Input.Value)["kind"] == "nested" && !taskHasDecidedOutcome(task) {
				t.Fatal("nested task lost its stored result")
			}
		}
	}
	close(releaseRound)
	if result := waitSubmission(t, submission); result.Submission.Status != "done" {
		t.Fatal(result.Submission)
	}
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	reopened, err := openSQLiteTestDirectory(directory, SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	projection, err := testStorageProjection(reopened).Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := snapshotLive(t, projection)["nestedTools"]; found {
		t.Fatal("reopen resurrected nested slots")
	}
	if projection.Tasks == nil || len(projection.Entries) == 0 {
		t.Fatal("reopen lost terminal records")
	}
}

func TestNestedSettlementLiveUTF16SummaryBoundary(t *testing.T) {
	registry := NewRegistry()
	leaf := wrapRegistration("utf16_boundary")
	leaf.Callers = []string{"tools"}
	leaf.Deferred = true
	boundaryEntered, boundaryRelease := make(chan struct{}), make(chan struct{})
	leaf.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) {
		close(boundaryEntered)
		<-boundaryRelease
		return ToolResult{IsError: true, Diagnostics: []ToolDiagnostic{{Severity: "error", Message: strings.Repeat("a", 499) + "😀x"}}}, nil
	}
	if err := registry.Register(leaf); err != nil {
		t.Fatal(err)
	}
	warnText := wrapRegistration("warn_text")
	warnText.Callers = []string{"tools"}
	warnText.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) {
		return ToolResult{Content: "visible", IsError: true, Diagnostics: []ToolDiagnostic{{Severity: "warn", Message: "warning only"}}}, nil
	}
	if err := registry.Register(warnText); err != nil {
		t.Fatal(err)
	}
	warnEmpty := wrapRegistration("warn_empty")
	warnEmpty.Callers = []string{"tools"}
	warnEmpty.Execute = func(context.Context, any, *ToolAPI) (ToolResult, error) {
		return ToolResult{IsError: true, Diagnostics: []ToolDiagnostic{{Severity: "warn", Message: "warning only"}}}, nil
	}
	if err := registry.Register(warnEmpty); err != nil {
		t.Fatal(err)
	}
	checked, release := make(chan struct{}), make(chan struct{})
	parent := wrapRegistration("utf16_parent")
	parent.Callers = []string{"model"}
	parent.Execute = func(ctx context.Context, _ any, api *ToolAPI) (ToolResult, error) {
		for _, name := range []string{"warn_text", "warn_empty", "utf16_boundary"} {
			if _, err := api.CallToolAuto(ctx, name, JSON{}); err != nil {
				return ToolResult{}, err
			}
		}
		close(checked)
		<-release
		return ToolResult{}, nil
	}
	if err := registry.Register(parent); err != nil {
		t.Fatal(err)
	}
	requests := 0
	ref, options := setupFakeAPI(t, func(_ context.Context, _ *goai.Model, _ *goai.Context, _ *goai.StreamOptions) <-chan goai.Event {
		ch := make(chan goai.Event, 1)
		requests++
		if requests == 1 {
			ch <- toolAnswer("utf16", "utf16_parent", JSON{})
		} else {
			ch <- terminal("done")
		}
		close(ch)
		return ch
	})
	options.Registry = registry
	store, _ := newTestSQLite(t)
	h := openHarness(t, store, options)
	observedBoundary := false
	appliedOps := JSON{}
	var appliedReadonly ReadonlyValue
	observation, err := h.ObserveCommits(CommitObserver{
		Advance: func(_ context.Context, publication CommitPublication) error {
			for i := range publication.Changes.Len() {
				change, _ := publication.Changes.Index(i)
				if immutableViewMember(t, change, "type").String() != "document" || immutableViewMember(t, immutableViewMember(t, change, "record"), "kind").String() != "pi.live" {
					continue
				}
				value := generationObject(immutableViewMember(t, change, "value").Copy())
				if appliedReadonly == nil {
					root, err := NewImmutableValue(appliedOps, h.session.limits)
					if err != nil {
						return err
					}
					appliedReadonly = readonlyValue(root)
				}
				next, err := applyPublicLiveOperations(appliedReadonly, immutableViewMember(t, change, "ops"), h.session.limits)
				if err != nil {
					return err
				}
				root, err := NewImmutableValue(scopeCanonicalNestedSummaryValue(next), h.session.limits)
				if err != nil {
					return err
				}
				appliedReadonly = readonlyValue(root)
				appliedOps = generationObject(next)
				items, _ := value["nestedTools"].([]any)
				for _, raw := range items {
					if _, ok := generationObject(generationObject(raw)["summary"])["error"].(goai.UTF16String); ok {
						observedBoundary = true
					}
				}
			}
			return nil
		},
		End: func(WatchEnd) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer observation.Detach()
	cleanupTaskGates(t, release, boundaryRelease)
	conversation := root(t, h, ref)
	submission, err := conversation.Submit(bg, Input{Content: "utf16"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-boundaryEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("UTF-16 child did not start")
	}
	conversation, err = h.Conversation(bg, 1)
	if err != nil {
		t.Fatal(err)
	}
	watch, found, err := conversation.WatchDefinition(bg, LiveDoc(), nil)
	if err != nil || !found {
		t.Fatal("live watch missing", err)
	}
	defer watch.Stop()
	watchBoundary := make(chan WatchFrame, 1)
	if err := watch.StartFrame(func(_ context.Context, frame WatchFrame) error {
		select {
		case watchBoundary <- frame:
		default:
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	close(boundaryRelease)
	select {
	case <-checked:
	case <-time.After(3 * time.Second):
		t.Fatal("UTF-16 child did not settle")
	}
	publicLive, found, err := conversation.SnapshotDefinition(bg, LiveDoc(), nil)
	if err != nil || !found {
		t.Fatal("public live snapshot missing", err)
	}
	items, _ := publicLive.Copy().(map[string]any)["nestedTools"].([]any)
	if len(items) != 3 {
		t.Fatal("missing UTF-16/warning slots", publicLive.Copy())
	}
	warnTextSummary := generationObject(generationObject(items[0])["summary"])
	if warnTextSummary["error"] != "visible" {
		t.Fatal("warning transcript leaked into summary", warnTextSummary)
	}
	warnEmptySummary := generationObject(generationObject(items[1])["summary"])
	if _, found := warnEmptySummary["error"]; found {
		t.Fatal("warning-only diagnostic invented summary error", warnEmptySummary)
	}
	summary := generationObject(generationObject(items[2])["summary"])
	if _, found := summary["utf16Error"]; found {
		t.Fatal("private UTF-16 carrier leaked", summary)
	}
	if !observedBoundary {
		t.Fatal("commit source publication did not expose canonical summary.error")
	}
	appliedItems, _ := appliedOps["nestedTools"].([]any)
	appliedSummary := generationObject(generationObject(appliedItems[len(appliedItems)-1])["summary"])
	if _, found := appliedSummary["utf16Error"]; found || appliedSummary["error"] == nil {
		t.Fatal("commit operations did not reconstruct canonical live value", appliedSummary)
	}
	decoded := summary["error"]
	if err != nil {
		t.Fatal(err)
	}
	text, ok := decoded.(goai.UTF16String)
	var units []uint16
	if ok {
		units = text.CodeUnits()
	}
	wantUnits := append(make([]uint16, 499), 0xd83d)
	for i := range wantUnits[:499] {
		wantUnits[i] = 'a'
	}
	if !reflect.DeepEqual(units, wantUnits) {
		t.Fatalf("split UTF-16 summary: slot=%#v raw=%#v type=%T units=%#v", items[2], summary, decoded, units)
	}
	if _, err := ApplyOperations(JSON{"error": decoded}, []Operation{{"r", JSON{"error": decoded}}}, h.session.limits); err == nil {
		t.Fatal("summary UTF-16 scope escaped into arbitrary operation JSON")
	}
	if _, found := summary["durationMs"]; !found {
		t.Fatal("measured duration lost")
	}
	select {
	case frame := <-watchBoundary:
		root, err := NewImmutableValue(JSON{}, h.session.limits)
		if err != nil {
			t.Fatal(err)
		}
		operationRoot, err := NewImmutableValue(frame.Ops, h.session.limits)
		if err != nil {
			t.Fatal(err)
		}
		built, err := applyPublicLiveOperations(readonlyValue(root), readonlyValue(operationRoot), h.session.limits)
		if err != nil || !reflect.DeepEqual(built, frame.Value.Copy()) {
			t.Fatalf("watch ops did not reconstruct projected live value\nbuilt=%#v\nvalue=%#v\nerr=%v", built, frame.Value.Copy(), err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watch did not publish canonical UTF-16 live value")
	}
	if err := h.UnloadDocuments(bg); err != nil {
		t.Fatal(err)
	}
	coldLive, found, err := conversation.SnapshotDefinition(bg, LiveDoc(), nil)
	if err != nil || !found || !equalJSONValue(coldLive.Copy(), publicLive.Copy()) {
		t.Fatal("cold LiveDoc projection changed retained summary", coldLive, publicLive, err)
	}
	close(release)
	ctx, cancel := context.WithTimeout(bg, 3*time.Second)
	settlement, err := submission.Wait(ctx)
	cancel()
	if err != nil {
		t.Fatal("UTF-16 caller wait", err)
	}
	if settlement.Submission.Status != "done" {
		t.Fatal("UTF-16 caller did not finish", settlement.Submission)
	}
	select {
	case frame := <-watchBoundary:
		value := frame.Value.Copy()
		if _, found := generationObject(value)["nestedTools"]; found {
			t.Fatal("caller removal watch retained descendant slots", value)
		}
		operationRoot, err := NewImmutableValue(frame.Ops, h.session.limits)
		if err != nil {
			t.Fatal(err)
		}
		built, err := applyPublicLiveOperations(publicLive, readonlyValue(operationRoot), h.session.limits)
		if err != nil || !reflect.DeepEqual(built, value) {
			t.Fatal("watch removal ops did not reconstruct public live value", built, value, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watch did not publish caller nested-slot removal")
	}
}

func TestNestedSettlementLiveArgumentSummaryProvenanceReopen(t *testing.T) {
	high := toolUTF16Scalar(t, `"\ud801"`)
	registry := NewRegistry()
	child := wrapRegistration("argument_utf16")
	child.Callers = []string{"tools"}
	child.PrepareArguments = func(context.Context, any) (any, error) {
		return nil, errors.New("Invalid arguments: " + high.WTF8())
	}
	if err := registry.Register(child); err != nil {
		t.Fatal(err)
	}
	checked, release := make(chan struct{}), make(chan struct{})
	var nestedResult ToolResult
	parent := wrapRegistration("argument_parent")
	parent.Callers = []string{"model"}
	parent.Execute = func(ctx context.Context, _ any, api *ToolAPI) (ToolResult, error) {
		var err error
		nestedResult, err = api.CallToolAuto(ctx, "argument_utf16", JSON{})
		if err != nil {
			return ToolResult{}, err
		}
		close(checked)
		<-release
		return ToolResult{}, nil
	}
	if err := registry.Register(parent); err != nil {
		t.Fatal(err)
	}
	requests := 0
	ref, options := setupFakeAPI(t, func(_ context.Context, _ *goai.Model, _ *goai.Context, _ *goai.StreamOptions) <-chan goai.Event {
		ch := make(chan goai.Event, 1)
		requests++
		if requests == 1 {
			ch <- toolAnswer("argument", "argument_parent", JSON{})
		} else {
			ch <- terminal("done")
		}
		close(ch)
		return ch
	})
	options.Registry = registry
	store, err := newTestSQLite(t)
	if err != nil {
		t.Fatal(err)
	}
	h := openHarness(t, store, options)
	cleanupTaskGates(t, release)
	submission, err := root(t, h, ref).Submit(bg, Input{Content: "argument provenance"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-checked:
	case <-time.After(3 * time.Second):
		t.Fatal("argument-rejected nested call did not settle")
	}
	if !nestedResult.IsError || len(nestedResult.Diagnostics) != 1 || nestedResult.Diagnostics[0].Code != "invalid_arguments" {
		t.Fatal("nested caller did not receive its usable rejected result", nestedResult)
	}
	conversation, err := h.Conversation(bg, 1)
	if err != nil {
		t.Fatal(err)
	}
	publicLive, found, err := conversation.SnapshotDefinition(bg, LiveDoc(), nil)
	if err != nil || !found {
		t.Fatal("public live snapshot missing", err)
	}
	items := publicLive.Copy().(map[string]any)["nestedTools"].([]any)
	if len(items) != 1 {
		t.Fatal(items)
	}
	stored := generationObject(generationObject(items[0])["summary"])
	if _, found := stored["utf16Error"]; found {
		t.Fatal("argument carrier leaked publicly", stored)
	}
	text, ok := stored["error"].(goai.UTF16String)
	if !ok || !reflect.DeepEqual(text.CodeUnits(), append(toolUTF16Units(t, "Invalid arguments: "), 0xd801)) {
		t.Fatalf("argument summary provenance changed: %T %#v", stored["error"], stored["error"])
	}
	close(release)
	if waitSubmission(t, submission).Submission.Status != "done" {
		t.Fatal("caller did not settle")
	}
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	reopened := openHarness(t, reopenStoreAfterHarnessClose(t, store), options)
	state, err := reopened.Snapshot(bg)
	if err != nil {
		t.Fatal(err)
	}
	matched := false
	for _, task := range state.Tasks {
		if task.Kind != "pi.tool" {
			continue
		}
		record, err := CanonicalTask(task, reopened.session.limits)
		if err != nil {
			t.Fatal(err)
		}
		if record.Input == nil || generationObject(record.Input.Value)["kind"] != "nested" {
			continue
		}
		matched = true
		if record.State.Outcome == nil || record.State.Outcome.Status != "completed" || record.State.Outcome.Result == nil {
			t.Fatal("nested terminal result lost on reopen", record.State.Outcome)
		}
	}
	if !matched {
		t.Fatal("nested terminal task missing after reopen")
	}
}

func TestNestedSettlementLiveUTF16DoesNotWidenGenericDeltas(t *testing.T) {
	limits := DefaultLimits()
	high := toolUTF16Scalar(t, `"\ud800"`)
	cases := []any{
		JSON{"unsupported": func() {}},
		JSON{"nestedTools": []any{JSON{"summary": JSON{"error": high}}}},
	}
	cycle := JSON{}
	cycle["self"] = cycle
	cases = append(cases, cycle)
	for _, input := range cases {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("ordinary ApplyOperations panicked for %T: %v", input, recovered)
				}
			}()
			if _, err := ApplyOperations(input, nil, limits); err == nil {
				t.Fatalf("ordinary invalid UTF-16/function/cycle input accepted: %#v", input)
			}
		}()
	}
	lookalike := JSON{"nestedTools": []any{JSON{"summary": JSON{"error": high}}}}
	if _, err := ApplyOperations(JSON{}, []Operation{{"r", lookalike}}, limits); err == nil {
		t.Fatal("lookalike application reset acquired LiveDoc UTF-16 authority")
	}
}

func toolUTF16Units(t *testing.T, value string) []uint16 {
	t.Helper()
	units, err := jsonparse.StringCodeUnits(value)
	if err != nil {
		t.Fatal(err)
	}
	return units
}

func snapshotLive(t *testing.T, state Snapshot) JSON {
	t.Helper()
	for _, doc := range state.Documents {
		if doc.Kind == "pi.live" && !doc.Retired {
			return doc.Value
		}
	}
	t.Fatal("missing live document")
	return nil
}
