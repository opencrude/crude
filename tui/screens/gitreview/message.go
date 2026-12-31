package gitreview

import (
	"crude/tui/screens/commitnote"
	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// The title row of a commit has its hash, its subject and its age, so that the
// files start on the second row. The hash opens the note under it: the whole
// message, the exact time and the branches that have the commit.

const (
	// noteMinHeight is the least height with room for a note over the files.
	noteMinHeight = 9

	actionMessage = "gitreview.message"
)

type commitMessage struct {
	note   *commitnote.Note
	toggle *ui.IconButton
	commit commitnote.Commit
	open   bool
	bottom int // the row after the note, or 0
}

func newCommitMessage(id ui.ComponentID, tokens *ui.TokenSet) *commitMessage {
	block := &commitMessage{
		note:   commitnote.New(ui.NewID(id, "message"), tokens),
		toggle: ui.NewIconButton(ui.NewID(id, "message-more"), "", "", actionMessage, tokens),
	}
	block.toggle.SetInline(true)
	return block
}

func (block *commitMessage) setTokens(tokens *ui.TokenSet) {
	block.note.SetTokens(tokens)
	block.toggle.SetTokens(tokens)
}

// show takes the message of a commit. A new commit starts closed.
func (block *commitMessage) show(evidence gitrepo.CommitEvidence, sameCommit bool) {
	refs := block.commit.Refs
	if !sameCommit {
		block.open, refs = false, nil
	}
	block.commit = commitnote.Commit{Summary: evidence.Commit, Message: evidence.Message, Refs: refs}
	block.note.Show(block.commit)
}

func (block *commitMessage) hide(ctx ui.LayoutContext) {
	block.toggle.Layout(ctx, ui.Rect{})
	block.note.Layout(ctx, ui.Rect{})
	block.bottom = 0
}

// layoutToggle places the hash with its mark at (x, y) and returns its width.
func (block *commitMessage) layoutToggle(ctx ui.LayoutContext, tokens *ui.TokenSet, x, y, width int) int {
	if block.commit.Summary.When.IsZero() || width < 16 {
		return 0 // the commit is not read yet
	}
	glyph, name := ui.DisclosureGlyph(tokens, block.open), "Show the message (M)"
	if block.open {
		name = "Hide the message (M)"
	}
	block.toggle.SetGlyph(glyph + " " + block.commit.Summary.ShortHash)
	block.toggle.SetName(name)
	w := block.toggle.Measure(ctx, ui.Loose(width, 1)).W
	block.toggle.Layout(ctx, ui.Rect{X: x, Y: y, W: w, H: 1})
	return w
}

// layoutPhoneToggle ends the summary row, whose text is on row y, with the
// chevron of an accordion, above the chevrons of the files.
func (block *commitMessage) layoutPhoneToggle(ctx ui.LayoutContext, tokens *ui.TokenSet, width, y int) {
	if block.commit.Summary.When.IsZero() || width < 16 {
		return // the commit is not read yet
	}
	name := "Show the message"
	if block.open {
		name = "Hide the message"
	}
	block.toggle.SetGlyph(ui.AccordionChevron(tokens, block.open))
	block.toggle.SetName(name)
	block.toggle.Layout(ctx, ui.Rect{X: width - gitdiff.PhoneMoreCols, Y: y - 1, W: gitdiff.PhoneMoreCols, H: ui.PhoneTargetRows})
}

// layout places an open note at the top of area and returns its height, with a
// blank row after it. The files keep at least half of the height.
func (block *commitMessage) layout(ctx ui.LayoutContext, area ui.Rect) int {
	if !block.open || area.H < noteMinHeight || area.W < 24 {
		return 0
	}
	rows := min(block.note.Rows(area.W), area.H/2)
	block.note.Layout(ctx, ui.Rect{X: area.X, Y: area.Y, W: area.W, H: rows})
	block.bottom = area.Y + rows
	return rows + 1
}

// SetCommitRefs names the branches and tags that have the commit on show.
func (screen *Screen) SetCommitRefs(commit string, refs []string) {
	if screen.source == SourceCommit && screen.commit.Hash == commit {
		screen.message.commit.Refs = refs
		screen.message.note.SetRefs(refs)
	}
}

func (screen *Screen) toggleMessage() { screen.message.open = !screen.message.open }
