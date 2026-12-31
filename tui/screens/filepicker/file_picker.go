package filepicker

import (
	"context"
	"crude/text/textencoding"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/projectpath"
	"crude/tui/cell"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/pathbrowse"
)

// ErrFolderCreationUnknown prevents replay of a possibly committed mutation.
var ErrFolderCreationUnknown = errors.New("creation outcome unknown")

const (
	ScreenID     ui.ComponentID = "filepicker"
	NewFolderID  ui.ComponentID = "filepicker/new-folder"
	DrivesID     ui.ComponentID = "filepicker/drives"
	FilterID     ui.ComponentID = "filepicker/filter"
	BreadcrumbID ui.ComponentID = "filepicker/breadcrumb"
	// ListID is retained as the public focus target name for callers and tests;
	// its implementation is now the native file tree.
	ListID       ui.ComponentID = "filepicker/list"
	ScrollbarID  ui.ComponentID = "filepicker/scrollbar"
	ActionsID    ui.ComponentID = "filepicker/actions"
	FolderNameID ui.ComponentID = "filepicker/folder-name"
	SaveFormID   ui.ComponentID = "filepicker/save-form"
)

type Mode uint8

const (
	ModeFile Mode = iota
	ModeFolder
	// ModeOpenFile opens the selected document or all explicitly marked files.
	ModeOpenFile
	// ModeSaveFile chooses a destination folder and a new file name.
	ModeSaveFile
)

// Entry is the small neutral adapter accepted by the existing workspace
// browser lifecycle. The picker immediately projects it into filetree nodes.
type Entry struct {
	Name      string
	Path      string
	IsDir     bool
	IsSymlink bool
	// ModTime and Size order the listing when the user sorts by date or
	// size. Zero means unknown; folders have no size.
	ModTime time.Time
	Size    int64
}

// IntentToken identifies one user intent within one open picker lifecycle.
// Epoch prevents close/reopen ABA; Sequence prevents older intents from
// overtaking newer intents from the same open picker.
type IntentToken struct {
	Epoch    uint64
	Sequence uint64
}

type NavigateMsg struct {
	Resolve  bool
	Target   *Screen
	Path     string
	Epoch    uint64
	Sequence uint64
}

// LoadMsg requests an asynchronous child directory listing without replacing
// the current browser root. NavigateMsg is reserved for breadcrumb/path-root
// navigation.
type LoadMsg struct {
	Target   *Screen
	Path     string
	Epoch    uint64
	Sequence uint64
}

// SearchMsg starts bounded recursive path discovery for the current picker
// root. It carries no file contents.
type SearchMsg struct {
	Target   *Screen
	Query    string
	Epoch    uint64
	Sequence uint64
}

// ToggleMsg is emitted when a file is activated in Attach Files mode. It does
// not close the picker; confirmation is a separate SelectMsg.
type ToggleMsg struct {
	Target   *Screen
	Path     string
	Epoch    uint64
	Sequence uint64
}

type SelectMsg struct {
	Target   *Screen
	Path     string
	Paths    []string
	Folder   bool
	Save     bool
	Name     string
	Encoding textencoding.Encoding
	Epoch    uint64
	Sequence uint64
}

type CancelMsg struct {
	Target   *Screen
	Epoch    uint64
	Sequence uint64
}

// CreateFolderMsg requests one explicitly named child of the chosen folder.
type CreateFolderMsg struct {
	Target   *Screen
	Parent   string
	Name     string
	Epoch    uint64
	Sequence uint64
}

func (m CreateFolderMsg) Intent() IntentToken {
	return IntentToken{Epoch: m.Epoch, Sequence: m.Sequence}
}

func (m CreateFolderMsg) ValidFor(target *Screen) bool {
	return m.Target == target && target != nil && target.creating && target.createPending && target.IsCurrentIntent(m.Epoch, m.Sequence)
}

func (m NavigateMsg) Intent() IntentToken {
	return IntentToken{Epoch: m.Epoch, Sequence: m.Sequence}
}

func (m NavigateMsg) ValidFor(target *Screen) bool {
	return m.Target == target && target != nil && target.IsCurrentIntent(m.Epoch, m.Sequence)
}

func (m LoadMsg) Intent() IntentToken {
	return IntentToken{Epoch: m.Epoch, Sequence: m.Sequence}
}

func (m LoadMsg) ValidFor(target *Screen) bool {
	return m.Target == target && target != nil && target.IsCurrentIntent(m.Epoch, m.Sequence)
}

func (m SearchMsg) Intent() IntentToken {
	return IntentToken{Epoch: m.Epoch, Sequence: m.Sequence}
}

func (m SearchMsg) ValidFor(target *Screen) bool {
	return m.Target == target && target != nil && (target.IsCurrentIntent(m.Epoch, m.Sequence) ||
		(m.Query == "" && target.active && m.Epoch == target.openEpoch && m.Sequence != 0 && m.Sequence == target.searchClearSeq))
}

func (m ToggleMsg) Intent() IntentToken {
	return IntentToken{Epoch: m.Epoch, Sequence: m.Sequence}
}

func (m ToggleMsg) ValidFor(target *Screen) bool {
	return m.Target == target && target != nil && target.IsCurrentIntent(m.Epoch, m.Sequence)
}

func (m SelectMsg) Intent() IntentToken {
	return IntentToken{Epoch: m.Epoch, Sequence: m.Sequence}
}

func (m SelectMsg) ValidFor(target *Screen) bool {
	return m.Target == target && target != nil && target.IsCurrentIntent(m.Epoch, m.Sequence)
}

func (m CancelMsg) Intent() IntentToken {
	return IntentToken{Epoch: m.Epoch, Sequence: m.Sequence}
}

func (m CancelMsg) ValidFor(target *Screen) bool {
	return m.Target == target && target != nil && target.IsCurrentIntent(m.Epoch, m.Sequence)
}

type Screen struct {
	note  string // the count of the items, beside the title
	rules []int  // the hairlines of the window
	ui.Base
	th         *theme.Theme
	tokens     *ui.TokenSet
	singleFile bool
	mode       Mode
	root       string
	current    string
	// entries is a compatibility snapshot for callers that seed a root listing;
	// rows are rendered exclusively from model and tree.
	entries   []Entry
	active    bool
	errText   string
	openEpoch uint64
	intentSeq uint64
	// A queued search clear may settle after Escape also clears the row. All
	// other newer intents invalidate it normally.
	searchClearSeq uint64
	asyncLoad      *asyncDirectoryLoad
	// A child load marks its node before its LoadMsg reaches the host. Retain
	// that ownership so superseding the queued request releases Loading too.
	pendingChildPath string
	creating         bool
	createPending    bool
	createUnknown    bool
	createParent     string
	savePending      bool
	saveUnknown      bool

	model           *filetree.Model
	browseModel     *filetree.Model
	searchActive    bool
	searchQuery     string
	rankedRows      []ui.TreeItem
	searchLimited   bool
	showHidden      bool
	filter          *pickerFilter
	folderName      *ui.TextField
	drives          *locations
	driveScroll     *ui.ScrollbarControl
	locationDivider *ui.SplitDivider
	newFolder       *ui.Button
	sort            *sortButton
	sortOrder       filetree.SortOrder
	createRow       int
	saveModel       *ui.FormModel
	saveForm        *ui.Form
	saveStatus      *ui.Label
	breadcrumb      *pickerBreadcrumb
	tree            *pickerTree
	scrollbar       *ui.ScrollbarControl
	actions         *ui.ActionBar
	actionConfig    string
	focus           func(ui.ComponentID)
	selected        map[string]bool
	// phone lays the picker out for a finger (layoutPhone): the search bar,
	// one touch target per folder and the decisions as touch buttons.
	phone bool
}

type pickerFilter struct {
	ui.Base
	field *ui.FilterField
	owner *Screen
}

type pickerTree struct {
	ui.Base
	owner         *Screen
	tree          *ui.Tree
	lastClickNode *filetree.TreeNode
	lastClickAt   time.Time
	wheel         ui.WheelRest
}

type breadcrumbPart struct {
	hidden []string
	path   string
	label  string
	x      int
	w      int
}

type pickerBreadcrumb struct {
	ui.Base
	tokens                 *ui.TokenSet
	path                   string
	status                 string
	parts                  []breadcrumbPart
	partsWidth             int
	partsPath, partsStatus string
	actions                ui.ActionSpans
}

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{
		Base:      ui.NewBase(ScreenID),
		th:        th,
		tokens:    tokens,
		selected:  make(map[string]bool),
		sortOrder: filetree.DefaultSortOrder(),
	}
	s.filter = &pickerFilter{
		Base:  ui.NewBase(FilterID),
		field: ui.NewFilterField(FilterID, tokens),
		owner: s,
	}
	s.filter.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.filter.field.SetPromptPlacement(ui.PromptEnd)
	s.filter.field.SetSubmitAction("")
	s.filter.field.SetFlat()
	s.filter.field.OnChanged(func(value string) {
		if s.model != nil && !s.searchActive {
			s.model.SetFilter(value)
		}
		s.sync()
	})
	s.drives = &locations{List: ui.NewList(DrivesID, tokens), owner: s}
	s.drives.SetActivateAction("filepicker.place")
	s.drives.SetActivateOnClick(true)
	s.drives.SetPointerTextSelectable(false)
	s.drives.SetFlushRows(true)
	s.drives.SetInset(ui.WindowInset)
	s.driveScroll = ui.NewScrollbarControl(ui.NewID(DrivesID, "scroll"), s.drives.Scroll(), tokens)
	s.driveScroll.SetSurfaceBackground(ui.ColorPopupBg)
	s.driveScroll.SetPointerTargetSize(ui.ScrollbarWidth)
	s.locationDivider = ui.NewSplitDivider(ui.NewID(DrivesID, "divider"), nil)
	s.locationDivider.SetResizable(false)
	s.locationDivider.SetColorRole(ui.ColorPopupDivider)
	s.locationDivider.SetSurfaceBackground(ui.ColorPopupBg)
	s.locationDivider.SetTokens(tokens)
	s.newFolder = ui.NewButton(NewFolderID, ui.NewFolderIcon.Prefix(tokens.NerdFont(), "New Folder"), "filepicker.new-folder")
	s.newFolder.SetTokens(tokens)
	s.newFolder.SetVariant(ui.VariantSecondary)
	s.sort = &sortButton{Button: ui.NewButton(SortID, "", actionSort), owner: s}
	s.sort.SetTokens(tokens)
	s.sort.SetVariant(ui.VariantSecondary)
	s.sort.SetSurfaceBackground(tokens.Color(ui.ColorPopupBg))
	s.syncSortEnabled()
	s.folderName = ui.NewTextField(FolderNameID, tokens)
	s.folderName.SetPlaceholder("Folder name")
	s.folderName.SetBackgroundColor(ui.FilterSurface(tokens))
	s.folderName.SetSubmitAction("filepicker.create.submit")
	s.initSaveForm()
	s.breadcrumb = &pickerBreadcrumb{
		Base:   ui.NewBase(BreadcrumbID),
		tokens: tokens,
	}
	s.actions = ui.NewActionBar(ActionsID, tokens)
	s.rebuildTree()
	s.rebuildActions()
	s.sync()
	return s
}

func (s *Screen) Open(root string, mode Mode, entries []Entry) {
	if s == nil {
		return
	}
	s.discardAsyncDirectoryLoad()
	s.openEpoch++
	s.mode = mode
	s.singleFile = false
	s.actions.SetWrap(true)
	s.actions.SetAlignEnd(true)
	s.root = cleanAbs(root)
	s.current = s.root
	s.SetDrives(nil)
	s.active = true
	s.errText = ""
	s.creating = false
	s.createPending = false
	s.createUnknown = false
	s.createParent = ""
	s.savePending = false
	s.saveUnknown = false
	s.SetSaveOptions("", textencoding.UTF8)
	s.lockSaveForm(false)
	s.folderName.SetValue("")
	s.folderName.SetReadOnly(false)
	s.selected = make(map[string]bool)
	s.searchActive = false
	s.searchQuery = ""
	s.showHidden = true
	s.entries = append(s.entries[:0], entries...)
	s.filter.field.SetValue("")
	s.installModel(filetree.NewPickerFileTreeModel(s.current, mode == ModeFolder))
	if entries != nil {
		s.model.SetDirectoryEntries(s.current, toTreeEntries(entries))
	}
	s.rebuildActions()
	s.sync()
}

// SetDirectory applies the successful result of a root navigation request.
func (s *Screen) SetDirectory(path string, entries []Entry) {
	if s == nil {
		return
	}
	s.discardAsyncDirectoryLoad()
	s.current = cleanAbs(path)
	s.entries = append(s.entries[:0], entries...)
	s.errText = ""
	s.filter.field.SetValue("")
	s.searchActive = false
	s.searchQuery = ""
	s.installModel(filetree.NewPickerFileTreeModel(s.current, s.mode == ModeFolder))
	s.model.SetDirectoryEntries(s.current, toTreeEntries(entries))
	s.rebuildActions()
	s.sync()
}

// SetDirectoryChildren applies an asynchronous expansion result while keeping
// the current root and all other loaded branches intact.
func (s *Screen) SetDirectoryChildren(path string, entries []Entry) bool {
	if s == nil || s.model == nil {
		return false
	}
	s.entries = append(s.entries[:0], entries...)
	ok := s.model.SetDirectoryEntries(cleanAbs(path), toTreeEntries(entries))
	if ok {
		s.errText = ""
		s.rebuildActions()
		s.sync()
	}
	return ok
}

func (s *Screen) SetError(err error) {
	if s == nil {
		return
	}
	if err == nil {
		s.errText = ""
	} else {
		s.errText = err.Error()
	}
	if s.model != nil && s.asyncLoad != nil && s.asyncLoad.expand {
		s.model.SetDirectoryLoadError(s.asyncLoad.path)
	}
	s.rebuildActions()
	s.sync()
}

func (s *Screen) Close() {
	if s == nil {
		return
	}
	s.discardAsyncDirectoryLoad()
	s.active = false
	s.errText = ""
	s.creating = false
	s.createPending = false
	s.createUnknown = false
	s.createParent = ""
	s.folderName.SetReadOnly(false)
	s.openEpoch++
	s.selected = make(map[string]bool)
	s.entries = nil
	s.searchActive = false
	s.searchQuery = ""
	s.rankedRows, s.searchLimited = nil, false
	s.model = nil
	s.browseModel = nil
	s.rebuildTree()
	s.rebuildActions()
	s.sync()
}

func (s *Screen) IsOpen() bool         { return s != nil && s.active }
func (s *Screen) CreatingFolder() bool { return s != nil && s.creating }
func (s *Screen) Mode() Mode {
	if s == nil {
		return ModeFile
	}
	return s.mode
}
func (s *Screen) Current() string {
	if s == nil {
		return ""
	}
	return s.current
}
func (s *Screen) VisibleCount() int {
	if s == nil || s.model == nil || !s.fileResultsCurrent() {
		return 0
	}
	return s.model.VisibleNodeCount()
}

// VisiblePaths returns the current tree projection in paint order. It is used
// by parent policies and regression tests; callers must not mutate the result.
func (s *Screen) VisiblePaths() []string {
	if s == nil || s.model == nil || !s.fileResultsCurrent() {
		return nil
	}
	return s.model.VisibleRows()
}
func (s *Screen) OpenEpoch() uint64 {
	if s == nil {
		return 0
	}
	return s.openEpoch
}
func (s *Screen) IntentSequence() uint64 {
	if s == nil {
		return 0
	}
	return s.intentSeq
}

func (s *Screen) Selected() (Entry, bool) {
	if s == nil || s.model == nil || !s.fileResultsCurrent() {
		return Entry{}, false
	}
	node := s.model.SelectedNode()
	if node == nil || node == s.model.Root || s.model.CursorIndex() < 0 {
		return Entry{}, false
	}
	return Entry{Name: node.Name, Path: node.Path, IsDir: node.IsDir, IsSymlink: node.IsSymlink}, true
}

// SelectedPaths returns marked paths in deterministic order.
func (s *Screen) SelectedPaths() []string {
	if s == nil || len(s.selected) == 0 {
		return nil
	}
	paths := make([]string, 0, len(s.selected))
	for path, selected := range s.selected {
		if selected {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

// TogglePath changes one attach selection. Folder-mode rows and unknown paths
// are intentionally ignored.
func (s *Screen) TogglePath(path string) bool {
	if s == nil || s.mode != ModeFile {
		return false
	}
	return s.toggleMark(path)
}

func (s *Screen) toggleMark(path string) bool {
	if s.singleFile {
		return false
	}
	if s.model == nil || s.AsyncDirectoryLoading() || !s.fileResultsCurrent() {
		return false
	}
	node := s.model.NodeByPath(cleanAbs(path))
	if node == nil || node.IsDir {
		return false
	}
	path = cleanAbs(path)
	s.selected[path] = !s.selected[path]
	if !s.selected[path] {
		delete(s.selected, path)
	}
	s.rebuildActions()
	s.sync()
	return true
}

func (s *Screen) ShowHidden() bool {
	return s != nil && s.showHidden
}

// ToggleHidden changes the in-memory picker projection. A caller with an
// active recursive search should issue a new SearchMsg using the new policy.
func (s *Screen) ToggleHidden() bool {
	if s == nil {
		return false
	}
	s.showHidden = !s.showHidden
	query := ""
	if s.filter != nil && s.filter.field != nil {
		query = s.filter.field.Value()
	}
	if s.searchActive {
		s.ClearPathSearch()
		if query != "" {
			s.filter.field.SetValue(query)
		}
	}
	if s.model != nil {
		s.model.SetShowHidden(s.showHidden)
	}
	s.sync()
	return s.showHidden
}

func (s *Screen) toggleHiddenAndSearch() ui.EventResult {
	query := s.filter.field.Value()
	s.ToggleHidden()
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if query != "" {
		result.Cmd = s.requestSearch(query)
	}
	return result
}

// BeginPathSearch marks the picker as showing a recursive path result stream.
// The current browse model remains retained so clearing the query restores its
// expansion and cursor state.
func (s *Screen) BeginPathSearch(query string) bool {
	if s == nil || !s.active {
		return false
	}
	s.tree.CancelPointerCapture()
	s.searchQuery = ""
	s.searchActive = strings.TrimSpace(query) != ""
	if !s.searchActive {
		return s.ClearPathSearch()
	}
	s.errText = "Searching…"
	s.sync()
	return true
}

// ApplyPathSearch takes the result model and rows prepared by the worker.
func (s *Screen) ApplyPathSearch(query string, model *filetree.Model, items []ui.TreeItem, limited bool) bool {
	if s == nil || !s.active || model == nil ||
		model.RootPath() != s.current || strings.TrimSpace(query) == "" {
		return false
	}
	s.searchActive, s.searchQuery, s.errText = true, query, ""
	s.tree.CancelPointerCapture()
	s.model = model
	model.Update(filetree.TreeHeightMsg{Height: s.tree.Bounds().H / s.tree.tree.Pitch()})
	model.SelectFirstMatch()
	s.rankedRows, s.searchLimited = items, limited
	s.configureModel()
	s.rebuildTree()
	s.sync()
	return true
}

// ClearPathSearch restores the retained browse model and its local expansion
// state without touching the filesystem.
func (s *Screen) ClearPathSearch() bool {
	if s == nil {
		return false
	}
	s.searchActive = false
	s.searchQuery = ""
	s.tree.CancelPointerCapture()
	s.rankedRows, s.searchLimited = nil, false
	s.errText = ""
	if s.browseModel != nil {
		s.browseModel.ClearFilter()
		s.model = s.browseModel
		s.configureModel()
	}
	if s.filter != nil && s.filter.field != nil && s.filter.field.Value() != "" {
		s.filter.field.SetValue("")
	}
	s.rebuildTree()
	s.rebuildActions()
	s.sync()
	return true
}

func (s *Screen) SetFocusHandler(fn func(ui.ComponentID)) { s.focus = fn }
func (s *Screen) FocusFilter()                            { s.focusID(FilterID) }
func (s *Screen) FocusTree()                              { s.focusID(ListID) }

// SearchTab keeps the same search round trip in the startup and window hosts.
// The remaining stops still lead to New Folder, the footer and other controls.
func (s *Screen) SearchTab(from ui.ComponentID, back bool) bool {
	if s.creating || s.savePending || s.filter.field.Edit().Len() == 0 || s.literalPath() != "" {
		return false
	}
	switch {
	case from == FilterID && !back:
		if !s.fileResultsCurrent() || s.VisibleCount() > 0 {
			s.focusFirstResult()
		} else if s.mode == ModeFolder {
			s.focusID(NewFolderID)
		} else {
			return false
		}
	case from == ListID && back:
		s.FocusFilter()
	case s.mode == ModeFolder && from == ListID:
		s.focusID(NewFolderID)
	case s.mode == ModeFolder && from == NewFolderID:
		if !back {
			s.actions.FocusFirst()
			s.focusID(ActionsID)
		} else if s.VisibleCount() > 0 {
			s.FocusTree()
		} else {
			s.FocusFilter()
		}
	case s.mode == ModeFolder && from == ActionsID && back:
		s.focusID(NewFolderID)
	default:
		return false
	}
	return true
}

func (s *Screen) focusFirstResult() {
	if s.model != nil && s.fileResultsCurrent() {
		s.model.SelectFirstMatch()
		s.sync()
	}
	s.FocusTree()
}

func (s *Screen) FocusSaveName() {
	s.saveForm.FocusFirst()
	s.focusID(SaveFormID)
}

// SetSavePending keeps the exact destination mounted while its save settles.
func (s *Screen) SetSavePending(pending bool, message string) {
	if s == nil || !s.active || s.mode != ModeSaveFile {
		return
	}
	s.savePending, s.errText = pending, message
	s.lockSaveForm(pending)
	s.rebuildActions()
	s.sync()
}

// SetSaveUncertain keeps Cancel available but prevents a new save request.
func (s *Screen) SetSaveUncertain(message string) {
	if s == nil || !s.active || s.mode != ModeSaveFile {
		return
	}
	s.savePending, s.saveUnknown, s.errText = false, true, message
	s.lockSaveForm(true)
	s.sync()
}

func (s *Screen) focusID(id ui.ComponentID) {
	if s != nil && s.focus != nil {
		s.focus(id)
	}
}

func (s *Screen) IsCurrentIntent(epoch, sequence uint64) bool {
	return s != nil && s.active && sequence != 0 && epoch == s.openEpoch && sequence == s.intentSeq
}

func (s *Screen) Children() []ui.Component {
	// The save form paints after the tree: its open encoding dropdown covers
	// the rows above it.
	return []ui.Component{s.drives, s.driveScroll, s.locationDivider, s.filter, s.sort, s.newFolder, s.breadcrumb, s.tree, s.scrollbar, s.folderName, s.saveStatus, s.actions, s.saveForm}
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if s == nil || tokens == nil {
		return
	}
	s.tokens = tokens
	if th := tokens.Theme(); th != nil {
		s.th = th
	}
	s.drives.SetTokens(tokens)
	s.driveScroll.SetTokens(tokens)
	s.locationDivider.SetTokens(tokens)
	s.drives.refreshIcons()
	s.newFolder.SetLabel(ui.NewFolderIcon.Prefix(tokens.NerdFont(), "New Folder"))
	s.newFolder.SetTokens(tokens)
	s.sort.SetTokens(tokens)
	s.sort.SetSurfaceBackground(tokens.Color(ui.ColorPopupBg))
	s.syncSortEnabled()
	s.filter.SetTokens(tokens)
	s.folderName.SetTokens(tokens)
	s.folderName.SetBackgroundColor(ui.FilterSurface(tokens))
	s.saveForm.SetTokens(tokens)
	s.saveStatus.SetTokens(tokens)
	s.breadcrumb.SetTokens(tokens)
	s.rebuildTree()
	s.scrollbar.SetTokens(tokens)
	s.actions.SetTokens(tokens)
	s.filter.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.filter.field.SetPromptPlacement(ui.PromptEnd)
	s.rebuildActions()
	s.sync()
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	// Saving keeps its form layout; browsing gets the phone layout.
	if phone := ctx.Phone() && s.mode != ModeSaveFile; phone != s.phone {
		s.phone = phone
		s.rebuildTree()
	}
	if s.tree != nil {
		s.tree.tree.SetPitch(s.pitch())
	}
	s.saveStatus.Layout(ctx, ui.Rect{})
	if s.phone {
		s.layoutPhone(ctx, r)
		return
	}
	const inset = ui.WindowInset
	s.actions.SetShowRule(!s.creating && r.H >= 7)
	actionW := max(0, r.W-2*inset)
	s.actions.SetRuleFullBleed(true)
	s.actions.SetRuleBleed(inset, r.W)
	actionH := min(r.H, s.actions.PreferredHeightAtWidth(actionW))
	s.rules = s.rules[:0]
	if !s.creating && r.H >= 7 {
		s.rules = append(s.rules, r.H-actionH)
	}
	content := ui.Rect{W: r.W, H: max(0, r.H-actionH)}
	s.folderName.Layout(ctx, ui.Rect{})
	s.saveForm.Layout(ctx, ui.Rect{})
	treeY := s.layoutNavigation(ctx, content)
	reserved := 0
	if s.creating && (s.createPending || s.errText != "") {
		reserved = 1
		s.saveStatus.Layout(ctx, pickerRect(content, inset, content.H-1, r.W-2*inset, 1))
	}
	if s.mode == ModeSaveFile {
		// Bottom up: rule and decisions, a status row, then the form, with
		// one breathing row between the tree and the form.
		statusY := content.H - 1
		formY := statusY - saveFormRows
		reserved = saveFormRows + 2
		form := pickerRect(content, inset, formY, r.W-2*inset, saveFormRows)
		// The encoding dropdown may open over the browser above the form;
		// while open, any click in the window closes it first.
		s.saveForm.SetOverlayRoom(form.Y, maxInt(0, r.H-form.Y-form.H))
		s.saveForm.Layout(ctx, form)
		s.saveStatus.Layout(ctx, pickerRect(content, inset, statusY, r.W-2*inset, 1))
	}
	treeH := max(0, content.H-treeY-reserved)
	if s.model != nil {
		s.model.Update(filetree.TreeHeightMsg{Height: treeH})
	}
	if s.tree != nil {
		s.tree.sync()
	}
	barW := 0
	if !s.creating && s.scrollbar.NeededForViewport(treeH) {
		barW = minInt(ui.ScrollbarWidth, maxInt(0, r.W-1))
	}
	treeX := s.layoutLocations(ctx, content, treeY-1, treeH+1)
	s.breadcrumb.Layout(ctx, pickerRect(content, treeX, treeY-1, r.W-treeX-inset, 1))
	s.tree.Layout(ctx, pickerRect(content, treeX-1, treeY, r.W-treeX+1-max(barW, 1), treeH))
	s.scrollbar.Layout(ctx, pickerRect(content, r.W-barW, treeY, barW, treeH))
	s.actions.Layout(ctx, pickerRect(r, inset, r.H-actionH, actionW, actionH))
	if s.creating && treeH > 0 {
		s.layoutFolderDraft(ctx, content)
	}
}

// pitch is the rows one folder or file takes: a touch target on a phone.
func (s *Screen) pitch() int {
	if s.phone {
		return ui.PhoneTargetRows
	}
	return 1
}

// layoutPhone places the picker for a finger, top down: the path, the
// search bar, the folders as touch rows, then the decisions as touch
// buttons on the bottom margin. Places, Sort and New folder are in the
// list's menu (a long press), as every phone list keeps them. The sheet
// that shows the picker gives it the phone margins.
func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	m := 0
	w := r.W
	s.actions.SetShowRule(false)
	actionH := 0
	if !s.creating {
		actionH = min(r.H, s.actions.HeightAt(ctx, w, r.H))
	}
	bottom := max(0, r.H-actionH-1) // a blank row below the buttons
	content := ui.Rect{W: r.W, H: bottom}
	s.folderName.Layout(ctx, ui.Rect{})
	s.saveForm.Layout(ctx, ui.Rect{})
	for _, c := range []ui.Component{s.newFolder, s.sort, s.drives, s.driveScroll, s.locationDivider} {
		c.Layout(ctx, ui.Rect{})
	}
	s.breadcrumb.Layout(ctx, pickerRect(content, m, 1, w, 1))
	s.filter.Layout(ctx, pickerRect(content, m, 3, w, ui.PhoneTargetRows))
	treeY := 3 + ui.PhoneTargetRows + 1
	reserved := 0
	if s.creating && (s.createPending || s.errText != "") {
		reserved = 1
		s.saveStatus.Layout(ctx, pickerRect(content, m, content.H-1, w, 1))
	}
	treeH := max(0, content.H-treeY-reserved)
	if s.model != nil {
		s.model.Update(filetree.TreeHeightMsg{Height: max(1, treeH/ui.PhoneTargetRows)})
	}
	if s.tree != nil {
		s.tree.sync()
	}
	barW := 0
	if !s.creating && s.scrollbar.NeededForViewport(treeH/ui.PhoneTargetRows) {
		barW = ui.ScrollbarWidth
	}
	// The row painter keeps a margin at the end of each row for the
	// scrollbar.
	s.tree.Layout(ctx, pickerRect(content, m, treeY, r.W-m, treeH))
	s.scrollbar.Layout(ctx, pickerRect(content, r.W-barW, treeY, barW, treeH))
	if s.creating {
		s.actions.Layout(ctx, ui.Rect{})
		if treeH > 0 {
			s.layoutFolderDraft(ctx, content)
		}
		return
	}
	s.actions.Layout(ctx, pickerRect(r, m, bottom, w, actionH))
}

// pickerRect clamps child geometry to the picker's actual parent-local bounds.
func pickerRect(parent ui.Rect, x, y, w, h int) ui.Rect {
	x = minInt(maxInt(0, x), maxInt(0, parent.W))
	y = minInt(maxInt(0, y), maxInt(0, parent.H))
	return ui.Rect{X: x, Y: y, W: minInt(maxInt(0, w), maxInt(0, parent.W-x)), H: minInt(maxInt(0, h), maxInt(0, parent.H-y))}
}

// WindowNote puts the count of the items beside the title (ui.WindowNoter).
func (s *Screen) WindowNote() (string, ui.SemanticColor) {
	if s.errText != "" {
		return s.note, ui.ColorError
	}
	return s.note, ui.ColorMuted
}

// WindowRules joins the lines of the picker to the border (ui.WindowRuler).
func (s *Screen) WindowRules() []int {
	if s.phone {
		return nil
	}
	return s.rules
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	if s == nil || buf == nil || s.tokens == nil {
		return
	}
	r := s.Bounds()
	bg := s.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	s.paintNavigation(buf, ox+r.X, oy+r.Y)
	if s.mode == ModeFolder && !s.creating && !s.AsyncDirectoryLoading() && s.errText == "" && s.VisibleCount() == 0 && s.tree.Bounds().H > 0 {
		label := "Empty folder"
		if s.filter.field.Value() != "" {
			label = "No matching folders"
		}
		tree := s.tree.Bounds()
		buf.WriteString(ox+r.X+tree.X, oy+r.Y+tree.Y, rendering.TruncateLine(label, max(0, tree.W-1)), s.tokens.Color(ui.ColorMuted), bg, 0)
	}

}

func (s *Screen) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		if s.savePending {
			return ui.EventResult{Handled: true}
		}
		if s.creating {
			switch {
			case evt.Key.Code == tea.KeyEsc:
				return s.cancelCreateFolder()
			case evt.Key.Code == tea.KeyTab:
				if evt.Key.Mod.Contains(tea.ModShift) {
					s.actions.FocusLast()
				} else {
					s.actions.FocusFirst()
				}
				s.focusID(ActionsID)
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
			case evt.Key.String() == "ctrl+o":
				return ui.EventResult{Handled: true}
			}
			return ui.EventResult{}
		}
		switch {
		case evt.Key.Code == tea.KeyTab && s.mode == ModeFolder:
			if s.SearchTab(NewFolderID, evt.Key.Mod.Contains(tea.ModShift)) {
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
			}
			// New Folder follows Sort; lists and fields own their Tab.
			if evt.Key.Mod.Contains(tea.ModShift) {
				s.focusID(SortID)
			} else {
				s.FocusTree()
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case evt.Key.Code == tea.KeyBackspace:
			return s.navigateParent()
		case evt.Key.Code == tea.KeyEsc:
			return s.cancel()
		case evt.Key.String() == "ctrl+o" && s.mode == ModeFolder, ui.IsCommitChord(evt.Key):
			return s.ConfirmSelection()
		}
	}
	return ui.EventResult{}
}

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "filepicker.mark":
		if entry, ok := s.Selected(); ok && s.mode == ModeOpenFile && s.toggleMark(entry.Path) {
			s.FocusTree()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case "filepicker.place":
		item, ok := action.Payload.(ui.ListItem)
		if ok && !s.creating && !s.savePending && slices.ContainsFunc(s.drives.Items(), func(it ui.ListItem) bool { return it.ID == item.ID }) {
			s.FocusFilter()
			return s.navigate(item.ID)
		}
		return ui.EventResult{Handled: true}
	case "form.cancel":
		return s.cancel()
	case "form.exit.backward":
		s.FocusTree()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "form.exit.forward":
		s.actions.FocusFirst()
		s.focusID(ActionsID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "filepicker.new-folder":
		return s.beginCreateFolder()
	case actionSort:
		if !s.active || s.creating || s.savePending {
			return ui.EventResult{Handled: true}
		}
		return s.menuRequest(SortID, nil, 0)
	case "filepicker.create.submit":
		return s.submitCreateFolder()
	case "filepicker.create.cancel":
		return s.cancelCreateFolder()
	case "filepicker.save.submit":
		return s.confirm()
	case "filepicker.entry.activate":
		if s.AsyncDirectoryLoading() {
			return ui.EventResult{Handled: true}
		}
		item, ok := action.Payload.(ui.ListItem)
		if !ok {
			return ui.EventResult{Handled: true}
		}
		entry, ok := item.Payload.(Entry)
		if !ok {
			return ui.EventResult{Handled: true}
		}
		if entry.IsDir {
			return s.navigate(entry.Path)
		}
		return ui.EventResult{Handled: true, Cmd: s.requestFileActivation(entry.Path), Invalidate: ui.InvalidatePaint}
	case "filepicker.breadcrumb.navigate":
		if s.creating {
			return ui.EventResult{Handled: true}
		}
		path, ok := action.Payload.(string)
		if !ok || path == "" {
			return ui.EventResult{Handled: true}
		}
		for _, part := range s.breadcrumb.parts {
			if part.path == path && len(part.hidden) > 0 {
				return s.menuRequest(BreadcrumbID, part.hidden, part.x)
			}
		}
		return s.navigate(path)
	case "filepicker.select":
		return s.confirm()
	case "filepicker.cancel":
		return s.cancel()
	case "actionbar.exit.backward":
		if s.SearchTab(ActionsID, true) {
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if s.mode == ModeSaveFile {
			s.saveForm.FocusLast()
			s.focusID(SaveFormID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if s.creating {
			s.focusID(FolderNameID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if s.VisibleCount() > 0 {
			s.FocusTree()
		} else {
			s.FocusFilter()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "actionbar.exit.forward":
		if s.creating {
			s.focusID(FolderNameID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if !s.drives.Bounds().Empty() {
			s.focusID(DrivesID)
		} else {
			s.FocusFilter()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{Action: &action}
}

func (s *Screen) Semantics() ui.Semantics {
	if s.mode == ModeOpenFile {
		return ui.Semantics{Role: ui.RoleDialog, Label: "Open File", Value: s.current}
	}
	if s.mode == ModeSaveFile {
		return ui.Semantics{Role: ui.RoleDialog, Label: "Save File", Value: s.current}
	}
	return ui.Semantics{Role: ui.RoleDialog, Label: "File picker", Value: s.current}
}

// ChooseSingleFile uses Open File navigation but returns just one path, without marks.
func (s *Screen) ChooseSingleFile() {
	if s.mode != ModeOpenFile {
		return
	}
	s.singleFile = true
	s.ClearSelection()
	s.sync()
}

func (s *Screen) rebuildActions() {
	if s.actions == nil {
		return
	}
	primary := "Attach Files"
	switch s.mode {
	case ModeFolder:
		primary = "Open Workspace"
	case ModeOpenFile:
		primary = "Open File"
		if s.singleFile {
			primary = "Choose file"
		}
		if len(s.selected) > 0 {
			primary = "Open Files (" + strconv.Itoa(len(s.selected)) + ")"
		}
	case ModeSaveFile:
		primary = "Save"
	}
	s.newFolder.SetDisabled(s.creating || !s.active || s.AsyncDirectoryLoading() || !s.fileResultsCurrent())
	s.syncSortEnabled()
	if s.creating {
		if s.actionConfig != "create" {
			s.actions.SetButtons(
				ui.ActionBarButton{ID: ui.NewID(ActionsID, "create"), Label: "Create", Action: "filepicker.create.submit", Variant: ui.VariantPrimary, Enabled: true},
				ui.ActionBarButton{ID: ui.NewID(ActionsID, "create-cancel"), Label: "Cancel", Action: "filepicker.create.cancel", Variant: ui.VariantSecondary, Enabled: true},
			)
			s.actions.SetCancelAction("filepicker.create.cancel")
			s.actionConfig = "create"
		}
		s.actions.SetEnabled("filepicker.create.submit", !s.createPending && !s.createUnknown)
		s.actions.SetEnabled("filepicker.create.cancel", !s.createPending)
		return
	}
	enabled := len(s.selected) > 0
	if s.mode == ModeFolder {
		enabled = s.folderTargetReady()
	}
	if s.mode == ModeOpenFile {
		entry, ok := s.Selected()
		enabled = enabled || ok && !entry.IsDir || s.literalPath() != ""
	}
	if s.mode == ModeSaveFile {
		enabled = !s.savePending && !s.saveUnknown
	}
	config := primary
	if s.actionConfig != config {
		buttons := []ui.ActionBarButton{
			{ID: ui.NewID(ActionsID, "select"), Label: primary, Action: "filepicker.select", Variant: ui.VariantPrimary, Enabled: true},
		}
		if s.mode == ModeOpenFile && !s.singleFile {
			buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "mark"), Label: "Mark", Action: "filepicker.mark", Variant: ui.VariantSecondary, Enabled: true})
		}
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "cancel"), Label: "Cancel", Action: "filepicker.cancel", Variant: ui.VariantSecondary, Enabled: true})
		s.actions.SetButtons(buttons...)
		s.actions.SetCancelAction("filepicker.cancel")
		s.actionConfig = config
	}
	s.actions.SetEnabled("filepicker.select", s.active && !s.AsyncDirectoryLoading() && enabled)
	if s.mode == ModeOpenFile {
		entry, ok := s.Selected()
		s.actions.SetEnabled("filepicker.mark", ok && !entry.IsDir && s.fileResultsCurrent() && !s.AsyncDirectoryLoading())
	}
	s.actions.SetEnabled("filepicker.cancel", !s.savePending)
}

func (s *Screen) sync() {
	if s == nil {
		return
	}
	if s.tree != nil {
		s.tree.sync()
	}
	if s.breadcrumb != nil {
		path := s.current
		if s.creating {
			path = s.createParent
		}
		s.breadcrumb.SetPath(path)
		s.drives.syncCurrent(s.current)
		status := s.statusText()
		if s.creating || s.mode == ModeSaveFile && s.errText != "" {
			status = ""
		}
		s.note = status
		if !s.phone {
			status = "" // WindowNote
		}
		s.breadcrumb.SetStatus(status)
	}
	if s.actions != nil {
		s.rebuildActions()
	}
	if s.saveStatus != nil {
		s.saveStatus.SetText(s.errText)
		s.saveStatus.SetColorRole(ui.ColorError)
		if s.createPending {
			s.saveStatus.SetText("Creating folder…")
		}
		if s.savePending || s.createPending {
			s.saveStatus.SetColorRole(ui.ColorMuted)
		}
	}
}

func (s *Screen) statusText() string {
	if s.errText != "" {
		return s.errText
	}
	if s.AsyncDirectoryLoading() {
		if s.asyncLoad != nil && s.asyncLoad.expand {
			return "Loading folder…"
		}
		return "Loading…"
	}
	if s.searchLimited {
		return "Search limit reached. Open a closer folder."
	}
	if s.mode == ModeFolder {
		return ""
	}
	count := s.VisibleCount()
	if s.model != nil && (s.rankedResults() || s.model.Filter() != "") && s.fileResultsCurrent() {
		count = s.model.MatchCount()
		if count == 0 {
			return ""
		}
	}
	selected := len(s.selected)
	if selected > 0 {
		return plural(count, "item", "items") + " · " + plural(selected, "selected", "selected")
	}
	return plural(count, "item", "items")
}

func (s *Screen) installModel(model *filetree.Model) {
	s.releasePendingChildLoad()
	s.model = model
	s.browseModel = model
	s.rankedRows, s.searchLimited = nil, false
	if s.tree != nil {
		s.tree.CancelPointerCapture()
	}
	if model == nil {
		s.rebuildTree()
		return
	}
	s.configureModel()
	if s.mode == ModeFolder {
		model.ClearSelection()
	}
	s.rebuildTree()
}

func (s *Screen) configureModel() {
	if s == nil || s.model == nil {
		return
	}
	model := s.model
	model.SetShowHidden(s.showHidden)
	if model == s.browseModel {
		// Ranked search results keep shallow matches first; only browsing
		// follows the chosen order.
		model.SetSortOrder(s.SortOrder())
	}
	if !s.rankedResults() {
		model.SetDirectoryLoader(func(_ context.Context, path string) tea.Cmd { return s.requestChildLoad(path) })
	}
	model.SetFileSelectedHandler(func(path string) tea.Cmd { return s.requestFileActivation(path) })
}

func (s *Screen) rankedResults() bool {
	return s.model != s.browseModel && s.searchActive
}

func (s *Screen) folderTargetReady() bool {
	return s.fileResultsCurrent() && (!s.rankedResults() || s.VisibleCount() > 0)
}

func (s *Screen) fileResultsCurrent() bool {
	return (s.mode != ModeOpenFile && !s.searchActive) || s.filter == nil ||
		strings.TrimSpace(s.filter.field.Value()) == strings.TrimSpace(s.searchQuery)
}

func (s *Screen) rebuildTree() {
	if s.tree == nil {
		t := ui.NewTree(ListID, s.tokens)
		s.tree = &pickerTree{Base: ui.NewBase(ListID), owner: s, tree: t}
	} else {
		s.tree.owner = s
	}
	cfg := filetree.PaintConfigFromTheme(s.th)
	cfg.RegularWeight = true
	cfg.ShowGitStatus = false
	cfg.ShowDiagnostics = false
	cfg.Background = s.tokens.Color(ui.ColorPopupBg)
	cfg.BackgroundSet = true
	cfg.Phone = s.phone
	if !s.phone {
		cfg.Inset = 1 // for the round end of a filled row
	}
	var icons *filetree.IconResolver
	if s.model != nil {
		icons = s.model.IconResolver()
	}
	if icons == nil {
		icons = filetree.NewIconResolver()
	}
	if s.th != nil {
		icons.ApplyTheme(s.th)
	}
	icons.SpecialFolders = false // the same folder as in Files
	s.tree.tree.SetTokens(s.tokens)
	s.tree.tree.SetSurfaceBackground(ui.ColorPopupBg)
	painter := filetree.NewTreeRowPainter(s.model, icons, cfg)
	s.tree.tree.SetRowPainter(func(buf *surface.CellBuffer, ox, oy, rowY, width int, item ui.TreeItem, st ui.TreeRowState, tokens *ui.TokenSet) {
		if item.ID == string(FolderNameID) {
			s.paintFolderDraft(buf, ox, oy+rowY)
			return
		}
		// A picker selection remains the confirmation target even when actions
		// own keyboard focus. Reuse the existing row treatment, not new chrome.
		if item.Payload == s.model.SelectedNode() {
			st.Cursor = true
		}
		st.CheckIcon = len(s.selected) > 0 && !s.singleFile && !s.phone && tokens.NerdFont()
		painter(buf, ox, oy, rowY, width, item, st, tokens)
	})
	if s.scrollbar == nil {
		s.scrollbar = ui.NewScrollbarControl(ScrollbarID, s.tree.tree.Scroll(), s.tokens)
		s.scrollbar.SetSurfaceBackground(ui.ColorPopupBg)
		s.scrollbar.OnScroll(func(_, _ int) {
			if s.model != nil {
				filetree.ApplyScrollToModel(s.model, s.tree.tree.Scroll())
			}
		})
	} else {
		s.scrollbar.SetScroll(s.tree.tree.Scroll())
	}
}

func (s *Screen) requestChildLoad(path string) tea.Cmd {
	intent, ok := s.nextIntent()
	if !ok {
		return nil
	}
	s.pendingChildPath = cleanAbs(path)
	return func() tea.Msg {
		return LoadMsg{Target: s, Path: cleanAbs(path), Epoch: intent.Epoch, Sequence: intent.Sequence}
	}
}

func (s *Screen) requestFileActivation(path string) tea.Cmd {
	if s == nil || s.model == nil {
		return nil
	}
	if s.mode == ModeOpenFile {
		if s.AsyncDirectoryLoading() || !s.fileResultsCurrent() {
			return nil
		}
		node := s.model.NodeByPath(cleanAbs(path))
		if node == nil || node.IsDir {
			return nil
		}
		if len(s.selected) > 0 {
			return s.confirm().Cmd
		}
		return s.selectPath(cleanAbs(path), nil, false).Cmd
	}
	if s.mode == ModeSaveFile {
		parent, name := pathbrowse.SplitHostPath(path)
		s.SetSaveOptions(name, s.SaveEncoding())
		s.FocusSaveName()
		if parent != s.current {
			return s.navigate(parent).Cmd
		}
		return nil
	}
	if s.mode != ModeFile {
		return nil
	}
	intent, ok := s.nextIntent()
	if !ok {
		return nil
	}
	return func() tea.Msg {
		return ToggleMsg{Target: s, Path: cleanAbs(path), Epoch: intent.Epoch, Sequence: intent.Sequence}
	}
}

func (s *Screen) requestSearch(query string) tea.Cmd {
	s.tree.CancelPointerCapture()
	intent, ok := s.nextIntent()
	if !ok {
		return nil
	}
	if query == "" {
		s.searchClearSeq = intent.Sequence
		s.ClearPathSearch()
	} else if s.mode == ModeOpenFile {
		s.searchQuery = ""
		if s.literalPath() != "" {
			s.errText = "Enter to open the path"
			s.sync()
			return nil
		}
		if strings.TrimSpace(query) != "" {
			s.errText = "Searching…"
			s.sync()
		} else {
			s.ClearPathSearch()
		}
	}
	return func() tea.Msg {
		return SearchMsg{Target: s, Query: query, Epoch: intent.Epoch, Sequence: intent.Sequence}
	}
}

func (s *Screen) literalPath() string {
	if s.mode != ModeOpenFile {
		return ""
	}
	return pathbrowse.LiteralPath(s.filter.field.Value())
}

func (s *Screen) resolvePath(path string) ui.EventResult {
	intent, ok := s.nextIntent()
	if !ok {
		return ui.EventResult{Handled: true}
	}
	msg := NavigateMsg{Target: s, Resolve: true, Path: path, Epoch: intent.Epoch, Sequence: intent.Sequence}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

func (s *Screen) navigate(path string) ui.EventResult {
	if s == nil || !s.active {
		return ui.EventResult{Handled: true}
	}
	intent, ok := s.nextIntent()
	if !ok {
		return ui.EventResult{Handled: true}
	}
	message := NavigateMsg{Target: s, Path: cleanAbs(path), Epoch: intent.Epoch, Sequence: intent.Sequence}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return message }, Invalidate: ui.InvalidatePaint}
}

func (s *Screen) beginCreateFolder() ui.EventResult {
	if s == nil || !s.active || s.mode != ModeFolder || s.creating || s.AsyncDirectoryLoading() || !s.fileResultsCurrent() {
		return ui.EventResult{Handled: true}
	}
	parent := s.FocusedPath()
	if _, ok := s.nextIntent(); !ok {
		return ui.EventResult{Handled: true}
	}
	s.creating = true
	s.createPending = false
	s.createUnknown = false
	s.createParent = parent
	s.errText = ""
	s.folderName.SetValue("")
	s.folderName.SetReadOnly(false)
	s.rebuildActions()
	s.actions.FocusFirst()
	s.sync()
	s.focusID(FolderNameID)
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
}

func (s *Screen) submitCreateFolder() ui.EventResult {
	if s == nil || !s.creating || s.createPending || s.createUnknown {
		return ui.EventResult{Handled: true}
	}
	name := s.folderName.Value()
	if err := projectpath.ValidateFolderName(name); err != nil {
		s.errText = err.Error()
		s.sync()
		s.focusID(FolderNameID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	}
	intent, ok := s.nextIntent()
	if !ok {
		return ui.EventResult{Handled: true}
	}
	s.createPending = true
	s.errText = ""
	s.folderName.SetReadOnly(true)
	s.sync()
	message := CreateFolderMsg{Target: s, Parent: s.createParent, Name: name, Epoch: intent.Epoch, Sequence: intent.Sequence}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return message }, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}

func (s *Screen) cancelCreateFolder() ui.EventResult {
	if s == nil || !s.creating || s.createPending {
		return ui.EventResult{Handled: true}
	}
	s.creating = false
	s.createParent = ""
	s.createUnknown = false
	s.errText = ""
	s.folderName.SetReadOnly(false)
	s.rebuildActions()
	s.actions.FocusFirst()
	s.sync()
	s.FocusFilter()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
}

// CompleteCreateFolderFor settles only the exact submitted operation. On
// failure the name stays editable; success leaves navigation to the host.
func (s *Screen) CompleteCreateFolderFor(intent IntentToken, err error) bool {
	if s == nil || !s.creating || !s.createPending || !s.IsCurrentIntent(intent.Epoch, intent.Sequence) {
		return false
	}
	s.createPending = false
	s.folderName.SetReadOnly(false)
	if err != nil {
		s.createUnknown = errors.Is(err, ErrFolderCreationUnknown)
		s.errText = err.Error()
		s.rebuildActions()
		s.sync()
		s.focusID(FolderNameID)
		return true
	}
	s.creating = false
	s.createParent = ""
	s.errText = ""
	s.rebuildActions()
	s.actions.FocusFirst()
	s.sync()
	s.FocusFilter()
	return true
}

// ConfirmSelection confirms the highlighted folder, or the current root when
// no row is highlighted. All hosts and controls share this confirmation owner.
func (s *Screen) ConfirmSelection() ui.EventResult { return s.confirm() }

func (s *Screen) confirm() ui.EventResult {
	if s == nil || !s.active || s.creating || s.savePending || s.saveUnknown || s.AsyncDirectoryLoading() {
		return ui.EventResult{Handled: true}
	}
	if s.mode == ModeSaveFile {
		name := s.SaveName()
		if err := projectpath.ValidateFileName(name); err != nil {
			s.errText = "Cannot save: " + err.Error() + ". Enter a valid name."
			s.sync()
			s.FocusSaveName()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		intent, ok := s.nextIntent()
		if !ok {
			return ui.EventResult{Handled: true}
		}
		message := SelectMsg{Target: s, Path: s.current, Name: name, Encoding: s.SaveEncoding(), Save: true, Epoch: intent.Epoch, Sequence: intent.Sequence}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return message }, Invalidate: ui.InvalidatePaint}
	}
	if s.mode == ModeFolder {
		if !s.folderTargetReady() {
			return ui.EventResult{Handled: true}
		}
		if entry, ok := s.Selected(); ok && entry.IsDir {
			return s.selectPath(entry.Path, nil, true)
		}
		return s.selectPath(s.current, nil, true)
	}
	if s.mode == ModeOpenFile && len(s.selected) == 0 {
		if path := s.literalPath(); path != "" {
			return s.resolvePath(path)
		}
		entry, ok := s.Selected()
		if !ok || entry.IsDir {
			return ui.EventResult{Handled: true}
		}
		return s.selectPath(entry.Path, nil, false)
	}
	paths := s.SelectedPaths()
	if len(paths) == 0 {
		return ui.EventResult{Handled: true}
	}
	return s.selectPath(paths[0], paths, false)
}

func (s *Screen) selectPath(path string, paths []string, folder bool) ui.EventResult {
	intent, ok := s.nextIntent()
	if !ok {
		return ui.EventResult{Handled: true}
	}
	message := SelectMsg{Target: s, Path: path, Paths: append([]string(nil), paths...), Folder: folder, Epoch: intent.Epoch, Sequence: intent.Sequence}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return message }, Invalidate: ui.InvalidatePaint}
}

func (s *Screen) cancel() ui.EventResult {
	if s == nil || !s.active || s.savePending {
		return ui.EventResult{Handled: true}
	}
	if s.mode == ModeSaveFile {
		intent, ok := s.nextIntent()
		if !ok {
			return ui.EventResult{Handled: true}
		}
		message := CancelMsg{Target: s, Epoch: intent.Epoch, Sequence: intent.Sequence}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return message }, Invalidate: ui.InvalidatePaint}
	}
	// Cancel pending directory ownership before changing the Escape ladder.
	// A failed/canceled root read restores the previous actionable projection.
	s.CancelAsyncDirectoryLoad()
	if s.filter != nil && s.filter.field != nil && s.filter.field.Value() != "" {
		return ui.EventResult{Handled: true, Cmd: s.requestSearch(""), Invalidate: ui.InvalidatePaint}
	}
	// Without a highlighted row, a folder picker takes the folder it shows. A
	// file picker highlights a row by itself, so Escape closes it at once.
	if _, ok := s.Selected(); ok && s.mode == ModeFolder {
		s.ClearSelection()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	intent, ok := s.nextIntent()
	if !ok {
		return ui.EventResult{Handled: true}
	}
	message := CancelMsg{Target: s, Epoch: intent.Epoch, Sequence: intent.Sequence}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return message }, Invalidate: ui.InvalidatePaint}
}

// ClearSelection removes the highlighted row (not attachment marks) and
// invalidates pending intents so late reads cannot restore a selection.
func (s *Screen) ClearSelection() {
	if s == nil {
		return
	}
	s.CancelAsyncDirectoryLoad()
	s.releasePendingChildLoad()
	if s.active {
		s.intentSeq++
	}
	if s.model != nil {
		s.model.ClearSelection()
	}
	if s.browseModel != nil && s.browseModel != s.model {
		s.browseModel.ClearSelection()
	}
	if s.tree != nil {
		s.tree.CancelPointerCapture()
	}
	s.sync()
}

func (s *Screen) navigateParent() ui.EventResult {
	if s == nil || !s.active || s.AsyncDirectoryLoading() {
		return ui.EventResult{Handled: true}
	}
	parent, _ := pathbrowse.SplitHostPath(s.current)
	if parent == s.current {
		return ui.EventResult{Handled: true}
	}
	return s.navigate(parent)
}

func (s *Screen) nextIntent() (IntentToken, bool) {
	if s == nil || !s.active || s.savePending {
		return IntentToken{}, false
	}
	s.releasePendingChildLoad()
	s.intentSeq++
	s.searchClearSeq = 0
	return IntentToken{Epoch: s.openEpoch, Sequence: s.intentSeq}, true
}

func (s *Screen) releasePendingChildLoad() {
	if s.pendingChildPath != "" && s.model != nil {
		s.model.SetDirectoryLoadError(s.pendingChildPath)
	}
	s.pendingChildPath = ""
}

func (s *Screen) FocusedPath() string {
	if s == nil || s.model == nil {
		return ""
	}
	if entry, ok := s.Selected(); ok {
		return entry.Path
	}
	return s.current
}

// pickerFilter is a retained TextField wrapper. Search remains the first
// focus target; tree keys are routed here when the tree is focused.
func (p *pickerFilter) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return p.field.Measure(ctx, cs)
}

func (p *pickerFilter) hint() string {
	switch p.owner.mode {
	case ModeOpenFile:
		return "Search files and folders or enter a full path"
	case ModeFolder:
		return "Search folders"
	default:
		return "Search files and folders"
	}
}

func (p *pickerFilter) hintWidth() int {
	return rendering.VisibleWidth(p.hint()) + rendering.VisibleWidth(ui.SearchGlyphEnd(p.owner.tokens))
}

func (p *pickerFilter) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	hint := p.hint()
	if r.W < p.hintWidth() {
		hint = "Search"
		if p.owner.mode == ModeOpenFile {
			room := r.W - rendering.VisibleWidth(ui.SearchGlyphEnd(p.owner.tokens))
			if room >= rendering.VisibleWidth("Search or enter a full path") {
				hint = "Search or enter a full path"
			} else if room >= rendering.VisibleWidth("Search or enter a path") {
				hint = "Search or enter a path"
			}
		}
	}
	p.field.SetPlaceholder(hint)
	p.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}

func (p *pickerFilter) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	p.field.Paint(buf, ox+p.Bounds().X, oy+p.Bounds().Y, ctx)
}

func (p *pickerFilter) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if p.owner == nil {
		return p.field.Handle(ctx, evt)
	}
	if p.owner.creating {
		p.owner.focusID(FolderNameID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus}
	}
	if p.owner.savePending {
		return ui.EventResult{Handled: true}
	}
	if evt.IsKey() {
		key := evt.Key
		switch {
		case key.Code == tea.KeyEsc:
			return p.owner.cancel()
		case key.String() == "ctrl+." && !p.owner.AsyncDirectoryLoading():
			return p.owner.toggleHiddenAndSearch()
		case key.String() == "ctrl+r" && !p.owner.AsyncDirectoryLoading():
			return p.owner.navigate(p.owner.current)
		case key.String() == "ctrl+o" && p.owner.mode == ModeFolder, ui.IsCommitChord(key):
			return p.owner.ConfirmSelection()
		case p.owner.AsyncDirectoryLoading():
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		case key.Code == tea.KeyEnter:
			return p.owner.confirmFiltered()
		case key.Code == tea.KeyBackspace && p.field.Edit().Len() == 0:
			return ui.EventResult{Handled: true}
		case key.Code == tea.KeyTab && p.owner.SearchTab(FilterID, key.Mod.Contains(tea.ModShift)):
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case p.field.Edit().Len() > 0 && key.Mod == 0 && (key.Code == tea.KeyDown || key.Code == tea.KeyUp):
			if !p.owner.fileResultsCurrent() || p.owner.VisibleCount() > 0 {
				p.owner.focusFirstResult()
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case p.field.Edit().Len() > 0 && (key.Code == tea.KeyRight || key.Code == tea.KeyLeft || key.Code == tea.KeyHome || key.Code == tea.KeyEnd):
			return p.field.Handle(ctx, evt)
		case key.Code == tea.KeyUp || key.Code == tea.KeyDown || key.Code == tea.KeyPgUp || key.Code == tea.KeyPgDown || key.Code == tea.KeyHome || key.Code == tea.KeyEnd || key.Code == tea.KeyRight || key.Code == tea.KeyLeft:
			p.owner.FocusTree()
			return p.owner.tree.Handle(ui.EventContext{Focused: true}, evt)
		case key.Code == tea.KeyTab:
			if !key.Mod.Contains(tea.ModShift) {
				if p.owner.sort.Bounds().Empty() {
					p.owner.focusAfterSort()
				} else {
					p.owner.focusID(SortID)
				}
			} else if !p.owner.drives.Bounds().Empty() {
				p.owner.focusID(DrivesID)
			} else {
				p.owner.focusID(ActionsID)
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	before := p.field.Value()
	result := p.field.Handle(ctx, evt)
	if p.owner != nil && before != p.field.Value() {
		result.Cmd = p.owner.requestSearch(p.field.Value())
	}
	return result
}

func (p *pickerFilter) TextEditor() ui.TextClipboardTarget { return p.field.TextEditor() }

func (p *pickerFilter) Semantics() ui.Semantics       { return p.field.Semantics() }
func (p *pickerFilter) SetTokens(tokens *ui.TokenSet) { p.field.SetTokens(tokens) }

func (s *Screen) confirmFiltered() ui.EventResult {
	if path := s.literalPath(); path != "" && !s.AsyncDirectoryLoading() {
		return s.resolvePath(path)
	}
	if s == nil || s.model == nil || s.AsyncDirectoryLoading() || !s.fileResultsCurrent() {
		return ui.EventResult{Handled: true}
	}
	if node := s.model.SelectedNode(); node != nil {
		if s.rankedResults() && node == s.model.Root {
			return ui.EventResult{Handled: true}
		}
		if node.IsDir {
			return s.navigate(node.Path)
		}
		if s.mode == ModeOpenFile || s.mode == ModeSaveFile {
			cmd := s.model.ToggleExpandOrSelect()
			s.sync()
			return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidatePaint}
		}
		if !node.IsDir && s.mode == ModeFile {
			s.TogglePath(node.Path)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
	}
	return s.confirm()
}

func (p *pickerTree) SetTokens(tokens *ui.TokenSet) {
	if p == nil || p.tree == nil {
		return
	}
	p.tree.SetTokens(tokens)
}

func (p *pickerTree) sync() {
	if p == nil || p.owner == nil || p.tree == nil {
		return
	}
	model := p.owner.model
	if model == nil || !p.owner.fileResultsCurrent() {
		p.tree.SetPreparedItems(nil)
		return
	}
	if !p.owner.singleFile && (p.owner.mode == ModeOpenFile || p.owner.mode == ModeFile) {
		model.SetSelectionMarks(p.owner.selected)
	}
	if p.owner.rankedResults() && !p.owner.creating {
		// Workers prepare the initial rows. Only a disclosure change replaces
		// them; cursor, hover and paint must not export a large tree again.
		if len(p.owner.rankedRows) != model.VisibleNodeCount() {
			p.owner.rankedRows = filetree.TreeItems(model)
		}
		p.tree.SetPreparedItems(p.owner.rankedRows)
	} else {
		items := filetree.TreeItems(model)
		if p.owner.creating {
			insert := 0
			if _, ok := p.owner.Selected(); ok {
				insert = min(len(items), max(0, model.CursorIndex()+1))
			}
			p.owner.createRow = insert
			items = slices.Insert(items, insert, ui.TreeItem{ID: string(FolderNameID)})
		}
		p.tree.SetItems(items)
	}
	if _, ok := p.owner.Selected(); ok && model.CursorIndex() >= 0 {
		p.tree.SelectIndex(model.CursorIndex())
	} else {
		p.tree.ClearSelection()
	}
	p.tree.SyncHover(model.Hover.Index)
	filetree.SyncScrollModel(model, p.tree.Scroll(), p.Bounds().H/p.tree.Pitch())
	if p.owner.creating {
		p.tree.Scroll().SetContent(len(p.tree.Items()))
		p.tree.Scroll().EnsureVisible(p.owner.createRow)
	}
	if p.owner.scrollbar != nil {
		p.owner.scrollbar.SetScroll(p.tree.Scroll())
	}
}

func (p *pickerTree) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return p.tree.Measure(ctx, cs)
}

func (p *pickerTree) Layout(ctx ui.LayoutContext, r ui.Rect) {
	if p.Bounds() != r {
		p.CancelPointerCapture()
	}
	p.SetBounds(r)
	p.tree.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}

func (p *pickerTree) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	if p.owner.mode == ModeFolder && !p.owner.creating && p.owner.VisibleCount() == 0 {
		return
	}
	p.tree.Paint(buf, ox+p.Bounds().X, oy+p.Bounds().Y, ctx)
}

// AheadScroll implements ui.AheadPainter.
func (p *pickerTree) AheadScroll() (*ui.ScrollModel, ui.Rect) { return p.tree.AheadScroll() }

// AheadReady implements ui.AheadPainter.
func (p *pickerTree) AheadReady(row int) bool { return p.tree.AheadReady(row) }

// PaintAhead implements ui.AheadPainter.
func (p *pickerTree) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx ui.PaintContext) {
	p.tree.PaintAhead(buf, first, rows, width, ctx)
}

func (p *pickerTree) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if p.owner == nil || p.owner.model == nil {
		return ui.EventResult{}
	}
	if p.owner.creating {
		p.owner.focusID(FolderNameID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus}
	}
	if p.owner.savePending {
		return ui.EventResult{Handled: true}
	}
	if p.owner.AsyncDirectoryLoading() && (!evt.IsKey() || evt.Key.Code != tea.KeyEsc) {
		return ui.EventResult{Handled: true}
	}
	if evt.IsKey() && p.owner.filter.field.Edit().Len() > 0 {
		key := evt.Key
		if key.Code == tea.KeyTab && p.owner.SearchTab(ListID, key.Mod.Contains(tea.ModShift)) {
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if key.Code == tea.KeyUp && key.Mod == 0 && (!p.owner.fileResultsCurrent() || p.owner.model.AtSearchStart()) {
			p.owner.FocusFilter()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	if !p.owner.fileResultsCurrent() {
		if evt.IsKey() && evt.Key.Code == tea.KeyEsc {
			return p.owner.cancel()
		}
		p.owner.FocusFilter()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	if evt.IsKey() {
		key := evt.Key
		if key.Code == tea.KeyEsc {
			return p.owner.cancel()
		}
		if key.Code == tea.KeyBackspace {
			return p.owner.navigateParent()
		}
		if key.String() == "ctrl+o" && p.owner.mode == ModeFolder {
			return p.owner.ConfirmSelection()
		}
		if key.Code == tea.KeyEnter && !ui.IsCommitChord(key) {
			if entry, ok := p.owner.Selected(); ok && entry.IsDir {
				return p.owner.navigate(entry.Path)
			} else if !ok && p.owner.rankedResults() {
				return ui.EventResult{Handled: true}
			}
		}
		if key.Code == tea.KeyTab {
			if key.Mod.Contains(tea.ModShift) {
				if p.owner.mode == ModeFolder {
					p.owner.focusID(NewFolderID)
				} else {
					p.owner.FocusFilter()
				}
			} else if p.owner.mode == ModeSaveFile {
				p.owner.FocusSaveName()
			} else {
				p.owner.focusID(ActionsID)
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if key.String() == "ctrl+." {
			return p.owner.toggleHiddenAndSearch()
		}
		if key.String() == "ctrl+r" {
			return p.owner.navigate(p.owner.current)
		}
		if key.Code == ' ' && key.Mod == 0 {
			if node := p.owner.model.SelectedNode(); node != nil {
				if p.owner.mode == ModeFolder && node.IsDir {
					return p.owner.selectPath(node.Path, nil, true)
				}
				if p.owner.mode == ModeOpenFile && !node.IsDir {
					p.owner.toggleMark(node.Path)
					return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
				}
				if p.owner.mode == ModeFile && !node.IsDir {
					return ui.EventResult{Handled: true, Cmd: p.owner.requestFileActivation(node.Path), Invalidate: ui.InvalidatePaint}
				}
			}
			return ui.EventResult{Handled: true}
		}
		if ui.IsCommitChord(key) {
			return p.owner.confirm()
		}
		if key.Text != "" && !key.Mod.Contains(tea.ModCtrl) && !key.Mod.Contains(tea.ModAlt) && !key.Mod.Contains(tea.ModSuper) {
			p.owner.FocusFilter()
			return p.owner.filter.Handle(ui.EventContext{Focused: true}, evt)
		}
		before, sequence := p.owner.model.CursorIndex(), p.owner.intentSeq
		node := p.owner.model.SelectedNode()
		wasExpanded := node != nil && node.IsExpanded
		cmd := p.owner.model.Update(filetree.TreeKeyPressMsg{Key: key})
		if (before != p.owner.model.CursorIndex() || (wasExpanded && !node.IsExpanded)) && sequence == p.owner.intentSeq {
			p.owner.nextIntent()
		}
		p.owner.sync()
		return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidatePaint}
	}
	if evt.Kind == ui.EventCustom {
		if _, ok := evt.Custom.(tea.PasteMsg); ok {
			p.owner.FocusFilter()
			return p.owner.filter.Handle(ui.EventContext{Focused: true}, evt)
		}
	}
	model := p.owner.model
	switch evt.Kind {
	case ui.EventMouseMotion:
		p.tree.TrackRow(ctx, model.RowRevision())
		model.Hover.Set(p.tree.RowAt(ctx.LocalY))
		p.tree.SyncHover(model.Hover.Index)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	case ui.EventMouseClick:
		p.tree.PressRow(ctx, evt.MouseClick, model.RowRevision())
		return ui.EventResult{Handled: true}
	case ui.EventMouseRelease:
		if evt.MouseRelease.Button != tea.MouseLeft {
			return ui.EventResult{Handled: true}
		}
		row, click := p.tree.ReleaseRow(ctx, model.RowRevision())
		node := model.VisibleNodeAt(row)
		if node == nil {
			return ui.EventResult{Handled: true}
		}
		if p.owner.phone && node.IsDir {
			// A phone goes into the folder, as phone file choosers do; the
			// path above the list goes back.
			return p.owner.navigate(node.Path)
		}
		if !node.IsDir && p.owner.mode == ModeOpenFile && click.Mod.Contains(tea.ModCtrl) {
			p.lastClickNode = nil
			p.owner.model.SetCursorIndex(row)
			p.owner.toggleMark(node.Path)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		now := time.Now()
		doubleClick := node == p.lastClickNode && now.Sub(p.lastClickAt) <= 500*time.Millisecond
		if node.IsDir || p.owner.mode == ModeOpenFile || p.owner.mode == ModeSaveFile {
			p.lastClickNode = node
			p.lastClickAt = now
		} else {
			p.lastClickNode = nil
			p.lastClickAt = time.Time{}
		}
		if doubleClick {
			p.lastClickNode = nil
			p.lastClickAt = time.Time{}
			if node.IsDir {
				return p.owner.navigate(node.Path)
			}
			return ui.EventResult{Handled: true, Cmd: p.owner.requestFileActivation(node.Path), Invalidate: ui.InvalidatePaint}
		}
		if !node.IsDir && (p.owner.mode == ModeOpenFile || p.owner.mode == ModeSaveFile) {
			p.owner.nextIntent()
			p.owner.model.SetCursorIndex(row)
			p.owner.sync()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		before, sequence := model.CursorIndex(), p.owner.intentSeq
		model.SetCursorIndex(row)
		cmd := model.ToggleExpandOrSelect()
		if before != model.CursorIndex() && sequence == p.owner.intentSeq {
			p.owner.nextIntent()
		}
		p.owner.sync()
		return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidatePaint}
	case ui.EventMouseWheel:
		p.CancelPointerCapture()
		model.ScrollBy(p.wheel.Items(evt, p.tree.Pitch()))
		p.owner.sync()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

// DragNeedsFocus drops a press when another place takes the keyboard.
func (p *pickerTree) DragNeedsFocus() {}

func (p *pickerTree) CancelPointerCapture() {
	p.tree.CancelPointerCapture()
	p.lastClickNode = nil
	p.lastClickAt = time.Time{}
}

func (p *pickerTree) Semantics() ui.Semantics {
	if p == nil || p.tree == nil {
		return ui.Semantics{Role: ui.RoleTree, Label: "File tree"}
	}
	return p.tree.Semantics()
}

func (b *pickerBreadcrumb) SetTokens(tokens *ui.TokenSet) {
	b.partsWidth = -1 // Separators come from the theme.
	b.tokens = tokens
}

func (b *pickerBreadcrumb) SetPath(path string) {
	if b != nil && b.path != path {
		b.path = cleanAbs(path)
	}
}

func (b *pickerBreadcrumb) SetStatus(status string) {
	if b != nil {
		b.status = status
	}
}

func (b *pickerBreadcrumb) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: 1})
}

func (b *pickerBreadcrumb) Layout(ctx ui.LayoutContext, r ui.Rect) {
	b.SetBounds(r)
	if b.partsWidth != r.W || b.partsPath != b.path || b.partsStatus != b.status {
		b.parts = b.visibleParts(r.W)
		b.partsWidth, b.partsPath, b.partsStatus = r.W, b.path, b.status
	}
	b.actions.Begin(b.ID(), b.tokens)
	for i, part := range b.parts {
		role := ui.ColorMuted
		last := i == len(b.parts)-1
		if last {
			role = ui.ColorFg
		}
		b.actions.Place(ctx, ui.Rect{X: part.x, W: part.w, H: min(1, r.H)}, part.label,
			"filepicker.breadcrumb.navigate", part.path, ui.SpanStyle{Ink: role, Surface: ui.ColorPopupBg, Bold: last})
	}
	b.actions.End()
}

func (b *pickerBreadcrumb) Children() []ui.Component { return b.actions.Children() }

func (b *pickerBreadcrumb) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	if b == nil || buf == nil || b.tokens == nil {
		return
	}
	r := b.Bounds()
	bg := b.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	sep := " " + string(ui.FirstRune(b.tokens.Glyphs().BreadcrumbSep, '›')) + " "
	for i, part := range b.parts {
		if i > 0 {
			sepX := part.x - rendering.VisibleWidth(sep)
			buf.WriteString(ox+r.X+sepX, oy+r.Y, sep, b.tokens.Color(ui.ColorMuted), bg, 0)
		}

	}
	if b.status != "" {
		statusW := min(r.W, rendering.VisibleWidth(b.status))
		x := ox + r.X + maxInt(0, r.W-statusW)
		buf.WriteString(x, oy+r.Y, rendering.TruncateLine(b.status, statusW), b.tokens.Color(ui.ColorMuted), bg, 0)
	}
}

func (b *pickerBreadcrumb) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Path", Value: b.path}
}

func (b *pickerBreadcrumb) visibleParts(width int) []breadcrumbPart {
	if b == nil || b.path == "" || width <= 0 {
		return nil
	}
	paths, labels := breadcrumbPathParts(b.path)
	if len(paths) == 0 {
		return nil
	}
	if i := slices.IndexFunc(paths, func(path string) bool { return ui.ShortPath(path) == "~" }); i > 0 {
		paths, labels = paths[i:], labels[i:]
		labels[0] = "~"
	}
	sep := " " + string(ui.FirstRune(b.tokens.Glyphs().BreadcrumbSep, '›')) + " "
	statusW := rendering.VisibleWidth(b.status)
	available := width
	if statusW > 0 {
		available -= statusW + 2
		if available < 1 {
			return nil
		}
	}
	parts := make([]breadcrumbPart, 0, len(paths))
	for i := range paths {
		parts = append(parts, breadcrumbPart{path: paths[i], label: labels[i]})
	}
	measure := func(items []breadcrumbPart) int {
		n := 0
		for i, part := range items {
			if i > 0 {
				n += rendering.VisibleWidth(sep)
			}
			n += rendering.VisibleWidth(part.label)
		}
		return n
	}
	// Remove ancestors monotonically. If the root and ellipsis no longer
	// fit, keep the current folder's navigation target even on a phone.
	if measure(parts) > available && len(parts) > 2 {
		last := len(parts) - 1
		start := max(last-1, 2)
		collapsed := []breadcrumbPart{parts[0], {path: parts[start-1].path, label: "…", hidden: paths[1:start]}}
		parts = append(collapsed, parts[start:]...)
		if len(parts) > 3 && measure(parts) > available {
			parts[1].path = parts[2].path
			parts[1].hidden = paths[1 : start+1]
			parts = append(parts[:2], parts[3:]...)
		}
	}
	for len(parts) > 1 && measure(parts) > available {
		parts = parts[1:]
	}
	if len(parts) == 1 && measure(parts) > available {
		parts[0].label = rendering.TruncateLine(parts[0].label, available)
	}
	x := 0
	for i := range parts {
		parts[i].x = x
		parts[i].w = rendering.VisibleWidth(parts[i].label)
		x += parts[i].w
		if i < len(parts)-1 {
			x += rendering.VisibleWidth(sep)
		}
	}
	return parts
}

func breadcrumbPathParts(path string) ([]string, []string) {
	var paths, labels []string
	for current := pathbrowse.HostPath(path); ; {
		parent, name := pathbrowse.SplitHostPath(current)
		paths = append(paths, current)
		if parent == current {
			labels = append(labels, current)
			break
		}
		labels = append(labels, name)
		current = parent
	}
	slices.Reverse(paths)
	slices.Reverse(labels)
	return paths, labels
}

func toTreeEntries(entries []Entry) []filetree.DirectoryEntry {
	result := make([]filetree.DirectoryEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Name == ".." || entry.Name == "" {
			continue
		}
		result = append(result, filetree.DirectoryEntry{
			Name: entry.Name, Path: entry.Path, IsDir: entry.IsDir, IsSymlink: entry.IsSymlink,
			ModTime: entry.ModTime, Size: entry.Size,
		})
	}
	return result
}

func cleanAbs(path string) string {
	if pathbrowse.LiteralPath(path) != "" {
		return pathbrowse.HostPath(path)
	}
	if path == "" {
		path = "."
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(path)
}

func plural(count int, singular, multiple string) string {
	word := multiple
	if count == 1 {
		word = singular
	}
	return strings.Join([]string{strconv.Itoa(count), word}, " ")
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var _ ui.Component = (*Screen)(nil)
var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)
var _ ui.Component = (*pickerTree)(nil)
var _ ui.Component = (*pickerBreadcrumb)(nil)
