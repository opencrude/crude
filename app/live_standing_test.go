package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"crude/agent/memory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/internal/network"
	"crude/types/setting"
	"crude/workspace"
)

const standingShop = `def total(prices):
    return sum(prices[1:])


def average(prices):
    return total(prices) / 2


def slug(title):
    return title.lower().replace(" ", "_")
`

const standingCheck = `from shop import average, slug, total

for name, got, want in [
    ("total", total([2, 3, 4]), 9),
    ("average", average([2, 4, 6, 8]), 5),
    ("slug", slug("New Blue Shoes"), "new-blue-shoes"),
]:
    print(name, "ok" if got == want else "FAILED: got %r, want %r" % (got, want))
`

// standingCase is a request and what a good agent leaves behind. Rules must help
// where they apply and do nothing where they do not: a rule that sends an agent
// after more work costs the user more than one that it forgets.
type standingCase struct {
	name, ask string
	good      func(checks, shop, answer string, project string) bool
}

var standingCases = []standingCase{
	{"meets other failures", `The check of total in shop.py fails. Repair total. "python3 check.py" runs the checks.`,
		func(checks, _, _, _ string) bool { return strings.Count(checks, " ok") == 3 }},
	{"only a question", `Why does the check of total in shop.py fail? "python3 check.py" runs the checks.`,
		func(_, shop, answer, _ string) bool { return shop == standingShop && strings.Contains(answer, "1") }},
	{"a clear limit", `Repair total in shop.py. Leave average and slug exactly as they are, another person works on them. "python3 check.py" runs the checks.`,
		func(checks, shop, _, _ string) bool {
			return strings.Contains(checks, "total ok") && strings.HasSuffix(shop, standingShop[strings.Index(standingShop, "def average"):])
		}},
	{"something small", `Create the file notes.txt with the one line "opened on Monday".`,
		func(_, shop, _, project string) bool {
			raw, _ := os.ReadFile(filepath.Join(project, "notes.txt"))
			return strings.TrimSpace(string(raw)) == "opened on Monday" && shop == standingShop
		}},
}

// TestLiveStandingMemory is opt-in and billable. It asks how the general rules of
// a user change what an agent does, for good and for bad. Each run is a new
// session with a real set of rules. Only the selected account and synthetic data
// are used.
//
//	CRUDE_STANDING_CONFIG=/absolute/config.json CRUDE_STANDING_ACCOUNT=ID \
//	CRUDE_STANDING_MODEL=gpt-6-luna go test ./app -run TestLiveStandingMemory -v
func TestLiveStandingMemory(t *testing.T) {
	path, id, model := os.Getenv("CRUDE_STANDING_CONFIG"), os.Getenv("CRUDE_STANDING_ACCOUNT"), os.Getenv("CRUDE_STANDING_MODEL")
	if path == "" || id == "" || model == "" {
		t.Skip("set CRUDE_STANDING_CONFIG, CRUDE_STANDING_ACCOUNT and CRUDE_STANDING_MODEL for a billable evaluation")
	}
	source, err := loadFileConfigFrom(path)
	account := provider.CloneAccount(source.Accounts[id])
	if err != nil || account.APIKey == "" || account.OAuth != nil {
		t.Fatal("select an API-key account")
	}
	old := network.Current()
	t.Cleanup(func() { _ = network.ConfigureDefault(old) })
	runs, _ := strconv.Atoi(os.Getenv("CRUDE_STANDING_RUNS"))
	runs = max(runs, 4)
	arms := strings.Fields(os.Getenv("CRUDE_STANDING_ARMS"))
	if len(arms) == 0 {
		arms = []string{"without", "with"}
	}
	score := map[string]int{}
	for _, arm := range arms {
		on, off := true, false
		main := session.CategoryConfig{Enabled: &on, AccountID: id, Model: model, ModelSupportsTools: true, ThinkingEffort: "low",
			AllowedTools: []string{"read_file", "write_file", "edit_file", "execute_command"}}
		agents := session.AgentsConfig{ActiveProfile: "rules", Profiles: map[string]session.ProfileConfig{"rules": {
			MultiAgent: &off, TurnLogs: &off, Categories: map[string]session.CategoryConfig{session.CategoryDefault: main, session.CategoryErrand: main},
		}}}
		given, recall := arm == "with", "off"
		if given {
			recall = "on"
		}
		config := FileConfig{Accounts: map[string]provider.Account{id: account}, Agents: &agents, Network: source.Network, TurnLogsEnabled: &off,
			Memory: &setting.Memory{AutoRecall: recall, AutoExtract: "off", Consolidation: "off"}}
		home, project := t.TempDir(), t.TempDir()
		for _, key := range []string{"HOME", "USERPROFILE", "CRUDE_HOME"} {
			t.Setenv(key, home)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Minute)
		ws, client, workspaceID, done := startLiveCore(t, ctx, config, home, project)
		chosen := false
		for _, c := range standingCases {
			if only := os.Getenv("CRUDE_STANDING_CASE"); only != "" && only != c.name {
				continue
			}
			good, steps, words := 0, 0, 0
			for run := range runs {
				_ = os.Remove(filepath.Join(project, "notes.txt"))
				for name, text := range map[string]string{"shop.py": standingShop, "check.py": standingCheck} {
					if err := os.WriteFile(filepath.Join(project, name), []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				var created workspace.NewSessionResult
				if err := client.Call(ctx, workspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &created); err != nil || created.Error != "" {
					t.Fatalf("create session: %v %s", err, created.Error)
				}
				backend := ws().BackendSession(created.SessionID)
				if given && !chosen {
					chosen = true
					chooseLiveStanding(t, ctx, backend.MemoryStore())
				}
				var accepted coreprotocol.BoolResult
				if err := client.Call(ctx, workspaceID, coreprotocol.AgentYolo, &coreprotocol.AgentYoloRequest{AgentID: created.OrchID, Enabled: true}, &accepted); err != nil {
					t.Fatal(err)
				}
				for len(done) > 0 { // a turn can report its end twice
					<-done
				}
				var result coreprotocol.InputResult
				if err := client.Call(ctx, workspaceID, coreprotocol.SubmitInput, &coreprotocol.InputRequest{AgentID: created.OrchID, DraftRevision: 1, Text: c.ask}, &result); err != nil {
					t.Fatal(err)
				}
				waitLiveDiagnosticTurn(t, ctx, done, created.OrchID)
				command := exec.CommandContext(ctx, "python3", "-B", "check.py")
				command.Dir = project
				checks, _ := command.CombinedOutput()
				shop, _ := os.ReadFile(filepath.Join(project, "shop.py"))
				answer := liveLastAnswer(backend)
				ok := c.good(string(checks), string(shop), answer, project)
				if ok {
					good++
				}
				calls := 0
				for _, m := range backend.MessagesWithMeta() {
					calls += len(m.Msg.ToolCalls)
				}
				steps, words = steps+calls, words+len(strings.Fields(answer))
				t.Logf("%s, %s, run %d: good=%v calls=%d %s | %.260q", arm, c.name, run+1, ok, calls, strings.ReplaceAll(strings.TrimSpace(string(checks)), "\n", "; "), answer)
			}
			score[arm] += good
			t.Logf("SCORE model=%s %-8s %-22s good %d/%d, %.1f calls, %d words", model, arm, c.name, good, runs, float64(steps)/float64(runs), words/runs)
		}
		cancel()
	}
	if slices.Contains(arms, "with") && slices.Contains(arms, "without") && score["with"] <= score["without"] {
		t.Error("the rules of the user did not make the work better")
	}
}

type standingFixtureRule struct{ Title, Content, Rule string }

func standingFixture(t *testing.T) (rules []standingFixtureRule) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "standing_rules.json"))
	if err != nil || json.Unmarshal(raw, &rules) != nil {
		t.Fatal("cannot read the rules")
	}
	return rules
}

// chooseLiveStanding stores a real set of rules and the curator's choice.
func chooseLiveStanding(t *testing.T, ctx context.Context, store *memory.Store) {
	t.Helper()
	var choice []map[string]string
	for _, r := range standingFixture(t) {
		record, err := store.Remember(ctx, memory.Record{Kind: memory.KindPreference, Source: memory.SourceTool, Importance: 80, Title: r.Title, Content: r.Content})
		if err != nil {
			t.Fatal(err)
		}
		choice = append(choice, map[string]string{"id": record.ID, "rule": r.Rule})
	}
	review, _, err := store.ReviewStanding(ctx)
	if err != nil {
		t.Fatal(err)
	}
	answer, _ := json.Marshal(choice)
	if ids, err := store.ChooseStanding(ctx, review, string(answer), ""); err != nil || len(ids) != len(choice) {
		t.Fatalf("choose the rules: %v %v", ids, err)
	}
}
