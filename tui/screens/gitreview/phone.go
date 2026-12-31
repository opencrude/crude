package gitreview

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Tool is one command of a review in a phone's Tools sheet, where the
// desktop has header buttons and keys. The screen runs its Action
// (HandleAction).
type Tool struct {
	Label  string
	Icon   ui.ActionIcon
	Action string
}

// Tools lists the review's commands, the most used first.
func (screen *Screen) Tools() []Tool {
	tools := []Tool{
		{Label: "Find", Icon: ui.ActionIcon{Nerd: "\uf002"}, Action: ui.ActionOpenFind},
		{Label: "Refresh", Icon: ui.ActionIcon{Nerd: "\uf021"}, Action: ActionRefresh},
	}
	if screen.scope != "" && screen.source == SourceChanges {
		tools = append(tools, Tool{Label: "All changes", Icon: ui.ActionIcon{Nerd: "\uf0ca"}, Action: ActionOpenAll})
	}
	if files, _, _ := screen.document.Stats(); files > 1 {
		tools = append(tools,
			Tool{Label: "Collapse all files", Icon: ui.ActionIcon{Nerd: "\uf066"}, Action: actionCollapseAll},
			Tool{Label: "Expand all files", Icon: ui.ActionIcon{Nerd: "\uf065"}, Action: actionExpandAll})
	}
	return tools
}

// summaryShown reports whether a phone needs the row above the files. The
// header of one changed file says it all; a commit, several files, an error
// and an empty review need the row.
func (screen *Screen) summaryShown() bool {
	files, _, _ := screen.document.Stats()
	return files != 1 || screen.errText != "" || screen.source != SourceChanges
}

// layoutPhone gives the whole width to the files, below one touch row of
// summary. Commands are in the app bar's Tools sheet.
func (screen *Screen) layoutPhone(ctx ui.LayoutContext, bounds ui.Rect) {
	screen.bar.hide(ctx)
	screen.navigator.Layout(ctx, ui.Rect{})
	screen.divider.Layout(ctx, ui.Rect{})
	top := 0
	screen.statusY = bounds.H
	if screen.summaryShown() && bounds.H > 2*ui.PhoneTargetRows {
		screen.statusY, top = ui.PhoneTargetRows/2, ui.PhoneTargetRows
	}
	if screen.source == SourceCommit {
		if text, _ := screen.status(); text == "" && screen.statusY < bounds.H {
			screen.message.layoutPhoneToggle(ctx, screen.tokens, bounds.W, screen.statusY)
			screen.message.note.SetSubject(rendering.VisibleWidth(screen.commit.Subject) > screen.phoneCounts(bounds.W)-2-ui.PhoneMargin)
		}
		top += screen.message.layout(ctx, ui.Rect{X: ui.PhoneMargin, Y: top, W: bounds.W - 2*ui.PhoneMargin, H: bounds.H - top})
	}
	screen.bodyTop = top
	screen.document.Layout(ctx, ui.Rect{Y: top, W: bounds.W, H: max(0, bounds.H-top)})
}

// phoneCounts is the column where the counts of the summary row start. Below
// the title of a commit they end above the counts of the files.
func (screen *Screen) phoneCounts(width int) int {
	end := width - ui.PhoneMargin
	if toggle := screen.message.toggle.Bounds(); !toggle.Empty() {
		end = toggle.X - 1
	}
	if files, added, removed := screen.document.Stats(); files > 0 {
		end -= gitdiff.CountsWidth(added, removed)
	}
	return end
}

// paintPhone draws the summary row: the text on the left margin and the
// changed lines on the right one.
func (screen *Screen) paintPhone(buf *surface.CellBuffer, x, y int) {
	bounds, tokens := screen.Bounds(), screen.tokens
	screen.message.note.Paint(buf, x, y)
	if screen.statusY >= bounds.H {
		return
	}
	y += screen.statusY
	bg := tokens.Color(ui.ColorBg)
	end := screen.phoneCounts(bounds.W)
	files, added, removed := screen.document.Stats()
	if text, role := screen.status(); text != "" && (files == 0 || screen.errText != "") {
		buf.WriteString(x+ui.PhoneMargin, y, rendering.TruncateVisual(text, max(0, end-ui.PhoneMargin), "…"), tokens.Color(role), bg, 0)
		return
	}
	if files > 0 {
		gitdiff.PaintCounts(buf, x+end, y, added, removed, tokens, bg)
		end -= 2
	}
	col := ui.PhoneMargin
	write := func(text string, role ui.SemanticColor, attr cell.Attrs) {
		text = rendering.TruncateVisual(text, max(0, end-col), "…")
		buf.WriteString(x+col, y, text, tokens.Color(role), bg, attr)
		col += rendering.VisibleWidth(text)
	}
	switch screen.source {
	case SourceRevisions:
		write(screen.branch, ui.ColorFg, cell.AttrBold)
	case SourceCommit:
		write(screen.commit.Subject, ui.ColorFg, cell.AttrBold)
	default:
		if files > 0 {
			write(fileCount(files), ui.ColorFg, cell.AttrBold)
		}
		if screen.branch != "" {
			write("  "+gitdiff.BranchIcon(tokens.NerdFont())+" "+screen.branch, ui.ColorMuted, 0)
		}
	}
}
