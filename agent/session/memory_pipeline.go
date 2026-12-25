package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/agent/codexio"
	"crude/agent/memory"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/types/toolresult"
)

// Background memory job tuning. Everything here runs OFF the turn hotpath:
// the interactive loop never waits on extraction, summaries, or
// consolidation. The durable turn mirror completes on the finalizer.
const (
	defaultExtractEveryTurns = 3
	extractWindowMaxTurns    = 12
	extractTimeout           = 90 * time.Second
	maintenanceTimeout       = 3 * time.Minute
	maintenanceStartDelay    = 3 * time.Second
	consolidateLockTTL       = 10 * time.Minute
	consolidateMinActive     = 8
	consolidateMinInterval   = 6 * time.Hour
	maintenanceSweepSessions = 3
)

// memoryJobState serializes background memory work for one session.
type memoryJobState struct {
	// Protected by Session.mu together with the live settings revision.
	rankingRevision uint64
	rankingFailures int

	extracting  atomic.Bool
	pendingTurn atomic.Int64
	maintaining atomic.Bool
	wg          sync.WaitGroup
	mu          sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	closed      bool
	fenced      bool
	disabled    bool
	active      int
}

func (j *memoryJobState) enabled() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return !j.disabled
}

func (j *memoryJobState) apply(enabled bool) (changed bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.disabled == !enabled {
		return false
	}
	j.disabled = !enabled
	if !enabled && j.cancel != nil {
		j.cancel()
		j.ctx, j.cancel = nil, nil
	}
	return true
}

func (j *memoryJobState) begin() (context.Context, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.fenced || j.disabled {
		return nil, false
	}
	if j.ctx == nil {
		j.ctx, j.cancel = context.WithCancel(context.Background())
	}
	j.wg.Add(1)
	j.active++
	return j.ctx, true
}

// operation keeps a request-bound store access tied to the active memory
// generation, without cancelling the rest of the agent's turn.
func (j *memoryJobState) operation(parent context.Context) (context.Context, func(), bool) {
	scope, ok := j.begin()
	if !ok {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(scope, cancel)
	if scope.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
		j.done()
	}, true
}

func (j *memoryJobState) done() {
	j.mu.Lock()
	j.active--
	j.mu.Unlock()
	j.wg.Done()
}

// afterTurnMemory runs post-turn memory work: mirror the finished turn into
// the cross-session history index, then (on cadence) extract durable
// memories. Called from finalizeTurn off the UI thread; the mirror is durable
// before this function returns, while extraction remains optional work.
func (s *Session) afterTurnMemory(turn int, turnMsgs []provider.ChatMessage, finalContent string) error {
	store := s.MemoryStore()
	if store == nil || turn <= 0 || !containsHumanInput(turnMsgs) {
		return nil
	}
	if !s.memoryJobs.enabled() {
		return nil
	}
	parent, ok := s.memoryJobs.begin()
	if !ok {
		if !s.memoryJobs.enabled() {
			return nil
		}
		return errors.New("session memory lifecycle is closed")
	}
	defer s.memoryJobs.done()
	record := turnRecordFromMessages(s.sessionID, turn, turnMsgs, finalContent)
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	if err := store.RecordTurn(ctx, record); err != nil {
		if parent.Err() != nil {
			return nil // the ordinary transcript was committed before its memory mirror
		}
		return fmt.Errorf("persist completed turn mirror: %w", err)
	}
	if parent.Err() == nil {
		s.maybeExtractMemories(turn)
	}
	return nil
}

func containsHumanInput(messages []provider.ChatMessage) bool {
	for _, message := range messages {
		if message.IsGenuineUserInput() {
			return true
		}
	}
	return false
}

// turnRecordFromMessages condenses one turn into a history mirror row.
func turnRecordFromMessages(
	sessionID string, turn int, msgs []provider.ChatMessage, finalContent string,
) memory.TurnRecord {
	record := memory.TurnRecord{
		SessionID: sessionID,
		Turn:      turn,
		CreatedAt: time.Now().UnixNano(),
	}
	var toolNames []string
	seenTools := make(map[string]struct{})
	var files []string
	seenFiles := make(map[string]struct{})
	var lastAssistant string
	var human []string
	for _, m := range msgs {
		switch m.Role {
		case "user":
			// The request and every steering message the human sent while the
			// turn ran: corrections and stated facts usually arrive as steering.
			if m.IsGenuineUserInput() {
				if text := humanText(m); text != "" {
					human = append(human, text)
				}
			}
		case "assistant":
			if text := m.ContentString(); text != "" {
				lastAssistant = text
			}
			for _, call := range m.ToolCalls {
				name := call.Function.Name
				if name != "" {
					if _, dup := seenTools[name]; !dup {
						seenTools[name] = struct{}{}
						toolNames = append(toolNames, name)
					}
				}
				for _, path := range pathsFromToolArgs(call.Function.Arguments) {
					if len(files) >= 16 {
						break
					}
					if _, dup := seenFiles[path]; dup {
						continue
					}
					seenFiles[path] = struct{}{}
					files = append(files, path)
				}
			}
		}
	}
	record.UserText = strings.Join(human, "\n\n")
	record.AssistantText = finalContent
	if record.AssistantText == "" {
		record.AssistantText = lastAssistant
	}
	record.ToolNames = toolNames
	record.Files = files
	record.Observations = observationsFromMessages(sessionID, turn, msgs)
	return record
}

func observationsFromMessages(sessionID string, turn int, messages []provider.ChatMessage) []memory.Observation {
	calls := make(map[string]provider.ToolCall)
	var observations []memory.Observation
	for _, message := range messages {
		if message.EffectiveOrigin() == provider.OriginAssistant {
			// A provider can reuse call IDs in later rounds.
			clear(calls)
			for _, call := range message.ToolCalls {
				calls[call.ID] = call
			}
			continue
		}
		if message.IsGenuineUserInput() && message.InternalID != "" {
			observations = append(observations, memory.Observation{
				SessionID: sessionID, MessageID: message.InternalID, Kind: memory.EvidenceUser,
				Summary: humanText(message), Outcome: memory.OutcomeUnmeasured, Turn: turn})
			continue
		}
		if message.EffectiveOrigin() != provider.OriginTool || message.ToolCallID == "" {
			continue
		}
		call, found := calls[message.ToolCallID]
		if !found {
			continue
		}
		for i, leaf := range turnloop.ToolCallLeaves(call, message, true) {
			if leaf.Unknown || !memoryObservableTool(leaf.Name) {
				continue
			}
			child := call
			child.Function.Name, child.Function.Arguments = leaf.Name, leaf.Arguments
			result := leaf.Result
			if call.Function.Name == "multi_tool_use.parallel" {
				if result.ToolOutcome == nil || result.ToolOutcome.State == "" {
					continue
				}
				result.InternalID = message.InternalID
				result.ToolCallID = fmt.Sprintf("%s:%d", message.ToolCallID, i)
			}
			observations = append(observations, toolObservation(sessionID, turn, child, result))
		}
	}
	return memory.SanitizeObservations(observations)
}

func toolObservation(sessionID string, turn int, call provider.ToolCall, message provider.ChatMessage) memory.Observation {
	var arguments map[string]any
	_ = json.Unmarshal([]byte(call.Function.Arguments), &arguments)
	method := call.Function.Name
	operand := tools.SummarizeArgs(call.Function.Name, call.Function.Arguments)
	if operand != "" {
		method += " " + operand
	}
	kind, outcome := memory.EvidenceTool, memory.OutcomeSucceeded
	switch call.Function.Name {
	case "edit_file", "write_file", "apply_patch":
		kind = memory.EvidenceChange
	}
	summary := "Operation completed: " + call.Function.Name
	if kind == memory.EvidenceChange {
		change := memoryChangeSummary(call.Function.Name, call.Function.Arguments, arguments)
		if change != "" {
			summary += ": " + change
		}
	}
	if call.Function.Name == "async_execute_command" || call.Function.Name == "write_stdin" || call.Function.Name == "check_async_command" || call.Function.Name == "read_async_output" {
		outcome = memory.OutcomeUnmeasured
	}
	if call.Function.Name == "execute_command" && strings.HasPrefix(message.ContentString(), "Command still running after ") {
		outcome = memory.OutcomeUnmeasured
	}
	if message.ToolError || turnloop.IsToolError(message.ContentString()) {
		outcome = memory.OutcomeFailed
		summary = message.ContentString()
		if strings.HasPrefix(strings.TrimSpace(message.ContentString()), "[cancelled]") {
			outcome = memory.OutcomeCancelled
		}
	}
	if strings.TrimSpace(message.ContentString()) == "Command cancelled." ||
		strings.HasPrefix(strings.TrimSpace(message.ContentString()), "[cancelled]") {
		outcome = memory.OutcomeCancelled
		summary = "Attempt cancelled without a measured result"
	}
	command := getStrParam(arguments, "command")
	if command == "" {
		command = getStrParam(arguments, "cmd")
	}
	result, commandResult := tools.ParseCommandResult(call.Function.Name, message.ContentString())
	if commandResult && (call.Function.Name == "execute_command" || call.Function.Name == "exec_command") {
		switch {
		case result.Cancelled:
			outcome = memory.OutcomeCancelled
		case result.Failed() || message.ToolError:
			outcome = memory.OutcomeFailed
		case result.ExitCode != nil && *result.ExitCode == 0 && result.OutputDescriptor.Status == "completed" && result.OutputEncoding == "" && result.OutputDescriptor.OmittedBytes == 0:
			outcome = memory.OutcomeSucceeded
		default:
			outcome = memory.OutcomeUnmeasured
		}
		summary = result.Output
	}
	if (call.Function.Name == "execute_command" || call.Function.Name == "exec_command") && memoryValidationCommand(command) {
		kind = memory.EvidenceValidation
		if call.Function.Name == "execute_command" && !commandResult {
			summary = message.ContentString()
		}
	}
	if o := message.ToolOutcome; o != nil && o.Unsuccessful() {
		switch o.State {
		case toolresult.Cancelled, toolresult.NotRun:
			outcome = memory.OutcomeCancelled
		case toolresult.Failed:
			outcome = memory.OutcomeFailed
		default:
			outcome = memory.OutcomeUnmeasured
		}
	}
	// A partial run proves neither a test failure nor a fix.
	if commandResult && outcome != memory.OutcomeCancelled && (result.Uncertain || result.TimedOut || result.Command != "" && result.Command != tools.CommandEcho(command)) {
		outcome = memory.OutcomeUnmeasured
	}
	if len(summary) > memory.MaxEvidenceSummaryBytes && outcome == memory.OutcomeSucceeded && kind == memory.EvidenceValidation {
		outcome = memory.OutcomeUnmeasured
		summary = "Validation returned an oversized result; inspect the original tool call before claiming success"
	}
	if kind == memory.EvidenceValidation && outcome == memory.OutcomeSucceeded && !memoryValidationObserved(command, summary) {
		outcome = memory.OutcomeUnmeasured
	}
	if strings.TrimSpace(summary) == "" {
		summary = "Observed outcome: " + outcome
	}
	conditions := getStrParam(arguments, "cwd")
	if conditions == "" {
		conditions = getStrParam(arguments, "workdir")
	}
	if kind == memory.EvidenceValidation && commandResult && result.CWD != "" {
		conditions = result.CWD
	}
	messageID := message.InternalID
	if messageID == "" {
		messageID = call.InternalID
	}
	if kind == memory.EvidenceValidation && (len(method) > 512 || len(conditions) > 1024 || memory.Redact(method) != method || memory.Redact(conditions) != conditions) {
		outcome = memory.OutcomeUnmeasured
	}
	return memory.Observation{SessionID: sessionID, MessageID: messageID, ToolCallID: message.ToolCallID,
		Kind: kind, Summary: summary, Outcome: outcome, Turn: turn, Method: method, Conditions: conditions, Paths: pathsFromToolArgs(call.Function.Arguments)}
}

// humanText is what the human typed. A steering message's provider content
// wraps it in delivery instructions that would hide it from the curator.
func humanText(message provider.ChatMessage) string {
	if message.DisplayContent != "" {
		return message.DisplayContent
	}
	return message.ContentString()
}

func memoryChangeSummary(name, raw string, arguments map[string]any) string {
	if name == "apply_patch" {
		if patch, err := codexio.Parse(raw); err == nil && len(patch.Operations) == 1 {
			op := patch.Operations[0]
			if op.Kind == codexio.UpdateFile && op.Diff != "" && len(op.Diff) <= 640 {
				return op.Path + ": " + memory.Redact(op.Diff)
			}
		}
	}
	if name == "edit_file" {
		previous := memory.TruncateBytes(memory.Redact(getStrParam(arguments, "old_string")), 160)
		next := memory.TruncateBytes(memory.Redact(getStrParam(arguments, "new_string")), 160)
		if previous != "" && next != "" {
			return fmt.Sprintf("replaced %q with %q", previous, next)
		}
	}
	return ""
}

func memoryObservableTool(name string) bool {
	switch name {
	case "read_file", "list_directory", "glob_files", "grep_files", "web_search", "web_fetch", "arxiv_search",
		"edit_file", "write_file", "apply_patch", "delete_file", "move_file", "copy_file",
		"execute_command", "exec_command", "async_execute_command", "write_stdin", "check_async_command", "read_async_output", "kill_async_command":
		return true
	}
	return false
}

var measuredTests = regexp.MustCompile(`(?i)\b[1-9][0-9]* (?:tests? )?passed\b|\bpassed: +[1-9][0-9]*\b`)
var emptyTestRun = regexp.MustCompile(`(?i)\b(?:no tests (?:to run|ran)|ran 0 tests?|0 (?:tests? )?passed)\b`)

func memoryValidationObserved(command, output string) bool {
	if emptyTestRun.MatchString(output) && !measuredTests.MatchString(output) {
		return false
	}
	if strings.HasPrefix(validationInvocation(command), "go test") {
		for line := range strings.SplitSeq(output, "\n") {
			if line == "PASS" || strings.HasPrefix(line, "ok\t") || strings.HasPrefix(line, "ok ") {
				return true
			}
		}
		return false
	}
	return measuredTests.MatchString(output) || strings.HasSuffix(strings.TrimSpace(output), "\nOK") && strings.Contains(output, "Ran ")
}

// Inspect only simple commands. Keep environment and flags in Method so
// differently configured runs cannot confirm one another.
func validationInvocation(command string) string {
	parts := strings.Fields(command)
	for len(parts) > 0 {
		name, _, ok := strings.Cut(parts[0], "=")
		if !ok || name == "" || strings.HasPrefix(name, "-") {
			break
		}
		parts = parts[1:]
	}
	return strings.Join(parts, " ")
}

func memoryValidationCommand(command string) bool {
	if strings.ContainsAny(command, ";&|`\n<>") || strings.Contains(command, "$(") {
		return false
	}
	parts := strings.Fields(validationInvocation(command))
	if len(parts) == 0 {
		return false
	}
	if parts[0] == "pytest" {
		return true
	}
	if len(parts) < 2 {
		return false
	}
	switch parts[0] {
	case "go", "cargo", "zig", "npm", "pnpm", "yarn":
		return parts[1] == "test"
	case "python", "python3":
		return len(parts) >= 3 && parts[1] == "-m" && (parts[2] == "pytest" || parts[2] == "unittest")
	}
	return false
}

// pathsFromToolArgs pulls file-path parameters out of a tool call's JSON
// arguments.
func pathsFromToolArgs(arguments string) []string {
	if patch, err := codexio.Parse(arguments); err == nil {
		return patch.Paths("")
	}
	if arguments == "" {
		return nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return nil
	}
	var out []string
	for _, key := range []string{"path", "source", "destination", "file_path"} {
		if value, ok := args[key].(string); ok {
			if value = strings.TrimSpace(value); value != "" {
				out = append(out, value)
			}
		}
	}
	return out
}

func extractWatermarkKey(sessionID string) string { return "extract:" + sessionID }

func (s *Session) extractWatermark(ctx context.Context, store *memory.Store, sessionID string) int {
	raw, err := store.Meta(ctx, extractWatermarkKey(sessionID))
	if err != nil || raw == "" {
		return 0
	}
	var turn int
	if _, err := fmt.Sscanf(raw, "%d", &turn); err != nil {
		return 0
	}
	return turn
}

// maybeExtractMemories starts a background extraction run when the cadence
// threshold is reached. At most one extraction runs per session at a time.
func (s *Session) maybeExtractMemories(turn int) {
	settings := s.memorySettings()
	if !settings.AutoExtractEnabled() {
		return
	}
	store := s.MemoryStore()
	if store == nil {
		return
	}
	parent, ok := s.memoryJobs.begin()
	if !ok {
		return
	}
	defer s.memoryJobs.done()
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	watermark := s.extractWatermark(ctx, store, s.sessionID)
	cancel()
	if turn-watermark < settings.ExtractCadenceOrDefault(defaultExtractEveryTurns) {
		return
	}
	// A second turn can finish after the curator took its snapshot. Hand
	// over the latest boundary; never queue additional provider requests.
	s.memoryJobs.pendingTurn.Store(int64(turn))
	if !s.memoryJobs.extracting.CompareAndSwap(false, true) {
		return
	}
	s.memoryJobs.pendingTurn.Store(0)
	parent, ok = s.memoryJobs.begin()
	if !ok {
		s.memoryJobs.extracting.Store(false)
		return
	}
	go func() {
		defer s.memoryJobs.done()
		defer s.releaseExtraction()
		s.runExtraction(parent, s.sessionID, true)
	}()
}

func (s *Session) releaseExtraction() {
	s.memoryJobs.extracting.Store(false)
	if pending := s.memoryJobs.pendingTurn.Swap(0); pending > 0 {
		s.maybeExtractMemories(int(pending))
	}
}

// runExtraction extracts durable memories + a rolling session summary from
// the unprocessed turns of sessionID (read from the history mirror, which
// persists; a run that never happens is picked up by a later maintenance
// sweep; nothing is ever lost). Each curator request covers the oldest
// pending turns that fit it; the next request continues from its watermark
// until the session is caught up, a request fails or the job is cancelled.
func (s *Session) runExtraction(parent context.Context, sessionID string, notify bool) {
	for parent.Err() == nil && s.extractWindow(parent, sessionID, notify) {
	}
}

// extractWindow runs one curator request and reports whether more pending
// turns remain after its committed window.
func (s *Session) extractWindow(parent context.Context, sessionID string, notify bool) bool {
	store := s.MemoryStore()
	if store == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, extractTimeout)
	defer cancel()

	watermark := s.extractWatermark(ctx, store, sessionID)
	turns, err := store.TurnsForSession(ctx, sessionID, watermark, extractWindowMaxTurns)
	if err != nil {
		s.logger.Warn("MEMORY", "extract_turns_failed", "error", err.Error())
		return false
	}
	if len(turns) == 0 {
		return false
	}
	generation, err := store.KnowledgeGeneration(ctx)
	if err != nil {
		return false
	}
	observations, err := store.ObservationsForSession(ctx, sessionID, watermark, turns[len(turns)-1].Turn)
	if err != nil {
		s.logger.Warn("MEMORY", "extract_observations_failed", "error", err.Error())
		return false
	}
	window := memory.PlanExtractionWindow(turns, observations)
	if err := store.CompleteLesson(ctx, sessionID, watermark, &window); err != nil {
		s.logger.Warn("MEMORY", "extract_validation_failed", "error", err.Error())
		return false
	}

	previousSummary := ""
	if summary, found, err := store.SessionSummary(ctx, sessionID); err == nil && found {
		previousSummary = summary.Summary
	}
	existing, presented, err := curatorRecords(ctx, store, window)
	if err != nil {
		s.logger.Warn("MEMORY", "extract_candidates_failed", "error", err.Error())
		return false
	}

	complete, err := s.memoryCompleter()
	if err != nil {
		s.logger.Warn("MEMORY", "extract_no_provider", "error", err.Error())
		return false
	}
	raw, err := complete(ctx, rootprompt.MemoryExtractionSystem(),
		rootprompt.MemoryExtractionUser(memory.PrepareExtractionInput(previousSummary, existing, window)))
	if err != nil {
		s.logger.Warn("MEMORY", "extract_call_failed", "error", err.Error())
		return false
	}
	result, err := memory.ParseExtraction(raw)
	if err != nil {
		s.logger.Warn("MEMORY", "extract_parse_failed", "error", err.Error())
		return false
	}

	provenance := fmt.Sprintf("session:%s turns:%d-%d (auto)", sessionID, watermark+1, window.ThroughTurn)
	batch := memory.ExtractionBatch{SessionID: sessionID, ExpectedWatermark: watermark,
		ThroughTurn: window.ThroughTurn, ExpectedGeneration: generation,
		Records:  memory.GroundExtraction(result, window.Observations, sessionID, provenance),
		Feedback: memory.GroundFeedback(result, window.Observations, sessionID, presented)}
	for _, reinforcement := range memory.GroundRestatements(result, window.Observations, sessionID) {
		if _, ok := presented[reinforcement.ID]; ok {
			batch.Reinforcements = append(batch.Reinforcements, reinforcement)
		}
	}
	if result.Summary != nil {
		batch.Summary = &memory.SessionSummary{
			SessionID: sessionID,
			Title:     result.Summary.Title,
			Summary:   result.Summary.Summary,
			KeyFiles:  result.Summary.KeyFiles,
			Outcome:   result.Summary.Outcome,
			TurnCount: window.ThroughTurn,
		}
	}
	commit, err := store.CommitExtraction(ctx, batch)
	if err != nil {
		s.logger.Warn("MEMORY", "extract_commit_failed", "error", err.Error())
		return false
	}
	saved := commit.Saved
	s.refreshMemorySummary(ctx, store)
	var savedTitles []string
	for _, record := range saved {
		savedTitles = append(savedTitles, record.Title)
	}
	var reinforced []string
	for _, record := range commit.Reinforced {
		reinforced = append(reinforced, fmt.Sprintf("%s@%d", record.ID, record.Revision))
	}
	s.logger.Info("MEMORY", "extract_done",
		"session", sessionID, "through_turn", window.ThroughTurn, "saved", len(saved), "feedback", len(batch.Feedback), "reinforced", strings.Join(reinforced, ","))
	if !notify {
		savedTitles = nil
	}
	if len(saved)+len(commit.Reinforced) > 0 {
		s.chooseStandingMemories(ctx, store)
	}
	if (batch.Summary != nil || len(savedTitles) > 0) && s.sender != nil {
		s.sender.SendAgentEvent("memory_saved", map[string]any{
			"count": len(savedTitles), "titles": savedTitles,
			"summary_changed": batch.Summary != nil,
		})
	}
	return window.ThroughTurn < turns[len(turns)-1].Turn || len(turns) == extractWindowMaxTurns
}

// Compare complete assertions, not ambiguous titles. Human text, rather
// than a long report full of incidental identifiers, supplies the query.
func curatorRecords(ctx context.Context, store *memory.Store, window memory.ExtractionWindow) (string, map[string]memory.Record, error) {
	var human []string
	for _, o := range window.Observations {
		if o.Kind == memory.EvidenceUser {
			human = append(human, o.Summary)
		}
	}
	related, err := store.Recall(ctx, memory.RecallQuery{Text: strings.Join(human, "\n"), Ranking: true, Limit: 30})
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	presented := make(map[string]memory.Record)
	for _, r := range related {
		row, err := json.Marshal(map[string]any{"id": r.ID, "revision": r.Revision, "kind": r.Kind, "title": r.Title,
			"content": r.Content, "paths": r.ScopePaths, "applies_when": r.AppliesWhen, "pinned": r.Pinned})
		if err != nil {
			return "", nil, err
		}
		if b.Len()+len(row)+1 > 4096 || memory.Redact(string(row)) != string(row) {
			continue
		}
		presented[r.ID] = r.Record
		b.Write(row)
		b.WriteByte('\n')
	}
	return b.String(), presented, nil
}

// memoryCompleter builds the one-shot completion function for background
// jobs. Memory keeps its own request settings; unset account/model follow Errand.
func (s *Session) memoryCompleter() (func(context.Context, string, string) (string, error), error) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	if cfg == nil {
		return nil, fmt.Errorf("session has no config")
	}
	category := cfg.MemoryCategory()
	if category.Enabled != nil && !*category.Enabled {
		return nil, fmt.Errorf("memory agent is disabled")
	}
	p, err := cfg.providerForCategory(category)
	if err != nil {
		return nil, err
	}
	model := category.Model
	return func(ctx context.Context, system, user string) (string, error) {
		return turnloop.CompleteTextWithMaxOutput(ctx, p, model, rootprompt.MemoryAgentSystem(system, category.Instructions), user, category.ModelMaxOutput)
	}, nil
}

// StartMemoryMaintenance runs the background "dreaming" pass shortly after
// session start: finish extraction leftovers from earlier sessions, then
// consolidate supported duplicates and corrections under a workspace lock.
// Running at session START rather than close guarantees process lifetime.
func (s *Session) StartMemoryMaintenance() {
	store := s.MemoryStore()
	if store == nil {
		return
	}
	if !s.memoryJobs.maintaining.CompareAndSwap(false, true) {
		return
	}
	ctx, ok := s.memoryJobs.begin()
	if !ok {
		s.memoryJobs.maintaining.Store(false)
		return
	}
	go func() {
		defer s.memoryJobs.done()
		defer s.memoryJobs.maintaining.Store(false)
		timer := time.NewTimer(maintenanceStartDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if s.closing.Load() == 1 {
			return
		}
		s.runMemoryMaintenance(ctx)
	}()
}

func (s *Session) runMemoryMaintenance(parent context.Context) {
	store := s.MemoryStore()
	if store == nil {
		return
	}
	settings := s.memorySettings()
	ctx, cancel := context.WithTimeout(parent, maintenanceTimeout)
	defer cancel()

	// Sweep: finish extraction for sessions that closed with unprocessed
	// turns (their mirrors persist; watermarks say where they stopped).
	if settings.AutoExtractEnabled() {
		// Resume may reopen this same session rather than create another one.
		// Give its pending short turns the same recovery path as older sessions.
		if s.memoryJobs.extracting.CompareAndSwap(false, true) {
			s.runExtraction(ctx, s.sessionID, false)
			s.releaseExtraction()
		}
		heads, err := store.SessionTurnHeads(ctx)
		if err != nil {
			s.logger.Warn("MEMORY", "sweep_heads_failed", "error", err.Error())
		} else {
			swept := 0
			for sessionID, head := range heads {
				if swept >= maintenanceSweepSessions || ctx.Err() != nil {
					break
				}
				if sessionID == s.sessionID {
					continue
				}
				if head > s.extractWatermark(ctx, store, sessionID) {
					s.runExtraction(ctx, sessionID, false)
					swept++
				}
			}
		}
	}

	if !settings.ConsolidationEnabled() {
		return
	}
	locked, err := store.TryLock(ctx, memory.ConsolidationLockName, consolidateLockTTL)
	if err != nil || !locked {
		return
	}
	defer func() {
		if err := store.Unlock(context.Background(), memory.ConsolidationLockName); err != nil {
			s.logger.Warn("MEMORY", "unlock_failed", "error", err.Error())
		}
	}()

	// Deterministic passes are cheap and always safe.
	if groups, err := store.DuplicateSuggestions(ctx); err != nil {
		s.logger.Warn("MEMORY", "dedupe_failed", "error", err.Error())
	} else if len(groups) > 0 {
		s.logger.Info("MEMORY", "dedupe_suggested", "groups", len(groups))
	}
	// Knowledge is never archived for its age or for the size of the store.
	// Recall ranks recency and relevance; only an explicit forget, merge or
	// supersession retires a record.

	s.chooseStandingMemories(ctx, store)

	// LLM pass: rate-limited, threshold-gated, conservative.
	if !s.shouldRunLLMConsolidation(ctx, store) {
		return
	}
	candidates, err := store.ConsolidationCandidates(ctx)
	if err != nil || len(candidates) < consolidateMinActive {
		return
	}
	complete, err := s.memoryCompleter()
	if err != nil {
		return
	}
	raw, err := complete(ctx, rootprompt.MemoryConsolidationSystem(),
		rootprompt.MemoryConsolidationUser(memory.PrepareConsolidationInput(candidates)))
	if err != nil {
		s.logger.Warn("MEMORY", "consolidate_call_failed", "error", err.Error())
		return
	}
	ops, err := memory.ParseConsolidation(raw)
	if err != nil {
		s.logger.Warn("MEMORY", "consolidate_parse_failed", "error", err.Error())
		return
	}
	applied, err := store.ApplyConsolidation(ctx, ops, s.sessionID)
	if err != nil {
		s.logger.Warn("MEMORY", "consolidate_apply_failed", "error", err.Error())
		return
	}
	if err := store.SetMeta(ctx, "consolidate_last",
		fmt.Sprintf("%d", time.Now().UnixNano())); err != nil {
		s.logger.Warn("MEMORY", "consolidate_meta_failed", "error", err.Error())
	}
	s.logger.Info("MEMORY", "consolidate_done", "proposed", len(ops), "applied", applied)
}

func (s *Session) shouldRunLLMConsolidation(ctx context.Context, store *memory.Store) bool {
	raw, err := store.Meta(ctx, "consolidate_last")
	if err == nil && raw != "" {
		var last int64
		if _, err := fmt.Sscanf(raw, "%d", &last); err == nil {
			if time.Since(time.Unix(0, last)) < consolidateMinInterval {
				return false
			}
		}
	}
	return true
}

// finishMemoryJobs stops optional provider work and joins workers before the
// workspace DB closes. Turn mirrors finish durably; unprocessed extraction
// watermarks are picked up by the next maintenance sweep, including short turns.
func (s *Session) finishMemoryJobs() {
	s.memoryJobs.mu.Lock()
	s.memoryJobs.closed = true
	if s.memoryJobs.cancel != nil {
		s.memoryJobs.cancel()
	}
	s.memoryJobs.mu.Unlock()
	s.memoryJobs.wg.Wait()
}
