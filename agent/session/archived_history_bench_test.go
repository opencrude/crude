package session

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/recovery"
)

// BenchmarkColdResumeArchivedHistory compares the same live context and
// interrupted checkpoint tail with different amounts of archived evidence.
// The open benchmark with an uncompacted context cannot distinguish work
// required to replay the next request from work on old, unused history.
func BenchmarkColdResumeArchivedHistory(b *testing.B) {
	for _, prior := range []int{32, 2000} {
		for _, interrupted := range []bool{false, true} {
			b.Run(fmt.Sprintf("rows=%d/interrupted=%t", prior, interrupted), func(b *testing.B) {
				benchmarkColdResumeArchivedHistory(b, prior, interrupted)
			})
		}
	}
}

func benchmarkColdResumeArchivedHistory(b *testing.B, prior int, interrupted bool) {
	b.Helper()
	home, sessions := b.TempDir(), filepath.Join(b.TempDir(), "sessions")
	cfg := testConfig()
	s, err := NewWithSessionDir("cold-archive", cfg, home, sessions)
	if err != nil {
		b.Fatal(err)
	}
	stamp := time.Unix(1_700_000_000, 0)
	word := strings.Repeat("Durable accepted outcome. ", 65)
	deltas := make([]sessiondb.ContextMessageDelta, prior)
	archive := make([]provider.ChatMessage, 0, prior+2)
	for i := range prior {
		message := provider.NewTextMessage("assistant", word)
		message.InternalID = fmt.Sprintf("archived-%d", i)
		archive = append(archive, message)
		meta := canonicalizeDisplayMeta(message, sessiondb.DisplayMeta{}, "", i, stamp)
		deltas[i] = contextDelta(message, meta, i+1, stamp, "root")
	}
	accepted, err := s.publishRootContext(sessiondb.ContextPublication{
		TranscriptAppend: deltas,
		ArchiveAdvance:   &sessiondb.ArchiveAdvance{Append: archive},
		Mutation: sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{
			Generation: 1, Reason: "compacted", Messages: []provider.ChatMessage{},
		}},
	})
	if err != nil || accepted.ArchiveHead == nil {
		b.Fatalf("seal prior archive: %v", err)
	}
	live := provider.NewTextMessage("user", "Continue this exact task.")
	live.InternalID = "live-input"
	liveMeta := canonicalizeDisplayMeta(live, sessiondb.DisplayMeta{}, "", prior, stamp)
	delta := contextDelta(live, liveMeta, prior+1, stamp, "root")
	publication := sessiondb.ContextPublication{SessionID: s.sessionID, AgentID: s.sessionID, RuntimeAgentID: "root",
		Mutation: sessiondb.ContextMutation{Append: []sessiondb.ContextMessageDelta{delta}},
	}
	if interrupted {
		publication.Recovery = &sessiondb.RecoveryCheckpoint{
			Status:  recovery.Status{ID: "same-incident", AgentID: "root", Generation: 1, State: recovery.Interrupted, StartedAt: stamp, UpdatedAt: stamp},
			Archive: []provider.ChatMessage{live}, ArchivePrefix: accepted.ArchiveHead, InputAdmitted: true,
			PendingInput: provider.UserInput{Text: live.ContentString(), InternalID: live.InternalID},
		}
	}
	if _, err := s.publishRootContext(publication); err != nil {
		b.Fatal(err)
	}
	path := s.dbPath
	s.Close()
	b.ReportAllocs()
	for b.Loop() {
		owner, err := ResumeSessionWithDir(path, cfg, home, sessions)
		if err != nil {
			b.Fatal(err)
		}
		ok := len(owner.activeContext) == 1 && owner.activeContext[0].InternalID == live.InternalID &&
			(len(owner.pendingRecoveries) != 0) == interrupted && owner.archive.tailOnly && len(owner.msgs) == 1
		owner.Close()
		if !ok {
			b.Fatal("cold resume changed the active context or lost the interrupt")
		}
	}
}
