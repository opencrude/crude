package gitreview

import (
	"slices"
	"strings"

	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
)

// The one row above the lines names what the review shows and holds its
// commands. Words name what changes files; icons do the rest, with a tooltip.

const (
	actionPrevious   = "gitreview.previous"
	actionNext       = "gitreview.next"
	actionFilePrefix = "gitreview.file." // and the gitdiff.Op
)

// The icons of the commands, and their words without a Nerd Font.
var (
	previousIcon = ui.ActionIcon{Text: "↑", Nerd: "\uf062"}
	nextIcon     = ui.ActionIcon{Text: "↓", Nerd: "\uf063"}
	unifiedIcon  = ui.ActionIcon{Text: "Unified", Nerd: "\uf036"}
	changesIcon  = ui.ActionIcon{Text: "Changes only", Nerd: ui.FoldIcon.Nerd}
	wholeIcon    = ui.ActionIcon{Text: "Whole file", Nerd: ui.UnfoldIcon.Nerd}
	allIcon      = ui.ActionIcon{Text: "All changes", Nerd: "\U000f0645"}

	fileIcons = map[gitdiff.Op]ui.ActionIcon{
		gitdiff.OpExtract: ui.CutIcon, gitdiff.OpStage: ui.StageIcon, gitdiff.OpUnstage: ui.UnstageIcon,
		gitdiff.OpDiscard: {Nerd: "\uf0e2"}, gitdiff.OpOpen: ui.OpenFileIcon,
	}
)

// minTitleWidth is the room that the title keeps before a command gives way.
const minTitleWidth = 28

// toolbar holds the commands in reading order.
type toolbar struct {
	file             [3]*ui.IconButton // of a lone file: stage, discard, open
	all              *ui.IconButton
	previous, next   *ui.IconButton
	expand, collapse *ui.IconButton
	whole            *ui.IconButton // of a lone file: every line, or the changes
	view, refresh    *ui.IconButton
	actions          []gitdiff.FileAction
}

func newToolbar(id ui.ComponentID, tokens *ui.TokenSet) *toolbar {
	button := func(part, name, action string) *ui.IconButton {
		return ui.NewIconButton(ui.NewID(id, part), "", name, action, tokens)
	}
	bar := &toolbar{
		all:      button("all-changes", "Show the changes of every file", ActionOpenAll),
		previous: button("previous", "Previous change (P)", actionPrevious),
		next:     button("next", "Next change (N)", actionNext),
		expand:   button("expand", "Expand all files (Shift+Z)", actionExpandAll),
		collapse: button("collapse", "Collapse all files (Shift+Z)", actionCollapseAll),
		whole:    button("whole", "", actionWhole),
		view:     button("presentation", "", actionPresentation),
		refresh:  button("refresh", "Refresh (Ctrl+R)", ActionRefresh),
	}
	for i, part := range []string{"file-first", "file-second", "file-third"} {
		bar.file[i] = button(part, "", "")
	}
	return bar
}

func (bar *toolbar) buttons() []*ui.IconButton {
	return []*ui.IconButton{bar.file[0], bar.file[1], bar.file[2], bar.previous, bar.next, bar.expand, bar.collapse, bar.whole, bar.view, bar.all, bar.refresh}
}

func (bar *toolbar) setTokens(tokens *ui.TokenSet) {
	for _, button := range bar.buttons() {
		button.SetTokens(tokens)
	}
}

func (bar *toolbar) hide(ctx ui.LayoutContext) {
	for _, button := range bar.buttons() {
		button.Layout(ctx, ui.Rect{})
	}
}

// command is one button on show. A narrow row drops the highest rank first.
type command struct {
	button *ui.IconButton
	rank   int
	apart  bool // a blank column before it
}

// commands names the buttons for the state of the review.
func (screen *Screen) commands() []command {
	bar, nerd := screen.bar, screen.tokens.NerdFont()
	var out []command
	bar.actions = nil
	if screen.titled() {
		bar.actions = screen.document.FileActions()
	}
	for i, action := range bar.actions {
		if i == len(bar.file) {
			break
		}
		button := bar.file[i]
		button.SetGlyph(fileIcons[action.Op].Prefix(nerd, action.Label))
		button.SetName(action.Label)
		button.SetActionID(actionFilePrefix + string(action.Op))
		button.SetVariant(ui.VariantSecondary)
		if action.Danger {
			button.SetVariant(ui.VariantDanger)
		}
		out = append(out, command{button: button, rank: i})
	}
	if screen.document.Reading() {
		bar.refresh.SetGlyph(ui.RefreshIcon.ForFont(nerd))
		return append(out, command{bar.refresh, 7, false})
	}
	bar.previous.SetGlyph(previousIcon.ForFont(nerd))
	bar.next.SetGlyph(nextIcon.ForFont(nerd))
	out = append(out, command{bar.previous, 4, true}, command{bar.next, 4, false})
	if len(screen.document.Files()) > 1 {
		bar.expand.SetGlyph(ui.UnfoldIcon.ForFont(nerd))
		bar.collapse.SetGlyph(ui.FoldIcon.ForFont(nerd))
		out = append(out, command{bar.expand, 6, true}, command{bar.collapse, 6, false})
	}
	if screen.document.HasUnchanged() {
		icon, name := changesIcon, "Show only the changes (W)"
		if !screen.document.Whole() {
			icon, name = wholeIcon, "Show the whole file (W)"
		}
		bar.whole.SetGlyph(icon.ForFont(nerd))
		bar.whole.SetName(name)
		out = append(out, command{bar.whole, 6, true})
	}
	icon, name := unifiedIcon, "Show one column (V)"
	if screen.document.Presentation() != gitdiff.Split {
		icon, name = ui.SplitIcon, "Show side by side (V)"
	}
	bar.view.SetGlyph(icon.ForFont(nerd))
	bar.view.SetName(name)
	bar.refresh.SetGlyph(ui.RefreshIcon.ForFont(nerd))
	out = append(out, command{bar.view, 5, true})
	if screen.scope != "" && screen.source == SourceChanges {
		bar.all.SetGlyph(allIcon.ForFont(nerd))
		out = append(out, command{bar.all, 8, false})
	}
	return append(out, command{bar.refresh, 7, false})
}

// layoutToolbar places the commands at the end of the row and returns the
// column where the room of the title ends.
func (screen *Screen) layoutToolbar(ctx ui.LayoutContext, left, right int) int {
	screen.bar.hide(ctx)
	commands := screen.commands()
	width := func(c command) int {
		w := c.button.Measure(ctx, ui.Loose(right, 1)).W
		if c.apart {
			w++
		}
		return w
	}
	for {
		total, last := 0, 0
		for _, c := range commands {
			total += width(c)
			last = max(last, c.rank)
		}
		if len(commands) == 0 || total <= right-left-minTitleWidth {
			break
		}
		kept := commands[:0]
		for _, c := range commands {
			if c.rank != last {
				kept = append(kept, c)
			}
		}
		commands = kept
	}
	x := right
	for _, c := range slices.Backward(commands) {
		w := width(c)
		x -= w
		at := ui.Rect{X: x, W: w, H: 1}
		if c.apart {
			at.X, at.W = x+1, w-1
		}
		c.button.Layout(ctx, at)
	}
	return max(left, x-1)
}

// runToolbar runs a command that only this screen owns.
func (screen *Screen) runToolbar(id string) (*ui.Action, bool) {
	switch id {
	case actionPrevious, actionNext:
		step := map[string]int{actionPrevious: -1, actionNext: 1}[id]
		if !screen.document.NavigateHunk(step) && len(screen.document.Files()) > 1 {
			screen.document.NavigateFile(step)
		}
		return nil, true
	}
	if op, ok := strings.CutPrefix(id, actionFilePrefix); ok {
		return screen.document.RunFileAction(gitdiff.Op(op)), true
	}
	return nil, false
}
