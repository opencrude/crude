package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/voicelink"
)

func TestVoiceDialogueSurvivesWithoutStartingWork(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	dir := filepath.Join(home, "sessions")
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("Fixture: keep branch names intact."), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := NewWithSessionDir("spoken", testConfig(), home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetWorkDir(root)
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	turns := []voicelink.Line{{Text: "My example branch is orchid."}, {Assistant: true, Text: "I heard orchid."}}
	for range 199 {
		turns = append(turns, voicelink.Line{Text: "Another thought."}, voicelink.Line{Assistant: true, Text: "Go on."})
	}
	turns[4].Text = "Remember the color crimson."
	turns[398].Text = "The flower was a tulip."
	if err := s.RecordVoiceDialogue(t.Context(), o.ID, turns, ""); err != nil {
		t.Fatal(err)
	}
	if o.TurnActive() || len(o.inputCh) != 0 {
		t.Fatal("a conversation started a coding run")
	}
	system, history, err := s.VoiceContext(t.Context(), o.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(system, "Fixture: keep branch names intact.") || strings.Contains(system, "test-key") || len(history) != len(turns) || history[0].Text != turns[0].Text || !history[1].Assistant {
		t.Fatalf("bad context: %d bytes, %d lines", len(system), len(history))
	}
	if history[4] != turns[4] || history[398] != turns[398] {
		t.Error("voice service projection lost a fact before transport")
	}
	if err := s.RecordVoiceDialogue(t.Context(), "a-different-agent", turns, ""); err == nil {
		t.Fatal("retargeted voice session")
	}
	path := s.dbPath
	s.Close()
	db, err := sessiondb.OpenAndMigrate(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	state, ok, err := sessiondb.LoadContextState(db, s.SessionID(), s.SessionID())
	if err != nil || !ok || len(state.Messages) != len(turns) {
		t.Fatalf("provider lost the call: %d, %v", len(state.Messages), err)
	}
	rows, err := sessiondb.LoadMessagesWithMeta(db)
	if err != nil || len(rows) != len(turns) {
		t.Fatalf("chat lost the call: %d, %v", len(rows), err)
	}
	for i, m := range state.Messages {
		if (m.EffectiveOrigin() == provider.OriginAssistant) != turns[i].Assistant || m.ContentString() != turns[i].Text || len(rows[i].Meta.Snapshots) != 1 || rows[i].Meta.Snapshots[0].Content != turns[i].Text {
			t.Fatalf("wrong speaker or text at row %d", i)
		}
	}
}

func TestVoiceHistoryNeverReopensPrivateContext(t *testing.T) {
	s, err := NewWithSessionDir("voice-private", testConfig(), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetWorkDir(t.TempDir())
	o, err := s.NewOrchestrator(newMockEventSender())
	if err != nil {
		t.Fatal(err)
	}
	visible := provider.NewTextMessage("user", "An ordinary question")
	hidden := provider.NewTextMessage("user", "Private instructions")
	hidden.Visibility = provider.VisibilityContextOnly
	future := provider.NewTextMessage("user", "Not the person")
	future.Origin = provider.OriginRuntimeContext
	// Even an inconsistent display cache is not permission to send private
	// or machine-authored input to another account as the person's voice.
	s.msgsMu.Lock()
	for _, msg := range []provider.ChatMessage{visible, hidden, future} {
		s.msgs = append(s.msgs, msg)
		s.displayMetas = append(s.displayMetas, canonicalizeDisplayMeta(msg, sessiondb.DisplayMeta{}, "", len(s.msgs), time.Now()))
	}
	s.msgsMu.Unlock()
	_, history, err := s.VoiceContext(t.Context(), o.ID)
	if err != nil || len(history) != 1 || history[0].Text != visible.ContentString() {
		t.Fatalf("incorrect projection: %d lines, %v", len(history), err)
	}
}
