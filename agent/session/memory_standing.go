package session

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"crude/agent/memory"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
)

const (
	// pinnedBudgetTokens is the room of the pinned memories. It is not part of
	// the recall budget, which belongs to the subject of the task.
	pinnedBudgetTokens = 1500
	standingLockName   = "standing"
	standingLockTTL    = 5 * time.Minute
	standingTimeout    = 90 * time.Second
)

// standingMemoryNotices gives a run how the user wants every task done, before
// its first request, and again after a compaction took it out of the context.
// A long run can compact several times without a new human message.
func (s *Session) standingMemoryNotices(ctx context.Context) func([]provider.ChatMessage) []provider.ChatMessage {
	seen := 0
	var headID, tailID string
	return func(active []provider.ChatMessage) []provider.ChatMessage {
		same := seen > 0 && len(active) >= seen && active[0].InternalID == headID && active[seen-1].InternalID == tailID
		if seen = len(active); seen > 0 {
			headID, tailID = active[0].InternalID, active[seen-1].InternalID
		}
		if same || seen == 0 || s.isErrandSession() {
			return nil
		}
		block, err := s.standingMemory(ctx, active)
		if err != nil {
			s.logger.Warn("MEMORY", "standing_failed", "error", err.Error())
		}
		if block == "" {
			return nil
		}
		m := provider.NewTextMessage("user", block)
		m.InternalID = newMessageID()
		m.Origin, m.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
		return []provider.ChatMessage{m}
	}
}

// standingMemory returns the standing memories that active does not have.
func (s *Session) standingMemory(ctx context.Context, active []provider.ChatMessage) (string, error) {
	store := s.MemoryStore()
	if store == nil || !s.memorySettings().AutoRecallEnabled() {
		return "", nil
	}
	ctx, done, ok := s.memoryJobs.operation(ctx)
	if !ok {
		return "", nil
	}
	defer done()
	records, err := s.givenMemories(ctx, store)
	if err != nil || len(records) == 0 {
		return "", err
	}
	// A repeated statement makes a new revision of the same words. Do not send
	// it again.
	shown := make(map[string]bool)
	for ref := range shownMemories(active) {
		shown[ref.ID] = true
	}
	records = slices.DeleteFunc(records, func(r memory.ScoredRecord) bool { return shown[r.ID] })
	if len(records) == 0 {
		return "", nil
	}
	if err := exposeRecall(ctx, store, records, s.sessionID, "automatic"); err != nil {
		if errors.Is(err, memory.ErrRevisionConflict) {
			return "", nil
		}
		return "", err
	}
	var rules []rootprompt.StandingRule
	var pinned []memory.ScoredRecord
	for _, r := range records {
		if r.Rule == "" {
			pinned = append(pinned, r)
			continue
		}
		rules = append(rules, rootprompt.StandingRule{ID: r.ID, Revision: r.Revision, Text: r.Rule})
	}
	return strings.TrimSpace(rootprompt.StandingMemory(rules) + "\n\n" + recallBlock(fitRecall(pinned, len(pinned), pinnedBudgetTokens))), nil
}

// chooseStandingMemories asks the curator which memories every session needs,
// when the user stated a preference since it was last asked.
func (s *Session) chooseStandingMemories(ctx context.Context, store *memory.Store) {
	ctx, cancel := context.WithTimeout(ctx, standingTimeout)
	defer cancel()
	locked, err := store.TryLock(ctx, standingLockName, standingLockTTL)
	if err != nil || !locked {
		return
	}
	defer func() {
		if err := store.Unlock(context.WithoutCancel(ctx), standingLockName); err != nil {
			s.logger.Warn("MEMORY", "unlock_failed", "error", err.Error())
		}
	}()
	review, changed, err := store.ReviewStanding(ctx)
	if err == nil && !changed {
		return
	}
	var answer string
	if err == nil {
		var complete func(context.Context, string, string) (string, error)
		if complete, err = s.memoryCompleter(); err == nil {
			answer, err = complete(ctx, rootprompt.MemoryStandingSystem(), rootprompt.MemoryStandingUser(review.Records))
		}
	}
	var chosen []string
	if err == nil {
		chosen, err = store.ChooseStanding(ctx, review, answer, s.sessionID)
	}
	if err != nil {
		s.logger.Warn("MEMORY", "standing_choice_failed", "error", err.Error())
		return
	}
	s.logger.Info("MEMORY", "standing_chosen", "reviewed", len(review.Records), "chosen", len(chosen))
}
