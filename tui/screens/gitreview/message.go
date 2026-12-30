package gitreview

import (
	"fmt"
	"strings"
	"time"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// Below the title row a commit shows the rest of its message, the exact time
// and the branches that have it. The title has only the subject and an age.

const (
	// messageRows is how much of a long message shows before the person asks
	// for all of it. A short screen shows less, so that the files keep room.
	messageRows = 5
	// messageMinHeight is the least height with a row for time and branches.
	messageMinHeight = 9
	// messageRefs is how many branches have a name in the row.
	messageRefs = 3

	actionMessage = "gitreview.message"
)

type commitMessage struct {
	reader *ui.TextReader
	more   *ui.Button
	body   string
	refs   []string
	when   time.Time
	open   bool
	facts  ui.Rect // the row of the time and the branches
}

func newCommitMessage(id ui.ComponentID, tokens *ui.TokenSet) *commitMessage {
	block := &commitMessage{
		reader: ui.NewTextReader(ui.NewID(id, "message"), tokens),
		more:   ui.NewButton(ui.NewID(id, "message-more"), "", actionMessage),
	}
	block.setTokens(tokens)
	return block
}

func (block *commitMessage) setTokens(tokens *ui.TokenSet) {
	block.reader.SetTokens(tokens)
	block.reader.SetSurface(ui.ColorBg)
	block.more.SetTokens(tokens)
	block.more.SetVariant(ui.VariantSecondary)
	block.more.SetSurfaceBackground(tokens.Color(ui.ColorBg))
}

// show takes the message of a commit. A new commit starts folded.
func (block *commitMessage) show(evidence gitrepo.CommitEvidence, sameCommit bool) {
	_, body, _ := strings.Cut(strings.ReplaceAll(evidence.Message, "\r\n", "\n"), "\n")
	body = strings.Trim(body, "\n")
	if !sameCommit {
		block.open, block.refs = false, nil
	}
	block.when = evidence.Commit.When
	if body != block.body {
		block.body = body
		text := block.reader.TextArea()
		text.SetValue(body)
		text.SetCursorFlat(0)
		text.Scroll().ScrollTo(0)
	}
}

func (block *commitMessage) hide(ctx ui.LayoutContext) {
	block.reader.Layout(ctx, ui.Rect{})
	block.more.Layout(ctx, ui.Rect{})
	block.facts = ui.Rect{}
}

// layout places the block at the top of area and returns its height, with the
// blank row that sets it apart from the files.
func (block *commitMessage) layout(ctx ui.LayoutContext, area ui.Rect) int {
	block.hide(ctx)
	if area.H < messageMinHeight || area.W < 24 || block.when.IsZero() {
		return 0
	}
	rows, y, limit := 0, area.Y, min(messageRows, (area.H-10)/3)
	if block.body != "" {
		rows = block.reader.TextArea().VisualLineCount(area.W)
		shown := min(rows, max(0, limit))
		if block.open {
			shown = min(rows, area.H/2)
		}
		block.reader.Layout(ctx, ui.Rect{X: area.X, Y: y, W: area.W, H: shown})
		y += shown
	}
	block.facts = ui.Rect{X: area.X, Y: y, W: area.W, H: 1}
	if rows > limit && rows > 0 {
		block.more.SetLabel(fmt.Sprintf("Show all %d lines", rows))
		if rows == 1 {
			block.more.SetLabel("Show message")
		}
		if block.open {
			block.more.SetLabel("Show less")
		}
		w := block.more.Measure(ctx, ui.Loose(area.W, 1)).W
		block.more.Layout(ctx, ui.Rect{X: area.X + area.W - w, Y: y, W: w, H: 1})
		block.facts.W -= w + 1
	}
	return y + 2 - area.Y
}

// factsText says when the commit was made and which branches have it.
func (block *commitMessage) factsText(width int) string {
	text := block.when.Local().Format("Jan 2, 2006 15:04")
	n := len(block.refs)
	for named := min(n, messageRefs); named > 0; named-- {
		full := text + "  ·  On " + strings.Join(block.refs[:named], ", ")
		if rest := n - named; rest > 0 {
			full += fmt.Sprintf(" and %d more", rest)
		}
		if rendering.VisibleWidth(full) <= width {
			return full
		}
	}
	return rendering.TruncateVisual(text, width, "…")
}

func (block *commitMessage) paint(buf *surface.CellBuffer, x, y int, tokens *ui.TokenSet) {
	if row := block.facts; !row.Empty() {
		buf.WriteString(x+row.X, y+row.Y, block.factsText(row.W), tokens.Color(ui.ColorMuted), tokens.Color(ui.ColorBg), 0)
	}
}

// SetCommitRefs names the branches and tags that have the commit on show.
func (screen *Screen) SetCommitRefs(commit string, refs []string) {
	if screen.source == SourceCommit && screen.commit.Hash == commit {
		screen.message.refs = refs
	}
}

func (screen *Screen) toggleMessage() { screen.message.open = !screen.message.open }
