package gitpanel

import (
	"cmp"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/commitnote"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// A wide History has two halves: the commits on the left, and on the right the
// selected one, with its files as a folder tree over its message. A file opens
// its comparison in the main area.

const (
	// minCommitListWidth keeps a readable subject beside the graph. The person
	// and the age get their columns from minHistoryColumns on. The two halves
	// fit beside an open sidebar: 105 columns did not, and the files of a commit
	// disappeared when the sidebar grew.
	minCommitListWidth = 40
	// minCommitDetailsWidth keeps a file name beside its counts.
	minCommitDetailsWidth = 30
	minCommitDetailsRows  = 6
	commitDetailsShare    = 0.4
	// commitMessageShare is the most of the height that the message takes
	// before the person moves the rule: the files come first.
	commitMessageShare = 0.4
)

// The names of the button that changes what the files are.
const (
	projectOff = "Show all files of the project at this commit"
	projectOn  = "Show the changed files only"
)

// Component IDs of the commit half.
const (
	CommitFilesID    ui.ComponentID = "gitpanel/commit-files"
	CommitMessageID  ui.ComponentID = "gitpanel/commit-message"
	CommitDividerID  ui.ComponentID = "gitpanel/commit-divider"
	commitRuleID     ui.ComponentID = "gitpanel/commit-rule"
	commitOpenID     ui.ComponentID = "gitpanel/commit-open"
	commitExpandID   ui.ComponentID = "gitpanel/commit-expand"
	commitCollapseID ui.ComponentID = "gitpanel/commit-collapse"
	CommitMoreID     ui.ComponentID = "gitpanel/commit-more"
	CommitPullID     ui.ComponentID = "gitpanel/commit-pull"
	CommitProjectID  ui.ComponentID = "gitpanel/commit-project"
)

const (
	// ActionCommitFile opens the comparison of one file (CommitFileIntent).
	ActionCommitFile = "gitpanel.commit-file"
	// ActionCommitFileMenu asks for the menu of a file or folder row.
	ActionCommitFileMenu = "gitpanel.commit-file-menu"
	// ActionCommitDetailsMenu asks for the menu of the commit on show.
	ActionCommitDetailsMenu = "gitpanel.commit-details-menu"

	actionCommitRow      = "gitpanel.commit-row"
	actionCommitExpand   = "gitpanel.commit-expand"
	actionCommitCollapse = "gitpanel.commit-collapse"
	actionCommitPull     = "gitpanel.commit-pull"
)

// CommitFileIntent is one file of the commit on show.
type CommitFileIntent struct {
	Commit gitrepo.CommitSummary
	Parent string // the first parent, or empty for the first commit
	File   gitrepo.CommitFile
	// Whole is the file as it was at the commit, without a comparison.
	Whole bool
	// Range compares several commits and cannot rewrite any one of them.
	Range bool
}

type commitDetails struct {
	panel *Panel
	// split puts the commits before this half; rows puts the files over the
	// message.
	split, rows              *ui.SplitModel
	divider, rule            *ui.SplitDivider
	files                    *ui.List
	box                      *selectList
	bar                      *ui.ScrollbarControl
	note                     *commitnote.Note
	open, expand, fold, more *ui.IconButton
	pullFiles                *ui.IconButton // back to the files of the whole pull
	back                     *ui.IconButton
	pinned                   gitrepo.CommitSummary // a full-width browser opened from the row menu
	browse                   *ui.IconButton        // the project at the commit, or its changes

	all     bool // show the project
	project *commitProject

	// pull is the one that the log shows, if it shows one. whole says that this
	// half is about all of it, until the person goes to one of its commits.
	pull      gitrepo.Pull
	pullTitle string // of a range that is not a pull
	whole     bool
	wholeAt   string // the commit that was selected then

	commit    gitrepo.CommitSummary // the one that this half is about
	base      string                // and where its pull starts; empty for a commit
	view      gitrepo.CommitOverview
	tree      CommitFiles
	ready     bool // view and tree are of commit
	problem   string
	folded    map[string]bool
	shown     bool
	head      ui.Rect // the row of the counts
	noteWidth int
}

func newCommitDetails(panel *Panel) *commitDetails {
	d := &commitDetails{panel: panel, folded: map[string]bool{}}
	d.split = ui.NewSplitModel(ui.Horizontal)
	d.split.SetMinSizes(minCommitListWidth, minCommitDetailsWidth)
	d.split.SetFraction(1 - commitDetailsShare)
	d.split.SetProportionalResize(true)
	d.divider = ui.NewSplitDivider(CommitDividerID, d.split)
	d.rows = ui.NewSplitModel(ui.Vertical)
	d.rows.SetMinSizes(2, 3)
	d.rows.SetDefaultSize(d.filesHeight)
	d.rows.SetProportionalResize(true)
	d.rule = ui.NewSplitDivider(commitRuleID, d.rows)
	for _, divider := range []*ui.SplitDivider{d.divider, d.rule} {
		divider.SetColorRole(ui.ColorBorder)
		divider.SetFill(true)
	}
	d.files = ui.NewList(CommitFilesID, panel.tokens)
	d.files.SetActivateAction(actionCommitRow)
	d.files.SetMarkStyle(ui.RowChecksOnSelection)
	d.files.SetRowActions(ActionCommitFileMenu)
	d.files.SetDefaultRowBackground(ui.ColorBg)
	d.files.SetRowPainter(d.paintRow)
	d.box = &selectList{list: d.files, singleClick: true, onKey: d.foldKey}
	d.bar = ui.NewScrollbarControl(ui.NewID(CommitFilesID, "scrollbar"), d.files.Scroll(), panel.tokens)
	d.bar.SetPointerTargetSize(ui.ScrollbarWidth)
	d.note = commitnote.New(CommitMessageID, panel.tokens)
	button := func(id ui.ComponentID, name, action string) *ui.IconButton {
		return ui.NewIconButton(id, "", name, action, panel.tokens)
	}
	d.open = button(commitOpenID, "Open all files of the commit", ActionOpenCommit)
	d.pullFiles = button(CommitPullID, "Show the files of the whole pull", actionCommitPull)
	d.back = button("gitpanel/commit-back", "Back to history", "gitpanel.commit-back")
	d.browse = button(CommitProjectID, projectOff, actionCommitProject)
	d.expand = button(commitExpandID, "Expand all folders", actionCommitExpand)
	d.fold = button(commitCollapseID, "Collapse all folders", actionCommitCollapse)
	d.more = button(CommitMoreID, "More for this commit", ActionCommitDetailsMenu)
	d.setTokens(panel.tokens)
	return d
}

func (d *commitDetails) setTokens(tokens *ui.TokenSet) {
	d.divider.SetTokens(tokens)
	d.rule.SetTokens(tokens)
	d.files.SetTokens(tokens)
	d.bar.SetTokens(tokens)
	d.note.SetTokens(tokens)
	for _, set := range []struct {
		button *ui.IconButton
		icon   ui.ActionIcon
	}{{d.back, ui.ActionIcon{Text: "Back", Nerd: "←"}}, {d.open, ui.ActionIcon{Text: "Open", Nerd: ui.CompareIcon.Nerd}}, {d.pullFiles, ui.ActionIcon{Text: "All commits", Nerd: ui.PullIcon.Nerd}}, {d.browse, ui.ActionIcon{Text: "All files", Nerd: ui.FolderIcon.Nerd}}, {d.expand, ui.UnfoldIcon}, {d.fold, ui.FoldIcon}, {d.more, ui.MoreIcon}} {
		set.button.SetTokens(tokens)
		set.button.SetGlyph(set.icon.ForFont(tokens.NerdFont()))
	}
}

// ---- the commit on show -----------------------------------------------------

// WantedCommitDetails is the selected commit while the half that shows it is on
// the screen and has another one, or none.
func (panel *Panel) WantedCommitDetails() (gitrepo.CommitSummary, bool) {
	commit, ok := panel.SelectedCommit()
	d := panel.details
	if d.pinned.Hash != "" {
		return d.pinned, d.base != "" || d.commit.Hash != d.pinned.Hash
	}
	if !ok || !d.shown || d.wantsPull(commit.Hash) || commit.Hash == d.commit.Hash && d.base == "" {
		return gitrepo.CommitSummary{}, false
	}
	return commit, true
}

// wantsPull reports whether this half is about the whole pull. Another selected
// commit ends that.
func (d *commitDetails) wantsPull(selected string) bool {
	if d.whole && d.wholeAt == "" {
		d.wholeAt = selected
	}
	if d.wholeAt != selected {
		d.whole = false
	}
	return d.whole
}

// WantedPullDetails is the pull on show while the half beside the log is about
// all of it and has something else, or nothing.
func (panel *Panel) WantedPullDetails() (gitrepo.Pull, bool) {
	d := panel.details
	commit, ok := panel.SelectedCommit()
	// A range was requested explicitly. Its log can arrive before the first
	// layout of History. Do not wait for another input event to load its tree.
	if !ok || d.pinned.Hash != "" || !d.wantsPull(commit.Hash) || d.commit.Hash == d.pull.Tip && d.base == d.pull.Base {
		return gitrepo.Pull{}, false
	}
	return d.pull, true
}

// SetPull says that the log shows the commits of a pull, or of another range
// with its own title. The half beside it starts with the files of all of them.
// A zero pull ends this.
func (panel *Panel) SetPull(pull gitrepo.Pull, title string) {
	d := panel.details
	d.pullTitle = title
	if d.pull.Tip == pull.Tip && d.pull.Base == pull.Base {
		return
	}
	d.pinned = gitrepo.CommitSummary{}
	d.pull, d.whole, d.wholeAt = pull, pull.Tip != "", ""
}

// BeginPullDetails is BeginCommitDetails for a whole pull.
func (panel *Panel) BeginPullDetails(pull gitrepo.Pull) {
	short := func(hash string) string { return hash[:min(8, len(hash))] }
	title := cmp.Or(panel.details.pullTitle, PullTitle(pull))
	panel.BeginCommitDetails(gitrepo.CommitSummary{Hash: pull.Tip, ShortHash: short(pull.Base) + ".." + short(pull.Tip), Subject: title, When: pull.When})
	panel.details.base = pull.Base
}

// PullTitle says in one line what a pull is.
func PullTitle(pull gitrepo.Pull) string {
	commits := "1 commit"
	if pull.Commits != 1 {
		commits = fmt.Sprintf("%d commits", pull.Commits)
	}
	if pull.Waiting {
		return commits + " to pull from " + repositoryLabel(pull.From)
	}
	if pull.From == "" {
		return commits + " pulled"
	}
	return commits + " pulled from " + repositoryLabel(pull.From)
}

// CommitDetailsShown reports whether a selected commit shows beside the log.
func (panel *Panel) CommitDetailsShown() bool { return panel.details.shown }

// CommitFileRows is the list of the files of the commit on show.
func (panel *Panel) CommitFileRows() *ui.List { return panel.details.files }

// CommitOnShow is the commit of the right half.
func (panel *Panel) CommitOnShow() gitrepo.CommitSummary { return panel.details.commit }

// BeginCommitDetails names the commit that the owner reads now. The files of
// the one before stay in quiet ink until its own are there, so that a walk
// through the log does not blink. They cannot be opened.
func (panel *Panel) BeginCommitDetails(commit gitrepo.CommitSummary) {
	d := panel.details
	d.commit, d.base, d.ready, d.problem = commit, "", false, ""
	d.note.Show(commitnote.Commit{Summary: commit})
}

// ResetCommitDetails forgets the commit: the repository changed.
func (panel *Panel) ResetCommitDetails() {
	d := panel.details
	panel.BeginCommitDetails(gitrepo.CommitSummary{})
	d.pinned = gitrepo.CommitSummary{}
	d.view, d.tree = gitrepo.CommitOverview{}, CommitFiles{}
	clear(d.folded)
	d.syncRows(false)
}

// SetCommitDetails shows a commit that was read.
func (panel *Panel) SetCommitDetails(view gitrepo.CommitOverview, tree CommitFiles) {
	d := panel.details
	if view.Commit.Hash != d.commit.Hash || d.base != "" && !slices.Equal(view.Parents, []string{d.base}) {
		return
	}
	if d.base != "" {
		view.Commit = d.commit // the title of the pull
	}
	d.commit, d.view, d.tree, d.ready, d.problem = view.Commit, view, tree, true, ""
	d.followProject()
	clear(d.folded)
	d.note.Show(commitnote.Commit{Summary: view.Commit, Message: view.Message, Email: view.Email, Committer: view.Committer, Committed: view.Committed})
	d.syncRows(false)
}

// SetCommitDetailsRefs names the branches and tags that have the commit.
func (panel *Panel) SetCommitDetailsRefs(commit string, refs []string) {
	if d := panel.details; commit == d.commit.Hash {
		d.note.SetRefs(refs)
	}
}

// SetCommitDetailsError says why the files are not there.
func (panel *Panel) SetCommitDetailsError(commit, reason string) {
	if d := panel.details; commit == d.commit.Hash {
		d.problem, d.tree, d.view = reason, CommitFiles{}, gitrepo.CommitOverview{}
		d.syncRows(false)
	}
}

func (d *commitDetails) syncRows(stable bool) {
	nodes := d.tree.visible(d.folded)
	if d.browsing() {
		nodes = d.project.rows(d.changedFiles())
	}
	rows := make([]ui.ListItem, len(nodes))
	for i, node := range nodes {
		rows[i] = ui.ListItem{ID: node.rowID(), Label: node.path, Payload: node}
	}
	if stable {
		d.files.SetItemsStable(rows)
		return
	}
	d.files.SetItems(rows)
	d.files.Scroll().ScrollTo(0)
}

func (d *commitDetails) selected() (*commitNode, bool) {
	row, ok := d.files.Selected()
	if !ok || !d.ready {
		return nil, false
	}
	node, ok := row.Payload.(*commitNode)
	return node, ok
}

// CommitFileAt is the file of a row, or false for a folder.
func (panel *Panel) CommitFileAt(row ui.ListItem) (CommitFileIntent, bool) {
	d := panel.details
	node, ok := row.Payload.(*commitNode)
	if !ok || node.file == nil || node.link || !d.ready {
		return CommitFileIntent{}, false
	}
	intent := CommitFileIntent{Commit: d.commit, File: *node.file, Whole: node.whole, Range: d.base != ""}
	if len(d.view.Parents) > 0 {
		intent.Parent = d.view.Parents[0]
	}
	return intent, true
}

// CommitRowFiles are the files of rows and the commit that has them. A folder
// stands for the files in it. ok is false while the half shows no single commit.
func (panel *Panel) CommitRowFiles(rows []ui.ListItem) (files []gitrepo.CommitFile, commit gitrepo.CommitSummary, ok bool) {
	d := panel.details
	if !d.ready || d.base != "" || d.browsing() {
		return nil, gitrepo.CommitSummary{}, false
	}
	seen := map[string]bool{}
	for _, row := range rows {
		node, known := row.Payload.(*commitNode)
		if !known {
			continue
		}
		for _, file := range d.tree.under(node) {
			if !seen[file.Path] {
				seen[file.Path] = true
				files = append(files, *file)
			}
		}
	}
	return files, d.commit, len(files) > 0
}

// foldKey opens and closes folders with Right and Left. Left on a file or on a
// closed folder goes to the folder that has it.
func (d *commitDetails) foldKey(key tea.KeyPressMsg) bool {
	node, ok := d.selected()
	if !ok || key.Mod != 0 || key.Code != tea.KeyLeft && key.Code != tea.KeyRight {
		return false
	}
	open := node.folder() && d.isOpen(node)
	switch {
	case key.Code == tea.KeyRight && node.folder() && !open:
		d.toggle(node)
	case key.Code == tea.KeyRight:
		d.files.SelectIndex(min(d.files.SelectedIndex()+1, len(d.files.Items())-1))
	case open:
		d.toggle(node)
	default:
		for i := d.files.SelectedIndex() - 1; i >= 0; i-- {
			if up := d.files.Items()[i].Payload.(*commitNode); up.depth < node.depth {
				d.files.SelectIndex(i)
				break
			}
		}
	}
	return true
}

func (d *commitDetails) toggle(node *commitNode) {
	if d.browsing() {
		d.project.open[node.path] = !d.project.open[node.path]
	} else {
		d.folded[node.path] = !d.folded[node.path]
	}
	d.syncRows(true)
}

func (d *commitDetails) isOpen(node *commitNode) bool {
	if d.browsing() {
		return d.project.open[node.path]
	}
	return !d.folded[node.path]
}

// handle runs the actions of this half that no owner has to know.
func (d *commitDetails) handle(action ui.Action) (*ui.Action, bool) {
	switch action.ID {
	case "gitpanel.commit-back":
		d.leaveBrowser()
		return nil, true
	case actionCommitRow:
		node, ok := d.selected()
		if !ok {
			return nil, true
		}
		if node.folder() {
			d.toggle(node)
			return nil, true
		}
		row, _ := d.files.Selected()
		intent, ok := d.panel.CommitFileAt(row)
		if !ok {
			return nil, true
		}
		return &ui.Action{ID: ActionCommitFile, Payload: intent}, true
	case actionCommitProject:
		d.showProject(!d.all)
		return nil, true
	case actionCommitPull:
		d.whole, d.wholeAt = true, ""
		return nil, true
	case actionCommitExpand:
		clear(d.folded)
		d.syncRows(true)
		return nil, true
	case actionCommitCollapse:
		if d.browsing() {
			d.project.closeAll()
			d.syncRows(true)
			return nil, true
		}
		for _, path := range d.tree.folders() {
			d.folded[path] = true
		}
		d.syncRows(true)
		return nil, true
	}
	return nil, false
}

// ---- layout and paint -------------------------------------------------------

func (d *commitDetails) children() []ui.Component {
	return []ui.Component{d.back, d.pullFiles, d.browse, d.open, d.expand, d.fold, d.more, d.box, d.bar, d.rule, d.note.Reader(), d.divider}
}

func (d *commitDetails) hide(ctx ui.LayoutContext) {
	d.shown = false
	d.head = ui.Rect{}
	for _, child := range d.children() {
		child.Layout(ctx, ui.Rect{})
	}
	d.note.Layout(ctx, ui.Rect{})
}

// filesHeight gives the message the rows that it needs and the files the rest.
func (d *commitDetails) filesHeight(total int) int {
	return total - 1 - min(d.note.Rows(d.noteWidth), int(commitMessageShare*float64(total)))
}

// layout takes its half from area and returns the rest, which is all of it
// when there is no room for both.
func (d *commitDetails) layout(ctx ui.LayoutContext, area ui.Rect) ui.Rect {
	d.hide(ctx)
	solo := d.pinned.Hash != ""
	if !solo && (ctx.Phone() || area.H < minCommitDetailsRows || area.W < minCommitListWidth+d.split.DividerSize()+minCommitDetailsWidth) {
		return area
	}
	d.shown = true
	log, pane := ui.Rect{}, area
	if !solo {
		log, pane = d.divider.LayoutSplit(ctx, area)
	}
	d.head = ui.Rect{X: pane.X + 1, Y: pane.Y, W: max(0, actionEnd(pane.W)-1), H: 1}
	end := d.head.X + d.head.W
	d.browse.SetName(projectOff)
	d.browse.SetGlyph(ui.ActionIcon{Text: "All files", Nerd: ui.FolderIcon.Nerd}.ForFont(d.panel.tokens.NerdFont()))
	buttons := []*ui.IconButton{d.browse, d.open, d.expand, d.fold, d.more}
	if d.browsing() {
		d.browse.SetName(projectOn)
		d.browse.SetGlyph(ui.ActionIcon{Text: "Changed files", Nerd: ui.OpenFolderIcon.Nerd}.ForFont(d.panel.tokens.NerdFont()))
		buttons = []*ui.IconButton{d.browse, d.fold, d.more} // folders open one by one
	}
	switch {
	case solo:
		buttons = []*ui.IconButton{d.browse, d.back}
	case d.base != "":
		buttons = []*ui.IconButton{d.expand, d.fold} // the others work on one commit
	case d.pull.Tip != "":
		buttons = slices.Insert(buttons, len(buttons)-1, d.pullFiles) // the first ones give way
	}
	for _, button := range slices.Backward(buttons) {
		w := button.Measure(ctx, ui.Loose(d.head.W, 1)).W
		if end-w < d.head.X+12 && button != d.back {
			break
		}
		end -= w
		button.Layout(ctx, ui.Rect{X: end, Y: pane.Y, W: w, H: 1})
	}
	d.head.W = max(0, end-d.head.X-1)
	if solo {
		d.box.Layout(ctx, ui.Rect{X: pane.X, Y: pane.Y + 1, W: max(0, pane.W-ui.ScrollbarWidth), H: max(0, pane.H-1)})
		d.bar.Layout(ctx, ui.Rect{X: pane.X + pane.W - ui.ScrollbarWidth, Y: pane.Y + 1, W: ui.ScrollbarWidth, H: max(0, pane.H-1)})
		return log
	}
	d.noteWidth = pane.W - 1
	files, message := d.rule.LayoutSplit(ctx, ui.Rect{X: pane.X, Y: pane.Y + 1, W: pane.W, H: pane.H - 1})
	barW := 0
	if d.bar.NeededForViewport(files.H) {
		barW = ui.ScrollbarWidth
	}
	d.box.Layout(ctx, ui.Rect{X: files.X, Y: files.Y, W: files.W - barW, H: files.H})
	d.bar.Layout(ctx, ui.Rect{X: files.X + files.W - barW, Y: files.Y, W: barW, H: files.H})
	d.note.Layout(ctx, ui.Rect{X: message.X + 1, Y: message.Y, W: message.W - 1, H: message.H})
	return log
}

func (d *commitDetails) paint(buf *surface.CellBuffer, x, y int) {
	if !d.shown {
		return
	}
	tokens := d.panel.tokens
	bg := tokens.Color(ui.ColorBg)
	if head := d.head; !head.Empty() {
		col, end := x+head.X, x+head.X+head.W
		write := func(text string, role ui.SemanticColor, attr cell.Attrs) {
			if col < end {
				col = buf.WriteString(col, y+head.Y, rendering.TruncateVisual(text, end-col, "…"), tokens.Color(role), bg, attr)
			}
		}
		switch files := len(d.view.Files) + d.view.Hidden; {
		case d.commit.Hash == "":
			write("Select a commit", ui.ColorMuted, 0)
		case d.problem != "":
			write(d.problem, ui.ColorError, 0)
		case !d.ready:
			write("Reading files…", ui.ColorMuted, 0)
		case d.browsing():
			write(d.projectNote(), ui.ColorFg, cell.AttrBold)
		case files == 0:
			write("No files changed", ui.ColorMuted, 0)
		default:
			write(fileCount(files), ui.ColorFg, cell.AttrBold)
			plus, minus := gitdiff.ChangedLines(d.tree.added, d.tree.removed)
			gap := "  "
			if d.tree.added > 0 {
				write(gap+plus, ui.ColorDiffAddition, 0)
				gap = " "
			}
			if d.tree.removed > 0 {
				write(gap+minus, ui.ColorDiffDeletion, 0)
			}
			if d.view.Hidden > 0 {
				write(fmt.Sprintf("  The first %d show", len(d.view.Files)), ui.ColorMuted, 0)
			}
		}
	}
	d.note.Paint(buf, x, y)
}

func folderIcon(open bool) string {
	if open {
		return ui.OpenFolderIcon.Nerd
	}
	return ui.FolderIcon.Nerd
}

// commitIndent is the width of one level of the tree.
const commitIndent = 2

// paintRow draws a folder or a file. The counts and the letter of the state
// end on one column, whatever the depth of the name.
func (d *commitDetails) paintRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	node, ok := item.Payload.(*commitNode)
	if !ok {
		return
	}
	if !d.ready {
		state = ui.StateDisabled // the files of the commit before
	}
	fill, ink, muted := paintRowFrame(buf, x, y, width, tokens, state)
	node.paintLine(buf, x, y, width, ink, muted, fill, tokens, state == ui.StateFocused, d.ready, !d.isOpen(node))
}

// CommitFileRow is one visible row of the shared comparison tree.
type CommitFileRow struct {
	node   *commitNode
	folded bool
}

// Rows applies the same folder visibility as the commit reader.
func (tree *CommitFiles) Rows(folded map[string]bool) []CommitFileRow {
	nodes := tree.visible(folded)
	rows := make([]CommitFileRow, len(nodes))
	for i, n := range nodes {
		rows[i] = CommitFileRow{node: n, folded: folded[n.path]}
	}
	return rows
}

// Entry returns the path, displayed name and type of this row.
func (r CommitFileRow) Entry() (path, name string, folder bool) {
	return r.node.path, r.node.name, r.node.folder()
}

// PaintDetail draws the row inside a grouped list with its own selection fill.
func (r CommitFileRow) PaintDetail(buf *surface.CellBuffer, x, y, width int, ink, muted, fill cell.Color, tokens *ui.TokenSet, focused bool) {
	r.node.paintLine(buf, x, y, width, ink, muted, fill, tokens, focused, true, r.folded)
}

func (n *commitNode) paintLine(buf *surface.CellBuffer, x, y, width int, ink, muted, fill cell.Color, tokens *ui.TokenSet, filled, ready, folded bool) {
	col, end := x+1+n.depth*commitIndent, x+width-1
	if col >= end {
		return
	}
	mark := ui.DisclosureMark{X: col, Y: y, W: ui.DisclosureMarkWidth, H: 1, Expanded: !folded}
	col += ui.DisclosureMarkWidth
	if n.note {
		buf.WriteString(col, y, rendering.TruncateVisual(n.name, end-col, "…"), muted, fill, 0)
		return
	}
	if n.folder() {
		mark.Paint(buf, 0, 0, tokens, muted, fill, ui.StateDefault)
		if tokens.NerdFont() && col+4 < end {
			icon := folderIcon(!folded)
			role := tokens.TreeDirIcon()
			if filled || !ready {
				role = muted
			}
			buf.WriteString(col, y, icon, role, fill, 0)
			col += rendering.VisibleWidth(icon) + 2
		}
		col = buf.WriteString(col, y, rendering.TruncateMiddleVisual(n.name, end-col, "…"), ink, fill, 0)
		if count := "  " + fileCount(n.files); n.files >= 0 && col+rendering.VisibleWidth(count) <= end {
			buf.WriteString(col, y, count, muted, fill, 0)
		}
		return
	}
	file := n.file
	role := func(r ui.SemanticColor) cell.Color {
		if filled || !ready {
			return muted
		}
		return tokens.Color(r)
	}
	end--
	buf.WriteString(end, y, file.Code, role(gitdiff.CodeRole(file.Code, gitrepo.AreaStaged)), fill, cell.AttrBold)
	end -= 2
	plus, minus := gitdiff.ChangedLines(file.Added, file.Removed)
	if file.Binary {
		plus, minus = "", "binary"
	}
	// A file that only moved has no lines to count.
	counted := !n.whole && (file.Binary || file.Added+file.Removed > 0)
	if n.link {
		note := "submodule"
		if at := end + 2 - rendering.VisibleWidth(note); at > col+minNameCols {
			buf.WriteString(at, y, note, muted, fill, 0)
			end = at - 1
		}
	}
	if w := rendering.VisibleWidth(plus+minus) + 1; counted && end-w-col >= minNameCols {
		at := end - rendering.VisibleWidth(minus)
		inkMinus := role(ui.ColorDiffDeletion)
		if file.Binary {
			inkMinus = muted
		}
		buf.WriteString(at, y, minus, inkMinus, fill, 0)
		if plus != "" {
			at -= rendering.VisibleWidth(plus) + 1
			buf.WriteString(at, y, plus, role(ui.ColorDiffAddition), fill, 0)
		}
		end = at - 1
	}
	iconInk := cell.NoColor
	if filled || !ready {
		iconInk = muted
	}
	col += tokens.PaintFileIcon(buf, col, y, end-col, n.name, iconInk, fill)
	if file.Code == "D" && !filled {
		ink = muted
	}
	col = buf.WriteString(col, y, rendering.TruncateVisual(n.name, max(0, end-col), "…"), ink, fill, 0)
	if file.OriginalPath != "" && col+4 < end {
		buf.WriteString(col, y, rendering.TruncateMiddleVisual("  ← "+file.OriginalPath, end-col, "…"), muted, fill, 0)
	}
}
