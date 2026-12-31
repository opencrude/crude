package chatprojection

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/theme"
	"crude/tui/tools"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/reasoning"
)

// messageLines is one render pass producing parallel plain-text lines and
// native rows; lines is the plain-text mirror for selection/copy.
type messageLines struct {
	lines          []string
	native         []PaintLine
	frameSensitive bool
	syntaxPending  bool
	// titleRows counts the leading rows that name the row; the compact view
	// paints its own title above the rest.
	titleRows int
	// actionsLast puts the actions of a message at the end of their row.
	actionsLast bool
}

// withCursor places the streaming caret right after the last streamed text,
// like a typing caret after the last character. Rendered rows are padded to
// the block width and may end in chrome (an open code fence's Copy row, a
// blank spacer). The caret takes the first padding cell after the last source
// span of the last row with source text; appending it after the padding left
// it at the far edge of the row. Rows without source text keep the old place.
func (ml messageLines) withCursor(cursorIdx, spinFrame int, activeTyping bool) messageLines {
	if cursorIdx < 0 || cursorIdx >= len(ml.lines) {
		return ml
	}
	row, at := cursorIdx, len(ml.native[cursorIdx].Spans)
	for i := cursorIdx; i >= 0 && ml.native[i].SourceAware; i-- {
		if end := sourceTextEnd(ml.native[i]); end > 0 {
			row, at = i, end
			break
		}
	}
	out := ml
	out.frameSensitive = out.frameSensitive || !activeTyping
	out.native = append([]PaintLine(nil), ml.native...)
	out.native[row] = insertBlockCursor(ml.native[row], at, spinFrame, activeTyping)
	out.lines = append([]string(nil), ml.lines...)
	out.lines[row] = out.native[row].PlainText()
	return out
}

// sourceTextEnd returns the span index after the last span that shows source
// text, or 0 when the row has none.
func sourceTextEnd(pl PaintLine) int {
	for i, v := range slices.Backward(pl.Spans) {
		if span := v; span.Copy.Valid() && strings.TrimSpace(span.Text) != "" {
			return i + 1
		}
	}
	return 0
}

type renderContext struct {
	sourceMessage *conversation.ChatMessage // Canonical source; Content below is a paint-safe projection.
	th            *theme.Theme
	tokens        *ui.TokenSet
	contentWidth  int
	innerW        int
	width         int
	height        int
	chatHeight    int
	spinFrame     int
	activeTyping  bool
	username      string
	streaming     bool
	isLastMsg     bool
	phase         string
	mdRenderer    *rendering.MarkdownRenderer
	projectPaths  *rendering.ProjectPaths
	// pictures prepares the images that a message names; notePictures
	// records the message, so it renders again when its pictures change.
	pictures      PictureSource
	notePictures  func(id string, state pictureMessage)
	pictureLayout *markdownlive.ReadLayout
	// disclosure is the resolved expand/collapse mode for this message
	// (see disclosure.go). Deterministic defaults keep live and hydrated
	// sessions rendering the same shape.
	disclosure DisclosureState
	// thinkingBodyOnly is set for promoted PaneThinking content. The parent
	// pane renders Thinking/Thought chrome and owns disclosure.
	thinkingBodyOnly bool
	// planSuperseded hides repeated plan snapshots by default while preserving
	// each tool's preparing/doing/done title and expandable content.
	planSuperseded bool
	// brief paints the compact view (brief_render.go). A body that opens
	// under an indented title starts outdent columns before the title.
	brief          bool
	outdent        int
	actions        messageActions
	streamBody     *streamBodyCache
	markdownReflow *markdownReflowCache
	// thought is the renderer's retained body of its active thought; nil
	// renders a completed thought at once (see thoughtBody).
	thought       *thoughtBody
	thoughtBudget time.Duration
	thoughtClock  func() time.Time
	// thoughtView is where the reader looks in the thought, so waiting
	// blocks render there first.
	thoughtView thoughtView
}

// renderMarkdown renders a message body. A body that names images renders
// block by block with their pictures (MarkdownRows); any other body uses the
// paragraph reflow cache.
func (c renderContext) renderMarkdown(source, id string) ([]PaintLine, bool) {
	if c.mdRenderer == nil || !strings.Contains(source, "![") || plainMarkdown(source) {
		return c.markdownReflow.render(source, id, c.mdRenderer, c.contentWidth, c.tokens)
	}
	watch := &PictureWatch{Source: c.pictures, Layout: c.pictureLayout}
	var rows []PaintLine
	ok := true
	if c.pictures != nil {
		rows = MarkdownRows(c.mdRenderer, c.tokens, presentPlan(source, true), rendering.MarkdownLinks{}, watch, c.contentWidth)
	} else {
		rows, ok = c.markdownReflow.render(source, id, c.mdRenderer, c.contentWidth, c.tokens)
	}
	if c.notePictures != nil && id != "" {
		// Recorded without pictures too, so a source set later shows them.
		c.notePictures(id, pictureMessage{watch.Layout, watch.Pending})
	}
	return rows, ok
}

// thoughtRows returns the body rows of a reasoning message: a raw trace
// wrapped by lines when md is nil, otherwise its Markdown rendered with md.
func (c renderContext) thoughtRows(msg conversation.ChatMessage, md *rendering.MarkdownRenderer) messageLines {
	body, budget, clock := c.thought, c.thoughtBudget, c.thoughtClock
	if body == nil {
		body, budget = &thoughtBody{}, -1
	}
	if clock == nil {
		clock = time.Now
	}
	if md == nil {
		return body.rawBody(msg.InternalID, thinkingBody(msg.Content), c.contentWidth, msg.ThinkingActive, msg.ThinkingInterrupted)
	}
	return body.markdownBody(msg.InternalID, presentPlan(c.markdownContent(msg), true), md, c.tokens, c.contentWidth, budget, clock, c.thoughtView)
}

func (c renderContext) markdownContent(message conversation.ChatMessage) string {
	if c.sourceMessage != nil {
		return c.sourceMessage.Content
	}
	return message.Content
}

func renderUserMessage(msg conversation.ChatMessage, ctx renderContext, suppressHeader bool) messageLines {
	var ml messageLines
	referenceLabels := userReferenceLabels(msg.Content, msg.ReferenceLabels)
	header := buildUserHeader(ctx.username, rendering.FormatTimeLabel(msg.Time), ctx.innerW, suppressHeader, ctx.messageActions(msg)...)
	if !header.IsZero() {
		ml.lines = append(ml.lines, header.PlainText())
		ml.native = append(ml.native, header)
	}

	rawMessage := msg
	rawMessage.Content = ctx.markdownContent(msg)
	source, markers := attachmentSource(rawMessage)
	offsets := make(map[rune]attachmentCopyOffset)
	width := ctx.contentWidth
	if msg.PendingSteering {
		ctx.contentWidth = waitingBodyWidth(width, ctx.spinFrame)
	}
	body, isMarkdown := ctx.renderMarkdown(source, msg.InternalID)
	if !isMarkdown {
		body = plainSourceLines(source, ctx.contentWidth)
	}
	start := len(ml.native)
	for _, pl := range body {
		if len(markers) == 0 {
			pl = styleReferenceLabels(pl, referenceLabels)
		}
		pl = restoreAttachmentSpans(pl, msg.InternalID, markers, offsets)
		ml.native = append(ml.native, wrapPaintLine(pl, max(1, ctx.contentWidth))...)
	}
	if msg.PendingSteering {
		ml.markWaiting(start, width, ctx.spinFrame)
	} else if msg.LifecyclePhase == conversation.InputCancelled {
		ml.appendInputLabel(start, width, " · Cancelled")
	}
	if ctx.brief && !msg.PendingSteering {
		ml.actionsLast = ctx.actions.touch
		ml.markAuthored(start, width, msg.Time, ctx.messageActions(msg)...)
	}
	for _, line := range ml.native[start:] {
		ml.lines = append(ml.lines, line.PlainText())
	}
	return ml
}

func waitingBodyWidth(width, frame int) int {
	gutter := rendering.VisibleWidth("│ " + ui.ActivityDot(frame) + " ")
	if width <= gutter+1 {
		return max(1, width)
	}
	return width - gutter
}

// filled reports a row whose whole width has a background, such as the blank
// row that ends a code block. A label beside the message stays outside it.
func (pl PaintLine) filled() bool {
	return len(pl.Spans) > 0 && !slices.ContainsFunc(pl.Spans, func(span RowSpan) bool { return !span.BgSet && !span.BGSet })
}

// appendInputLabel decorates the rendered body, never its source or author header.
func (ml *messageLines) appendInputLabel(start, bodyWidth int, suffix string, actions ...RowSpan) {
	if len(ml.native) == start {
		ml.native = append(ml.native, PaintLine{})
	}
	last := &ml.native[len(ml.native)-1]
	// Markdown pads paragraphs to the document width. Only layout spaces
	// are available to the label, never authored text or picture cells.
	block := last.code || last.filled()
	if last.SourceAware && !block && last.picture == nil {
		for len(last.Spans) > 0 {
			span := last.Spans[len(last.Spans)-1]
			if span.Copy.Valid() || span.Action != nil || strings.Trim(span.Text, " ") != "" {
				break
			}
			last.Spans = last.Spans[:len(last.Spans)-1]
		}
	}
	label := append([]RowSpan{{Text: suffix, Role: ui.ColorMuted}}, actions...)
	// fill moves the actions to the end of a row that has used cells.
	fill := func(used int) {
		if free := bodyWidth - used - (PaintLine{Spans: label}).VisibleWidth(); ml.actionsLast && len(actions) > 0 && free > 0 {
			label[0].Text += strings.Repeat(" ", free)
		}
	}
	if used := last.VisibleWidth(); used+(PaintLine{Spans: label}).VisibleWidth() <= bodyWidth && last.picture == nil && !block {
		fill(used)
		last.Spans = append(slices.Clip(last.Spans), label...)
		if last.prose != nil {
			last.prose = last.prose.shifted(0)
			last.setBlockWidth(used)
		}
	} else {
		label[0].Text = strings.TrimSpace(suffix)
		fill(0)
		ml.native = append(ml.native, wrapPaintLine(PaintLine{SourceAware: true, Spans: label}, bodyWidth)...)
	}
}

// markWaiting keeps the rail outside Markdown, picture, link and attachment coordinates.
func (ml *messageLines) markWaiting(start, width, frame int) {
	ml.frameSensitive = true
	bodyWidth := waitingBodyWidth(width, frame)
	ml.appendInputLabel(start, bodyWidth, " · Waiting")
	shift := width - bodyWidth
	if shift <= 0 {
		return
	}
	dot := ui.ActivityDot(frame) + " "
	spaces := strings.Repeat(" ", rendering.VisibleWidth(dot))
	for i := start; i < len(ml.native); i++ {
		line := &ml.native[i]
		line.prose = line.prose.shifted(shift)
		if line.picture != nil {
			picture := *line.picture
			picture.x += shift
			line.picture = &picture
		}
		prefix := []RowSpan{{Text: "│ ", Role: ui.ColorBorder}, {Text: dot, Role: ui.ColorToolTitle}}
		line.Spans = append(prefix, line.Spans...)
		dot = spaces
	}
}

const collaborationRail = "│ "

func renderCollaborationMessage(msg conversation.ChatMessage, ctx renderContext) messageLines {
	if isCommandOutcome(&msg) {
		return renderCommandOutcome(msg, ctx)
	}
	var ml messageLines
	attribution := msg.Collaboration
	if attribution == nil {
		return renderUserMessage(msg, ctx, false)
	}
	recipients := attribution.RecipientNames
	if len(recipients) == 0 {
		recipients = attribution.RecipientIDs
	}
	headerText := attribution.SenderName
	if headerText == "" {
		headerText = attribution.SenderID
	}
	if attribution.Broadcast {
		headerText += fmt.Sprintf(" → %d running agents", len(recipients))
	} else if len(recipients) > 0 {
		headerText += " → " + strings.Join(recipients, ", ")
	}
	label := collaborationMessageLabel(attribution.Kind)
	if attribution.Broadcast {
		label = "Broadcast"
	}
	headerText += " · " + label
	if label := rendering.FormatTimeLabel(msg.Time); label != "" {
		headerText += " · " + label
	}
	headerText = rendering.TruncateVisual(headerText, ctx.innerW, "")
	header := PaintLine{Spans: []RowSpan{{Text: headerText, Role: ui.ColorAccent, Attr: cell.AttrBold}}}
	ml.lines = append(ml.lines, header.PlainText())
	ml.native = append(ml.native, header)
	ml.titleRows = len(ml.native)
	ml.appendCollaborationBody(ctx.markdownContent(msg), msg.InternalID, ctx)
	return ml
}

// appendCollaborationBody paints a message between agents: Markdown under the
// collaboration rail. Received and sent messages share it.
func (ml *messageLines) appendCollaborationBody(source, id string, ctx renderContext) {
	mapped, isMarkdown := ctx.renderMarkdown(source, id)
	var body []PaintLine
	if isMarkdown {
		body = mapped
	} else {
		body = buildPlainBodyLines(rendering.WrapText(source, max(1, ctx.contentWidth)))
	}
	for _, line := range body {
		withRail := line
		shift := rendering.VisibleWidth(collaborationRail)
		withRail.prose = line.prose.shifted(shift)
		withRail.Spans = append([]RowSpan{{Text: collaborationRail, Role: ui.ColorMuted}}, line.Spans...)
		ml.lines = append(ml.lines, withRail.PlainText())
		ml.native = append(ml.native, withRail)
	}
}

// renderSentMessage paints a message this agent sent to other agents the way
// a received message reads: the tool title, then the message under the same
// rail. Expansion adds the delivery details, without the message again.
func renderSentMessage(msg conversation.ChatMessage, body string, ctx renderContext) messageLines {
	var ml messageLines
	for _, line := range buildProjectToolTitleLines(msg, conversation.ToolPreviewDone, ctx.spinFrame, ctx.innerW, ctx.disclosure, ui.FileLabels{Paths: ctx.projectPaths, Tokens: ctx.tokens}) {
		ml.lines = append(ml.lines, line.PlainText())
		ml.native = append(ml.native, line)
	}
	ml.titleRows = len(ml.native)
	ml.appendCollaborationBody(body, msg.InternalID, ctx)
	if ctx.disclosure == DisclosureExpanded {
		details := tools.BuildStructuredResult(msg.ToolName, msg.Content, msg.ToolInput)
		for i := range details.Sections {
			if strings.TrimSpace(details.Sections[i].Body) == body {
				details.Sections[i].Body = ""
			}
		}
		ml.appendStructuredToolBody(details, msg.ToolInput, ctx.innerW, ctx.chatHeight, true)
	}
	return ml
}

func collaborationMessageLabel(kind string) string {
	switch kind {
	case "work_request":
		return "Work request"
	case "work_revision":
		return "Work revision"
	case "request_disposition":
		return "Request response"
	case "report_published":
		return "Report"
	case "run_outcome":
		return "Run outcome"
	case "lifecycle_control":
		return "Control"
	case "control_outcome":
		return "Control outcome"
	case "peer_reply":
		return "Reply"
	default:
		return "Message"
	}
}

func renderAssignmentMessage(msg conversation.ChatMessage, ctx renderContext, suppressHeader bool) messageLines {
	var ml messageLines
	header := buildAssistantHeader("Main Agent Assignment", false, rendering.FormatTimeLabel(msg.Time), ctx.innerW, suppressHeader)
	if !header.IsZero() {
		ml.lines = append(ml.lines, header.PlainText())
		ml.native = append(ml.native, header)
	}
	mapped, isMarkdown := ctx.renderMarkdown(ctx.markdownContent(msg), msg.InternalID)
	if isMarkdown {
		for _, pl := range mapped {
			ml.lines = append(ml.lines, pl.PlainText())
			ml.native = append(ml.native, pl)
		}
		return ml
	}
	for _, pl := range buildPlainBodyLines(rendering.WrapText(msg.Content, ctx.contentWidth)) {
		ml.lines = append(ml.lines, pl.PlainText())
		ml.native = append(ml.native, pl)
	}
	return ml
}

func renderAssistantMessage(msg conversation.ChatMessage, ctx renderContext, suppressHeader bool) messageLines {
	var ml messageLines
	timeLabel := rendering.FormatTimeLabel(msg.Time)
	header := buildAssistantHeader(msg.ModelID, msg.Incomplete, timeLabel, ctx.innerW, suppressHeader, ctx.messageActions(msg)...)
	if !header.IsZero() {
		ml.lines = append(ml.lines, header.PlainText())
		ml.native = append(ml.native, header)
	}

	var bodyLines []string
	var bodyNative []PaintLine
	var isMarkdown bool
	if ctx.streaming && ctx.isLastMsg {
		cache := ctx.streamBody
		if cache == nil {
			cache = &streamBodyCache{}
		}
		head, tail := cache.project(ctx.markdownContent(msg), msg.InternalID, ctx)
		bodyLines = append(bodyLines, head.lines...)
		bodyLines = append(bodyLines, tail.lines...)
		bodyNative = append(bodyNative, head.native...)
		bodyNative = append(bodyNative, tail.native...)
	} else {
		bodyNative, isMarkdown = ctx.replyRows(ctx.markdownContent(msg), msg.InternalID)
		if !isMarkdown {
			bodyNative = plainSourceLines(presentPlan(msg.Content, false), ctx.contentWidth)
		}
		bodyLines = make([]string, len(bodyNative))
		for i, line := range bodyNative {
			bodyLines[i] = line.PlainText()
		}
	}

	if len(bodyLines) == 0 {
		bodyLines = []string{""}
		bodyNative = []PaintLine{buildPlainBodyLine("")}
	}
	start := len(ml.native)
	ml.lines = append(ml.lines, bodyLines...)
	ml.native = append(ml.native, bodyNative...)
	if actions := ctx.messageActions(msg); ctx.brief && len(actions) > 0 {
		// The compact view has no header, so the time and its actions follow
		// the words.
		ml.actionsLast = ctx.actions.touch
		ml.appendInputLabel(start, ctx.contentWidth, briefTime(msg.Time), actions...)
		ml.lines = ml.lines[:start]
		for _, line := range ml.native[start:] {
			ml.lines = append(ml.lines, line.PlainText())
		}
	}
	return ml
}

// ThinkingExceedsPreview reports whether the latest semantic block outgrows
// the existing five-row preview budget. Width determines where prose wraps;
// neither provider speed nor prior thoughts change the routing decision.
func ThinkingExceedsPreview(content string, start, innerW int) bool {
	block := strings.TrimSpace(content[min(max(0, start), len(content)):])
	if block == "" {
		return false
	}
	const previewRows = 5
	width, rows := max(1, innerW-messageBodyChromeWidth), 0
	for line := range strings.SplitSeq(block, "\n") {
		rows += len(rendering.WrapText(line, width))
		if rows > previewRows {
			return true
		}
	}
	return false
}

// thinkingBody drops trailing line breaks. They painted as empty body rows,
// which left the live caret on a blank row below the last thought.
func thinkingBody(content string) string { return strings.TrimRight(content, "\r\n") }

func renderThinkingMessage(msg conversation.ChatMessage, ctx renderContext) messageLines {
	if ctx.thinkingBodyOnly {
		var md *rendering.MarkdownRenderer
		if msg.ThinkingDisplay.Kind.HasCompactPreview() && !plainMarkdown(ctx.markdownContent(msg)) {
			md = ctx.mdRenderer
			if md == nil {
				md = rendering.MakeProjectMarkdown(max(20, ctx.contentWidth), ctx.th, ui.FileLabels{Paths: ctx.projectPaths, Tokens: ctx.tokens}.LinkLabel)
			}
		}
		body := ctx.thoughtRows(msg, md)
		body.frameSensitive = msg.ThinkingActive && !msg.ThinkingDisplay.Kind.HasCompactPreview()
		return body
	}
	if msg.ThinkingActive {
		return messageLines{} // the strip or a shell-local pane owns live thinking
	}
	label, role := "Thought", ui.ColorMuted
	if msg.ThinkingInterrupted {
		label, role = "Thought interrupted", ui.ColorWarning
	} else if msg.ThinkingDuration > 0 {
		label += " for " + rendering.FormatThinkingDuration(msg.ThinkingDuration)
	}
	header := PaintLine{Spans: []RowSpan{
		{Text: "│ ", Role: ui.ColorBorder},
		{Text: "● ", Role: role},
		{Text: label + disclosureSuffix(ctx.tokens, false), Role: ui.ColorMuted},
	}}
	return messageLines{lines: []string{header.PlainText()}, native: []PaintLine{header}, titleRows: 1}
}

// ThinkingPreviewLine paints the latest semantic block/paragraph of live
// reasoning for the fixed activity strip;
// the complete canonical body is never truncated by this presentation.
func ThinkingPreviewLine(content string, display reasoning.Display, md *rendering.MarkdownRenderer, tokens *ui.TokenSet) PaintLine {
	body := thinkingPreviewBody(content, display)
	mapped, ok := renderMarkdownRows(body, md, tokens)
	if !ok {
		mapped = buildPlainBodyLines(strings.Split(body, "\n"))
	}
	line := PaintLine{}
	for _, pl := range mapped {
		for len(pl.Spans) > 0 {
			last := &pl.Spans[len(pl.Spans)-1]
			*last = last.Slice(0, len(strings.TrimRight(last.Text, " \t")))
			if last.Text != "" {
				break
			}
			pl.Spans = pl.Spans[:len(pl.Spans)-1]
		}
		if len(pl.Spans) == 0 {
			continue
		}
		pl.Spans[0] = pl.Spans[0].Slice(len(pl.Spans[0].Text)-len(strings.TrimLeft(pl.Spans[0].Text, " \t")), len(pl.Spans[0].Text))
		if len(line.Spans) > 0 {
			line.Spans = append(line.Spans, RowSpan{Text: " ", Role: ui.ColorMuted})
		}
		line.Spans = append(line.Spans, pl.Spans...)
	}
	return line
}

func thinkingPreviewBody(content string, display reasoning.Display) string {
	content = content[min(max(0, display.Start), len(content)):]
	// Raw traces can be long. Parse only a bounded suffix of the current block.
	if len(content) > 2048 {
		start := len(content) - 2048
		for start < len(content) && !utf8.RuneStart(content[start]) {
			start++
		}
		content = content[start:]
	}
	content = strings.TrimSpace(content)
	if split := strings.LastIndex(content, "\n\n"); split >= 0 {
		return strings.TrimSpace(content[split+2:])
	}
	if split := strings.LastIndex(content, "\n"); split >= 0 {
		return strings.TrimSpace(content[split+1:])
	}
	return content
}

// renderErrorMessage keeps unclassified turn errors behind disclosure.
func renderErrorMessage(msg conversation.ChatMessage, ctx renderContext) messageLines {
	if ctx.innerW <= 0 {
		return messageLines{}
	}
	content := strings.TrimSpace(msg.Content)
	header := failedTurnStyle.header(ctx, "Turn failed", "", ui.ColorFg, nil)
	out := messageLines{lines: []string{header.PlainText()}, native: []PaintLine{header}}
	if ctx.disclosure == DisclosureExpanded {
		failedTurnStyle.appendBody(&out, ctx, "", "", content)
	}
	return out
}

func renderNoticeMessage(msg conversation.ChatMessage, ctx renderContext, title string, role ui.SemanticColor) messageLines {
	if ctx.innerW <= 0 {
		return messageLines{}
	}
	header := PaintLine{Spans: []RowSpan{{Text: rendering.TruncateVisual(title, ctx.innerW, ""), Role: role, Attr: cell.AttrBold}}}
	header = padHeaderWithTime(header, rendering.FormatTimeLabel(msg.Time), ctx.innerW)
	ml := messageLines{lines: []string{header.PlainText()}, native: []PaintLine{header}}
	width := ctx.innerW
	if ctx.contentWidth > 0 {
		width = min(width, ctx.contentWidth)
	}
	for paragraph := range strings.SplitSeq(msg.Content, "\n") {
		for _, line := range rendering.WordWrap(paragraph, width) {
			body := buildPlainBodyLine(line)
			ml.lines = append(ml.lines, body.PlainText())
			ml.native = append(ml.native, body)
		}
	}
	return ml
}

func renderLifecycleMessage(msg conversation.ChatMessage, ctx renderContext) messageLines {
	if msg.Recovery != nil {
		return renderRecoveryMessage(msg, ctx)
	}
	switch msg.LifecyclePhase {
	case "yolo_enabled":
		return renderNoticeMessage(msg, ctx, "YOLO enabled", ui.ColorWarning)
	case "yolo_disabled":
		return renderNoticeMessage(msg, ctx, "YOLO disabled", ui.ColorSuccess)
	}
	if msg.LifecyclePhase == "history_restored" {
		return renderHistoryRestoreMessage(msg, ctx)
	}
	if strings.HasPrefix(msg.LifecyclePhase, "compaction_") {
		return renderCompactionMessage(msg, ctx)
	}
	label := msg.Content
	role := ui.ColorAccent2
	marker := "●"
	active := false
	switch msg.LifecyclePhase {
	case "preparing":
		marker = ui.ActivityDot(ctx.spinFrame)
		active = true
		label = "Getting next turn ready · ↑ "
		if msg.LifecycleTotalBytes > 0 {
			label += fmt.Sprintf("%s / %s · %d%%",
				rendering.FormatBytes(msg.LifecycleUploadedBytes),
				rendering.FormatBytes(msg.LifecycleTotalBytes),
				max(0, min(100, msg.LifecycleProgress)),
			)
		} else {
			label += fmt.Sprintf("%d%%", max(0, min(100, msg.LifecycleProgress)))
		}
		role = ui.ColorWarning
	case "waiting_provider":
		marker = ui.ActivityDot(ctx.spinFrame)
		active = true
		providerName := strings.TrimSpace(msg.LifecycleProvider)
		if providerName == "" {
			providerName = "provider"
		}
		label = "Waiting for " + providerName
		if !msg.Time.IsZero() {
			elapsed := time.Since(msg.Time)
			if elapsed >= time.Second {
				label += fmt.Sprintf(" · %ds", int(elapsed.Seconds()))
			}
		}
		role = ui.ColorAccent
	case "compaction_failed":
		label = "Compaction failed · original context kept"
		role = ui.ColorError
		marker = ui.ErrorIcon.ForFont(ctx.tokens.NerdFont())
		active = false
	case "cancelling":
		marker = ui.ActivityDot(ctx.spinFrame)
		active = true
		label = "Stopping turn"
		role = ui.ColorWarning
	case "stopped":
		label = "Stopped by you · completed work is kept · send a message to continue"
		marker = "■"
		role = ui.ColorMuted
	case "retrying":
		marker = ui.ActivityDot(ctx.spinFrame)
		active = true
		role = ui.ColorWarning
		label = msg.Content
		if label == "" {
			label = "Connection interrupted"
		}
		remaining := max(0, int(msg.LifecycleRetryAt.Sub(time.UnixMilli(int64(ctx.spinFrame))).Seconds()+0.999))
		if remaining > 0 {
			label += fmt.Sprintf(" · retry %d/%d in %ds", msg.LifecycleRetryAttempt, msg.LifecycleRetryLimit, remaining)
		} else {
			label += fmt.Sprintf(" · retrying %d/%d", msg.LifecycleRetryAttempt, msg.LifecycleRetryLimit)
		}
		label += " · Esc to stop"
	}
	out := messageLines{frameSensitive: active}
	width := ctx.innerW
	if width <= 0 {
		width = rendering.VisibleWidth(label) + 4
	}
	for i, text := range rendering.WordWrap(label, max(1, width-4)) {
		prefix := []RowSpan{{Text: "│   ", Role: ui.ColorBorder}}
		if i == 0 {
			prefix = []RowSpan{{Text: "│ ", Role: ui.ColorBorder}, {Text: marker + " ", Role: role}}
		}
		line := PaintLine{Spans: append(prefix, RowSpan{Text: text, Role: ui.ColorMuted})}
		out.lines = append(out.lines, line.PlainText())
		out.native = append(out.native, line)
	}
	return out
}

func renderHistoryRestoreMessage(msg conversation.ChatMessage, ctx renderContext) messageLines {
	header := buildAssistantHeader("Local History", false, rendering.FormatTimeLabel(msg.Time), ctx.innerW, false)
	count := msg.HistoryPathCount
	files := "Restore finished"
	switch {
	case count == 1:
		files = "1 file restored"
	case count > 1:
		files = fmt.Sprintf("%d files restored", count)
	}
	undo := ""
	if msg.HistorySafetySnapshot != "" {
		undo = "Undo this restore (row menu)"
	}
	rows := []PaintLine{
		{},
		header,
		lifecycleBoundaryLine(ctx.innerW, ui.SuccessIcon.Prefix(ctx.tokens.NerdFont(), files), undo, ui.ColorSuccess),
		lifecycleBoundaryLine(ctx.innerW, "Snapshot "+shortHistoryID(msg.HistoryTargetSnapshot), "Restore "+shortHistoryID(msg.LifecycleOperationID), ui.ColorMuted),
	}
	if msg.HistorySafetySnapshot != "" {
		rows = append(rows, lifecycleBoundaryLine(ctx.innerW, "Backup "+shortHistoryID(msg.HistorySafetySnapshot), "", ui.ColorMuted))
	}
	rows = append(rows, PaintLine{})
	lines := make([]string, len(rows))
	for index := range rows {
		lines[index] = rows[index].PlainText()
	}
	return messageLines{lines: lines, native: rows}
}

func shortHistoryID(value string) string {
	if len(value) > 12 {
		return value[:12]
	}
	if value == "" {
		return "unavailable"
	}
	return value
}

func lifecycleMessageFrameSensitive(msg conversation.ChatMessage) bool {
	switch msg.LifecyclePhase {
	case "preparing", "waiting_provider", "cancelling", conversation.CompactionQueued,
		"compaction_preparing", "compaction_extracting", "compaction_retrying", "compaction_committing", "compaction_cancelling":
		return true
	default:
		return false
	}
}

func settledCompaction(msg conversation.ChatMessage) bool {
	switch msg.LifecyclePhase {
	case "compaction_completed", "compaction_cancelled", "compaction_interrupted", "compaction_failed":
		return true
	}
	return false
}

// renderCompactionMessage paints the same tool row for live events and restored
// checkpoints. The recorded trigger changes the label, never the row geometry.
func renderCompactionMessage(msg conversation.ChatMessage, ctx renderContext) messageLines {
	if msg.LifecyclePhase == conversation.CompactionQueued {
		command := PaintLine{Spans: []RowSpan{{Text: "/compact", Role: ui.ColorToolTitle}}}
		ml := messageLines{native: wrapPaintLine(command, waitingBodyWidth(ctx.innerW, ctx.spinFrame))}
		ml.markWaiting(0, ctx.innerW, ctx.spinFrame)
		for _, line := range ml.native {
			ml.lines = append(ml.lines, line.PlainText())
		}
		return ml
	}
	title := tools.ToolTitle{Action: "Compacting context"}
	status, active, detail := conversation.ToolStatusStreaming, true, ""
	switch msg.LifecyclePhase {
	case "compaction_completed":
		title.Action, status, active = "Compacted context", conversation.ToolStatusSuccess, false
		title.Operand = compactionTokenSummary(msg)
		switch msg.LifecycleTrigger {
		case "background":
			detail = "prepared in background"
		case "decay":
			detail = "older tool output trimmed"
		case "loop_end":
			detail = "after the work finished"
		case "model_change":
			detail = "ready for the new model"
		}
	case "compaction_cancelled":
		title.Action, detail = "Compaction cancelled", "original context kept"
		status, active = conversation.ToolStatusCancelled, false
	case "compaction_interrupted":
		title.Action, detail = "Compaction interrupted", "original context kept"
		status, active = "interrupted", false
	case "compaction_failed":
		title.Action, title.Failed = "Compaction failed", true
		status, active = conversation.ToolStatusError, false
		detail = "original context kept"
	case "compaction_cancelling":
		title.Action = "Stopping compaction"
	case "compaction_retrying":
		detail = "retrying"
		if attempt := msg.LifecycleRetryAttempt; attempt > 0 {
			detail = fmt.Sprintf("retry %d", attempt)
			if limit := msg.LifecycleRetryLimit; limit > 0 {
				detail += fmt.Sprintf("/%d", limit)
			}
		}
	case "compaction_committing":
		detail = "saving checkpoint"
	default: // preparing, extracting
		if msg.LifecycleBeforeTokens > 0 {
			title.Operand = rendering.FormatTokens(msg.LifecycleBeforeTokens)
		}
		// The title names the writer; the detail says what it does now. The
		// model is in the expanded result, not on the live row.
		detail = strings.TrimSpace(msg.LifecycleStageName)
		if detail == "" && (msg.LifecycleProvider == "errand" || msg.LifecycleProvider == "native") {
			detail = "Preparing"
		}
	}
	var route []string
	switch msg.LifecycleTrigger {
	case "manual", "requested":
		route = append(route, "Manual")
	case "automatic", "background", "loop_end", "decay":
		route = append(route, "Auto")
	case "model_change":
		route = append(route, "Model change")
	}
	if writer := compactionWriterLabel(msg); writer != "" {
		route = append(route, writer)
	}
	if len(route) > 0 {
		title.Action += " (" + strings.Join(route, " - ") + ")"
	}
	if detail != "" {
		title.Metadata = detail
	}
	out := messageLines{frameSensitive: active}
	header := paintToolTitle(title, status, active, !active, ctx.spinFrame, "")
	var suffix []RowSpan
	if !active && (msg.Content != "" || msg.LifecycleBeforeTokens > 0) {
		suffix = []RowSpan{{Text: disclosureSuffix(ctx.tokens, ctx.disclosure == DisclosureExpanded), Role: ui.ColorMuted}}
	}
	var lines []PaintLine
	if active || ctx.disclosure == DisclosureExpanded {
		header.Spans = append(header.Spans, suffix...)
		lines = wrapToolTitle(header, ctx.innerW)
	} else {
		lines = wrapCompactToolTitle(header, ctx.innerW, suffix)
	}
	for _, line := range lines {
		out.lines = append(out.lines, line.PlainText())
		out.native = append(out.native, line)
	}
	if !active && ctx.disclosure == DisclosureExpanded {
		body := msg.Content
		if first, rest, _ := strings.Cut(strings.TrimSpace(body), "\n"); first == detail {
			body = rest
		}
		if msg.LifecycleBeforeTokens > 0 {
			body += fmt.Sprintf("\nSource: %d tokens", msg.LifecycleBeforeTokens)
		}
		// AfterTokens measures a committed replacement, not how much of
		// the source survived a failed, interrupted or cancelled attempt.
		if msg.LifecyclePhase == "compaction_completed" && msg.LifecycleAfterTokens > 0 {
			body += fmt.Sprintf("\nAfter: %d tokens", msg.LifecycleAfterTokens)
		}
		if msg.LifecycleRetryAttempt > 0 {
			body += fmt.Sprintf("\nRetries: %d", msg.LifecycleRetryAttempt)
		}
		if msg.ModelID != "" {
			body += "\nModel: " + msg.ModelID
		}
		out.appendPlainToolBody("", strings.TrimSpace(body), ctx.innerW, ctx.height, false, true)
	}
	return out
}

// compactionWriterLabel names who writes the checkpoint: the provider's own
// compaction, Errand, or the agent's model by name. A checkpoint saved before
// writers were recorded names none.
func compactionWriterLabel(msg conversation.ChatMessage) string {
	switch msg.LifecycleProvider {
	case "native":
		return "Native"
	case "errand":
		return "Errand"
	case "model":
		if _, name, found := strings.Cut(msg.ModelID, "/"); found && name != "" {
			return name
		}
		if msg.ModelID != "" {
			return msg.ModelID
		}
		return "Model"
	}
	return ""
}

// compactionTokenSummary renders the token result of a completed compaction, or
// "" when the source size is unknown.
func compactionTokenSummary(msg conversation.ChatMessage) string {
	if msg.LifecycleBeforeTokens <= 0 {
		return ""
	}
	tokens := rendering.FormatTokens(msg.LifecycleBeforeTokens)
	if msg.LifecycleAfterTokens > 0 {
		tokens += " → ~" + rendering.FormatTokens(msg.LifecycleAfterTokens)
	}
	return tokens
}

func lifecycleBoundaryLine(width int, value, trailer string, valueRole ui.SemanticColor) PaintLine {
	if width < 1 {
		return PaintLine{}
	}
	trailerW := rendering.VisibleWidth(trailer)
	if trailer != "" && trailerW+ui.TableMinGap+4 > width {
		return PaintLine{Spans: []RowSpan{{Text: rendering.TruncateVisual(value, width, "…"), Role: valueRole}}}
	}
	valueW := width
	if trailer != "" {
		valueW -= trailerW + ui.TableMinGap
	}
	value = rendering.TruncateVisual(value, max(1, valueW), "…")
	used := rendering.VisibleWidth(value)
	gap := 0
	if trailer != "" {
		gap = max(ui.TableMinGap, width-used-trailerW)
	}
	spans := []RowSpan{{Text: value, Role: valueRole}}
	if trailer != "" && used+gap+trailerW <= width {
		spans = append(spans, RowSpan{Text: strings.Repeat(" ", gap) + trailer, Role: ui.ColorMuted})
	}
	return PaintLine{Spans: spans}
}

func renderMessageContent(msg conversation.ChatMessage, ctx renderContext, suppressHeader bool) messageLines {
	if ctx.brief && briefRoleOf(&msg) == briefWork {
		return renderBriefWork(msg, ctx)
	}
	var ml messageLines
	switch msg.Role {
	case conversation.RoleUser:
		switch {
		case isCollaborationRow(&msg):
			ml = renderCollaborationMessage(msg, ctx)
		case msg.IsRuntimeNote():
			ml = renderLifecycleMessage(msg, ctx) // never below the name of the person
		default:
			ml = renderUserMessage(msg, ctx, suppressHeader)
		}
	case conversation.RoleAssistant:
		ml = renderAssistantMessage(msg, ctx, suppressHeader)
	case conversation.RoleThinking:
		ml = renderThinkingMessage(msg, ctx)
	case conversation.RoleTool:
		if ctx.planSuperseded && ctx.disclosure != DisclosureExpanded {
			msg.Content = ""
		}
		if msg.ToolStatus == conversation.ToolStatusSuccess {
			if body := tools.SentMessageBody(msg.ToolName, msg.Content); body != "" {
				ml = renderSentMessage(msg, body, ctx)
				break
			}
		}
		ml = renderProjectToolMessageLines(msg, ctx.contentWidth, ctx.innerW, ctx.spinFrame, ctx.chatHeight, ctx.phase, ctx.disclosure, ui.FileLabels{Paths: ctx.projectPaths, Tokens: ctx.tokens})
	case conversation.RoleError:
		ml = renderErrorMessage(msg, ctx)
	case conversation.RoleStatus:
		ml = renderLifecycleMessage(msg, ctx)
	case conversation.RoleAssignment:
		ml = renderAssignmentMessage(msg, ctx, suppressHeader)
	default:
		ml = messageLines{lines: []string{""}, native: []PaintLine{buildPlainBodyLine("")}}
	}
	// A closed row is one line on the page. An open one stands on its band.
	if ctx.disclosure == DisclosureExpanded && messageHasPaneBackground(&msg) {
		for i := range ml.native {
			ml.native[i].PaneBackground = true
		}
	}
	return ml
}

// A steering prompt retains journal provenance on replay, but the visible
// message is still the human-authored prompt, not a collaboration card.
func isCollaborationRow(msg *conversation.ChatMessage) bool {
	return msg.Collaboration != nil && !msg.IsHumanSteering()
}

func messageHasPaneBackground(msg *conversation.ChatMessage) bool {
	return msg.Role == conversation.RoleThinking || isCollaborationRow(msg) && !isCommandOutcome(msg) ||
		msg.Role == conversation.RoleTool && tools.IsCollaborationTool(msg.ToolName)
}
