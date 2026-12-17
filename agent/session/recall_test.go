package session

import (
	"strings"
	"testing"

	"crude/agent/memory"
	"crude/agent/provider"
	"crude/internal/providersim"
	"crude/types/toolresult"
)

func TestMemoryLearnsScopedPatchAcrossExtractionWindows(t *testing.T) {
	store := newTestMemoryStore(t)
	ctx := t.Context()
	const id = "fix-window"
	const check = `{"command":"GOMAXPROCS=2 go test ./pkg/parser -run TestParser"}`
	const patch = "*** Begin Patch\n*** Update File: pkg/parser/parse.go\n@@\n-return\n+continue\n*** End Patch"
	step := func(key, name, args, result string, failed bool) []provider.ChatMessage {
		return []provider.ChatMessage{
			{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: key, Function: provider.FunctionCall{Name: name, Arguments: args}}}},
			{Role: "tool", ToolCallID: key, InternalID: key, Content: provider.TextContent(result), ToolError: failed},
		}
	}
	for i, messages := range [][]provider.ChatMessage{
		step("fail", "execute_command", check, "FAIL TestParser", true),
		step("patch", "apply_patch", patch, "Done", false),
		step("pass", "execute_command", check, "ok  \tproject/pkg/parser\t0.1s", false),
	} {
		if err := store.RecordTurn(ctx, turnRecordFromMessages(id, i+1, messages, "")); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetMeta(ctx, "extract:"+id, "2"); err != nil {
		t.Fatal(err)
	}
	server := memoryExtractionServer(t, memory.ExtractionResult{Memories: []memory.ExtractedMemory{{
		Kind: memory.KindLesson, Title: "Parser retry", Content: "Continue the loop instead of returning.", Paths: []string{"pkg/parser"},
		AppliesWhen: "TestParser fails", Evidence: []int{0, 1, 2},
	}}}, func(input string) {
		if !strings.Contains(input, "+continue") || !strings.Contains(input, "FAIL TestParser") {
			t.Error("curator did not see the failed test and actual patch")
		}
	})
	s := &Session{sessionID: id, memoryStore: store, cfg: modelAttributionConfig(server.BaseURL(providersim.Chat), "curator")}
	s.runExtraction(ctx, id, false)
	s.finishMemoryJobs()
	hits, err := store.Recall(ctx, memory.RecallQuery{Text: "Parser retry", Automatic: true})
	if err != nil || len(hits) != 1 || hits[0].Kind != memory.KindLesson || len(hits[0].Evidence) != 3 {
		t.Fatalf("no reusable lesson: %v %v", hits, err)
	}
}

func TestMemoryParallelOutcomesAndCallIdentity(t *testing.T) {
	msgs := []provider.ChatMessage{
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "one", Function: provider.FunctionCall{Name: "multi_tool_use.parallel", Arguments: `{"tool_uses":[{"recipient_name":"functions.execute_command","parameters":{"command":"go test ./a"}},{"recipient_name":"functions.read_file","parameters":{"path":"spec.md"}}]}`}}}},
		{Role: "tool", ToolCallID: "one", InternalID: "batch", DisplayContent: `{"results":[{"recipient_name":"execute_command","result":"ok project/a","outcome":{"state":"success"}},{"recipient_name":"read_file","outcome":{"state":"denied"}}]}`},
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "one", Function: provider.FunctionCall{Name: "write_file", Arguments: `{"path":"ignored"}`}}}},
		{Role: "tool", ToolCallID: "one", ToolOutcome: &toolresult.Outcome{State: toolresult.Uncertain}},
	}
	got := observationsFromMessages("batch", 1, msgs)
	if len(got) != 3 || got[0].Kind != memory.EvidenceValidation || got[0].Outcome != memory.OutcomeSucceeded ||
		got[0].ToolCallID == got[1].ToolCallID || got[1].Outcome == memory.OutcomeSucceeded || got[2].Outcome == memory.OutcomeSucceeded {
		t.Fatalf("unreliable batch observations: %+v", got)
	}
}

func TestMemoryValidationNeedsAMeasuredRun(t *testing.T) {
	for _, payload := range []string{
		`{"exit_code":0,"uncertain":true,"output_descriptor":{"status":"completed"},"output":"1 passed"}`,
		`{"exit_code":0,"timed_out":true,"output_descriptor":{"status":"completed"},"output":"1 passed"}`,
		`{"exit_code":0,"output_descriptor":{"status":"completed"},"output":"0 passed, 1 skipped"}`,
		`{"exit_code":0,"output_descriptor":{"status":"completed"},"output":"0 tests passed"}`,
	} {
		call := provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command", Arguments: `{"command":"pytest"}`}}
		o := toolObservation("s", 1, call, provider.ChatMessage{ToolCallID: "test", Content: provider.TextContent(payload)})
		if o.Outcome == memory.OutcomeSucceeded {
			t.Errorf("accepted as proof: %s", payload)
		}
	}
	if !memoryValidationObserved("pytest", "10 passed, 1 skipped") {
		t.Fatal("lost a valid ten-test run")
	}
}

func TestRecallAcrossHumanAdmissions(t *testing.T) {
	j := newEpochJourneyWith(t, func(cfg *Config) {
		cfg.Memory.AutoExtract, cfg.Memory.Consolidation = "off", "off"
	})
	store := newTestMemoryStore(t)
	j.SetMemoryStore(store)
	const advice = "Read exposures from the ledger database."
	r, err := store.Remember(t.Context(), memory.Record{Title: "Memory exposure audit", Content: advice,
		AppliesWhen: "Auditing which memories were loaded."})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSessionSummary(t.Context(), memory.SessionSummary{SessionID: "older", Title: "Graphics drivers", Summary: "Adjusted the GPU."}); err != nil {
		t.Fatal(err)
	}
	for round, text := range []string{"Which memories were loaded during the memory audit?", "Repeat the memory exposure audit.", "Audit memory exposures after the correction."} {
		if round == 2 {
			_, err := store.Update(t.Context(), r.ID, memory.Record{Revision: r.Revision, Content: "Use the corrected database."}, memory.ActorUser, "correction")
			if err != nil {
				t.Fatal(err)
			}
		}
		intent, err := j.PrepareInputAdmission(j.owner.ID, provider.PlainInput(text), uint64(round+1))
		if err != nil {
			t.Fatal(err)
		}
		if result := j.CommitInputAdmission(t.Context(), intent); !result.Accepted() {
			t.Fatal(result)
		}
		call := j.next(t)
		var wire string
		for _, m := range call.Messages {
			wire += m.ContentString()
		}
		j.finish(t, call, "Done.")
		if strings.Count(wire, advice) != 1 || strings.Contains(wire, "Adjusted the GPU.") || strings.Contains(wire, "Use the corrected database.") != (round == 2) {
			t.Errorf("turn %d: copies=%d unrelated history=%t new revision=%t", round+1, strings.Count(wire, advice), strings.Contains(wire, "Adjusted the GPU."), strings.Contains(wire, "Use the corrected database."))
		}
	}
}

func TestSteeringNeedsNewRelevantEvidence(t *testing.T) {
	store := newTestMemoryStore(t)
	s := &Session{sessionID: "steering", memoryStore: store}
	for _, rec := range []memory.Record{
		{Title: "Pairing countdown", Content: "Show a live countdown while the remote connection is available.", Importance: 100},
		{Title: "Billing export dialect", Content: "Start the invoice with a BOM.", AppliesWhen: "Billing CSV exports."},
		{Title: "Map export dialect", Content: "Use geographic coordinates.", AppliesWhen: "Map CSV exports."},
	} {
		if _, err := store.Remember(t.Context(), rec); err != nil {
			t.Fatal(err)
		}
	}
	cfg := modelAttributionConfig("http://localhost", "chat")
	for _, msg := range []string{"please continue", "I want live feedback for caret movement", "also handle the CSV export"} {
		input := provider.PlainInput(msg)
		input.Origin, input.InternalID = provider.OriginHumanSteering, "steering"
		prepared, err := s.prepareInput(t.Context(), input, cfg, nil, provider.NewTextMessage("user", "Repair the billing invoice."))
		if err != nil {
			t.Fatal(err)
		}
		got := prepared.Enrichment[len(prepared.Enrichment)-1].ContentString()
		if strings.Contains(got, "countdown") || strings.Contains(got, "geographic") || strings.Contains(got, "BOM") != strings.Contains(msg, "CSV") {
			t.Errorf("steering %q: %s", msg, got)
		}
	}
}

func TestRankingRetainsDiscoveryWithoutCrossingSteering(t *testing.T) {
	batch := func(id, path, result string) []provider.ChatMessage {
		return []provider.ChatMessage{
			{Role: "assistant", InternalID: id, ToolCalls: []provider.ToolCall{{ID: id, Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"` + path + `"}`}}}},
			{Role: "tool", ToolCallID: id, Content: provider.TextContent(result)}}
	}
	active := append([]provider.ChatMessage{provider.NewTextMessage("user", "Audit billing")}, batch("a", "first", "unrelated file")...)
	active = append(active, provider.ChatMessage{Role: "user", Origin: provider.OriginHumanSteering, DisplayContent: "Instead trace the webhook.", Content: provider.TextContent("delivery wrapper")})
	active = append(active, batch("b", "manifest", "Webhooks are owned by the resolver")...)
	active = append(active, batch("c", "config", "Only test pending events")...)
	last := batch("d", "trace", "no data")
	state, _ := actionRankingState(append(active, last...), last, ".", humanText)
	got := strings.Join(state.Actions, " ")
	if len(state.Actions) != 3 || !strings.Contains(got, "resolver") || strings.Contains(got, "unrelated") || state.PriorTask != "Audit billing" || state.Task != "Instead trace the webhook." {
		t.Fatal(state)
	}
}

func TestRecallDoesNotRepeatItsSourceSummary(t *testing.T) {
	store := newTestMemoryStore(t)
	ctx := t.Context()
	const topic = "Ledger reconciliation"
	if _, err := store.Remember(ctx, memory.Record{Title: topic, Content: "Apply newest version per order.", SourceSessionID: "prior"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSessionSummary(ctx, memory.SessionSummary{SessionID: "prior", Title: topic, Summary: "Earlier reconciliation results", Outcome: "in-progress"}); err != nil {
		t.Fatal(err)
	}
	s := &Session{sessionID: "new", memoryStore: store}
	block, err := s.recallMemoryContext(ctx, memory.RecallQuery{Text: topic}, true)
	if err != nil || !strings.Contains(block, "Apply newest") || strings.Contains(block, "previous_workspace_sessions") {
		t.Fatal(block, err)
	}
}

func TestMemoryCorrectionReachesNextSessionWithoutReinforcingOldAdvice(t *testing.T) {
	ctx := t.Context()
	store := newTestMemoryStore(t)
	const title = "Canary rollout"
	old, err := store.Remember(ctx, memory.Record{Kind: memory.KindConvention, Title: title, Content: "Use 3 canary replicas for the rollout."})
	if err != nil {
		t.Fatal(err)
	}
	const correction = "The canary rollout rule was wrong. Use 5 canary replicas for the rollout."
	human := provider.NewTextMessage("user", correction)
	human.InternalID = "correction"
	if err := store.RecordTurn(ctx, turnRecordFromMessages("review", 1, []provider.ChatMessage{human}, "")); err != nil {
		t.Fatal(err)
	}
	index := 0
	// Even a curator that also proposes a spurious restatement cannot
	// suppress the correction or count it as support for the old value.
	server := memoryExtractionServer(t, memory.ExtractionResult{
		Memories: []memory.ExtractedMemory{{Kind: old.Kind, Title: title, Content: "Use 5 canary replicas for the rollout.", Evidence: []int{index}}},
		Restated: []memory.Restatement{{ID: old.ID, Evidence: []int{index}}},
		Feedback: []memory.Assessment{{ID: old.ID, Revision: old.Revision, Kind: memory.FeedbackContradicted, Observation: &index, Quote: correction}},
	}, func(input string) {
		if !strings.Contains(input, old.Content) {
			t.Error("curator did not see the original assertion")
		}
	})
	s := &Session{sessionID: "review", memoryStore: store, cfg: modelAttributionConfig(server.BaseURL(providersim.Chat), "curator")}
	s.runExtraction(ctx, s.sessionID, false)
	s.finishMemoryJobs()
	feedback, err := store.FeedbackForMemory(ctx, old.ID, 10)
	if err != nil || len(feedback) != 1 || feedback[0].Revision != old.Revision || len(feedback[0].Evidence) != 1 || feedback[0].Evidence[0].Summary != correction {
		t.Fatalf("missing source-grounded correction: %+v %v", feedback, err)
	}
	next := &Session{sessionID: "next", memoryStore: store}
	block, err := next.recallMemoryContext(ctx, memory.RecallQuery{Text: title}, true)
	if err != nil || strings.Contains(block, old.Content) || !strings.Contains(block, "5 canary replicas") {
		t.Fatalf("expected only the new rule: %q, %v", block, err)
	}
}

func TestRecallBudgetIncludesEscapedContent(t *testing.T) {
	large := memory.ScoredRecord{ID: "big", Content: strings.Repeat("<", 150)}
	small := memory.ScoredRecord{ID: "small", Content: "Useful"}
	got := fitRecall([]memory.ScoredRecord{large, small}, 1, 120)
	if len(got) != 1 || got[0].ID != "small" || memory.EstimateTokens(recallBlock(got)) > 120 {
		t.Fatalf("bad recall budget: %v", got)
	}
}
