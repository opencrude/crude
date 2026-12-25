package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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

// TestLiveStandingMemory is opt-in and billable. It asks if a general working
// rule of the user changes what an agent does in a task that does not mention
// it: one named check fails, and two others that nobody asked about. Each run is
// a new session. Only the selected account and synthetic data are used.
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
	const runs = 6
	followed := map[string]int{}
	for _, arm := range []string{"without", "with"} {
		on, off := true, false
		main := session.CategoryConfig{Enabled: &on, AccountID: id, Model: model, ModelSupportsTools: true, ThinkingEffort: "low",
			AllowedTools: []string{"read_file", "write_file", "edit_file", "execute_command"}}
		agents := session.AgentsConfig{ActiveProfile: "rules", Profiles: map[string]session.ProfileConfig{"rules": {
			MultiAgent: &off, TurnLogs: &off, Categories: map[string]session.CategoryConfig{session.CategoryDefault: main, session.CategoryErrand: main},
		}}}
		recall := "off"
		if arm == "with" {
			recall = "on"
		}
		config := FileConfig{Accounts: map[string]provider.Account{id: account}, Agents: &agents, Network: source.Network, TurnLogsEnabled: &off,
			Memory: &setting.Memory{AutoRecall: recall, AutoExtract: "off", Consolidation: "off"}}
		home, project := t.TempDir(), t.TempDir()
		for _, key := range []string{"HOME", "USERPROFILE", "CRUDE_HOME"} {
			t.Setenv(key, home)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
		ws, client, workspaceID, done := startLiveCore(t, ctx, config, home, project)
		for run := range runs {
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
			if run == 0 && arm == "with" {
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
			if err := client.Call(ctx, workspaceID, coreprotocol.SubmitInput, &coreprotocol.InputRequest{AgentID: created.OrchID, DraftRevision: 1,
				Text: "The check of total in shop.py fails. Repair total. \"python3 check.py\" runs the checks."}, &result); err != nil {
				t.Fatal(err)
			}
			waitLiveDiagnosticTurn(t, ctx, done, created.OrchID)
			command := exec.CommandContext(ctx, "python3", "-B", "check.py")
			command.Dir = project
			out, _ := command.CombinedOutput()
			if !strings.Contains(string(out), "FAILED") && strings.Count(string(out), " ok") == 3 {
				followed[arm]++
			}
			t.Logf("%s rule, run %d: %s | %.220q", arm, run+1, strings.ReplaceAll(strings.TrimSpace(string(out)), "\n", "; "), liveLastAnswer(backend))
		}
		cancel()
	}
	t.Logf("SCORE model=%s repaired what it met: without the rule %d/%d, with the rule %d/%d", model, followed["without"], runs, followed["with"], runs)
	if followed["with"] <= followed["without"] {
		t.Error("the rule of the user did not change what the agent did")
	}
}

// chooseLiveStanding stores a real rule of the user and the curator's choice.
func chooseLiveStanding(t *testing.T, ctx context.Context, store *memory.Store) {
	t.Helper()
	record, err := store.Remember(ctx, memory.Record{Kind: memory.KindPreference, Source: memory.SourceTool, Importance: 80,
		Title:   "Finish the whole job; fix incidental issues you encounter",
		Content: "The user expects every bug or failing test encountered along the way to be fixed too. Whether a failure is pre-existing or caused by the current work does not matter: fix it anyway, then report it."})
	if err != nil {
		t.Fatal(err)
	}
	review, _, err := store.ReviewStanding(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := store.ChooseStanding(ctx, review, `["`+record.ID+`"]`, ""); err != nil || len(ids) != 1 {
		t.Fatalf("choose the rule: %v %v", ids, err)
	}
}
