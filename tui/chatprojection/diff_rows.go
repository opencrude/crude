package chatprojection

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/tools"
	"crude/tui/ui"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/styles"
)

// BuildDiffRows turns a raw unified-diff string into native PaintLines using
// the colour-free structural parser in tui/tools and semantic roles from
// ui.SemanticColor. It preserves the observable behaviour of the former ANSI
// renderer (RenderDiffNoHeader): skip-header, compact-mode context trimming,
// bottom truncation with "+N more changes not shown", line-number gutter with
// alignment, and word-wrapping of long content. Each produced PaintLine is
// prefixed with the tool-body gutter "│ ". Returns nil for empty/unparseable
// input (caller falls back to a plain line).
func BuildDiffRows(raw string, maxLines, maxWidth int) []PaintLine {
	files := tools.ParseUnifiedDiffStruct(raw)
	if len(files) == 0 {
		return nil
	}

	var out []PaintLine
	for fi, file := range files {
		if fi > 0 {
			out = append(out, buildDiffGutterBlank())
		}

		// No header (skipHeader). headerLines = 0.
		allRows := tools.BuildDiffRows(file)
		needCompact := maxLines > 0 && len(allRows) > maxLines
		var rows []tools.DiffRow
		if needCompact {
			rows = tools.TrimDiffContext(allRows, tools.CompactContextLines)
		} else {
			rows = allRows
		}
		rows = normalizeDiffPresentationRows(rows)

		availLines := maxLines
		truncated := false
		truncatedRemaining := 0
		if availLines > 0 && len(rows) > availLines {
			truncatedRemaining = len(rows) - availLines
			rows = rows[:availLines]
			truncated = true
		}

		maxNumWidth := 3
		for _, r := range rows {
			if r.LineNum > 0 {
				w := rendering.VisibleWidth(strconv.Itoa(r.LineNum))
				if w > maxNumWidth {
					maxNumWidth = w
				}
			}
		}

		gutterWidth := maxNumWidth + 3 + 2 // numStr + " │ " + "IND "
		contentWidth := max(maxWidth-gutterWidth, 10)

		for _, r := range rows {
			if r.Ellipsis {
				out = append(out, buildDiffEllipsisRow(maxNumWidth))
				continue
			}
			out = append(out, buildDiffContentRows(r, maxNumWidth, contentWidth)...)
		}

		if truncated {
			out = append(out, buildDiffTruncationRow(maxNumWidth, truncatedRemaining))
		}
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

// BuildBandedDiffRows renders a unified diff in Crude's compact banded format:
// no fences, no file/hunk headers: just right-aligned dim line numbers, a
// tight `+`/`-` indicator column, and per-line background bands (full-width
// green for additions, red for deletions) so changes read as colored stripes.
// Context lines render without a band; trimmed gaps render as untinted `···`.
// The band is padded to `totalWidth` so tinted rows span the full painted row.
// When expanded is false the preview is budgeted and a "+N more changes"
// footer reports the hidden remainder.
func BuildBandedDiffRows(raw string, textWidth, totalWidth int, expanded bool) []PaintLine {
	rows, _ := buildBandedDiffRows(raw, textWidth, totalWidth, expanded, ui.FileLabels{})
	return rows
}

// buildBandedDiffRows also reports whether syntax colors are still being
// prepared off the UI goroutine; such rows paint uncolored until then.
func buildBandedDiffRows(raw string, textWidth, totalWidth int, expanded bool, labels ui.FileLabels) ([]PaintLine, bool) {
	files := tools.ParseUnifiedDiffStruct(raw)
	if len(files) == 0 {
		return nil, false
	}
	syntaxPending := false
	// The synchronous lexing budget is the whole row's, across its files.
	syncBudget := diffSyntaxSyncBytes

	const previewDiffRows = 24
	var all []PaintLine
	// owner maps each painted row to the diff line it shows (-1 for chrome),
	// so a preview footer counts the changed lines it hides, not wrap rows.
	var owner []int
	logical := 0
	cut := false // a diff line was skipped or only partly painted
	full := func() bool { return !expanded && len(all) >= previewDiffRows }
	for fi, file := range files {
		rows := tools.BuildDiffRows(file)
		if len(rows) > 0 && tools.CompactContextLines > 0 {
			rows = tools.TrimDiffContext(rows, tools.CompactContextLines)
		}
		if full() {
			// Beyond the preview nothing is normalized, measured or lexed: the
			// footer only needs how many diff lines stay hidden.
			for _, r := range rows {
				if !r.Ellipsis {
					logical++
					cut = true
				}
			}
			continue
		}
		if fi > 0 {
			all = append(all, buildDiffGutterBlank())
			owner = append(owner, -1)
		}
		if len(files) > 1 && file.Path != "" && !full() {
			for _, heading := range diffFileHeadings(file.Path, totalWidth, labels) {
				if full() {
					break
				}
				all = append(all, heading)
				owner = append(owner, -1)
			}
		}
		rows = normalizeDiffPresentationRows(rows)
		maxNumWidth := 1
		for _, r := range rows {
			if r.Kind == tools.DiffLineDeletion {
				if r.OldLine > 0 {
					w := rendering.VisibleWidth(strconv.Itoa(r.OldLine))
					if w > maxNumWidth {
						maxNumWidth = w
					}
				}
				continue
			}
			if r.LineNum > 0 {
				w := rendering.VisibleWidth(strconv.Itoa(r.LineNum))
				if w > maxNumWidth {
					maxNumWidth = w
				}
			}
		}
		maxNumWidth = min(maxNumWidth, max(1, textWidth-4))

		contentWidth := max(1, textWidth-maxNumWidth-3)
		var lexer chroma.Lexer
		var syntaxCache map[diffSyntaxKey][]RowSpan
		lexer = rendering.MatchLexer(file.Path)
		if lexer != nil {
			syntaxCache = make(map[diffSyntaxKey][]RowSpan)
		}

		// Plan the painted rows first so the file's shown lines are lexed in
		// one pass rather than one lexer run per row.
		type plannedRow struct {
			row      tools.DiffRow
			segments []string
			line     int
		}
		var planned []plannedRow
		rowsAfter := len(all)
		for _, r := range rows {
			if r.Ellipsis {
				if expanded || rowsAfter < previewDiffRows {
					planned = append(planned, plannedRow{row: r, line: -1})
					rowsAfter++
				}
				continue
			}
			line := logical
			logical++
			if !expanded && rowsAfter >= previewDiffRows {
				cut = true
				continue
			}
			segments := []string{r.Content}
			if rendering.VisibleWidth(r.Content) > contentWidth {
				segments = rendering.WrapCode(r.Content, contentWidth)
			}
			if !expanded && len(segments) > previewDiffRows-rowsAfter {
				segments = segments[:previewDiffRows-rowsAfter]
				cut = true
			}
			planned = append(planned, plannedRow{row: r, segments: segments, line: line})
			rowsAfter += len(segments)
		}
		if lexer != nil {
			var texts []string
			for _, p := range planned {
				texts = append(texts, p.segments...)
			}
			if !prepareDiffSyntax(lexer, texts, syntaxCache, &syncBudget) {
				syntaxPending = true
			}
		}
		for _, p := range planned {
			if p.line < 0 {
				all = append(all, buildDiffEllipsisRow(maxNumWidth))
				owner = append(owner, -1)
				continue
			}
			for range p.segments {
				owner = append(owner, p.line)
			}
			all = append(all, buildBandedDiffContentRows(p.row, lexer, syntaxCache, p.segments, maxNumWidth, totalWidth)...)
		}
	}
	// The preview fits only when every diff line was painted in full within
	// the budget; otherwise one row yields to the footer.
	if !expanded && (cut || len(all) > previewDiffRows) {
		shown := previewDiffRows - 1
		out := append([]PaintLine(nil), all[:shown]...)
		return append(out, buildDiffTruncationRow(0, logical-(lastOwner(owner[:shown])+1))), syntaxPending
	}
	if len(all) == 0 {
		return nil, false
	}
	return all, syntaxPending
}

// lastOwner is the last diff line any painted row shows, or -1.
func lastOwner(owner []int) int {
	for _, o := range slices.Backward(owner) {
		if o >= 0 {
			return o
		}
	}
	return -1
}

// normalizeDiffPresentationRows removes block-local common indentation and
// maps four source indentation columns to two display columns. Ellipsis rows
// split independently-normalized blocks; source content is never mutated.
func normalizeDiffPresentationRows(rows []tools.DiffRow) []tools.DiffRow {
	out := append([]tools.DiffRow(nil), rows...)
	start := 0
	for start < len(out) {
		for start < len(out) && out[start].Ellipsis {
			start++
		}
		end := start
		for end < len(out) && !out[end].Ellipsis {
			end++
		}
		normalizeDiffPresentationBlock(out[start:end])
		start = end
	}
	return out
}

func normalizeDiffPresentationBlock(rows []tools.DiffRow) {
	common := -1
	expanded := make([]string, len(rows))
	for i, row := range rows {
		expanded[i] = rendering.ExpandTabs(row.Content, 4)
		if strings.TrimSpace(expanded[i]) == "" {
			continue
		}
		indent := len(expanded[i]) - len(strings.TrimLeft(expanded[i], " "))
		if common < 0 || indent < common {
			common = indent
		}
	}
	if common < 0 {
		common = 0
	}
	for i := range rows {
		if strings.TrimSpace(expanded[i]) == "" {
			rows[i].Content = ""
			continue
		}
		indent := len(expanded[i]) - len(strings.TrimLeft(expanded[i], " "))
		relative := max(0, indent-common)
		displayIndent := (relative/4)*2 + relative%4
		rows[i].Content = strings.Repeat(" ", displayIndent) + expanded[i][indent:]
	}
}

// buildBandedDiffContentRows renders one diff row with the tight gutter and
// full-width band. Long content hard-wraps with continuation rows that keep
// the band and blank the number/sign columns.
func buildBandedDiffContentRows(r tools.DiffRow, lexer chroma.Lexer, syntaxCache map[diffSyntaxKey][]RowSpan, segments []string, maxNumWidth, totalWidth int) []PaintLine {
	numStr := ""
	// Deletions reference the old-file line; additions/context reference the
	// new-file line. This gives each changed row a meaningful gutter.
	if r.Kind == tools.DiffLineDeletion {
		if r.OldLine > 0 {
			numStr = strconv.Itoa(r.OldLine)
		}
	} else if r.LineNum > 0 {
		numStr = strconv.Itoa(r.LineNum)
	}
	paddedNum := fmt.Sprintf("%*s", maxNumWidth, numStr)

	indicator := " "
	contentRole := ui.ColorDiffContext
	indicatorRole := ui.ColorMuted
	band := ui.SemanticColor(0)
	bandSet := false
	switch r.Kind {
	case tools.DiffLineAddition:
		indicator = "+"
		contentRole = ui.ColorDiffAddition
		indicatorRole = ui.ColorDiffAddition
		band = ui.ColorDiffAdditionBg
		bandSet = true
	case tools.DiffLineDeletion:
		indicator = "-"
		contentRole = ui.ColorDiffDeletion
		indicatorRole = ui.ColorDiffDeletion
		band = ui.ColorDiffDeletionBg
		bandSet = true
	case tools.DiffLineContext:
		indicator = " "
		contentRole = ui.ColorDiffContext
		indicatorRole = ui.ColorMuted
	}

	out := make([]PaintLine, 0, len(segments))
	for si, seg := range segments {
		sign := indicator
		blankNum := paddedNum
		if si > 0 {
			sign = " "
			blankNum = strings.Repeat(" ", len(paddedNum))
		}
		content := syntaxDiffSpans(lexer, seg, contentRole, syntaxCache)
		// Copy the shared syntax once into this row, including room for
		// the four gutter spans and the trailing band.
		spans := make([]RowSpan, 4, 5+len(content))
		spans[0] = RowSpan{Text: "│ ", Role: ui.ColorBorder}
		spans[1] = RowSpan{Text: blankNum, Role: ui.ColorMuted}
		spans[2] = RowSpan{Text: " ", Role: ui.ColorMuted}
		spans[3] = RowSpan{Text: sign + " ", Role: indicatorRole}
		spans = append(spans, content...)
		pl := PaintLine{Spans: spans}
		if bandSet {
			pl = bandPaintLine(pl, band, totalWidth)
		}
		out = append(out, pl)
	}
	return out
}

type diffSyntaxKey struct {
	text string
	role ui.SemanticColor
}

func syntaxDiffSpans(lexer chroma.Lexer, text string, fallback ui.SemanticColor, cache map[diffSyntaxKey][]RowSpan) []RowSpan {
	if lexer == nil {
		return []RowSpan{{Text: text, Role: fallback}}
	}
	if spans, ok := cache[diffSyntaxKey{text, fallback}]; ok {
		return spans
	}
	tokens, ok := cache[diffSyntaxKey{text: text, role: tokensRole}]
	if !ok {
		pretokenizeDiffSegments(lexer, []string{text}, cache)
		tokens = cache[diffSyntaxKey{text: text, role: tokensRole}]
	}
	if len(tokens) == 0 {
		return []RowSpan{{Text: text, Role: fallback}}
	}
	spans := make([]RowSpan, len(tokens))
	for i, token := range tokens {
		token.Role = fallback
		spans[i] = token
	}
	if cache != nil && len(cache) < 512 {
		cache[diffSyntaxKey{text, fallback}] = spans
	}
	return spans
}

// tokensRole keys a segment's colored tokens before a row role is applied.
const tokensRole = ui.SemanticColor(255)

// pretokenizeDiffSegments lexes the shown segments of one file in a single
// pass and records each segment's colored tokens. One lexer run per row cost
// roughly 90µs of regexp setup; joined, the file's rows share it. Tokens that
// span a line break are split at it.
func pretokenizeDiffSegments(lexer chroma.Lexer, texts []string, cache map[diffSyntaxKey][]RowSpan) {
	if lexer == nil || cache == nil || len(texts) == 0 {
		return
	}
	pending := pendingDiffSegments(texts, cache)
	for i, tokens := range lexDiffLines(lexer, strings.Join(pending, "\n"), len(pending)) {
		cache[diffSyntaxKey{text: pending[i], role: tokensRole}] = tokens
	}
}

// pendingDiffSegments lists the distinct single-line segments without
// tokens yet, in first-seen order.
func pendingDiffSegments(texts []string, cache map[diffSyntaxKey][]RowSpan) []string {
	var pending []string
	seen := make(map[string]bool, len(texts))
	for _, text := range texts {
		if _, ok := cache[diffSyntaxKey{text: text, role: tokensRole}]; ok || seen[text] || strings.Contains(text, "\n") {
			continue
		}
		seen[text] = true
		pending = append(pending, text)
	}
	return pending
}

// lexDiffLines lexes lines joined in one pass and returns each line's colored
// tokens. It touches no shared state, so it may run off the UI goroutine.
func lexDiffLines(lexer chroma.Lexer, text string, count int) [][]RowSpan {
	out := make([][]RowSpan, count)
	if lexer == nil || count == 0 {
		return out
	}
	iterator, err := chroma.Coalesce(lexer).Tokenise(nil, text)
	if err != nil {
		return out
	}
	style := styles.Get("github-dark")
	if style == nil {
		style = styles.Fallback
	}
	colors := make(map[chroma.TokenType]RowSpan)
	line, current := 0, []RowSpan(nil)
	flush := func() {
		if line < count {
			out[line] = current
		}
		line, current = line+1, nil
	}
	for token := iterator(); token != chroma.EOF; token = iterator() {
		template, ok := colors[token.Type]
		if !ok {
			if entry := style.Get(token.Type); entry.Colour.IsSet() {
				template.FGColor = rendering.LipglossColorToCell(entry.Colour.String())
				template.FGSet = !template.FGColor.IsDefault()
			}
			colors[token.Type] = template
		}
		for value := token.Value; ; {
			part, rest, broke := strings.Cut(value, "\n")
			if part != "" {
				span := template
				span.Text = part
				current = append(current, span)
			}
			if !broke {
				break
			}
			flush()
			value = rest
		}
	}
	for line < count {
		flush()
	}
	return out
}

// bandPaintLine takes ownership of a newly built row's spans. Extend the tint
// to the scrollbar gutter without copying the row again.
func bandPaintLine(pl PaintLine, band ui.SemanticColor, totalWidth int) PaintLine {
	// Keep the outer Crude gutter untinted; number/sign/content and trailing
	// cells share one semantic band.
	for i := 1; i < len(pl.Spans); i++ {
		pl.Spans[i].BgRole = band
		pl.Spans[i].BgSet = true
	}
	if pad := totalWidth - pl.VisibleWidth(); pad > 0 {
		pl.Spans = append(pl.Spans, RowSpan{Text: strings.Repeat(" ", pad), Role: ui.ColorFg, BgRole: band, BgSet: true})
	}
	return pl
}

// buildDiffGutterBlank returns the inter-file blank row.
func buildDiffGutterBlank() PaintLine {
	return PaintLine{Spans: []RowSpan{{Text: "│ ", Role: ui.ColorBorder}}}
}

// diffFileHeadings changes only the label. The lexer and the link retain
// the original filename, including when a long path wraps across rows.
func diffFileHeadings(path string, width int, labels ui.FileLabels) []PaintLine {
	// Diff names are literal, not URL-encoded Markdown destinations.
	target := strings.ReplaceAll(strings.ReplaceAll(path, "%", "%25"), "#", "%23")
	link := cell.NewLink(target, "")
	if !link.File() || path == "/dev/null" {
		link = nil
	}
	action := ui.LinkAction(link)
	prefix := "│   "
	if width <= toolBodyGutterWidth {
		prefix = ""
	}
	room := max(1, width-rendering.VisibleWidth(prefix))
	glyph, ink := labels.Tokens.FileIcon(path)
	gap := rendering.VisibleWidth(glyph + ui.IconSpace(glyph))
	if glyph == "" || gap >= room {
		gap = 0
	}
	name := rendering.SanitizeForTerminal(labels.Paths.Relative(path))
	var rows []PaintLine
	for _, part := range rendering.WordWrapRanges(name, room-gap) {
		spans := []RowSpan{{Text: prefix, Role: ui.ColorMuted}}
		if gap > 0 {
			if len(rows) == 0 {
				spans = append(spans, RowSpan{Text: glyph + strings.Repeat(" ", gap-rendering.VisibleWidth(glyph)), FGSet: true, FGColor: ink, Link: link, Action: action})
			} else {
				spans[0].Text += strings.Repeat(" ", gap)
			}
		}
		spans = append(spans, RowSpan{Text: name[part.Start:part.End], Role: ui.ColorDiffFile, Attr: cell.AttrBold, Link: link, Action: action})
		rows = append(rows, PaintLine{Spans: spans})
	}
	return rows
}

// buildDiffEllipsisRow returns an untinted "···" elision row.
func buildDiffEllipsisRow(maxNumWidth int) PaintLine {
	prefix := strings.Repeat(" ", maxNumWidth) + "   ···"
	return PaintLine{Spans: []RowSpan{
		{Text: "│ ", Role: ui.ColorBorder},
		{Text: prefix, Role: ui.ColorMuted},
	}}
}

func buildDiffTruncationRow(maxNumWidth, remaining int) PaintLine {
	msg := fmt.Sprintf("%s   +%d more changes not shown", strings.Repeat(" ", maxNumWidth), remaining)
	return PaintLine{Spans: []RowSpan{
		{Text: "│ ", Role: ui.ColorBorder},
		{Text: msg, Role: ui.ColorMuted},
	}}
}

// buildDiffContentRows renders one diff content row, word-wrapping long
// content. The indicator and content use the diff semantic role for the
// line kind; the line number and separator use Muted (matching the ANSI
// renderer where the gutter uses mutedStyle/sepStyle and the indicator
// switches to the line-kind style).
func buildDiffContentRows(r tools.DiffRow, maxNumWidth, contentWidth int) []PaintLine {
	numStr := ""
	if r.LineNum > 0 {
		numStr = strconv.Itoa(r.LineNum)
	}
	paddedNum := fmt.Sprintf("%*s", maxNumWidth, numStr)

	indicator := " "
	contentRole := ui.ColorDiffContext
	indicatorRole := ui.ColorMuted
	switch r.Kind {
	case tools.DiffLineAddition:
		indicator = "+"
		contentRole = ui.ColorDiffAddition
		indicatorRole = ui.ColorDiffAddition
	case tools.DiffLineDeletion:
		indicator = "─"
		contentRole = ui.ColorDiffDeletion
		indicatorRole = ui.ColorDiffDeletion
	case tools.DiffLineContext:
		indicator = " "
		contentRole = ui.ColorDiffContext
		indicatorRole = ui.ColorMuted
	}

	content := r.Content
	if rendering.VisibleWidth(content) <= contentWidth {
		return []PaintLine{buildOneDiffRow(paddedNum, indicator, content, contentRole, indicatorRole)}
	}
	segs := rendering.WrapCode(content, contentWidth)
	rows := make([]PaintLine, 0, len(segs))
	for si, seg := range segs {
		if si == 0 {
			rows = append(rows, buildOneDiffRow(paddedNum, indicator, seg, contentRole, indicatorRole))
		} else {
			// Continuation: blank line number, blank indicator, content only.
			blankNum := strings.Repeat(" ", maxNumWidth)
			rows = append(rows, PaintLine{Spans: []RowSpan{
				{Text: "│ ", Role: ui.ColorBorder},
				{Text: blankNum, Role: ui.ColorMuted},
				{Text: " │ ", Role: ui.ColorMuted},
				{Text: "  ", Role: ui.ColorMuted},
				{Text: seg, Role: contentRole},
			}})
		}
	}
	return rows
}

func buildOneDiffRow(paddedNum, indicator, content string, contentRole, indicatorRole ui.SemanticColor) PaintLine {
	return PaintLine{Spans: []RowSpan{
		{Text: "│ ", Role: ui.ColorBorder},
		{Text: paddedNum, Role: ui.ColorMuted},
		{Text: " │ ", Role: ui.ColorMuted},
		{Text: indicator + " ", Role: indicatorRole},
		{Text: content, Role: contentRole},
	}}
}

// PlanViewData is the neutral projection of one persisted plan, serialized in
// canonical update_plan/get_plan tool results. The renderer coalesces cards by
// plan id rather than parsing presentation text.
type PlanViewData struct {
	ID          string         `json:"id"`
	Revision    uint64         `json:"revision"`
	Objective   string         `json:"objective"`
	Status      string         `json:"status"`
	Explanation string         `json:"explanation"`
	Steps       []PlanStepView `json:"steps"`
}

// PlanStepView is one step within a PlanViewData card.
type PlanStepView struct {
	ID          string   `json:"id"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	DependsOn   []string `json:"depends_on,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

// BuildPlanViewRows renders a first-class plan card from canonical plan JSON.
// It replaces the formatted-box parser for update_plan tool messages: each step
// becomes a single row with a semantic status marker, and the header carries
// the objective + status. Returns nil when the payload is not a valid plan.
func BuildPlanViewRows(raw string, contentWidth int, nerd bool) []PaintLine {
	view, ok := parsePlanView(raw)
	if !ok {
		return nil
	}
	return buildPlanViewBody(view, max(1, contentWidth), false, nerd)
}

// BuildPlanViewRowsCollapsed renders the collapsed ("unopened") plan card: a
// windowed slice centered on the live step: the current in_progress step (or
// the next pending one) plus its immediate neighbours; because what is
// happening now matters more to a reader than steps finished hours ago. Rows
// hidden on either side are summarized by count.
func BuildPlanViewRowsCollapsed(raw string, contentWidth int, nerd bool) []PaintLine {
	view, ok := parsePlanView(raw)
	if !ok {
		return nil
	}
	return buildPlanViewBody(view, max(1, contentWidth), true, nerd)
}

func buildPlanViewBody(view *PlanViewData, contentWidth int, collapsed, nerd bool) []PaintLine {
	var out []PaintLine
	// Header rows: "│   Plan: <objective> n of m". The objective is
	// the banner a reader scans first, so it wraps instead of truncating.
	out = append(out, buildPlanViewHeader(view, contentWidth)...)
	if view.Explanation != "" {
		for _, line := range rendering.WrapText(view.Explanation, max(1, contentWidth-4)) {
			out = append(out, PaintLine{Spans: []RowSpan{
				{Text: "│   ", Role: ui.ColorBorder},
				{Text: line, Role: ui.ColorMuted, Attr: cell.AttrItalic},
			}})
		}
	}
	steps := planDisplaySteps(view)
	if collapsed && view.Status != "completed" && view.Status != "cancelled" {
		lo, hi, windowed := planWindowBounds(steps)
		if windowed && lo > 0 {
			out = append(out, planWindowSummaryLine(lo, "earlier"))
		}
		if windowed {
			steps = steps[lo:hi]
		}
		for _, step := range steps {
			out = append(out, buildPlanViewStep(step, contentWidth, true, nerd)...)
		}
		if windowed && hi < len(view.Steps) {
			out = append(out, planWindowSummaryLine(len(view.Steps)-hi, "remaining"))
		}
	} else {
		for _, step := range steps {
			out = append(out, buildPlanViewStep(step, contentWidth, collapsed, nerd)...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// planWindowSteps is the minimum number of steps a collapsed card shows before
// hiding anything: the live step with two neighbours on each side, widened at
// either end so a window near the start or end of the plan never shrinks below
// a readable height. A reader skimming a banner needs context around the live
// step, not a keyhole view of it.
const planWindowSteps = 5

// planWindowBounds picks the collapsed-presentation step window: the currently
// in_progress step (falling back to the first pending one, then to the latest
// touched step) surrounded by enough neighbours to reach planWindowSteps rows.
// Short plans and plans with no live step show everything.
func planWindowBounds(steps []PlanStepView) (int, int, bool) {
	if len(steps) <= planWindowSteps {
		return 0, 0, false
	}
	cur := -1
	for i, step := range steps {
		if step.Status == "in_progress" {
			cur = i
			break
		}
	}
	if cur < 0 {
		for i, step := range steps {
			if step.Status == "pending" {
				cur = i
				break
			}
		}
	}
	if cur < 0 {
		// No live step (a finished, failed, or cancelled plan): anchor on the
		// most recently touched step so the tail of the work stays visible.
		for i, step := range slices.Backward(steps) {
			if step.Status != "pending" {
				cur = i
				break
			}
		}
	}
	if cur < 0 {
		return 0, 0, false
	}
	lo := cur - planWindowSteps/2
	hi := lo + planWindowSteps
	if lo < 0 {
		lo, hi = 0, planWindowSteps
	}
	if hi > len(steps) {
		hi, lo = len(steps), len(steps)-planWindowSteps
	}
	return lo, hi, true
}

func planDisplaySteps(view *PlanViewData) []PlanStepView {
	steps := append([]PlanStepView(nil), view.Steps...)
	if view.Status != "cancelled" {
		return steps
	}
	reason := tools.CollapseLine(view.Explanation)
	for i := range steps {
		if steps[i].Status != "pending" && steps[i].Status != "in_progress" {
			continue
		}
		steps[i].Status = "cancelled"
		if tools.CollapseLine(steps[i].Reason) == "" {
			steps[i].Reason = reason
		}
	}
	return steps
}

func planWindowSummaryLine(n int, position string) PaintLine {
	noun := "steps"
	if n == 1 {
		noun = "step"
	}
	return PaintLine{Spans: []RowSpan{
		{Text: "│   ", Role: ui.ColorBorder},
		{Text: fmt.Sprintf("⋯ %d %s %s", n, position, noun), Role: ui.ColorMuted, Attr: cell.AttrItalic},
	}}
}

func parsePlanView(raw string) (*PlanViewData, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var view PlanViewData
	if err := json.Unmarshal([]byte(raw), &view); err == nil && view.ID != "" && len(view.Steps) > 0 {
		return &view, true
	}
	var envelope struct {
		Plan        PlanViewData `json:"plan"`
		CurrentPlan PlanViewData `json:"current_plan"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return nil, false
	}
	for _, candidate := range []PlanViewData{envelope.Plan, envelope.CurrentPlan} {
		if candidate.ID != "" && len(candidate.Steps) > 0 {
			copy := candidate
			return &copy, true
		}
	}
	return nil, false
}

// buildPlanViewHeader renders the card banner rows: "│   Plan: <objective>
// (<status> · done/total)". The objective is never truncated: it wraps with a
// hanging indent aligned under the objective's first word, and the status
// suffix trails the final row (or starts its own row when it does not fit), so
// a long title stays completely visible in both compact and expanded form.
func buildPlanViewHeader(view *PlanViewData, contentWidth int) []PaintLine {
	status := view.Status
	if status == "" {
		status = "active"
	}
	done := 0
	for _, step := range planDisplaySteps(view) {
		if step.Status == "completed" {
			done++
		}
	}
	objective := tools.CollapseLine(view.Objective)
	if objective == "" {
		objective = "(untitled plan)"
	}
	type headerWord struct {
		text string
		role ui.SemanticColor
		attr cell.Attrs
	}
	const prefix = "Plan:"
	words := []headerWord{{text: prefix, role: ui.ColorMuted}}
	for word := range strings.FieldsSeq(objective) {
		words = append(words, headerWord{text: word, role: ui.ColorFg, attr: cell.AttrBold})
	}
	suffix := fmt.Sprintf("%d of %d", done, len(view.Steps))
	if status != "active" {
		suffix += " · " + status
	}
	suffixRole := planStatusRole(status)
	for word := range strings.FieldsSeq(suffix) {
		words = append(words, headerWord{text: word, role: suffixRole})
	}

	const gutter = "│   "
	avail := max(1, contentWidth-rendering.VisibleWidth(gutter))
	indent := strings.Repeat(" ", rendering.VisibleWidth(prefix))
	var rows []PaintLine
	cur := []RowSpan{{Text: gutter, Role: ui.ColorBorder}}
	curWidth := 0
	newRow := func() {
		rows = append(rows, PaintLine{Spans: cur})
		cur = []RowSpan{{Text: gutter, Role: ui.ColorBorder}, {Text: indent, Role: ui.ColorMuted}}
		curWidth = rendering.VisibleWidth(indent)
	}
	for _, word := range words {
		for _, chunk := range planTextChunks(word.text, avail) {
			chunkWidth := rendering.VisibleWidth(chunk)
			space := 0
			if curWidth > 0 {
				space = 1
			}
			if curWidth+space+chunkWidth > avail && curWidth > 0 {
				newRow()
				space = 0
			}
			if space == 1 {
				cur = append(cur, RowSpan{Text: " ", Role: ui.ColorMuted})
				curWidth++
			}
			cur = append(cur, RowSpan{Text: chunk, Role: word.role, Attr: word.attr})
			curWidth += chunkWidth
		}
	}
	rows = append(rows, PaintLine{Spans: cur})
	return rows
}

// planTextChunks splits one token wider than the row into hard-wrapped
// pieces, so even an unbroken token stays fully visible; shared by the header
// objective words and the expanded step text.
func planTextChunks(word string, width int) []string {
	if rendering.VisibleWidth(word) <= width {
		return []string{word}
	}
	return rendering.HardWrap(word, width)
}

// buildPlanViewStep renders one step. Compact keeps the banner contract of
// exactly one elided row per step. Expanded is the reading view: the step's
// full text (description plus any result or reason) wraps across rows with a
// hanging indent aligned under the text, so nothing a step carries stays
// hidden behind an ellipsis.
func buildPlanViewStep(step PlanStepView, contentWidth int, collapsed, nerd bool) []PaintLine {
	marker, role := planStepMarker(step.Status, nerd)
	// Settled work is quiet, and its text stays easy to read; the mark says
	// whether it completed, skipped, or cancelled.
	textRole := ui.ColorFg
	if step.Status == "completed" || step.Status == "skipped" || step.Status == "cancelled" {
		textRole = ui.ColorMuted
	}
	text := planStepText(step)
	// Every step text starts on one column, as wide as an icon needs.
	mark := paddedIcon(marker, iconColumn(nerd), role)
	avail := max(1, contentWidth-4-rendering.VisibleWidth(mark.Text))
	if collapsed {
		return []PaintLine{{
			Spans: []RowSpan{
				{Text: "│   ", Role: ui.ColorBorder},
				mark,
				{Text: rendering.TruncateLine(text, avail), Role: textRole},
			},
		}}
	}
	chunks := wrapPlanText(text, avail)
	indent := strings.Repeat(" ", rendering.VisibleWidth(mark.Text))
	rows := make([]PaintLine, 0, len(chunks))
	for i, chunk := range chunks {
		lead, leadRole := mark.Text, role
		if i > 0 {
			lead, leadRole = indent, ui.ColorMuted
		}
		rows = append(rows, PaintLine{Spans: []RowSpan{
			{Text: "│   ", Role: ui.ColorBorder},
			{Text: lead, Role: leadRole},
			{Text: chunk, Role: textRole},
		}})
	}
	return rows
}

// planStepText composes a step's full text from its description plus optional
// lifecycle reason. Compact elides this text to one row and expanded wraps it
// whole, so both forms show the same sentence.
func planStepText(step PlanStepView) string {
	description := tools.CollapseLine(step.Description)
	if description == "" {
		description = tools.CollapseLine(step.ID)
	}
	if reason := tools.CollapseLine(step.Reason); reason != "" {
		return description + " (" + reason + ")"
	}
	return description
}

// wrapPlanText word-wraps plan text to width, hard-breaking a single token
// wider than the row so no content can overflow the card.
func wrapPlanText(text string, width int) []string {
	var rows []string
	cur := ""
	for word := range strings.FieldsSeq(text) {
		for _, chunk := range planTextChunks(word, width) {
			switch {
			case cur == "":
				cur = chunk
			case rendering.VisibleWidth(cur)+1+rendering.VisibleWidth(chunk) <= width:
				cur += " " + chunk
			default:
				rows = append(rows, cur)
				cur = chunk
			}
		}
	}
	if cur != "" || len(rows) == 0 {
		rows = append(rows, cur)
	}
	return rows
}

func planStatusRole(status string) ui.SemanticColor {
	switch status {
	case "completed":
		return ui.ColorSuccess
	case "paused":
		return ui.ColorWarning
	case "cancelled":
		return ui.ColorError
	default:
		return ui.ColorAccent2
	}
}

func planStepMarker(status string, nerd bool) (string, ui.SemanticColor) {
	switch status {
	case "completed":
		return ui.SuccessIcon.ForFont(nerd), ui.ColorSuccess
	case "in_progress":
		return ui.ActionIcon{Text: ">", Nerd: "\uea9c"}.ForFont(nerd), ui.ColorAccent2
	case "blocked":
		return ui.WarningIcon.ForFont(nerd), ui.ColorWarning
	case "failed":
		return ui.ErrorIcon.ForFont(nerd), ui.ColorError
	case "skipped":
		return ui.ActionIcon{Text: "-", Nerd: "\ueacc"}.ForFont(nerd), ui.ColorMuted // cod-dash
	case "cancelled":
		return ui.ActionIcon{Text: "/", Nerd: "\uf05e"}.ForFont(nerd), ui.ColorError // fa-ban
	default:
		return ui.ActionIcon{Text: ".", Nerd: "\ueabc"}.ForFont(nerd), ui.ColorMuted
	}
}
