package chatprojection

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"crude/tui/rendering"
	"crude/tui/tools"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/toolresult"
)

// workKind is what a call does for the person. The order is its place in a
// summary: what changed first, then what ran, then what was only read.
type workKind uint8

const (
	workEdit workKind = iota
	workRun
	workRead
	workSearch
	workWeb
	workSpeech
	workMCP
	workAgent
	workMessage
	workOther
	workPlan // from here on named only when nothing else is
	workMemory
	workCheck // looks at work that runs elsewhere
	workThought
	workKinds
)

var workIcons = [workKinds]ui.ActionIcon{
	workEdit:    {Text: "●", Nerd: "\uf040"},
	workRun:     {Text: "●", Nerd: "\U000f018d"},
	workRead:    {Text: "●", Nerd: ui.OpenFileIcon.Nerd},
	workSearch:  {Text: "●", Nerd: "\uf002"},
	workWeb:     {Text: "●", Nerd: "\uf0ac"},
	workSpeech:  {Text: "●", Nerd: "\uf028"},
	workMCP:     {Text: "●", Nerd: ui.MCPIcon.Nerd},
	workAgent:   {Text: "●", Nerd: ui.AgentIcon.Nerd},
	workMessage: {Text: "●", Nerd: "\uf075"},
	workOther:   {Text: "●", Nerd: "\uf0ad"},
	workPlan:    {Text: "●", Nerd: ui.PlanIcon.Nerd},
	workMemory:  {Text: "●", Nerd: ui.MemoryIcon.Nerd},
	workCheck:   {Text: "●", Nerd: "\uf017"},
	workThought: {Text: "●", Nerd: ui.ReasoningIcon.Nerd},
}

// Every line of work starts with the same quiet dot, so the texts of the agent
// stand out. Only the calls in an opened line have the icon of their kind.
const (
	workDot       = "● "
	workDotWidth  = 2
	workIndent    = "  "
	workNowBranch = workIndent + "└ "
)

// longStepSeconds is when a running call says how long it takes.
const longStepSeconds = 3

func workKindOf(msg *conversation.ChatMessage) workKind {
	switch {
	case msg.Role == conversation.RoleThinking:
		return workThought
	case isCommandOutcome(msg):
		return workCheck
	case msg.Role == conversation.RoleUser:
		return workMessage
	}
	switch msg.ToolName {
	case "apply_patch", "edit_file", "write_file", "delete_file", "move_file", "copy_file":
		return workEdit
	case "exec_command", "execute_command", "async_execute_command":
		return workRun
	case "read_file", "artifact_read", "mcp_read_resource":
		return workRead
	case "grep_files", "glob_files", "list_directory", "lsp", "crude_commands", "capability_search":
		return workSearch
	case "web_search", "web_fetch", "arxiv_search":
		return workWeb
	case "generate_speech":
		return workSpeech
	case "agent_start", "agent_control", "agent_configure", "agent_update_claims":
		return workAgent
	case "agent_send", "agent_respond", "publish_report":
		return workMessage
	case "update_plan", "get_plan", "create_goal", "update_goal", "get_goal":
		return workPlan
	case "remember", "recall_memory", "update_memory", "forget_memory", "memory_feedback", "search_history":
		return workMemory
	case "write_stdin", "kill_async_command", "check_async_command", "read_async_output", "wait", "agent_list", "agent_inspect", "agent_wait", "board_read":
		return workCheck
	}
	if tools.IsMCPTool(msg.ToolName) {
		return workMCP
	}
	return workOther
}

// workSummary says what a run of work did, from the facts of its calls.
type workSummary struct {
	parts                   []workPart
	failed, stopped, denied int
	worked                  time.Duration // of a finished turn; 0 for other work
}

// workPart is one kind of work: full is its phrase, with the name of the only
// file or command, and short the phrase with a count, for a narrow row or a
// sentence with more in it.
type workPart struct {
	kind           workKind
	tried          bool // no call of this kind had an effect
	full, short    string
	added, removed int
}

func (s workSummary) equal(other workSummary) bool {
	return s.failed == other.failed && s.stopped == other.stopped && s.denied == other.denied && s.worked == other.worked && slices.Equal(s.parts, other.parts)
}

// workCount collects the calls of one kind.
type workCount struct {
	calls          int
	name           string          // of the only file, command or agent
	names          map[string]bool // set from the second name on
	last           *conversation.ChatMessage
	added, removed int
	thought        time.Duration
}

func (c *workCount) add(msg *conversation.ChatMessage, name string) {
	c.calls++
	c.last = msg
	c.added += msg.ToolLivedAdded
	c.removed += msg.ToolLivedRemoved
	c.thought += msg.ThinkingDuration
	switch {
	case c.calls == 1:
		c.name = name
	case c.names != nil:
		c.names[name] = true
	case name != c.name:
		c.names = map[string]bool{c.name: true, name: true}
	}
}

// distinct is the number of different files, or of calls without a name.
func (c *workCount) distinct() int {
	switch {
	case c.names != nil:
		return len(c.names)
	case c.name != "":
		return 1
	}
	return c.calls
}

// withoutEffect reports a call that changed and ran nothing: the person or a
// rule refused it, it never started, or its edit failed.
func withoutEffect(msg *conversation.ChatMessage, outcome workOutcome) bool {
	switch msg.ToolOutcome.State {
	case toolresult.Denied, toolresult.NotRun:
		return true
	}
	return outcome != workDone && failedWithoutEffect(msg)
}

// workSummary counts settled work by kind. It never says that a call did
// something when the call had no effect.
func (r *Renderer) workSummary(messages []*conversation.ChatMessage) workSummary {
	var counts [workKinds]workCount
	var tried [workKinds]int
	var out workSummary
	for _, msg := range messages {
		if !r.activityEligibleCached(msg) || activityRunning(msg) {
			continue
		}
		outcome := r.eligibility[msg].outcome
		switch {
		case msg.ToolOutcome.State == toolresult.Denied:
			out.denied++
		case outcome == workFailed:
			out.failed++
		case outcome == workStopped:
			out.stopped++
		}
		kind := workKindOf(msg)
		if withoutEffect(msg, outcome) {
			tried[kind]++
			continue
		}
		counts[kind].add(msg, workName(kind, msg))
	}
	for kind := range workKinds {
		count := &counts[kind]
		if n := tried[kind]; count.calls == 0 && n > 0 {
			text := "Tried " + countOf(n, "call", "calls")
			switch kind {
			case workEdit:
				text = "Tried " + countOf(n, "edit", "edits")
			case workRun:
				text = "Tried " + countOf(n, "command", "commands")
			}
			out.parts = append(out.parts, workPart{kind: kind, tried: true, full: text, short: text})
			continue
		}
		if count.calls == 0 || kind >= workPlan && len(out.parts) > 0 {
			continue // the agent's own bookkeeping
		}
		part := workPart{kind: kind, added: count.added, removed: count.removed}
		part.full, part.short = r.workPhrase(kind, count)
		out.parts = append(out.parts, part)
	}
	return out
}

// workName is the file or the command of a call, as its arguments name it.
func workName(kind workKind, msg *conversation.ChatMessage) string {
	name := msg.ToolArgs
	switch kind {
	case workRun:
		if msg.ToolCommand != "" {
			name = msg.ToolCommand
		}
	case workEdit, workRead:
		name, _, _ = strings.Cut(name, " line ")
		name, _, _ = strings.Cut(name, " (first ")
	case workMCP:
		name = tools.CapabilityToolLabel(msg.ToolName)
	default:
		return ""
	}
	name, _, _ = strings.Cut(strings.TrimSpace(name), "\n")
	if strings.HasPrefix(name, "{") || strings.HasPrefix(name, "[") {
		return "" // never show an argument envelope
	}
	return rendering.SanitizeForTerminal(name)
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func times(n int) string {
	if n == 1 {
		return ""
	}
	return fmt.Sprintf(" %d times", n)
}

// workPhrase is the full and the short text of one kind of work.
func (r *Renderer) workPhrase(kind workKind, c *workCount) (full, short string) {
	n := c.calls
	same := func(text string) (string, string) { return text, text }
	switch kind {
	case workEdit:
		files := c.distinct()
		short = "Edited " + countOf(files, "file", "files")
		if files == 1 && c.name != "" {
			return editVerb(c) + " " + r.fileLabels().File(c.name), short
		}
		return short, short
	case workRun:
		short = "Ran " + countOf(n, "command", "commands")
		if n == 1 && c.name != "" {
			return "Ran " + c.name, short
		}
		return short, short
	case workRead:
		files := c.distinct()
		short = "Read " + countOf(files, "file", "files")
		if files == 1 && c.name != "" && c.last.ToolName == "read_file" {
			return "Read " + r.fileLabels().File(c.name), short
		}
		return short, short
	case workSearch:
		return same("Searched" + times(n))
	case workWeb:
		return same("Searched the web" + times(n))
	case workSpeech:
		return same("Made " + countOf(n, "voice clip", "voice clips"))
	case workMCP:
		short = "Made " + countOf(n, "MCP call", "MCP calls")
		if n == 1 {
			return "Used " + c.name, short
		}
		return short, short
	case workAgent:
		return same("Directed agents" + times(n))
	case workMessage:
		return same("Exchanged " + countOf(n, "agent message", "agent messages"))
	case workPlan:
		return same("Updated the plan")
	case workMemory:
		return same("Used memory")
	case workCheck:
		return same("Checked progress" + times(n))
	case workThought:
		if d := rendering.FormatThinkingDuration(c.thought); d != "" {
			return "Thought for " + d, "Thought"
		}
		return same("Thought")
	}
	return same("Used " + countOf(n, "tool", "tools"))
}

func editVerb(c *workCount) string {
	if c.calls == 1 {
		switch c.last.ToolName {
		case "delete_file":
			return "Deleted"
		case "move_file":
			return "Moved"
		case "copy_file":
			return "Copied"
		}
	}
	return "Edited"
}

func (r *Renderer) fileLabels() ui.FileLabels {
	return ui.FileLabels{Paths: r.projectPaths, Tokens: r.Tokens()}
}

// spans is the summary as one sentence of at most width cells: "Edited server.go
// +16 -4, ran 2 commands, read 2 files". A narrow row drops the name of the file,
// then the least important kinds. A finished turn says how long it took and what
// it changed; the rest is in the line that opens.
func (s workSummary) spans(width int) []RowSpan {
	parts, lead := s.parts, ""
	var end []RowSpan
	if s.worked > 0 {
		lead = "Worked for " + rendering.FormatThinkingDuration(s.worked)
		parts = parts[:0:0]
		if len(s.parts) > 0 && s.parts[0].kind == workEdit && !s.parts[0].tried {
			parts = s.parts[:1]
		}
	} else {
		// The agent went on after it. Only the call itself is red.
		if s.failed > 0 {
			end = append(end, RowSpan{Text: fmt.Sprintf(" · %d failed", s.failed), Role: ui.ColorMuted})
		}
		if s.denied > 0 {
			end = append(end, RowSpan{Text: fmt.Sprintf(" · %d denied", s.denied), Role: ui.ColorMuted})
		}
		if s.stopped > 0 {
			end = append(end, RowSpan{Text: fmt.Sprintf(" · %d stopped", s.stopped), Role: ui.ColorMuted})
		}
	}
	build := func(named bool, kinds int) []RowSpan {
		spans := make([]RowSpan, 0, 2*kinds+len(end)+4)
		say := func(text string) {
			if len(spans) > 0 {
				spans = append(spans, RowSpan{Text: ", ", Role: ui.ColorMuted})
				text = strings.ToLower(text[:1]) + text[1:] // the phrases of workPhrase start with an English word
			}
			spans = append(spans, RowSpan{Text: text, Role: ui.ColorActivityText})
		}
		if lead != "" {
			say(lead)
		}
		for _, part := range parts[:kinds] {
			text := part.short
			// A command is as long as it likes: it has its name only alone.
			if named && (part.kind == workEdit || len(parts) == 1) {
				text = part.full
			}
			say(text)
			spans = append(spans, changeCounts(part.added, part.removed)...)
		}
		if len(spans) == 0 {
			say("Work")
		}
		return append(spans, end...)
	}
	for _, named := range []bool{true, false} {
		if spans := build(named, len(parts)); spansWidth(spans) <= width || len(parts) == 1 && named && lead == "" {
			return spans // the row ends a single long name with an ellipsis
		}
	}
	for kinds := len(parts) - 1; kinds > 0; kinds-- {
		if spans := build(false, kinds); spansWidth(spans) <= width {
			return spans
		}
	}
	return build(false, 0)
}

// changeCounts are the lines a change added and removed, in the colors of a
// diff.
func changeCounts(added, removed int) []RowSpan {
	var spans []RowSpan
	if added > 0 {
		spans = append(spans, RowSpan{Text: " +" + rendering.FormatCount(added), Role: ui.ColorDiffAddition})
	}
	if removed > 0 {
		spans = append(spans, RowSpan{Text: " -" + rendering.FormatCount(removed), Role: ui.ColorDiffDeletion})
	}
	return spans
}

// iconColumn is the width of an icon and its space: text starts after it, and
// opened rows are indented by it. A Nerd Font icon can be two cells wide.
func iconColumn(nerd bool) int {
	if nerd {
		return 3
	}
	return 2
}

// iconSpan is the icon of a line of work, padded to its column.
func iconSpan(icon ui.ActionIcon, nerd bool, role ui.SemanticColor) RowSpan {
	return paddedIcon(icon.ForFont(nerd), iconColumn(nerd), role)
}

func paddedIcon(icon string, column int, role ui.SemanticColor) RowSpan {
	return RowSpan{Text: icon + strings.Repeat(" ", max(1, column-rendering.VisibleWidth(icon))), Role: role}
}

// briefLine puts spans between their icon and the chevron on one row.
func briefLine(icon RowSpan, spans []RowSpan, chevron string, width int) PaintLine {
	room := max(0, width-rendering.VisibleWidth(icon.Text)-rendering.VisibleWidth(chevron))
	body := PaintLine{Spans: spans}
	if body.VisibleWidth() > room {
		body = TruncatePaintLine(body, max(0, room-1))
		body.Spans = append(slices.Clip(body.Spans), RowSpan{Text: "…", Role: ui.ColorMuted})
	}
	line := PaintLine{Spans: make([]RowSpan, 0, len(body.Spans)+2)}
	line.Spans = append(line.Spans, icon)
	line.Spans = append(line.Spans, body.Spans...)
	line.Spans = append(line.Spans, RowSpan{Text: chevron, Role: ui.ColorMuted})
	return line
}

// summaryLine is the line of a run of work or of a finished turn.
func (r *Renderer) summaryLine(s workSummary, open, active bool) PaintLine {
	_, innerW := r.availableMessageWidths()
	chevron := disclosureSuffix(r.Tokens(), open)
	room := innerW - workDotWidth - rendering.VisibleWidth(chevron)
	return briefLine(dotSpan(active, r.spinFrame, ui.ColorMuted), s.spans(room), chevron, innerW)
}

// dotSpan is the dot of a line of work. It blinks in the accent while a call
// runs.
func dotSpan(active bool, frame int, role ui.SemanticColor) RowSpan {
	if active {
		return paddedIcon(ui.ActivityDot(frame), workDotWidth, ui.ColorAccent2)
	}
	return RowSpan{Text: workDot, Role: role}
}

// nowSpans says what a call does, or did, how long it runs and how many others
// run beside it, on one row of width cells.
func (r *Renderer) nowSpans(msg *conversation.ChatMessage, others, width int) []RowSpan {
	title, active := briefTitle(*msg, renderContext{phase: r.phase, projectPaths: r.projectPaths, tokens: r.Tokens()})
	title.Metadata = ""
	var end []RowSpan
	if active {
		if seconds := r.spinFrame/1000 - int(msg.ToolStartTime.Unix()); !msg.ToolStartTime.IsZero() && seconds >= longStepSeconds {
			end = append(end, RowSpan{Text: " · " + rendering.FormatThinkingDuration(time.Duration(seconds)*time.Second), Role: ui.ColorMuted})
		}
		if others > 0 {
			end = append(end, RowSpan{Text: fmt.Sprintf(" · %d more", others), Role: ui.ColorMuted})
		}
	}
	spans := titleSpans(title, workKindOf(msg), width-spansWidth(end))
	if !active {
		for i := range spans {
			spans[i].Role = ui.ColorMuted // it is over
		}
	}
	return append(spans, end...)
}

// liveLines are the rows of closed work at the end of the chat: what was done,
// and below it the call that runs or just ended. Before the first call has
// ended, that call is the line.
func (r *Renderer) liveLines(group *activityGroup) []PaintLine {
	_, innerW := r.availableMessageWidths()
	running := 0
	for _, msg := range group.messages {
		if activityRunning(msg) {
			running++
		}
	}
	chevron := disclosureSuffix(r.Tokens(), false)
	if len(group.summary.parts) == 0 {
		room := innerW - workDotWidth - rendering.VisibleWidth(chevron)
		return []PaintLine{briefLine(dotSpan(running > 0, r.spinFrame, ui.ColorMuted), r.nowSpans(group.now, running-1, room), chevron, innerW)}
	}
	branch := RowSpan{Text: workNowBranch, Role: ui.ColorMuted}
	room := innerW - rendering.VisibleWidth(branch.Text)
	return []PaintLine{r.summaryLine(group.summary, false, running > 0), briefLine(branch, r.nowSpans(group.now, running-1, room), "", innerW)}
}

func (r *Renderer) renderTurnFold(item *renderItem, fold *turnFold) []string {
	line := r.summaryLine(fold.summary, r.expanded[fold.id], false)
	item.Native = []PaintLine{buildPlainBodyLine(""), line}
	return []string{"", line.PlainText()}
}

// renderBriefActivity paints a run of work: its line, then the calls that are
// open, each on a row of its own.
func (r *Renderer) renderBriefActivity(item *renderItem, group *activityGroup, width int) []string {
	_, innerW := r.availableMessageWidths()
	var heads []PaintLine
	if group.now != nil && !r.expanded[group.id] {
		heads = r.liveLines(group)
	} else {
		heads = []PaintLine{r.summaryLine(group.summary, r.expanded[group.id], group.active)}
	}
	rows := 1 + len(heads) + len(group.visible)
	lines, native := append(make([]string, 0, rows), ""), append(make([]PaintLine, 0, rows), buildPlainBodyLine(""))
	for _, head := range heads {
		lines, native = append(lines, head.PlainText()), append(native, head)
	}
	group.leafRows = make(map[int]string)
	var paneMap []PaneLineInfo
	var paneIDs []string
	active, pending := group.active, false
	column := workDotWidth
	indent := RowSpan{Text: workIndent, Role: ui.ColorMuted}
	// space gives the finger a second row for the call above it.
	space := func(id string) {
		if !r.phone {
			return
		}
		if id != "" {
			group.leafRows[len(lines)] = id
		}
		lines, native = append(lines, ""), append(native, buildPlainBodyLine(""))
		if paneMap != nil {
			paneMap = append(paneMap, PaneLineInfo{})
		}
	}
	if len(group.visible) > 0 {
		space("")
	}
	for i, msg := range group.visible {
		if i > 0 {
			space(group.visible[i-1].InternalID)
		}
		if msg.SubPaneID != "" && r.subPaneContentFn != nil {
			// An opened thought: its body columns belong to its pane.
			paneIDs = append(paneIDs, msg.SubPaneID)
			for len(paneMap) < len(lines) {
				paneMap = append(paneMap, PaneLineInfo{})
			}
			for i, row := range r.renderPaneLines(msg, width) {
				if i == 0 {
					group.leafRows[len(lines)] = msg.InternalID
				}
				line := r.nativePaneLine(row)
				lines, native, paneMap = append(lines, line.PlainText()), append(native, line), append(paneMap, row.PaneInfo)
				active, pending = active || row.FrameSensitive, pending || row.Pending
			}
			continue
		}
		ctx := r.buildRenderContext(msg)
		ctx.briefLeaf = true
		ctx.innerW = max(1, innerW-column)
		ctx.contentWidth = max(1, ctx.innerW-toolBodyGutterWidth)
		if r.phone {
			ctx.outdent = column // no columns to spare: a body starts at the margin
		}
		rows := renderMessageContent(*msg, ctx, true)
		active = active || rows.frameSensitive
		for k, line := range rows.native {
			if ctx.outdent == 0 || k < rows.titleRows {
				line.Spans = append([]RowSpan{indent}, line.Spans...)
				line.prose = line.prose.shifted(column)
			}
			group.leafRows[len(lines)] = msg.InternalID
			lines, native = append(lines, line.PlainText()), append(native, line)
			if paneMap != nil {
				paneMap = append(paneMap, PaneLineInfo{})
			}
		}
	}
	group.paneIDs = paneIDs
	item.Native, item.PaneLines = native, paneMap
	r.setFrameSensitive(group.id, active)
	r.setPending(group.id, pending)
	return lines
}

// renderBriefWork paints one call: its dot, or its icon below an opened line, and
// its title on one row, then its full body when it is open.
func renderBriefWork(msg conversation.ChatMessage, ctx renderContext) messageLines {
	open := ctx.disclosure == DisclosureExpanded
	title, active := briefTitle(msg, ctx)
	kind := workKindOf(&msg)
	role := ui.ColorMuted
	if title.Failed {
		role = ui.ColorError
	} else if title.Warning {
		role = ui.ColorWarning
	}
	icon, column := dotSpan(active, ctx.spinFrame, role), workDotWidth
	if nerd := ctx.tokens.NerdFont(); ctx.briefLeaf {
		column = iconColumn(nerd)
		if icon = iconSpan(workIcons[kind], nerd, role); active {
			icon = paddedIcon(ui.ActivityDot(ctx.spinFrame), column, ui.ColorAccent2)
		}
	}
	var counts []RowSpan
	if kind == workEdit && !title.Failed {
		title.Metadata, counts = "", changeCounts(msg.ToolLivedAdded, msg.ToolLivedRemoved)
	}
	chevron := disclosureSuffix(ctx.tokens, open)
	room := ctx.innerW - column - rendering.VisibleWidth(chevron) - spansWidth(counts)
	line := briefLine(icon, append(titleSpans(title, kind, room), counts...), chevron, ctx.innerW)
	out := messageLines{lines: []string{line.PlainText()}, native: []PaintLine{line}, titleRows: 1, frameSensitive: active}
	if !open {
		return out
	}
	ctx.brief, ctx.briefLeaf = false, false
	ctx.innerW += ctx.outdent
	ctx.contentWidth = max(1, ctx.innerW-toolBodyGutterWidth)
	full := renderMessageContent(msg, ctx, true)
	out.frameSensitive = out.frameSensitive || full.frameSensitive
	out.syntaxPending = full.syntaxPending
	for _, row := range full.native[min(full.titleRows, len(full.native)):] {
		row.PaneBackground = false
		out.lines, out.native = append(out.lines, row.PlainText()), append(out.native, row)
	}
	return out
}

// briefTitle names one call and reports whether it runs.
func briefTitle(msg conversation.ChatMessage, ctx renderContext) (tools.ToolTitle, bool) {
	switch {
	case msg.Role == conversation.RoleThinking:
		title := tools.ToolTitle{Action: "Thought"}
		if d := rendering.FormatThinkingDuration(msg.ThinkingDuration); d != "" {
			title.Action += " for " + d
		}
		if msg.ThinkingInterrupted {
			title.Action, title.Warning = "Thought interrupted", true
		}
		return title, false
	case isCommandOutcome(&msg):
		title, _ := commandOutcomeTitle(msg)
		return title, false
	case msg.Role == conversation.RoleUser:
		sender := msg.Collaboration.SenderName
		if sender == "" {
			sender = msg.Collaboration.SenderID
		}
		return tools.ToolTitle{Action: collaborationMessageLabel(msg.Collaboration.Kind) + " from " + sender}, false
	}
	if msg.ToolDuration < time.Second {
		msg.ToolDuration = 0 // a fast call has nothing to say about time
	}
	msg, phase, result, ok := toolTitleState(msg, ctx.phase)
	title := tools.BuildToolTitle(msg, phase)
	if ok {
		// The command says what ran. Byte counts and handles are in the row
		// that opens.
		title.Metadata = ""
		if title.Failed && result.ExitCode != nil {
			title.Metadata = fmt.Sprintf("exit %d", *result.ExitCode)
		}
		if msg.ToolDuration > 0 {
			title.Metadata = joinFacts(title.Metadata, rendering.FormatDuration(msg.ToolDuration))
		}
	}
	title.Operand = tools.ToolOperand(ui.FileLabels{Paths: ctx.projectPaths, Tokens: ctx.tokens}, &msg, title.Operand)
	return title, toolRowFrameSensitive(msg)
}

// titleSpans fits a title in width cells. The operand gives way to a short
// result: a path keeps both ends, other text its start. A long result that does
// not fit is left out, for the opened row has it; half of it says nothing.
func titleSpans(title tools.ToolTitle, kind workKind, width int) []RowSpan {
	actionRole := ui.ColorActivityText
	switch {
	case title.Failed:
		actionRole = ui.ColorError
	case title.Warning:
		actionRole = ui.ColorWarning
	}
	action := rendering.SanitizeForTerminal(title.Action)
	operand := rendering.SanitizeForTerminal(title.Operand)
	meta := rendering.SanitizeForTerminal(title.Metadata)
	if meta != "" {
		meta = " · " + meta
	}
	spans := append(make([]RowSpan, 0, 3), RowSpan{Text: action, Role: actionRole})
	left := width - rendering.VisibleWidth(action) - 1
	if operand != "" {
		if rendering.VisibleWidth(operand)+rendering.VisibleWidth(meta) > left && rendering.VisibleWidth(meta) > max(8, width/3) {
			meta = ""
		}
		if room := max(4, left-rendering.VisibleWidth(meta)); rendering.VisibleWidth(operand) > room {
			if kind == workEdit || kind == workRead {
				operand = rendering.TruncateMiddleVisual(operand, room, "…")
			} else {
				operand = rendering.TruncateVisual(operand, room, "…")
			}
		}
		spans = append(spans, RowSpan{Text: " " + operand, Role: ui.ColorToolOperand})
	}
	if meta != "" {
		spans = append(spans, RowSpan{Text: meta, Role: ui.ColorMuted})
	}
	return spans
}

// authorBar marks the person's messages in the compact view.
const authorBar = "▎ "

// briefTime is the time of a message after its words.
func briefTime(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return "  " + strings.TrimPrefix(rendering.FormatTimeLabel(at), "today at ")
}

// markAuthored puts the bar before the person's words and the time after them.
// They replace the header row of the full view.
func (ml *messageLines) markAuthored(start, width int, at time.Time, actions ...RowSpan) {
	if !at.IsZero() || len(actions) > 0 {
		ml.appendInputLabel(start, width, briefTime(at), actions...)
	}
	shift := rendering.VisibleWidth(authorBar)
	for i := start; i < len(ml.native); i++ {
		line := &ml.native[i]
		line.prose = line.prose.shifted(shift)
		if line.picture != nil {
			picture := *line.picture
			picture.x += shift
			line.picture = &picture
		}
		line.Spans = append([]RowSpan{{Text: authorBar, Role: ui.ColorAccent}}, line.Spans...)
	}
}
