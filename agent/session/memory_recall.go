package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"crude/agent/memory"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/setting"
)

// memoryRecallDeadline is for one choice of memories. Reasoning did not choose
// better, and took longer.
const (
	// A large store takes two steps: its parts at once, then the likely ones.
	memoryRecallDeadline = 60 * time.Second
	memoryRecallEffort   = "none"
)

// bindMemoryRecall gives the agent the saved memories that its task needs: for
// each new message of the user or assignment of a parent, again when a
// compaction replaced the context that had them, and every few rounds of tool
// calls while it works (memory_actions.go). Only one choice runs at a time:
// the run asks again only when the previous one settled.
func (s *Session) bindMemoryRecall(a *turnloop.Agent, owner string) {
	answered := ""
	var work workRecall
	a.RecallMemories = func(ctx context.Context, active []provider.ChatMessage) *turnloop.MemoryRecall {
		key := recallKey(active, s.typedText)
		if key == "" {
			return nil
		}
		doing := ""
		if key == answered {
			settings := s.memorySettings()
			if !settings.RecallDuringWorkEnabled() {
				return nil
			}
			if doing = work.due(active, settings.RecallEveryRoundsOrDefault(setting.DefaultMemoryRecallEveryRounds)); doing == "" {
				return nil
			}
		} else {
			answered = key
			work.mark(active)
		}
		task, prior, _ := recallTask(active, s.typedText)
		return s.recallForTask(ctx, owner, task, prior, doing, active)
	}
}

// recallKey names a task in a context. A compaction gives the context a new first
// message.
func recallKey(active []provider.ChatMessage, typed func(provider.ChatMessage) string) string {
	if _, _, id := recallTask(active, typed); id != "" {
		return id + "\x00" + active[0].InternalID
	}
	return ""
}

// recallTask is the latest message with a task, as its author typed it, and the
// request that a short follow-up belongs to.
func recallTask(active []provider.ChatMessage, typed func(provider.ChatMessage) string) (task, prior, id string) {
	for i, m := range slices.Backward(active) {
		if m.IsGenuineUserInput() || m.Origin == provider.OriginAssignment {
			return recallExcerpt(typed(m), 6000), precedingTask(active[:i], typed), m.InternalID
		}
	}
	return "", "", ""
}

// recallForTask chooses the memories for a task. doing, when set, describes
// what the agent did since the last choice.
func (s *Session) recallForTask(parent context.Context, owner, task, prior, doing string, active []provider.ChatMessage) *turnloop.MemoryRecall {
	s.mu.Lock()
	settings, store, revision := s.memorySettingsLocked(), s.memoryStore, s.settingsRevision
	s.mu.Unlock()
	if store == nil || !settings.AutoRecallEnabled() || !s.memoryJobs.enabled() || strings.TrimSpace(task) == "" {
		return nil
	}
	// The run goroutine owns active. Take what the choice needs from it now.
	shown, sessions := shownMemories(active), shownSessions(active)
	return turnloop.StartMemoryRecall(parent, func(job context.Context) (func() (string, error), error) {
		scoped, finish, ok := s.memoryJobs.operation(job)
		if !ok {
			return nil, nil
		}
		defer finish()
		ctx, cancel := context.WithTimeout(scoped, memoryRecallDeadline)
		defer cancel()
		given, err := s.givenMemories(ctx, store)
		if err != nil {
			return nil, err
		}
		has := func(r memory.Record) bool {
			return shown[memory.RevisionRef{ID: r.ID, Revision: r.Revision}] || slices.ContainsFunc(given, func(g memory.ScoredRecord) bool { return g.ID == r.ID })
		}
		start := time.Now()
		records, earlier, err := s.selectMemories(ctx, settings, store, has, prior, task, doing)
		if errors.Is(err, errNoRecallModel) {
			return nil, nil // without a Memory Agent there is no recall
		}
		if scoped.Err() != nil {
			return nil, nil
		}
		if err != nil {
			s.logger.Warn("MEMORY", "recall_failed", "agent_id", owner, "ms", time.Since(start).Milliseconds(), "error", provider.ErrorSummary(err))
		}
		if !s.reportRecallResult(revision, err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var chosen []memory.ScoredRecord
		for _, r := range records {
			if !has(r) {
				chosen = append(chosen, memory.ScoredRecord{Record: r})
			}
		}
		budget := settings.RecallBudgetOrDefault(defaultRecallBudgetTokens)
		chosen = fitRecall(chosen, settings.RecallLimitOrDefault(defaultRecallLimit), budget)
		// A session whose memories came along adds little.
		earlier = slices.DeleteFunc(earlier, func(e memory.SessionSummary) bool {
			return sessions[e.SessionID] || slices.ContainsFunc(chosen, func(r memory.ScoredRecord) bool { return r.SourceSessionID == e.SessionID })
		})
		var ids []string
		for _, r := range chosen {
			ids = append(ids, r.ID)
		}
		trigger := "task"
		if doing != "" {
			trigger = "actions"
		}
		s.logger.Info("MEMORY", "recalled", "agent_id", owner, "trigger", trigger, "ms", time.Since(start).Milliseconds(), "memories", strings.Join(ids, ","), "sessions", len(earlier))
		if len(chosen)+len(earlier) == 0 {
			return nil, nil
		}
		return func() (string, error) {
			s.mu.Lock()
			now, liveStore, current := s.memorySettingsLocked(), s.memoryStore, s.settingsRevision
			s.mu.Unlock()
			if current != revision || parent.Err() != nil || !now.AutoRecallEnabled() || liveStore != store {
				return "", nil
			}
			ctx, done, ok := s.memoryJobs.operation(parent)
			if !ok {
				return "", nil
			}
			defer done()
			block := ""
			if len(chosen) > 0 {
				var err error
				if block, err = projectRecall(ctx, store, chosen, owner, "automatic"); err != nil {
					return "", err
				}
			}
			return strings.TrimSpace(block + "\n\n" + previousSessions(earlier, budget)), nil
		}, nil
	})
}

// selectMemories is the choice of one recall: the memories and earlier
// sessions that the recall model says the work needs.
func (s *Session) selectMemories(ctx context.Context, settings setting.Memory, store *memory.Store, has func(memory.Record) bool, prior, task, doing string) ([]memory.Record, []memory.SessionSummary, error) {
	list, err := store.Catalog(ctx, s.sessionID)
	if err != nil || list.Empty() {
		return nil, nil, err
	}
	answer, err := s.chooseMemories(ctx, settings, list, has, prior, task, doing)
	if err != nil {
		return nil, nil, err
	}
	return list.Chosen(answer)
}

// previousSessions renders summaries of earlier sessions within budget.
func previousSessions(summaries []memory.SessionSummary, budget int) string {
	var projection []prompt.PreviousSession
	for _, summary := range summaries {
		next := append(projection, prompt.PreviousSession{ID: summary.SessionID, Title: summary.Title, Age: formatAge(summary.UpdatedAt),
			Summary: summary.Summary, Outcome: summary.Outcome, KeyFiles: summary.KeyFiles})
		if memory.EstimateTokens(prompt.PreviousSessions(next)) <= budget {
			projection = next
		}
	}
	return prompt.PreviousSessions(projection)
}

// One slow answer is not a broken configuration. Keep the evidence in the log and
// warn once for each lasting outage. A complete answer or a changed setting
// starts a new count.
func (s *Session) reportRecallResult(revision uint64, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision != s.settingsRevision {
		return false
	}
	j := &s.memoryJobs
	if j.recallRevision != revision || err == nil {
		j.recallRevision, j.recallFailures = revision, 0
	}
	if err == nil {
		return true
	}
	j.recallFailures++
	if provider.Classify(err) == provider.FailureTransient || errors.Is(err, context.DeadlineExceeded) {
		return j.recallFailures == 2
	}
	return true
}

func recallExcerpt(text string, limit int) string {
	return memory.TruncateMiddle(memory.Redact(strings.TrimSpace(text)), limit)
}

// precedingTask keeps the original request and the most recent clarification.
// Do not use assistant text, tool output or steering delivery instructions.
func precedingTask(active []provider.ChatMessage, typed func(provider.ChatMessage) string) string {
	var latest string
	for _, m := range slices.Backward(active) {
		switch m.EffectiveOrigin() {
		case provider.OriginHuman, provider.OriginAssignment:
			return strings.TrimSpace(recallExcerpt(typed(m), 1024) + "\n" + latest)
		case provider.OriginHumanSteering:
			if latest == "" {
				latest = recallExcerpt(typed(m), 512)
			}
		}
	}
	return latest
}

// typedText is the text the human or assigner wrote for a context message.
// Context copies drop display text; the transcript keeps it.
func (s *Session) typedText(message provider.ChatMessage) string {
	if message.DisplayContent == "" && message.InternalID != "" && s.db != nil {
		if meta, found, err := sessiondb.LookupTranscriptDisplayMeta(s.db, message.InternalID); err == nil && found {
			message.DisplayContent = meta.DisplayContent
		}
	}
	return humanText(message)
}

func recallContext(messages []provider.ChatMessage, visit func(string)) {
	for _, m := range messages {
		if m.EffectiveOrigin() == provider.OriginRuntimeContext && m.EffectiveVisibility() == provider.VisibilityContextOnly && m.Content.IsText() {
			visit(string(m.Content))
		}
	}
}

// shownMemories lists every memory revision Crude already placed in messages.
func shownMemories(messages []provider.ChatMessage) map[memory.RevisionRef]bool {
	shown := map[memory.RevisionRef]bool{}
	recallContext(messages, func(text string) {
		for _, item := range prompt.ReadWorkspaceMemories(text) {
			shown[memory.RevisionRef{ID: item.ID, Revision: item.Revision}] = true
		}
	})
	return shown
}

func shownSessions(messages []provider.ChatMessage) map[string]bool {
	shown := map[string]bool{}
	recallContext(messages, func(text string) {
		for _, id := range prompt.ReadPreviousSessions(text) {
			shown[id] = true
		}
	})
	return shown
}

// givenMemories are those that every context of a main agent has: how the user
// wants any task done, and what was pinned.
func (s *Session) givenMemories(ctx context.Context, store *memory.Store) ([]memory.ScoredRecord, error) {
	standing, err := store.Standing(ctx)
	if err != nil {
		return nil, err
	}
	pinned, err := store.AlwaysGiven(ctx)
	if err != nil {
		return nil, fmt.Errorf("read pinned memories: %w", err)
	}
	for _, r := range pinned {
		if !slices.ContainsFunc(standing, func(g memory.ScoredRecord) bool { return g.ID == r.ID }) {
			standing = append(standing, r)
		}
	}
	return standing, nil
}
