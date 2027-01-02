package chatprojection

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	toolargs "crude/agent/tools"
	"crude/tui/rendering"
	"crude/tui/tools"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/types/toolresult"
)

// activityGroup is a presentation-only view over adjacent canonical messages.
// Never mutate the messages: their IDs and complete bodies remain the audit log.
type activityGroup struct {
	id             string
	messages       []*conversation.ChatMessage
	active         bool
	leafRows       map[int]string
	paneIDs        []string
	label          string
	summary        workSummary               // the compact view's line
	now            *conversation.ChatMessage // the call below that line while the agent works
	visible        []*conversation.ChatMessage
	paneBackground bool
}

// redundantStopNotice belongs only to the fixed Stopped strip. Keep the
// canonical boundary/incident for history and context, but reserve no transcript
// item, spacer or grouping boundary. Recovery state outranks a generic phase;
// actionable and resumed incidents must retain their evidence and disclosure.
func redundantStopNotice(msg *conversation.ChatMessage) bool {
	if msg.Role != conversation.RoleStatus {
		return false
	}
	if msg.Recovery != nil {
		return msg.Recovery.State == recovery.Cancelled
	}
	return msg.LifecyclePhase == "stopped"
}

// Empty assistant envelopes separate provider calls but contain no visible
// communication; neither does a reply of only whitespace, which providers
// send as separators between output items. They must neither consume a row
// nor split adjacent activity. Keep the live streaming placeholder until it is
// replaced by real content.
func (r *Renderer) activityInvisible(msg *conversation.ChatMessage) bool {
	if redundantStopNotice(msg) {
		return true
	}
	if msg.ToolName == "multi_tool_use.parallel" && msg.ToolStatus == conversation.ToolStatusStreaming && msg.Content == "" {
		return true // the empty argument-streaming envelope belongs to the fixed strip
	}
	if msg.Role == conversation.RoleThinking && msg.ThinkingActive && msg.SubPaneID == "" && !r.thinkingBodyOnly {
		return true // the live body belongs to a pane or the fixed strip
	}
	if msg.Role == conversation.RoleStatus && msg.LifecycleOperationID == "" {
		switch msg.LifecyclePhase {
		case "preparing", "waiting_provider", "retrying", "cancelling":
			return true // transient lifecycle belongs to the fixed activity strip
		}
	}
	return msg.Role == conversation.RoleAssistant && strings.TrimSpace(msg.Content) == "" && msg.SubPaneID == "" && !msg.Incomplete && !r.isStreamingCursor(msg)
}

// activityOutcome decides whether msg joins the activity around it and how it
// ended. A failed call joins as a successful one does: an agent that tries,
// fails and corrects itself is ordinary work. What a person must see or decide
// stays a row of its own: a refused permission, an unknown effect, a stopped
// call and the failure of another agent.
func activityOutcome(msg *conversation.ChatMessage) (eligible bool, outcome workOutcome) {
	if msg == nil {
		return false, workDone
	}
	if isCommandOutcome(msg) {
		return settledInActivity(msg), workOutcomeOf(msg)
	}
	if msg.Role == conversation.RoleTool && activityFailed(msg) {
		return activityKind(msg) || failedWithoutEffect(msg), workFailed
	}
	return activitySucceeds(msg), workDone
}

// activityFailed reports a call that ran, failed and left nothing to decide.
func activityFailed(msg *conversation.ChatMessage) bool {
	if msg.SubPaneID != "" || msg.Incomplete || msg.PermTag != "" && msg.PermTag != "auto" || msg.ToolName == "agent_wait" {
		return false
	}
	switch msg.ToolOutcome.State {
	case "", toolresult.Failed: // rows of older versions have no state
		return workOutcomeOf(msg) == workFailed
	}
	return false
}

// failedWithoutEffect reports a failed edit that changed no file. A patch that
// failed in the middle shows the files that it changed, and stays.
func failedWithoutEffect(msg *conversation.ChatMessage) bool {
	switch msg.ToolName {
	case "edit_file", "write_file":
		return true
	case "apply_patch":
		return !strings.Contains(msg.Content, "\n```diff\n")
	}
	return false
}

// activitySucceeds reports a completed thought, or a call that runs or ended
// well, of a kind that joins the activity.
func activitySucceeds(msg *conversation.ChatMessage) bool {
	if msg.Role == conversation.RoleThinking {
		return !msg.ThinkingActive && !msg.ThinkingInterrupted && msg.Content != ""
	}
	if msg.SubPaneID != "" || msg.Role != conversation.RoleTool || msg.Incomplete || msg.ToolOutcome.Unsuccessful() {
		return false
	}
	if msg.PermTag != "" && msg.PermTag != "auto" {
		return false // explicit permission decisions stay independently visible
	}
	if msg.ToolStatus != conversation.ToolStatusSuccess && msg.ToolStatus != conversation.ToolStatusStreaming && msg.ToolStatus != conversation.ToolStatusCalling {
		return false
	}
	// Preview phases may lag a successful result while their minimum dwell
	// elapses. The canonical tool outcome, not that animation, owns grouping.
	// Tool errors are boundaries, even if the transport reported success but
	// returned an explicit failure in its payload.
	if msg.ToolStatus == conversation.ToolStatusSuccess {
		// A background command that is still running is ordinary activity:
		// its start is labeled as a start, and its outcome later replaces
		// it in place. Other running results stay visible on their own.
		if result, ok := toolargs.ParseCommandResult(msg.ToolName, msg.Content); ok && (result.Cancelled || result.Failed() ||
			result.OutputDescriptor.Status == "running" && msg.ToolName != "read_async_output" && msg.ToolName != "async_execute_command") {
			return false
		}
		content := strings.TrimSpace(msg.Content)
		if strings.HasPrefix(content, "Error:") || strings.HasPrefix(content, "Command failed") {
			return false
		}
	}
	// A successful transport may still report a failed/killed background job;
	// unknown result shapes stay visible rather than asserting success.
	if msg.ToolStatus == conversation.ToolStatusSuccess {
		switch msg.ToolName {
		case "check_async_command", "read_async_output", "agent_wait":
			if !activitySuccessfulResult(msg) {
				return false
			}
		}
	}
	if msg.ToolName == "crude_control" && msg.ToolStatus == conversation.ToolStatusSuccess && !tools.ControlReceiptSucceeded(msg.Content) {
		return false
	}
	return activityKind(msg)
}

// activityKind reports a tool whose calls join the activity.
func activityKind(msg *conversation.ChatMessage) bool {
	switch msg.ToolName {
	case "capability_search", "mcp_read_resource", "mcp_get_prompt":
		return true
	case "crude_control":
		// Discovery-only commands and fully specified reads belong to the
		// ordinary activity tree. A mutation receipt can describe unresolved
		// effects, so keep that inspection and all unknown effects separate.
		id := toolargs.ExtractArg(msg.ToolInput, "command")
		if id == "operation.receipt" {
			return false
		}
		descriptor, ok := control.Lookup(id)
		return ok && !descriptor.HumanOnly && descriptor.Effect == control.Read
	case "exec_command", "write_stdin", "execute_command", "async_execute_command", "check_async_command", "read_async_output", "kill_async_command",
		"read_file", "list_directory", "glob_files", "grep_files", "lsp", "web_search", "web_fetch",
		"arxiv_search", "recall_memory", "search_history", "crude_commands", "wait",
		"generate_speech", "transcribe_audio", "remember", "update_memory", "forget_memory", "memory_feedback", "get_goal",
		"agent_list", "agent_inspect", "agent_wait", "board_read", "artifact_read",
		"agent_configure", "agent_update_claims", "agent_narrow_claims":
		return true
	}
	return tools.IsMCPTool(msg.ToolName)
}

// eligibilityMemo records every input activityOutcome reads. String fields
// compare by identity first, so an unchanged retained message costs a few
// word comparisons instead of a JSON parse of its complete tool result.
type eligibilityMemo struct {
	role, toolName, toolStatus, permTag, subPaneID, content, controlInput string
	thinkingActive, thinkingInterrupted, incomplete, unsuccessful         bool
	eligible                                                              bool
	outcome                                                               workOutcome
}

func (m *eligibilityMemo) matches(msg *conversation.ChatMessage) bool {
	return m.role == msg.Role && m.toolName == msg.ToolName && m.toolStatus == msg.ToolStatus &&
		m.incomplete == msg.Incomplete && m.unsuccessful == msg.ToolOutcome.Unsuccessful() && m.permTag == msg.PermTag && m.subPaneID == msg.SubPaneID && m.content == msg.Content &&
		(m.toolName != "crude_control" || m.controlInput == msg.ToolInput) &&
		m.thinkingActive == msg.ThinkingActive && m.thinkingInterrupted == msg.ThinkingInterrupted
}

// activityEligibleCached is the answer of activityOutcome for retained
// renderer messages.
func (r *Renderer) activityEligibleCached(msg *conversation.ChatMessage) bool {
	if msg == nil {
		return false
	}
	if memo, ok := r.eligibility[msg]; ok && memo.matches(msg) {
		return memo.eligible
	}
	if r.eligibility == nil {
		r.eligibility = make(map[*conversation.ChatMessage]eligibilityMemo)
	}
	memo := r.classifyActivity(msg)
	r.eligibility[msg] = memo
	return memo.eligible
}

// classifyActivity decides whether msg folds into the activity around it. It
// reads only msg, so prepareEligibility may call it on any goroutine.
func (r *Renderer) classifyActivity(msg *conversation.ChatMessage) eligibilityMemo {
	if r.brief {
		memo := newEligibilityMemo(msg, briefRoleOf(msg) == briefWork)
		if memo.eligible {
			memo.outcome = workOutcomeOf(msg)
		}
		return memo
	}
	eligible, outcome := activityOutcome(msg)
	memo := newEligibilityMemo(msg, eligible)
	memo.outcome = outcome
	return memo
}

// failedInActivity reports a failure that joined the activity around it.
func (r *Renderer) failedInActivity(msg *conversation.ChatMessage) bool {
	return r.activityEligibleCached(msg) && r.eligibility[msg].outcome == workFailed
}

// activityStep reports a member of the activity that the recent-round window
// counts and shows: a call, or a background command that failed.
func (r *Renderer) activityStep(msg *conversation.ChatMessage) bool {
	if msg.Role == conversation.RoleTool {
		return r.activityEligibleCached(msg)
	}
	return isCommandOutcome(msg) && r.failedInActivity(msg)
}

func newEligibilityMemo(msg *conversation.ChatMessage, eligible bool) eligibilityMemo {
	var controlInput string
	if msg.ToolName == "crude_control" {
		controlInput = msg.ToolInput
	}
	return eligibilityMemo{role: msg.Role, toolName: msg.ToolName, toolStatus: msg.ToolStatus,
		incomplete: msg.Incomplete, unsuccessful: msg.ToolOutcome.Unsuccessful(), permTag: msg.PermTag, subPaneID: msg.SubPaneID, content: msg.Content, controlInput: controlInput,
		thinkingActive: msg.ThinkingActive, thinkingInterrupted: msg.ThinkingInterrupted, eligible: eligible}
}

// prepareEligibility decides eligibility for every message without a valid
// memo before a sync reads them one at a time. Each command result is a JSON
// document of its own; activityOutcome reads only its message, so a whole
// history splits across cores and memos are still written on this goroutine.
func (r *Renderer) prepareEligibility(messages []*conversation.ChatMessage) {
	var unknown []*conversation.ChatMessage
	for _, msg := range messages {
		if msg == nil || msg.Role != conversation.RoleTool {
			continue
		}
		if memo, ok := r.eligibility[msg]; ok && memo.matches(msg) {
			continue
		}
		unknown = append(unknown, msg)
	}
	memos := make([]eligibilityMemo, len(unknown))
	derivePerMessage(len(unknown), func(i int) { memos[i] = r.classifyActivity(unknown[i]) })
	if r.eligibility == nil {
		r.eligibility = make(map[*conversation.ChatMessage]eligibilityMemo, len(unknown))
	}
	for i, msg := range unknown {
		r.eligibility[msg] = memos[i]
	}
}

// prepareParallelBatches parses the parallel tool calls a sync must flatten,
// on several cores when a whole history arrives, and reports the calls it
// parsed. Command evidence and flattening then reuse r.activityBatches.
func (r *Renderer) prepareParallelBatches(messages []*conversation.ChatMessage, changed map[string]bool) map[string]bool {
	var pending []*conversation.ChatMessage
	for _, msg := range messages {
		if msg.ToolName != "multi_tool_use.parallel" {
			continue
		}
		if _, ok := r.activityBatches[msg.InternalID]; !ok || changed[msg.InternalID] {
			pending = append(pending, msg)
		}
	}
	batches := make([][]*conversation.ChatMessage, len(pending))
	derivePerMessage(len(pending), func(i int) { batches[i] = parallelMessages(pending[i]) })
	parsed := make(map[string]bool, len(pending))
	for i, msg := range pending {
		r.activityBatches[msg.InternalID] = batches[i]
		parsed[msg.InternalID] = true
	}
	return parsed
}

// pruneEligibility drops memos for messages no longer retained. It runs only
// when the memo outgrows the live set, so steady streaming pays nothing.
func (r *Renderer) pruneEligibility(live map[string]*conversation.ChatMessage) {
	if len(r.eligibility) <= 2*len(live)+64 {
		return
	}
	for msg := range r.eligibility {
		if live[msg.InternalID] != msg {
			delete(r.eligibility, msg)
		}
	}
}

// settledInActivity reports whether a background command's outcome joins the
// activity: a known success where the command started, a failure where the
// agent learned of it. Both are joined to their exact origin (the presentation
// copy that keeps the origin's tool name). A stop, an unknown outcome and an
// outcome whose origin is not in this transcript stay rows of their own.
func settledInActivity(msg *conversation.ChatMessage) bool {
	info := msg.Collaboration.Command
	if msg.ToolName == "" || info == nil || info.Uncertain {
		return false
	}
	if workOutcomeOf(msg) == workFailed {
		return true
	}
	return info.Error == "" && info.Status == "completed" && (info.TaskID != "" || info.ExitKnown && info.ExitCode == 0)
}

func activitySuccessfulResult(msg *conversation.ChatMessage) bool {
	if msg.ToolName == "read_async_output" {
		return true // output is evidence, not an assertion that the job succeeded
	}
	if msg.ToolName == "check_async_command" {
		if result, ok := toolargs.ParseCommandResult(msg.ToolName, msg.Content); ok {
			return result.OutputDescriptor.Status == "completed" && (result.TaskID != "" || result.ExitCode != nil && *result.ExitCode == 0)
		}
		return false
	}
	if msg.ToolName == "agent_wait" {
		known, success := tools.CollaborationResultSucceeded(msg.ToolName, msg.Content)
		return known && success
	}
	return false
}

func activityRunning(msg *conversation.ChatMessage) bool {
	return msg.Role == conversation.RoleTool && (msg.ToolStatus == conversation.ToolStatusStreaming || msg.ToolStatus == conversation.ToolStatusCalling)
}

func newActivityGroup(messages []*conversation.ChatMessage) *activityGroup {
	group := &activityGroup{id: "activity:" + messages[0].InternalID, messages: messages, paneBackground: true}
	for _, msg := range messages {
		if !messageHasPaneBackground(msg) {
			group.paneBackground = false
		}
		if activityRunning(msg) {
			group.active = true
		}
	}
	return group
}

func activityLabel(name string, count int) string {
	plural := func(singular, multiple string) string {
		if count == 1 {
			return "1 " + singular
		}
		return fmt.Sprintf("%d %s", count, multiple)
	}
	switch name {
	case "mcp":
		return "Used " + plural("MCP tool", "MCP tools")
	case "capability_search":
		return "Searched capabilities " + plural("time", "times")
	case "mcp_get_prompt", "mcp_read_resource":
		return "Read MCP context " + plural("time", "times")
	case "exec_command", "execute_command":
		return "Ran " + plural("command", "commands")
	case "async_execute_command":
		return "Started " + plural("background command", "background commands")
	case "background_completed":
		return "Completed " + plural("background command", "background commands")
	case "background_failed":
		return plural("background command", "background commands") + " failed"
	case "edit":
		return "Tried " + plural("edit", "edits")
	case "read_file":
		return "Read " + plural("file", "files")
	case "thinking":
		return "Thought " + plural("time", "times")
	case "grep_files":
		return "Searched files " + plural("time", "times")
	case "web_search":
		return "Searched web " + plural("time", "times")
	case "list_directory":
		return "Listed " + plural("directory", "directories")
	case "glob_files":
		return "Found files " + plural("time", "times")
	case "web_fetch":
		return "Fetched " + plural("page", "pages")
	case "arxiv_search":
		return "Searched papers " + plural("time", "times")
	case "lsp":
		return "Asked the language server " + plural("time", "times")
	case "generate_speech":
		return "Made " + plural("voice clip", "voice clips")
	case "transcribe_audio":
		return "Transcribed " + plural("recording", "recordings")
	case "remember":
		return "Saved " + plural("memory", "memories")
	case "update_memory":
		return "Corrected " + plural("memory", "memories")
	case "forget_memory":
		return "Retired " + plural("memory", "memories")
	case "memory_feedback":
		return "Rated memories " + plural("time", "times")
	case "get_goal":
		return "Read the goal " + plural("time", "times")
	case "kill_async_command":
		return "Stopped " + plural("background command", "background commands")
	case "agent_configure":
		return "Changed agent models " + plural("time", "times")
	case "agent_update_claims", "agent_narrow_claims":
		return "Changed file scopes " + plural("time", "times")
	case "recall_memory":
		return "Recalled memory " + plural("time", "times")
	case "search_history":
		return "Searched history " + plural("time", "times")
	case "crude_commands":
		return "Looked up Crude commands " + plural("time", "times")
	case "crude_control":
		return "Inspected Crude " + plural("time", "times")
	case "wait":
		if count == 1 {
			return "Waited"
		}
		return "Waited " + plural("time", "times")
	case "agent_list":
		return "Listed workspace agents " + plural("time", "times")
	case "agent_inspect":
		return "Inspected agents " + plural("time", "times")
	case "agent_wait":
		return "Observed agent work " + plural("time", "times")
	case "board_read":
		return "Read workspace communication " + plural("time", "times")
	case "artifact_read":
		return "Read reports " + plural("time", "times")
	case "check_async_command":
		return "Checked background job " + plural("time", "times")
	case "read_async_output":
		return "Read background output " + plural("time", "times")
	case "write_stdin":
		return "Used " + plural("command session", "command sessions")
	case "command_output":
		if count == 1 {
			return "Read command output"
		}
		return "Read command output " + plural("time", "times")
	case "command_input":
		if count == 1 {
			return "Sent input"
		}
		return "Sent input " + plural("time", "times")
	case "command_stop_requested":
		return "Requested " + plural("command stop", "command stops")
	default:
		return fmt.Sprintf("%s ×%d", rendering.PascalCaseTool(name), count)
	}
}

// title says what the group did. failed counts its calls that failed, in quiet
// ink: the agent went on, so nobody has to act.
func (g *activityGroup) title(failed int) string {
	order := make([]string, 0)
	counts := make(map[string]int)
	var thoughtDuration time.Duration
	preparing, running := 0, 0
	for _, msg := range g.messages {
		if activityRunning(msg) {
			if msg.ToolPreviewPhase == conversation.ToolPreviewPreparing {
				preparing++
			} else {
				running++
			}
			continue
		}
		name := msg.ToolName
		if name == "write_stdin" {
			switch msg.ToolInput {
			case toolargs.StdinRead:
				name = "command_output"
			case toolargs.StdinWrite:
				name = "command_input"
			}
			if msg.ToolOutcome.Code == "command_stop_requested" {
				name = msg.ToolOutcome.Code
			}
		}
		if tools.IsMCPTool(name) {
			name = "mcp"
		}
		if msg.Role == conversation.RoleThinking {
			name = "thinking"
			thoughtDuration += msg.ThinkingDuration
		}
		if isCommandOutcome(msg) {
			name = "background_completed"
			if workOutcomeOf(msg) == workFailed {
				name = "background_failed"
			}
		}
		switch name {
		case "edit_file", "write_file", "apply_patch":
			name = "edit"
		}
		if counts[name] == 0 {
			order = append(order, name)
		}
		counts[name]++
	}
	parts := make([]string, 0, len(order))
	for _, name := range order {
		label := activityLabel(name, counts[name])
		if name == "thinking" && thoughtDuration > 0 {
			label = "Thought for " + rendering.FormatThinkingDuration(thoughtDuration)
		}
		parts = append(parts, label)
	}
	failed -= counts["background_failed"] // it says so itself
	switch {
	case failed == 0:
	case failed == 1 && len(g.messages) == 1:
		parts = append(parts, "failed")
	default:
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if preparing > 0 {
		parts = append(parts, fmt.Sprintf("%d preparing", preparing))
	}
	if running > 0 {
		parts = append(parts, fmt.Sprintf("%d running", running))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%d tools in progress", len(g.messages))
	}
	return strings.Join(parts, " · ")
}

// syncActivityItems is the sole construction path for visible transcript items.
// The canonical messages are retained independently of grouping and expansion.
//
// Items are rederived only from the earliest affected position: the first
// canonical row whose identity moved, the earliest changed row, or the
// recent-round window whose visibility rules may shift. Retained items before
// that point are byte-identical to a complete rebuild, so a streamed token or a
// new tool row costs proportional work to the tail, not to the whole session.
// A nil changedIDs requests a complete rebuild (disclosure toggles, reflow).
func (r *Renderer) syncActivityItems(changedIDs []string) {
	r.plans.valid = false
	changed := make(map[string]bool, len(changedIDs))
	for _, id := range changedIDs {
		changed[id] = true
	}
	canonical := r.sync.Messages
	from := 0
	if changedIDs != nil && r.activityCanon != nil {
		from = r.firstActivityChange(canonical, changedIDs, changed)
	}
	if r.activityBatches == nil {
		r.activityBatches = make(map[string][]*conversation.ChatMessage)
	}
	// Parallel batches are parsed once per sync, here, before command
	// evidence and flattening read them.
	parsed := r.prepareParallelBatches(canonical[from:], changed)
	from = r.indexCommandEvidence(canonical, from, changed, parsed)
	if r.activityMessages == nil || from == 0 {
		r.activityMessages = make(map[string]*conversation.ChatMessage)
		r.activityParallel = make(map[string]bool)
		r.activityFlat, r.activityFlatStart = r.activityFlat[:0], r.activityFlatStart[:0]
		r.activityRoundFirst = make(map[string]int)
	}
	// Flatten parallel batches from the first affected canonical row.
	flatFrom := len(r.activityFlat)
	if from < len(r.activityFlatStart) {
		flatFrom = r.activityFlatStart[from]
	}
	for _, msg := range r.activityFlat[flatFrom:] {
		if r.activityMessages[msg.InternalID] == msg {
			delete(r.activityMessages, msg.InternalID)
			delete(r.activityParallel, msg.InternalID)
		}
	}
	messages := r.activityFlat[:flatFrom]
	starts := r.activityFlatStart[:min(from, len(r.activityFlatStart))]
	for _, msg := range canonical[from:] {
		starts = append(starts, len(messages))
		if msg.ToolName == "multi_tool_use.parallel" {
			batch, ok := r.activityBatches[msg.InternalID]
			if !ok || changed[msg.InternalID] && !parsed[msg.InternalID] {
				batch = parallelMessages(msg)
				r.activityBatches[msg.InternalID] = batch
			}
			if len(batch) > 0 {
				for _, child := range batch {
					child = r.projectCommandEvidence(child)
					if child == nil {
						continue
					}
					messages = append(messages, child)
					r.activityParallel[child.InternalID] = true
					r.activityMessages[child.InternalID] = child
					if changed[msg.InternalID] {
						changed[child.InternalID] = true
					}
				}
				continue
			}
		}
		if projected := r.projectCommandEvidence(msg); projected != nil {
			messages = append(messages, projected)
			r.activityMessages[projected.InternalID] = projected
		}
	}
	r.activityFlat, r.activityFlatStart = messages, starts
	r.prepareEligibility(messages[flatFrom:])
	flatFrom = r.invalidateRelatedPlanRows(messages, flatFrom, changed)
	// First flat index of each tool round. Prefix entries stay exact; an entry
	// at or after flatFrom is re-established on its first sight in this build.
	// A stale entry for a vanished round is only ever a conservative bound.
	seenRound := make(map[string]bool)
	for i := flatFrom; i < len(messages); i++ {
		msg := messages[i]
		if !r.activityStep(msg) {
			continue
		}
		id := activityRoundID(msg)
		if seenRound[id] {
			continue
		}
		seenRound[id] = true
		if first, ok := r.activityRoundFirst[id]; !ok || first >= flatFrom {
			r.activityRoundFirst[id] = i
		}
	}
	r.activityCanon = append(r.activityCanon[:0], canonical...)
	for id := range r.activityBatches {
		if r.sync.MsgByID[id] == nil {
			delete(r.activityBatches, id)
		}
	}
	r.pruneEligibility(r.activityMessages)
	r.search.moved(flatFrom, len(messages))
	r.deriveActivityItems(flatFrom, from, changed)
}

// deriveActivityItems rebuilds the visible items from the flat rows, starting
// at the item that holds flatFrom. from is the first changed canonical row; 0
// rebuilds everything.
func (r *Renderer) deriveActivityItems(flatFrom, from int, changed map[string]bool) {
	messages := r.activityFlat
	// Retain whole request rounds with both a round floor and a useful leaf
	// floor. Singleton requests must not reduce a long investigation to two
	// leaves; thinking and pending notes must not consume or reset that budget.
	recentRounds := make(map[string]bool)
	recentTools := 0
	recentStart := len(messages)
	for i, msg := range slices.Backward(messages) {
		if r.brief {
			break // the activity strip shows the work in progress
		}
		// A joined background outcome sits at its origin's place in the
		// activity, not at the turn boundary of its delivery.
		if msg.Role == conversation.RoleUser && !msg.PendingSteering && !r.activityEligibleCached(msg) {
			break
		}
		if !r.activityStep(msg) {
			continue
		}
		id := activityRoundID(msg)
		if !recentRounds[id] && len(recentRounds) >= 2 && recentTools >= 6 {
			break
		}
		recentRounds[id] = true
		recentTools++
		recentStart = i
	}
	// Recent-round visibility applies to every member of those rounds, even
	// one before the window, so the rebuild starts at the first row of every
	// round in the new or previous window.
	rebuild := min(flatFrom, recentStart, r.activityRecentStart)
	for id := range recentRounds {
		rebuild = min(rebuild, r.activityRoundFirst[id])
	}
	for id := range r.activityRecentRounds {
		if first, ok := r.activityRoundFirst[id]; ok {
			rebuild = min(rebuild, first)
		}
	}
	r.activityRecentStart, r.activityRecentRounds = recentStart, recentRounds
	if r.brief {
		rebuild = min(rebuild, r.moveFoldLimit())
	}
	keep := 0
	oldItems := r.vl.Items()
	if rebuild > 0 && from > 0 && len(r.activityItemStart) == len(oldItems) {
		// The item containing rebuild, then one more: a newly eligible row can
		// join the preceding run.
		keep = sort.SearchInts(r.activityItemStart, rebuild+1) - 2
		keep = max(0, min(keep, len(r.activityItemStart), r.vl.ItemCount()))
	}
	start := 0
	if keep > 0 {
		start = r.activityItemStart[keep]
	}
	if r.brief && start < r.foldLimit {
		// Finished work folds as a whole: begin where its stretch begins.
		start = stretchStart(messages, start)
		keep = sort.SearchInts(r.activityItemStart[:keep], start)
	}
	if r.activityParents == nil || keep == 0 {
		r.activityParents = make(map[string]string)
	} else {
		for _, item := range oldItems[keep:] {
			if group, ok := item.Data.(*activityGroup); ok {
				for _, member := range group.messages {
					delete(r.activityParents, member.InternalID)
				}
			}
		}
	}
	previous := make(map[string]*renderItem, max(0, len(oldItems)-keep))
	for i := keep; i < len(oldItems); i++ {
		previous[oldItems[i].ID] = &oldItems[i]
	}
	build := itemBuild{items: make([]renderItem, 0, max(0, len(oldItems)-keep)+1), starts: r.activityItemStart[:keep], previous: previous, changed: changed}
	if r.brief {
		r.deriveBriefItems(&build, start)
	}
	for i := start; i < len(messages) && !r.brief; {
		msg := messages[i]
		if r.activityInvisible(msg) {
			i++
			continue
		}
		if !r.activityEligibleCached(msg) {
			build.add(i, r.activityMessageItem(msg, previous, changed))
			i++
			continue
		}
		members, end := r.activityRun(i, len(messages))
		// A batch leaf starts in its tree, even before its siblings arrive.
		// Independent singleton calls retain their ordinary informative row. A
		// failure that the agent left behind does not: it folds as its group would.
		if len(members) == 1 && !r.activityParallel[msg.InternalID] && (recentRounds[activityRoundID(msg)] || !r.failedInActivity(msg) || r.standsApart(msg.InternalID)) {
			build.add(i, r.activityMessageItem(msg, previous, changed))
			i = end
			continue
		}
		build.add(i, r.activityGroupItem(members, nil, previous, changed))
		i = end
	}
	items := build.items
	r.activityItemStart = build.starts
	structure := keep+len(items) != len(oldItems)
	if !structure {
		for i := range items {
			if oldItems[keep+i].ID != items[i].ID {
				structure = true
				break
			}
		}
	}
	if structure {
		// Width-only lazy reflow estimates offscreen heights. A new pane must
		// have its actual height before scroll-to-bottom or pane hit testing.
		r.lazyWidthReflow = false
		r.vl.ReplaceFrom(keep, items)
		// A regrouping can replace rows without changing their count.
		r.exportStructureChanged = true
	} else {
		for i := range items {
			if items[i].Dirty {
				r.vl.UpdateItemAt(keep+i, items[i])
			}
		}
	}
	// Dormant group toggles cannot survive a split/removal and accidentally
	// expand a later, unrelated group that happens to start with the same ID.
	for id := range r.expanded {
		if strings.HasPrefix(id, "activity:") && !r.activityGroupPresent(id) {
			delete(r.expanded, id)
		}
	}
	for id := range r.frameSensitive {
		if r.activityMessages[id] == nil && !r.activityGroupPresent(id) {
			delete(r.frameSensitive, id)
		}
	}
}

// itemBuild collects rebuilt items with the flat row where each one starts.
type itemBuild struct {
	items    []renderItem
	starts   []int
	previous map[string]*renderItem
	changed  map[string]bool
}

func (b *itemBuild) add(start int, item renderItem) {
	b.items = append(b.items, item)
	b.starts = append(b.starts, start)
}

// activityRun is the activity that starts at flat row from and where it ends,
// before the first row below to that is none.
func (r *Renderer) activityRun(from, to int) (members []*conversation.ChatMessage, end int) {
	count := 0
	for end = from; end < to; end++ {
		if r.activityEligibleCached(r.activityFlat[end]) {
			count++
		} else if !r.activityInvisible(r.activityFlat[end]) {
			break
		}
	}
	members = make([]*conversation.ChatMessage, 0, count)
	for _, member := range r.activityFlat[from:end] {
		if r.activityEligibleCached(member) {
			members = append(members, member)
		}
	}
	return members, end
}

// activityGroupItem is the item of a run of activity. It keeps the rendered
// rows of the previous item while nothing in it changed. now is the call that
// the compact view names below its line, or nil.
func (r *Renderer) activityGroupItem(members []*conversation.ChatMessage, now *conversation.ChatMessage, previous map[string]*renderItem, changed map[string]bool) renderItem {
	group := newActivityGroup(members)
	group.now = now
	r.updateActivityVisibility(group)
	for _, member := range members {
		r.activityParents[member.InternalID] = group.id
	}
	item := renderItem{ID: group.id, Height: 2, Dirty: true}
	if old, ok := previous[group.id]; ok {
		item = *old
	}
	if old, ok := item.Data.(*activityGroup); ok {
		group.leafRows = old.leafRows
		group.paneIDs = old.paneIDs
		if old.active != group.active || (old.now == nil) != (now == nil) || now != nil && old.now.InternalID != now.InternalID || len(old.messages) != len(group.messages) || len(old.visible) != len(group.visible) {
			item.Dirty = true
		} else {
			for j, member := range group.messages {
				if old.messages[j].InternalID != member.InternalID {
					item.Dirty = true
					break
				}
			}
			for j, member := range group.visible {
				if old.visible[j].InternalID != member.InternalID {
					item.Dirty = true
					break
				}
			}
		}
	}
	item.Data = group
	if item.Rendered == nil || item.Height < 1 {
		item.Dirty = true
	}
	for _, member := range group.messages {
		if changed[member.InternalID] {
			item.Dirty = true
		}
	}
	return item
}

func (r *Renderer) activityGroupPresent(id string) bool {
	index, ok := r.vl.byID[id]
	if !ok {
		return false
	}
	_, group := r.vl.Item(index).Data.(*activityGroup)
	return group
}

// firstActivityChange is the earliest canonical position whose projection may
// differ from the retained build: an identity moved or a changed row. Pointer
// comparison is a few nanoseconds per row and never decodes message bodies;
// changed rows are searched from the tail, where live updates land.
func (r *Renderer) firstActivityChange(canonical []*conversation.ChatMessage, changedIDs []string, changed map[string]bool) int {
	first := min(len(canonical), len(r.activityCanon))
	for i := range first {
		if canonical[i] != r.activityCanon[i] {
			first = i
			break
		}
	}
	if first == 0 {
		return 0
	}
	if len(changedIDs) > 8 {
		// Prepending or joining an archive can change thousands of IDs.
		// Check the retained prefix once instead of walking history for
		// every ID. A changed leaf invalidates its canonical batch.
		for i, message := range canonical[:first] {
			if changed[message.InternalID] || changed[message.ToolID] {
				return i
			}
			for _, child := range r.activityBatches[message.InternalID] {
				if changed[child.InternalID] {
					return i
				}
			}
		}
		return first
	}
	for _, id := range changedIDs {
		if msg := r.sync.MsgByID[id]; msg != nil {
			first = min(first, lastIndexOf(canonical, func(m *conversation.ChatMessage) bool { return m == msg }, first))
			continue
		}
		if !r.activityParallel[id] {
			continue
		}
		// A parallel leaf is rebuilt from its canonical batch row.
		first = min(first, lastIndexOf(canonical, func(m *conversation.ChatMessage) bool {
			if m.ToolName != "multi_tool_use.parallel" {
				return false
			}
			for _, child := range r.activityBatches[m.InternalID] {
				if child.InternalID == id {
					return true
				}
			}
			return false
		}, first))
	}
	return first
}

// lastIndexOf returns the last index matching match, or fallback when none does.
func lastIndexOf(canonical []*conversation.ChatMessage, match func(*conversation.ChatMessage) bool, fallback int) int {
	for i, c := range slices.Backward(canonical) {
		if match(c) {
			return i
		}
	}
	return fallback
}

func activityRoundID(msg *conversation.ChatMessage) string {
	if msg.ToolRoundID != "" {
		return msg.ToolRoundID
	}
	if msg.ToolID != "" {
		return msg.ToolID
	}
	return msg.InternalID
}

func (r *Renderer) activityMessageItem(msg *conversation.ChatMessage, previous map[string]*renderItem, changed map[string]bool) renderItem {
	if old, ok := previous[msg.InternalID]; ok {
		item := *old
		item.Data = msg
		if changed[msg.InternalID] || msg.CachedLines == nil {
			item.Dirty = true
		}
		return item
	}
	return renderItem{ID: msg.InternalID, Data: msg, Height: 2, Dirty: true}
}

func activityCommand(msg *conversation.ChatMessage) bool {
	return (msg.ToolName == "exec_command" || msg.ToolName == "execute_command" || msg.ToolName == "async_execute_command") && msg.ToolCommand != ""
}

// Disclosure only changes membership inside one retained tree. It must not
// re-flatten or reclassify the rest of a dense conversation.
func (r *Renderer) updateActivityVisibility(group *activityGroup) {
	group.visible = group.visible[:0]
	if r.brief {
		group.summary = r.workSummary(group.messages)
		for _, member := range group.messages {
			if r.expanded[group.id] || r.expanded[member.InternalID] || r.standsApart(member.InternalID) {
				group.visible = append(group.visible, member)
			}
		}
		return
	}
	failed := 0
	for _, member := range group.messages {
		if r.failedInActivity(member) {
			failed++
		}
		if r.standsApart(member.InternalID) || r.expanded[group.id] || r.expanded[member.InternalID] || activityRunning(member) || r.activityStep(member) && r.activityRecentRounds[activityRoundID(member)] {
			group.visible = append(group.visible, member)
		}
	}
	group.label = group.title(failed)
	if hidden := len(group.messages) - len(group.visible); hidden > 0 && len(group.messages) > 1 {
		group.label += fmt.Sprintf(" · %d hidden", hidden)
	}
}

func (r *Renderer) renderActivity(item *renderItem, group *activityGroup, width int) []string {
	if r.brief {
		return r.renderBriefActivity(item, group, width)
	}
	_, innerW := r.availableMessageWidths()
	label := group.label
	marker := "● "
	if group.active {
		marker = ui.ActivityDot(r.spinFrame) + " "
	}
	band := group.paneBackground && r.expanded[group.id]
	chevron := disclosureSuffix(r.Tokens(), r.expanded[group.id])
	rows := 4 + len(group.visible) // most calls are one row
	lines := append(make([]string, 0, rows), "")
	native := append(make([]PaintLine, 0, rows), buildPlainBodyLine(""))
	for i, text := range rendering.WordWrap(label+chevron, max(1, innerW-4)) {
		prefix := []RowSpan{{Text: "│   ", Role: ui.ColorBorder}}
		if i == 0 {
			prefix = []RowSpan{{Text: "│ ", Role: ui.ColorBorder}, {Text: marker, Role: ui.ColorAccent2}}
		}
		pl := PaintLine{Spans: append(prefix, RowSpan{Text: text, Role: ui.ColorMuted}), PaneBackground: band}
		lines = append(lines, pl.PlainText())
		native = append(native, pl)
	}
	group.leafRows = make(map[int]string)
	// Membership is source/disclosure-derived, never rescanned on animation ticks.
	visible := group.visible
	active, pending := group.active, false
	var paneMap []PaneLineInfo
	var paneIDs []string
	for i, msg := range visible {
		var leaf []PaintLine
		var pane []SubPaneLine
		if msg.SubPaneID != "" && r.subPaneContentFn != nil {
			pane = r.renderPaneLines(msg, width)
			paneIDs = append(paneIDs, msg.SubPaneID)
			if paneMap == nil {
				paneMap = make([]PaneLineInfo, len(lines))
			}
			leaf = make([]PaintLine, 0, len(pane))
			for _, row := range pane {
				leaf = append(leaf, r.nativePaneLine(row))
				active = active || row.FrameSensitive
				pending = pending || row.Pending
			}
		} else {
			ctx := r.buildRenderContext(msg)
			ctx.innerW = max(1, innerW-4)
			ctx.contentWidth = max(1, ctx.innerW-4)
			ctx.disclosure = r.disclosureState(msg)
			leaf = renderMessageContent(*msg, ctx, true).native
		}
		for j, row := range leaf {
			if paneMap != nil {
				var info PaneLineInfo
				if pane != nil {
					info = pane[j].PaneInfo
				}
				paneMap = append(paneMap, info)
			}
			branch := "│  │  "
			if i == len(visible)-1 {
				branch = "│     "
			}
			if j == 0 {
				branch = "│  ├─ "
				if i == len(visible)-1 {
					branch = "│  └─ "
				}
			}
			if pane != nil && j > 0 {
				// Body columns are pane-local. Only the header has tree chrome;
				// selection and copy see the same columns as a standalone pane.
				lines = append(lines, row.PlainText())
				native = append(native, row)
				continue
			}
			spans := make([]RowSpan, 0, len(row.Spans)+1)
			if len(row.Spans) > 0 && strings.HasPrefix(row.Spans[0].Text, "│ ") {
				spans = append(spans, row.Spans...)
				spans[0].Text = branch + strings.TrimPrefix(spans[0].Text, "│ ")
			} else {
				spans = append(append(spans, RowSpan{Text: branch, Role: ui.ColorBorder}), row.Spans...)
			}
			pl := row
			pl.Spans, pl.PaneBackground = spans, row.PaneBackground || band
			if (pane == nil || j == 0) && r.hasDisclosure(msg) {
				group.leafRows[len(lines)] = msg.InternalID
			}
			lines = append(lines, pl.PlainText())
			native = append(native, pl)
		}
	}
	group.paneIDs = paneIDs
	item.Native, item.PaneLines = native, paneMap
	r.setFrameSensitive(group.id, active)
	r.setPending(group.id, pending)
	return lines
}
