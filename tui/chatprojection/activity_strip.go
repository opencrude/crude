package chatprojection

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/activity"
	"crude/types/reasoning"
	"crude/types/statuscenter"
)

const ActivityPageDuration = 6000 // milliseconds on the shared presentation clock

// ActivityStrip derives retained, bounded rows from workspace facts. It owns
// presentation cadence only: no domain mutation, protocol parsing, timers or I/O.
type ActivityStrip struct {
	source                   statuscenter.AgentActivityView
	paths                    *rendering.ProjectPaths
	step                     LiveStep
	brief                    bool
	stepped                  bool // the row shows the call of step
	width                    int
	words                    int // the columns beside the icon of the compact view
	theme                    *theme.Theme
	tokens                   *ui.TokenSet
	ready, nerd              bool
	pages                    []PaintLine
	reasoningPreview         bool
	md                       *rendering.MarkdownRenderer
	cycleKey                 string
	cycleStart               int
	resetCycle               bool
	waitStart                time.Time
	retryAt                  time.Time
	retryPrefix, retryReason string
	retryMark                PaintLine
	waitSecond               int
	waitLine                 PaintLine
	tide                     ui.TextTideMotion
}

// sameActivitySource compares two projections by value. Connected shells
// copy the plan on every read, so its pointer is not its identity: the
// committed revision is.
func sameActivitySource(a, b statuscenter.AgentActivityView) bool {
	if !activity.SameRevision(a.Plan, b.Plan) {
		return false
	}
	b.Plan = a.Plan
	return a == b
}

// SetProjectPaths keeps the reasoning preview in sync with the full transcript.
func (s *ActivityStrip) SetProjectPaths(paths *rendering.ProjectPaths) {
	if s.paths != paths {
		s.paths, s.md, s.ready = paths, nil, false
	}
}

// briefUpload is the size from which the compact view shows how much of a
// request is sent.
const briefUpload = 1 << 20

// SetStep gives the strip the call in progress. In the compact view the strip
// is the only place that shows it, so it comes before the plan.
func (s *ActivityStrip) SetStep(step LiveStep, brief bool) {
	if s.step != step || s.brief != brief {
		s.step, s.brief, s.ready = step, brief, false
	}
}

// Update rebuilds the strip when the activity, the width or the theme changed.
func (s *ActivityStrip) Update(source statuscenter.AgentActivityView, width int, th *theme.Theme, tokens *ui.TokenSet) {
	if s.ready && sameActivitySource(s.source, source) && s.width == width && s.theme == th && s.tokens == tokens && s.nerd == tokens.NerdFont() {
		return
	}
	if s.width != width || s.theme != th || s.tokens != tokens {
		s.md = nil
	}
	if source.Status.Ref != s.source.Status.Ref || source.Status.TurnGeneration != s.source.Status.TurnGeneration ||
		source.Status.ProviderID != s.source.Status.ProviderID || source.Status.AccountID != s.source.Status.AccountID || source.Status.ModelID != s.source.Status.ModelID {
		s.tide = ui.TextTideMotion{}
	}
	if source.Active != s.source.Active {
		s.resetCycle = true
	}
	s.nerd = tokens.NerdFont()
	s.source, s.width, s.theme, s.tokens, s.ready = source, width, th, tokens, true
	key := source.Status.Ref.ID + ":" + source.Status.RequestID + ":" + string(source.Status.Phase) + ":" + source.ThinkingDisplay.BlockID
	if source.Plan != nil {
		key += ":" + source.Plan.ID
	}
	if key != s.cycleKey {
		s.cycleKey, s.resetCycle = key, true
	}
	s.pages = s.pages[:0]
	s.reasoningPreview, s.stepped = false, false
	s.waitStart, s.waitSecond = time.Time{}, -1
	s.retryAt = time.Time{}
	s.words = width
	if s.brief && s.animating() {
		width = max(0, width-iconColumn(s.nerd))
		s.words = width
	}
	if width <= 0 {
		return
	}

	status := source.Status
	if source.CompactionPhase != "" {
		label, role, mark := "Compacting context", ui.ColorActivityText, PaintLine{}
		if source.CompactionTrigger == "model_change" {
			label = "Preparing context with Errand"
		}
		switch source.CompactionPhase {
		case "compaction_cancelling":
			label = "Stopping compaction"
		case "compaction_retrying":
			label, role, mark = "Recovering compaction", ui.ColorWarning, s.problemMark(ui.ColorWarning)
		case "compaction_committing":
			label = "Saving checkpoint"
		case "compaction_completed":
			label = "Context compacted · Ready to continue"
		case "compaction_cancelled":
			label = "Compaction cancelled"
		case "compaction_failed":
			label, role, mark = "Compaction failed · details in transcript", ui.ColorError, s.problemMark(ui.ColorError)
		case "compaction_interrupted":
			label, role, mark = "Compaction interrupted · original context kept", ui.ColorWarning, s.problemMark(ui.ColorWarning)
		}
		s.add(markedLine(mark, RowSpan{Text: label, Role: role}))
		return
	}
	label := stripText(status.Detail)
	if label == "" {
		label = "Ready"
		if source.Active {
			label = "Working"
		}
	}
	role := ui.ColorActivityText
	if status.NeedsAction {
		role = ui.ColorWarning
	}
	if status.Phase == statuscenter.AgentFailed {
		role = ui.ColorError
		label = "Turn failed · details in transcript"
	}
	if !s.animating() {
		s.tide = ui.TextTideMotion{}
	}
	if status.Phase == statuscenter.AgentCancelled {
		s.add(PaintLine{Spans: []RowSpan{{Text: "Stopped", Role: ui.ColorActivityText}}})
		return
	}
	if status.Phase == statuscenter.AgentNeedsAttention {
		label, role = "Needs attention · /retry to continue", ui.ColorWarning
	}
	if status.Phase == statuscenter.AgentInterrupted {
		label, role = "Interrupted · /retry to continue", ui.ColorWarning
	}
	if status.NeedsAction || status.Phase == statuscenter.AgentNeedsAttention || status.Phase == statuscenter.AgentInterrupted || status.Phase == statuscenter.AgentFailed || status.Phase == statuscenter.AgentRetrying || status.Phase == statuscenter.AgentRecovering || status.Phase == statuscenter.AgentCancelling {
		// Something went wrong: the strip leads with the same sign the
		// transcript uses, so a retry wait never reads as ordinary work.
		var mark PaintLine
		switch status.Phase {
		case statuscenter.AgentFailed:
			mark = s.problemMark(ui.ColorError)
		case statuscenter.AgentNeedsAttention, statuscenter.AgentInterrupted, statuscenter.AgentRetrying, statuscenter.AgentRecovering:
			mark = s.problemMark(ui.ColorWarning)
		}
		if status.Phase == statuscenter.AgentRetrying || status.Phase == statuscenter.AgentRecovering {
			label = "Retrying request"
			if status.Phase == statuscenter.AgentRecovering {
				label = "Recovering"
				source.RetryAttempt, source.RetryLimit, source.RetryReason = source.Recovery.Attempt, 0, source.Recovery.Summary
			}
			if source.RetryAttempt > 0 {
				label += fmt.Sprintf(" · attempt %d", source.RetryAttempt)
			}
			if source.RetryLimit > 0 {
				label += fmt.Sprintf("/%d", source.RetryLimit)
			}
			s.retryAt, s.retryPrefix, s.retryReason, s.retryMark = status.RetryAt, label, stripText(source.RetryReason), mark
			s.add(s.retryLine(label))
			return
		}
		s.add(markedLine(mark, RowSpan{Text: label, Role: role}))
		return
	}
	if status.Phase == statuscenter.AgentSending || status.Phase == statuscenter.AgentPreparing || status.Phase == statuscenter.AgentUploading || status.Phase == statuscenter.AgentWaiting {
		if status.Phase == statuscenter.AgentSending {
			label = "Sending"
		}
		if status.Phase == statuscenter.AgentPreparing {
			label = "Preparing"
		}
		if status.Phase == statuscenter.AgentUploading {
			label = "Uploading"
		}
		metrics := ""
		if status.TotalBytes > 0 {
			percent := int(math.Min(1, math.Max(0, float64(status.UploadedBytes)/float64(status.TotalBytes))) * 100)
			metrics = fmt.Sprintf("↑ %s / %s · %d%%", rendering.FormatBytes(status.UploadedBytes), rendering.FormatBytes(status.TotalBytes), percent)
		} else if status.ProgressKnown {
			metrics = fmt.Sprintf("↑ %d%%", max(0, min(100, status.Progress)))
		}
		if s.brief && status.TotalBytes < briefUpload {
			metrics = "" // gone before anyone reads it
		}
		if metrics != "" {
			available := width - rendering.VisibleWidth(metrics) - 3
			if sent := status.TotalBytes > 0 && status.UploadedBytes >= status.TotalBytes; sent && available < rendering.VisibleWidth(label) {
				// All of it is sent: on a narrow screen what the agent waits
				// for is worth more than the size.
			} else if available >= 7 {
				label = rendering.TruncateVisual(label, available, "…") + " · " + metrics
			} else {
				label = metrics
			}
		}
		if status.Phase == statuscenter.AgentWaiting {
			s.waitStart = status.PhaseStartedAt
		}
		s.add(PaintLine{Spans: []RowSpan{{Text: label, Role: role}}})
		return // uploads, waits and action states are never hidden by rotation
	}

	if status.Phase == statuscenter.AgentThinking && source.Thinking != "" && source.ThinkingDisplay.Kind.HasCompactPreview() {
		s.reasoningPreview = source.ThinkingID != ""
		label := "Reasoning"
		if source.ThinkingDisplay.Kind == reasoning.Provisional {
			label = "Thinking"
		}
		mark := ui.DisclosureGlyph(tokens, source.ThinkingExpanded)
		line := PaintLine{Spans: []RowSpan{{Text: label + " " + mark, Role: ui.ColorActivityText}}}
		if !source.ThinkingExpanded {
			if s.md == nil {
				s.md = rendering.MakeProjectMarkdown(max(20, width), th, ui.FileLabels{Paths: s.paths, Tokens: tokens}.LinkLabel)
			}
			line.Spans[0].Text += ui.IconSpace(mark) + "· "
			preview := ThinkingPreviewLine(source.Thinking, source.ThinkingDisplay, s.md, tokens)
			for _, span := range preview.Spans {
				span.Role = ui.ColorActivityText // Keep Markdown emphasis with the strip's supporting ink.
				span.FGSet = false
				line.Spans = append(line.Spans, span)
			}
		}
		s.add(line)
	} else if line, ok := s.stepLine(source); ok {
		s.stepped = true
		s.add(line)
		s.waitStart = s.step.Since
		s.addPendingModel(source.PendingModel)
		return
	} else if source.Active && livePlan(source.Plan) {
		s.add(compactPlanLine(source.Plan, width))
		s.addPendingModel(source.PendingModel)
		return
	} else {
		s.add(PaintLine{Spans: []RowSpan{{Text: label, Role: role}}})
	}
	if source.Active && livePlan(source.Plan) {
		s.add(compactPlanLine(source.Plan, width))
	}
	s.addPendingModel(source.PendingModel)
}

// addPendingModel adds the page for a saved model change that waits for the
// request in flight. It alternates with ordinary work; uploads, waits and
// problems keep the strip to themselves.
func (s *ActivityStrip) addPendingModel(model string) {
	if model != "" {
		s.add(PaintLine{Spans: []RowSpan{{Text: "Will switch to " + stripText(model) + " after this step", Role: ui.ColorActivityText}}})
	}
}

// problemMark is the sign that leads a strip row about a problem: the warning
// sign the transcript's recovery rows use, or the failed turn's cross.
func (s *ActivityStrip) problemMark(role ui.SemanticColor) PaintLine {
	if s.brief && s.animating() {
		return PaintLine{} // leadIcon has it
	}
	glyph := ui.WarningIcon.ForFont(s.nerd)
	if role == ui.ColorError {
		glyph = ui.ErrorIcon.ForFont(s.nerd)
	}
	return PaintLine{Spans: []RowSpan{{Text: glyph + ui.IconSpace(glyph), Role: role}}}
}

// markedLine prefixes spans with an optional problem sign.
func markedLine(mark PaintLine, spans ...RowSpan) PaintLine {
	return PaintLine{Spans: append(append([]RowSpan(nil), mark.Spans...), spans...)}
}

// retryLine is a retry row: the sign and heading in the warning color and
// the provider's reason in supporting ink.
func (s *ActivityStrip) retryLine(heading string) PaintLine {
	spans := []RowSpan{{Text: heading, Role: ui.ColorWarning}}
	if s.retryReason != "" {
		spans = append(spans, RowSpan{Text: " · " + s.retryReason, Role: ui.ColorActivityText})
	}
	return fitStripLine(markedLine(s.retryMark, spans...), s.words)
}

// fitStripLine truncates a row wider than the strip with an ellipsis.
func fitStripLine(line PaintLine, width int) PaintLine {
	if line.VisibleWidth() > width {
		line = TruncatePaintLine(line, max(0, width-1))
		line.Spans = append(line.Spans, RowSpan{Text: "…", Role: ui.ColorActivityText})
	}
	return line
}

// livePlan reports whether the plan describes the work of the running agent.
// A paused plan waits for the user; a later run that works on something else
// must not show it as its activity. The plan popover still shows it.
func livePlan(p *activity.Plan) bool {
	return p != nil && (p.Status == "active" || p.Status == "")
}

// compactPlanLine keeps full plan detail out of the fixed status band.
func compactPlanLine(p *activity.Plan, width int) PaintLine {
	var running, blocked, failed []string
	steps := p.Steps
	if len(steps) == 0 {
		steps = p.Current
	}
	for _, step := range steps {
		if step.Number <= 0 {
			continue
		}
		switch step.Status {
		case "in_progress", "":
			running = append(running, strconv.Itoa(step.Number))
		case "blocked":
			blocked = append(blocked, strconv.Itoa(step.Number))
		case "failed":
			failed = append(failed, strconv.Itoa(step.Number))
		}
	}
	var facts []string
	if p.Completed > 0 && p.Total > 0 {
		facts = append(facts, fmt.Sprintf("%d/%d done", p.Completed, p.Total))
	}
	if len(running) != 0 {
		work := "Working on " + strings.Join(running, ", ")
		if p.Completed == 0 && p.Total > 0 {
			work += fmt.Sprintf(" of %d", p.Total)
		}
		facts = append(facts, work)
	}
	if len(blocked) != 0 {
		facts = append(facts, "Blocked: "+strings.Join(blocked, ", "))
	}
	if len(failed) != 0 {
		facts = append(facts, "Failed: "+strings.Join(failed, ", "))
	}
	if len(running)+len(blocked)+len(failed) == 0 && p.Next != nil && p.Next.Number > 0 {
		facts = append(facts, fmt.Sprintf("Next: step %d", p.Next.Number))
	}
	if p.Skipped > 0 {
		facts = append(facts, fmt.Sprintf("%d skipped", p.Skipped))
	}
	if p.Cancelled > 0 {
		facts = append(facts, fmt.Sprintf("%d cancelled", p.Cancelled))
	}
	if len(facts) == 0 {
		facts = append(facts, "Plan ready")
	}
	// Keep complete facts on a narrow strip. The hover reader always has the
	// whole plan, including steps that do not fit here.
	if len(running) != 0 && p.Completed > 0 && p.Total > 0 &&
		rendering.VisibleWidth(facts[0]+" · "+facts[1]) > width {
		// If we cannot show both, a list of working steps is more useful
		// than a completion count that could make the plan look idle.
		facts[0], facts[1] = facts[1], facts[0]
	}
	label := facts[0]
	for _, fact := range facts[1:] {
		if next := label + " · " + fact; rendering.VisibleWidth(next) <= width {
			label = next
		}
	}
	if len(running) != 0 && rendering.VisibleWidth(label) > width {
		label = "Working: " + strings.Join(running, ", ")
		if rendering.VisibleWidth(label) > width {
			label = fmt.Sprintf("%d underway", len(running))
		}
	}
	return PaintLine{Spans: []RowSpan{{Text: label, Role: ui.ColorActivityText}}}
}

// add packs complete facts when space permits; otherwise it creates a bounded
// page. Higher-priority facts enter first and are never displaced by later ones.
func (s *ActivityStrip) add(line PaintLine) {
	line = fitStripLine(line, s.words)
	if len(s.pages) > 0 {
		last := &s.pages[len(s.pages)-1]
		if last.VisibleWidth()+3+line.VisibleWidth() <= s.words {
			last.Spans = append(last.Spans, RowSpan{Text: " · ", Role: ui.ColorActivityText})
			last.Spans = append(last.Spans, line.Spans...)
			return
		}
	}
	s.pages = append(s.pages, line)
}

// ActivityLine is the current activity page and its optional paint animation.
// Document and transcript rows do not carry the strip's animation state.
type ActivityLine struct {
	PaintLine
	TideCenter float64
	TextTide   bool

	// Now is the columns of the action that runs, in the compact view. What
	// follows is the action before it, without the tide.
	Now int
}

// Columns is the width of the action that runs now.
func (a ActivityLine) Columns() int {
	if a.Now > 0 {
		return a.Now
	}
	return a.VisibleWidth()
}

// Line returns the current page and animation.
func (s *ActivityStrip) Line(frame int) ActivityLine {
	line, _ := s.Presentation(frame)
	return line
}

// Presentation returns the painted page and whether it can open reasoning.
// Rotation to a different fact does not keep the previous page's action.
func (s *ActivityStrip) Presentation(frame int) (ActivityLine, bool) {
	if len(s.pages) == 0 {
		return ActivityLine{}, false
	}
	if s.resetCycle || frame < s.cycleStart {
		s.cycleStart, s.resetCycle = frame, false
	}
	index := 0
	if s.animating() {
		index = max(0, (frame-s.cycleStart)/ActivityPageDuration) % len(s.pages)
	}
	line := s.pages[index]
	interactive := s.reasoningPreview && index == 0
	if !s.animating() {
		return ActivityLine{PaintLine: line}, interactive
	}
	if !s.retryAt.IsZero() {
		remaining := max(0, (int(s.retryAt.UnixMilli())-frame+999)/1000)
		if remaining != s.waitSecond {
			s.waitLine = s.retryLine(s.retryPrefix + fmt.Sprintf(" · in %ds", remaining))
			s.waitSecond = remaining
		}
		line = s.waitLine
		return s.animate(line, frame), interactive
	}
	if !s.waitStart.IsZero() {
		seconds := max(0, (frame-int(s.waitStart.UnixMilli()))/1000)
		if seconds != s.waitSecond {
			s.waitLine = line
			elapsed := " · <1s"
			if (s.brief || s.source.Status.Phase != statuscenter.AgentWaiting) && seconds < longStepSeconds {
				elapsed = "" // most calls and waits end sooner
			} else if seconds > 0 {
				elapsed = " · " + rendering.FormatThinkingDuration(time.Duration(seconds)*time.Second)
			}
			if line.VisibleWidth()+rendering.VisibleWidth(elapsed) <= s.words {
				s.waitLine.Spans = append(append([]RowSpan(nil), line.Spans...), RowSpan{Text: elapsed, Role: ui.ColorActivityText})
			}
			s.waitSecond = seconds
		}
		line = s.waitLine
	}
	return s.animate(line, frame), interactive
}

func (s *ActivityStrip) animating() bool {
	switch s.source.CompactionPhase {
	case "compaction_completed", "compaction_cancelled", "compaction_failed", "compaction_interrupted", "compaction_cancelling":
		return false
	case "compaction_preparing", "compaction_extracting", "compaction_retrying", "compaction_committing":
		return s.source.Active
	}
	switch s.source.Status.Phase {
	case statuscenter.AgentIdle, statuscenter.AgentCancelling, statuscenter.AgentCancelled, statuscenter.AgentCompleted, statuscenter.AgentFailed, statuscenter.AgentCompactionResult, statuscenter.AgentNeedsAttention, statuscenter.AgentInterrupted:
		return false
	default:
		return s.source.Active
	}
}

func (s *ActivityStrip) animate(line PaintLine, frame int) ActivityLine {
	forward := s.source.TideForward || s.source.ThinkingDisplay.Kind.IsSummary()
	if s.brief {
		return s.live(line, frame, forward)
	}
	return ActivityLine{PaintLine: line, TextTide: true, TideCenter: s.tide.Advance(frame, line.VisibleWidth(), forward)}
}

func stripText(text string) string {
	return strings.Join(strings.Fields(rendering.SanitizeForTerminal(text)), " ")
}
