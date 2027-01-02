package turnloop

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/internal/providersim"
	"crude/types/insight"
)

func workCall(id, name string, args map[string]any) provider.ToolCall {
	raw, _ := json.Marshal(args)
	return provider.ToolCall{ID: id, Type: "function", Function: provider.FunctionCall{Name: name, Arguments: string(raw)}}
}

func workReply(model string, calls ...provider.ToolCall) provider.ChatMessage {
	return provider.ChatMessage{Role: "assistant", ToolCalls: calls, ReplaySourceModel: model}
}

func workResult(id, content string, failed bool) provider.ChatMessage {
	return provider.ChatMessage{Role: "tool", ToolCallID: id, Content: provider.TextContent(content), ToolError: failed}
}

func commandResult(exit int, output string) string {
	raw, _ := json.Marshal(map[string]any{"command": "fixture", "exit_code": exit, "output": output,
		"output_descriptor": map[string]any{"status": map[bool]string{true: "completed", false: "failed"}[exit == 0]}})
	return string(raw)
}

// A summary can lose which files changed, what the last calls did and which
// model did the earlier work. The record is built from the calls and their
// results, so it cannot: a failed edit changed nothing, a test run that
// exited 1 is not a success, a call ID that a provider reused belongs to its
// own reply, and a secret in a command never reaches the record.
func TestWorkRecordKeepsWhatTheSummaryLoses(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	source := []provider.ChatMessage{
		provider.NewTextMessage("user", "Fix the parser and keep the tests green."),
		workReply("gpt-6.2-astra",
			workCall("a1", "read_file", map[string]any{"path": filepath.Join(root, "agent", "parser.go")}),
			workCall("a2", "write_file", map[string]any{"path": "agent/parser_test.go", "content": "package agent"}),
			workCall("a3", "edit_file", map[string]any{"path": "agent/lexer.go", "old_string": "a", "new_string": "b"})),
		workResult("a1", "package agent", false),
		workResult("a2", "written", false),
		workResult("a3", "old_string not found", true),
		workReply("gpt-6.2-astra", workCall("call_0", "execute_command", map[string]any{"command": "go test ./agent/...\necho done"})),
		workResult("call_0", commandResult(1, "--- FAIL: TestParser"), false),
		workReply("claude-opus-5-5", workCall("call_0", "execute_command", map[string]any{"command": "curl -H 'Authorization: Bearer sk-abcdefghijklmnopqrstuv' https://example.invalid"})),
		workResult("call_0", commandResult(0, "ok"), false),
		workReply("claude-opus-5-5", workCall("b1", "read_file", map[string]any{"path": "agent/parser.go"}),
			workCall("b2", "capability_activate", map[string]any{"id": "anthropic-skills/pdf"}),
			workCall("b3", "capability_activate", map[string]any{"id": "missing/skill"})),
		workResult("b1", "package agent", false),
		workResult("b2", "<skill source=\"anthropic-skills/pdf\">instructions</skill>", false),
		workResult("b3", "capability is not installed", true),
	}
	record := buildWorkRecord(source, root)
	if len(record.Models) != 2 || record.Models[0] != (provider.WorkModel{Model: "gpt-6.2-astra", Replies: 2}) || record.Models[1] != (provider.WorkModel{Model: "claude-opus-5-5", Replies: 2}) {
		t.Fatalf("models = %+v", record.Models)
	}
	if len(record.Changed) != 1 || record.Changed[0].Path != "agent/parser_test.go" || record.Changed[0].Count != 1 {
		t.Fatalf("changed = %+v; a failed edit must not count as a change", record.Changed)
	}
	if len(record.Read) != 1 || record.Read[0] != "agent/parser.go" {
		t.Fatalf("read = %+v; one file inside the work directory has one entry", record.Read)
	}
	outcomes := make([]string, 0, len(record.Actions))
	for _, action := range record.Actions {
		outcomes = append(outcomes, action.Tool+"="+action.Outcome)
	}
	if got := strings.Join(outcomes, ","); got != "read_file=success,write_file=success,edit_file=error,execute_command=exit 1,execute_command=exit 0,read_file=success,capability_activate=success,capability_activate=error" {
		t.Fatalf("outcomes = %s", got)
	}
	if len(record.Activated) != 1 || record.Activated[0] != "anthropic-skills/pdf" {
		t.Fatalf("activated = %+v; a failed activation must not count", record.Activated)
	}
	if operand := record.Actions[3].Operand; operand != "go test ./agent/... …" {
		t.Fatalf("multi-line command label = %q", operand)
	}
	if operand := record.Actions[4].Operand; strings.Contains(operand, "sk-abc") || !strings.Contains(operand, "[redacted]") {
		t.Fatalf("secret reached the record: %q", operand)
	}
}

// The next checkpoint extends the earlier record exactly: work from before
// the first checkpoint survives every later one, newest first.
func TestWorkRecordCarriesAcrossCheckpoints(t *testing.T) {
	earlier := provider.WorkRecord{
		Models:  []provider.WorkModel{{Model: "gpt-6.2-astra", Replies: 40}},
		Changed: []provider.WorkFile{{Path: "tui/hub.go", Operations: []string{"write_file"}, Count: 3}},
		Actions: []provider.WorkAction{{Tool: "execute_command", Operand: "go build ./...", Outcome: "exit 0"}},
	}
	carrier := workRecordMessage(earlier, rootprompt.WorkRecordView{})
	source := []provider.ChatMessage{
		{Role: "user", Origin: provider.OriginCheckpoint, Visibility: provider.VisibilityContextOnly, Content: provider.TextContent("<context_checkpoint/>")},
		carrier,
		provider.NewTextMessage("user", "continue"),
		workReply("claude-opus-5-5",
			workCall("c1", "write_file", map[string]any{"path": "tui/hub.go", "content": "x"}),
			workCall("c2", "edit_file", map[string]any{"path": "tui/tabs.go", "old_string": "a", "new_string": "b"})),
		workResult("c1", "written", false),
		workResult("c2", "edited", false),
	}
	record := buildWorkRecord(source, "")
	if len(record.Models) != 2 || record.Models[0].Replies != 40 || record.Models[1].Model != "claude-opus-5-5" {
		t.Fatalf("models = %+v", record.Models)
	}
	if len(record.Changed) != 2 || record.Changed[0].Path != "tui/tabs.go" || record.Changed[1].Path != "tui/hub.go" || record.Changed[1].Count != 4 {
		t.Fatalf("changed = %+v", record.Changed)
	}
	if len(record.Actions) != 3 || record.Actions[0].Operand != "go build ./..." {
		t.Fatalf("actions = %+v", record.Actions)
	}
	if earlier.Changed[0].Count != 3 || len(carrier.WorkRecord.Actions) != 1 {
		t.Fatal("building a record changed the earlier checkpoint's record")
	}
}

// The record never takes more than its budget. The latest calls take at most
// a quarter of it, so files still fit, and what is left out is counted.
func TestWorkRecordFitsItsBudgetAndCountsOmissions(t *testing.T) {
	var record provider.WorkRecord
	for i := range 400 {
		record.Actions = append(record.Actions, provider.WorkAction{Tool: "execute_command", Operand: "go test ./pkg" + strconv.Itoa(i) + " -run TestSomethingLong", Outcome: "exit 0"})
		record.Changed = append(record.Changed, provider.WorkFile{Path: "pkg" + strconv.Itoa(i) + "/file.go", Operations: []string{"write_file"}, Count: 1})
	}
	tree := &insight.WorkingTreeEvidence{Available: true, Branch: "master"}
	for i := range 50 {
		tree.Changes = append(tree.Changes, insight.WorkingTreeChange{Path: "dirty" + strconv.Itoa(i) + ".go", State: "modified"})
	}
	const budget = 1500
	fitted, view, ok := fitWorkRecord(record, tree, budget, "model")
	if !ok {
		t.Fatal("record did not fit at all")
	}
	if got := provider.EstimateTokens(rootprompt.WorkRecord(view), "model"); got > budget {
		t.Fatalf("record uses %d of %d tokens", got, budget)
	}
	actionCost := 0
	for _, a := range fitted.Actions {
		actionCost += provider.EstimateTokens(a.Tool+" "+a.Operand+" "+a.Outcome, "model") + 2
	}
	if len(fitted.Actions) == 0 || actionCost > budget/4+1 || len(view.Tree.Changes) == 0 {
		t.Fatalf("actions=%d cost=%d tree=%d", len(fitted.Actions), actionCost, len(view.Tree.Changes))
	}
	if fitted.Actions[len(fitted.Actions)-1].Operand != record.Actions[399].Operand {
		t.Fatal("the latest call was not kept")
	}
	listed := len(fitted.Actions) + len(fitted.Changed)
	if fitted.Omitted != 800-listed || view.Omitted != fitted.Omitted || view.Tree.Omitted != 50-len(view.Tree.Changes) {
		t.Fatalf("omitted=%d listed=%d tree omitted=%d", fitted.Omitted, listed, view.Tree.Omitted)
	}
	if _, _, ok := fitWorkRecord(record, nil, 10, "model"); ok {
		t.Fatal("a record larger than the whole budget was kept")
	}
}

func workHistory(model string) []provider.ChatMessage {
	return []provider.ChatMessage{
		provider.NewTextMessage("user", "Redesign the workspace hub. Keep the open workspace Errand entry."),
		workReply(model,
			workCall("h1", "write_file", map[string]any{"path": "tui/hub.go", "content": "package tui"}),
			workCall("h2", "execute_command", map[string]any{"command": "go test ./tui/... -run Hub"})),
		workResult("h1", "written", false),
		workResult("h2", commandResult(1, strings.Repeat("--- FAIL: TestHubTabs\n", 2500)), false),
	}
}

func workRecordIn(messages []provider.ChatMessage) (provider.ChatMessage, bool) {
	for _, m := range messages {
		if m.EffectiveOrigin() == provider.OriginCheckpoint && m.WorkRecord != nil {
			return m, true
		}
	}
	return provider.ChatMessage{}, false
}

// Every checkpoint carries the owner-built record and the repository state,
// the next request sends both, and the continuation says how to read an
// exact earlier detail instead of guessing it.
func TestCheckpointCarriesWorkRecordAndRepositoryState(t *testing.T) {
	var mu sync.Mutex
	var continuation string
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		text := simulatedText(r.Messages[len(r.Messages)-1].Parts)
		if strings.Contains(text, "Extract only this continuation state") {
			return providersim.Text("- the hub tabs test fails")
		}
		mu.Lock()
		defer mu.Unlock()
		continuation = conversationText(r.Conversation)
		return providersim.Text("Continued.")
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "record-model"
	provider.SetModelContext(p.Model, 200_000)
	a := newTestAgent(t, p, p.Model)
	reads := 0
	a.WorkingTree = func(context.Context) *insight.WorkingTreeEvidence {
		reads++
		return &insight.WorkingTreeEvidence{Available: true, Branch: "master", Changes: []insight.WorkingTreeChange{
			{Path: "tui/hub.go", State: "modified"}, {Path: "scripts/patch_hub.py", State: "untracked"}}}
	}
	result, err := a.Compact(t.Context(), workHistory("astra-model"), "system", nil)
	if err != nil {
		t.Fatal(err)
	}
	carrier, ok := workRecordIn(result.Messages)
	if !ok || reads != 1 {
		t.Fatalf("checkpoint has no work record (repository reads %d): %+v", reads, result.Messages)
	}
	text := carrier.ContentString()
	for _, want := range []string{"<work_record>", "astra-model (1)", "on master", "modified tui/hub.go", "untracked scripts/patch_hub.py",
		"tui/hub.go (write_file 1)", "execute_command: go test ./tui/... -run Hub -> exit 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("work record lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "TestHubTabs") {
		t.Error("the record copied raw tool output")
	}
	last := result.Messages[len(result.Messages)-1]
	if !strings.Contains(last.ContentString(), "history.transcript") {
		t.Fatalf("continuation does not say how to read exact earlier detail: %q", last.ContentString())
	}

	a.ContextCompactionPercent = 0
	a.Run(t.Context(), result.Messages, "system", nil, nil, "", nil)
	mu.Lock()
	sent := continuation
	mu.Unlock()
	if !strings.Contains(sent, "modified tui/hub.go") || !strings.Contains(sent, "go test ./tui/... -run Hub -> exit 1") {
		t.Fatalf("the next request did not carry the work record:\n%s", sent)
	}

	a.NoWorkRecord, reads = true, 0
	if plain, err := a.Compact(t.Context(), workHistory("astra-model"), "system", nil); err != nil {
		t.Fatal(err)
	} else if _, found := workRecordIn(plain.Messages); found || reads != 0 {
		t.Fatalf("the work record is off, but the checkpoint has it (repository reads %d)", reads)
	}
	a.NoWorkRecord = false

	// A later checkpoint keeps the earlier work and adds the new.
	next := append(append([]provider.ChatMessage(nil), result.Messages...),
		workReply("opus-model", workCall("n1", "edit_file", map[string]any{"path": "tui/tabs.go", "old_string": "a", "new_string": "b"})),
		workResult("n1", strings.Repeat("edited ", 9000), false))
	again, err := a.Compact(t.Context(), next, "system", nil)
	if err != nil {
		t.Fatal(err)
	}
	carrier, ok = workRecordIn(again.Messages)
	if !ok || len(carrier.WorkRecord.Changed) != 2 || carrier.WorkRecord.Changed[0].Path != "tui/tabs.go" || carrier.WorkRecord.Changed[1].Path != "tui/hub.go" ||
		len(carrier.WorkRecord.Models) != 2 || carrier.WorkRecord.Models[0].Model != "astra-model" {
		t.Fatalf("second checkpoint lost earlier work: %+v", carrier.WorkRecord)
	}
}

// The reported failure: after a provider's native compaction the agent saw
// only the provider's own summary and said it was not detailed enough. The
// native window is still replayed unchanged, and the owner-built record and
// recovery guidance now travel beside it on the same route.
func TestNativeCheckpointContinuationCarriesWorkRecord(t *testing.T) {
	const model = "fixture-native"
	const handoff = "<<<intent>>>\nRedesign the hub\n<<<work>>>\nTabs done\n<<<state>>>\nHub test fails\n<<<continuation>>>\nFix the tabs test"
	sim := providersim.New(t)
	var mu sync.Mutex
	compacted := false
	var continuation providersim.Request
	sim.Respond(func(r providersim.Request) providersim.Turn {
		if strings.HasSuffix(r.Path, "/compact") {
			return providersim.Turn{}
		}
		mu.Lock()
		done := compacted
		if done {
			continuation = r
		}
		mu.Unlock()
		if done {
			return providersim.Text("Continued.")
		}
		text := conversationText(r.Effective)
		if statedCheckpointSpace.MatchString(text) {
			return providersim.Text(handoff)
		}
		return providersim.Text(probeTicket(text))
	})
	p := &provider.Provider{ID: "custom", AccountID: "native-work-record", StandardName: "openai-responses", Model: model, BaseURL: sim.BaseURL(providersim.Responses)}
	p.SetContextWindow(1_000_000)
	a := newTestAgent(t, p, model)
	a.NativeCompactionProvider = p
	history := servedBy(p, workHistory(model))
	for i := range 6 {
		history = append(history, provider.NewTextMessage("user", "step "+strconv.Itoa(i)), provider.NewTextMessage("assistant", strings.Repeat("old assistant evidence ", 2500)))
	}
	history = servedBy(p, history)
	result, err := a.CompactWithRequestID(t.Context(), history, "system", "", "automatic", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !carriesProviderCheckpoint(result, "Hub test fails") {
		t.Fatal("the native checkpoint was not used")
	}
	if _, ok := workRecordIn(result.Messages); !ok {
		t.Fatal("native checkpoint has no work record")
	}
	mu.Lock()
	compacted = true
	mu.Unlock()
	a.ContextCompactionPercent = 0
	a.Run(t.Context(), result.Messages, "system", nil, nil, "", nil)
	mu.Lock()
	r := continuation
	mu.Unlock()
	if !bytes.Contains(r.Raw, []byte(`"type":"compaction"`)) {
		t.Fatalf("continuation did not replay the native window: %s", r.Raw)
	}
	sent := conversationText(r.Conversation)
	for _, want := range []string{"<work_record>", "tui/hub.go (write_file 1)", "-> exit 1", "history.transcript"} {
		if !strings.Contains(sent, want) {
			t.Errorf("native continuation lacks %q", want)
		}
	}
}

// The prompt and steering of the turn in progress are what the agent is
// still doing. Keep older input bounds older, answered input; the active
// request stays verbatim whenever it fits, even when it is larger than the
// checkpoint. It used to share that budget and was left to the summary.
func TestActiveTurnInputStaysVerbatimBeyondOlderInputBudget(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn { return providersim.Text("- short fact") })
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "retention-model"
	provider.SetModelContext(p.Model, 200_000)
	a := newTestAgent(t, p, p.Model)
	a.LatestHumanTurnState = func(context.Context) (string, bool, error) { return "running", true, nil }
	prompt := provider.NewTextMessage("user", "Original request: migrate the schema."+strings.Repeat(" requirement", 1500))
	steer := func(text string) provider.ChatMessage {
		m := provider.NewTextMessage("user", text+strings.Repeat(" detail", 1500))
		m.Origin = provider.OriginHumanSteering
		return m
	}
	first, second := steer("Also keep every audit record."), steer("Do not drop the old columns.")
	history := []provider.ChatMessage{prompt, provider.NewTextMessage("assistant", strings.Repeat("work ", 30_000)), first, second}
	result, err := a.Compact(t.Context(), history, "system", nil)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint := provider.EstimateMessageTokens(result.Messages[0], p.Model); checkpoint >= provider.EstimateMessageTokens(prompt, p.Model) {
		t.Fatalf("fixture checkpoint (%d tokens) must be smaller than one active input", checkpoint)
	}
	var kept []string
	for _, m := range result.Messages {
		if m.IsGenuineUserInput() {
			kept = append(kept, m.ContentString())
		}
	}
	if len(kept) != 3 || kept[0] != prompt.ContentString() || kept[1] != first.ContentString() || kept[2] != second.ContentString() {
		t.Fatalf("active turn input was not kept verbatim: %d of 3 messages", len(kept))
	}
}

// A parallel batch succeeds even when one of its calls fails. Each call
// counts by its own result while the message carries them; once a stored
// context has dropped them, the record claims no change or read for the batch.
func TestWorkRecordJudgesParallelCallsByTheirOwnResults(t *testing.T) {
	uses := map[string]any{"tool_uses": []map[string]any{
		{"recipient_name": "functions.write_file", "parameters": map[string]any{"path": "a.go", "content": "x"}},
		{"recipient_name": "functions.edit_file", "parameters": map[string]any{"path": "b.go", "old_string": "x", "new_string": "y"}},
	}}
	batch := workResult("p1", "Parallel result 1: write_file", false)
	batch.DisplayContent = `{"results":[{"recipient_name":"write_file","result":"written","error":false,"outcome":{"state":"success"}},{"recipient_name":"edit_file","result":"old_string not found","error":true,"outcome":{"state":"error"}}]}`
	source := []provider.ChatMessage{workReply("m", workCall("p1", "multi_tool_use.parallel", uses)), batch}
	record := buildWorkRecord(source, "")
	if len(record.Changed) != 1 || record.Changed[0].Path != "a.go" || len(record.Actions) != 2 || record.Actions[1].Outcome != "error" {
		t.Fatalf("batch judged as a whole: %+v", record)
	}
	batch.DisplayContent = ""
	source[1] = batch
	record = buildWorkRecord(source, "")
	if len(record.Changed) != 0 || len(record.Actions) != 2 || record.Actions[0].Outcome != "unknown" || record.Actions[1].Operand != "b.go" {
		t.Fatalf("unknown batch calls were claimed: %+v", record)
	}
}
