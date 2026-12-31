//go:build !js

package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/agent/sessionimport"
)

func originalFixture(t *testing.T) (*fakeRun, Binding, string) {
	t.Helper()
	r := newFakeRun(t, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	base := filepath.Join(home, "isolated")
	dir := filepath.Join(base, "sessions", "project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "past-1.jsonl")
	cwd, _ := json.Marshal(r.workDir)
	data := fmt.Sprintf(`{"type":"session","version":3,"id":"past-1","timestamp":"2026-12-01T00:00:00Z","cwd":%s}
{"type":"message","id":"m","timestamp":"2026-12-01T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Already seen"}]}}
`, cwd)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	p := r.agent.Provider
	p.AccountID = "saved"
	addr, err := p.AgentAddress()
	if err != nil {
		t.Fatal(err)
	}
	addr.Env["PI_CODING_AGENT_DIR"] = base
	p.BaseURL = addr.String()
	c := sessionimport.NewCatalog(sessionimport.Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }})
	c.Accounts = ProgramHomes(c, p.AccountID, addr)
	idx := sessionimport.NewIndex(t.TempDir())
	if _, err = idx.Refresh(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	page, err := idx.Browse(t.Context(), sessionimport.Query{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	e := page.Entries[0]
	b := Binding{Agent: addr.ID(), Cwd: r.workDir, Session: fakePastSession, Synced: "source", Imported: true, Original: &Original{Source: e.Source, Store: e.Store, Locator: e.Locator, AccountID: p.AccountID}}
	digest, err := VerifyOriginal(t.Context(), b, p)
	if err != nil {
		t.Fatal(err)
	}
	b.Original.Digest = digest
	if _, err = r.harness.Bindings.ClaimOriginal("session-1", b); err != nil {
		t.Fatal(err)
	}
	return r, b, path
}

func TestOriginalProgramLeaseAndQuotedHistory(t *testing.T) {
	r, b, path := originalFixture(t)
	ctx := t.Context()
	if _, err := r.harness.Bindings.ClaimOriginal("another", b); err == nil {
		t.Fatal("second writer")
	}
	prior := []provider.ChatMessage{{Role: "user", Content: provider.TextContent("Already seen"), InternalID: "source", Origin: "human"}, {Role: "user", Content: provider.TextContent("Crude question"), InternalID: "u", Origin: "human"}, {Role: "assistant", Content: provider.TextContent("Crude answer"), InternalID: "a"}}
	next := r.turn(ctx, prior, "Continue here", "")
	if next.doneReason() != "completed" {
		t.Fatalf("reason %s", next.doneReason())
	}
	after, ok := r.harness.Bindings.Get("session-1", "", b.Agent)
	if !ok || after.Original == nil || after.Original.Pending || after.Synced == b.Synced {
		t.Fatal(after)
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	r.turn(ctx, next.messages, "Do not fork", "")
	prompts := 0
	for _, event := range readFakeLog(t, r.logPath) {
		switch event.Method {
		case "new":
			t.Fatal("started a new session")
		case "prompt":
			prompts++
			if event.Session != fakePastSession || !strings.Contains(event.Text, "Crude answer") || !strings.Contains(event.Text, "Crude question") || !strings.Contains(event.Text, "Continue here") || strings.Contains(event.Text, "Already seen") {
				t.Fatal(event.Text)
			}
		}
	}
	if prompts != 1 {
		t.Fatal(prompts)
	}
}

func TestOriginalRefusesRewindAndUncertainDelivery(t *testing.T) {
	r, b, _ := originalFixture(t)
	r.turn(t.Context(), nil, "rewound", "")
	for _, e := range readFakeLog(t, r.logPath) {
		if e.Method == "new" || e.Method == "prompt" {
			t.Fatal(e)
		}
	}
	held, _ := r.harness.Bindings.Get("session-1", "", b.Agent)
	pending := cloneBinding(held)
	pending.Original.Pending = true
	if err := r.harness.Bindings.advanceOriginal("session-1", held, pending); err != nil {
		t.Fatal(err)
	}
	reloaded := &Bindings{Path: r.harness.Bindings.Path}
	if _, err := reloaded.ClaimOriginal("session-1", b); err == nil {
		t.Fatal("uncertain delivery replayable after restart")
	}
}

func TestOriginalWatermarkRejectsMidTurnRewrite(t *testing.T) {
	before := []sessionimport.Message{{Role: sessionimport.RoleUser, ID: "old"}}
	digest, err := recordDigest(before)
	if err != nil {
		t.Fatal(err)
	}
	prefix := sourcePrefix{count: len(before), digest: digest}
	record := &sessionimport.Session{Messages: append(before, sessionimport.Message{Role: sessionimport.RoleAssistant, ID: "new"})}
	if err = verifyPrefix(record, prefix); err != nil {
		t.Fatal(err)
	}
	record.Messages[0].ID = "other"
	if err = verifyPrefix(record, prefix); err == nil {
		t.Fatal("rewritten source accepted")
	}
	record.Messages = nil
	if err = verifyPrefix(record, prefix); err == nil {
		t.Fatal("truncated source accepted")
	}
}
