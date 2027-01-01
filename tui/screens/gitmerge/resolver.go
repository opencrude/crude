// Package gitmerge resolves the conflicts of a stopped merge, rebase,
// cherry-pick or revert. Each conflicted file opens in the shared comparison:
// the current side on the left, the incoming side on the right, one change per
// conflict, accepted with the same bar, keys and gutter boxes as every other
// comparison. The owner reads files, writes resolutions and runs Git.
package gitmerge

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/text/textdiff"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/diffview"
	"crude/tui/surface"
	"crude/tui/ui"
)

const (
	ScreenID ui.ComponentID = "git-merge/body"
	filesID  ui.ComponentID = "git-merge/files"
	viewerID ui.ComponentID = "git-merge/comparison"
	barID    ui.ComponentID = "git-merge/actions"

	// Decisions handed to the owner.
	DecideSelect   = "select"   // Path
	DecideSave     = "save"     // Path, Fingerprint, Choices
	DecideOpen     = "open"     // Path, Line (1-based)
	DecideSuggest  = "suggest"  // Path, Fingerprint
	DecideSimple   = "simple"   // resolve what needs no decision
	DecideAbort    = "abort"    //
	DecideComplete = "complete" //
	DecideClose    = "close"    //

	actionBrowse   = "git-merge.browse"
	actionSave     = "git-merge.save"
	actionOpen     = "git-merge.open"
	actionSuggest  = "git-merge.suggest"
	actionSimple   = "git-merge.simple"
	actionAbort    = "git-merge.abort"
	actionComplete = "git-merge.complete"
	actionClose    = "git-merge.close"
	actionFile     = "git-merge.file"

	// resolverBodyY is the first row of the files, one blank row below the
	// summary. A window under roomyHeight rows has no blank row.
	resolverBodyY = 2
	roomyHeight   = 20
)

// Decision is one user decision for the owner to carry out.
type Decision struct {
	Kind        string
	Path        string
	Fingerprint string
	Choices     []gitrepo.ConflictChoice
	Line        int
}

type fileDecisions struct {
	fingerprint string
	choices     []diffview.Choice
}

// Resolver is the body of the merge dialog.
type Resolver struct {
	ui.Base
	tokens    *ui.TokenSet
	files     *ui.List
	browse    *ui.Button
	browsing  bool
	saved     map[string]fileDecisions
	viewer    *diffview.Screen
	actions   *ui.ActionBar
	decide    func(Decision) tea.Cmd
	operation string
	conflicts []string
	file      *gitrepo.ConflictFile
	loading   string
	busy      string
	errText   string
	divider   *ui.SplitDivider
	viewArea  ui.Rect
}

func New(tokens *ui.TokenSet, decide func(Decision) tea.Cmd) *Resolver {
	r := &Resolver{Base: ui.NewBase(ScreenID), tokens: tokens, decide: decide}
	r.saved = make(map[string]fileDecisions)
	r.browse = ui.NewButton("git-merge/browse", "Files", actionBrowse)
	r.browse.SetTokens(tokens)
	r.browse.SetVariant(ui.VariantSecondary)
	r.browse.SetRowAction(ui.ActionIcon{})
	r.files = ui.NewList(filesID, tokens)
	r.files.SetActivateAction(actionFile)
	r.files.SetActivateOnClick(true)
	split := ui.NewSplitModel(ui.Horizontal)
	split.SetMinSizes(14, 44)
	split.SetDefaultSize(func(w int) int { return min(34, w/4) })
	r.divider = ui.NewSplitDivider(ui.NewID(ScreenID, "divider"), split)
	r.divider.SetTokens(tokens)
	r.divider.SetColorRole(ui.ColorPopupDivider)
	r.divider.SetSurfaceBackground(ui.ColorPopupBg)
	r.viewer = diffview.NewWithID(tokens.Theme(), viewerID)
	r.viewer.SetTokens(tokens)
	r.viewer.SetResolvable(true, diffview.ChoiceNone)
	r.viewer.EnableResult()
	r.viewer.SetOnResolutionChange(r.syncActions)
	r.actions = ui.NewActionBar(barID, tokens)
	r.actions.SetWrap(true)
	r.actions.SetCancelAction(actionClose)
	r.syncActions()
	return r
}

// SetTokens updates the entire dialog, including controls that a narrow
// layout temporarily removes from the host.
func (r *Resolver) SetTokens(tokens *ui.TokenSet) {
	r.tokens = tokens
	r.files.SetTokens(tokens)
	r.browse.SetTokens(tokens)
	r.actions.SetTokens(tokens)
	r.viewer.SetTokens(tokens)
	r.divider.SetTokens(tokens)
}

// DocumentID is the comparison pane that takes keyboard focus.
func (r *Resolver) DocumentID() ui.ComponentID { return r.viewer.DocumentID() }

// Prepare builds the comparison of a conflicted file off the UI goroutine:
// the current side on the left, the incoming side on the right, one change
// for each conflict region.
func Prepare(ctx context.Context, file gitrepo.ConflictFile) (diffview.Prepared, error) {
	var before, after strings.Builder
	var changes []textdiff.Hunk
	current, incoming := "", ""
	old, next := 0, 0
	for _, segment := range file.Segments {
		if segment.Conflict == nil {
			for _, line := range segment.Text {
				before.WriteString(line)
				after.WriteString(line)
			}
			old += len(segment.Text)
			next += len(segment.Text)
			continue
		}
		region := segment.Conflict
		if current == "" {
			current, incoming = markerLabel(region.CurrentLabel), markerLabel(region.IncomingLabel)
		}
		changes = append(changes, textdiff.Hunk{OldStart: old, NewStart: next, OldLines: region.Current, NewLines: region.Incoming})
		for _, line := range region.Current {
			before.WriteString(line)
		}
		for _, line := range region.Incoming {
			after.WriteString(line)
		}
		old += len(region.Current)
		next += len(region.Incoming)
	}
	return diffview.PrepareChangesContext(ctx, diffview.Comparison{
		Path: file.Path, BeforeLabel: sideLabel("Current", current), AfterLabel: sideLabel("Incoming", incoming),
		Before: before.String(), After: after.String(),
	}, changes)
}

func sideLabel(side, marker string) string {
	if marker == "" {
		return side
	}
	return side + " · " + marker
}

// SetConflicts installs the paths still conflicted and the operation they
// belong to. The loaded file stays until it is no longer conflicted.
func (r *Resolver) SetConflicts(operation string, paths []string) {
	if r.operation != operation {
		clear(r.saved)
		r.file = nil
		r.viewer.SetPrepared(diffview.Prepared{})
	}
	if len(r.saved) > 0 {
		stillOpen := make(map[string]bool, len(paths))
		for _, path := range paths {
			stillOpen[path] = true
		}
		for path := range r.saved {
			if !stillOpen[path] {
				delete(r.saved, path)
			}
		}
	}
	if len(paths) < 2 {
		r.browsing = false
	}
	r.operation, r.conflicts = operation, append([]string(nil), paths...)
	items := make([]ui.ListItem, 0, len(paths)+1)
	for _, path := range paths {
		dir, name := filepath.Split(path)
		items = append(items, ui.ListItem{ID: path, Label: name, FilePath: path, Detail: strings.TrimSuffix(dir, "/"), Payload: path, Command: true})
	}
	if len(items) == 0 {
		items = append(items, ui.ListItem{ID: "done", Label: "All conflicts resolved", Disabled: true})
	}
	r.files.SetItemsStable(items)
	if r.file != nil && !containsPath(paths, r.file.Path) {
		r.file = nil
		r.viewer.SetPrepared(diffview.Prepared{})
	}
	if r.file != nil {
		r.selectListPath(r.file.Path)
	}
	r.syncActions()
}

func containsPath(paths []string, want string) bool {
	return slices.Contains(paths, want)
}

func (r *Resolver) selectListPath(path string) {
	for i, item := range r.files.Items() {
		if item.ID == path {
			r.files.SelectIndex(i)
			return
		}
	}
}

// Conflicts lists the paths the dialog shows as conflicted.
func (r *Resolver) Conflicts() []string { return r.conflicts }

// Loading reports the path being read, if any.
func (r *Resolver) Loading() string { return r.loading }

// SetLoading marks path as being read.
func (r *Resolver) SetLoading(path string) {
	r.browsing = false
	r.loading, r.errText = path, ""
	r.selectListPath(path)
	r.syncActions()
}

// SetFile shows a conflicted file and its prepared comparison. Choices stay
// when the same bytes are shown again.
func (r *Resolver) SetFile(file gitrepo.ConflictFile, prepared diffview.Prepared) {
	if r.file != nil && r.file.Fingerprint != "" && containsPath(r.conflicts, r.file.Path) {
		r.saved[r.file.Path] = fileDecisions{fingerprint: r.file.Fingerprint, choices: r.viewer.Choices()}
	}
	previous := r.saved[file.Path]
	delete(r.saved, file.Path)
	r.browsing = false
	copy := file
	r.file, r.loading, r.errText = &copy, "", ""
	r.viewer.SetPrepared(prepared)
	if file.Fingerprint != "" && previous.fingerprint == file.Fingerprint {
		r.viewer.SetChoices(previous.choices)
	}
	r.selectListPath(file.Path)
	r.syncActions()
}

// File is the conflicted file being resolved.
func (r *Resolver) File() (gitrepo.ConflictFile, bool) {
	if r.file == nil {
		return gitrepo.ConflictFile{}, false
	}
	return *r.file, true
}

// MenuAt offers decisions only on a conflict in this exact loaded file.
func (r *Resolver) MenuAt(host *ui.Host, x, y int, current func() bool, changed func()) *ui.ContextMenuState {
	file := r.file
	valid := func() bool {
		return current() && file != nil && r.file == file && r.busy == "" && r.loading == "" && !r.browsing
	}
	if !valid() {
		return nil
	}
	return r.viewer.ResolutionMenuAt(host, x, y, valid, changed)
}

// Suggest fills undecided regions of this exact preview. It never writes
// the file, stages changes or replaces an answer made during the request.
func (r *Resolver) Suggest(path, fingerprint string, proposed []gitrepo.ConflictChoice) bool {
	if r.file == nil || r.file.Path != path || fingerprint == "" || r.file.Fingerprint != fingerprint || r.busy != "" || r.loading != "" {
		return false
	}
	choices := r.viewer.Choices()
	if len(choices) != len(proposed) {
		return false
	}
	changed := false
	for i, c := range proposed {
		if choices[i] != diffview.ChoiceNone || c == gitrepo.ChooseNone {
			continue
		}
		switch c {
		case gitrepo.ChooseCurrent:
			choices[i] = diffview.ChoiceLeft
		case gitrepo.ChooseIncoming:
			choices[i] = diffview.ChoiceRight
		case gitrepo.ChooseBoth:
			choices[i] = diffview.ChoiceBoth
		default:
			return false
		}
		changed = true
	}
	if changed {
		r.viewer.SetChoices(choices)
		r.syncActions()
	}
	return changed
}

// Choices returns the decided choice of every conflict in the file.
func (r *Resolver) Choices() []gitrepo.ConflictChoice {
	choices := r.viewer.Choices()
	out := make([]gitrepo.ConflictChoice, len(choices))
	for i, choice := range choices {
		switch choice {
		case diffview.ChoiceLeft:
			out[i] = gitrepo.ChooseCurrent
		case diffview.ChoiceRight:
			out[i] = gitrepo.ChooseIncoming
		case diffview.ChoiceBoth:
			out[i] = gitrepo.ChooseBoth
		}
	}
	return out
}

// SetBusy labels a running write or Git command; empty clears it.
func (r *Resolver) SetBusy(label string) {
	r.busy = label
	r.syncActions()
}

func (r *Resolver) SetError(err error) {
	r.busy, r.loading = "", ""
	r.errText = ""
	if err != nil {
		r.errText = err.Error()
	}
	r.syncActions()
}

func (r *Resolver) decided() bool {
	return r.file != nil && len(r.viewer.Choices()) > 0 && r.viewer.Decided()
}

func operationLabel(operation string) (doing, finish string) {
	switch operation {
	case "":
		return "Working tree", ""
	case gitrepo.OperationRebase:
		return "Rebasing", "Continue rebase"
	case gitrepo.OperationCherryPick:
		return "Cherry-picking", "Continue cherry-pick"
	case gitrepo.OperationRevert:
		return "Reverting", "Continue revert"
	}
	return "Merging", "Complete merge"
}

// syncActions keeps the file decision in the comparison's own bar (Keep
// buttons, change navigation, Resolve file) and the operation decisions in
// the dialog's action row.
func (r *Resolver) syncActions() {
	_, finish := operationLabel(r.operation)
	idle := r.busy == "" && r.loading == ""
	r.viewer.SetCommit("Resolve file", "Ctrl+S", actionSave, idle && r.file != nil)
	buttons := []ui.ActionBarButton{{ID: "git-merge/open", Label: "Open in editor", Shortcut: "E", Action: actionOpen, Enabled: idle && r.file != nil, Variant: ui.VariantSecondary}}
	buttons = append(buttons, ui.ActionBarButton{ID: "git-merge/suggest", Label: "Suggest choices…", Shortcut: "S", Action: actionSuggest, Enabled: idle && r.file != nil, Variant: ui.VariantSecondary})
	buttons = append(buttons, ui.ActionBarButton{ID: "git-merge/simple", Label: "Resolve simple conflicts…", Shortcut: "R", Action: actionSimple, Enabled: idle && len(r.conflicts) > 0, Variant: ui.VariantSecondary})
	if r.operation != "" {
		buttons = append(buttons, ui.ActionBarButton{ID: "git-merge/complete", Label: finish, Action: actionComplete, Enabled: idle && len(r.conflicts) == 0, Variant: ui.VariantPrimary}, ui.ActionBarButton{ID: "git-merge/abort", Label: "Abort…", Action: actionAbort, Enabled: idle, Variant: ui.VariantDanger})
	}
	buttons = append(buttons, ui.ActionBarButton{ID: "git-merge/close", Label: "Close", Action: actionClose, Enabled: true, Variant: ui.VariantSecondary})
	r.actions.SetButtons(buttons...)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// markerLabel shortens a full commit id (a pull merges a commit, not a
// branch) to the abbreviation Git prints elsewhere.
func markerLabel(label string) string {
	if len(label) == 40 && strings.Trim(label, "0123456789abcdef") == "" {
		return label[:7]
	}
	return label
}

func (r *Resolver) Children() []ui.Component {
	var children []ui.Component
	if !r.browsing {
		children = append(children, r.viewer, r.actions)
	}
	if !r.browse.Bounds().Empty() {
		children = append(children, r.browse)
	}
	if !r.files.Bounds().Empty() {
		children = append(children, r.files)
	}
	if !r.divider.Bounds().Empty() {
		children = append(children, r.divider)
	}
	return children
}

func (r *Resolver) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout: the summary row, then the file list beside the comparison (whose
// bar holds the file's decisions), then the operation actions.
func (r *Resolver) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	r.SetBounds(bounds)
	bodyY := resolverBodyY
	if bounds.H < roomyHeight {
		bodyY--
	}
	var browse ui.Rect
	if bounds.W < 80 && len(r.conflicts) > 1 {
		label := "Files"
		if r.browsing {
			label = "Back"
		}
		r.browse.SetLabel(label)
		r.browse.SetDisabled(r.busy != "" || r.loading != "")
		w := min(bounds.W, ui.ButtonWidth("Files"))
		height := 1
		if ctx.Touch && bounds.H >= ui.PhoneTargetRows+6 {
			height = ui.PhoneTargetRows
			w = min(bounds.W, ui.TouchButtonWidth("Files"))
			bodyY = height
		}
		browse = ui.Rect{X: bounds.W - w, W: w, H: min(height, bounds.H)}
	} else {
		r.browsing = false
	}
	r.browse.Layout(ctx, browse)
	barH := min(bounds.H, r.actions.HeightAt(ctx, bounds.W, max(1, bounds.H-bodyY-2)))
	if r.browsing {
		barH = 0
	}
	bodyH := max(0, bounds.H-bodyY-barH-1)
	r.viewArea = ui.Rect{Y: bodyY, W: bounds.W, H: bodyH}
	var files ui.Rect
	if bounds.W >= 80 && bodyH > 0 {
		files, r.viewArea = r.divider.LayoutSplit(ctx, r.viewArea)
	} else {
		r.divider.Layout(ctx, ui.Rect{})
	}
	if r.browsing {
		files = r.viewArea
	}
	r.files.Layout(ctx, files)
	if r.browsing || r.file == nil && r.loading == "" {
		// No file to decide: no comparison and no decision bar, only the
		// message Paint writes in their place.
		r.viewer.Layout(ctx, ui.Rect{})
	} else {
		r.viewer.Layout(ctx, r.viewArea)
	}
	r.actions.Layout(ctx, ui.Rect{Y: max(0, bounds.H-barH), W: bounds.W, H: barH})
}

func (r *Resolver) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	bounds := r.Bounds()
	tokens := r.tokens
	bg := tokens.Color(ui.ColorPopupBg)
	x, y := originX+bounds.X, originY+bounds.Y
	doing, finish := operationLabel(r.operation)
	summary := fmt.Sprintf("%s · %d file%s with conflicts", doing, len(r.conflicts), plural(len(r.conflicts)))
	role := ui.ColorFg
	switch {
	case r.errText != "":
		summary, role = ui.IconText(ui.ErrorIcon.ForFont(r.tokens.NerdFont()), r.errText), ui.ColorError
	case r.busy != "":
		summary, role = r.busy+"…", ui.ColorMuted
	case r.loading != "":
		summary, role = "Reading "+r.loading+"…", ui.ColorMuted
	case r.file != nil && !r.browsing && r.files.Bounds().Empty():
		labels := ui.FileLabels{Tokens: tokens}
		summary = labels.File(rendering.SanitizeForTerminal(r.file.Path))
		if len(r.conflicts) > 1 {
			summary += fmt.Sprintf(" · %d files", len(r.conflicts))
		}
	case len(r.conflicts) == 0:
		summary, role = ui.SuccessIcon.Prefix(r.tokens.NerdFont(), "Every conflict is resolved. "+finish+" to finish."), ui.ColorSuccess
	}
	room := bounds.W
	if !r.browse.Bounds().Empty() {
		room = max(0, r.browse.Bounds().X-1)
	}
	buf.WriteString(x, y+max(0, r.browse.Bounds().H-1)/2, rendering.TruncateMiddleVisual(summary, room, "…"), tokens.Color(role), bg, cell.AttrBold)
	if r.browsing {
		return
	}
	if r.file == nil && r.loading == "" {
		message := "Select a conflicted file"
		if len(r.conflicts) == 0 {
			message = "Every file is resolved and staged. " + finish + " to record it, or Abort to return to the branch as it was."
		}
		left := r.viewArea.X + 2
		buf.WriteString(x+left, y+r.viewArea.Y+1, rendering.TruncateVisual(message, max(0, bounds.W-left), "…"), tokens.Color(ui.ColorMuted), bg, 0)
	}
}

func (r *Resolver) emit(decision Decision) ui.EventResult {
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	if r.decide != nil {
		result.Cmd = r.decide(decision)
	}
	return result
}

func (r *Resolver) act(action string) ui.EventResult {
	switch action {
	case actionBrowse:
		if !r.browse.Bounds().Empty() && !r.browse.Disabled() {
			r.browsing = !r.browsing
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout}
	case actionSave:
		if r.file == nil || !r.decided() || r.busy != "" || r.loading != "" || r.browsing {
			return ui.EventResult{Handled: true}
		}
		return r.emit(Decision{Kind: DecideSave, Path: r.file.Path, Fingerprint: r.file.Fingerprint, Choices: r.Choices()})
	case actionOpen:
		if r.file == nil {
			return ui.EventResult{Handled: true}
		}
		line := 1
		if conflicts := r.file.Conflicts(); len(conflicts) > 0 {
			current := min(max(0, r.viewer.CurrentChange()), len(conflicts)-1)
			line = conflicts[current].StartLine + 1
		}
		return r.emit(Decision{Kind: DecideOpen, Path: r.file.Path, Line: line})
	case actionSuggest:
		if r.file == nil || r.busy != "" || r.loading != "" {
			return ui.EventResult{Handled: true}
		}
		return r.emit(Decision{Kind: DecideSuggest, Path: r.file.Path, Fingerprint: r.file.Fingerprint})
	case actionSimple:
		if len(r.conflicts) == 0 || r.busy != "" {
			return ui.EventResult{Handled: true}
		}
		return r.emit(Decision{Kind: DecideSimple})
	case actionAbort:
		if r.operation == "" {
			return ui.EventResult{Handled: true}
		}
		return r.emit(Decision{Kind: DecideAbort})
	case actionComplete:
		if r.operation == "" || len(r.conflicts) > 0 {
			return ui.EventResult{Handled: true}
		}
		return r.emit(Decision{Kind: DecideComplete})
	case actionClose:
		return r.emit(Decision{Kind: DecideClose})
	case actionFile:
		r.browsing = false
		if item, ok := r.files.Selected(); ok {
			if path, ok := item.Payload.(string); ok && r.busy == "" && (r.file == nil || r.file.Path != path) {
				return r.emit(Decision{Kind: DecideSelect, Path: path})
			}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout}
	}
	return ui.EventResult{}
}

// Handle owns the dialog keys. Change keys (1, 2, 3, 0, n, p) belong to the
// shared comparison; keys that reach the dialog body go there too.
func (r *Resolver) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	if evt.Key.String() == "f" || r.browsing && evt.Key.String() == "esc" {
		return r.act(actionBrowse)
	}
	if r.browsing {
		res := r.files.Handle(ctx, evt)
		if res.Action != nil && res.Action.ID == actionFile {
			return r.act(actionFile)
		}
		return res
	}
	switch evt.Key.String() {
	case "e":
		return r.act(actionOpen)
	case "s":
		return r.act(actionSuggest)
	case "r":
		return r.act(actionSimple)
	case "ctrl+s":
		return r.act(actionSave)
	case "esc":
		return r.act(actionClose)
	}
	return r.viewer.Handle(ctx, evt)
}

func (r *Resolver) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if action.ID == ui.ActionSplitResize {
		return ui.EventResult{Handled: true}
	}
	if result := r.act(action.ID); result.Handled {
		return result
	}
	return ui.EventResult{Action: &action}
}

func (r *Resolver) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: "Resolve conflicts", Description: fmt.Sprintf("%d conflicted files", len(r.conflicts))}
}
