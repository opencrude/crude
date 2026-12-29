package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/collaboration"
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
	background, history, err := s.VoiceContext(t.Context(), o.ID)
	if err != nil {
		t.Fatal(err)
	}
	system := strings.Join(background, "\n")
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

// On a phone, "I'll include the thermos note" stood above the words that asked
// for the thermos. The voice answers at once, and the run takes the words later.
func TestVoiceAnswerStaysBelowItsRequest(t *testing.T) {
	for _, end := range []string{"admitted", "stopped", "closed"} {
		t.Run(end, func(t *testing.T) {
			s, store, agent, _ := collaborationContractFixture(t)
			s.cfg = testConfig()
			s.runtimeProfile = NewRuntimeProfile(s.cfg)
			s.turnNumber = 1
			root := NewOrchestrator(agent.ID, s)
			root.RuntimeEpoch = agent.RuntimeEpoch
			sender := newMockEventSender()
			root.sender = sender
			s.orchestrators = map[string]*Orchestrator{agent.ID: root}
			run, err := store.StartRun(t.Context(), collaboration.StartRunRequest{AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginHuman})
			if err != nil {
				t.Fatal(err)
			}
			ask := func(text string) {
				t.Helper()
				if _, err := store.Publish(t.Context(), collaboration.PublishRequest{SenderID: "human", Origin: collaboration.OriginHuman, Kind: collaboration.EventHumanSteering, RecipientIDs: []string{agent.ID}, RunID: run.ID, Body: text, IdempotencyKey: text, References: []collaboration.Reference{{Kind: "history_message", ID: text}}}); err != nil {
					t.Fatal(err)
				}
			}
			say := func(lines ...voicelink.Line) {
				t.Helper()
				if err := s.RecordVoiceDialogue(t.Context(), agent.ID, lines, ""); err != nil {
					t.Fatal(err)
				}
			}
			chat := func() string {
				var rows []string
				for _, meta := range s.displayMetas {
					if !meta.ContextOnly {
						rows = append(rows, meta.Snapshots[0].Content)
					}
				}
				return strings.Join(rows, " | ")
			}
			say(voicelink.Line{Text: "Hello."}, voicelink.Line{Assistant: true, Text: "Hi."})
			ask("Bring a thermos.")
			say(voicelink.Line{Assistant: true, Text: "I'll add the thermos."})
			ask("And a map.")
			say(voicelink.Line{Assistant: true, Text: "The map too."})
			say(voicelink.Line{Text: "How far is the moon?"}, voicelink.Line{Assistant: true, Text: "Far."})
			if got := chat(); got != "Hello. | Hi. | How far is the moon? | Far." {
				t.Fatalf("while the run is busy: %s", got)
			}
			if _, history, err := s.VoiceContext(t.Context(), agent.ID); err != nil || len(history) != 6 || history[4].Text != "I'll add the thermos." {
				t.Fatalf("a new connection forgets its own words: %+v, %v", history, err)
			}
			want := "Hello. | Hi. | How far is the moon? | Far. | Bring a thermos. | I'll add the thermos. | And a map. | The map too."
			if end == "closed" {
				s.releaseSpeech(t.Context(), func(heldSpeech) bool { return true })
				want = "Hello. | Hi. | How far is the moon? | Far. | I'll add the thermos. | The map too."
			} else {
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				messages, _, flush := s.humanSteeringMessages(ctx, s.db, s.sessionID, agent.ID, run.ID, agent.RuntimeEpoch, "test-model", sender)
				if err := flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				for range 2 {
					words := <-messages
					if end == "stopped" {
						words.Release("The person stopped the run.")
					} else if err := words.Admit([]provider.ChatMessage{words.Message}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if got := chat(); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}
