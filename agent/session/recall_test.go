package session

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	hits, err := store.Recall(ctx, memory.RecallQuery{Text: "Parser retry"})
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
	if len(got) != 3 || got[0].Kind != memory.EvidenceTool || got[0].Outcome != memory.OutcomeSucceeded ||
		got[0].ToolCallID == got[1].ToolCallID || got[1].Outcome == memory.OutcomeSucceeded || got[2].Outcome == memory.OutcomeSucceeded {
		t.Fatalf("unreliable batch observations: %+v", got)
	}
}

// Agents write "go test ./x 2>&1 | tail", whose exit code is that of tail. In
// 674 real turns nothing was learned from a repaired failure, because such a run
// counted as a success or as no test at all.
func TestCommandOutcomeFollowsItsOutput(t *testing.T) {
	for output, want := range map[string]string{
		`ok  \tcrude/x\t0.1s`: memory.OutcomeSucceeded,
		`--- FAIL: TestX (0.0s)\n    x_test.go:3: got 1\nFAIL\nFAIL\tcrude/x\t0.1s`: memory.OutcomeFailed,
		`panic: runtime error: index out of range`:                                  memory.OutcomeFailed,
		`Traceback (most recent call last):\n  File \"a.py\"`:                       memory.OutcomeFailed,
		`===== 2 failed, 3 passed in 0.1s =====`:                                    memory.OutcomeFailed,
		`the word FAIL in a sentence, and no error`:                                 memory.OutcomeSucceeded,
	} {
		call := provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command", Arguments: `{"command":"cd x && go test ./... 2>&1 | tail -20"}`}}
		payload := `{"command":"cd x && go test ./... 2>&1 | tail -20","exit_code":0,"output_descriptor":{"status":"completed"},"output":"` + output + `"}`
		o := toolObservation("s", 1, call, provider.ChatMessage{ToolCallID: "test", Content: provider.TextContent(payload)})
		if o.Outcome != want {
			t.Errorf("%s: %s, want %s", output, o.Outcome, want)
		}
	}
	uncertain := `{"exit_code":0,"uncertain":true,"output_descriptor":{"status":"completed"},"output":"1 passed"}`
	call := provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command", Arguments: `{"command":"pytest"}`}}
	if o := toolObservation("s", 1, call, provider.ChatMessage{ToolCallID: "test", Content: provider.TextContent(uncertain)}); o.Outcome != memory.OutcomeUnmeasured {
		t.Errorf("an uncertain run counts as %s", o.Outcome)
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
		// The review of standing rules leaves a contradicted rule out.
		if strings.Contains(input, "NEW TURNS:") && !strings.Contains(input, old.Content) {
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
	list, err := store.Catalog(ctx, "next")
	if err != nil {
		t.Fatal(err)
	}
	records, _, err := list.Chosen("[0, 1]")
	if err != nil || len(records) != 1 || !strings.Contains(records[0].Content, "5 canary replicas") {
		t.Fatalf("expected only the new rule: %+v, %v", records, err)
	}
}

func TestRecallBudgetIncludesEscapedContent(t *testing.T) {
	large := memory.ScoredRecord{ID: "big", Content: strings.Repeat("<", 150)}
	small := memory.ScoredRecord{ID: "small", Content: "Useful"}
	// Room for the small record and 60 tokens more: enough for 150 characters,
	// not for the same characters escaped.
	budget := memory.EstimateTokens(recallBlock([]memory.ScoredRecord{small})) + 60
	got := fitRecall([]memory.ScoredRecord{large, small}, 1, budget)
	if len(got) != 1 || got[0].ID != "small" || memory.EstimateTokens(recallBlock(got)) > budget {
		t.Fatalf("bad recall budget: %v", got)
	}
}

// A correction in the last turn before a break was learned only two turns later,
// or not before the first request of the next session.
func TestLearnsWhenTheUserIsQuiet(t *testing.T) {
	delay := extractIdleDelay
	extractIdleDelay = 150 * time.Millisecond
	t.Cleanup(func() { extractIdleDelay = delay })
	store := newTestMemoryStore(t)
	var asked atomic.Int32
	var earlier atomic.Bool
	index := 0
	server := memoryExtractionServer(t, memory.ExtractionResult{Memories: []memory.ExtractedMemory{
		{Kind: memory.KindPreference, Title: "Blue buttons", Content: "Buttons are blue.", Evidence: []int{index}}}}, func(input string) {
		if !strings.Contains(input, "NEW TURNS:") {
			return // the choice of standing rules
		}
		asked.Add(1)
		earlier.Store(strings.Contains(input, "EARLIER TURNS (processed") && strings.Contains(input, "The invoice rounding is broken"))
	})
	s := &Session{sessionID: "quiet", memoryStore: store, logger: nil, cfg: modelAttributionConfig(server.BaseURL(providersim.Chat), "curator")}
	say := func(turn int, text, report string) {
		t.Helper()
		human := provider.NewTextMessage("user", text)
		human.InternalID = fmt.Sprint("human-", turn)
		if err := s.afterTurnMemory(turn, []provider.ChatMessage{human}, report); err != nil {
			t.Fatal(err)
		}
	}
	settled := func(turn int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for s.extractWatermark(t.Context(), store, s.sessionID) != turn {
			if time.Now().After(deadline) {
				t.Fatalf("turn %d was not learned from", turn)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	say(1, "Look at the invoice.", "The invoice rounding is broken, I left it.")
	say(2, "Make the buttons blue.", "Done.") // before the user was quiet
	settled(2)
	if asked.Load() != 1 || earlier.Load() {
		t.Fatalf("%d requests for two turns in a row, want one", asked.Load())
	}
	say(3, "why did you leave the invoice rounding", "Fixed.")
	settled(3)
	if !earlier.Load() {
		t.Fatal("the curator cannot see what the user complains about")
	}
	s.finishMemoryJobs()
	say4 := s.memoryJobs.latestTurn.Load()
	time.AfterFunc(0, func() { s.startExtraction(int(say4)) }) // a late timer of a closed session
	time.Sleep(50 * time.Millisecond)
	if asked.Load() != 2 {
		t.Fatal("a closed session asked the curator")
	}
}
