package editor

import (
	"image/color"
	"sort"
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/insight"
)

// reading is where the view stands in the text.
func (e *Editor) reading() ui.Reading {
	return ui.Reading{Top: e.scrollY, Row: e.wrapOffset, Left: e.scrollX, Caret: [2]int{e.cursor.Line, e.cursor.Col}, Revision: e.Revision()}
}

// resize gives the view a new size. The same text stays at the top, and a
// caret that was in view stays in view.
func (e *Editor) resize(w, h int) bool {
	if w == e.viewW && h == e.viewH {
		return false
	}
	e.CancelPointerCapture()
	if e.viewW <= 0 || e.viewH <= 0 {
		e.viewW, e.viewH = w, h
		return false
	}
	home, reveal, same := e.place.Resize(e.reading(), e.inlayCaretVisible(), e.viewW, e.viewH, w, h)
	e.viewW, e.viewH = w, h
	e.scrollY, e.wrapOffset, e.scrollX = home.Top, home.Row, home.Left
	if !same {
		e.pendingReveal = e.pendingReveal || reveal
		e.setScrollRow(min(e.scrollRow(), max(0, e.visualRowCount()-e.bodyHeight())))
	}
	e.place.Settle(e.reading())
	return true
}

func (e *Editor) Render(surf *surface.Surface, ctx ui.PaintContext) {
	if !e.open {
		return
	}
	if e.search != nil && e.search.Open {
		e.ensureSearchCurrent()
	}
	w, h := surf.Width(), surf.Height()
	placed := e.resize(w, h) || e.place.Holds(e.reading())
	if (w < 10 || h < 4) && !e.inline || w < 1 || h < 1 {
		return
	}

	e.refreshFolds()
	bgColor := e.cellColor(e.th.Colors.Bg)
	if e.inline {
		bgColor = e.tokens.Color(ui.ColorSubPaneBg)
	}
	selFgColor, selBgColor := e.tokens.TextSelectionColors(e.cellColor(e.th.Colors.Fg))
	blankCell := cell.NewCell(' ', bgColor, bgColor, 0)
	gutterBg := bgColor
	if e.th.Colors.Gutter != nil {
		gutterBg = e.cellColor(e.th.Colors.Gutter)
	}
	gutterBlank := cell.NewCell(' ', gutterBg, gutterBg, 0)
	gutter := e.gutterGeometry()
	sw := gutter.width
	sbW := e.scrollbarColWidth()
	textW := max(w-sw-sbW, 1)
	bodyH := h
	if e.statusChrome {
		bodyH = h - 1
	}
	if bodyH < 1 {
		bodyH = 1
	}
	if e.syncHorizontalScrollChrome(textW, bodyH) && bodyH > 1 {
		bodyH--
		e.syncHorizontalScrollChrome(textW, bodyH)
	}
	e.syncScrollChrome(bodyH)
	if e.pendingReveal {
		e.revealJump()
	}
	e.revealReviewRows()
	if placed {
		e.place.Settle(e.reading())
	}

	infoColor := e.cellColor(e.th.Colors.Muted)
	diagAttrs := map[int]cell.Attrs{
		DiagError:   cell.AttrUnderline | cell.AttrUndercurl,
		DiagWarning: cell.AttrUnderline | cell.AttrUnderlineDotted,
		DiagInfo:    cell.AttrUnderline,
		DiagHint:    cell.AttrUnderline,
	}

	indentSize := 0
	if e.indentGuides {
		indentSize = e.indentStyle().size
	}
	guideColor := e.tokens.Color(ui.ColorBorder)
	guides := e.newGuideLevels(indentSize)
	buf := surf.Buffer()
	// Every cell is the editor's: rows the body loop does not reach (the
	// horizontal scrollbar row, its corner) must never show what the editor
	// is mounted on, such as a window's popup fill.
	buf.Fill(blankCell)
	sbX := sw + textW
	e.remapDiagnosticPaint()
	bracketFrom, bracketTo, hasBracket := e.matchingBracket()
	showOccurrences := e.occurrenceAtCaret()
	reviewSpans := e.reviewSpans()
	var reviewBg cell.Color
	if len(reviewSpans) > 0 {
		reviewBg = e.cellColor(e.th.Colors.ReviewCommentRange)
	}
	if e.usesRows() {
		previous := -1
		for y := 0; y < bodyH; y++ {
			line := e.rowAt(e.scrollRow() + y).line
			if line != previous && line < e.LineCount() {
				e.ensureChromaColors(line, line+1)
				previous = line
			}
		}
	} else {
		e.ensureChromaColors(e.scrollY, e.scrollY+bodyH)
	}
	var searchIndices []int
	carets := e.caretCells(ctx, sw, sbX, bodyH)
	var blame blamePaint
	if gutter.diagX > 0 {
		blame = e.newBlamePaint()
	}
	for y := 0; y < bodyH; y++ {
		bufY := y
		if bufY >= h {
			break
		}

		row := e.rowAt(e.scrollRow() + y)
		if row.ghostRow > 0 || row.reviewRow > 0 {
			blame.previous = ""
		}
		if row.ghostRow > 0 {
			e.paintGhostRow(buf, bufY, sw, sbX, row, gutterBlank, blankCell, bgColor)
			continue
		}
		if row.reviewRow > 0 {
			e.paintReviewRow(buf, bufY, sw, sbX, row, gutterBlank)
			continue
		}
		lineIdx, startCol := row.line, row.start+e.scrollX
		reviewOnLine := reviewSpansAtLine(reviewSpans, lineIdx)
		rowLine := e.rowLine(row)
		blocks := rowLine.BlocksFrom(e.scrollX)
		clusters, lineVisW, widths, colorMap := e.lineRenderInfo(lineIdx)
		inline := e.inlineLine(lineIdx)
		diags := e.lineDiagnostics(lineIdx)
		spaces := e.whitespaceInfo(lineIdx)
		guideTo := 0
		if indentSize > 0 && row.index == 0 {
			guideTo = guides.level(lineIdx) * indentSize
		}
		guideAt := func(col int) bool { return col < guideTo && col%indentSize == 0 }
		searchIndices = searchIndices[:0]
		// Only external preview marks can arrive out of source order.
		if e.search != nil && e.search.Open && e.search.matcher == nil {
			for i := range e.search.PreviewMatches {
				m := &e.search.PreviewMatches[i]
				if m.Start.Line <= lineIdx && lineIdx <= m.End.Line {
					searchIndices = append(searchIndices, i)
				}
			}
		}
		occurrences := e.lineOccurrences(lineIdx, showOccurrences)
		removeFrom, removeTo, removing := e.ghostRemoval()
		removing = removing && lineIdx >= removeFrom.Line && lineIdx <= removeTo.Line

		ri := 0
		visCol := 0
		for rowLine == nil && ri < len(clusters) && visCol+widths[ri] <= startCol {
			visCol += widths[ri]
			ri++
		}

		lineExists := lineIdx >= 0 && lineIdx < e.buf.LineCount()
		numStr := ""
		if lineExists && row.index == 0 {
			numStr = e.formatLineNum(lineIdx+1+e.lineNumberOffset, gutter.numberW)
		}

		// Determine highest severity diagnostic on this line for the gutter icon.
		lineSev := 0
		for _, d := range diags {
			if row.index != 0 {
				break
			}
			lineSev = insight.HighestDiagnosticSeverity(lineSev, d.severity)
			if lineSev == DiagError {
				break
			}
		}
		gitKind := e.gitKindAt(lineIdx)
		if row.index != 0 {
			gitKind = 0
		}

		bgColor, blankCell := bgColor, blankCell
		if gutter.diagX > 0 {
			e.paintBlame(buf, bufY, gutter.diagX, lineIdx, &blame, gutterBg)
			if blame.previous != "" && blame.previous == blame.hover {
				bgColor = bgColor.Blend(e.tokens.Color(ui.ColorAccent), blameTint)
				blankCell = cell.BlankCell(bgColor)
				buf.FillRect(surface.Rect{X: sw, Y: bufY, W: textW, H: 1}, blankCell)
			}
		}
		for x := max(0, gutter.diagX); x < sbX; x++ {
			if x == gutter.diagX {
				// Diagnostic icon column.
				if lineSev > 0 {
					cluster := ui.DiagnosticGlyph(lineSev, e.tokens.NerdFont())
					iconColor := e.tokens.Color(ui.DiagnosticColor(lineSev))
					buf.Set(x, bufY, cell.NewClusterCell(cluster, max(1, rendering.VisibleWidth(cluster)), iconColor, gutterBg, 0))
				} else {
					buf.Set(x, bufY, gutterBlank)
				}
			} else if x == gutter.foldX {
				glyph := " "
				if row.index == 0 {
					if r, ok := e.foldAt(lineIdx); ok {
						glyph = e.tokens.Glyphs().FoldExpanded
						if containsFold(e.folds.collapsed, r) {
							glyph = e.tokens.Glyphs().FoldCollapsed
						}
					}
				}
				if glyph == " " {
					buf.Set(x, bufY, gutterBlank)
				} else {
					buf.Set(x, bufY, cell.NewClusterCell(glyph, 1, infoColor, gutterBg, 0))
				}
			} else if x >= gutter.numberX && x < gutter.numberX+gutter.numberW {
				index := x - gutter.numberX
				if index < len(numStr) {
					fg := e.cellColor(e.th.Colors.Muted)
					attrs := cell.Attrs(0)
					if lineIdx == e.cursor.Line {
						fg = e.cellColor(e.th.Colors.Fg)
						attrs = cell.AttrBold
					}
					buf.Set(x, bufY, cell.NewCell(rune(numStr[index]), fg, gutterBg, attrs))
				} else {
					buf.Set(x, bufY, gutterBlank)
				}
			} else if x == gutter.railX {
				ch, fg := e.gitGutterCell(gitKind)
				buf.Set(x, bufY, cell.NewCell(ch, fg, gutterBg, 0))
			} else if x == gutter.gapX {
				marker := e.gitDeletionMarkerAt(lineIdx, e.buf.LineCount())
				if row.index != 0 {
					marker = ' '
				}
				fg := gutterBg
				if marker != ' ' {
					color := e.th.Tree.Colors.GitDeleted
					if e.Primary().gitConflicted {
						color = e.th.Tree.Colors.GitConflicted
					}
					fg = e.cellColor(color)
				}
				buf.Set(x, bufY, cell.NewCell(marker, fg, gutterBg, 0))
			} else if x < sw {
				buf.Set(x, bufY, gutterBlank)
			} else {
				cx := x
				vCol := startCol + (cx - sw)
				if rowLine != nil {
					visual := e.scrollX + cx - sw
					for len(blocks) > 0 && visual >= blocks[0].Visual+blocks[0].Width {
						blocks = blocks[1:]
					}
					ri = len(clusters)
					if len(blocks) > 0 && blocks[0].Unit >= 0 {
						block := &blocks[0]
						vCol = row.start + block.Logical + visual - block.Visual
						ri, visCol = block.Unit, row.start+block.Start
						if inline != nil {
							ri = inline.runAt(vCol)
							visCol = inline.Runs[ri].DisplayStart
						}
					}
				} else {
					for ri < len(clusters) && vCol >= visCol+widths[ri] {
						visCol += widths[ri]
						ri++
					}
				}
				if row.continues && vCol >= row.end {
					continue
				}

				sourceCol := vCol
				if inline != nil {
					if ri < len(inline.Runs) && vCol < lineVisW {
						run := inline.Runs[ri]
						if run.HintIndex >= 0 || run.Ghost {
							// A label is not source, even when it contains a
							// matching word, a diagnostic or a selected anchor.
							// It uses the same complete-grapheme clipping as source.
							if vCol == visCol {
								fg, attr := infoColor, cell.AttrItalic
								if run.Ghost {
									fg, attr = e.tokens.Color(ui.ColorMuted), 0
								}
								e.paintGrapheme(buf, cx, bufY, sbX, run.Cluster, run.Width, fg, bgColor, attr, blankCell)
							}
							continue
						}
						sourceCol = run.SourceCol + vCol - visCol
					} else {
						sourceCol = inline.SourceWidth + max(0, vCol-inline.DisplayWidth)
					}
				}
				bracketCell := hasBracket && (lineIdx == bracketFrom.Line && sourceCol == bracketFrom.Col || lineIdx == bracketTo.Line && sourceCol == bracketTo.Col)
				sev := diagSeverityAtCol(diags, sourceCol)
				diagAttr := cell.Attrs(0)
				var diagFg cell.Color
				if sev > 0 {
					diagAttr = diagAttrs[sev]
					diagFg = e.tokens.Color(ui.DiagnosticColor(sev))
				}
				if e.link != nil && e.codeLinkAt(lineIdx, sourceCol) {
					// A Ctrl+hover code link reads as a link: accent ink, plain
					// underline, replacing a diagnostic's squiggle while shown.
					sev, diagFg, diagAttr = 1, e.tokens.Color(ui.ColorAccent), cell.AttrUnderline
				}

				// Determine search highlight for this cell. The
				// current match is rendered with a stronger
				// background; other matches get a softer tint.
				searchMatchIdx, searchIsCurrent := e.searchHighlightAt(lineIdx, sourceCol, searchIndices)
				occurrenceWrite, isOccurrence := occurrenceAt(occurrences, sourceCol)
				if ri < len(clusters) && vCol < visCol+widths[ri] && vCol < lineVisW {
					if vCol == visCol {
						cluster := clusters[ri]
						marker := ""
						if cluster == " " {
							if guideAt(sourceCol) {
								marker = indentGuideGlyph
							} else if e.renderWhitespace == "all" || e.renderWhitespace == "boundary" {
								marker = spaces.marker(sourceCol, e.renderWhitespace == "boundary")
							}
						}
						if marker != "" {
							cluster = marker
						}
						switch {
						case e.isSelected(lineIdx, sourceCol):
							fg := e.cellColor(e.th.Colors.Fg)
							if marker != "" {
								fg = e.tokens.Color(ui.ColorMuted)
							}
							if marker == "" && sourceCol < len(colorMap) && colorMap[sourceCol] != "" {
								fg = rendering.LipglossColorToCell(colorMap[sourceCol])
							}
							fg, bg := e.tokens.TextSelectionColors(fg)
							e.paintGrapheme(buf, cx, bufY, sbX, cluster, widths[ri], fg, bg, diagAttr, blankCell)
						case searchMatchIdx >= 0:
							hlBg := e.searchHighlightBg(searchIsCurrent)
							fg := e.cellColor(e.th.Colors.Fg)
							if marker != "" {
								fg = e.tokens.Color(ui.ColorMuted)
							}
							if marker == "" && sourceCol < len(colorMap) && colorMap[sourceCol] != "" {
								fg = rendering.LipglossColorToCell(colorMap[sourceCol])
							}
							if sev > 0 {
								fg = diagFg
							}
							if cell.ContrastRatio(fg, hlBg) < 4.5 {
								fg = cell.ContrastInk(hlBg)
							}
							e.paintGrapheme(buf, cx, bufY, sbX, cluster, widths[ri], fg, hlBg, diagAttr, blankCell)
						case removing && !positionBefore(Position{Line: lineIdx, Col: sourceCol}, removeFrom) &&
							positionBefore(Position{Line: lineIdx, Col: sourceCol}, removeTo):
							// A suggested replacement strikes the text it removes.
							fg := e.tokens.Color(ui.ColorDiffDeletion)
							e.paintGrapheme(buf, cx, bufY, sbX, cluster, widths[ri], fg, e.tokens.Color(ui.ColorDiffDeletionBg), cell.AttrStrikethrough, blankCell)
						default:
							bg := bgColor
							if isOccurrence {
								bg = e.tokens.OccurrenceFill(occurrenceWrite)
							}
							if len(reviewOnLine) > 0 && reviewContainsColumn(reviewOnLine, lineIdx, sourceCol) {
								bg = reviewBg
							}
							fg := e.cellColor(e.th.Colors.Fg)
							if marker == indentGuideGlyph {
								fg = guideColor
							} else if marker != "" {
								fg = e.tokens.Color(ui.ColorMuted)
							}
							if marker == "" && sourceCol < len(colorMap) && colorMap[sourceCol] != "" {
								fg = rendering.LipglossColorToCell(colorMap[sourceCol])
							}
							if sev > 0 {
								fg = diagFg
							}
							if bracketCell {
								fg = e.tokens.Color(ui.ColorAccent)
								diagAttr |= cell.AttrBold | cell.AttrUnderline
							}
							e.paintGrapheme(buf, cx, bufY, sbX, cluster, widths[ri], fg, bg, diagAttr, blankCell)
						}
					} else if cx-(vCol-visCol) < sw {
						switch {
						case e.isSelected(lineIdx, sourceCol):
							buf.Set(cx, bufY, cell.NewCell(' ', selFgColor, selBgColor, 0))
						case searchMatchIdx >= 0:
							hlBg := e.searchHighlightBg(searchIsCurrent)
							fg := e.cellColor(e.th.Colors.Fg)
							if sev > 0 {
								fg = diagFg
							}
							if cell.ContrastRatio(fg, hlBg) < 4.5 {
								fg = cell.ContrastInk(hlBg)
							}
							buf.Set(cx, bufY, cell.NewCell(' ', fg, hlBg, diagAttr))
						default:
							fg := bgColor
							bg := bgColor
							if sev > 0 {
								fg = diagFg
							}
							if len(reviewOnLine) > 0 && reviewContainsColumn(reviewOnLine, lineIdx, sourceCol) {
								bg = reviewBg
							}
							buf.Set(cx, bufY, cell.NewCell(' ', fg, bg, diagAttr))
						}
					}
				} else {
					switch {
					case e.isSelected(lineIdx, sourceCol):
						buf.Set(cx, bufY, cell.NewCell(' ', selFgColor, selBgColor, 0))
					case searchMatchIdx >= 0:
						hlBg := e.searchHighlightBg(searchIsCurrent)
						buf.Set(cx, bufY, cell.NewCell(' ', cell.ContrastInk(hlBg), hlBg, 0))
					default:
						if guideAt(sourceCol) {
							buf.Set(cx, bufY, cell.NewClusterCell(indentGuideGlyph, 1, guideColor, bgColor, 0))
						} else {
							buf.Set(cx, bufY, blankCell)
						}
					}
				}
			}
		}
		buf.PresentVisualLine(sw, bufY, textW, e.scrollX, rowLine)
		if r, ok := e.foldAt(lineIdx); ok && row.index == 0 && containsFold(e.folds.collapsed, r) {
			label := " … " + strconv.Itoa(r.End-r.Start) + " lines"
			if r.End-r.Start == 1 {
				label = " … 1 line"
			}
			start := max(sw, min(sw+lineVisW-startCol, sbX-rendering.VisibleWidth(label)))
			buf.WriteString(start, bufY, rendering.TruncateVisual(label, max(0, sbX-start), "…"), infoColor, bgColor, 0)
		}
		if row.continues && !e.wrapMarksHidden {
			buf.Set(sbX-1, bufY, cell.NewCell(ui.FirstRune(e.tokens.Glyphs().WrapContinuation, '↩'), infoColor, bgColor, 0))
		}
		// A caret past the text can sit on chrome (the wrap mark, a fold
		// label); it stays visible on top of it.
		for _, c := range carets {
			if c.y != bufY {
				continue
			}
			ui.PaintBlockCursor(buf, c.x, bufY, e.tokens.Color(ui.ColorCursor), bgColor)
		}
	}
	// The gutter runs the full body height, past the last line and beside
	// the horizontal scrollbar.
	gutterEnd := h
	if e.statusChrome {
		gutterEnd = h - 1
	}
	for y := bodyH; y < gutterEnd; y++ {
		for x := range sw {
			buf.Set(x, y, gutterBlank)
		}
	}
	e.paintScrollbar(buf, sbX, bodyH)
	e.paintHorizontalScrollbar(buf, sw, bodyH, textW)

	if e.statusChrome {
		statusY := h - 1
		if statusY >= 0 {
			statusStr := e.renderStatusLine(w)
			statusRunes := []rune(statusStr)
			for x := range w {
				if x < len(statusRunes) {
					buf.Set(x, statusY, cell.NewCell(statusRunes[x], e.cellColor(e.th.Colors.Muted), e.cellColor(e.th.Colors.Border), 0))
				} else {
					buf.Set(x, statusY, blankCell)
				}
			}
		}
	}
}

func diagSeverityAtCol(diags []diagSpan, col int) int {
	severity := 0
	for _, d := range diags {
		if col >= d.startCol && col < d.endCol {
			severity = insight.HighestDiagnosticSeverity(severity, d.severity)
			if severity == DiagError {
				break
			}
		}
	}
	return severity
}

func (e *Editor) gutterWidth() int {
	return e.gutterGeometry().width
}

type gutterGeometry struct {
	diagX   int
	foldX   int
	numberX int
	numberW int
	railX   int
	gapX    int
	width   int
}

func (e *Editor) gutterGeometry() gutterGeometry {
	lineCount := e.buf.LineCount() + e.lineNumberOffset
	digits := 1
	for n := lineCount; n >= 10; n /= 10 {
		digits++
	}
	if e.inline {
		g := gutterGeometry{diagX: -1, foldX: -1, railX: -1, gapX: -1}
		if !e.hideLineNumbers && e.viewW > digits+2 {
			g.numberW = digits
			g.width = digits + 1
		}
		return g
	}
	if digits < 2 {
		digits = 2
	}
	if e.hideLineNumbers {
		digits = 0
	}
	// Fixed lanes prevent source movement while diagnostics/Git arrive:
	// diagnostic, right-aligned number, change rail, deletion/source gap.
	diagWidth := 1
	if e.tokens.NerdFont() {
		for _, sev := range [...]int{DiagError, DiagWarning, DiagInfo, DiagHint} {
			diagWidth = max(diagWidth, rendering.VisibleWidth(ui.DiagnosticGlyph(sev, true)))
		}
	}
	blameW := e.blameWidth()
	numberX := blameW + diagWidth + 1
	railX := numberX + digits + 1
	return gutterGeometry{diagX: blameW, foldX: numberX - 1, numberX: numberX, numberW: digits, railX: railX, gapX: railX + 1, width: railX + 2}
}

// GutterWidth is the painted left chrome width in columns.
func (e *Editor) GutterWidth() int { return e.gutterWidth() }

func (e *Editor) formatLineNum(n int, width int) string {
	s := strconv.Itoa(n)
	if len(s) > width {
		s = s[len(s)-width:]
	}
	return strings.Repeat(" ", max(0, width-len(s))) + s
}

func (e *Editor) renderStatusLine(w int) string {
	lc := e.buf.LineCount()
	left := e.title
	if e.Modified() {
		left += " ●"
	}
	errs, warns, hints := e.DiagnosticCounts()
	if counts := ui.DiagnosticSummary(errs, warns, hints, e.tokens.NerdFont()); counts != "" {
		left += "  " + counts
	}
	right := strconv.Itoa(e.cursor.Line+1) + ":" + strconv.Itoa(e.cursor.Col+1) + "  " + strconv.Itoa(lc) + "L"
	padding := max(w-rendering.VisibleWidth(left)-rendering.VisibleWidth(right)-2, 1)
	return " " + left + strings.Repeat(" ", padding) + right + " "
}

func (e *Editor) lineGeomInfo(lineIdx int) (runes []rune, totalW int, widths []int) {
	if lineIdx < 0 {
		return nil, 0, nil
	}
	// A view of the buffer, not a copy: every row of every frame asks for
	// its line geometry, often more than once.
	b, err := e.buf.lineView(lineIdx)
	if err != nil {
		return nil, 0, nil
	}
	if e.lineGeomCache != nil {
		// string(b) here is an allocation-free compile-time comparison, so the
		// cache hit (the per-frame steady path) allocates nothing at all; the
		// string is only materialized on a miss.
		if cached := e.lineGeomCache[lineIdx]; cached != nil && cached.raw == string(b) {
			return cached.runes, cached.totalW, cached.widths
		}
	}
	raw := string(b)
	clusters, runes, widths, totalW := lineDisplayGeometryWithClusters(raw, e.TabWidth())
	if e.lineGeomCache == nil {
		e.lineGeomCache = make(map[int]*lineGeomCache, 128)
	}
	if len(e.lineGeomCache) > 512 {
		clear(e.lineGeomCache)
	}
	e.lineGeomCache[lineIdx] = &lineGeomCache{
		raw:      raw,
		clusters: clusters,
		runes:    runes,
		widths:   widths,
		totalW:   totalW,
	}
	return runes, totalW, widths
}

func (e *Editor) lineRenderInfo(lineIdx int) ([]string, int, []int, []string) {
	if inline := e.inlineLine(lineIdx); inline != nil {
		return inline.clusters, inline.DisplayWidth, inline.widths, e.lineColorMap(lineIdx)
	}
	runes, totalW, widths := e.lineGeomInfo(lineIdx)
	if runes == nil && totalW == 0 && widths == nil && lineIdx >= 0 {
		if _, err := e.buf.Line(lineIdx); err != nil {
			return nil, -1, nil, nil
		}
	}
	colorMap := e.lineColorMap(lineIdx)
	// The grapheme clusters are already stored per line in lineGeomCache (the
	// caller treats the returned slice as read-only), so the per-frame steady
	// path returns the retained slice instead of rebuilding a copy per call.
	if cached := e.lineGeomCache[lineIdx]; cached != nil && len(cached.clusters) == len(runes) {
		return cached.clusters, totalW, widths, colorMap
	}
	clusters := make([]string, len(runes))
	for index, r := range runes {
		clusters[index] = string(r)
	}
	return clusters, totalW, widths, colorMap
}

func (e *Editor) cellColor(c color.Color) cell.Color {
	return rendering.ThemeColorToCell(c)
}

func (e *Editor) paintGrapheme(
	buf *surface.CellBuffer,
	x, y, textLimit int,
	cluster string,
	width int,
	fg, bg cell.Color,
	attr cell.Attrs,
	blank cell.Cell,
) {
	if width < 1 || x+width > textLimit {
		buf.Set(x, y, blank)
		return
	}
	buf.Set(x, y, cell.NewClusterCell(cluster, width, fg, bg, attr))
}

// searchHighlightAt returns the match index covering (line, col) or
// -1 if no match covers that position. The second return value is
// true when the match is the current selection in the search state.
//
// Document matches are ordered and disjoint. A direct lookup also works
// when displayed cells visit the source out of order on a bidi line.
func (e *Editor) searchHighlightAt(line, col int, indices []int) (int, bool) {
	if e.landing != nil && e.landingRevision == e.Revision() && line == e.landing.Start.Line && col >= e.landing.Start.Col && col < e.landing.End.Col {
		return 0, true
	}
	if e.search == nil || !e.search.Open {
		return -1, false
	}
	s := e.search
	current := s.CurrentIdx
	pos := Position{Line: line, Col: col}
	if s.matcher != nil {
		if line < 0 || line >= len(s.lines) {
			return -1, false
		}
		// The row is known. Compare byte offsets to its boundaries before
		// applying visual column corrections, without a line lookup per hit.
		first, next := s.lines[line], len(s.source)+1
		if line+1 < len(s.lines) {
			next = s.lines[line+1]
		}
		after := func(i, endpoint, offset int) bool {
			if offset < first || offset >= next {
				return offset >= next
			}
			return col < s.column(i, endpoint, offset-first)
		}
		i := sort.Search(s.spans.Len(), func(i int) bool { return after(i, 1, s.spans.At(i).End) })
		if i < s.spans.Len() && !after(i, 0, s.spans.At(i).Start) {
			return i, i == current
		}
		return -1, false
	}
	for _, i := range indices {
		m := &s.PreviewMatches[i]
		if !positionBefore(pos, m.Start) && positionBefore(pos, m.End) {
			return i, i == current
		}
	}
	return -1, false
}

// searchHighlightBg returns the background color used for search
// match highlights. The current match uses a saturated accent; other
// matches use a softer selection tint.
// searchHighlightBg is the shared find-match fill: the selected match in the
// accent, every other match in the secondary accent, so the two never read as
// one block and a match looks the same in the editor, a comparison and a chat.
func (e *Editor) searchHighlightBg(isCurrent bool) cell.Color {
	return e.tokens.FindMatchFill(isCurrent)
}

func (e *Editor) lineVisualWidth(lineIdx int) int {
	_, width, _ := e.lineGeomInfo(lineIdx)
	return width
}

func (e *Editor) ensureCursorVisible() {
	e.unfoldSource(e.cursor.Line, false)
	sw := e.gutterWidth()
	sbW := e.scrollbarColWidth()
	availW := max(e.viewW-sw-sbW, 1)
	availH := e.bodyHeight()

	margin := max(min(scrollMargin, availH/2), 1)

	row, col := e.visualPosition(e.cursor, e.wrapBefore)
	top := e.scrollRow()
	if row < top+margin {
		top = row - margin
	}
	if row >= top+availH-margin {
		top = row - availH + margin + 1
	}
	e.setScrollRow(min(max(0, top), max(0, e.visualRowCount()-availH)))
	if e.wrapsRows() {
		e.scrollX = 0
		e.syncScrollChrome(availH)
		return
	}

	hMargin := max(min(5, availW/2), 1)

	if col < e.scrollX+hMargin {
		e.scrollX = col - hMargin
	}
	if col >= e.scrollX+availW-hMargin {
		e.scrollX = col - availW + hMargin + 1
	}
	if e.scrollX < 0 {
		e.scrollX = 0
	}

	e.syncScrollChrome(availH)
}

// paintGhostRow paints one faded row of a multi-line suggestion below its
// line, or the muted "+N lines" marker. The gutter stays blank: the row is
// not source.
func (e *Editor) paintGhostRow(buf *surface.CellBuffer, y, sw, sbX int, row visibleRow, gutterBlank, blankCell cell.Cell, bg cell.Color) {
	for x := range sw {
		buf.Set(x, y, gutterBlank)
	}
	for x := sw; x < sbX; x++ {
		buf.Set(x, y, blankCell)
	}
	text, marker := e.ghostRowText(row.ghostRow - 1)
	fg, attr := e.tokens.Color(ui.ColorMuted), cell.Attrs(0)
	if marker {
		attr = cell.AttrItalic
	}
	col, x := 0, sw-e.scrollX
	for text != "" && x < sbX {
		cluster, _ := rendering.FirstGrapheme(text)
		if cluster == "" {
			break
		}
		text = text[len(cluster):]
		width := rendering.VisibleWidth(cluster)
		if width < 1 {
			continue
		}
		if col >= e.scrollX {
			e.paintGrapheme(buf, x, y, sbX, cluster, width, fg, bg, attr, blankCell)
		}
		x += width
		col += width
	}
}
