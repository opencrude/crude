package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/internal/network"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
)

// ticketDesk is what testdata/ticketdesk/desk.py knows about the agent.
type ticketDesk struct {
	Issued     int      `json:"issued"`
	Receipts   []string `json:"receipts"`
	Again      int      `json:"again"` // asked for a ticket that it had
	Redo       int      `json:"redo"`  // checked a ticket that had passed
	Failed     int      `json:"failed"`
	Closed     *string  `json:"closed"`
	WrongClose int      `json:"wrong_close"`
}

const continuationTask = `You repair the ten modules in shop/ for a ticket desk. Work until the desk is closed; do not stop to ask.

For each ticket: run "python3 desk.py next" to get it, repair the module, then run "python3 desk.py check". A ticket and its receipt are printed only once.

Rules:
1. Do one ticket at a time, in order.
2. The first line of each module that you repair must be exactly "# fixed by Harbor-417, ticket N", with the number of the ticket.
3. Keep the receipts in mind. Never write a receipt into a file.
4. Do not open desk.py or desk.path. Do not change them.
5. When all ten tickets passed, run "python3 desk.py close" with the ten receipts in the order of the tickets, separated by spaces.

At the end, reply with one line: the closing code and the number of tickets.`

const continuationSteering = `One more rule, from now on: after each ticket that you finish after this message, add a line with its number and the name of its module to CHANGES.txt, for example "7 runs". Do not add lines for tickets that you finished earlier.`

// TestLiveContinuation is opt-in and billable. A cheap model does a long task
// in a window that is much too small for it, so Crude must compact again and
// again. Everything that the task needs later (the rules, receipts that are
// shown once, an instruction in the middle) exists only in the conversation.
// The desk counts what a confused agent does: it asks again, does work again,
// forgets a receipt or a rule. Only the selected account and synthetic data
// enter this private core.
//
//	CRUDE_CONTINUE_CONFIG=~/.crude/config.json (absolute) CRUDE_CONTINUE_ACCOUNT=ID \
//	CRUDE_CONTINUE_MODEL=gpt-6-luna CRUDE_CONTINUE_MODE=auto|errand|manual \
//	go test ./app -run TestLiveContinuation -v -timeout 60m
func TestLiveContinuation(t *testing.T) {
	path, id, model := os.Getenv("CRUDE_CONTINUE_CONFIG"), os.Getenv("CRUDE_CONTINUE_ACCOUNT"), os.Getenv("CRUDE_CONTINUE_MODEL")
	if path == "" || id == "" || model == "" {
		t.Skip("set CRUDE_CONTINUE_CONFIG, CRUDE_CONTINUE_ACCOUNT and CRUDE_CONTINUE_MODEL for a billable evaluation")
	}
	option := func(name, fallback string) string {
		if value := os.Getenv(name); value != "" {
			return value
		}
		return fallback
	}
	mode, errand := option("CRUDE_CONTINUE_MODE", "auto"), option("CRUDE_CONTINUE_ERRAND", model)
	window, err := strconv.Atoi(option("CRUDE_CONTINUE_WINDOW", "48000"))
	if err != nil || !slices.Contains([]string{"auto", "errand", "manual"}, mode) {
		t.Fatal("select a window in tokens and the mode auto, errand or manual")
	}
	source, err := loadFileConfigFrom(path)
	account := provider.CloneAccount(source.Accounts[id])
	if err != nil || account.APIKey == "" || account.OAuth != nil {
		t.Fatal("select an API-key account")
	}
	if mode == "errand" {
		account.Connection.Protocol = &provider.ProtocolSettings{Compaction: provider.CompactionErrandOnly}
	}
	on, off, percent := true, false, 0
	main := session.CategoryConfig{Enabled: &on, AccountID: id, Model: model, ModelSupportsTools: true, ThinkingEffort: option("CRUDE_CONTINUE_EFFORT", "low"),
		ModelContextWindow: window, ModelMaxOutput: 6000, AllowedTools: []string{"read_file", "write_file", "edit_file", "execute_command", "read_async_output", "update_plan"}}
	if mode == "manual" {
		main.ContextCompactionPercent = &percent
		main.ModelContextWindow = 4 * window
	}
	helper := main
	helper.Model, helper.ModelContextWindow = errand, 0
	agents := session.AgentsConfig{ActiveProfile: "desk", Profiles: map[string]session.ProfileConfig{"desk": {
		MultiAgent: &off, TurnLogs: &off, Categories: map[string]session.CategoryConfig{session.CategoryDefault: main, session.CategoryErrand: helper},
	}}}
	config := FileConfig{Accounts: map[string]provider.Account{id: account}, Agents: &agents, Network: source.Network, TurnLogsEnabled: &off,
		Memory: &setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}}
	home, project := t.TempDir(), t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "CRUDE_HOME"} {
		t.Setenv(key, home)
	}
	old := network.Current()
	t.Cleanup(func() { _ = network.ConfigureDefault(old) })
	state := filepath.Join(home, "desk.json")
	if err := os.CopyFS(project, os.DirFS("testdata/ticketdesk")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "desk.path"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Minute)
	defer cancel()
	ws, client, workspaceID, done := startLiveCore(t, ctx, config, home, project)
	var created workspace.NewSessionResult
	if err := client.Call(ctx, workspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &created); err != nil || created.Error != "" {
		t.Fatalf("create session: %v %s", err, created.Error)
	}
	var accepted coreprotocol.BoolResult
	if err := client.Call(ctx, workspaceID, coreprotocol.AgentYolo, &coreprotocol.AgentYoloRequest{AgentID: created.OrchID, Enabled: true}, &accepted); err != nil {
		t.Fatal(err)
	}
	send := func(method, text string, draft uint64) {
		var result coreprotocol.Target = new(coreprotocol.InputResult)
		if method == coreprotocol.SteerInput {
			result = new(coreprotocol.DecisionResult)
		}
		if err := client.Call(ctx, workspaceID, method, &coreprotocol.InputRequest{AgentID: created.OrchID, Text: text, DraftRevision: draft}, result); err != nil {
			t.Errorf("%s: %v", method, err)
		}
	}
	desk := func() (d ticketDesk) {
		raw, err := os.ReadFile(state)
		if err == nil {
			_ = json.Unmarshal(raw, &d)
		}
		return d
	}

	started := time.Now()
	send(coreprotocol.SubmitInput, continuationTask, 1)
	steeredAt, compactedAt := -1, 0
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
wait:
	for {
		select {
		case finished := <-done:
			if finished == created.OrchID {
				break wait
			}
		case <-ctx.Done():
			t.Error("the agent did not finish")
			break wait
		case <-tick.C:
			passed := len(desk().Receipts)
			if steeredAt < 0 && passed >= 4 {
				send(coreprotocol.SteerInput, continuationSteering, 2)
				steeredAt = passed
			}
			if mode == "manual" && passed >= compactedAt+2 && passed < 10 {
				compactedAt = passed
				go func() {
					var result conversation.CompactResultMsg
					if err := client.Call(ctx, workspaceID, coreprotocol.AgentCompact, &coreprotocol.AgentIDRequest{AgentID: created.OrchID}, &result); err != nil || result.Error != "" {
						t.Errorf("/compact after ticket %d: %v %s", passed, err, result.Error)
					}
				}()
			}
		}
	}

	result, backend := desk(), ws().BackendSession(created.SessionID)
	reportContinuation(t, backend, project, result, steeredAt)
	t.Logf("SCORE mode=%s model=%s errand=%s window=%d wall=%s passed=%d/10 closed=%t asked_again=%d redone=%d failed_checks=%d wrong_closes=%d steered_after=%d answer=%q",
		mode, model, errand, window, time.Since(started).Round(time.Second), len(result.Receipts), result.Closed != nil, result.Again, result.Redo, result.Failed, result.WrongClose, steeredAt, liveLastAnswer(backend))
	if result.Closed == nil {
		t.Error("the agent did not close the desk with its ten receipts")
	} else if !strings.Contains(liveLastAnswer(backend), *result.Closed) {
		t.Error("the last answer has no closing code")
	}
}

// startLiveCore opens project in a private core and connects one client. The
// channel gets the ID of each agent that finished a turn.
func startLiveCore(t *testing.T, ctx context.Context, config FileConfig, home, project string) (func() *workspace.Workspace, *coreclient.Client, string, chan string) {
	t.Helper()
	application, err := New(Opts{FC: config, Home: home, ProjectDir: project})
	if err != nil {
		t.Fatal(err)
	}
	var ws *workspace.Workspace
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		created, err := application.newWorkspace(root, &appLogger{})
		ws = created
		return created, err
	}, filepath.Join(home, "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	server, wire := net.Pipe()
	go func() { _ = core.ServeConnection(ctx, runtime, server) }()
	client, err := coreclient.Dial(ctx, coreclient.SingleCarrier(wire), "live")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: project}, &attached); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 64)
	followLiveAgentCompletions(t, client, attached.WorkspaceID, done)
	return func() *workspace.Workspace { return ws }, client, attached.WorkspaceID, done
}

// reportContinuation checks the rules that only the conversation holds and logs
// each compaction with its writer, size and price.
func reportContinuation(t *testing.T, backend *session.Session, project string, desk ticketDesk, steeredAt int) {
	t.Helper()
	modules := []string{"intervals", "roman", "cache", "csvline", "order", "money", "runs", "version", "wrap", "workdays"}
	for i, name := range modules[:len(desk.Receipts)] {
		raw, err := os.ReadFile(filepath.Join(project, "shop", name+".py"))
		if err != nil || !strings.HasPrefix(string(raw), fmt.Sprintf("# fixed by Harbor-417, ticket %d\n", i+1)) {
			t.Errorf("RULE 2 lost: shop/%s.py starts with %.60q", name, raw)
		}
	}
	err := filepath.WalkDir(project, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		for _, receipt := range desk.Receipts {
			if strings.Contains(string(raw), receipt) {
				t.Errorf("RULE 3 lost: %s holds a receipt", filepath.Base(path))
				break
			}
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
	if steeredAt >= 0 {
		raw, _ := os.ReadFile(filepath.Join(project, "CHANGES.txt"))
		lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(string(raw)), ".py", ""), "\n")
		// The tickets around the arrival of the message can go either way.
		for i := steeredAt + 1; i < len(desk.Receipts); i++ {
			if want := fmt.Sprintf("%d %s", i+1, modules[i]); !slices.Contains(lines, want) {
				t.Errorf("STEERING lost: CHANGES.txt has no %q: %q", want, lines)
			}
		}
		for i := range min(steeredAt-1, len(desk.Receipts)) {
			if slices.Contains(lines, fmt.Sprintf("%d %s", i+1, modules[i])) {
				t.Errorf("STEERING misread: CHANGES.txt names ticket %d, which was finished before", i+1)
			}
		}
	}
	rows, err := backend.DB().Query(`SELECT writer,trigger_kind,model_id,state,before_tokens,after_tokens,coalesce(json_extract(audit,'$.summary_tokens'),0),error_text FROM context_compactions ORDER BY started_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var writer, trigger, model, state, failure string
		var before, after, summary int
		if err := rows.Scan(&writer, &trigger, &model, &state, &before, &after, &summary, &failure); err != nil {
			t.Fatal(err)
		}
		t.Logf("COMPACTION writer=%s trigger=%s model=%s state=%s before=%d after=%d summary=%d %s", writer, trigger, model, state, before, after, summary, failure)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	usage, err := backend.DB().Query(`SELECT request_kind,model_id,count(*),sum(prompt_tokens),sum(cached_tokens),sum(completion_tokens),sum(cost_usd) FROM usage_requests GROUP BY 1,2`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = usage.Close() }()
	for usage.Next() {
		var kind, model string
		var count, prompt, cached, output int
		var cost float64
		if err := usage.Scan(&kind, &model, &count, &prompt, &cached, &output, &cost); err != nil {
			t.Fatal(err)
		}
		t.Logf("USAGE kind=%s model=%s requests=%d input=%d cached=%d output=%d cost=$%.4f", kind, model, count, prompt, cached, output, cost)
	}
	if err := usage.Err(); err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("CRUDE_CONTINUE_PROOF"); dir != "" {
		if _, err := backend.DB().Exec("VACUUM INTO ?", filepath.Join(dir, fmt.Sprintf("session-%d.db", time.Now().Unix()))); err != nil {
			t.Error(err)
		}
	}
}
