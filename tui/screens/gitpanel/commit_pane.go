package gitpanel

import (
	"fmt"
	"slices"

	"crude/tui/ui"
)

// The Changes tab of a wide panel has two halves: the files on the left, and
// on the right what the person does with them. The right half holds the branch
// with Fetch, Pull and Push, the message, and the commit actions under it.

const (
	// minCommitWidth keeps Commit and Commit and push on one row, and the
	// tools of the message on the other.
	minCommitWidth = 48
	// commitShare is the part of a new panel that the right half gets.
	commitShare = 0.45
)

// Component IDs of the commit actions beside Commit.
const (
	CommitPushID    ui.ComponentID = "gitpanel/commit-push"
	CommitRecentID  ui.ComponentID = "gitpanel/recent-messages"
	CommitOptionsID ui.ComponentID = "gitpanel/commit-options"
	AmendID         ui.ComponentID = "gitpanel/amend"
)

const (
	// ActionCommitPush commits as Commit does and then opens the push review.
	ActionCommitPush = "gitpanel.commit-push"
	// ActionCommitRecent lists the messages of the last commits.
	ActionCommitRecent = "gitpanel.recent-messages"
	// ActionCommitOptions opens the menu of the other ways to commit.
	ActionCommitOptions = "gitpanel.commit-options"
	// ActionAmend asks for the message of the last commit (BeginAmend).
	ActionAmend = "gitpanel.amend"
)

// The icons of the two menus (nf-cod-history, nf-cod-settings_gear).
var (
	recentIcon  = ui.ActionIcon{Nerd: "\uea82"}
	optionsIcon = ui.ActionIcon{Nerd: "\ueb51"}
)

func (panel *Panel) newCommitActions() {
	panel.amend = ui.NewToggleButton(AmendID, "Amend", ActionAmend, panel.tokens)
	panel.amend.SetCheckboxChrome(true)
	panel.amend.SetSwitchChrome(true)
	panel.amend.SetSurfaceBackground(ui.ColorBg)
	panel.commitPush = ui.NewButton(CommitPushID, "Commit and push…", ActionCommitPush)
	panel.recent = ui.NewButton(CommitRecentID, "Recent", ActionCommitRecent)
	panel.recent.SetIcon(recentIcon, 0)
	panel.options = ui.NewButton(CommitOptionsID, "Options", ActionCommitOptions)
	panel.options.SetIcon(optionsIcon, 0)
	for _, button := range []*ui.Button{panel.commitPush, panel.recent, panel.options} {
		button.SetVariant(ui.VariantSecondary)
	}
}

// commitPane reports whether the commit half stands beside the files.
func (panel *Panel) commitPane() bool { return panel.wide && panel.ChangesVisible() }

// layoutCommitPane places the message and the commit actions in r, below the
// branch row. The message takes the height that is left.
func (panel *Panel) layoutCommitPane(ctx ui.LayoutContext, r ui.Rect) {
	inner := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: max(0, actionEnd(r.W)-1), H: max(0, r.H-1)}
	if inner.H < 2 || inner.W <= 0 {
		panel.messageBox.Layout(ctx, ui.Rect{})
		return
	}
	actions, gap := inner.Y+inner.H-1, 0
	if inner.H >= 6 {
		gap = 1 // a blank row above the actions
	}
	if inner.H >= 8 {
		inner.Y++ // and one below the branch
	}
	if inner.H >= 4 {
		panel.layoutMessageTools(ctx, ui.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1})
		inner.Y++
	}
	box := ui.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: actions - gap - inner.Y}
	if panel.writing && box.H > 1 {
		if gap == 0 {
			box.H--
		}
		panel.writingRule.Layout(ctx, ui.Rect{X: box.X, Y: box.Y + box.H, W: box.W, H: 1})
	}
	panel.messageBox.roomy = true
	panel.messageBox.Layout(ctx, box)
	panel.layoutCommitActions(ctx, ui.Rect{X: inner.X, Y: actions, W: inner.W, H: 1})
}

// layoutMessageTools places what works on the message above it: Amend at the
// start, and the writers and the other ways to commit at the end.
func (panel *Panel) layoutMessageTools(ctx ui.LayoutContext, row ui.Rect) {
	if panel.allChanges {
		return // they work on one repository
	}
	x := row.X
	if panel.canAmend() {
		w := panel.amend.Measure(ctx, ui.Loose(row.W, 1)).W
		panel.amend.Layout(ctx, ui.Rect{X: x, Y: row.Y, W: w, H: 1})
		x += w + 1
	}
	panel.layoutTail(ctx, row, x, panel.generate, panel.recent, panel.options)
}

// layoutTail places buttons at the end of the row, from column least on.
func (panel *Panel) layoutTail(ctx ui.LayoutContext, row ui.Rect, least int, buttons ...*ui.Button) {
	x := row.X + row.W
	for _, button := range slices.Backward(buttons) {
		w := button.Measure(ctx, ui.Loose(row.W, 1)).W
		if x-w < least {
			return
		}
		x -= w
		button.Layout(ctx, ui.Rect{X: x, Y: row.Y, W: w, H: 1})
		x--
	}
}

// layoutCommitActions puts Commit and Commit and push on the row. Commit keeps
// its words longest.
func (panel *Panel) layoutCommitActions(ctx ui.LayoutContext, row ui.Rect) {
	width := func(button *ui.Button) int { return button.Measure(ctx, ui.Loose(row.W, 1)).W }
	rest, push := 0, width(panel.commitPush)+1
	// An amend and its push are two decisions.
	if !panel.allChanges && !panel.Amending() && ui.ButtonWidth(panel.commitShort)+push <= row.W {
		rest = push
	}
	panel.layoutCommitLabel(row.W, rest, ui.ButtonWidth)
	w := min(width(panel.commit), row.W)
	panel.commit.Layout(ctx, ui.Rect{X: row.X, Y: row.Y, W: w, H: 1})
	if rest > 0 {
		panel.commitPush.Layout(ctx, ui.Rect{X: row.X + w + 1, Y: row.Y, W: push - 1, H: 1})
	}
}

// ---- amend ------------------------------------------------------------------

// canAmend reports whether the open branch has a commit that can be replaced.
func (panel *Panel) canAmend() bool {
	s := &panel.snapshot
	return !panel.allChanges && s.Head != "" && s.Branch != "" && !s.Detached && s.Operation == ""
}

// Amending reports whether Commit replaces the last commit.
func (panel *Panel) Amending() bool { return panel.amendHead != "" }

// BeginAmend puts the message of the last commit in the box and keeps the
// draft of the person until the amend ends.
func (panel *Panel) BeginAmend(head, message string) {
	if head != panel.snapshot.Head || panel.writing {
		panel.syncCommit() // the check mark goes back
		return
	}
	panel.amendHead, panel.amendDraft = head, panel.message.Value()
	panel.message.SetValue(message)
	panel.message.SetCursorFlat(len([]rune(message)))
	panel.messageMissing = false
	panel.syncCommit()
}

// EndAmend gives the draft of the person back.
func (panel *Panel) EndAmend() {
	if !panel.Amending() {
		return
	}
	panel.message.SetValue(panel.amendDraft)
	panel.amendHead, panel.amendDraft = "", ""
	panel.syncCommit()
}

// amendLabels name what Commit does while it amends.
func (panel *Panel) amendLabels() (full, short string) {
	stage, n := len(changePaths(panel.changesToStage())), len(panel.CommitPaths())
	switch {
	case n == 0:
		return "Amend last commit", "Amend"
	case stage == 0:
		return "Amend with " + stagedFileCount(n), "Amend with " + fileCount(n)
	}
	return fmt.Sprintf("Stage %d and amend with %s", stage, fileCount(n)), "Amend with " + fileCount(n)
}
