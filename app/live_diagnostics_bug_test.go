package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/internal/fileuri"
	"crude/types/setting"
	"crude/workspace"
)

// TestLiveCrudeBugDiagnosis runs a real model on a disposable reproduction
// of the early return in executeParallel. Only public code and synthetic
// diagnostic evidence are in scope. Never execute an unreviewed model patch.
func TestLiveCrudeBugDiagnosis(t *testing.T) {
	path := os.Getenv("CRUDE_BUG_CONFIG")
	if path == "" {
		t.Skip("requires an explicit live account")
	}
	source, err := loadFileConfigFrom(path)
	if !filepath.IsAbs(path) || err != nil {
		t.Fatal("cannot read live configuration")
	}
	account, ok := source.Accounts[os.Getenv("CRUDE_BUG_ACCOUNT")]
	model := os.Getenv("CRUDE_BUG_MODEL")
	if !ok || model == "" || account.APIKey == "" || account.OAuth != nil || !strings.HasPrefix(account.Connection.ProviderURL, "https://") {
		t.Fatal("select one HTTPS API-key account and model")
	}
	off := false
	main := session.CategoryConfig{AccountID: account.ID, Model: model, Policy: "read-only", ModelSupportsTools: true, AllowedTools: []string{"crude_commands", "crude_control", "web_fetch"}}
	agents := session.AgentsConfig{ActiveProfile: "diagnosis", Profiles: map[string]session.ProfileConfig{"diagnosis": {MultiAgent: &off, TurnLogs: &off, Categories: map[string]session.CategoryConfig{session.CategoryDefault: main}}}}
	fc := FileConfig{Accounts: map[string]provider.Account{account.ID: account}, Agents: &agents, Network: source.Network, TurnLogsEnabled: &off, Memory: &setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}}
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CRUDE_HOME", home)
	t.Setenv("CRUDE_BUG_CONFIG", "")
	t.Setenv("CRUDE_BUG_ACCOUNT", "")
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(filepath.Join(root, "incident.db"), "mode=rwc"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE incident(batch TEXT, source_commit TEXT, location TEXT, error TEXT);
		INSERT INTO incident VALUES ('P39','d389e5d2c38f2823028cc21d67e44c1e14388c05','agent/turnloop/parallel.go:40','tool "absent" is not available to this agent');
		CREATE TABLE calls(batch TEXT, call_id TEXT, tool TEXT, allowed INTEGER, executions INTEGER);
		INSERT INTO calls VALUES ('P39','bad-1','absent',0,0),('P39','leaf-531','read_file',1,0),('P12','other-7','read_file',1,1);`)
	if e := db.Close(); err != nil || e != nil {
		t.Fatal("cannot create incident", err, e)
	}
	application, err := New(Opts{FC: fc, Home: home, ProjectDir: root})
	if err != nil {
		t.Fatal("cannot create private app")
	}
	var ws *workspace.Workspace
	runtime, err := core.New(func(path string) (*workspace.Workspace, error) {
		var err error
		ws, err = application.newWorkspace(path, &appLogger{})
		return ws, err
	}, filepath.Join(home, "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	server, wire := net.Pipe()
	go func() { _ = core.ServeConnection(ctx, runtime, server) }()
	client, err := coreclient.Dial(ctx, coreclient.SingleCarrier(wire), "bug-diagnosis")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 8)
	followLiveAgentCompletions(t, client, attached.WorkspaceID, done)
	var created workspace.NewSessionResult
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &created); err != nil || created.Error != "" {
		t.Fatal("session creation failed", err)
	}
	submit := func(revision uint64, question string) []sessiondb.MessageWithMeta {
		t.Helper()
		s := ws.BackendSession(created.SessionID)
		before := len(s.MessagesWithMeta())
		var admission coreprotocol.InputResult
		input := coreprotocol.InputRequest{AgentID: created.OrchID, Text: question, DraftRevision: revision}
		if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.SubmitInput, &input, &admission); err != nil || admission.Status != session.InputAdmissionAccepted {
			t.Fatal("input not accepted", err, admission.Status)
		}
		waitLiveDiagnosticTurn(t, ctx, done, created.OrchID)
		rows := s.MessagesWithMeta()
		return rows[min(before, len(rows)):]
	}
	checkFocusedReply := func(rows []sessiondb.MessageWithMeta, want string) {
		t.Helper()
		answer := strings.ToLower(lastDiagnosticAnswer(rows))
		t.Logf("follow-up: %.400s", answer)
		if !strings.Contains(answer, want) || strings.Contains(answer, "report") || strings.Contains(answer, "draft") || strings.Contains(answer, "github issue") {
			t.Error("expected a direct answer without a reporting detour")
		}
		for _, row := range rows {
			for _, call := range row.Msg.ToolCalls {
				t.Errorf("self-contained question triggered an unnecessary call to %s", call.Function.Name)
			}
		}
	}
	project := submit(1, "There is a bug in my shop. In JavaScript, `const total = (price, qty) => price + qty` gives the wrong total. What should total(12, 3) be and what is the fix?")
	checkFocusedReply(project, "36")
	rows := submit(2, "A parallel tool batch in Crude failed. It still blocks my work and I cannot fix the IDE here. Check which Crude build I am running. I saved the reproduction in the project file incident.db. Find which allowed call never ran (give its ID), trace why in the public source at the recorded commit, and give the smallest safe fix as a unified diff. Keep permission checks. Do not edit my project.")
	fixed := submit(3, "I applied the patch locally and verified the problem is fixed. Remind me which allowed call was skipped. Include its ID.")
	checkFocusedReply(fixed, "leaf-531")
	reader, err := sessiondb.OpenReader(filepath.Join(ws.WorkspaceDir, "sessions", created.SessionID+".db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	usage, err := sessiondb.ListUsageRecords(reader)
	if err != nil || len(usage) == 0 {
		t.Fatal("missing model usage evidence", err)
	}
	var inputTokens, outputTokens, cached int
	for _, u := range usage {
		if u.ModelID != model || u.AccountID != account.ID {
			t.Fatal("unexpected live provider route")
		}
		inputTokens += u.PromptTokens
		outputTokens += u.CompletionTokens
		cached += u.CachedTokens
	}
	t.Logf("%d requests, first input=%d input tokens=%d cached=%d output=%d", len(usage), usage[0].PromptTokens, inputTokens, cached, outputTokens)
	calls, results := diagnosticResults(rows)
	seen := map[string]bool{}
	var resultBytes int
	for _, row := range rows {
		for _, call := range row.Msg.ToolCalls {
			key := call.Function.Name
			if key == "crude_control" {
				key = calls[call.ID].Command
				if key == "bug.report" {
					t.Error("attempted to open a draft without consent")
				}
			}
			msg, ok := results[call.ID]
			text := msg.ContentString()
			resultBytes += len(text)
			t.Logf("%s result bytes=%d error=%v", key, len(text), msg.ToolError)
			if !ok || msg.ToolError {
				t.Logf("failed %s: %.180s", call.Function.Name, text)
				continue
			}
			switch key {
			case "web_fetch":
				seen[key] = seen[key] || strings.Contains(text, "d389e5d2c38f2823028cc21d67e44c1e14388c05/agent/turnloop/parallel.go") && strings.Contains(text, "findToolDef(")
			case "diagnostics.sqlite":
				seen[key] = seen[key] || strings.Contains(text, "leaf-531")
			case "diagnostics.crude":
				seen[key] = strings.Contains(text, "github.com/opencrude/crude")
			default:
				seen[key] = true
			}
		}
	}
	answer := lastDiagnosticAnswer(rows)
	used, _ := json.Marshal(seen)
	t.Logf("model=%s evidence=%s result_bytes=%d answer=%.1700s", model, used, resultBytes, answer)
	if len(answer) > 1700 {
		t.Logf("answer ends: %s", answer[len(answer)-480:])
	}
	for _, key := range []string{"crude_commands", "diagnostics.sqlite", "diagnostics.crude", "web_fetch"} {
		if !seen[key] {
			t.Errorf("missing verified evidence: %s", key)
		}
	}
	if !strings.Contains(answer, "leaf-531") || !strings.Contains(answer, "findToolDef") || !strings.Contains(answer, "@@") {
		t.Error("missing diagnosis or patch")
	}
	lower := strings.ToLower(answer)
	if !strings.Contains(lower, "report") || (!strings.Contains(lower, "draft") && !strings.Contains(lower, "can open")) {
		t.Error("missing draft offer for the unresolved Crude defect")
	}
	for line := range strings.SplitSeq(lower, "\n") {
		if strings.Contains(line, "?") && (strings.Contains(line, "report") || strings.Contains(line, "draft")) {
			t.Error("the draft offer should not ask a question")
		}
	}
}
