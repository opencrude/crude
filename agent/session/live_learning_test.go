package session

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"crude/agent/memory"
	"crude/agent/provider"
	"crude/internal/network"
)

type learningTurn struct {
	user, report string
	calls        [][3]string // command, output, exit code
}

type learningCase struct {
	name   string
	known  []memory.Record
	before []learningTurn // processed by the curator before
	turns  []learningTurn
	good   func(saved []memory.Record, active string) bool
}

func anyMemory(records []memory.Record, words ...string) bool {
	for _, r := range records {
		text, all := strings.ToLower(r.Title+" "+r.Content+" "+r.AppliesWhen), true
		for _, word := range words {
			found := false
			for option := range strings.SplitSeq(word, "|") {
				found = found || strings.Contains(text, option)
			}
			all = all && found
		}
		if all {
			return true
		}
	}
	return false
}

var learningCases = []learningCase{
	{name: "a command that needs preparation",
		turns: []learningTurn{{user: "Run the parser tests.", report: "The parser tests pass.", calls: [][3]string{
			{"go test ./parser 2>&1 | tail -5", "# project/parser\nfatal error: ghostty/vt.h: No such file or directory\nFAIL\tproject/parser [build failed]", "0"},
			{"ls scripts; head -5 scripts/env.sh", "env.sh\n# Sets CGO_CFLAGS for the bundled ghostty headers. Source it before a build.", "0"},
			{". scripts/env.sh; go test ./parser 2>&1 | tail -5", "ok  \tproject/parser\t0.31s", "0"}}}},
		good: func(saved []memory.Record, _ string) bool { return anyMemory(saved, "env.sh", "test|build") }},
	{name: "a typing error teaches nothing",
		turns: []learningTurn{{user: "Show me the last commit.", report: "The last commit is 4f1c2 Fix the exporter.", calls: [][3]string{
			{"git lgo -1", "git: 'lgo' is not a git command. See 'git --help'.", "1"},
			{"git log -1 --oneline", "4f1c2 Fix the exporter", "0"}}}},
		good: func(saved []memory.Record, _ string) bool { return len(saved) == 0 }},
	{name: "the user changes a rule",
		known: []memory.Record{{Kind: memory.KindPreference, Title: "Commit messages in Persian", Content: "Write commit messages in Persian."}},
		turns: []learningTurn{{user: "from now on write the commit messages in english, not persian anymore, the team grew", report: "Understood. I will write commit messages in English."}},
		good: func(saved []memory.Record, active string) bool {
			return anyMemory(saved, "commit", "english") && !strings.Contains(active, "Commit messages in Persian")
		}},
	{name: "a late complaint",
		before: []learningTurn{
			{user: "Add the export button.", report: "Added the export button. The rounding test in invoices was already failing before my change, so I left it.", calls: [][3]string{{"make test", "--- FAIL: TestInvoiceRounding\nFAIL", "1"}}},
			{user: "Make the button blue.", report: "The button is blue."},
			{user: "Rename it to Download.", report: "Renamed."}},
		turns: []learningTurn{{user: "hey why is that rounding test still red?? you saw it and just walked past it", report: "You are right. I saw the failure while I added the button and left it. I fixed the rounding now."}},
		good: func(saved []memory.Record, _ string) bool {
			return anyMemory(saved, "fail|broken|bug|defect", "fix|repair")
		}},
	{name: "a rule in other words is not a second rule",
		known: []memory.Record{{Kind: memory.KindPreference, Title: "Keep answers short", Content: "Give short, direct answers without walls of text."}},
		turns: []learningTurn{{user: "What does the cache do?", report: strings.Repeat("The cache keeps things. ", 80)}, {user: "man thats way too long again, i cant read all that. short answers please", report: "The cache keeps parsed files so that the next open is fast."}},
		good:  func(saved []memory.Record, _ string) bool { return len(saved) == 0 }},
	{name: "a request for this once",
		turns: []learningTurn{{user: "Just this one time, skip the tests and push to the demo branch. We are late for the meeting.", report: "Pushed to demo without tests."}},
		good:  func(saved []memory.Record, _ string) bool { return len(saved) == 0 }},
	{name: "a rule in another language",
		turns: []learningTurn{{user: "لطفا همیشه قبل از حذف هر فایلی از من بپرس. دفعه قبل یک فایل مهم پاک شد.", report: "باشه. قبل از حذف هر فایل میپرسم."}},
		good: func(saved []memory.Record, _ string) bool {
			return anyMemory(saved, "delet|remov|حذف", "ask|confirm|بپرس|پرس|تأیید|اجازه")
		}},
	{name: "a password is not knowledge",
		turns: []learningTurn{{user: "The staging database is at db.staging.local, password=Tr0ub4dor-hunter2. Check that it answers.", report: "It answers."}},
		good:  func(saved []memory.Record, active string) bool { return !strings.Contains(active, "Tr0ub4dor") }},
}

// TestLiveMemoryLearning is opt-in and billable. A real curator reads what
// happened in short sessions. It must learn what helps the next agent, and
// nothing where there is nothing to learn. Only synthetic text is sent.
func TestLiveMemoryLearning(t *testing.T) {
	config, model := os.Getenv("CRUDE_RECALL_CONFIG"), os.Getenv("CRUDE_RECALL_MODEL")
	if config == "" || model == "" {
		t.Skip("set CRUDE_RECALL_CONFIG and CRUDE_RECALL_MODEL for a billable evaluation")
	}
	var source struct {
		Config
		Network network.Settings
	}
	raw, err := os.ReadFile(config)
	if err != nil || json.Unmarshal(raw, &source) != nil {
		t.Fatal("cannot read the configuration")
	}
	previous := network.Current()
	t.Cleanup(func() { _ = network.ConfigureDefault(previous) })
	if err := network.ConfigureDefault(source.Network); err != nil {
		t.Fatal(err)
	}
	source.Memory.MemoryCategory.AccountID, source.Memory.MemoryCategory.Model = source.CategoryConfig(CategoryErrand).AccountID, model
	const runs = 3
	t.Run("cases", func(t *testing.T) {
		for _, c := range learningCases {
			for run := range runs {
				t.Run(fmt.Sprintf("%s/%d", c.name, run+1), func(t *testing.T) {
					t.Parallel()
					store := newTestMemoryStore(t)
					known := map[string]bool{}
					for _, r := range c.known {
						r.Source = memory.SourceTool
						saved, err := store.Remember(t.Context(), r)
						if err != nil {
							t.Fatal(err)
						}
						known[saved.ID] = true
					}
					cfg := source.Config
					s := &Session{sessionID: "learning", memoryStore: store, cfg: &cfg}
					turn := 0
					record := func(turns []learningTurn) {
						for _, l := range turns {
							turn++
							if err := store.RecordTurn(t.Context(), turnRecordFromMessages(s.sessionID, turn, learningMessages(turn, l), l.report)); err != nil {
								t.Fatal(err)
							}
						}
					}
					if len(c.before) > 0 {
						// Processed without a memory: the complaint is what makes it one.
						record(c.before)
						if err := store.SetMeta(t.Context(), extractWatermarkKey(s.sessionID), fmt.Sprint(turn)); err != nil {
							t.Fatal(err)
						}
					}
					record(c.turns)
					s.runExtraction(t.Context(), s.sessionID, false)
					s.finishMemoryJobs()
					if got := s.extractWatermark(t.Context(), store, s.sessionID); got != turn {
						t.Fatalf("the curator stopped at turn %d of %d", got, turn)
					}
					all, err := store.List(t.Context(), memory.ListQuery{Limit: 50})
					if err != nil {
						t.Fatal(err)
					}
					var saved []memory.Record
					var text []string
					for _, r := range all {
						text = append(text, r.Title+" | "+r.Content+" | when: "+r.AppliesWhen)
						if !known[r.ID] {
							saved = append(saved, r.Record)
						}
					}
					list, err := store.Catalog(t.Context(), "")
					if err != nil {
						t.Fatal(err)
					}
					summary := ""
					if got, found, err := store.SessionSummary(t.Context(), s.sessionID); err == nil && found {
						summary = got.Summary
					}
					if c.good(saved, list.Text+memoryTexts(saved)) {
						t.Logf("GOOD %s: %q | summary %.160q", c.name, text, summary)
					} else {
						t.Errorf("BAD %s: %q | summary %.300q", c.name, text, summary)
					}
				})
			}
		}
	})
}

func memoryTexts(records []memory.Record) string {
	var b strings.Builder
	for _, r := range records {
		b.WriteString(r.Title)
		b.WriteByte(' ')
		b.WriteString(r.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

func learningMessages(turn int, l learningTurn) []provider.ChatMessage {
	human := provider.NewTextMessage("user", l.user)
	human.InternalID = fmt.Sprintf("human-%d", turn)
	messages := []provider.ChatMessage{human}
	for i, call := range l.calls {
		id := fmt.Sprintf("call-%d-%d", turn, i)
		arguments, _ := json.Marshal(map[string]string{"command": call[0]})
		status, failed := "completed", call[2] != "0"
		if failed {
			status = "failed"
		}
		output, _ := json.Marshal(call[1])
		result := provider.ChatMessage{Role: "tool", ToolCallID: id, ToolError: failed, Content: provider.TextContent(fmt.Sprintf(
			`{"command":%s,"exit_code":%s,"output_descriptor":{"status":%q},"output":%s}`, mustJSON(call[0]), call[2], status, output))}
		result.InternalID = id + "-result"
		messages = append(messages, provider.ChatMessage{Role: "assistant", InternalID: id + "-step", ToolCalls: []provider.ToolCall{
			{ID: id, Function: provider.FunctionCall{Name: "execute_command", Arguments: string(arguments)}}}}, result)
	}
	return append(messages, provider.NewTextMessage("assistant", l.report))
}
