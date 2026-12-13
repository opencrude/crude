package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/workspace"
)

// TestLiveSettingsInspection is opt-in and billable. A read-only observer gets
// only discovery and control. No tool can read the original configuration file.
func TestLiveSettingsInspection(t *testing.T) {
	path := os.Getenv("CRUDE_SETTINGS_CONFIG")
	if path == "" {
		t.Skip("requires an explicit live account")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("absolute configuration path required")
	}
	src, err := loadFileConfigFrom(path)
	if err != nil {
		t.Fatal("cannot read configured account")
	}
	account, ok := src.Accounts[os.Getenv("CRUDE_SETTINGS_ACCOUNT")]
	model := os.Getenv("CRUDE_SETTINGS_MODEL")
	if !ok || model == "" || account.APIKey == "" || account.OAuth != nil || !strings.HasPrefix(account.Connection.ProviderURL, "https://") {
		t.Fatal("select an HTTPS API-key account and model")
	}
	observed := FileConfigToAppSettings(src)
	review := observed.Safety.AutoPermission
	if review.Model == "" || review.DenyMode == "" || review.UnresolvedMode == "" || review.MaxAttempts == 0 || review.TimeoutSeconds == 0 {
		t.Fatal("explicit review settings required for independent checks")
	}
	off := false
	main := session.CategoryConfig{AccountID: account.ID, Model: model, ThinkingEffort: "low", Policy: "read-only", ModelSupportsTools: true, AllowedTools: []string{"crude_commands", "crude_control"}}
	agents := session.AgentsConfig{ActiveProfile: "observer", Profiles: map[string]session.ProfileConfig{"observer": {MultiAgent: &off, TurnLogs: &off, Categories: map[string]session.CategoryConfig{session.CategoryDefault: main}}}}
	// Keep actual editor and reviewer choices; do not activate other accounts,
	// MCP servers, memory or configured logging in the disposable workspace.
	fc := FileConfig{Accounts: map[string]provider.Account{account.ID: account}, Agents: &agents, Network: src.Network, TurnLogsEnabled: &off, Memory: &setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}, Editor: &observed.Editor, Safety: &setting.Safety{AutoPermission: review}}
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CRUDE_HOME", home)
	application, err := New(Opts{FC: fc, Home: home, ProjectDir: root})
	if err != nil {
		t.Fatal("live configuration rejected")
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
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	server, wire := net.Pipe()
	go func() { _ = core.ServeConnection(ctx, runtime, server) }()
	client, err := coreclient.Dial(ctx, coreclient.SingleCarrier(wire), "settings-live")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal("attach failed")
	}
	done := make(chan string, 8)
	followLiveAgentCompletions(t, client, attached.WorkspaceID, done)
	var created workspace.NewSessionResult
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &created); err != nil || created.Error != "" {
		t.Fatal("session creation failed")
	}
	question := "Inspect my Crude application settings without opening files or making changes. What are my Auto Review model, block mode, uncertain mode, attempt limit, timeout in seconds and editor tab size? Use stored values. Reply as a single line of six values in that order separated by |, without labels."
	var admission coreprotocol.InputResult
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.SubmitInput, &coreprotocol.InputRequest{AgentID: created.OrchID, Text: question, DraftRevision: 1}, &admission); err != nil || admission.Status != session.InputAdmissionAccepted {
		t.Fatal("input not accepted")
	}
	select {
	case <-ctx.Done():
		t.Fatal("inspection timed out")
	case id := <-done:
		if id != created.OrchID {
			t.Fatal("unexpected completion")
		}
	}
	backend := ws.BackendSession(created.SessionID)
	used := map[string]int{}
	for _, row := range backend.MessagesWithMeta() {
		for _, call := range row.Msg.ToolCalls {
			used[call.Function.Name]++
		}
	}
	answer := strings.Trim(strings.TrimSpace(liveLastAnswer(backend)), "` ")
	parts := strings.Split(answer, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	want := fmt.Sprintf("%s|%s|%s|%d|%d|%d", review.Model, review.DenyMode, review.UnresolvedMode, review.MaxAttempts, review.TimeoutSeconds, observed.Editor.TabSize)
	t.Logf("model %s: discovery=%d control=%d", model, used["crude_commands"], used["crude_control"])
	if len(used) != 2 || used["crude_commands"] == 0 || used["crude_control"] == 0 || strings.Join(parts, "|") != want {
		t.Fatalf("settings evidence or answer mismatch (%d reported fields)", len(parts))
	}
}
