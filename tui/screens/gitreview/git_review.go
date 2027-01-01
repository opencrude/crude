package gitreview

import (
	"fmt"
	"strings"
	"time"

	"crude/workspace/gitrepo"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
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

	// ActionPresented tells the owner that the person chose one column or
	// two, for the reviews that open later.
	ActionPresented = "gitreview.presented"

	actionPresentation = "gitreview.presentation"
	actionWhole        = "gitreview.whole"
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
	bar       *toolbar
	message   *commitMessage // of the commit on show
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
	statusY   int          // the summary row of a phone
	touch     bool         // laid out for a finger (Layout)
	phone     bool         // laid out for a phone (layoutPhone)
	titleX    int          // the columns that the hash of a commit takes from the title
	titleEnd  int          // the column where the commands of the first row start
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
	screen.document.SetPresentation(gitdiff.Split)
	screen.document.SetWhole(true)
	screen.navigator = newFileNavigator(screen)
	screen.bar = newToolbar(id, tokens)
	screen.message = newCommitMessage(id, tokens)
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
	screen.bar.setTokens(tokens)
	screen.message.setTokens(tokens)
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

// Title names the main tab. Its icon says that it shows changes.
func (screen *Screen) Title() string {
	if screen.source == SourceRevisions && screen.titled() {
		file := screen.document.Files()[0]
		return ScopeTitle(file.Path())
	}
	if screen.source == SourceRevisions {
		return "Revision comparison"
	}
	if screen.source == SourceCommit {
		return screen.commit.ShortHash
	}
	return ScopeTitle(screen.scope)
}

// ScopeTitle names the review of a file or folder, or of every change.
func ScopeTitle(scope string) string {
	if scope == "" {
		return "Changes"
	}
	name, _ := gitdiff.SplitPath(scope)
	return name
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
	screen.message.show(evidence, screen.source == SourceCommit && screen.commit.Hash == evidence.Commit.Hash)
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
	screen.document.SetTitleNote("")
	screen.all = files
	screen.loading, screen.errText = false, ""
	screen.document.SetReadOnly(true)
	screen.document.SetFiles(nil)
	screen.apply()
}

// ShowCommitFile installs one file of a commit, read-only. The first row has
// the name of the file, as for one of the changes.
func (screen *Screen) ShowCommitFile(commit gitrepo.CommitSummary, files []gitdiff.File) {
	screen.ShowRevisionFile("", files)
	screen.commit = commit
	screen.document.SetTitleNote(commit.ShortHash)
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
}

// titled reports a review of one changed file: the first row is its title.
func (screen *Screen) titled() bool {
	lone := screen.source == SourceChanges || screen.source == SourceRevisions && screen.commit.Hash != ""
	return lone && len(screen.document.Files()) == 1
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
}

// SetWhole shows a lone file with every line, or only its changes.
func (screen *Screen) SetWhole(whole bool) { screen.document.SetWhole(whole) }

// Whole reports the choice of SetWhole.
func (screen *Screen) Whole() bool { return screen.document.Whole() }

func (screen *Screen) Presentation() gitdiff.Presentation { return screen.document.Presentation() }

func (screen *Screen) Document() *gitdiff.Document { return screen.document }

func (screen *Screen) InvalidateWidthProfile() { screen.document.InvalidateWidthProfile() }

func (screen *Screen) Children() []ui.Component {
	children := []ui.Component{}
	for _, button := range screen.bar.buttons() {
		if !button.Bounds().Empty() {
			children = append(children, button)
		}
	}
	for _, child := range []ui.Component{screen.message.toggle, screen.message.note.Reader(), screen.navigator, screen.divider, screen.document} {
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
	screen.document.SetOwnerChrome(screen.titled() && !screen.phone, !screen.phone)
	screen.message.hide(ctx)
	screen.titleX = 0
	if screen.phone {
		screen.layoutPhone(ctx, bounds)
		return
	}
	pad := screen.pad(bounds.W)
	// The commands end where the actions of the hunks below them end.
	screen.titleEnd = screen.layoutToolbar(ctx, pad, bounds.W-max(pad, ui.ScrollbarWidth+1))
	screen.statusY = bounds.H
	top := min(1, bounds.H)
	// On a tall comparison give the toolbar and the first line of source
	// separate baselines. Short docked reviews keep every code row.
	if screen.titled() && bounds.H >= 24 {
		top++
	}
	if screen.source == SourceCommit {
		if text, _ := screen.status(); text == "" {
			screen.titleX = screen.message.layoutToggle(ctx, screen.tokens, pad, 0, screen.titleEnd-pad)
			screen.message.note.SetSubject(rendering.VisibleWidth(screen.commit.Subject) > screen.titleEnd-pad-screen.titleX-1)
		}
		top += screen.message.layout(ctx, ui.Rect{X: pad, Y: top, W: bounds.W - pad - max(pad, ui.ScrollbarWidth+1), H: bounds.H - top})
	}
	screen.bodyTop = top
	body := ui.Rect{Y: top, W: bounds.W, H: max(0, bounds.H-top)}
	// While every file is closed, the document is the list of the files.
	if bounds.W >= navigatorMinWidth && len(screen.navigator.files) > 1 && !screen.document.AllCollapsed() {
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
	screen.paintTitle(buf, x+screen.pad(bounds.W)+screen.titleX, y, x+screen.titleEnd)
	screen.message.note.Paint(buf, x, y)
}

// paintTitle says what the review shows, or why it cannot show it.
func (screen *Screen) paintTitle(buf *surface.CellBuffer, col, y, end int) {
	tokens := screen.tokens
	bg := tokens.Color(ui.ColorBg)
	write := func(text string, role ui.SemanticColor, attr cell.Attrs) {
		if col >= end || text == "" {
			return
		}
		text = rendering.TruncateVisual(text, end-col, "…")
		buf.WriteString(col, y, text, tokens.Color(role), bg, attr)
		col += rendering.VisibleWidth(text)
	}
	// optional leaves out a detail that does not fit as a whole.
	optional := func(text string, role ui.SemanticColor) {
		if rendering.VisibleWidth(text) <= end-col {
			write(text, role, 0)
		}
	}
	if text, role := screen.status(); text != "" {
		if screen.scope != "" && role != ui.ColorError {
			write(ScopeTitle(screen.scope)+"  ", ui.ColorFg, cell.AttrBold)
		}
		write(text, role, 0)
		return
	}
	if screen.titled() {
		screen.document.PaintTitle(buf, col, y, end-col, bg)
		return
	}
	files, added, removed := screen.document.Stats()
	count := fileCount(files)
	switch screen.source {
	case SourceRevisions:
		write(screen.branch, ui.ColorFg, cell.AttrBold)
	case SourceCommit:
		if screen.titleX == 0 {
			write(screen.commit.ShortHash+"  ", ui.ColorMuted, 0)
		} else {
			col++
		}
		write(screen.commit.Subject, ui.ColorFg, cell.AttrBold)
		optional("  "+screen.commit.Author+"  "+ui.RelativeAge(screen.commit.When, time.Now()), ui.ColorMuted)
	case SourceChanges:
		if screen.scope != "" {
			write(screen.scope, ui.ColorFg, cell.AttrBold)
			break
		}
		if files > 0 {
			write(count, ui.ColorFg, cell.AttrBold)
			count = ""
		}
	}
	if files == 0 {
		return
	}
	if count != "" {
		optional("  "+count, ui.ColorMuted)
	}
	if plus, minus := gitdiff.ChangedLines(added, removed); rendering.VisibleWidth(plus+minus)+3 <= end-col {
		gap := "  "
		if added > 0 {
			write(gap+plus, ui.ColorDiffAddition, 0)
			gap = " "
		}
		if removed > 0 {
			write(gap+minus, ui.ColorDiffDeletion, 0)
		}
	}
	if screen.source == SourceChanges && screen.branch != "" {
		optional("  "+ui.IconText(gitdiff.BranchIcon(tokens.NerdFont()), screen.branch), ui.ColorMuted)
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

// status is an error or the progress, which take the place of the title.
func (screen *Screen) status() (string, ui.SemanticColor) {
	switch {
	case screen.errText != "":
		return ui.IconText(ui.ErrorIcon.ForFont(screen.tokens.NerdFont()), screen.errText), ui.ColorError
	case screen.loading:
		return "Reading changes…", ui.ColorMuted
	}
	return "", ui.ColorMuted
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
	case "w":
		if screen.document.HasUnchanged() {
			return screen.HandleAction(ui.EventContext{}, ui.Action{ID: actionWhole})
		}
	case "m":
		if !screen.message.toggle.Bounds().Empty() {
			return screen.HandleAction(ui.EventContext{}, ui.Action{ID: actionMessage})
		}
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
		result.Action = &ui.Action{ID: ActionPresented, Payload: screen}
	case actionWhole:
		screen.document.SetWhole(!screen.document.Whole())
		result.Action = &ui.Action{ID: ActionPresented, Payload: screen}
	case actionMessage:
		screen.toggleMessage()
	case actionCollapseAll, actionExpandAll:
		screen.document.SetAllCollapsed(action.ID == actionCollapseAll)
	case actionNavigate:
		key, _ := action.Payload.(string)
		screen.document.OpenFile(key)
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
		run, own := screen.runToolbar(action.ID)
		if !own {
			return ui.EventResult{Action: &action}
		}
		result.Action = run
	}
	return result
}

func (screen *Screen) cycleFocus(backward bool) {
	if screen.focused == nil {
		return
	}
	var order []ui.ComponentID
	if !screen.navigator.Bounds().Empty() {
		order = append(order, screen.NavigatorID())
	}
	order = append(order, screen.DocumentID())
	if more := screen.message.toggle; !more.Bounds().Empty() {
		order = append(order, more.ID())
	}
	for _, button := range screen.bar.buttons() {
		if !button.Bounds().Empty() {
			order = append(order, button.ID())
		}
	}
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
