package gitreview

import (
	"fmt"
	"strings"

	"crude/workspace/gitrepo"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// ScreenPrefix starts every review component ID; each tab's screen has its
// own instance prefix so several reviews can be visible at once.
const ScreenPrefix = "gitreview"

const (
	ActionRefresh = "gitreview.refresh"
	ActionReturn  = "gitreview.return"
	// ActionOpenAll asks the owner for the unscoped all-changes review tab.
	ActionOpenAll = "gitreview.open-all"

	actionPresentation = "gitreview.presentation"
	actionNavigate     = "gitreview.navigate"
	actionCollapseAll  = "gitreview.collapse-all"
	actionExpandAll    = "gitreview.expand-all"
)

// Source says what the review shows.
type Source uint8

// Review sources distinguish editable changes from immutable commit trees.
const (
	SourceChanges   Source = iota // working tree and index
	SourceCommit                  // one historical commit, read-only
	SourceRevisions               // one file between two committed revisions, read-only
)

// navigatorMinWidth is the narrowest review that keeps the file navigator.
const navigatorMinWidth = 110

// Screen is the main-area review tab.
type Screen struct {
	ui.Base
	th        *theme.Theme
	tokens    *ui.TokenSet
	document  *gitdiff.Document
	navigator *fileNavigator
	present   *ui.Button
	refresh   *ui.Button
	clear     *ui.Button
	divider   *ui.SplitDivider
	focus     func(ui.ComponentID) bool
	focused   func() ui.ComponentID
	source    Source
	all       []gitdiff.File
	scope     string // repository-relative folder or file prefix; "" = all
	commit    gitrepo.CommitSummary
	branch    string
	loading   bool
	errText   string
	query     ui.FindQuery // the last search (FindTarget)
	statusY   int
	touch     bool // laid out for a finger (Layout)
	phone     bool // laid out for a phone (layoutPhone)
	bodyTop   int
}

// New creates a review with the default instance ID.
func New(th *theme.Theme) *Screen { return NewWithID(th, ScreenPrefix) }

// NewWithID creates a review whose component IDs all start with id, so
// several review tabs can be mounted (and split side by side) at once.
func NewWithID(th *theme.Theme, id ui.ComponentID) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	screen := &Screen{Base: ui.NewBase(id), th: th, tokens: tokens}
	screen.document = gitdiff.New(ui.NewID(id, "document"), tokens)
	screen.document.SetEmptyText("")
	screen.navigator = newFileNavigator(screen)
	screen.present = ui.NewButton(ui.NewID(id, "presentation"), "Split", actionPresentation)
	screen.refresh = ui.NewButton(ui.NewID(id, "refresh"), "Refresh", ActionRefresh)
	screen.clear = ui.NewButton(ui.NewID(id, "all-changes"), "All changes", ActionOpenAll)
	split := ui.NewSplitModel(ui.Horizontal)
	split.SetMinSizes(20, 40)
	split.SetFraction(0.24)
	screen.divider = ui.NewSplitDivider(ui.NewID(id, "divider"), split)
	screen.divider.SetColorRole(ui.ColorBorder)
	screen.divider.SetFill(true)
	screen.SetTokens(tokens)
	return screen
}

// DocumentID is the component that owns keyboard focus in the review.
func (screen *Screen) DocumentID() ui.ComponentID { return ui.NewID(screen.ID(), "document") }

// NavigatorID is the file navigator.
func (screen *Screen) NavigatorID() ui.ComponentID { return ui.NewID(screen.ID(), "files") }

// DividerID is the navigator/document divider.
func (screen *Screen) DividerID() ui.ComponentID { return screen.divider.ID() }

// SetFocusHandler connects keyboard traversal to the host focus owner.
func (screen *Screen) SetFocusHandler(handler func(ui.ComponentID) bool, focused func() ui.ComponentID) {
	screen.focus, screen.focused = handler, focused
}

func (screen *Screen) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	screen.tokens = tokens
	screen.document.SetTokens(tokens)
	screen.navigator.setTokens(tokens)
	screen.divider.SetTokens(tokens)
	for _, button := range []*ui.Button{screen.present, screen.refresh, screen.clear} {
		button.SetTokens(tokens)
		button.SetVariant(ui.VariantSecondary)
		button.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
}

func (screen *Screen) SetTheme(th *theme.Theme) {
	if th != nil {
		screen.th = th
		screen.SetTokens(ui.NewTokenSet(th))
	}
}

// Source reports whether the review shows working changes or a commit.
func (screen *Screen) Source() Source { return screen.source }

// Commit is the commit shown in SourceCommit.
func (screen *Screen) Commit() gitrepo.CommitSummary { return screen.commit }

// Scope is the active path filter ("" = every change).
func (screen *Screen) Scope() string { return screen.scope }

// Title names the main tab.
func (screen *Screen) Title() string {
	if screen.source == SourceRevisions {
		return "Revision comparison"
	}
	if screen.source == SourceCommit {
		return "Commit " + screen.commit.ShortHash
	}
	if screen.scope != "" {
		name, _ := gitdiff.SplitPath(screen.scope)
		return "Changes · " + name
	}
	return "Changes"
}

// ShowChanges installs the working-tree change set. scope keeps its value
// unless changed with SetScope.
func (screen *Screen) ShowChanges(files []gitdiff.File, branch string) {
	if screen.source != SourceChanges {
		screen.document.SetFiles(nil)
	}
	screen.source, screen.branch = SourceChanges, branch
	screen.commit = gitrepo.CommitSummary{}
	screen.loading, screen.errText = false, ""
	screen.all = files
	screen.document.SetReadOnly(false)
	screen.apply()
}

// ShowCommit installs one commit's files, read-only.
func (screen *Screen) ShowCommit(evidence gitrepo.CommitEvidence, files []gitdiff.File) {
	screen.source, screen.commit, screen.scope = SourceCommit, evidence.Commit, ""
	screen.loading, screen.errText = false, ""
	screen.all = files
	screen.document.SetReadOnly(true)
	screen.document.SetFiles(nil)
	screen.apply()
}

// ShowRevisionFile installs one immutable two-tree diff, independent of HEAD.
func (screen *Screen) ShowRevisionFile(label string, files []gitdiff.File) {
	screen.source, screen.branch, screen.scope = SourceRevisions, label, ""
	screen.commit = gitrepo.CommitSummary{}
	screen.all = files
	screen.loading, screen.errText = false, ""
	screen.document.SetReadOnly(true)
	screen.document.SetFiles(nil)
	screen.apply()
}

// SetScope narrows working changes to a file or folder prefix. A tab keeps
// its scope for life; the all-changes review is a separate tab.
func (screen *Screen) SetScope(scope string) {
	screen.scope = strings.Trim(scope, "/")
	screen.apply()
}

func (screen *Screen) apply() {
	files := screen.all
	if screen.scope != "" {
		files = make([]gitdiff.File, 0, len(screen.all))
		for _, file := range screen.all {
			path := file.Path()
			if path == screen.scope || strings.HasPrefix(path, screen.scope+"/") {
				files = append(files, file)
			}
		}
	}
	screen.updateEmptyText()
	screen.document.SetFiles(files)
	screen.navigator.setFiles(files)
	screen.syncLinks()
}

func (screen *Screen) updateEmptyText() {
	if screen.loading || screen.errText != "" {
		screen.document.SetEmptyText("")
		return
	}
	empty := "No changes"
	if screen.scope != "" {
		empty = "No changes under " + screen.scope
	}
	if screen.source == SourceCommit {
		empty = "This commit changes no files"
	}
	if screen.source == SourceRevisions {
		empty = "No differences between these revisions"
	}
	screen.document.SetEmptyText(empty)
}

// Reveal scrolls the document to the file with this key.
func (screen *Screen) Reveal(key string) bool { return screen.document.RevealFile(key) }

func (screen *Screen) SetLoading(loading bool) {
	screen.loading = loading
	if loading {
		screen.errText = ""
	}
	screen.updateEmptyText()
}

func (screen *Screen) SetError(err error) {
	screen.loading = false
	screen.errText = ""
	if err != nil {
		screen.errText = err.Error()
	}
	screen.updateEmptyText()
}

func (screen *Screen) SetPresentation(presentation gitdiff.Presentation) {
	screen.document.SetPresentation(presentation)
	screen.syncLinks()
}

func (screen *Screen) Presentation() gitdiff.Presentation { return screen.document.Presentation() }

func (screen *Screen) Document() *gitdiff.Document { return screen.document }

func (screen *Screen) InvalidateWidthProfile() { screen.document.InvalidateWidthProfile() }

func (screen *Screen) syncLinks() {
	if screen.document.Presentation() == gitdiff.Split {
		screen.present.SetLabel("Unified")
	} else {
		screen.present.SetLabel("Split")
	}
}

func (screen *Screen) Children() []ui.Component {
	children := []ui.Component{}
	for _, child := range []ui.Component{screen.present, screen.refresh, screen.clear, screen.navigator, screen.divider, screen.document} {
		if !child.Bounds().Empty() {
			children = append(children, child)
		}
	}
	return children
}

func (screen *Screen) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

func (screen *Screen) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	screen.SetBounds(bounds)
	screen.touch, screen.phone = ctx.Touch, ctx.Phone()
	screen.syncLinks()
	if screen.phone {
		screen.layoutPhone(ctx, bounds)
		return
	}
	pad := screen.pad(bounds.W)
	right := bounds.W - max(pad, ui.ScrollbarWidth+1) // where the buttons of the files end
	buttons := []*ui.Button{screen.refresh, screen.present}
	if screen.scope != "" && screen.source == SourceChanges {
		buttons = append(buttons, screen.clear)
	} else {
		screen.clear.Layout(ctx, ui.Rect{})
	}
	for _, button := range buttons {
		w := button.Measure(ctx, ui.Loose(40, 1)).W
		if right-w-1 < bounds.W/2 || bounds.H < 4 {
			button.Layout(ctx, ui.Rect{})
			continue
		}
		right -= w
		button.Layout(ctx, ui.Rect{X: right, Y: 0, W: w, H: 1})
		right--
	}
	top := 1
	// The status row holds keyboard help, which a finger has no use for. A
	// touch screen shows progress, errors and find in the header row
	// instead (Paint), so the layout never depends on them.
	screen.statusY = bounds.H
	if !screen.touch {
		screen.statusY = top
		top++
	}
	top = min(top, bounds.H)
	screen.bodyTop = top
	body := ui.Rect{Y: top, W: bounds.W, H: max(0, bounds.H-top)}
	if bounds.W >= navigatorMinWidth && len(screen.navigator.files) > 1 {
		var nav ui.Rect
		nav, body = screen.divider.LayoutSplit(ctx, body)
		screen.navigator.Layout(ctx, nav)
	} else {
		screen.navigator.Layout(ctx, ui.Rect{})
		screen.divider.Layout(ctx, ui.Rect{})
	}
	screen.document.Layout(ctx, body)
}

func (screen *Screen) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	bounds := screen.Bounds()
	tokens := screen.tokens
	bg := tokens.Color(ui.ColorBg)
	ui.FillRect(buf, originX, originY, bounds, cell.BlankCell(bg))
	if bounds.Empty() {
		return
	}
	x, y := originX+bounds.X, originY+bounds.Y
	if screen.phone {
		screen.paintPhone(buf, x, y)
		return
	}
	pad := screen.pad(bounds.W)
	limit := bounds.W - pad
	for _, button := range []*ui.Button{screen.present, screen.refresh, screen.clear} {
		if !button.Bounds().Empty() {
			limit = min(limit, button.Bounds().X-1)
		}
	}
	col := x + pad
	end := x + max(pad, limit)
	write := func(text string, role ui.SemanticColor, attr cell.Attrs) {
		if col >= end || text == "" {
			return
		}
		text = rendering.TruncateVisual(text, end-col, "…")
		buf.WriteString(col, y, text, tokens.Color(role), bg, attr)
		col += rendering.VisibleWidth(text)
	}
	files, added, removed := screen.document.Stats()
	if text, role := screen.status(); screen.touch && text != "" {
		write(text, role, 0)
		return
	}
	switch screen.source {
	case SourceRevisions:
		write(screen.branch, ui.ColorFg, cell.AttrBold)
	case SourceCommit:
		write(screen.commit.ShortHash+"  ", ui.ColorAccent, cell.AttrBold)
		write(screen.commit.Subject, ui.ColorFg, cell.AttrBold)
		write("  "+screen.commit.Author, ui.ColorMuted, 0)
	default:
		title := "Working tree changes"
		if screen.scope != "" {
			title = "Changes in " + screen.scope
		}
		write(title, ui.ColorFg, cell.AttrBold)
		if screen.branch != "" {
			write("  "+gitdiff.BranchIcon(panelchrome.NerdFont(screen.th))+" "+screen.branch, ui.ColorMuted, 0)
		}
	}
	countText := "   " + fileCount(files) + "  "
	plus, minus := gitdiff.ChangedLines(added, removed)
	if files > 0 && rendering.VisibleWidth(countText) <= end-col {
		write(countText, ui.ColorMuted, 0)
	}
	if files > 0 && rendering.VisibleWidth(plus+" "+minus) <= end-col {
		write(plus+" ", ui.ColorDiffAddition, 0)
		write(minus, ui.ColorDiffDeletion, 0)
	}
	if screen.statusY < bounds.H {
		text, role := screen.status()
		buf.WriteString(x+pad, y+screen.statusY, rendering.TruncateVisual(text, max(0, bounds.W-2*pad), "…"), tokens.Color(role), bg, 0)
	}
}

func fileCount(files int) string {
	if files == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", files)
}

// pad is the side inset of the header and status rows: the phone margin
// for a finger.
func (screen *Screen) pad(width int) int {
	if screen.touch {
		return min(ui.PhoneMargin, width/4)
	}
	return min(screen.tokens.PadLR(), width/4)
}

// status is the status row: an error, progress, or keyboard help.
// A finger gets no keyboard help.
func (screen *Screen) status() (string, ui.SemanticColor) {
	switch {
	case screen.errText != "":
		return ui.ErrorIcon.ForFont(screen.tokens.NerdFont()) + " " + screen.errText, ui.ColorError
	case screen.loading:
		return "Reading changes…", ui.ColorMuted
	case screen.touch:
		return "", ui.ColorMuted
	case screen.source == SourceRevisions:
		return "Read-only · Ctrl+F find · v split/unified · Esc back", ui.ColorMuted
	case screen.source != SourceChanges:
		return "Read-only · drag to copy · Ctrl+F find · ]/[ files · n/p hunks · double-click opens the line", ui.ColorMuted
	}
	return "s/u file · +/− hunk · x discard hunk · drag to copy · Ctrl+F find · ]/[ files · n/p hunks · z fold", ui.ColorMuted
}

func (screen *Screen) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	switch evt.Key.String() {
	case "ctrl+f":
		return openFind()
	case "esc":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionReturn, Payload: screen}}
	case "ctrl+r":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionRefresh, Payload: screen}}
	case "v":
		return screen.HandleAction(ui.EventContext{}, ui.Action{ID: actionPresentation})
	case "tab", "shift+tab":
		screen.cycleFocus(evt.Key.String() == "shift+tab")
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

func (screen *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	switch action.ID {
	case actionPresentation:
		if screen.document.Presentation() == gitdiff.Split {
			screen.SetPresentation(gitdiff.Unified)
		} else {
			screen.SetPresentation(gitdiff.Split)
		}
	case actionCollapseAll, actionExpandAll:
		screen.document.SetAllCollapsed(action.ID == actionCollapseAll)
	case actionNavigate:
		key, _ := action.Payload.(string)
		screen.document.RevealFile(key)
		screen.focusID(screen.DocumentID())
		result.Invalidate |= ui.InvalidateFocus
	case ui.ActionSplitResize:
		if resize, ok := action.Payload.(ui.SplitResize); ok && resize.ID == screen.divider.ID() {
			return result
		}
		return ui.EventResult{Action: &action}
	case ActionRefresh, ActionReturn, ActionOpenAll:
		result.Action = &ui.Action{ID: action.ID, Payload: screen}
	case gitdiff.ActionFile, gitdiff.ActionMore:
		result.Action = &action
	default:
		return ui.EventResult{Action: &action}
	}
	return result
}

func (screen *Screen) cycleFocus(backward bool) {
	if screen.focused == nil {
		return
	}
	var controls [3]ui.ComponentID
	order := controls[:0]
	if !screen.navigator.Bounds().Empty() {
		order = append(order, screen.NavigatorID())
	}
	if id := screen.document.FoldBarID(); id != "" {
		order = append(order, id)
	}
	order = append(order, screen.DocumentID())
	current := screen.focused()
	for i, id := range order {
		if id == current {
			step := 1
			if backward {
				step = -1
			}
			screen.focusID(order[(i+step+len(order))%len(order)])
			return
		}
	}
	screen.focusID(screen.DocumentID())
}

func (screen *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Git review", Value: screen.Title()}
}

var _ ui.Component = (*Screen)(nil)
var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)
