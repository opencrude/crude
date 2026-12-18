package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"crude/agent/memory"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/types/setting"
)

// Explicit decisions run inline. Chat generation and automatic model discovery
// overlap the agent's work, so a slow answer need not delay a serving request.
const (
	rankingDeadline     = 2 * time.Second
	chatRankingDeadline = 20 * time.Second
)

type actionMemoryState struct {
	Task       string            `json:"task"`
	PriorTask  string            `json:"prior_task,omitempty"`
	Actions    []string          `json:"actions"`
	Candidates map[string]string `json:"memories"`
}

func (s *Session) bindMemoryRanker(a *turnloop.Agent, owner string) {
	var preceding int
	initialized := false
	a.RankActionMemories = func(ctx context.Context, round int, active, batch []provider.ChatMessage) (*turnloop.MemoryRanking, error) {
		if round == 1 {
			initialized = false
		}
		if !initialized && s.memorySettings().Ranker.Enabled == "on" {
			// Count completed rounds once in this agent's own durable archive. Short
			// turns and resumed children keep the same cadence as a long root turn.
			preceding = 0
			inRound := false
			for _, m := range a.ContextArchive {
				if m.Role != "tool" {
					inRound = false
					continue
				}
				if !inRound {
					preceding++
					inRound = true
				}
			}
			initialized = true
		}
		return s.rankActionMemories(ctx, owner, a.WorkDir, preceding+round, active, batch)
	}
}

func (s *Session) rankActionMemories(parent context.Context, owner, root string, round int, active, batch []provider.ChatMessage) (*turnloop.MemoryRanking, error) {
	if !s.memoryJobs.enabled() {
		return nil, nil
	}
	s.mu.Lock()
	cfg := s.cfg
	settings, store, revision := s.memorySettingsLocked(), s.memoryStore, s.settingsRevision
	s.mu.Unlock()
	r := settings.Ranker.WithDefaults()
	if !settings.AutoRecallEnabled() || r.Enabled != "on" {
		return nil, nil
	}
	if cfg != nil {
		errand := cfg.CategoryConfig(CategoryErrand)
		r = r.Resolve(errand.AccountID, errand.Model)
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if round < 1 || round%r.EveryActions != 0 || len(batch) < 2 {
		return nil, nil
	}
	if store == nil {
		return nil, nil
	}
	// Snapshot the task and revision references on the run goroutine. Never
	// let background work retain a slice of the mutable conversation.
	state, paths := actionRankingState(active, batch, root, s.typedText)
	if len(state.Actions) == 0 {
		return nil, nil
	}
	// Every ranking has its own limit and budget. Knowledge that a long turn
	// needs late must not lose to what earlier rounds of the turn received;
	// revisions already in context are never sent again.
	seen := shownMemories(active)
	return turnloop.StartMemoryRanking(parent, r.ModelType != setting.ModelTypeDecision, func(job context.Context) (func() (string, error), error) {
		scoped, finish, ok := s.memoryJobs.operation(job)
		if !ok {
			return nil, nil
		}
		defer finish()
		ctx, cancel := context.WithTimeout(scoped, chatRankingDeadline)
		defer cancel()
		budget := settings.RecallBudgetOrDefault(defaultRecallBudgetTokens)
		limit := min(r.TopK, settings.RecallLimitOrDefault(defaultRecallLimit))
		request := memory.RecallQuery{Text: strings.Join(state.Actions, " ") + " " + state.Task, PriorTask: state.PriorTask,
			Ranking: true, ActivePaths: paths, Exclude: seen, Limit: 50}
		// Compaction replaces the active context. Do not have a background
		// scorer start over with generic guidance from the same root archive.
		// A new human request may still explicitly bring that subject back.
		if owner == s.sessionID && s.db != nil {
			request.WasShown = func(ref memory.RevisionRef) (bool, error) {
				return sessiondb.ArchiveSawMemory(s.db, owner, ref.ID, ref.Revision)
			}
		}
		records, err := store.Recall(ctx, request)
		if err != nil {
			return nil, err
		}
		var pool []memory.ScoredRecord
		var questions []string
		for _, rec := range records {
			if memory.EstimateTokens(recallBlock([]memory.ScoredRecord{rec})) > budget {
				continue
			}
			key := fmt.Sprintf("m%d", len(pool))
			var item strings.Builder
			item.WriteString(rankExcerpt(rec.Title, 64))
			item.WriteString(": ")
			item.WriteString(rankExcerpt(rec.Content, 216))
			if rec.AppliesWhen != "" {
				item.WriteString("; when: ")
				item.WriteString(rankExcerpt(rec.AppliesWhen, 80))
			}
			// Evidence-backed feedback about this revision can change the next decision.
			// Exposure, popularity and a successful turn are deliberately not rewards.
			feedback, err := store.FeedbackForMemory(ctx, rec.ID, 4)
			if err != nil {
				return nil, err
			}
			for _, f := range feedback {
				if f.Revision == rec.Revision && len(f.Evidence) > 0 {
					item.WriteString("; prior feedback: ")
					item.WriteString(f.Kind)
					item.WriteString(" (")
					item.WriteString(rankExcerpt(f.Evidence[0].Summary, 72))
					item.WriteString(")")
					break
				}
			}
			state.Candidates[key] = item.String()
			pool = append(pool, rec)
			questions = append(questions, prompt.MemoryRelevanceQuestion(key))
			if len(pool) == setting.MaxRankedMemories {
				break
			}
		}
		if len(pool) == 0 {
			return nil, nil
		}
		wire, err := json.Marshal(state)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		var conn *provider.Provider
		if now := s.memorySettingsLocked(); s.settingsRevision == revision && cfg != nil && s.cfg == cfg && now.AutoRecallEnabled() && now.Ranker == settings.Ranker && s.memoryStore == store {
			conn, err = cfg.providerForCategory(CategoryConfig{AccountID: r.AccountID, Model: r.Model})
		}
		s.mu.Unlock()
		if err != nil || conn == nil {
			return nil, err
		}
		kind, err := conn.ResolveModelType(ctx, r.ModelType)
		var scores []float64
		if err == nil && kind == setting.ModelTypeDecision {
			decideCtx, done := context.WithTimeout(ctx, rankingDeadline)
			scores, err = conn.DecideRelevance(decideCtx, string(wire), questions)
			done()
		} else if err == nil {
			scores, err = conn.ScoreChatRelevance(ctx, prompt.MemoryChatRankingSystem(), string(wire), len(pool))
		}
		if scoped.Err() != nil || errors.Is(err, context.Canceled) {
			return nil, nil
		}
		if err != nil {
			s.logger.Warn("MEMORY", "ranking_failed", "agent_id", owner, "round", round, "error", provider.ErrorSummary(err))
		}
		if !s.reportRankingResult(revision, err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		for i := range pool {
			pool[i].Score = scores[i]
		}
		sort.SliceStable(pool, func(i, j int) bool { return pool[i].Score > pool[j].Score })
		eligible := 0
		for eligible < len(pool) && pool[eligible].Score > .5 {
			eligible++
		}
		// One line per ranking: which knowledge the model saw and chose. Without
		// it a memory that never reaches the agent cannot be told apart from one
		// the model judged irrelevant.
		ranked := make([]string, 0, len(pool))
		for _, rec := range pool {
			ranked = append(ranked, fmt.Sprintf("%s=%.2f", rec.ID, rec.Score))
		}
		selected := fitRecall(pool[:eligible], limit, budget)
		s.logger.Info("MEMORY", "ranked", "agent_id", owner, "round", round, "candidates", strings.Join(ranked, ","), "selected", len(selected))
		if len(selected) == 0 {
			return nil, nil
		}
		return func() (string, error) {
			s.mu.Lock()
			now, liveStore, currentRevision := s.memorySettingsLocked(), s.memoryStore, s.settingsRevision
			s.mu.Unlock()
			if currentRevision != revision || parent.Err() != nil || !now.AutoRecallEnabled() || now.Ranker != settings.Ranker || now.RecallBudgetTokens != settings.RecallBudgetTokens || now.RecallLimit != settings.RecallLimit || liveStore != store {
				return "", nil
			}
			ctx, done, ok := s.memoryJobs.operation(parent)
			if !ok {
				return "", nil
			}
			defer done()
			return projectRecall(ctx, store, selected, owner, "ranked")
		}, nil
	}), nil
}

// A single timeout or unusable completion is not a broken configuration.
// Keep the evidence in the log and warn once per sustained outage. A complete
// score set (including abstention) or a settings change starts a fresh series.
func (s *Session) reportRankingResult(revision uint64, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision != s.settingsRevision {
		return false
	}
	j := &s.memoryJobs
	if j.rankingRevision != revision || err == nil {
		j.rankingRevision, j.rankingFailures = revision, 0
	}
	if err == nil {
		return true
	}
	j.rankingFailures++
	if provider.Classify(err) == provider.FailureTransient {
		return j.rankingFailures == 2
	}
	return true
}

func rankExcerpt(text string, limit int) string {
	return memory.TruncateMiddle(memory.Redact(strings.TrimSpace(text)), limit)
}

// precedingTask keeps the original request and the most recent clarification.
// Do not search assistant text, tool output or steering delivery instructions.
func precedingTask(active []provider.ChatMessage, typed func(provider.ChatMessage) string) string {
	var latest string
	for _, m := range slices.Backward(active) {
		switch m.EffectiveOrigin() {
		case provider.OriginHuman, provider.OriginAssignment:
			return strings.TrimSpace(rankExcerpt(typed(m), 512) + "\n" + latest)
		case provider.OriginHumanSteering:
			if latest == "" {
				latest = rankExcerpt(typed(m), 256)
			}
		}
	}
	return latest
}

// actionRankingState describes the latest input and the actions that followed.
// typed returns the words of an input; a steering message's provider text
// begins with delivery instructions that would fill the whole task excerpt.
func actionRankingState(active, batch []provider.ChatMessage, root string, typed func(provider.ChatMessage) string) (actionMemoryState, []string) {
	state := actionMemoryState{Candidates: map[string]string{}}
	for i, m := range slices.Backward(active) {
		if m.IsGenuineUserInput() || m.Origin == provider.OriginAssignment {
			state.Task = rankExcerpt(typed(m), 384)
			if m.EffectiveOrigin() == provider.OriginHumanSteering {
				state.PriorTask = precedingTask(active[:i], typed)
			}
			break
		}
	}
	var paths []string
	add := func(call provider.ToolCall, result provider.ChatMessage) {
		if len(state.Actions) >= 4 {
			return
		}
		name := call.Function.Name
		summary := name
		if len(call.Function.Arguments) <= 64<<10 {
			summary += " " + rankExcerpt(tools.SummarizeArgs(name, call.Function.Arguments), 120)
			for _, path := range pathsFromToolArgs(call.Function.Arguments) {
				if filepath.IsAbs(path) {
					rel, e := filepath.Rel(root, path)
					if e != nil || !filepath.IsLocal(rel) {
						continue
					}
					path = rel
				}
				paths = append(paths, filepath.ToSlash(path))
			}
		}
		if result.ToolOutcome != nil && result.ToolOutcome.State != "" {
			summary += " (" + string(result.ToolOutcome.State) + ")"
		} else if result.ToolError {
			summary += " (failed)"
		}
		if result.Content.IsText() && memoryObservableTool(name) {
			text := string(result.Content)
			if (name == "execute_command" || name == "exec_command") && len(text) <= 64<<10 {
				if output, ok := tools.ParseCommandResult(name, text); ok {
					text = output.Output
				}
			}
			summary += ": " + rankExcerpt(memory.TruncateBytes(text, 4096), 160)
		}
		if !slices.Contains(state.Actions, summary) {
			state.Actions = append(state.Actions, summary)
		}
	}
	// The default cadence spans three rounds. Keep the last discovery in
	// view even if the current round is just reading the file it pointed at.
	// Do not include an earlier task or cross a steering boundary.
	addRound := func(batch []provider.ChatMessage) {
		results := make(map[string]provider.ChatMessage, len(batch)-1)
		for _, m := range batch[1:] {
			results[m.ToolCallID] = m
		}
		for _, call := range batch[0].ToolCalls {
			result, ok := results[call.ID]
			if !ok {
				continue
			}
			if call.Function.Name == "multi_tool_use.parallel" && len(call.Function.Arguments) <= 64<<10 {
				if len(result.DisplayContent) > 128<<10 {
					result.DisplayContent = ""
				}
				for _, leaf := range turnloop.ToolCallLeaves(call, result, true) {
					add(provider.ToolCall{Function: provider.FunctionCall{Name: leaf.Name, Arguments: leaf.Arguments}}, leaf.Result)
				}
			} else {
				add(call, result)
			}
			if len(state.Actions) >= 4 {
				break
			}
		}
	}
	addRound(batch)
	if len(active) >= len(batch) && active[len(active)-len(batch)].InternalID == batch[0].InternalID {
		prior := active[:len(active)-len(batch)]
		for remaining := 2; remaining > 0 && len(state.Actions) < 4 && len(prior) > 0; remaining-- {
			end := len(prior)
			start := end
			for start > 0 && prior[start-1].Role == "tool" {
				start--
			}
			if start == 0 || start == end || prior[start-1].Role != "assistant" {
				break
			}
			addRound(prior[start-1 : end])
			prior = prior[:start-1]
		}
	}
	return state, paths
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

// shownMemories lists every memory revision Crude already placed in messages.
func shownMemories(messages []provider.ChatMessage) map[memory.RevisionRef]bool {
	shown := map[memory.RevisionRef]bool{}
	for _, m := range messages {
		if m.EffectiveOrigin() != provider.OriginRuntimeContext || m.EffectiveVisibility() != provider.VisibilityContextOnly || !m.Content.IsText() {
			continue
		}
		_, items := prompt.ReadWorkspaceMemory(string(m.Content))
		for _, item := range items {
			shown[memory.RevisionRef{ID: item.ID, Revision: item.Revision}] = true
		}
	}
	return shown
}
