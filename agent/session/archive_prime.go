package session

import (
	"context"
	"slices"

	"crude/agent/sessiondb"
)

// archivePrime is the background read that teaches the recovery list cache
// what a resumed session's stored archive holds.
type archivePrime struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// primeRecoveryArchive starts learning the stored recovery archive after a
// resume, so the first prompt extends it instead of comparing the whole
// history with it. Close stops and joins it before the database closes.
func (s *Session) primeRecoveryArchive(agentID string) {
	if s.archivePrime.cancel != nil || s.dbPath == "" || s.archive.tailOnly {
		return
	}
	s.msgsMu.Lock()
	messages := slices.Clone(s.msgs)
	s.msgsMu.Unlock()
	if len(messages) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.archivePrime = archivePrime{cancel: cancel, done: done}
	db, path, logger := s.db, s.dbPath, s.logger
	go func() {
		defer close(done)
		if err := sessiondb.PrimeRecoveryArchive(ctx, db, path, agentID, messages); err != nil && ctx.Err() == nil && logger != nil {
			logger.Debug("RECOVERY", "archive_prime_failed", "error", err.Error())
		}
	}()
}

// stopArchivePrime cancels a running prime and waits for it to end.
func (s *Session) stopArchivePrime() {
	if s.archivePrime.cancel == nil {
		return
	}
	s.archivePrime.cancel()
	<-s.archivePrime.done
}
