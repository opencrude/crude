package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"crude/agent/memory"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/types/setting"
	"crude/types/toolresult"
)

// Recall defaults; overridable via memory settings (types.MemorySettings).
const (
	defaultRecallBudgetTokens = 1500
	defaultRecallLimit        = 10
)

// applyMemoryForTurn reads the saved setting once at the admission boundary.
// Changing it in Settings does not interrupt the currently admitted turn.
func (s *Session) applyMemoryForTurn() {
	s.mu.Lock()
	enabled := s.memoryEnabledLocked()
	changed := s.memoryJobs.apply(enabled)
	s.mu.Unlock()
	if changed && enabled {
		s.StartMemoryMaintenance()
	}
}

// memoryModeNotices only appends a notice when the retained context would
// otherwise describe the wrong mode. An unchanged default never grows the
// request. After a rebase, the replacement context is the authority again.
func (s *Session) memoryModeNotices() func([]provider.ChatMessage) []provider.ChatMessage {
	seen, lastEnabled := 0, true
	var headID, tailID string
	return func(active []provider.ChatMessage) []provider.ChatMessage {
		if seen > 0 && (len(active) < seen || active[0].InternalID != headID || active[seen-1].InternalID != tailID) {
			seen, lastEnabled = 0, true
		}
		for _, message := range active[seen:] {
			if message.Origin != provider.OriginRuntimeContext || message.Visibility != provider.VisibilityContextOnly {
				continue
			}
			switch message.ContentString() {
			case rootprompt.MemoryModeNotice(false):
				lastEnabled = false
			case rootprompt.MemoryModeNotice(true):
				lastEnabled = true
			}
		}
		seen = len(active)
		if seen > 0 {
			headID, tailID = active[0].InternalID, active[seen-1].InternalID
		}
		enabled := s.memoryJobs.enabled()
		if lastEnabled == enabled {
			return nil
		}
		m := provider.NewTextMessage("user", rootprompt.MemoryModeNotice(enabled))
		m.InternalID = newMessageID()
		m.Origin, m.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
		return []provider.ChatMessage{m}
	}
}

// SetMemoryStore wires the workspace-owned durable memory store into this
// session. A nil store disables all memory features gracefully.
func (s *Session) SetMemoryStore(store *memory.Store) {
	s.mu.Lock()
	previous := s.memoryStore
	s.memoryStore = store
	s.mu.Unlock()
	if store == nil || store == previous {
		return
	}
	ctx, ok := s.memoryJobs.begin()
	if !ok {
		return
	}
	go func() {
		defer s.memoryJobs.done()
		s.refreshMemorySummary(ctx, store)
	}()
}

// SummaryTitle is a cached projection of the existing durable memory summary.
// Reading it never performs I/O or starts a provider request.
func (s *Session) SummaryTitle() string {
	if summary := s.memorySummary.Load(); summary != nil {
		return summary.Title
	}
	return ""
}

func (s *Session) refreshMemorySummary(ctx context.Context, store *memory.Store) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	summary, found, err := store.SessionSummary(ctx, s.sessionID)
	if err != nil || !found || s.MemoryStore() != store {
		return
	}
	for {
		previous := s.memorySummary.Load()
		if previous != nil && previous.UpdatedAt >= summary.UpdatedAt {
			return
		}
		if s.memorySummary.CompareAndSwap(previous, &summary) {
			return
		}
	}
}

// MemoryStore returns the wired store (nil when memory is unavailable).
func (s *Session) MemoryStore() *memory.Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.memoryStore
}

// memorySettings returns the effective memory configuration.
func (s *Session) memorySettings() setting.Memory {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.memorySettingsLocked()
}

func (s *Session) memorySettingsLocked() setting.Memory {
	if s.cfg == nil {
		return setting.Memory{}
	}
	settings := s.cfg.Memory
	if settings.MemoryCategory.Enabled != nil && !*settings.MemoryCategory.Enabled {
		settings.AutoRecall, settings.AutoExtract, settings.Consolidation = "off", "off", "off"
	}
	return settings
}

// recordToolTouch accumulates files touched by tools during this session.
// Touched paths boost recall of memories scoped to the same files.
func (s *Session) recordToolTouch(tool string, params map[string]any) {
	var keys []string
	var paths []string
	switch tool {
	case "apply_patch":
		paths = writeToolTargets(tool, params)
	case "read_file", "write_file", "edit_file", "delete_file", "list_directory":
		keys = []string{"path"}
	case "move_file", "copy_file":
		keys = []string{"source", "destination"}
	default:
		return
	}
	s.touchedMu.Lock()
	defer s.touchedMu.Unlock()
	if s.touchedFiles == nil {
		s.touchedFiles = make(map[string]struct{})
	}
	for _, key := range keys {
		paths = append(paths, getStrParam(params, key))
	}
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if path == "" || len(s.touchedFiles) >= 128 {
			continue
		}
		s.touchedFiles[path] = struct{}{}
	}
}

// touchedFilesSnapshot returns the touched-file set as a sorted slice.
func (s *Session) touchedFilesSnapshot() []string {
	s.touchedMu.Lock()
	defer s.touchedMu.Unlock()
	if len(s.touchedFiles) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.touchedFiles))
	for path := range s.touchedFiles {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// recallMemoryContext builds the auto-injected system prompt block: scored
// recall over what the human just wrote plus IDE context, packed under the
// recall token budget. Revisions already in context are not sent again.
// Exposure is logged without reinforcing knowledge.
func (s *Session) recallMemoryContext(ctx context.Context, request memory.RecallQuery, history bool) (string, error) {
	store := s.MemoryStore()
	if store == nil {
		return "", nil
	}
	settings := s.memorySettings()
	if !settings.AutoRecallEnabled() {
		return "", nil
	}
	ctx, done, ok := s.memoryJobs.operation(ctx)
	if !ok {
		return "", nil
	}
	defer done()
	limit, budget := settings.RecallLimitOrDefault(defaultRecallLimit), settings.RecallBudgetOrDefault(defaultRecallBudgetTokens)
	request.Automatic = true
	request.Limit = 50
	records, err := store.Recall(ctx, request)
	if err != nil {
		return "", fmt.Errorf("recall workspace memory: %w", err)
	}
	records = fitRecall(records, limit, budget)
	var previous string
	if history {
		previous, err = previousSessionContext(ctx, store, s.sessionID, request.Text, records, budget-memory.EstimateTokens(recallBlock(records)))
		if err != nil {
			return "", err
		}
	}
	if len(records) == 0 {
		return previous, nil
	}
	block, err := projectRecall(ctx, store, records, s.sessionID, "automatic")
	if err == nil && previous != "" {
		block = strings.TrimSpace(block + "\n\n" + previous)
	}
	return block, err
}

// Measure the escaped projection, not evidence that is never sent. A large
// first candidate must not prevent a smaller, qualifying one from fitting.
func fitRecall(records []memory.ScoredRecord, limit, budget int) []memory.ScoredRecord {
	selected := records[:0]
	for _, record := range records {
		if len(selected) == limit {
			break
		}
		next := append(selected, record)
		if memory.EstimateTokens(recallBlock(next)) <= budget {
			selected = next
		}
	}
	return selected
}

func projectRecall(ctx context.Context, store *memory.Store, records []memory.ScoredRecord, sessionID, kind string) (string, error) {
	if err := exposeRecall(ctx, store, records, sessionID, kind); err != nil {
		if errors.Is(err, memory.ErrRevisionConflict) {
			return "", nil
		}
		return "", err
	}
	return recallBlock(records), nil
}

func exposeRecall(ctx context.Context, store *memory.Store, records []memory.ScoredRecord, sessionID, kind string) error {
	refs := make([]memory.RevisionRef, 0, len(records))
	for _, record := range records {
		refs = append(refs, memory.RevisionRef{ID: record.ID, Revision: record.Revision})
	}
	if err := store.Expose(ctx, refs, sessionID, kind); err != nil {
		return fmt.Errorf("record workspace memory exposure: %w", err)
	}
	return nil
}

func recallBlock(records []memory.ScoredRecord) string {
	return rootprompt.WorkspaceMemory(recalledRecords(records))
}

func recalledRecords(records []memory.ScoredRecord) []rootprompt.WorkspaceMemoryRecord {
	projection := make([]rootprompt.WorkspaceMemoryRecord, 0, len(records))
	for _, record := range records {
		projection = append(projection, rootprompt.WorkspaceMemoryRecord{ID: record.ID, Revision: record.Revision, Kind: record.Kind,
			Title: record.Title, Source: record.Source, EvidenceCount: len(record.Evidence), AppliesWhen: record.AppliesWhen,
			Content: record.Content, Pinned: record.Pinned})
	}
	return projection
}

// previousSessionContext builds the continuity block injected on the first
// turn of a session. A completed summary must not compete with current knowledge.
func previousSessionContext(ctx context.Context, store *memory.Store, sessionID, query string, records []memory.ScoredRecord, budget int) (string, error) {
	if budget <= 0 {
		return "", nil
	}
	summaries, err := store.RelatedSummaries(ctx, sessionID, query)
	if err != nil {
		return "", fmt.Errorf("load previous session summaries: %w", err)
	}
	if len(summaries) == 0 {
		return "", nil
	}
	projection := make([]rootprompt.PreviousSession, 0, len(summaries))
	for _, summary := range summaries {
		unfinished := summary.Outcome == "in-progress" || summary.Outcome == "blocked"
		covered := slices.ContainsFunc(records, func(r memory.ScoredRecord) bool { return r.SourceSessionID == summary.SessionID })
		if covered || len(records) > 0 && !unfinished {
			continue
		}
		title := summary.Title
		if title == "" {
			title = "Session " + summary.SessionID
		}
		next := append(projection, rootprompt.PreviousSession{ID: summary.SessionID, Title: title, Age: formatAge(summary.UpdatedAt),
			Summary: summary.Summary, Outcome: summary.Outcome, KeyFiles: append([]string(nil), summary.KeyFiles...)})
		if memory.EstimateTokens(rootprompt.PreviousSessions(next)) <= budget {
			projection = next
		}
		if len(projection) == 2 {
			break
		}
	}
	return rootprompt.PreviousSessions(projection), nil
}

func formatAge(unixNano int64) string {
	if unixNano <= 0 {
		return "unknown time"
	}
	age := time.Since(time.Unix(0, unixNano))
	switch {
	case age < time.Hour:
		return fmt.Sprintf("%dm ago", int(age.Minutes()))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(age.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(age.Hours()/24))
	}
}

const (
	historyUserSnippetBytes      = 400
	historyAssistantSnippetBytes = 1024
)

// executeMemoryTool handles the memory tool family. Returns handled=false
// for tools that are not memory tools.
func (s *Session) executeMemoryTool(
	ctx context.Context,
	name string,
	params map[string]any,
) (tools.ToolResult, bool, error) {
	switch name {
	case "remember", "recall_memory", "forget_memory", "update_memory", "search_history", "memory_feedback":
	default:
		return tools.ToolResult{}, false, nil
	}
	if !s.memoryJobs.enabled() {
		return tools.ToolResult{
			Content: "Memory is off for this session. Turn it on in Session Settings to use it on the next turn.",
			Outcome: toolresult.Outcome{State: toolresult.Denied, Code: "session_memory_off"},
		}, true, nil
	}
	ctx, done, ok := s.memoryJobs.operation(ctx)
	if !ok {
		return tools.ToolResult{}, true, fmt.Errorf("session memory is unavailable")
	}
	defer done()
	store := s.MemoryStore()
	if store == nil {
		return tools.ToolResult{}, true, fmt.Errorf("workspace memory is unavailable")
	}
	switch name {
	case "remember":
		evidence, err := memoryEvidenceParam(params, s.sessionID)
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		record, err := store.Remember(ctx, memory.Record{
			Kind:            getStrParam(params, "kind"),
			Title:           getStrParam(params, "title"),
			Content:         getStrParam(params, "content"),
			ScopePaths:      getStrSliceParam(params, "paths"),
			Importance:      getIntParam(params, "importance"),
			SourceSessionID: s.sessionID,
			Pinned:          memoryBoolParam(params, "pinned"),
			Source:          memory.SourceTool,
			Provenance:      s.memoryProvenance(),
			AppliesWhen:     getStrParam(params, "applies_when"),
			Evidence:        evidence,
		})
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		data, err := json.Marshal(map[string]any{
			"id": record.ID, "revision": record.Revision, "kind": record.Kind, "title": record.Title,
			"status": "remembered",
		})
		return tools.ToolResult{Content: string(data)}, true, err

	case "recall_memory":
		query := getStrParam(params, "query")
		records, err := store.Recall(ctx, memory.RecallQuery{
			Text:            query,
			ActivePaths:     s.touchedFilesSnapshot(),
			Limit:           getIntParam(params, "limit"),
			IncludeArchived: true,
		})
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		if len(records) == 0 {
			// Explicit empty answer: silent recall failures are a known
			// agent-memory failure mode.
			return tools.ToolResult{Content: fmt.Sprintf(
				"No workspace memories matched %q. Try other search terms.",
				query,
			)}, true, nil
		}
		refs := make([]memory.RevisionRef, 0, len(records))
		results := make([]map[string]any, 0, len(records))
		for _, record := range records {
			refs = append(refs, memory.RevisionRef{ID: record.ID, Revision: record.Revision})
			contested, err := store.Contradicted(ctx, record.ID, record.Revision)
			if err != nil {
				return tools.ToolResult{}, true, err
			}
			results = append(results, map[string]any{
				"contradicted": contested,
				"id":           record.ID, "revision": record.Revision, "kind": record.Kind, "title": record.Title,
				"content": record.Content, "importance": record.Importance,
				"pinned": record.Pinned, "status": record.Status,
				"source": record.Source, "evidence_count": len(record.Evidence),
				"evidence": compactMemoryEvidence(record.Evidence), "applies_when": record.AppliesWhen,
				"from_session": record.SourceSessionID,
				"last_updated": formatAge(record.UpdatedAt),
			})
		}
		if err := store.Expose(ctx, refs, s.sessionID, "recall"); err != nil {
			s.logger.Warn("MEMORY", "exposure_failed", "error", err.Error())
		}
		data, err := json.Marshal(map[string]any{"results": results, "total": len(results)})
		return tools.ToolResult{Content: string(data)}, true, err

	case "update_memory":
		id := getStrParam(params, "id")
		if id == "" {
			return tools.ToolResult{}, true, fmt.Errorf("update_memory: id is required")
		}
		content := getStrParam(params, "content")
		if content == "" {
			return tools.ToolResult{}, true, fmt.Errorf("update_memory: content is required")
		}
		expectedRevision, err := memoryExpectedRevision(params, "expected_revision")
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		evidence, err := memoryEvidenceParam(params, s.sessionID)
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		existing, err := store.Get(ctx, id)
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		pinned := existing.Pinned
		if _, specified := params["pinned"]; specified {
			pinned = memoryBoolParam(params, "pinned")
		}
		record, err := store.Update(ctx, id, memory.Record{
			Kind:        getStrParam(params, "kind"),
			Title:       getStrParam(params, "title"),
			Content:     content,
			ScopePaths:  getStrSliceParam(params, "paths"),
			Importance:  getIntParam(params, "importance"),
			Pinned:      pinned,
			Source:      memory.SourceTool,
			Provenance:  s.memoryProvenance(),
			Revision:    expectedRevision,
			AppliesWhen: getStrParam(params, "applies_when"),
			Evidence:    evidence,
		}, memory.ActorTool, s.sessionID)
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		data, err := json.Marshal(map[string]any{
			"id": record.ID, "revision": record.Revision, "previous_revision": expectedRevision, "status": "updated",
		})
		return tools.ToolResult{Content: string(data)}, true, err

	case "forget_memory":
		id := getStrParam(params, "id")
		if id == "" {
			return tools.ToolResult{}, true, fmt.Errorf("forget_memory: id is required")
		}
		expectedRevision, err := memoryExpectedRevision(params, "expected_revision")
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		if err := store.Supersede(ctx, id, expectedRevision, "", memory.ActorTool, s.sessionID); err != nil {
			return tools.ToolResult{}, true, err
		}
		return tools.ToolResult{Content: fmt.Sprintf(
			`{"status":"forgotten","id":%q,"revision":%d}`, id, expectedRevision+1,
		)}, true, nil

	case "memory_feedback":
		payload, err := json.Marshal(params["items"])
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		var items []memory.Feedback
		if err := json.Unmarshal(payload, &items); err != nil {
			return tools.ToolResult{}, true, fmt.Errorf("memory_feedback: invalid items: %w", err)
		}
		for index := range items {
			items[index].SessionID, items[index].Actor = s.sessionID, memory.ActorTool
			for evidence := range items[index].Evidence {
				if items[index].Evidence[evidence].SessionID == "" {
					items[index].Evidence[evidence].SessionID = s.sessionID
				}
			}
		}
		if err := store.Feedback(ctx, items); err != nil {
			return tools.ToolResult{}, true, err
		}
		return tools.ToolResult{Content: fmt.Sprintf(`{"status":"recorded","count":%d}`, len(items))}, true, nil

	case "search_history":
		query := getStrParam(params, "query")
		if strings.TrimSpace(query) == "" {
			return tools.ToolResult{}, true, fmt.Errorf("search_history: query is required")
		}
		hits, summaries, err := store.SearchHistory(ctx, query, getIntParam(params, "limit"))
		if err != nil {
			return tools.ToolResult{}, true, err
		}
		if len(hits) == 0 && len(summaries) == 0 {
			return tools.ToolResult{Content: fmt.Sprintf(
				"No past turns or session summaries matched %q. History search is working; this workspace has no recorded work on that topic.",
				query,
			)}, true, nil
		}
		turnResults := make([]map[string]any, 0, len(hits))
		for _, hit := range hits {
			turnResults = append(turnResults, map[string]any{
				"session_id": hit.SessionID,
				"turn":       hit.Turn,
				"when":       formatAge(hit.CreatedAt),
				"user":       memory.TruncateMiddle(hit.UserText, historyUserSnippetBytes),
				"assistant":  memory.TruncateMiddle(hit.AssistantText, historyAssistantSnippetBytes),
				"tools":      hit.ToolNames,
				"files":      hit.Files,
			})
		}
		sessionResults := make([]map[string]any, 0, len(summaries))
		for _, summary := range summaries {
			sessionResults = append(sessionResults, map[string]any{
				"session_id": summary.SessionID,
				"title":      summary.Title,
				"summary":    summary.Summary,
				"outcome":    summary.Outcome,
				"key_files":  summary.KeyFiles,
				"when":       formatAge(summary.UpdatedAt),
			})
		}
		data, err := json.Marshal(map[string]any{
			"turns": turnResults, "sessions": sessionResults,
		})
		return tools.ToolResult{Content: string(data)}, true, err
	}
	return tools.ToolResult{}, false, nil
}

func compactMemoryEvidence(evidence []memory.Evidence) []memory.Evidence {
	compact := append([]memory.Evidence(nil), evidence...)
	for index := range compact {
		compact[index].Summary = memory.TruncateMiddle(compact[index].Summary, 160)
	}
	return compact
}

// memoryEvidenceParam decodes model-cited evidence. References that omit
// session_id cite the calling session, which the model cannot otherwise name.
func memoryEvidenceParam(params map[string]any, sessionID string) ([]memory.Evidence, error) {
	raw, found := params["evidence"]
	if !found {
		return nil, nil
	}
	payload, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var evidence []memory.Evidence
	if err := json.Unmarshal(payload, &evidence); err != nil {
		return nil, fmt.Errorf("memory: evidence must be an array of objects with kind, summary, outcome and tool_call_id or message_id: %w", err)
	}
	for index := range evidence {
		if evidence[index].SessionID == "" {
			evidence[index].SessionID = sessionID
		}
	}
	return evidence, nil
}

func memoryExpectedRevision(params map[string]any, key string) (int64, error) {
	var revision int64
	switch value := params[key].(type) {
	case int:
		revision = int64(value)
	case int64:
		revision = value
	case float64:
		if value <= 0 || value > 1<<53 || math.Trunc(value) != value {
			return 0, fmt.Errorf("memory: %s must be a positive integer", key)
		}
		revision = int64(value)
	case json.Number:
		var err error
		revision, err = value.Int64()
		if err != nil {
			return 0, fmt.Errorf("memory: invalid %s", key)
		}
	}
	if revision <= 0 {
		return 0, fmt.Errorf("memory: %s is required and must be a positive integer", key)
	}
	return revision, nil
}

func (s *Session) memoryProvenance() string {
	return fmt.Sprintf("session:%s turn:%d", s.sessionID, s.turnNumber)
}

func memoryBoolParam(params map[string]any, key string) bool {
	value, _ := params[key].(bool)
	return value
}

func getStrSliceParam(params map[string]any, key string) []string {
	raw, ok := params[key]
	if !ok {
		return nil
	}
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, item := range v {
			if str, ok := item.(string); ok && strings.TrimSpace(str) != "" {
				out = append(out, strings.TrimSpace(str))
			}
		}
		return out
	case string:
		var out []string
		for part := range strings.SplitSeq(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out
	}
	return nil
}
