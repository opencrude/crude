package gitpanel

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/workspace/gitrepo"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/usertext"
)

// Component IDs used to route input to the mounted Git controls.
const (
	ScreenID          ui.ComponentID = "gitpanel"
	TabsID            ui.ComponentID = "gitpanel/tabs"
	ListID            ui.ComponentID = "gitpanel/changes"
	MessageID         ui.ComponentID = "gitpanel/message"
	CommitID          ui.ComponentID = "gitpanel/commit"
	SelectAllID       ui.ComponentID = "gitpanel/select-all"
	StageSelectedID   ui.ComponentID = "gitpanel/stage-selected"
	UnstageSelectedID ui.ComponentID = "gitpanel/unstage-selected"
	ReviewID          ui.ComponentID = "gitpanel/review-all"
	HistoryID         ui.ComponentID = "gitpanel/history"
	HistorySearchID   ui.ComponentID = "gitpanel/history-search"
	HistoryFiltersID  ui.ComponentID = "gitpanel/history-filters"
	BranchesID        ui.ComponentID = "gitpanel/branches"
	GenerateID        ui.ComponentID = "gitpanel/generate"
	DividerID         ui.ComponentID = "gitpanel/divider"
	WritingID         ui.ComponentID = "gitpanel/writing"
	EditID            ui.ComponentID = "gitpanel/edit-message"
	FetchID           ui.ComponentID = "gitpanel/fetch"
	PullID            ui.ComponentID = "gitpanel/pull"
	PushID            ui.ComponentID = "gitpanel/push"
	StopID            ui.ComponentID = "gitpanel/stop-remote"
	ResolveID         ui.ComponentID = "gitpanel/resolve"
	AbortID           ui.ComponentID = "gitpanel/abort"
	CompleteID        ui.ComponentID = "gitpanel/complete"
)

// These actions carry Git panel intents to the shell.
const (
	// ActionRepositories shows the Repositories tab with its filter focused.
	ActionRepositories = "gitpanel.repositories"
	// ActionRepositoryActions opens the actions for the repository root in
	// its string payload: the full Git actions for the open repository,
	// navigation and location actions for another one.
	ActionRepositoryActions = "gitpanel.repository-actions"
	// ActionSelectRepository requests the exact root in its string payload.
	ActionSelectRepository = "gitpanel.select-repository"
	// ActionOpenRepositoryPath opens the repository path prompt.
	ActionOpenRepositoryPath = "gitpanel.open-repository-path"
	// ActionLogEnter updates the history reader when the panel changes mode.
	ActionLogEnter = "gitpanel.log-enter"
	// ActionLogFilters opens the history filters.
	ActionLogFilters = "gitpanel.log-filters"
	// ActionLogCommitActions opens the menu for the selected history entry.
	ActionLogCommitActions = "gitpanel.log-commit-actions"
	// ActionLogSearch updates the History query as the user edits it.
	ActionLogSearch = "gitpanel.log-search"
	// ActionRefresh reloads the current Git view.
	ActionRefresh = "gitpanel.refresh"
	// ActionStage stages the selected repository paths.
	ActionStage    = "gitpanel.stage"   // payload []gitrepo.Change
	ActionUnstage  = "gitpanel.unstage" // payload []gitrepo.Change
	ActionDiscard  = "gitpanel.discard" // payload gitrepo.Change
	ActionOpenFile = "gitpanel.open-file"
	ActionReview   = "gitpanel.review" // payload string change key; "" = all
	ActionCommit   = "gitpanel.commit" // payload CommitRequest
	// ActionGenerate asks Errand to draft the message (payload GenerateRequest);
	// ActionStopGenerate cancels a running draft.
	ActionGenerate     = "gitpanel.generate"
	ActionStopGenerate = "gitpanel.generate-stop"
	ActionOpenCommit   = "gitpanel.open-commit"
	ActionCheckout     = "gitpanel.checkout"    // payload gitrepo.BranchSummary
	ActionBranchMenu   = "gitpanel.branch-menu" // payload gitrepo.BranchSummary
	// ActionEditMessage opens the full message editor (payload string draft).
	ActionEditMessage = "gitpanel.edit-message"
	ActionFetch       = "gitpanel.fetch"
	ActionPull        = "gitpanel.pull"
	ActionPush        = "gitpanel.push"
	ActionStopRemote  = "gitpanel.stop-remote"
	// The operation actions act on the merge, rebase, cherry-pick or revert
	// that stopped for conflicts.
	ActionResolve           = "gitpanel.resolve"
	ActionAbortOperation    = "gitpanel.abort-operation"
	ActionContinueOperation = "gitpanel.continue-operation"

	actionBranchSelect   = "gitpanel.branch-select"
	actionClearChecks    = "gitpanel.clear-checks"
	actionToggleChecks   = "gitpanel.toggle-checks"
	actionStageChecked   = "gitpanel.stage-checked"
	actionUnstageChecked = "gitpanel.unstage-checked"
)

// Mode is a tab of the panel.
type Mode string

// The tabs, in order.
const (
	ModeChanges      Mode = "changes"
	ModeHistory      Mode = "history"
	ModeBranches     Mode = "branches"
	ModeRepositories Mode = "repositories"
)

var modes = []Mode{ModeChanges, ModeHistory, ModeBranches, ModeRepositories}

// CommitRequest is the exact set the user saw when pressing Commit: what is
// staged and the checked files, or every listed change when there is neither.
// Stage names the files of Paths to stage first; Changes are their rows.
type CommitRequest struct {
	Message string
	Paths   []string
	Stage   []string
	Changes []gitrepo.Change
	// Amend replaces the commit Head instead of adding one after it.
	Amend bool
	Head  string
}

const (
	// minChangesWidth keeps the names of the files beside the commit half.
	minChangesWidth = 46
	// A log of minWideHistory columns shows the columns of each commit. Its
	// filters and the branch share one row when all of them fit, with
	// historyBranchWidth columns for the name of the branch and its state.
	minWideHistory     = 110
	historyBranchWidth = 26
)

// Panel is the Git dock destination.
type Panel struct {
	historyQuery string
	ui.Base
	th               *theme.Theme
	tokens           *ui.TokenSet
	tabs             *ui.Tabs
	list             *changeList
	changeFilter     ChangeFilter
	changelist       string // name of the changelist that is shown alone
	messageMissing   bool   // Commit was pressed without a message
	message          *ui.TextArea
	messageBox       *messageBox
	commit           *ui.Button
	commitPush       *ui.Button
	amend            *ui.ToggleButton
	amendHead        string // the commit that Commit replaces, or empty
	amendDraft       string // the draft that waits for the end of the amend
	recent, options  *ui.Button
	selectAll        *ui.ToggleButton
	stageSelected    *ui.Button
	unstageSelected  *ui.Button
	reviewAll        *ui.Button
	scope            *ui.Button
	allList          *allChangesList
	allChanges       bool
	allChangesStatus string
	commitLabel      string
	commitShort      string
	repos            *repositoryTab
	scopeChosen      bool
	pendingFocus     ui.ComponentID
	logFilters       *ui.Button
	logChoices       []*ui.Button // the filters that have a menu of their own
	logSearch        *historySearch
	logPageRequested bool
	logFiltersOn     int
	margin           int // columns of the lists in the margin of the dock
	generate         *ui.Button
	edit             *ui.Button
	fetch, pull      *ui.Button
	push, stop       *ui.Button
	resolve, abort   *ui.Button
	complete         *ui.Button
	remoteBusy       string
	writingRule      *ui.ProgressRule
	writing          bool
	draftBackup      string
	split            *ui.SplitModel
	splitter         *ui.SplitDivider
	history          *ui.List
	historyBox       *selectList
	historyBar       *ui.ScrollbarControl
	details          *commitDetails // of the selected commit, beside a wide log
	branches         *ui.List
	branchesBox      *selectList
	focus            func(ui.ComponentID) bool
	focusedID        func() ui.ComponentID
	mode             Mode
	snapshot         gitrepo.Snapshot
	haveSnapshot     bool
	logEntries       []gitrepo.LogEntry
	historyRead      time.Time // the clock of the ages in the rows
	graph            HistoryGraph
	graphPaint       graphPaint
	trackingTip      string
	logLabel         string
	logLoading       bool
	logHasMore       bool
	logError         error
	ordered          []gitdiff.File
	index            map[string]int
	prepareError     string
	loading          bool
	busy             string
	errText          string
	remoteErr        string
	statusStale      bool
	dockHeaderInset  int
	finger           bool           // laid out for touch (Layout)
	wide             bool           // the commit half fits beside the files
	sideWidth        int            // space for the branch and form on a sideways phone
	formScroll       ui.ScrollModel // whole controls, when the keyboard leaves only one or two
	formBar          *ui.ScrollbarControl
	formWheel        ui.WheelRest
	statusRow        ui.Rect
	selectionRow     ui.Rect
	staleRow         ui.Rect
	stagedNote       ui.Rect // names the state in a list toolbar with no choices
}

func New(th *theme.Theme) *Panel {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	panel := &Panel{Base: ui.NewBase(ScreenID), th: th, tokens: tokens, mode: ModeChanges}
	panel.tabs = ui.NewTabs(TabsID, tokens)
	panel.tabs.SetChrome(ui.TabsShell)
	panel.tabs.SetRuleFullBleed(true)
	panel.list = newChangeList(panel)
	panel.message = ui.NewTextArea(MessageID, tokens, true)
	panel.message.SetPlaceholder("Commit message")
	panel.message.SetSubmitAction(ActionCommit)
	panel.messageBox = &messageBox{Base: ui.NewBase(MessageID), area: panel.message, owner: panel}
	panel.commit = ui.NewButton(CommitID, "Commit", ActionCommit)
	panel.commit.SetWheelTarget(ScreenID)
	panel.newCommitActions()
	panel.formScroll.SetStep(ui.PhoneTargetRows)
	panel.formBar = ui.NewScrollbarControl(ui.NewID(MessageID, "scrollbar"), &panel.formScroll, tokens)
	panel.commit.SetVariant(ui.VariantPrimary)
	panel.selectAll = ui.NewToggleButton(SelectAllID, "Select all", actionToggleChecks, tokens)
	panel.selectAll.SetCheckboxChrome(true)
	panel.selectAll.SetSwitchChrome(true)
	panel.selectAll.SetSurfaceBackground(ui.ColorBg)
	panel.stageSelected = ui.NewButton(StageSelectedID, "Stage selected", actionStageChecked)
	panel.stageSelected.SetVariant(ui.VariantSecondary) // as Stage in a row; Commit leads
	panel.unstageSelected = ui.NewButton(UnstageSelectedID, "Unstage selected", actionUnstageChecked)
	panel.unstageSelected.SetVariant(ui.VariantSecondary)
	panel.reviewAll = ui.NewButton(ReviewID, "Review all", ActionReview)
	panel.scope = ui.NewButton(ChangesScopeID, "All repositories", ActionToggleChangesScope)
	panel.scope.SetVariant(ui.VariantSecondary)
	panel.allList = newAllChangesList(panel)
	panel.repos = newRepositoryTab(panel)
	panel.logSearch = &historySearch{SearchField: ui.NewSearchField(HistorySearchID, tokens), panel: panel}
	panel.logSearch.SetPlaceholder("Search commits")
	panel.logSearch.SetPrompt(ui.SearchGlyphEnd(tokens))
	panel.logSearch.SetPromptPlacement(ui.PromptEnd)
	panel.logFilters = ui.NewButton(HistoryFiltersID, "Filters", ActionLogFilters)
	panel.logFilters.SetIcon(ui.FilterIcon, 0)
	panel.logFilters.SetVariant(ui.VariantSecondary)
	panel.newHistoryChoices()
	panel.reviewAll.SetVariant(ui.VariantSecondary)
	panel.generate = ui.NewButton(GenerateID, "Generate", ActionGenerate)
	panel.generate.SetVariant(ui.VariantSecondary)
	panel.edit = ui.NewButton(EditID, "Edit…", ActionEditMessage)
	panel.edit.SetVariant(ui.VariantSecondary)
	panel.fetch = ui.NewButton(FetchID, "Fetch", ActionFetch)
	panel.pull = ui.NewButton(PullID, "Pull", ActionPull)
	panel.push = ui.NewButton(PushID, "Push", ActionPush)
	panel.stop = ui.NewButton(StopID, "Stop", ActionStopRemote)
	panel.resolve = ui.NewButton(ResolveID, "Resolve", ActionResolve)
	panel.resolve.SetVariant(ui.VariantPrimary)
	panel.abort = ui.NewButton(AbortID, "Abort", ActionAbortOperation)
	panel.abort.SetVariant(ui.VariantDanger)
	panel.complete = ui.NewButton(CompleteID, "Complete", ActionContinueOperation)
	panel.complete.SetVariant(ui.VariantPrimary)
	for _, button := range []*ui.Button{panel.fetch, panel.pull, panel.push, panel.stop} {
		button.SetVariant(ui.VariantSecondary)
	}
	panel.writingRule = ui.NewProgressRule(WritingID, tokens)
	panel.split = ui.NewSplitModel(ui.Horizontal)
	panel.split.SetMinSizes(minChangesWidth, minCommitWidth)
	panel.split.SetFraction(1 - commitShare)
	panel.split.SetProportionalResize(true)
	panel.splitter = ui.NewSplitDivider(DividerID, panel.split)
	panel.splitter.SetColorRole(ui.ColorBorder)
	panel.splitter.SetFill(true)
	panel.history = ui.NewList(HistoryID, tokens)
	panel.history.SetActivateAction(ActionOpenCommit)
	panel.history.SetMarkStyle(ui.RowChecksOnSelection)
	panel.history.SetRowActions(ActionCommitMenu)
	panel.history.SetDefaultRowBackground(ui.ColorBg)
	panel.history.SetRowPainter(panel.paintHistoryRow)
	panel.historyBox = &selectList{list: panel.history, singleClick: true, onBrowse: panel.requestHistoryPage, onKey: panel.walkHistory}
	panel.historyBar = ui.NewScrollbarControl(ui.NewID(HistoryID, "scrollbar"), panel.history.Scroll(), tokens)
	panel.historyBar.SetPointerTargetSize(ui.ScrollbarWidth)
	panel.historyBar.OnScroll(func(old, next int) {
		if next > old {
			panel.requestHistoryPage()
		}
	})
	panel.details = newCommitDetails(panel)
	panel.branches = ui.NewList(BranchesID, tokens)
	panel.branches.SetActivateAction(ActionBranchMenu)
	panel.branches.SetMarkStyle(ui.RowChecksOnSelection)
	panel.branches.SetRowActions(ActionBranchMenu)
	panel.branches.SetDefaultRowBackground(ui.ColorBg)
	panel.branches.SetRowPainter(paintLabelRow)
	panel.branchesBox = &selectList{list: panel.branches, onMove: func() *ui.Action { return &ui.Action{ID: actionBranchSelect} }}
	panel.SetTokens(tokens)
	panel.sync()
	return panel
}

// SetFocusHandler installs the host's focus request and focus query.
func (panel *Panel) SetFocusHandler(handler func(ui.ComponentID) bool, focused func() ui.ComponentID) {
	panel.focus, panel.focusedID = handler, focused
}

// focusID focuses id now, or after the next layout when a tab switch has
// not mounted it yet (see TakePendingFocus).
func (panel *Panel) focusID(id ui.ComponentID) {
	panel.pendingFocus = ""
	if panel.focus == nil || !panel.focus(id) {
		panel.pendingFocus = id
	}
}

// TakePendingFocus returns and clears the control a tab switch could not
// focus before its layout. The host focuses it after laying the panel out.
func (panel *Panel) TakePendingFocus() ui.ComponentID {
	id := panel.pendingFocus
	panel.pendingFocus = ""
	return id
}

func (panel *Panel) SetDockHeaderInset(width int) { panel.dockHeaderInset = max(0, width) }

func (panel *Panel) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	panel.tokens = tokens
	panel.tabs.SetTokens(tokens)
	panel.list.setTokens(tokens)
	panel.repos.setTokens(tokens)
	panel.allList.setTokens(tokens)
	panel.message.SetTokens(tokens)
	panel.message.SetBackgroundColor(tokens.Color(ui.ColorPopupSubtleBg))
	panel.commit.SetTokens(tokens)
	panel.commit.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	panel.selectAll.SetTokens(tokens)
	panel.amend.SetTokens(tokens)
	for _, button := range panel.secondaryButtons() {
		button.SetWheelTarget(ScreenID)
		button.SetTokens(tokens)
		button.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
	panel.writingRule.SetTokens(tokens)
	panel.splitter.SetTokens(tokens)
	panel.history.SetTokens(tokens)
	panel.logSearch.SetTokens(tokens)
	panel.logSearch.SetPrompt(ui.SearchGlyphEnd(tokens))
	panel.historyBar.SetTokens(tokens)
	panel.details.setTokens(tokens)
	panel.formBar.SetTokens(tokens)
	panel.branches.SetTokens(tokens)
	panel.syncCommit()
}

func (panel *Panel) secondaryButtons() []*ui.Button {
	return append([]*ui.Button{panel.scope, panel.repos.open, panel.repos.actions, panel.logFilters, panel.reviewAll, panel.commitPush, panel.recent, panel.options, panel.generate, panel.edit, panel.fetch, panel.pull, panel.push, panel.stop, panel.resolve, panel.abort, panel.complete, panel.stageSelected, panel.unstageSelected}, panel.logChoices...)
}

// statusButtons are the controls on the repository status row: conflict
// handling while an operation waits, the Stop of a running remote command,
// or the sync group otherwise.
func (panel *Panel) statusButtons() []*ui.Button {
	var buttons []*ui.Button
	if panel.ChangesVisible() && (panel.allChanges || len(panel.repos.rows) > 1) {
		buttons = append(buttons, panel.scope)
	}
	if panel.ChangesVisible() && panel.allChanges {
		if panel.remoteBusy != "" {
			return append(buttons, panel.stop)
		}
		return buttons
	}
	return append(buttons, panel.repositoryStatusButtons()...)
}

func (panel *Panel) repositoryStatusButtons() []*ui.Button {
	switch {
	case panel.remoteBusy != "":
		return []*ui.Button{panel.stop}
	case panel.snapshot.Operation != "":
		if panel.hasConflicts() {
			return []*ui.Button{panel.resolve, panel.abort}
		}
		return []*ui.Button{panel.complete, panel.abort}
	case panel.hasConflicts():
		return []*ui.Button{panel.resolve}
	case panel.snapshot.RepositoryRoot != "" && len(panel.snapshot.Remotes) > 0:
		return []*ui.Button{panel.fetch, panel.pull, panel.push}
	}
	return nil
}

// SetRemoteBusy labels a running fetch, pull, push or merge; empty clears it.
// Starting a remote command clears the previous remote failure.
func (panel *Panel) SetRemoteBusy(label string) {
	panel.remoteBusy = label
	if label != "" {
		panel.remoteErr = ""
	}
	panel.syncCommit()
}

// SetRemoteError shows why the last fetch, pull, push or merge failed. A
// snapshot refresh does not clear it: the failure stays in the status row
// until the next remote command starts or succeeds. Empty clears it.
func (panel *Panel) SetRemoteError(summary string) {
	panel.remoteErr = summary
}

// RemoteError is the failure that the status row shows, or empty.
func (panel *Panel) RemoteError() string { return panel.remoteErr }

func (panel *Panel) RemoteBusy() string { return panel.remoteBusy }

func (panel *Panel) SetTheme(th *theme.Theme) {
	if th != nil {
		panel.th = th
		panel.SetTokens(ui.NewTokenSet(th))
	}
}

func (panel *Panel) Mode() Mode { return panel.mode }

// ChangesVisible reports whether the Changes tab is open.
func (panel *Panel) ChangesVisible() bool { return panel.mode == ModeChanges }

// HistoryVisible reports whether the History tab is open.
func (panel *Panel) HistoryVisible() bool { return panel.mode == ModeHistory }

func (panel *Panel) SetMode(mode Mode) {
	if slices.Contains(modes, mode) {
		panel.mode = mode
		panel.formScroll.ScrollTo(0)
		panel.syncTabs()
	}
}

// PreferredFocus is where keyboard focus lands when the dock opens the panel.
func (panel *Panel) PreferredFocus() ui.ComponentID {
	if panel.noRepository() {
		return TabsID
	}
	switch panel.mode {
	case ModeChanges:
		return panel.ChangeListID()
	case ModeHistory:
		return HistoryID
	case ModeBranches:
		return BranchesID
	case ModeRepositories:
		if panel.repos.hasRows() {
			return RepositoryListID
		}
		return RepositoryFilterID
	}
	return ListID
}

// OwnsFocus reports whether id belongs to this panel's tree.
func OwnsFocus(id ui.ComponentID) bool {
	return id == ScreenID || strings.HasPrefix(string(id), string(ScreenID)+"/")
}

// Snapshot returns the repository projection currently shown by the panel.
func (panel *Panel) Snapshot() gitrepo.Snapshot { return panel.snapshot }

// StatusStale reports that the last status read failed.
func (panel *Panel) StatusStale() bool { return panel.statusStale }

// SetStatusStale marks the current status out of date without replacing it.
func (panel *Panel) SetStatusStale(stale bool) {
	panel.statusStale = stale
	panel.syncSelection()
}

// SetSnapshot installs the selected repository projection and refreshes the panel.
func (panel *Panel) SetSnapshot(snapshot gitrepo.Snapshot) {
	rootChanged := panel.snapshot.RepositoryRoot != snapshot.RepositoryRoot
	if rootChanged {
		panel.history.Marks().Clear()
		panel.branches.Marks().Clear()
		panel.list.folded = [sectionCount]bool{}
		clear(panel.list.checked[:])
	}
	changed := !panel.haveSnapshot || !gitrepo.SameSnapshot(panel.snapshot, snapshot)
	panel.snapshot, panel.haveSnapshot = snapshot, true
	if panel.Amending() && panel.amendHead != snapshot.Head {
		panel.EndAmend() // the commit was replaced, or the branch moved
	}
	panel.trackingTip = snapshot.TrackingTip()
	if changed {
		panel.repos.current = RepositoryStateOf(snapshot)
	}
	if rootChanged {
		panel.repos.revealRoot(snapshot.RepositoryRoot)
	}
	panel.loading = false
	panel.errText = ""
	panel.statusStale = false
	if changed {
		panel.sync()
	} else {
		panel.syncCommit()
	}
}

// ChangeFilter keeps the changes of one changelist and names it. The name is
// empty when every change is shown.
type ChangeFilter func(gitrepo.Snapshot) (visible gitrepo.Snapshot, changelist string)

// SetChangeFilter changes the displayed rows, and so what Commit takes when
// nothing is staged or checked. Staged files stay part of the commit.
func (panel *Panel) SetChangeFilter(filter ChangeFilter) {
	panel.changeFilter = filter
	panel.syncChanges()
	panel.syncCommit()
}

func (panel *Panel) syncChanges() {
	visible := panel.snapshot
	panel.changelist = ""
	if panel.changeFilter != nil {
		visible, panel.changelist = panel.changeFilter(visible)
	}
	panel.list.setChanges(visible.Changes)
	panel.syncSelection()
}

func (panel *Panel) SetLoading(loading bool) {
	panel.loading = loading
	if loading {
		panel.errText = ""
	}
	panel.syncCommit()
}

// SetBusy labels a running mutation; empty clears it.
func (panel *Panel) SetBusy(label string) {
	panel.busy = label
	panel.syncCommit()
}

func (panel *Panel) SetError(err error) {
	var message string
	if err != nil {
		message = err.Error()
	}
	panel.SetErrorText(message)
}

// SetErrorText shows the operation owner's error message. Empty clears it.
func (panel *Panel) SetErrorText(message string) {
	panel.loading, panel.busy = false, ""
	panel.errText = message
	panel.syncCommit()
}

func (panel *Panel) Message() string { return panel.message.Value() }
func (panel *Panel) SetMessage(text string) {
	panel.message.SetValue(text)
	panel.syncCommit()
}

// CompleteCommit clears the draft only if it is still the committed text.
func (panel *Panel) CompleteCommit(request CommitRequest) {
	if strings.TrimSpace(panel.message.Value()) == strings.TrimSpace(request.Message) {
		panel.message.SetValue("")
	}
	panel.busy = ""
	panel.syncCommit()
}

// SetPrepared installs the prepared comparison of every listed change.
func (panel *Panel) SetPrepared(files []gitdiff.File) {
	index := make(map[string]int, len(files))
	for position, file := range files {
		index[file.Key] = position
	}
	panel.SetPreparedIndex(files, index)
}

// SetPreparedIndex installs files with the caller's key-to-position index.
// The panel only reads both; the owner may update files in place and
// publishes again, so a large list costs nothing per update.
func (panel *Panel) SetPreparedIndex(files []gitdiff.File, index map[string]int) {
	panel.ordered, panel.index = files, index
	panel.prepareError = ""
}

// AppendVisibleChangeKeys appends the keys of the change rows on screen, top
// to bottom, so the owner prepares what the user can see first.
func (panel *Panel) AppendVisibleChangeKeys(keys []string) []string {
	list := panel.list
	if list.Bounds().Empty() || !panel.ChangesVisible() {
		return keys
	}
	start := min(list.scroll.Offset(), len(list.entries))
	end := min(len(list.entries), start+list.scroll.Viewport())
	for _, item := range list.entries[start:end] {
		if !item.header {
			keys = append(keys, gitdiff.ChangeKey(item.change))
		}
	}
	return keys
}

// SetPreparationError settles the diff independently of repository status
// and mutations. Retained evidence stays readable on failure.
func (panel *Panel) SetPreparationError(err error) {
	panel.prepareError = ""
	if err != nil {
		panel.prepareError = usertext.Join("Could not read the file changes", usertext.Reason(err), "Press Ctrl+R to refresh")
	}
}

func (panel *Panel) PreparationError() string { return panel.prepareError }

// PreparedFile returns the prepared file of a listed change.
func (panel *Panel) PreparedFile(key string) (gitdiff.File, bool) {
	position, ok := panel.index[key]
	if !ok || position >= len(panel.ordered) || panel.ordered[position].Key != key {
		return gitdiff.File{}, false
	}
	return panel.ordered[position], true
}

// PreparedList returns the prepared set in display order. Read it without
// keeping it: the owner updates it in place.
func (panel *Panel) PreparedList() []gitdiff.File { return panel.ordered }

// SelectChange selects the change with this key, if it is listed.
func (panel *Panel) SelectChange(key string) bool {
	return panel.list.selectKey(key)
}

// SelectedChange returns the exact change at the current selection, if any.
func (panel *Panel) SelectedChange() (gitrepo.Change, bool) { return panel.list.selectedChange() }

// ActionCommitMenu opens a commit or group menu at the addressed row.
const ActionCommitMenu = "gitpanel.commit-menu"

// HistoryRows owns checked commits for pointer and keyboard menus.
func (panel *Panel) HistoryRows() *ui.List { return panel.history }

// BranchRows owns checked refs independently of the current branch.
func (panel *Panel) BranchRows() *ui.List { return panel.branches }

// SelectedCommit is the highlighted History row.
func (panel *Panel) SelectedCommit() (gitrepo.CommitSummary, bool) {
	row, ok := panel.history.Selected()
	if !ok {
		return gitrepo.CommitSummary{}, false
	}
	commit, ok := row.Payload.(gitrepo.CommitSummary)
	return commit, ok
}

// LogEntry is the loaded History row of a commit, with its parents.
func (panel *Panel) LogEntry(hash string) (gitrepo.LogEntry, bool) {
	for _, entry := range panel.logEntries {
		if entry.Hash == hash {
			return entry, true
		}
	}
	return gitrepo.LogEntry{}, false
}

// CommitNeighbours are the loaded commits after and before one in the graph:
// the nearest child and the first parent. A missing one is empty.
func (panel *Panel) CommitNeighbours(hash string) (child, parent string) {
	entry, _ := panel.LogEntry(hash)
	for _, candidate := range entry.Parents {
		if _, ok := panel.LogEntry(candidate); ok {
			parent = candidate
			break
		}
	}
	for _, candidate := range panel.logEntries {
		if candidate.Hash == hash {
			break
		}
		if slices.Contains(candidate.Parents, hash) {
			child = candidate.Hash // the list has the newest first
		}
	}
	return child, parent
}

// SelectCommit moves the History selection to a loaded commit.
func (panel *Panel) SelectCommit(hash string) bool {
	for i, item := range panel.history.Items() {
		if item.ID == hash {
			return panel.history.SelectIndex(i)
		}
	}
	return false
}

// CommitAt returns the History commit on the painted viewport row.
func (panel *Panel) CommitAt(row int) (gitrepo.CommitSummary, bool) {
	item, ok := panel.history.ItemAtRow(row)
	if !ok {
		return gitrepo.CommitSummary{}, false
	}
	commit, ok := item.Payload.(gitrepo.CommitSummary)
	return commit, ok
}

// SelectedCommitRow returns the selected commit's viewport row.
func (panel *Panel) SelectedCommitRow() int {
	return (panel.history.SelectedIndex() - panel.history.Scroll().Offset()) * panel.history.Scroll().Step()
}

func (panel *Panel) stagedCount() int { return len(panel.snapshot.StagedPaths()) }

func (panel *Panel) changeCount() int {
	paths := make(map[string]bool)
	for _, change := range panel.snapshot.Changes {
		paths[change.Path] = true
	}
	return len(paths)
}

func (panel *Panel) syncTabs() {
	label := "Changes"
	changes := panel.changeCount()
	if panel.allChanges {
		changes = panel.allList.files
	}
	if changes > 0 {
		label = fmt.Sprintf("Changes %d", changes)
	}
	repositories := "Repositories"
	if count := len(panel.repos.rows); count > 1 {
		repositories = fmt.Sprintf("Repositories %d", count)
	}
	// A narrow strip drops the counts before it shortens a name; a phone's
	// tab bar shows the change count on Changes.
	panel.tabs.SetItems([]ui.TabItem{
		{ID: string(ModeChanges), Label: label, CompactLabel: "Changes"},
		{ID: string(ModeHistory), Label: "History"},
		{ID: string(ModeBranches), Label: "Branches"},
		{ID: string(ModeRepositories), Label: repositories, CompactLabel: "Repositories"},
	}, string(panel.mode))
}

func (panel *Panel) sync() {
	panel.syncTabs()
	panel.syncChanges()
	if panel.logLabel == "" {
		panel.syncHistory()
	}
	panel.syncBranches()
	panel.syncCommit()
}

// SetLog installs the history projection prepared for this page. A continuation
// only adds rows; it does not revisit the existing list or move its viewport.
func (panel *Panel) SetLog(entries []gitrepo.LogEntry, graph HistoryGraph, label string, continuation bool) {
	prior := len(panel.logEntries)
	appendRows := continuation && prior > 0 && len(entries) >= prior
	panel.logEntries, panel.graph, panel.logLabel = entries, graph, label
	if !appendRows {
		panel.syncHistory()
		if len(entries) == 0 {
			panel.ResetCommitDetails() // no row is the commit beside the log
		}
		return
	}
	now := time.Now()
	rows := make([]ui.ListItem, 0, len(entries)-prior)
	for _, entry := range entries[prior:] {
		rows = append(rows, historyListItem(entry.CommitSummary, now))
	}
	panel.historyRead = now
	panel.history.AppendItems(rows)
}

// SetLogStatus updates load feedback without replacing any commit rows.
func (panel *Panel) SetLogStatus(loading, hasMore bool, err error) {
	panel.logLoading, panel.logHasMore, panel.logError = loading, hasMore, err
	if len(panel.logEntries) == 0 && panel.logLabel != "" {
		panel.syncHistory()
	}
}

// SetHistorySearch restores the search text and advanced-filter count.
func (panel *Panel) SetHistorySearch(value string, activeFilters int) {
	if panel.logSearch.Value() != value {
		panel.logSearch.Cancel()
		panel.logSearch.SetValue(value)
	}
	panel.logFiltersOn = activeFilters
	label := "Filters"
	if activeFilters > 0 {
		label += fmt.Sprintf(" (%d)", activeFilters)
	}
	panel.logFilters.SetLabel(label)
	panel.logFilters.SetIcon(ui.FilterIcon, activeFilters)
}

// AcceptsHistorySearch rejects a debounce from an earlier edit or another field.
func (panel *Panel) AcceptsHistorySearch(msg ui.SearchDebouncedMsg) bool {
	return panel.logSearch.AcceptsDebounce(msg)
}

func (panel *Panel) requestHistoryPage() {
	scroll := panel.history.Scroll()
	if panel.HistoryVisible() && panel.logHasMore && !panel.logLoading && scroll.Viewport() > 0 && scroll.NearBottom(0) {
		panel.logPageRequested = true
	}
}

// TakeHistoryPageRequest consumes the demand from a History navigation gesture.
func (panel *Panel) TakeHistoryPageRequest() bool {
	request := panel.logPageRequested
	panel.logPageRequested = false
	return request
}

func (panel *Panel) syncHistory() {
	rows := make([]ui.ListItem, 0, max(len(panel.snapshot.RecentCommits), len(panel.logEntries)))
	now := time.Now()
	panel.historyRead = now
	if panel.logLabel != "" {
		for _, entry := range panel.logEntries {
			rows = append(rows, historyListItem(entry.CommitSummary, now))
		}
	} else {
		for _, commit := range panel.snapshot.RecentCommits {
			rows = append(rows, historyListItem(commit, now))
		}
	}
	if len(rows) == 0 {
		label := "No commits yet"
		switch {
		case panel.logError != nil:
			label = usertext.ReasonOr(panel.logError, "Could not load history. Press Ctrl+R to refresh.")
		case panel.haveSnapshot && panel.snapshot.RepositoryRoot == "":
			label = "Select a repository to see its history."
		case panel.logLoading:
			label = "Loading history…"
		case panel.logLabel != "":
			label = "No matching commits."
		}
		rows = append(rows, ui.ListItem{ID: "empty", Label: label, Disabled: true})
		if panel.logFiltersOn > 0 && panel.logLabel != "" && !panel.logLoading && panel.logError == nil {
			rows = append(rows, ui.ListItem{ID: clearFiltersRow, Label: "Clear the filters", Command: true})
		}
	}
	if query := panel.logSearch.Value(); query != panel.historyQuery {
		panel.historyQuery = query
		panel.history.SetItems(rows)
		panel.history.Scroll().ScrollTo(0)
	} else {
		panel.history.SetItemsStable(rows)
	}
}

// historyListItem keeps the hash on one column: every short age has one width.
func historyListItem(commit gitrepo.CommitSummary, now time.Time) ui.ListItem {
	age := fmt.Sprintf("%*s", ui.ShortAgeWidth, ui.ShortAge(commit.When, now))
	return ui.ListItem{ID: commit.Hash, Label: repositoryLabel(commit.Subject), Detail: commit.ShortHash + "  " + age, Payload: commit}
}

// BranchIcon is the icon of a branch in a list: a branch on a server has the
// cloud that it has beside its commit in the log.
func BranchIcon(branch gitrepo.BranchSummary) ui.ActionIcon {
	if branch.Remote {
		return ui.CloudIcon
	}
	return ui.BranchIcon
}

func (panel *Panel) syncBranches() {
	var local, remote []ui.ListItem
	for _, branch := range panel.snapshot.Branches {
		item := ui.ListItem{ID: "branch:" + branch.Name, Label: branch.Name, Active: branch.Current, Payload: branch}
		if item.Icon = BranchIcon(branch).ForFont(panel.tokens.NerdFont()); branch.Upstream != "" {
			item.Detail = "→ " + branch.Upstream
		}
		if branch.Remote {
			remote = append(remote, item)
		} else {
			local = append(local, item)
		}
	}
	rows := make([]ui.ListItem, 0, len(local)+len(remote)+2)
	if len(local) > 0 {
		rows = append(rows, ui.ListItem{ID: "local", Label: " Local", Header: true})
		rows = append(rows, local...)
	}
	if len(remote) > 0 {
		rows = append(rows, ui.ListItem{ID: "remote", Label: " Remote", Header: true})
		rows = append(rows, remote...)
	}
	if len(rows) == 0 {
		rows = append(rows, ui.ListItem{ID: "empty", Label: "No branches", Disabled: true})
	}
	panel.branches.SetItemsStable(rows)
}

func fileCount(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

func stagedFileCount(n int) string {
	if n == 1 {
		return "1 staged file"
	}
	return fmt.Sprintf("%d staged files", n)
}

// commitLabels names each step that Commit takes and the files it takes it on.
// The short form is for a row that has no room for the full one.
func (panel *Panel) commitLabels() (full, short string) {
	if panel.allChanges {
		// Every repository: commit what is staged in each one. A check only
		// chooses files for Stage here, so the label says staged.
		files, repositories := panel.allList.stagedFiles, panel.allList.stagedRoots
		if repositories == 0 {
			return "Commit staged files", "Commit"
		}
		full, short = "Commit "+stagedFileCount(files), "Commit "+fileCount(files)
		if repositories > 1 {
			full += fmt.Sprintf(" in %d repositories", repositories)
		}
		return full, short
	}
	if panel.Amending() {
		return panel.amendLabels()
	}
	changes := panel.changeCount()
	if changes == 0 {
		return "Commit", "Commit"
	}
	// The number is the size of the commit, also when a changelist hides some
	// of the staged files.
	staged, stage, n := panel.stagedCount(), len(changePaths(panel.changesToStage())), len(panel.CommitPaths())
	files := fileCount(n)
	if n > 2 && n == changes && stage > 0 {
		files = "all " + files
	}
	short = "Commit " + files
	switch {
	case stage == 0:
		full = "Commit " + stagedFileCount(n)
	case staged == 0:
		full = "Stage and commit " + files
	default:
		full = fmt.Sprintf("Stage %d and commit %s", stage, files)
	}
	return full, short
}

// layoutCommitLabel shows the full label if the row holds it beside rest, else
// the short one, so that a long label never hides the button after it.
func (panel *Panel) layoutCommitLabel(width, rest int, buttonWidth func(string) int) {
	verb := "Commit"
	if panel.Amending() {
		verb = "Amend"
	}
	for _, label := range []string{panel.commitLabel, panel.commitShort, verb} {
		panel.commit.SetLabel(label)
		if buttonWidth(label)+rest <= width {
			return
		}
	}
}

// syncMessage follows the text of the message. Typing changes nothing else.
func (panel *Panel) syncMessage() {
	panel.commit.SetDisabled(!panel.hasCommit())
	panel.commitPush.SetDisabled(!panel.hasCommit() || panel.Amending() || panel.remoteBusy != "" || panel.snapshot.Detached || len(panel.snapshot.Remotes) == 0)
	panel.messageMissing = panel.messageMissing && !panel.hasMessage()
}

func (panel *Panel) syncCommit() {
	changes := panel.changeCount()
	full, short := panel.commitLabels()
	if changes > 0 && !panel.allChanges || panel.allChanges && panel.allList.stagedFiles > 0 {
		full, short = ui.SuccessIcon.Prefix(panel.tokens.NerdFont(), full), ui.SuccessIcon.Prefix(panel.tokens.NerdFont(), short)
	}
	if full != panel.commitLabel {
		panel.commit.SetLabel(full) // layout shortens it when the row is narrow
	}
	panel.commitLabel, panel.commitShort = full, short
	panel.syncMessage()
	if panel.writing {
		panel.generate.SetLabel("Stop")
		panel.generate.SetActionID(ActionStopGenerate)
		panel.generate.SetDisabled(false)
	} else {
		panel.generate.SetLabel("Generate")
		panel.generate.SetActionID(ActionGenerate)
		panel.generate.SetDisabled(changes == 0 || panel.busy != "" || panel.hasConflicts())
	}
	panel.edit.SetDisabled(panel.writing || panel.busy != "")
	panel.amend.SetChecked(panel.Amending())
	panel.amend.SetDisabled(panel.writing || panel.busy != "" || panel.loading && !panel.Amending())
	panel.recent.SetDisabled(panel.writing || panel.busy != "")
	panel.options.SetDisabled(panel.writing || panel.busy != "")
	panel.syncStatusButtons()
	panel.syncSelection()
}

func (panel *Panel) syncSelection() {
	n, total := panel.list.stageSelection()
	checkedStaged := len(panel.list.checked[sectionStaged])
	if panel.allChanges {
		n, total = panel.allList.stageSelection()
		checkedStaged = panel.allList.checkedIndex
	}
	panel.selectAll.SetChecked(total > 0 && n == total)
	if n > 0 && n < total {
		panel.selectAll.SetMixed()
	}
	blocked := panel.selectionBlocked()
	panel.selectAll.SetDisabled(total == 0)
	stage, _ := panel.stageChoice()
	panel.stageSelected.SetDisabled(blocked || stage == 0)
	panel.unstageSelected.SetDisabled(blocked || checkedStaged == 0)
}

// stageChoice reports how many files Stage takes: the checked ones, or every
// one that is not staged when nothing is checked.
func (panel *Panel) stageChoice() (n int, all bool) {
	checked, total := panel.list.stageSelection()
	checkedStaged := len(panel.list.checked[sectionStaged])
	if panel.allChanges {
		checked, total = panel.allList.stageSelection()
		checkedStaged = panel.allList.checkedIndex
	}
	switch {
	case checked > 0:
		n = checked
	case checkedStaged == 0:
		n = total
	}
	return n, n > 2 && n == total
}

func (panel *Panel) stageLabel() string {
	n, all := panel.stageChoice()
	switch {
	case n == 0:
		return "Stage"
	case all:
		return fmt.Sprintf("Stage all %d", n)
	}
	return fmt.Sprintf("Stage %d", n)
}

func (panel *Panel) selectionBlocked() bool {
	return panel.loading || panel.busy != "" || panel.writing || panel.statusStale
}

func (panel *Panel) syncStatusButtons() {
	snapshot := panel.snapshot
	blocked := panel.busy != "" || panel.writing
	pull := "Pull"
	if snapshot.Behind > 0 {
		pull = fmt.Sprintf("Pull ↓%d", snapshot.Behind)
	}
	panel.pull.SetLabel(pull)
	panel.pull.SetDisabled(blocked || snapshot.Upstream == "" || snapshot.Operation != "")
	push := "Push"
	switch {
	case snapshot.Upstream == "":
		push = "Publish"
	case snapshot.Ahead > 0:
		push = fmt.Sprintf("Push ↑%d", snapshot.Ahead)
	}
	panel.push.SetLabel(push)
	panel.iconActions()
	panel.push.SetDisabled(blocked || snapshot.Operation != "" || (snapshot.Upstream != "" && snapshot.Ahead == 0))
	panel.fetch.SetDisabled(blocked)
	conflicts := len(snapshot.ConflictedPaths())
	panel.resolve.SetLabel(fmt.Sprintf("Resolve %d", conflicts))
	panel.resolve.SetDisabled(blocked || conflicts == 0)
	// The status row is narrow: "Complete" or "Continue" is the whole verb;
	// the row's text already names the operation.
	panel.complete.SetLabel(strings.Fields(operationVerb(snapshot.Operation, true))[0])
	panel.complete.SetDisabled(blocked || conflicts > 0)
	panel.abort.SetDisabled(blocked)
}

// iconActions shows what moves commits, and what writes a message, as icons
// for a mouse. A finger has no tooltip and keeps the words, and so does a
// branch that its server does not have yet.
func (panel *Panel) iconActions() {
	s := &panel.snapshot
	pull, push := ui.PullIcon, ui.PushIcon
	if s.Upstream == "" {
		push = ui.ActionIcon{}
	}
	fetch, write := ui.FetchIcon, ui.WriteIcon
	if panel.writing {
		write = ui.StopIcon
	}
	if panel.finger {
		fetch, pull, push, write = ui.ActionIcon{}, ui.ActionIcon{}, ui.ActionIcon{}, ui.ActionIcon{}
	}
	panel.fetch.SetIcon(fetch, 0)
	panel.pull.SetIcon(pull, s.Behind)
	panel.push.SetIcon(push, s.Ahead)
	panel.generate.SetIcon(write, 0)
}

// operationVerb names the operation for its status (Merging) or its
// completing button (Complete merge).
func operationVerb(operation string, complete bool) string {
	names := map[string][2]string{
		gitrepo.OperationMerge:      {"Merging", "Complete merge"},
		gitrepo.OperationRebase:     {"Rebasing", "Continue rebase"},
		gitrepo.OperationCherryPick: {"Cherry-picking", "Continue cherry-pick"},
		gitrepo.OperationRevert:     {"Reverting", "Continue revert"},
	}
	name, ok := names[operation]
	if !ok {
		name = [2]string{"Operation in progress", "Continue"}
	}
	if complete {
		return name[1]
	}
	return name[0]
}

func (panel *Panel) canCommit() bool {
	return panel.hasMessage() && panel.hasCommit()
}

func (panel *Panel) hasMessage() bool { return strings.TrimSpace(panel.message.Value()) != "" }

// needsMessage reports that only the message is missing. Commit then stays
// active: a press goes to the message and says so.
func (panel *Panel) needsMessage() bool { return !panel.hasMessage() && panel.hasCommit() }

func (panel *Panel) hasCommit() bool {
	if panel.busy != "" || panel.writing {
		return false
	}
	if panel.allChanges {
		return panel.allList.stagedFiles > 0 && !panel.loading && panel.remoteBusy == ""
	}
	return (panel.changeCount() > 0 || panel.Amending()) && !panel.hasConflicts()
}

// askForMessage goes to the empty message instead of a press without effect.
func (panel *Panel) askForMessage(result ui.EventResult) ui.EventResult {
	if panel.needsMessage() {
		panel.messageMissing = true
		panel.focusID(MessageID)
		result.Invalidate |= ui.InvalidateFocus | ui.InvalidatePaint
	}
	return result
}

func (panel *Panel) hasConflicts() bool {
	for _, change := range panel.snapshot.Changes {
		if change.Area == gitrepo.AreaConflict {
			return true
		}
	}
	return false
}

// CommitRequest is what Commit would record now, if it can commit.
func (panel *Panel) CommitRequest() (CommitRequest, bool) { return panel.commitRequest() }

func (panel *Panel) commitRequest() (CommitRequest, bool) {
	if !panel.canCommit() {
		return CommitRequest{}, false
	}
	request := CommitRequest{Message: panel.message.Value(), Paths: panel.CommitPaths(), Changes: panel.changesToStage()}
	request.Stage = changePaths(request.Changes)
	request.Amend, request.Head = panel.Amending(), panel.snapshot.Head
	return request, true
}

// CommitPaths lists the files that Commit records now: the staged files and
// those it stages first.
func (panel *Panel) CommitPaths() []string {
	paths := panel.snapshot.StagedPaths() // sorted
	staged := paths
	for _, path := range changePaths(panel.changesToStage()) {
		if _, found := slices.BinarySearch(staged, path); !found {
			paths = append(paths, path)
		}
	}
	return paths
}

// changesToStage lists the changes that Commit stages first: the checked files,
// or every listed one when nothing is staged or checked. A changelist that is
// shown alone is a choice too: Commit leaves the files outside it.
func (panel *Panel) changesToStage() []gitrepo.Change {
	if panel.allChanges {
		return nil // here checks only choose files for Stage and Unstage
	}
	if panel.list.stageChecked() {
		return panel.list.checkedChanges(sectionChanges, sectionUntracked)
	}
	if panel.stagedCount() > 0 || panel.Amending() {
		return nil // an amend can change the message alone
	}
	return panel.list.changes()
}

// CheckedPaths lists the files of a repository that the person checked.
func (panel *Panel) CheckedPaths(root string) []string {
	if panel.allChanges {
		for _, set := range panel.allList.checkedSets(func(gitrepo.Change) bool { return true }) {
			if set.Root == root {
				return changePaths(set.Changes)
			}
		}
		return nil
	}
	if panel.snapshot.RepositoryRoot != root {
		return nil
	}
	return changePaths(panel.list.checkedChanges(sectionStaged, sectionChanges, sectionUntracked))
}

func changePaths(changes []gitrepo.Change) []string {
	var paths []string
	seen := make(map[string]bool, len(changes))
	for _, change := range changes {
		if !seen[change.Path] {
			seen[change.Path] = true
			paths = append(paths, change.Path)
		}
	}
	return paths
}

// noRepository reports a workspace without any repository: every tab but
// Repositories has nothing to show.
func (panel *Panel) noRepository() bool {
	return panel.haveSnapshot && panel.snapshot.RepositoryRoot == "" && panel.snapshot.Branch == "" && panel.errText == "" &&
		len(panel.repos.rows) == 0 && panel.mode != ModeRepositories && !panel.finger && !panel.allChanges
}

func (panel *Panel) emptyChangesText() (string, ui.SemanticColor) {
	switch {
	case panel.errText != "" && !panel.haveSnapshot:
		return panel.errText, ui.ColorError
	case panel.snapshot.RepositoryRoot == "" && len(panel.repos.rows) > 0:
		return "This folder is not a Git repository. Choose one on the Repositories tab.", ui.ColorMuted
	case !panel.haveSnapshot && panel.statusStale:
		return "No Git status yet.", ui.ColorMuted
	case !panel.haveSnapshot:
		return "Reading repository…", ui.ColorMuted
	case panel.snapshot.RepositoryRoot == "":
		return "This workspace is not a Git repository.", ui.ColorMuted
	}
	return "Working tree clean", ui.ColorSuccess
}

// paintEmptyList says why a list of changes has no rows. A failure is text to
// read and copy from the start of the list.
func (panel *Panel) paintEmptyList(buf *surface.CellBuffer, ox, oy int, r ui.Rect, text string, role ui.SemanticColor) {
	bg := panel.tokens.Color(ui.ColorBg)
	if role == ui.ColorError {
		for row, line := range rendering.WrapText(text, max(1, r.W-2)) {
			if row >= r.H {
				break
			}
			buf.WriteString(ox+r.X+1, oy+r.Y+row, line, panel.tokens.Color(role), bg, 0)
		}
		return
	}
	title, hint, _ := strings.Cut(text, ". ")
	state := ui.EmptyState{Title: strings.TrimSuffix(title, "."), Hint: hint}
	if role == ui.ColorSuccess {
		state.Icon = ui.SuccessIcon
	}
	state.Paint(buf, ox, oy, r, panel.tokens, bg, panel.finger)
}

// emptyAllChangesText reports why every repository shows no change.
func (panel *Panel) emptyAllChangesText() (string, ui.SemanticColor) {
	switch panel.allChangesStatus {
	case "", "No changes":
		return "Every repository is clean", ui.ColorSuccess
	}
	return panel.allChangesStatus, ui.ColorMuted
}

func (panel *Panel) Children() []ui.Component {
	if panel.Bounds().Empty() {
		return nil
	}
	children := []ui.Component{panel.tabs}
	add := func(candidates ...ui.Component) {
		for _, child := range candidates {
			if !child.Bounds().Empty() {
				children = append(children, child)
			}
		}
	}
	add(panel.formBar)
	for _, button := range panel.statusButtons() {
		add(button)
	}
	switch panel.mode {
	case ModeChanges:
		add(panel.amend, panel.messageBox, panel.writingRule, panel.commit, panel.commitPush, panel.generate, panel.edit, panel.recent, panel.options, panel.reviewAll, panel.selectAll, panel.stageSelected, panel.unstageSelected, panel.list, panel.allList, panel.splitter)
	case ModeHistory:
		add(panel.historyFilterRow()...)
		add(panel.historyBox, panel.historyBar)
		add(panel.details.children()...)
	case ModeBranches:
		add(panel.branchesBox)
	case ModeRepositories:
		if panel.sideWidth > 0 {
			add(panel.repos.filter)
		}
		add(panel.repos)
	}
	return children
}

func (panel *Panel) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// layoutPhoneCommit places the commit form for a finger from row y: the
// message as a rounded field, then Commit as the wide primary button and
// Generate and Edit sharing the next row, in the columns from x. The dock
// already puts the panel on the phone margins. It returns the row after the
// form.
func (panel *Panel) layoutPhoneCommit(ctx ui.LayoutContext, x, y, w int) int {
	gap, limit := 1, 4
	if panel.sideWidth > 0 {
		// Scroll whole targets on short screens. An extra draft line must
		// never move the primary action out of the last scroll position.
		gap = 0
		limit = min(limit, max(1, panel.Bounds().H-y-ui.PhoneTargetRows-2*phoneFieldPadY))
		y -= panel.formScroll.Offset() * ui.PhoneTargetRows
	}
	textH := panel.message.Measure(ctx, ui.Loose(w-2*phoneFieldPadX, limit)).H
	field := ui.Rect{X: x, Y: y + gap, W: w, H: textH + 2*phoneFieldPadY}
	y = field.Y + field.H + gap
	if panel.sideWidth > 0 && (panel.formScroll.Offset() > 1 || y > panel.Bounds().H) {
		field = ui.Rect{}
	}
	panel.messageBox.Layout(ctx, field)
	buttons := []*ui.Button{panel.commit}
	if !panel.allChanges {
		buttons = append(buttons, panel.generate, panel.edit)
	}
	panel.layoutCommitLabel(w, 0, ui.TouchButtonWidth)
	if panel.allChanges && panel.allList.stagedRoots > 1 && ui.TouchButtonWidth(panel.commitLabel) > w {
		label := ui.SuccessIcon.Prefix(panel.tokens.NerdFont(), "Commit "+stagedFileCount(panel.allList.stagedFiles))
		if ui.TouchButtonWidth(label) <= w {
			panel.commit.SetLabel(label)
		}
	}
	labels := make([]string, len(buttons))
	for i, button := range buttons {
		labels[i] = button.Label()
	}
	// Commit leads on its own row; the helpers share the row below it.
	if panel.sideWidth > 0 && y+ui.PhoneTargetRows > panel.Bounds().H {
		return y
	}
	panel.commit.Layout(ctx, ui.Rect{X: x, Y: y, W: w, H: ui.PhoneTargetRows})
	y += ui.PhoneTargetRows + gap
	if len(buttons) > 1 && (panel.sideWidth == 0 || y+ui.TouchButtonsHeight(w, labels[1:]) <= panel.Bounds().H) {
		for i, r := range ui.TouchButtonRects(w, labels[1:]) {
			buttons[i+1].Layout(ctx, ui.Rect{X: x + r.X, Y: y + r.Y, W: r.W, H: r.H})
		}
		y += ui.TouchButtonsHeight(w, labels[1:]) + 1
	}
	return y
}

// PhoneMenu implements ui.PhoneMenu: the commands of the shown tab that are
// not part of its content.
func (panel *Panel) PhoneMenu() []ui.ActionBarButton {
	if panel.ChangesVisible() && panel.allChanges {
		items := []ui.ActionBarButton{{Label: panel.edit.Label(), Action: ActionEditMessage, Enabled: !panel.edit.Disabled()}}
		if panel.allList.stageableFiles > 0 && panel.selectAll.Bounds().Empty() && panel.allList.checkedWorking != panel.allList.stageableFiles {
			items = append(items, ui.ActionBarButton{Label: "Select all", Action: actionToggleChecks, Enabled: true})
		}
		if panel.AnyChecked() {
			if panel.allList.checkedWorking > 0 && panel.stageSelected.Bounds().Empty() {
				items = append(items, ui.ActionBarButton{Label: panel.stageLabel(), Action: actionStageChecked, Enabled: !panel.stageSelected.Disabled()})
			}
			if panel.allList.checkedIndex > 0 && panel.unstageSelected.Bounds().Empty() {
				items = append(items, ui.ActionBarButton{Label: panel.unstageSelected.Label(), Action: actionUnstageChecked, Enabled: !panel.unstageSelected.Disabled()})
			}
			items = append(items, ui.ActionBarButton{Label: "Clear selection", Action: actionClearChecks, Enabled: true})
		}
		return items
	}
	if panel.sideWidth > 0 && panel.ChangesVisible() && panel.generate.Bounds().Empty() {
		action := ActionGenerate
		if panel.writing {
			action = ActionStopGenerate
		}
		return []ui.ActionBarButton{
			{Label: panel.generate.Label(), Action: action, Enabled: !panel.generate.Disabled()},
			{Label: panel.edit.Label(), Action: ActionEditMessage, Enabled: !panel.edit.Disabled()},
		}
	}
	if panel.mode != ModeRepositories {
		return nil
	}
	return []ui.ActionBarButton{
		{Label: panel.repos.open.Label(), Action: ActionOpenRepositoryPath, Enabled: !panel.repos.open.Disabled()},
		{Label: panel.repos.actions.Label(), Action: ActionRepositoryActions, Enabled: !panel.repos.actions.Disabled()},
	}
}

// phoneFormCols is the commit form's width beside the changed files on a
// phone on its side.
const phoneFormCols = 38

func (panel *Panel) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	panel.SetBounds(bounds)
	width, height := bounds.W, bounds.H
	if panel.finger != ctx.Touch {
		panel.finger = ctx.Touch
		panel.iconActions()
	}
	hide := func(components ...ui.Component) {
		for _, component := range components {
			component.Layout(ctx, ui.Rect{})
		}
	}
	hide(panel.writingRule, panel.commit, panel.commitPush, panel.recent, panel.options, panel.amend, panel.generate, panel.edit, panel.reviewAll, panel.fetch, panel.pull, panel.push, panel.stop, panel.resolve, panel.abort, panel.complete, panel.splitter, panel.branchesBox)
	hide(panel.scope)
	hide(panel.historyFilterRow()...)
	hide(panel.selectAll, panel.stageSelected, panel.unstageSelected)
	top := min(ui.StripHeight, height)
	panel.wide = !ctx.Phone() && width >= minChangesWidth+panel.split.DividerSize()+minCommitWidth && height-top >= 4
	if !panel.ChangesVisible() || !panel.allChanges {
		hide(panel.allList)
	}
	if !panel.ChangesVisible() {
		hide(panel.messageBox)
	}
	if !panel.ChangesVisible() || panel.allChanges {
		hide(panel.list)
	}
	if !panel.HistoryVisible() {
		hide(panel.historyBox, panel.historyBar)
		panel.details.hide(ctx)
	}
	if panel.mode != ModeRepositories {
		hide(panel.repos)
	}
	panel.tabs.SetRuleBleed(ctx.DockRule(width))
	panel.tabs.Layout(ctx, ui.Rect{W: max(0, width-panel.dockHeaderInset), H: min(ui.StripHeight, height)})
	// The text below the tabs starts on their column. The rows of the lists
	// have a blank column before their text, which stands in the margin.
	margin := 0
	if !ctx.Phone() && ctx.DockInset > 0 {
		margin = 1
	}
	panel.margin = margin
	width += margin
	bodyH := max(0, height-top)
	panel.staleRow, panel.stagedNote = ui.Rect{}, ui.Rect{}
	if panel.noRepository() {
		hide(panel.formBar, panel.messageBox, panel.list, panel.historyBox, panel.historyBar)
		panel.details.hide(ctx)
		panel.statusRow, panel.selectionRow, panel.sideWidth = ui.Rect{}, ui.Rect{}, 0
		return
	}
	panel.messageBox.roomy = false
	if panel.statusStale && bodyH > 0 && (!panel.ChangesVisible() || !panel.allChanges) {
		panel.staleRow = ui.Rect{X: 1 - margin, Y: top, W: max(0, width-2), H: 1}
		top++
		bodyH--
	}
	contentX := -margin
	leftW := width
	panel.sideWidth = 0
	if ctx.Phone() && !ui.CompactWidth(width) && panel.mode != ModeBranches {
		panel.sideWidth = min(phoneFormCols, width/2)
	}
	side := panel.sideWidth > 0
	splitPhone := side && (panel.ChangesVisible() || bodyH < 2*ui.PhoneTargetRows)
	controls := 0
	if splitPhone {
		controls = 2 // branch and search when only one target fits
		if panel.ChangesVisible() {
			controls = 3 // branch, message and Commit
		}
	}
	slots := max(1, bodyH/ui.PhoneTargetRows)
	offset := panel.formScroll.Offset()
	if slots == 1 && panel.formScroll.Viewport() > 1 && panel.focusedIndex([]ui.ComponentID{MessageID, HistorySearchID, RepositoryFilterID}) >= 0 {
		offset = 1 // keep the field that opened the keyboard on screen
	}
	ui.SyncScrollModel(&panel.formScroll, controls, slots, offset)
	panel.formBar.LayoutRightIf(ctx, ui.Rect{Y: top, W: panel.sideWidth, H: bodyH}, 0, panel.formScroll.MaxOffset() > 0)
	// Row one of the body is the repository status line in every mode. Beside
	// the files it leads the commit half.
	status, pane := ui.Rect{X: contentX, W: leftW}, ui.Rect{}
	if panel.commitPane() {
		var files ui.Rect
		files, pane = panel.splitter.LayoutSplit(ctx, ui.Rect{X: contentX, Y: top, W: width, H: bodyH})
		leftW, status = files.W, pane
	}
	branchW := historyBranchWidth
	for _, button := range panel.repositoryStatusButtons() {
		branchW += button.Measure(ctx, ui.Loose(30, 1)).W + 1
	}
	historyRow := panel.HistoryVisible() && !ctx.Phone() && width >= minWideHistory && panel.historyFiltersWidth(ctx)+branchW <= width
	if historyRow {
		// The filters and the branch share the first row of a wide log.
		used := panel.layoutHistoryFilters(ctx, ui.Rect{X: contentX + 1, Y: top, W: width - branchW, H: min(1, bodyH)}, 40) + 3
		status.X += used
		status.W -= used
	}
	panel.statusRow = ui.Rect{X: status.X + 1, Y: top, W: max(0, actionEnd(status.W)-1), H: min(1, bodyH)}
	formTop := top - panel.formScroll.Offset()*ui.PhoneTargetRows
	buttonsY, buttonH, statusRows := top, 1, panel.statusRow.H
	if ctx.Phone() && !side {
		// A phone starts the status a blank row below the tabs, on the
		// margin the dock gives the panel. Its buttons are as high as a
		// finger needs, with the branch on their middle row.
		buttonsY, statusRows = top+1, min(2, bodyH)
		row := top + 1
		if bodyH >= 4*ui.PhoneTargetRows {
			buttonH, statusRows = ui.PhoneTargetRows, 1+ui.PhoneTargetRows
			row += ui.PhoneTargetRows / 2
		}
		panel.statusRow = ui.Rect{Y: min(row, height), W: leftW, H: min(1, max(0, bodyH-1))}
	}
	if side {
		buttonsY, buttonH, statusRows = formTop, ui.PhoneTargetRows, min(bodyH, ui.PhoneTargetRows)
		panel.statusRow = ui.Rect{Y: formTop + 1, W: panel.sideWidth, H: 1}
		if formTop < top || bodyH < ui.PhoneTargetRows {
			panel.statusRow = ui.Rect{}
		}
	}
	panel.selectionRow, panel.statusRow = panel.selectionHeader().Split(panel.statusRow, 14)
	if panel.selectionRow.W > 0 { // the count and the branch are two things
		panel.statusRow.X += 2
		panel.statusRow.W -= 2
	}
	if panel.statusRow.H > 0 {
		// Status buttons sit at the right end of the row; the identity text
		// keeps at least a short branch name, so a narrow panel drops buttons
		// from the left of the group first.
		end := panel.statusRow.X + panel.statusRow.W
		minText := 12
		if panel.HistoryVisible() {
			// Long branch names must not push the comparison off a small screen.
			ahead, behind := trackingCounts(panel.snapshot)
			minText = max(minText, rendering.VisibleWidth(ahead+behind)+5)
			if panel.snapshot.Upstream == "" {
				minText = max(minText, 16)
			}
		}
		if problem, _ := panel.statusProblem(); problem != "" {
			minText = max(minText, rendering.VisibleWidth(wholeSentences(problem, 0)))
		}
		buttons := panel.statusButtons()
		// Reserve the scope switch first, even if a long sync error needs space.
		if len(buttons) > 0 && buttons[0] == panel.scope {
			w := panel.scope.Measure(ctx, ui.Loose(panel.statusRow.W, 1)).W
			if w > 0 && end-w >= panel.statusRow.X {
				end -= w
				panel.scope.Layout(ctx, ui.Rect{X: end, Y: buttonsY, W: w, H: buttonH})
				end--
			}
			buttons = buttons[1:]
		}
		for _, button := range slices.Backward(buttons) {
			w := button.Measure(ctx, ui.Loose(30, 1)).W
			if end-w-1 < panel.statusRow.X+minText {
				break
			}
			end -= w
			button.Layout(ctx, ui.Rect{X: end, Y: buttonsY, W: w, H: buttonH})
			end--
		}
		panel.statusRow.W = max(0, end-panel.statusRow.X)
	}
	y := top + statusRows
	var search ui.Rect
	if side {
		x := panel.sideWidth + 2*ui.PhoneMargin
		if splitPhone {
			contentX, leftW, y = x, width-x, top
			if panel.ChangesVisible() {
				panel.layoutPhoneCommit(ctx, 0, top+ui.PhoneTargetRows, panel.sideWidth)
			} else if formTop < top && bodyH >= ui.PhoneTargetRows {
				search = ui.Rect{Y: top, W: panel.sideWidth, H: ui.PhoneTargetRows}
			}
		} else {
			search = ui.Rect{X: x, Y: top, W: width - x, H: ui.PhoneTargetRows}
		}
	}
	switch {
	case panel.ChangesVisible():
		// Every repository uses the same message, buttons and selection
		// bar as one repository; only the list and its actions differ.
		inner := ui.Rect{X: contentX + 1, W: max(0, actionEnd(leftW)-1)}
		// A phone's dock already puts the panel on the phone margins.
		selectionX, selectionW := inner.X, inner.W
		if ctx.Phone() {
			selectionX, selectionW = contentX, leftW
		}
		selection, selectionRows := panel.selectionLayout(ctx, selectionW)
		// Blank rows set the branch, the commit and the files apart. They go
		// first when the panel is short.
		spare := bodyH - 9 - selectionRows
		if panel.commitPane() {
			panel.layoutCommitPane(ctx, pane)
			y, spare = top, 0
		}
		if !ctx.Phone() && spare >= 5 {
			y++
		}
		minimum := 6 + selectionRows
		if panel.allChanges {
			minimum = 4 + selectionRows // status, message, commit and one change
		}
		if panel.commitPane() {
			// layoutCommitPane placed the form beside the files.
		} else if !side && ctx.Phone() && bodyH >= minimum+6 && width > 12 {
			y = panel.layoutPhoneCommit(ctx, 0, y, width)
		} else if !side && bodyH >= minimum && inner.W > 0 {
			// Leave room for the status, actions and at least three list
			// rows. Grow the editor for actual text, not for unused space.
			room := max(1, bodyH-5-selectionRows)
			ruleH := 0
			if panel.writing && room > 1 {
				ruleH = 1
			}
			if !ctx.Phone() && spare >= 4 {
				room-- // a blank row below the message
			}
			textH := panel.message.Measure(ctx, ui.Loose(inner.W, min(3, room-ruleH))).H
			panel.messageBox.Layout(ctx, ui.Rect{X: inner.X, Y: y, W: inner.W, H: textH})
			y += textH
			if ruleH != 0 {
				panel.writingRule.Layout(ctx, ui.Rect{X: inner.X, Y: y, W: inner.W, H: ruleH})
				y += ruleH
			}
			if !ctx.Phone() && spare >= 4 {
				y++
			}
			x := inner.X
			buttons := []*ui.Button{panel.commit, panel.generate, panel.edit}
			if panel.allChanges {
				// Grouped Changes edits the shared draft in the app menu.
				buttons = buttons[:1]
			}
			rest := 0
			if len(buttons) > 1 {
				rest = 1 + buttons[1].Measure(ctx, ui.Loose(inner.W, 1)).W
			}
			panel.layoutCommitLabel(inner.W, rest, ui.ButtonWidth)
			for _, button := range buttons {
				w := button.Measure(ctx, ui.Loose(inner.W, 1)).W
				if x+w > inner.X+inner.W {
					break
				}
				button.Layout(ctx, ui.Rect{X: x, Y: y, W: w, H: 1})
				x += w + 1
			}
			y++
			if !ctx.Phone() && spare >= 3 {
				y++
			}
		} else if !side {
			hide(panel.messageBox)
		}
		if height-y > selectionRows && (!ctx.Phone() || !panel.allChanges || height-y-selectionRows >= ui.PhoneTargetRows) {
			for _, item := range selection {
				r := item.rect
				r.X += selectionX
				r.Y += y
				item.control.Layout(ctx, r)
			}
			if !ctx.Phone() && panel.allStaged() {
				panel.stagedNote = ui.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
				if review := panel.reviewAll.Bounds(); !review.Empty() {
					panel.stagedNote.W = review.X - inner.X - 1
				}
			}
			y += selectionRows
		}
		if panel.allChanges {
			panel.allList.Layout(ctx, ui.Rect{X: contentX, Y: y, W: leftW, H: max(0, height-y)})
			break
		}
		panel.list.Layout(ctx, ui.Rect{X: contentX, Y: y, W: leftW, H: max(0, height-y)})
	case panel.mode == ModeBranches:
		if !ctx.Phone() && height-y >= 8 {
			y++ // the branch on show and the list are two things
		}
		panel.branchesBox.Layout(ctx, ui.Rect{X: contentX, Y: y, W: width, H: max(0, height-y)})
	case panel.mode == ModeRepositories:
		panel.repos.Layout(ctx, ui.Rect{X: contentX, Y: y, W: leftW, H: max(0, height-y)})
		if side {
			panel.repos.filter.Layout(ctx, search)
		}
	}
	if panel.HistoryVisible() {
		if historyRow {
			y = top
		}
		panel.layoutHistory(ctx, ui.Rect{X: contentX, Y: y, W: leftW, H: max(0, height-y)}, search, historyRow)
	}
}

// walkHistory goes from a commit to its child with Left and to its parent with
// Right, as the graph runs from the newest commit down.
func (panel *Panel) walkHistory(key tea.KeyPressMsg) bool {
	commit, ok := panel.SelectedCommit()
	if !ok || key.Mod != 0 || key.Code != tea.KeyLeft && key.Code != tea.KeyRight {
		return false
	}
	child, parent := panel.CommitNeighbours(commit.Hash)
	if key.Code == tea.KeyLeft {
		panel.SelectCommit(child)
	} else {
		panel.SelectCommit(parent)
	}
	return true
}

// layoutHistory is the same log and filter at either width. filtersPlaced says
// that the first row of area already has the filters.
func (panel *Panel) layoutHistory(ctx ui.LayoutContext, area, search ui.Rect, filtersPlaced bool) {
	contentX, y, leftW, height := area.X, area.Y, area.W, area.Y+area.H
	listW := max(0, leftW-ui.ScrollbarWidth)
	if panel.sideWidth > 0 {
		ui.LayoutSearchRow(ctx, search, panel.logSearch, panel.logFilters)
	} else if ctx.Phone() {
		ui.LayoutSearchRow(ctx, ui.Rect{Y: y + 1, W: leftW, H: ui.PhoneTargetRows}, panel.logSearch, panel.logFilters)
		y += 1 + ui.PhoneTargetRows + ui.PhoneSearchGap(height-y)
	} else if height-y >= 2 && listW >= 8 {
		if !filtersPlaced {
			panel.layoutHistoryFilters(ctx, ui.Rect{X: contentX + 1, Y: y, W: leftW - 1, H: 1}, leftW) // the last chevron stands above the ages
		}
		y++
		if height-y >= 8 {
			y++ // the search stands clear of the first commit
		}
	}
	listH := max(0, height-y)
	log := panel.details.layout(ctx, ui.Rect{X: contentX, Y: y, W: leftW, H: listH})
	leftW = log.W
	// Beside its files a commit only has to be selected. Enter, or a click on
	// the selected one, opens all of them.
	panel.historyBox.singleClick = !panel.details.shown
	barW := 0
	if panel.historyBar.NeededForViewport(listH) {
		barW = ui.ScrollbarWidth
	}
	boxW := max(0, leftW-barW)
	if ctx.Phone() {
		boxW = leftW // the scroll position stands on the margin
	}
	panel.history.SetInlineTouchDetail(panel.sideWidth > 0)
	panel.historyBox.Layout(ctx, ui.Rect{X: contentX, Y: y, W: boxW, H: listH})
	if panel.sideWidth > 0 && panel.history.Scroll().MaxOffset() > 0 {
		barW = ui.ScrollbarWidth
	}
	panel.historyBar.Layout(ctx, ui.Rect{X: contentX + leftW - barW, Y: y, W: barW, H: listH})
}

func (panel *Panel) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	panel.beginGraphPaint()
	bounds := panel.Bounds()
	tokens := panel.tokens
	bg := tokens.Color(ui.ColorBg)
	ui.FillRect(buf, originX, originY, ui.Rect{X: bounds.X - panel.margin, Y: bounds.Y, W: bounds.W + panel.margin, H: bounds.H}, cell.BlankCell(bg))
	x, y := originX+bounds.X, originY+bounds.Y
	if panel.noRepository() {
		body := bounds
		body.Y, body.H = body.Y+ui.StripHeight, max(0, body.H-ui.StripHeight)
		ui.EmptyState{Icon: ui.BranchIcon, Title: "This folder is not a Git repository", Hint: "Open or create one on the Repositories tab."}.Paint(buf, originX, originY, body, tokens, bg, false)
		return
	}
	panel.writingRule.SetFrame(ctx.Frame)
	if row := panel.staleRow; !row.Empty() {
		const state = "Git status is not up to date."
		const full = state + " Press Ctrl+R to refresh."
		text := state
		if rendering.VisibleWidth(full) <= row.W {
			text = full
		}
		buf.WriteString(x+row.X, y+row.Y, rendering.TruncateVisual(text, row.W, "…"), tokens.Color(ui.ColorWarning), bg, 0)
	}
	if row := panel.stagedNote; !row.Empty() && panel.allStaged() {
		buf.WriteString(x+row.X, y+row.Y, rendering.TruncateVisual("All files are staged", row.W, "…"), tokens.Color(ui.ColorMuted), bg, 0)
	}
	panel.selectionHeader().Paint(buf, x, y, panel.selectionRow, tokens)
	panel.details.paint(buf, x, y)
	panel.paintStatus(buf, x, y)
}

func trackingCounts(s gitrepo.Snapshot) (ahead, behind string) {
	if s.Ahead > 0 {
		ahead = fmt.Sprintf("  ↑%d", s.Ahead)
	}
	if s.Behind > 0 {
		behind = fmt.Sprintf("  ↓%d", s.Behind)
	}
	return ahead, behind
}

// paintStatus draws branch identity and tracking, or the running operation.
func (panel *Panel) paintStatus(buf *surface.CellBuffer, x, y int) {
	row := panel.statusRow
	if row.Empty() {
		return
	}
	tokens := panel.tokens
	bg := tokens.Color(ui.ColorBg)
	col := x + row.X
	end := col + row.W
	write := func(text string, role ui.SemanticColor, attr cell.Attrs) {
		if col >= end || text == "" {
			return
		}
		text = rendering.TruncateVisual(text, end-col, "…")
		buf.WriteString(col, y+row.Y, text, tokens.Color(role), bg, attr)
		col += rendering.VisibleWidth(text)
	}
	// optional segments are shown whole or not at all: a lone "…" where the
	// upstream name was reads as an error.
	optional := func(text string, role ui.SemanticColor) bool {
		if rendering.VisibleWidth(text) > end-col {
			return false
		}
		write(text, role, 0)
		return true
	}
	if problem, role := panel.statusProblem(); problem != "" {
		write(wholeSentences(problem, end-col), role, 0)
		return
	}
	if panel.ChangesVisible() && panel.allChanges {
		write(panel.allChangesStatus, ui.ColorMuted, 0)
		return
	}
	branch := panel.snapshot.Branch
	ahead, behind := trackingCounts(panel.snapshot)
	var tracking string
	if (panel.HistoryVisible() || panel.commitPane()) && !panel.statusStale && panel.snapshot.Head != "" {
		switch {
		case panel.snapshot.Detached:
			tracking = "Detached"
		case panel.snapshot.Upstream == "":
			tracking = "No upstream"
		case panel.trackingTip == "" && ahead+behind == "":
			tracking = "Not fetched"
		case panel.trackingTip == panel.snapshot.Head && ahead+behind == "":
			tracking = "Synced"
		}
	}
	reserve := rendering.VisibleWidth(ahead + behind)
	if tracking != "" && rendering.VisibleWidth(tracking)+5 <= end-col {
		reserve += rendering.VisibleWidth(tracking) + 2
	}
	noRepository := panel.haveSnapshot && panel.snapshot.RepositoryRoot == "" && branch == ""
	if branch == "" {
		branch = "—"
	}
	switch {
	case noRepository:
		// A folder that is not a repository has no branch to show.
		write("No repository open", ui.ColorMuted, 0)
	default:
		// With more than one repository, the row names the one every tab shows.
		if label := panel.repos.label(panel.snapshot.RepositoryRoot); label != "" && rendering.VisibleWidth(label)+3+rendering.VisibleWidth(branch)+reserve <= end-col {
			write(label, ui.ColorFg, cell.AttrBold)
			write("  ", ui.ColorMuted, 0)
		}
		write(ui.IconText(gitdiff.BranchIcon(panelchrome.NerdFont(panel.th)), ""), ui.ColorMuted, 0)
		write(rendering.TruncateVisual(branch, max(1, end-col-reserve), "…"), ui.ColorFg, cell.AttrBold)
	}
	write(ahead, ui.ColorSuccess, 0)
	write(behind, ui.ColorWarning, 0)
	if tracking != "" && panel.remoteBusy == "" && panel.snapshot.Operation == "" && panel.busy == "" && !panel.loading {
		role := ui.ColorMuted
		if tracking == "Synced" {
			role = ui.ColorSuccess
		}
		optional("  "+tracking, role)
	}
	switch {
	case panel.remoteBusy != "":
		write("  · "+panel.remoteBusy+"…", ui.ColorMuted, 0)
	case panel.HistoryVisible() && panel.logLoading && len(panel.logEntries) > 0:
		write("  · Loading older commits…", ui.ColorMuted, 0)
	case panel.snapshot.Operation != "":
		label := "  " + ui.IconText(ui.WarningIcon.ForFont(panel.tokens.NerdFont()), operationVerb(panel.snapshot.Operation, false))
		if detail := panel.snapshot.OperationDetail; detail != "" {
			label += " · " + detail
		}
		if conflicts := len(panel.snapshot.ConflictedPaths()); conflicts > 0 {
			label += fmt.Sprintf(" · %d conflicted", conflicts)
		} else {
			label += " · conflicts resolved"
		}
		// The full description, else just the operation, else nothing: the
		// buttons beside it already say what to do.
		if !optional(label, ui.ColorWarning) {
			optional("  "+ui.IconText(ui.WarningIcon.ForFont(panel.tokens.NerdFont()), operationVerb(panel.snapshot.Operation, false)), ui.ColorWarning)
		}
	case panel.writing:
		write("  · Errand is writing…", ui.ColorMuted, 0)
	case panel.busy != "":
		write("  · "+panel.busy+"…", ui.ColorMuted, 0)
	case panel.loading:
		write("  · refreshing…", ui.ColorMuted, 0)
	case panel.ChangesVisible() && panel.changelist != "":
		// Files outside it are hidden, so the row says so.
		write("  · Only "+panel.changelist, ui.ColorWarning, 0)
	case panel.snapshot.Upstream != "":
		optional("  → "+panel.snapshot.Upstream, ui.ColorMuted)
	}
}

// statusProblem is what needs the person before the branch does. It takes the
// room of the buttons beside it.
func (panel *Panel) statusProblem() (string, ui.SemanticColor) {
	failed := ui.IconText(ui.ErrorIcon.ForFont(panel.tokens.NerdFont()), "")
	switch changes := panel.ChangesVisible(); {
	case panel.errText != "":
		return failed + panel.errText, ui.ColorError
	case panel.remoteErr != "":
		return failed + panel.remoteErr, ui.ColorError
	case changes && panel.messageMissing:
		return ui.IconText(ui.WarningIcon.ForFont(panel.tokens.NerdFont()), "Write a commit message first"), ui.ColorWarning
	case changes && !panel.allChanges && panel.prepareError != "":
		return failed + panel.prepareError, ui.ColorError
	case panel.HistoryVisible() && panel.logError != nil && len(panel.logEntries) > 0:
		return "Could not load older commits. Scroll down to retry.", ui.ColorWarning
	}
	return "", ui.ColorFg
}

// wholeSentences keeps the sentences that fit in width, and always the first
// one: a cut sentence reads as broken text. The notification has the rest.
func wholeSentences(text string, width int) string {
	for rendering.VisibleWidth(text) > width {
		end := strings.LastIndex(text[:len(text)-1], ". ")
		if end < 0 {
			break
		}
		text = text[:end+1]
	}
	return text
}

func (panel *Panel) selectionHeader() ui.SelectionHeader {
	if panel.HistoryVisible() {
		return panel.history.SelectionHeader()
	}
	switch panel.mode {
	case ModeBranches:
		return panel.branches.SelectionHeader()
	case ModeRepositories:
		return panel.repos.list.SelectionHeader()
	}
	return ui.SelectionHeader{}
}

// Handle owns the panel's keyboard shortcuts and selection clicks; children handle the rest.
func (panel *Panel) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.WheelDelta() != 0 && panel.formScroll.MaxOffset() > 0 && ctx.LocalX < panel.sideWidth {
		panel.formScroll.ScrollBy(panel.formWheel.Items(evt, ui.PhoneTargetRows))
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout}
	}
	if evt.Kind == ui.EventMouseClick {
		return panel.selectionHeader().Handle(ctx, evt, panel.selectionRow)
	}
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	switch evt.Key.String() {
	case "alt+a":
		if panel.ChangesVisible() && (panel.allChanges || len(panel.repos.rows) > 1) {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionToggleChangesScope}}
		}
		if panel.mode == ModeRepositories {
			root, _ := panel.SelectedRepository()
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionRepositoryActions, Payload: root}}
		}
		fallthrough
	case "shift+f10":
		if panel.HistoryVisible() {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionLogCommitActions}}
		}
	case "alt+f":
		if panel.HistoryVisible() {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionLogFilters}}
		}
	case "alt+r":
		panel.SetMode(ModeRepositories)
		panel.focusID(RepositoryFilterID)
		return ui.EventResult{Handled: true, Action: panel.modeAction(), Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
	case "/":
		if panel.HistoryVisible() && !panel.logSearch.Bounds().Empty() {
			panel.focusID(HistorySearchID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if panel.mode == ModeRepositories {
			panel.focusID(RepositoryFilterID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	case "ctrl+r":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionRefresh}}
	case "tab":
		panel.cycleFocus(1)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "shift+tab":
		panel.cycleFocus(-1)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "c":
		if panel.ChangesVisible() && !panel.messageBox.Bounds().Empty() {
			panel.focusID(MessageID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	case "1", "2", "3", "4":
		panel.SetMode(modes[evt.Key.String()[0]-'1'])
		panel.focusID(panel.PreferredFocus())
		return ui.EventResult{Handled: true, Action: panel.modeAction(), Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

func (panel *Panel) modeAction() *ui.Action {
	return &ui.Action{ID: ActionLogEnter}
}

// cycleFocus walks the panel's interactive regions in reading order.
func (panel *Panel) cycleFocus(direction int) {
	var order []ui.ComponentID
	add := func(controls ...ui.Component) {
		for _, control := range controls {
			if !control.Bounds().Empty() {
				order = append(order, control.ID())
			}
		}
	}
	add(panel.tabs)
	switch panel.mode {
	case ModeChanges:
		form := []ui.Component{panel.scope, panel.amend, panel.messageBox, panel.commit, panel.commitPush, panel.generate, panel.edit, panel.recent, panel.options}
		files := []ui.Component{panel.selectAll, panel.stageSelected, panel.unstageSelected, panel.reviewAll, panel.list, panel.allList}
		if panel.commitPane() {
			form, files = files, form // the files stand first
		}
		add(form...)
		add(files...)
	case ModeHistory:
		add(panel.historyFilterRow()...)
		add(panel.historyBox, panel.details.box, panel.details.note.Reader().TextArea())
	case ModeRepositories:
		order = panel.repos.appendFocusOrder(order)
	default:
		add(panel.branchesBox)
	}
	if len(order) == 0 {
		return
	}
	current := panel.focusedIndex(order)
	if current < 0 && direction < 0 {
		current = 0
	}
	next := (current + direction + len(order)) % len(order)
	panel.focusID(order[next])
}

func (panel *Panel) focusedIndex(order []ui.ComponentID) int {
	if panel.focusedID == nil {
		return -1
	}
	focused := panel.focusedID()
	for index, id := range order {
		if id == focused {
			return index
		}
	}
	return -1
}

func (panel *Panel) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	switch action.ID {
	case "tabs.activate":
		mode, _ := action.Payload.(string)
		panel.SetMode(Mode(mode))
		result.Action = panel.modeAction()
		return result
	case "tabs.enter":
		panel.focusID(panel.PreferredFocus())
		result.Invalidate |= ui.InvalidateFocus
		return result
	case actionClearChecks:
		panel.ClearChecks()
		return result
	case actionToggleChecks:
		switch {
		case panel.ChangesVisible() && panel.allChanges:
			checked, total := panel.allList.stageSelection()
			panel.allList.setStageSelection(checked != total)
		case panel.ChangesVisible():
			checked, total := panel.list.stageSelection()
			panel.list.setStageSelection(checked != total)
		}
		// A phone shows the selection actions only while files are checked.
		result.Invalidate = ui.InvalidatePaint | ui.InvalidateLayout
		return result
	case actionStageChecked, actionUnstageChecked:
		if !panel.ChangesVisible() || panel.selectionBlocked() {
			return result
		}
		if panel.allChanges {
			id, keep := ActionStageRepositories, stageable
			if action.ID == actionUnstageChecked {
				id, keep = ActionUnstageRepositories, func(change gitrepo.Change) bool { return change.Area == gitrepo.AreaStaged }
			}
			sets := panel.allList.checkedSets(keep)
			if len(sets) == 0 && id == ActionStageRepositories && panel.allList.checkedIndex == 0 {
				sets = panel.allList.stageableSets()
			}
			if len(sets) != 0 {
				result.Action = &ui.Action{ID: id, Payload: sets}
			}
			return result
		}
		id, sections := ActionStage, []section{sectionChanges, sectionUntracked}
		if action.ID == actionUnstageChecked {
			id, sections = ActionUnstage, []section{sectionStaged}
		}
		changes := panel.list.checkedChanges(sections...)
		if len(changes) == 0 && id == ActionStage && len(panel.list.checked[sectionStaged]) == 0 {
			changes = slices.Concat(panel.list.groups[sectionChanges], panel.list.groups[sectionUntracked])
		}
		if len(changes) != 0 {
			result.Action = &ui.Action{ID: id, Payload: changes}
		}
		return result
	case actionBranchSelect:
		return result
	case actionRepositoryActivate:
		root, ok := panel.SelectedRepository()
		if item, clicked := action.Payload.(ui.ListItem); clicked {
			root, ok = item.ID, !item.Disabled && item.ID != ""
		}
		switch {
		case !ok:
			result.Invalidate = ui.InvalidatePaint
		case root == panel.snapshot.RepositoryRoot:
			// The open repository: show its changes.
			panel.SetAllRepositoryChanges(false)
			panel.SetMode(ModeChanges)
			panel.focusID(panel.PreferredFocus())
			result.Action = panel.modeAction()
			result.Invalidate |= ui.InvalidateFocus
		default:
			result.Action = &ui.Action{ID: ActionSelectRepository, Payload: root}
			result.Invalidate = ui.InvalidatePaint
		}
		return result
	case ActionOpenRepositoryChange:
		if target, ok := action.Payload.(RepositoryChange); ok && panel.allChanges && panel.ChangesVisible() {
			result.Action = &ui.Action{ID: action.ID, Payload: target}
		}
		return result
	case ActionToggleChangesScope:
		result.Action = &action
		return result
	case ActionOpenRepositoryPath:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: action.ID}}
	case ActionRepositoryActions:
		root, _ := panel.SelectedRepository()
		if _, ok := action.Payload.(ui.ListItem); ok {
			return ui.EventResult{Handled: true, Action: &action}
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: action.ID, Payload: root}}
	case ui.ActionSplitResize:
		if resize, ok := action.Payload.(ui.SplitResize); ok && (resize.ID == DividerID || resize.ID == CommitDividerID || resize.ID == commitRuleID) {
			return result
		}
		return ui.EventResult{Action: &action}
	case ActionGenerate:
		if panel.allChanges || panel.writing || panel.changeCount() == 0 {
			return result
		}
		result.Action = &ui.Action{ID: ActionGenerate, Payload: GenerateRequest{Stage: changePaths(panel.changesToStage())}}
		return result
	case ActionStopGenerate:
		result.Action = &ui.Action{ID: ActionStopGenerate}
		return result
	case ActionCommit:
		if panel.allChanges {
			if !panel.canCommit() {
				return panel.askForMessage(result)
			}
			result.Action = &ui.Action{ID: ActionCommitRepositories, Payload: panel.message.Value()}
			return result
		}
		request, ok := panel.commitRequest()
		if !ok {
			return panel.askForMessage(result)
		}
		panel.busy = "Committing"
		panel.syncCommit()
		result.Action = &ui.Action{ID: ActionCommit, Payload: request}
		return result
	case ActionAmend:
		if panel.Amending() {
			panel.EndAmend()
			return result
		}
		panel.syncCommit() // the check mark waits for the message
		result.Action = &ui.Action{ID: ActionAmend}
		return result
	case ActionCommitPush:
		if !panel.canCommit() {
			return panel.askForMessage(result)
		}
		result.Action = &ui.Action{ID: ActionCommitPush}
		return result
	case ActionReview:
		key, _ := action.Payload.(string)
		result.Action = &ui.Action{ID: ActionReview, Payload: key}
		return result
	}
	if action.ID == ActionCommitDetailsMenu {
		result.Action = &ui.Action{ID: action.ID, Payload: panel.details.commit}
		return result
	}
	if next, handled := panel.details.handle(action); handled {
		result.Action = next
		return result
	}
	if action.ID == ActionOpenCommit {
		if row, ok := panel.history.Selected(); ok {
			if row.ID == clearFiltersRow {
				result.Action = &ui.Action{ID: ActionHistoryFiltersClear}
			}
			if commit, ok := row.Payload.(gitrepo.CommitSummary); ok {
				result.Action = &ui.Action{ID: ActionOpenCommit, Payload: commit}
			}
		}
		return result
	}
	if action.ID == ActionCheckout || action.ID == ActionBranchMenu {
		row, ok := action.Payload.(ui.ListItem)
		if !ok {
			row, ok = panel.branches.Selected()
		}
		if ok {
			if branch, ok := row.Payload.(gitrepo.BranchSummary); ok && (action.ID == ActionBranchMenu || !branch.Current) {
				result.Action = &ui.Action{ID: action.ID, Payload: branch}
			}
		}
		return result
	}
	if action.ID == ActionEditMessage {
		if !panel.writing {
			result.Action = &ui.Action{ID: ActionEditMessage, Payload: panel.message.Value()}
		}
		return result
	}
	if strings.HasPrefix(action.ID, "gitpanel.") || action.ID == gitdiff.ActionFile || action.ID == gitdiff.ActionMore {
		result.Action = &action
		return result
	}
	return ui.EventResult{Action: &action}
}

func (panel *Panel) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Git", Value: panel.snapshot.Branch, Description: fmt.Sprintf("%d changed files, %d staged", panel.changeCount(), panel.stagedCount())}
}

// compile-time checks
var _ ui.Component = (*Panel)(nil)
var _ ui.Parent = (*Panel)(nil)
var _ ui.ActionHandler = (*Panel)(nil)

// ChangeListOffset is the change list's first painted row.
func (panel *Panel) ChangeListOffset() int { return panel.list.scroll.Offset() }

// GenerateRequest asks for a message describing what Commit would record: the
// staged set and the files of Stage, which Commit stages first.
type GenerateRequest struct {
	Stage []string
}

// Writing reports whether Errand is drafting the message.
func (panel *Panel) Writing() bool { return panel.writing }

// NeedsFrame keeps the writing indicator animated.
func (panel *Panel) NeedsFrame() bool { return panel.writing }

// BeginWriting clears the draft for streamed text, keeping the user's own
// draft to restore if the request fails or is stopped.
func (panel *Panel) BeginWriting() {
	panel.draftBackup = panel.message.Value()
	panel.writing = true
	panel.errText = ""
	panel.message.SetValue("")
	panel.message.SetReadOnly(true)
	panel.writingRule.SetActive(true)
	panel.syncCommit()
}

// AppendWriting shows streamed text as it arrives.
func (panel *Panel) AppendWriting(text string) {
	if !panel.writing {
		return
	}
	panel.message.SetValue(panel.message.Value() + text)
	panel.message.SetCursorFlat(len([]rune(panel.message.Value())))
}

// FinishWriting installs the final message, or restores the previous draft
// and reports why when err is set (a stop passes context.Canceled).
func (panel *Panel) FinishWriting(message string, err error) {
	if !panel.writing {
		return
	}
	panel.writing = false
	panel.message.SetReadOnly(false)
	panel.writingRule.SetActive(false)
	if err != nil {
		panel.message.SetValue(panel.draftBackup)
		panel.errText = err.Error()
	} else {
		panel.message.SetValue(message)
		panel.message.SetCursorFlat(len([]rune(message)))
	}
	panel.draftBackup = ""
	panel.syncCommit()
}
