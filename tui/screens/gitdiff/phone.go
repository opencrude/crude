package gitdiff

import (
	"fmt"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// ActionMore asks the owner for a menu of what a finger can do with a file or
// a hunk. Its payload is a More.
const ActionMore = "gitdiff.more"

// PhoneMoreCols is the width of the More control at the end of a file header.
const PhoneMoreCols = 7

// More names a file or a hunk and lists its actions, best first.
type More struct {
	Title string
	Items []MoreItem
}

// MoreItem is one action. Its intent runs as the action's button does.
type MoreItem struct {
	Label  string
	Op     Op
	Intent FileIntent
}

// opLabels say what an action does in a menu, where no row gives context.
var opLabels = map[Op]string{
	OpExtract: "Take out a change…", OpStage: "Stage file", OpUnstage: "Unstage file", OpDiscard: "Discard changes", OpOpen: "Open file",
	OpStageHunk: "Stage this change", OpUnstageHunk: "Unstage this change", OpDiscardHunk: "Discard this change",
}

func (document *Document) fileMore(fileIndex int) *More {
	file := &document.files[fileIndex]
	name, _ := SplitPath(file.Path())
	more := &More{Title: name}
	for _, action := range document.actionsFor(fileIndex) {
		more.add(action, document.intent(action.op, fileIndex, 0))
	}
	return more.orNil()
}

func (document *Document) hunkMore(fileIndex, block int) *More {
	b := document.files[fileIndex].blocks[block]
	more := &More{Title: hunkLines(b)}
	for _, action := range document.hunkActions(fileIndex, block) {
		more.add(action, document.hunkIntent(action.op, fileIndex, block))
	}
	return more.orNil()
}

func (more *More) add(header headerAction, action *ui.Action) {
	if action == nil {
		return
	}
	if intent, ok := action.Payload.(FileIntent); ok {
		label := opLabels[header.op]
		if header.op == opSelectedLines || header.op == OpStage && intent.Change.Area == gitrepo.AreaConflict {
			label = header.label
		}
		more.Items = append(more.Items, MoreItem{Label: label, Op: intent.Op, Intent: intent})
	}
}

func (more *More) orNil() *More {
	if len(more.Items) == 0 {
		return nil
	}
	return more
}

// hunkLines names a hunk by the lines it shows, new side first.
func hunkLines(b block) string {
	from, to := b.newBase+b.newStart+1, b.newBase+b.newEnd
	if to < from {
		from, to = b.oldBase+b.oldStart+1, b.oldBase+b.oldEnd // only deleted lines
	}
	if to <= from {
		return fmt.Sprintf("Line %d", from)
	}
	return fmt.Sprintf("Lines %d–%d", from, to)
}

// CountsWidth is the width of the changed lines of a file (PaintCounts).
func CountsWidth(added, removed int) int {
	plus, minus := ChangedLines(added, removed)
	return rendering.VisibleWidth(strings.TrimSpace(strings.TrimSpace(plus) + " " + strings.TrimSpace(minus)))
}

// PaintCounts writes the changed lines of a file, the added ones first.
func PaintCounts(buf *surface.CellBuffer, x, y, added, removed int, tokens *ui.TokenSet, fill cell.Color) {
	plus, minus := ChangedLines(added, removed)
	if plus = strings.TrimSpace(plus); plus != "" {
		x = buf.WriteString(x, y, plus, tokens.Color(ui.ColorDiffAddition), fill, 0) + 1
	}
	buf.WriteString(x, y, strings.TrimSpace(minus), tokens.Color(ui.ColorDiffDeletion), fill, 0)
}

// paintPhoneRow paints one screen row of a file header, a hunk header or a
// gap: a touch target with its text on the middle row, on the phone margins.
func (document *Document) paintPhoneRow(buf *surface.CellBuffer, x, y, index int) {
	r := document.rows.At(index)
	tokens := document.tokens
	fill := tokens.Color(document.surface)
	if r.kind == rowHeader {
		fill = tokens.Color(ui.ColorSubPaneBg)
	}
	width := document.body.W
	buf.FillRect(surface.Rect{X: x, Y: y, W: document.Bounds().W, H: 1}, cell.BlankCell(fill))
	if r.sub != document.controlRows()/2 {
		return
	}
	muted := tokens.Color(ui.ColorMuted)
	col, end := ui.PhoneMargin, width-ui.PhoneMargin
	more := func(show bool) {
		if show {
			ui.PaintEndIcon(buf, x+width-ui.PhoneMargin, y, ui.MoreIcon.ForFont(tokens.NerdFont()), muted, fill, false)
			end = width - PhoneMoreCols + 1
		}
	}
	switch r.kind {
	case rowHeader:
		file := &document.files[r.file]
		more(len(document.actionsFor(r.file)) != 0)
		// The chevron ends the row after the counts, as on a section title.
		chevron := ui.AccordionChevron(tokens, !document.fileCollapsed(r.file))
		end -= rendering.VisibleWidth(chevron)
		buf.WriteString(x+end, y, chevron, muted, fill, 0)
		end--
		if document.statsText(file) != "" {
			end -= CountsWidth(file.Added, file.Removed)
			PaintCounts(buf, x+end, y, file.Added, file.Removed, tokens, fill)
			end--
		}
		// The file reads as it does in the Changes list that opened it.
		name, dir := SplitPath(file.Path())
		if icon, ink := tokens.FileIcon(name); icon != "" {
			ui.PaintIcon(buf, x+col, y, icon, ink, fill, true, false)
			col = ui.PhoneLabelCol
		}
		at := buf.WriteString(x+col, y, rendering.TruncateVisual(name, max(0, end-col), "…"), tokens.Color(ui.ColorFg), fill, cell.AttrBold) - x
		if dir != "" && at+2 < end {
			buf.WriteString(x+at+2, y, rendering.TruncateVisual(dir, end-at-2, "…"), muted, fill, 0)
		}
	case rowHunk:
		more(len(document.hunkActions(r.file, r.block)) != 0)
		buf.WriteString(x+col, y, rendering.TruncateVisual(hunkLines(document.files[r.file].blocks[r.block]), max(0, end-col), "…"), tokens.Color(ui.ColorDiffHunk), fill, 0)
	case rowGap:
		noun := "lines"
		if r.count == 1 {
			noun = "line"
		}
		buf.WriteString(x+col, y, rendering.TruncateVisual(fmt.Sprintf("Show %d unchanged %s", r.count, noun), max(0, end-col), "…"), muted, fill, 0)
	}
}
