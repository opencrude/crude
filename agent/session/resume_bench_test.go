package session

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	recoverytypes "crude/types/recovery"
)

// BenchmarkResumeWithUnfinishedRun opens a long session whose run stopped
// before it finished, as Crude does when it revives an agent. Resume reads
// the recovery archive and compares it once with the stored messages. It
// used to rewrite every transcript row and check each message twice, which
// took 7.7 s for a real session of 13,215 messages (2026-12-06).
func BenchmarkResumeWithUnfinishedRun(b *testing.B) {
	const turns = 1000
	home, directory := b.TempDir(), filepath.Join(b.TempDir(), "sessions")
	cfg := testConfig()
	s, err := NewWithSessionDir("resume-bench", cfg, home, directory)
	if err != nil {
		b.Fatal(err)
	}
	when := time.Unix(1_700_000_000, 0)
	answerText := strings.Repeat("Accepted output of one tool round. ", 8)
	var deltas []sessiondb.ContextMessageDelta
	for turn := 1; turn <= turns; turn++ {
		input := provider.NewTextMessage("user", fmt.Sprintf("Request number %d.", turn))
		input.InternalID = fmt.Sprintf("input-%d", turn)
		answer := provider.NewTextMessage("assistant", answerText)
		answer.InternalID = fmt.Sprintf("answer-%d", turn)
		deltas = append(deltas,
			contextDelta(input, canonicalizeDisplayMeta(input, sessiondb.DisplayMeta{DisplayRole: "user"}, "", turn, when), turn, when, "old-root"),
			contextDelta(answer, canonicalizeDisplayMeta(answer, sessiondb.DisplayMeta{DisplayRole: "assistant", TurnGeneration: uint64(turn)}, "", turn, when), turn, when, "old-root"))
	}
	s.msgsMu.Lock()
	_, err = s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{Append: deltas}})
	s.msgsMu.Unlock()
	if err != nil {
		b.Fatal(err)
	}
	archive := make([]provider.ChatMessage, len(deltas))
	for i, delta := range deltas {
		archive[i] = delta.Message
	}
	checkpoint := sessiondb.RecoveryCheckpoint{
		Status:  recoverytypes.Status{ID: "incident", AgentID: "old-root", Generation: turns, State: recoverytypes.Interrupted, StartedAt: when, UpdatedAt: when},
		Archive: archive, ActiveContext: archive, ContextOwnerID: s.sessionID,
	}
	if _, err := sessiondb.PublishContext(s.db, sessiondb.ContextPublication{
		SessionID: s.sessionID, AgentID: s.sessionID, RuntimeAgentID: "old-root", ExpectedRevision: s.contextRevision,
		Mutation: sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{Generation: 1, Reason: "accepted_output", Messages: archive}}, Recovery: &checkpoint,
	}); err != nil {
		b.Fatal(err)
	}
	path := s.dbPath
	s.Close()

	resume := func() *Session {
		resumed, err := ResumeSessionWithDir(path, cfg, home, directory)
		if err != nil {
			b.Fatal(err)
		}
		return resumed
	}
	first := resume()
	rows, err := sessiondb.LoadMessagesWithMeta(first.db)
	if _, kept := first.pendingRecoveries["old-root"]; err != nil || len(rows) != len(deltas) || !kept {
		b.Fatalf("resume lost the transcript or the unfinished run: rows=%d kept=%v error=%v", len(rows), kept, err)
	}
	first.Close()
	b.ReportAllocs()
	for b.Loop() {
		resume().Close()
	}
}
