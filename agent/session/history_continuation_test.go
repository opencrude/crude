//go:build !js

package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessionimport"
	"crude/agent/turnloop"
)

func TestHistorySwitchUsesOneChatBetweenTurns(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	dir := t.TempDir()
	ctx := t.Context()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	base := filepath.Join(home, ".pi", "agent")
	folder := filepath.Join(base, "sessions", "project")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	cwd, _ := json.Marshal(root)
	data := fmt.Sprintf(`{"type":"session","version":3,"id":"source-id","timestamp":"2026-12-01T00:00:00Z","cwd":%s}
{"type":"message","id":"m","timestamp":"2026-12-01T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Original text"}]}}
`, cwd)
	path := filepath.Join(folder, "source-id.jsonl")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c := sessionimport.NewCatalog(sessionimport.Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }})
	idx := sessionimport.NewIndex(t.TempDir())
	if _, err := idx.Refresh(ctx, c); err != nil {
		t.Fatal(err)
	}
	page, err := idx.Browse(ctx, sessionimport.Query{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	e := page.Entries[0]
	o, err := idx.Latest(ctx, c, e)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	addr := "acp:command?path=test-agent&env=" + url.QueryEscape("PI_CODING_AGENT_DIR="+base)
	cfg.Accounts["agent"] = provider.Account{ID: "agent", ProviderID: "acp", Connection: provider.Template{Name: "Agent", ProviderURL: addr, APIStandard: provider.AgentProtocolID, AuthType: provider.AuthNone}}
	id, _, err := SaveOpenedHistory(ctx, cfg, home, dir, root, o.Record, e)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ResumeSessionWithDir(filepath.Join(dir, id+".db"), cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	defer func() { _ = ForgetAgentSessions(id) }()
	s.SetWorkDir(root)
	before := s.MessagesWithMeta()
	rev := s.SettingsSnapshots().Revision
	s.turnGate.Lock()
	_, busy := s.ContinueHistory(ctx, idx, dir, root, "agent", AgentDefaultModel, true, rev)
	s.turnGate.Unlock()
	if busy == nil {
		t.Fatal("switched during a turn")
	}
	first, err := s.ContinueHistory(ctx, idx, dir, root, "agent", AgentDefaultModel, true, rev)
	if err != nil || first.Revision <= rev {
		t.Fatal(first.Revision, err)
	}
	changed := e
	changed.Size++
	owned := []sessionimport.Entry{changed}
	MarkImportedHistory(dir, owned)
	if owned[0].Imported != id {
		t.Fatal("lost the owner", owned)
	}
	newer := *o.Record
	newer.Title += " changed"
	if got, existing, err := SaveOpenedHistory(ctx, cfg, home, dir, root, &newer, changed); err != nil || !existing || got != id {
		t.Fatal(got, existing, err)
	}
	if _, err = s.ContinueHistory(ctx, idx, dir, root, "account", "test-model", false, rev); err == nil {
		t.Fatal("stale route change")
	}
	second, err := s.ContinueHistory(ctx, idx, dir, root, "account", "test-model", false, first.Revision)
	if err != nil || second.Revision <= first.Revision {
		t.Fatal(second.Revision, err)
	}
	if s.SessionID() != id || len(s.MessagesWithMeta()) != len(before) || s.MessagesWithMeta()[0].Msg.InternalID != before[0].Msg.InternalID {
		t.Fatal("different chat")
	}
	if _, err = s.ContinueHistory(ctx, idx, dir, root, "agent", AgentDefaultModel, true, second.Revision); err != nil {
		t.Fatal(err)
	}
}

type historyProgram chan string

func (p historyProgram) RunTurn(_ context.Context, turn *turnloop.ExternalTurn) (turnloop.ExternalStop, error) {
	var text strings.Builder
	for _, m := range turn.Messages {
		text.WriteString(m.Content.String())
	}
	p <- text.String()
	turn.Text("reply", "Understood.")
	return turnloop.ExternalEndTurn, nil
}

func TestImportedClaudeUsesAnotherProgramWithTranscript(t *testing.T) {
	home, dir, root := t.TempDir(), t.TempDir(), t.TempDir()
	cfg := testConfig()
	record := importedConversation()
	record.Source, record.SourceName = "claude-code", "Claude Code"
	cfg.Accounts["other"] = provider.Account{ID: "other", ProviderID: "acp", Connection: provider.Template{Name: "Claude Code", ProviderURL: "acp:codex-acp", APIStandard: provider.AgentProtocolID, AuthType: provider.AuthNone}}
	id, err := ImportHistory(t.Context(), cfg, home, dir, root, record, HistoryDigest(record), false)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ResumeSessionWithDir(filepath.Join(dir, id+".db"), cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetWorkDir(root)
	fake := make(historyProgram, 4)
	prev := turnloop.NewAgent(nil, "", nil).External
	turnloop.SetExternalRunner(fake)
	defer turnloop.SetExternalRunner(prev)
	for _, address := range []string{"acp:claude-acp", "acp:command?path=test-agent&env=" + url.QueryEscape("CLAUDE_CONFIG_DIR="+home)} {
		a := s.newAgent(&provider.Provider{ID: "other", StandardName: provider.AgentProtocolID, BaseURL: address}, false, nil)
		if _, err := a.External.RunTurn(t.Context(), &turnloop.ExternalTurn{Agent: a, SessionID: id}); !errors.Is(err, errOriginalUnavailable) || len(fake) != 0 {
			t.Fatal("unclaimed original", err)
		}
	}
	if _, err := s.ContinueHistory(t.Context(), nil, dir, root, "other", AgentDefaultModel, false, s.SettingsSnapshots().Revision); err != nil {
		t.Fatal(err)
	}
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SubmitInput(provider.PlainInput("which word?")) {
		t.Fatal("input not admitted")
	}
	select {
	case text := <-fake:
		for _, want := range []string{"remember the word fern", "I will remember fern.", "You are welcome.", "which word?"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %q: %s", want, text)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the other program received no turn")
	}
	waitTurnDone(t, sender, o.ID)
}
