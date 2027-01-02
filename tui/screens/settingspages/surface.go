package settingspages

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
)

const (
	WorkspaceSettingsSurfaceID       ui.ComponentID = "workspace-settings"
	WorkspaceSettingsFormID          ui.ComponentID = "workspace-settings/form"
	WorkspaceSettingsResetID         ui.ComponentID = "workspace-settings/reset"
	WorkspaceSettingsFormScrollID    ui.ComponentID = "workspace-settings/form-scroll"
	WorkspaceSettingsAccountsID      ui.ComponentID = "workspace-settings/accounts"
	WorkspaceSettingsAddID           ui.ComponentID = "workspace-settings/account-add"
	WorkspaceSettingsAccountBarID    ui.ComponentID = "workspace-settings/account-actions"
	WorkspaceSettingsAccountScrollID ui.ComponentID = "workspace-settings/account-scroll"
	WorkspaceSettingsEditorBarID     ui.ComponentID = "workspace-settings/account-editor-actions"
	WorkspaceSettingsAuthBarID       ui.ComponentID = "workspace-settings/account-auth-actions"
	WorkspaceSettingsAccountMoreID   ui.ComponentID = "workspace-settings/account-more-actions"
	WorkspaceSettingsAccountFilterID ui.ComponentID = "workspace-settings/account-filter"
	workspaceSettingsInset                          = 2
	settingsStackBelow                              = 48
)

// pageSurface is the fill of every Settings page and its controls: the shell's
// main content background, the same as editor and chat tabs.
const pageSurface = ui.ColorBg

// surfaceControl is a control that paints the surface it sits on.
type surfaceControl interface{ SetSurfaceBackground(ui.SemanticColor) }

// onPage puts controls on the page surface instead of the popup fill they
// use by default. Every control a Settings page creates goes through it.
func onPage(controls ...surfaceControl) {
	for _, control := range controls {
		control.SetSurfaceBackground(pageSurface)
	}
}

// WorkspaceSettingsSurface is one Settings page: a header, the page's form or
// collection, and the focused field's help. Values save automatically.
type WorkspaceSettingsSurface struct {
	remote                   remoteCatalog
	finder                   *pageFinder
	findLink, categoriesLink *headerLink
	groupLink, clearLink     *headerLink
	ui.Base
	workspaceName    string
	dockHeaderInset  int
	windowNavigation bool
	windowed         bool
	backButton       *ui.IconButton
	breadcrumb       *ui.Breadcrumbs
	model            *Model
	tokens           *ui.TokenSet
	accounts         *settingsAccountTable
	accountFilter    *settingsTableFilter
	accountRule      *ui.ProgressRule
	accountAdd       *ui.ActionBar
	accountBar       *ui.ActionBar
	accountMoreBar   *ui.ActionBar
	accountEditorBar *ui.ActionBar
	accountAuthBar   *ui.ActionBar
	accountScroll    *ui.ScrollbarControl
	form             *ui.Form
	formSource       *ui.FormModel // the page form that the mounted form shows
	agents           *agentCatalog
	capCatalog       *capabilityCatalog
	lsp              *lspCatalog
	reset            *headerLink
	formScroll       *ui.ScrollbarControl
	contentRect      ui.Rect
	statusRect       ui.Rect // reserved for operation notices, not field hints
	focus            func(ui.ComponentID)
	saveScheduler    func(target *Model, change uint64, delay time.Duration)
	// finger is a phone page (phone.go); phoneMenu holds the list commands
	// that its app bar menu shows.
	finger    bool
	phoneMenu []ui.ActionBarButton
}

// bottomPad keeps one quiet row between the page and the shell's frame.
const bottomPad = 1

// footerGap separates page content (including notices) from its bottom actions.
const footerGap = 1

// newSettingsForm is the one configuration every settings page form uses:
// one row per field with a breathing row between fields; each field's
// explanation reads in the shell footer, not beside or beneath the control.
// Values save on their own, so no field is marked as
// changed.
func newSettingsForm(id ui.ComponentID, tokens *ui.TokenSet) *ui.Form {
	form := ui.NewForm(id, nil, "", "", tokens)
	form.SetFieldGap(1)
	form.SetChordAction("ctrl+f", "settings.find")
	form.SetStackBelow(settingsStackBelow)
	form.SetHideDescriptions(true)
	form.SetArrowExitsForm(true)
	form.SetSurfaceBackground(pageSurface)
	form.SetHideModified(true)
	return form
}

// pageFooter is what the active page publishes to its bottom rows.
type pageFooter struct {
	// bar holds an editor's decision buttons (Add, Install, Back). Preference
	// pages have none: their values save on their own.
	bar *ui.ActionBar
	// origin is the screen-local origin of the bar's parent; bar bounds stay
	// parent-local so actions keep bubbling through their owning page.
	origin ui.Rect
	notice string
	ink    ui.SemanticColor
}

func NewSurface(th *theme.Theme, model *Model) *WorkspaceSettingsSurface {
	return NewPage(th, model, WorkspaceSettingsSurfaceID, "Workspace")
}

// NewPage builds a page for a shell tab or deck. Navigation lives in the shell sidebar.
func NewPage(th *theme.Theme, model *Model, id ui.ComponentID, workspace string) *WorkspaceSettingsSurface {
	s := newSurface(th, model, id)
	s.workspaceName = workspace
	return s
}

func (s *WorkspaceSettingsSurface) controlID(id ui.ComponentID) ui.ComponentID {
	if s.ID() == WorkspaceSettingsSurfaceID {
		return id
	}
	name := strings.TrimPrefix(string(id), string(WorkspaceSettingsSurfaceID)+"/")
	name = strings.TrimPrefix(name, "settings/")
	return ui.NewID(s.ID(), name)
}

// ControlID returns the mounted identity of a control belonging to this page.
func (s *WorkspaceSettingsSurface) ControlID(id ui.ComponentID) ui.ComponentID {
	return s.controlID(id)
}

func newSurface(th *theme.Theme, model *Model, id ui.ComponentID) *WorkspaceSettingsSurface {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &WorkspaceSettingsSurface{Base: ui.NewBase(id), model: model, tokens: tokens}
	s.initRemoteCatalog()
	s.breadcrumb = ui.NewBreadcrumbs(ui.NewID(s.ID(), "breadcrumb"))
	s.groupLink = newHeaderLink(ui.NewID(id, "group"), "Actions", "settings.group")
	s.clearLink = newHeaderLink(ui.NewID(id, "clear-group"), "Clear", "settings.clear-group")
	s.groupLink.SetTokens(tokens)
	s.clearLink.SetTokens(tokens)
	s.backButton = ui.NewIconButton(ui.NewID(id, "back"), "←", "Back", "nav.back", tokens)
	s.backButton.SetInline(true)
	s.findLink = newHeaderLink(ui.NewID(id, "find"), "Find", "settings.find")
	s.categoriesLink = newHeaderLink(ui.NewID(id, "categories"), "Categories", "settings.categories")
	s.findLink.SetTokens(tokens)
	s.categoriesLink.SetTokens(tokens)
	s.reset = newHeaderLink(s.controlID(WorkspaceSettingsResetID), "Restore defaults", "settings.reset")
	s.accounts = &settingsAccountTable{Base: ui.NewBase(s.controlID(WorkspaceSettingsAccountsID)), table: ui.NewTable(s.controlID(WorkspaceSettingsAccountsID), tokens), owner: s, tokens: tokens}
	s.accounts.table.SetActivateAction("settings.account.edit")
	s.accounts.table.SetShowHeader(true)
	s.accounts.table.SetRowActions(rowMenuAction)
	s.accounts.table.SetColumnGap(2)
	s.accountFilter = &settingsTableFilter{Base: ui.NewBase(s.controlID(WorkspaceSettingsAccountFilterID)), field: ui.NewFilterField(s.controlID(WorkspaceSettingsAccountFilterID), tokens), owner: s}
	s.accountFilter.field.SetPlaceholder("Search accounts")
	s.accountFilter.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.accountFilter.field.SetPromptPlacement(ui.PromptEnd)
	s.accountRule = ui.NewProgressRule(s.controlID("settings/accounts/search-rule"), tokens)
	s.accountRule.SetSurfaceBackground(pageSurface)
	s.accountScroll = ui.NewScrollbarControl(s.controlID(WorkspaceSettingsAccountScrollID), s.accounts.table.Scroll(), tokens)
	s.accountScroll.SetPointerTargetSize(1)
	s.form = newSettingsForm(s.controlID(WorkspaceSettingsFormID), tokens)
	s.agents = newAgentCatalog(s)
	s.capCatalog = newCapabilityCatalog(s)
	s.lsp = newLSPCatalog(s)
	s.formScroll = ui.NewScrollbarControl(s.controlID(WorkspaceSettingsFormScrollID), s.form.Scroll(), tokens)
	s.formScroll.SetPointerTargetSize(1)
	s.accountAdd = ui.NewActionBar(s.controlID(WorkspaceSettingsAddID), tokens,
		ui.ActionBarButton{Label: "Add account", Action: "settings.account.begin-add", Variant: ui.VariantPrimary, Enabled: true})
	s.accountAdd.SetAlignEnd(false)
	s.accountAdd.SetExitActions("accounts.add.forward", "accounts.add.backward")
	s.accountBar = ui.NewActionBar(s.controlID(WorkspaceSettingsAccountBarID), tokens,
		ui.ActionBarButton{Label: "Edit", Action: "settings.account.edit", Variant: ui.VariantSecondary, Enabled: false},
		ui.ActionBarButton{Label: "Clone", Action: "settings.account.clone", Enabled: false})
	s.accountBar.SetAlignEnd(false)
	s.accountBar.SetExitActions("accounts.actions.forward", "accounts.actions.backward")
	s.accountMoreBar = ui.NewActionBar(s.controlID(WorkspaceSettingsAccountMoreID), tokens,
		ui.ActionBarButton{Label: "Remove", Action: "settings.account.remove", Variant: ui.VariantDanger, Enabled: false})
	s.accountMoreBar.SetAlignEnd(false)
	s.accountMoreBar.SetExitActions("accounts.more.forward", "accounts.more.backward")
	s.accountEditorBar = ui.NewActionBar(s.controlID(WorkspaceSettingsEditorBarID), tokens,
		ui.ActionBarButton{Label: "Add account", Action: "settings.account.commit", Variant: ui.VariantPrimary, Enabled: true},
		ui.ActionBarButton{Label: "Cancel", Action: "settings.account.cancel-edit", Enabled: true})
	s.accountEditorBar.SetAlignEnd(false)
	s.accountEditorBar.SetWrap(true)
	s.accountEditorBar.SetExitActions("account.editor.forward", "account.editor.backward")
	s.accountEditorBar.SetCancelAction("settings.cancel")
	s.accountAuthBar = ui.NewActionBar(s.controlID(WorkspaceSettingsAuthBarID), tokens)
	s.accountAuthBar.SetAlignEnd(false)
	s.accountAuthBar.SetWrap(true)
	s.accountAuthBar.SetQuiet(true) // Update account leads the editor
	s.accountAuthBar.SetExitActions("account.auth.forward", "account.auth.backward")
	s.accountAuthBar.SetCancelAction("settings.cancel")
	onPage(s.accounts.table, s.accountScroll, s.formScroll, s.accountAdd, s.accountBar, s.accountMoreBar, s.accountEditorBar, s.accountAuthBar)
	s.bindModel()
	s.syncModel()
	return s
}

// bindModel connects field edits to the automatic save.
func (s *WorkspaceSettingsSurface) bindModel() {
	if s.model == nil {
		return
	}
	s.model.onChange = s.scheduleSave
}

// SetSaveScheduler lets the shell run this page's automatic saves. The page
// asks once per edit; the shell runs the save after delay unless a later
// edit replaced it.
func (s *WorkspaceSettingsSurface) SetSaveScheduler(fn func(target *Model, change uint64, delay time.Duration)) {
	s.saveScheduler = fn
}

func (s *WorkspaceSettingsSurface) scheduleSave(typed bool) {
	if s.saveScheduler == nil || s.model == nil {
		return
	}
	delay := time.Duration(0)
	if typed {
		delay = TypingPause
	}
	s.saveScheduler(s.model, s.model.ChangeSequence(), delay)
}

// resetLabel names the page reset: a workspace page returns to the
// Application settings, an application page to built-in defaults.
func (s *WorkspaceSettingsSurface) resetLabel() string {
	if s.model.Scope() == setting.ScopeWorkspace && s.model.SelectedCategory() != catLSP {
		return "Use Application settings"
	}
	return "Restore defaults"
}

func (s *WorkspaceSettingsSurface) accountsOpen() bool {
	return s.model != nil && s.model.Scope() == setting.ScopeApplication && s.model.SelectedCategory() == catAccounts
}

func (s *WorkspaceSettingsSurface) agentsOpen() bool {
	if s.model == nil {
		return false
	}
	_, own := pinnedRole(s.model.SelectedCategory())
	return own || s.model.SelectedCategory() == catAgents
}

func (s *WorkspaceSettingsSurface) lspServersOpen() bool {
	return s.model != nil && s.model.SelectedCategory() == catLanguageServers
}

func (s *WorkspaceSettingsSurface) capabilitiesOpen() bool {
	return s.model != nil && (s.model.SelectedCategory() == catSkills || s.model.SelectedCategory() == catMCP || s.model.SelectedCategory() == catSources)
}

// showReset reports whether the visible page offers its reset: preference
// pages on their root view only (an open editor shows its own decisions). A
// workspace page offers it only when the workspace changes something here.
func (s *WorkspaceSettingsSurface) showReset() bool {
	if s.model == nil || !s.model.CanResetPage() || s.editorOpen() || s.pairingPage() {
		return false
	}
	return s.model.Scope() != setting.ScopeWorkspace || s.model.workspaceOverridesPage(s.model.selected)
}

func (s *WorkspaceSettingsSurface) syncAccountControls() {
	if s.model == nil {
		return
	}
	busy := s.model.accountBusy || s.model.locked()
	_, ok := s.model.accounts[s.model.accountID]
	ok = ok && s.accounts.table.Marks().Count() == 0 && len(s.accounts.table.Rows()) > 0
	for _, action := range []string{"settings.account.edit", "settings.account.clone"} {
		s.accountBar.SetEnabled(action, ok && !busy)
	}
	// Remove also acts on a selection of several accounts.
	s.accountMoreBar.SetEnabled("settings.account.remove", (ok || s.accounts.table.Marks().Count() > 0) && !busy)
	s.accountAdd.SetEnabled("settings.account.begin-add", !busy)
	if s.model.accountEditor != nil {
		label := "Update account"
		if s.model.accountEditor.isNew {
			label = "Add account"
		}
		// Cancel leaves the editor. The breadcrumb and history go up one step.
		cancel := ui.ActionBarButton{Label: "Cancel", Action: "settings.account.cancel-edit", Enabled: true}
		save := ui.ActionBarButton{Label: label, Action: "settings.account.commit", Variant: ui.VariantPrimary, Enabled: true}
		edit := s.model.accountEditor
		buttons := s.accountEditorBar.ButtonLabels()
		if s.model.accountEditor.connecting {
			if len(buttons) != 1 {
				s.accountEditorBar.SetButtons(cancel)
			}
		} else if edit.routingOpen() && edit.routing.modelID() != "" {
			if len(buttons) != 3 {
				s.accountEditorBar.SetButtons(save, cancel, ui.ActionBarButton{Label: "Remove model rule", Action: openRouterRemove, Enabled: true})
			}
		} else if len(buttons) != 2 {
			s.accountEditorBar.SetButtons(save, cancel)
		}
		s.accountEditorBar.SetLabel("settings.account.commit", label)
		a := s.model.accountEditor.draft
		if !s.model.accountEditor.connecting && a.Connection.AuthType == provider.AuthChatGPT {
			s.syncPlanButtons(busy)
			busy = busy || s.model.authWaitingID == a.ID || a.OAuth == nil && !s.model.accountEditor.signingOut()
		}
	}
	s.accountEditorBar.SetEnabled("settings.account.commit", !busy)
	busy = s.model.accountBusy || s.model.locked()
	s.accountEditorBar.SetEnabled("settings.account.cancel-edit", !busy)
	s.accountEditorBar.SetEnabled(openRouterRemove, !busy)
}

func (s *WorkspaceSettingsSurface) Children() []ui.Component {
	if f := s.finder; f != nil {
		return []ui.Component{f.back, f.query, f.list, f.scroll}
	}
	// The form keeps its Host identity even while a table owns the content
	// area. This lets a category switch focus its first input before the next
	// frame's layout, without painting or hit-testing an empty form over rows.
	children := []ui.Component{s.form, s.agents, s.capCatalog, s.lsp, s.breadcrumb, s.backButton, s.categoriesLink, s.findLink, s.groupLink, s.clearLink}
	if s.remoteAdmin() {
		children = append(children, s.remote.tabs, s.remote.search, s.remote.table, s.remote.actions, s.remote.scroll)
		if s.pairingPage() {
			children = append(children, s.remote.pair)
		}
	}
	if s.showReset() {
		children = append(children, s.reset)
	}
	switch {
	case s.accountsOpen() && s.model.accountEditor != nil:
		// Like the form, keep the bar registered across the step change.
		// The first keystroke after choosing ChatGPT belongs to Sign in.
		children = append(children, s.accountEditorBar, s.accountAuthBar)
	case s.accountsOpen():
		children = append(children, s.accounts, s.accountFilter, s.accountRule, s.accountAdd, s.accountBar, s.accountMoreBar)
		if s.accountScroll.Needed() {
			children = append(children, s.accountScroll)
		}
	default:
	}
	if s.formScroll != nil && s.formScroll.Needed() && s.formPageOpen() {
		children = append(children, s.formScroll)
	}
	return children
}
func (s *WorkspaceSettingsSurface) SetTokens(tokens *ui.TokenSet) {
	if s.tokens == tokens {
		return
	}
	s.tokens = tokens
	s.remote.tabs.SetTokens(tokens)
	s.remote.table.SetTokens(tokens)
	s.remote.search.SetTokens(tokens)
	s.remote.actions.SetTokens(tokens)
	s.remote.scroll.SetTokens(tokens)
	s.remote.pair.SetTokens(tokens)
	if s.agents != nil {
		s.agents.SetTokens(tokens)
	}
	if s.capCatalog != nil {
		s.capCatalog.SetTokens(tokens)
	}
	if s.lsp != nil {
		s.lsp.SetTokens(tokens)
	}
	if s.reset != nil {
		s.backButton.SetTokens(tokens)
		s.findLink.SetTokens(tokens)
		s.categoriesLink.SetTokens(tokens)
		s.groupLink.SetTokens(tokens)
		s.clearLink.SetTokens(tokens)
		s.reset.SetTokens(tokens)
	}
	if s.accounts != nil {
		s.accounts.SetTokens(tokens)
	}
	if s.accountFilter != nil {
		s.accountFilter.SetTokens(tokens)
		s.accountRule.SetTokens(tokens)
	}
	if s.accountScroll != nil {
		s.accountScroll.SetTokens(tokens)
	}
	if s.accountAdd != nil {
		s.accountAdd.SetTokens(tokens)
	}
	if s.accountBar != nil {
		s.accountBar.SetTokens(tokens)
	}
	if s.accountMoreBar != nil {
		s.accountMoreBar.SetTokens(tokens)
	}
	if s.accountEditorBar != nil {
		s.accountEditorBar.SetTokens(tokens)
	}
	if s.accountAuthBar != nil {
		s.accountAuthBar.SetTokens(tokens)
	}
	if s.form != nil {
		s.form.SetTokens(tokens)
	}
	if s.formScroll != nil {
		s.formScroll.SetTokens(tokens)
	}

}
func (s *WorkspaceSettingsSurface) SetFocusHandler(fn func(ui.ComponentID)) { s.focus = fn }

// SetDockHeaderInset reserves the bottom panel's own actions. Unlike a tab,
// the panel does not show the page name in a strip.
func (s *WorkspaceSettingsSurface) SetDockHeaderInset(width int) { s.dockHeaderInset = width }

// SetWindowNavigation places Back inside the modal, where the
// shell header is not reachable. The narrow navigator replaces the form.
func (s *WorkspaceSettingsSurface) SetWindowNavigation(windowed, wide bool) {
	s.windowed, s.windowNavigation = windowed, windowed && wide
}

// PreferredFocus returns the first stable control for a newly mounted page.
func (s *WorkspaceSettingsSurface) PreferredFocus() ui.ComponentID {
	if form := s.ActiveForm(); form != nil {
		return form.ID()
	}
	return s.form.ID()
}

// The page's keyboard cycle: the header's reset link (when shown), the page
// content, an editor's actions (when shown), then back to the start.

// FocusStart focuses the first stop of the page.
func (s *WorkspaceSettingsSurface) FocusStart() {
	if s.pairingPage() {
		s.focusID(s.remote.pair.EnterFocus(false))
		return
	}
	if s.remoteAdmin() {
		s.focusID(s.remote.tabs.ID())
		return
	}
	if s.showReset() {
		s.focusID(s.reset.ID())
		return
	}
	if form := s.ActiveForm(); form != nil {
		form.FocusFirst()
	}
	s.FocusForm()
}

// focusBeforeContent is Shift+Tab from the first control of the content.
func (s *WorkspaceSettingsSurface) focusBeforeContent() {
	switch {
	case s.showReset():
		s.focusID(s.reset.ID())
	case s.footer().bar != nil:
		s.FocusActions()
	default:
		if form := s.ActiveForm(); form != nil {
			form.FocusLast()
		}
		s.FocusForm()
	}
}

func (s *WorkspaceSettingsSurface) FocusForm() {
	if s.finder == nil && s.pairingPage() {
		s.focusID(s.remote.pair.EnterFocus(false))
		return
	}
	if s.finder == nil && s.remoteList() {
		s.focusID(s.remote.search.ID())
		return
	}
	if s.finder != nil {
		s.focusID(s.finder.query.ID())
		return
	}
	if s.accountsOpen() && s.model.accountEditor == nil {
		if len(s.model.accounts) == 0 {
			s.FocusAccountAdd()
		} else {
			s.FocusAccountFilter()
		}
		return
	}
	if s.lspServersOpen() {
		if s.lsp.draft != nil || s.lsp.detail != nil || s.model.codeTools.preview != nil {
			s.focusID(s.lsp.form.ID())
		} else {
			s.focusID(s.lsp.filter.ID())
		}
		return
	}
	if s.capabilitiesOpen() {
		s.capCatalog.focusContent()
		return
	}
	if s.agentsOpen() {
		if s.agents.draft != nil {
			s.focusID(s.agents.form.ID())
		} else {
			s.focusID(s.agents.filter.ID())
		}
		return
	}
	s.focusID(s.controlID(WorkspaceSettingsFormID))
}

// FocusAccountList puts keyboard focus on the account rows.
func (s *WorkspaceSettingsSurface) FocusAccountList() {
	s.focusID(s.controlID(WorkspaceSettingsAccountsID))
}

// FocusAccountFilter puts keyboard focus on the account search.
func (s *WorkspaceSettingsSurface) FocusAccountFilter() {
	s.focusID(s.controlID(WorkspaceSettingsAccountFilterID))
}

// FocusAccountAdd puts keyboard focus on Add account.
func (s *WorkspaceSettingsSurface) FocusAccountAdd() { s.focusID(s.controlID(WorkspaceSettingsAddID)) }

// ShowAccounts focuses the account roster of an Accounts page.
func (s *WorkspaceSettingsSurface) ShowAccounts() {
	if !s.accountsOpen() {
		return
	}
	s.syncModel()
	if len(s.model.accounts) == 0 {
		s.FocusAccountAdd()
	} else {
		s.FocusAccountFilter()
	}
}

// ShowAccountSetup opens a new account on an Accounts page.
func (s *WorkspaceSettingsSurface) ShowAccountSetup() {
	s.ShowAccounts()
	_ = s.openAccountEditor(true, "")
}

// ShowMainAgent opens the Main Agent editor; the returned command fetches
// its account's models so the capability rows fill.
func (s *WorkspaceSettingsSurface) ShowMainAgent() tea.Cmd {
	return s.ShowAgent("role/default")
}

// ShowAgent opens an exact existing role or named-profile editor.
func (s *WorkspaceSettingsSurface) ShowAgent(id string) tea.Cmd {
	return s.ShowAgentPage(id, "")
}

// ShowAgentPage opens one agent on one of its tabs, for example "suggestions",
// on an Agents page. An empty page keeps the first tab.
func (s *WorkspaceSettingsSurface) ShowAgentPage(id, page string) tea.Cmd {
	if !s.agentsOpen() {
		return nil
	}
	s.syncModel()
	if target := RolePage(id); target != s.model.Page() {
		return s.navigatePage(target, "").Cmd
	}
	if s.rolePageOpen() {
		if page != "" {
			s.agents.setPage(page)
		}
		s.agents.form.FocusFirst()
		s.FocusForm()
		return s.TakeLoad()
	}
	cmd := s.agents.begin(id, false)
	if page != "" && s.agents.draft != nil {
		s.agents.setPage(page)
	}
	return cmd
}

// FocusActions focuses an editor's decision buttons. A page without them
// continues the keyboard cycle at its start.
func (s *WorkspaceSettingsSurface) FocusActions() {
	if bar := s.footer().bar; bar != nil {
		s.focusID(bar.ID())
		return
	}
	s.FocusStart()
}

func (s *WorkspaceSettingsSurface) focusID(id ui.ComponentID) {
	if s.focus != nil {
		s.focus(id)
	}
}

// CancelSignIn releases the browser callback when this page loses its owner.
func (s *WorkspaceSettingsSurface) CancelSignIn() {
	if s.model != nil && s.model.authWaitingID != "" {
		s.model.stopSignIn()
	}
}

func (s *WorkspaceSettingsSurface) SetModel(model *Model) {
	if s.model != nil && s.model != model {
		s.finder = nil
		s.CancelSignIn()
		s.model.CancelOpenRouter()
		s.model.cancelCodeTools()
		s.remote.detail = ""
		s.remote.pair.Clear()
		s.remote.files = nil
		s.remote.setTab("access", s.phone())
		s.remote.table.SetRows(nil)
		s.remote.search.SetValue("")
		s.accounts.table.Marks().Clear()
		s.lsp.table.Marks().Clear()
		s.agents.table.Marks().Clear()
		s.capCatalog.table.Marks().Clear()
		s.capCatalog.items.Marks().Clear()
		s.lsp.detail = nil
		s.lsp.filterTouched = false
		s.lsp.project.SetChecked(false)
		s.lsp.installed.SetChecked(false)
		s.lsp.all.SetChecked(true)
		if s.lsp.draft != nil {
			s.lsp.closeEditor()
		}
	}
	s.model = model
	s.bindModel()
	s.syncModel()
}

func (s *WorkspaceSettingsSurface) Model() *Model { return s.model }

// SettleSave applies an automatic save result only to the exact model that
// started it. The page keeps its controls, focus and scroll; a failure keeps
// the values for the next attempt. again reports that another save is due.
func (s *WorkspaceSettingsSurface) SettleSave(target *Model, err error) (again, ok bool) {
	if s == nil || s.model == nil || target == nil || s.model != target || !target.Saving() {
		return false, false
	}
	languages := s.model.lspLanguagesBase
	again = s.model.FinishSave(err)
	if err == nil && !reflect.DeepEqual(languages, s.model.lspLanguagesBase) {
		s.model.codeTools.planSaved = true
	}
	s.lsp.refreshRows()
	s.syncAccountControls()
	return again, true
}

// PaneTitle is the right pane's heading. At list level it names the page and
// counts its rows; once an editor opens it carries the page hierarchy
// ("Accounts ▸ Add account") so the user always knows where they are.
func (s *WorkspaceSettingsSurface) PaneTitle() string {
	return strings.Join(s.paneTitleParts(), s.breadcrumbSeparator())
}

func (s *WorkspaceSettingsSurface) breadcrumbSeparator() string {
	sep := " / "
	if s.tokens != nil {
		sep = " " + s.tokens.Glyphs().BreadcrumbSep + " "
	}
	return sep
}

func (s *WorkspaceSettingsSurface) paneTitleParts() []string {
	if s.model == nil {
		return nil
	}
	if s.remoteDetail() {
		label := "Certificate"
		if s.pairingPage() {
			label = "Pair a device"
		} else if s.remote.files != nil {
			label = "PEM files"
		} else if s.remoteTab() == "devices" {
			label = "Device"
		}
		return []string{s.pageName(), label}
	}
	if s.capabilitiesOpen() {
		return s.capCatalog.trail()
	}
	if s.lspServersOpen() {
		if s.model.codeTools.preview != nil {
			return []string{"Language Tools", "Review removal"}
		}
		if s.lsp.draft == nil {
			if s.lsp.detail != nil {
				return []string{"Language Tools", s.lsp.detail.name}
			}
			return []string{"Language Tools"}
		}
		name := s.lsp.editing
		if server, ok := s.model.lspServer(s.lsp.editing); ok {
			name = server.name
		}
		return []string{"Language Tools", name}
	}
	if s.agentsOpen() {
		if s.agents.draft == nil {
			return []string{"Agents"}
		}
		if _, own := s.agents.pinned(); own {
			return []string{s.pageName()}
		}
		label := s.agents.id
		if label == "" {
			label = "New agent"
		}
		for _, role := range agentRoles {
			if s.agents.roleIndex == role.index {
				label = role.label
			}
		}
		return []string{"Agents", label}
	}
	if edit := s.model.accountEditor; edit != nil {
		parts := []string{"Accounts", "Add account"}
		switch {
		case !edit.isNew && edit.original != nil:
			parts[1] = mapDefault(edit.original.Label, "Edit account")
		case edit.isNew && !edit.clone && !edit.connecting:
			parts = append(parts, accountChoiceName(edit.seedID))
		}
		if edit.routingOpen() {
			parts = append(parts, openRouterTitle)
		}
		return parts
	}
	if s.accountsOpen() {
		return []string{"Accounts"}
	}
	return nil
}

// pageName is the selected category's display name.
func (s *WorkspaceSettingsSurface) pageName() string {
	if s.model == nil || s.model.selected < 0 || s.model.selected >= len(s.model.categories) {
		return ""
	}
	if s.model.selected == catMain {
		return "Agents"
	}
	return s.model.categories[s.model.selected].Name
}

// pageHint supplies the shared footer when there is no more specific field help.
func (s *WorkspaceSettingsSurface) pageHint() string {
	if s.model == nil {
		return ""
	}
	switch {
	case s.pairingPage():
		return "" // the page says it
	case s.accountsOpen() && s.model.accountEditor != nil:
		edit := s.model.accountEditor
		switch {
		case edit.connecting:
			return "Step 1 of 2. Choose how to connect."
		case edit.isNew && !edit.clone && edit.draft.Connection.AuthType == provider.AuthChatGPT:
			return "Step 2 of 2. Sign in. Crude then adds the account."
		case edit.isNew && !edit.clone && edit.draft.ProviderID == "custom":
			return "Step 2 of 2. Enter the server address, then choose Add account."
		case edit.isNew && !edit.clone:
			return "Step 2 of 2. Paste your API key, then choose Add account."
		case edit.draft.Connection.AuthType == provider.AuthChatGPT:
			return "Use your ChatGPT plan for Codex."
		case edit.isNew:
			return "Name the copy and check its key."
		}
		return "Check the address before you change the key."
	case s.model.selected == catAgents && s.agents.draft != nil:
		return "Model, instructions and tool access for this agent."
	case s.lspServersOpen() && s.lsp.draft != nil:
		return "Command, files and environment for this server."
	case s.lspServersOpen() && s.lsp.detail != nil:
		return s.lsp.detailState()
	case s.lspServersOpen() && s.lsp.project.Checked() && s.model.codeTools.inventory.Project.State == insight.AssemblyScanning:
		return "Crude is checking this project. Choose Refresh to check again."
	case s.lspServersOpen() && s.lsp.project.Checked() && s.model.codeTools.inventory.Project.State != insight.AssemblyReady:
		return "The project tools are not available. Choose Refresh to check again."
	case s.lspServersOpen() && s.lsp.project.Checked() && s.model.codeTools.inventory.Project.Limited:
		return "This project check was limited. Some tools may be missing."
	case s.lspServersOpen() && s.lsp.installed.Checked():
		return "Shows Crude tools and external tools found for this project."

	case s.capabilitiesOpen():
		if hint := s.capCatalog.hint(); hint != "" {
			return hint
		}
	}
	if s.model.selected < 0 || s.model.selected >= len(s.model.categories) {
		return ""
	}
	if s.model.selected == catMain {
		return s.model.categories[catAgents].Description
	}
	return s.model.categories[s.model.selected].Description
}

// RequestClose closes the page. Its values are already saved. Only an editor
// that holds work no save carries (a new account, a new agent, an unsaved
// connection) asks before it is discarded.
func (s *WorkspaceSettingsSurface) RequestClose() ui.EventResult {
	if s.model == nil || s.model.accountBusy || s.model.locked() {
		return ui.EventResult{Handled: true}
	}
	if s.unfinishedEditor() != "" {
		return s.requestPrompt(PromptMsg{Kind: PromptDiscardSettings})
	}
	s.CancelRemoteAccess()
	s.CancelCodeTools()
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CancelMsg{Target: s.model} }}
}

// unfinishedEditor says what closing the page would lose, or "" when every
// value is saved or is saved by the next automatic save.
func (s *WorkspaceSettingsSurface) unfinishedEditor() string {
	switch {
	case s.model.accountEditorDirty() && s.model.accountEditor.isNew:
		return "The new account is not added."
	case s.model.accountEditorDirty():
		return "The account changes are not saved."
	case s.agents.draft != nil && !s.agents.autoApply() && s.agents.dirty():
		return "The new agent is not added."
	case s.lsp.adding && s.lsp.draft.AnyDirty():
		return "The new server is not added."
	case s.capCatalog.dirty():
		return "The changes to " + mapDefault(s.capCatalog.entry().Name, "this item") + " are not saved."
	}
	return ""
}

// editorOpen reports an open editor on any settings page.
func (s *WorkspaceSettingsSurface) editorOpen() bool {
	_, own := s.agents.pinned()
	return s.model.accountEditor != nil || s.agents.draft != nil && !own || s.lsp.draft != nil || s.model.capabilityDraft != nil
}

func (s *WorkspaceSettingsSurface) syncModel() {
	if s.model == nil {
		return
	}
	s.agents.syncModel()
	s.lsp.syncModel()
	s.accounts.syncRows()
	s.syncAccountControls()
	s.refreshForm()
}

// syncReplacedForm mounts the page's form again after the model replaced it.
// Some choices rebuild their page: an account brings its own models and
// voices. Edits to the old form would look accepted but never be saved.
func (s *WorkspaceSettingsSurface) syncReplacedForm() bool {
	m := s.model
	if m == nil || m.selected < 0 || m.selected >= len(m.categories) || m.categories[m.selected].Form == s.formSource {
		return false
	}
	s.refreshForm()
	return true
}

func (s *WorkspaceSettingsSurface) refreshForm() {
	if s.model == nil || s.model.selected < 0 || s.model.selected >= len(s.model.categories) {
		s.form.SetForm(nil, "", "")
		return
	}
	category := s.model.categories[s.model.selected]
	s.formSource = category.Form
	if s.agentsOpen() || s.capabilitiesOpen() || s.lspServersOpen() {
		s.form.SetForm(nil, "", "")
	} else {
		form := category.Form
		if s.accountsOpen() {
			form = s.model.accountView()
		}
		switch s.model.selected {
		case catNetworkRemoteAccess:
			form = s.remoteContent(form)
		case catNetworkCertificates:
			form = s.certificatePage(form)
		}
		s.form.SetForm(form, "", "")
	}
	if s.accountsOpen() {
		s.accounts.syncRows()
		s.syncAccountControls()
		s.accountFilter.field.SetValue(s.model.accountQuery)
	}
}

func (s *WorkspaceSettingsSurface) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the open page: its header, its content and its actions.
func (s *WorkspaceSettingsSurface) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.syncReplacedForm()
	if finger := s.phonePage(ctx); finger != s.finger {
		s.finger = finger
		if s.agents != nil {
			s.agents.refreshRows()
		}
	}
	s.phoneMenu = s.phoneMenu[:0]
	s.form.Prepare(ctx)
	formX := workspaceSettingsInset
	if s.windowed && !s.windowNavigation {
		formX = ui.WindowInset - 1 // alone in its window, below the title
	}
	formW := max(1, r.W-2*formX)
	// Reconcile the capability page before choosing form-help versus collection
	// geometry. A detail -> different catalog transition must not borrow the
	// previous page's help reservations for its first retained layout.
	if s.capabilitiesOpen() {
		s.capCatalog.syncModel()
		switch s.model.selected {
		case catSkills:
			s.capCatalog.switchKind("skill")
		case catMCP:
			s.capCatalog.switchKind("mcp")
		case catSources:
			s.capCatalog.switchKind("source")
		}
		if !r.Empty() && s.finder == nil {
			s.capCatalog.prepareLayout()
		}
	}
	if s.finger {
		s.layoutPhone(ctx, r)
		return
	}
	topPad := s.topPad()
	footer := s.footer()
	localActions := s.hasLocalActions()
	bottom := r.H
	// On the shortest phone editors, keep the content above the actions.
	// The row before the buttons is enough; another below would hide a
	// decision in the pairing comparison or the last account control.
	flushActions := s.windowed || s.phone() && r.H <= shortPageRows && footer.bar != nil
	if !flushActions || s.finder != nil || footer.bar == nil && !localActions {
		bottom = max(0, bottom-bottomPad)
	}
	s.contentRect = ui.Rect{X: formX, Y: topPad, W: formW, H: max(0, bottom-topPad)}
	s.statusRect = ui.Rect{}
	if s.finder != nil {
		s.finder.layout(ctx, s.contentRect, s.tokens, s.phone())
		return
	}
	contentY := s.bodyStart()
	bodyY := contentY
	gap := 1
	// The touch picker owns the space between the page header and bottom
	// while open. Do not leave pairing buttons active behind its bottom sheet.
	choosing := false
	if ctx.Phone() && s.remoteTab() == "access" {
		listen := s.form.Field(fieldRemoteListen)
		choosing = listen != nil && listen.SelectOpen()
	}
	if choosing {
		footer = pageFooter{}
	}
	if choosing || s.pairingPage() {
		s.remote.tabs.Layout(ctx, ui.Rect{})
	} else if s.remoteAdmin() {
		s.remote.setTab(s.remoteTab(), s.phone())
		s.remote.tabs.Layout(ctx, ui.Rect{X: formX, Y: bodyY, W: formW, H: ui.StripHeight})
		bodyY += ui.StripHeight
		if r.H >= 22 {
			bodyY++
		}
	}
	if s.remoteAdmin() && r.H < 20 {
		gap = 0
	}
	s.form.SetStackBelow(settingsStackBelow)
	s.form.SetFieldGap(gap)
	// Editors reserve room for operation notices. Ordinary
	// forms use that space for content; field hints belong to the shell.
	bodyBottom := bottom
	barH, barY := 0, bottom
	if footer.bar != nil {
		barH = min(max(0, bottom-bodyY), footer.bar.HeightAt(ctx, formW, r.H))
		barY -= barH
		bodyBottom = barY
		if !localActions {
			bodyBottom -= footerGap
		}
	}
	if !localActions && footer.notice != "" && bodyBottom > bodyY {
		bodyBottom--
		s.statusRect = ui.Rect{X: formX, Y: bodyBottom, W: formW, H: 1}
	}
	formH := max(0, bodyBottom-bodyY)
	formRect := ui.Rect{X: formX, Y: bodyY, W: formW, H: formH}
	if s.remoteList() {
		s.layoutRemoteList(ctx, formRect)
	} else if s.remoteAdmin() {
		s.remote.table.Layout(ctx, ui.Rect{})
		s.remote.search.Layout(ctx, ui.Rect{})
		s.remote.actions.Layout(ctx, ui.Rect{})
		s.remote.scroll.Layout(ctx, ui.Rect{})
		if s.pairingPage() {
			s.remote.pair.Layout(ctx, formRect)
			formRect = ui.Rect{}
		}
	}
	if s.accountsOpen() {
		if s.model.accountEditor != nil {
			if s.authBarShown() {
				refresh, reset := "Refresh usage", "Use usage reset"
				if formW < 40 {
					refresh, reset = "Refresh", "Use reset"
				}
				s.accountAuthBar.SetLabel(actionPlanRefresh, refresh)
				s.accountAuthBar.SetLabel(actionPlanReset, reset)
				authH := max(1, s.accountAuthBar.PreferredHeightAtWidth(formW))
				formRect.H = max(1, formRect.H-1-authH)
				authY := bodyY + s.form.PreferredHeightAtWidth(formRect.W, formRect.H) + 1
				s.accountAuthBar.Layout(ctx, ui.Rect{X: formX, Y: authY, W: formW, H: authH})
			} else {
				s.accountAuthBar.Layout(ctx, ui.Rect{})
			}
		} else {
			s.accountEditorBar.Layout(ctx, ui.Rect{})
			s.accountFilter.Layout(ctx, ui.Rect{X: formX, Y: bodyY, W: formW, H: 1})
			s.accountRule.Layout(ctx, ui.Rect{X: formX, Y: bodyY + 1, W: formW, H: 1})
			actionY := s.layoutCatalogActions(ctx, formX, formW, bodyBottom-1, s.accountAdd, s.accountBar, s.accountMoreBar)
			tableY := bodyY + 2
			tableBottom := actionY - footerGap
			if actionY < bodyY+leastListRows { // a low page keeps its rows; their menu has the actions
				for _, bar := range []*ui.ActionBar{s.accountAdd, s.accountBar, s.accountMoreBar} {
					bar.Layout(ctx, ui.Rect{})
				}
				tableBottom = bodyBottom
			}
			if footer.notice != "" && tableBottom > tableY {
				tableBottom--
				s.statusRect = ui.Rect{X: formX, Y: tableBottom, W: formW, H: 1}
			}
			tableH := max(0, tableBottom-tableY)
			s.accounts.Layout(ctx, ui.Rect{X: formX, Y: tableY, W: formW, H: tableH})
			if s.accountScroll.NeededForViewport(max(1, tableH-1)) {
				list := s.accounts.Bounds()
				barW := min(ui.ScrollbarWidth+1, list.W)
				stroke := min(ui.ScrollbarWidth, barW)
				s.accounts.Layout(ctx, ui.Rect{X: list.X, Y: list.Y, W: max(1, list.W-barW), H: list.H})
				// The gutter column stays between the table and the bar: the
				// scrollbar registers only its painted stroke, so a click in
				// the blank column can never resolve to the scrollbar.
				s.accountScroll.Layout(ctx, ui.Rect{X: list.X + list.W - stroke, Y: list.Y, W: stroke, H: list.H})
			} else {
				s.accountScroll.Layout(ctx, ui.Rect{})
			}
		}
	}
	// One authoritative viewport height per layout. Laying out the full form
	// first would clamp away a scrollbar drag before the shorter tab body ran.
	if s.agentsOpen() {
		s.agents.Layout(ctx, formRect)
	} else {
		s.agents.Layout(ctx, ui.Rect{})
	}
	if s.capabilitiesOpen() {
		s.capCatalog.Layout(ctx, formRect)
	} else {
		s.capCatalog.Layout(ctx, ui.Rect{})
	}
	if s.lspServersOpen() {
		s.lsp.Layout(ctx, formRect)
	} else {
		s.lsp.Layout(ctx, ui.Rect{})
	}
	// An editor's decision bar sits at the bottom left, like collection
	// actions. Use the final catalog origin for parent-local bounds.
	if footer = s.footer(); !choosing && footer.bar != nil {
		w := min(formW, footer.bar.Measure(ctx, ui.Loose(formW, barH)).W)
		if barH > 1 {
			w = formW
		}
		footer.bar.Layout(ctx, ui.Rect{X: formX - footer.origin.X, Y: barY - footer.origin.Y, W: w, H: barH})
	}
	if s.remoteList() || s.agentsOpen() || s.capabilitiesOpen() || s.lspServersOpen() || s.accountsOpen() && s.model.accountEditor == nil {
		s.form.Layout(ctx, ui.Rect{})
		s.formScroll.Layout(ctx, ui.Rect{})
	} else if s.form.PreferredHeightAtWidth(formRect.W, formRect.H+1) > formRect.H {
		// Choose the final width before laying out the form. Measuring a
		// wide row and then a stacked row must not move its focus or scroll.
		barW := min(ui.ScrollbarWidth+1, formRect.W)
		stroke := min(ui.ScrollbarWidth, barW)
		s.form.Layout(ctx, ui.Rect{X: formRect.X, Y: formRect.Y, W: max(1, formRect.W-barW), H: formRect.H})
		s.formScroll.Layout(ctx, ui.Rect{X: formRect.X + formRect.W - stroke, Y: formRect.Y, W: stroke, H: formRect.H})
	} else {
		s.form.Layout(ctx, formRect)
		s.formScroll.Layout(ctx, ui.Rect{})
	}
	if s.showReset() && s.selectionCount() == 0 {
		label := s.resetLabel()
		if s.phone() || formW < rendering.VisibleWidth(label)+22 {
			label = "Reset"
		}
		s.reset.SetLabel(label)
		w := min(formW, s.reset.Measure(ctx, ui.Loose(formW, 1)).W)
		s.reset.Layout(ctx, ui.Rect{X: formX + formW - w, Y: s.descriptionRow(), W: w, H: 1})
	} else {
		s.reset.Layout(ctx, ui.Rect{})
	}
	right := formX + formW
	if reset := s.reset.Bounds(); !reset.Empty() {
		right = reset.X - 2
	}
	s.findLink.Layout(ctx, ui.Rect{})
	s.categoriesLink.Layout(ctx, ui.Rect{})
	// A keyboard has Ctrl+F and the field menu has Find on page. A phone needs
	// a link it can tap.
	if form := s.ActiveForm(); form != nil && len(form.FieldStates()) > 0 && s.phone() && right >= formX+5 {
		right -= 4
		s.findLink.Layout(ctx, ui.Rect{X: right, Y: s.descriptionRow(), W: 4, H: 1})
		right -= 2
	}
	parts := s.paneTitleParts()
	if !s.windowNavigation && len(parts) <= 1 && s.phone() && right >= formX+10 {
		s.categoriesLink.Layout(ctx, ui.Rect{X: formX, Y: s.descriptionRow(), W: 10, H: 1})
	}
	s.groupLink.Layout(ctx, ui.Rect{})
	s.clearLink.Layout(ctx, ui.Rect{})
	if n := s.selectionCount(); n > 0 {
		s.categoriesLink.Layout(ctx, ui.Rect{})
		s.findLink.Layout(ctx, ui.Rect{})
		label := fmt.Sprintf("Actions for %d", n)
		if formW < 23 {
			label = fmt.Sprintf("%d selected", n)
		}
		s.groupLink.SetLabel(label)
		row := min(s.descriptionRow(), contentY-1)
		s.groupLink.Layout(ctx, ui.Rect{X: formX, Y: row, W: min(rendering.VisibleWidth(label), max(1, formW-7)), H: 1})
		s.clearLink.Layout(ctx, ui.Rect{X: formX + max(0, formW-5), Y: row, W: min(5, formW), H: 1})
	}
	parents := 0
	switch {
	case !s.groupLink.Bounds().Empty() && s.dockHeaderInset == 0:
		parts = nil
	case len(parts) > 1:
		if !s.Busy() {
			parents = len(parts) - 1
		}
	case s.dockHeaderInset > 0 || s.windowNavigation:
		parts = []string{s.pageName()}
	default:
		parts = nil
	}
	s.backButton.Layout(ctx, ui.Rect{})
	titleX, titleW := formX, formW
	if s.windowed && formW >= 20 && s.selectionCount() == 0 && s.HasParent() {
		w := s.backButton.Measure(ctx, ui.Loose(formW, 1)).W
		s.backButton.Layout(ctx, ui.Rect{X: formX, Y: topPad, W: w, H: 1})
		titleX, titleW = formX+w, formW-w
	}
	if s.descriptionRow() == topPad {
		titleW = max(1, right-titleX)
	}
	if label := s.scopeLabel(); label != "" {
		titleW -= min(rendering.VisibleWidth(label)+2, titleW/2)
	}
	// Keep the current page and its nearest parent readable. Empty ancestors
	// occupy no cells but preserve the exact destination of each tap.
	sep := s.breadcrumbSeparator()
	if last := len(parts) - 1; last > 0 {
		remaining := titleW - rendering.VisibleWidth(parts[last])
		for i := last - 1; i >= 0; i-- {
			remaining -= rendering.VisibleWidth(sep)
			if remaining <= 0 || i < last-1 && rendering.VisibleWidth(parts[i]) > remaining {
				parts[i] = ""
			} else {
				parts[i] = rendering.TruncateVisual(parts[i], remaining, "…")
			}
			remaining -= rendering.VisibleWidth(parts[i])
		}
	}
	s.breadcrumb.SetTrail(parts, sep, "settings.breadcrumb.back", parents)
	s.breadcrumb.SetAppearance(s.tokens, pageSurface, ui.ColorFg, true)
	title := ui.Rect{}
	if len(parts) > 0 {
		title = ui.Rect{X: titleX, Y: topPad, W: titleW, H: min(1, max(0, r.H-topPad))}
	}
	s.breadcrumb.Layout(ctx, title)
}

// footer resolves what the active page publishes to its bottom rows.
func (s *WorkspaceSettingsSurface) footer() pageFooter {
	footer := pageFooter{ink: ui.ColorWarning}
	if s.model == nil {
		return footer
	}
	switch {
	case s.remoteTab() == "access":
		footer.bar = s.remote.actions
		state := &s.model.remoteAccess
		if s.pairingPage() {
			footer.bar = nil // the page has its own buttons, below the question
		} else if state.listening() && state.view.Pairing.Open {
			footer.notice, footer.ink = s.remote.pair.Clock(), ui.ColorMuted
		}
	case s.remoteDetail():
		footer.bar = s.remote.actions
	case s.agentsOpen() && s.agents.draft != nil:
		footer.bar, footer.origin, footer.notice = s.agents.bar, s.agents.Bounds(), s.agents.notice
	case s.lspServersOpen() && (s.lsp.draft != nil || s.lsp.detail != nil || s.model.codeTools.preview != nil):
		footer.bar, footer.origin = s.lsp.bar, s.lsp.Bounds()
		footer.notice, footer.ink = s.lsp.notice, ui.ColorError
		if s.lsp.draft == nil {
			footer.notice, footer.ink = s.model.codeTools.notice, ui.ColorMuted
		}
	case s.capabilitiesOpen() && (s.capCatalog.edit != "" || s.capCatalog.detail):
		footer.bar, footer.origin = s.capCatalog.bar, s.capCatalog.Bounds()
		footer.notice, footer.ink = s.capCatalog.notice()
	case s.accountsOpen():
		if s.model.accountEditor != nil {
			footer.bar = s.accountEditorBar
		}
		switch {
		case s.model.accountError != "":
			footer.notice, footer.ink = s.model.accountError, ui.ColorError
		case s.model.accountBusy:
			footer.notice, footer.ink = "Saving account…", ui.ColorMuted
		case s.model.accountEditor.routingOpen():
			footer.notice, footer.ink = s.model.accountEditor.routing.directoryNotice, ui.ColorMuted
		}

	}
	if footer.bar != nil && footer.bar.Empty() {
		footer.bar = nil
	}
	return footer
}

// hasLocalActions reports when the page itself lays out bottom action rows.
func (s *WorkspaceSettingsSurface) hasLocalActions() bool {
	switch {
	case s.remoteList():
		return !s.remote.actions.Empty()
	case s.accountsOpen() && s.model.accountEditor == nil:
		return true
	case s.agentsOpen() && s.agents.draft == nil:
		return true
	case s.lspServersOpen() && !s.lsp.inDetail():
		return !s.lsp.bar.Empty()
	case s.capabilitiesOpen():
		return !s.capCatalog.inItem()
	}
	return false
}

// layoutCatalogActions keeps every catalog's first button left-aligned and
// anchors its last action row just above the shared settings footer.
func (s *WorkspaceSettingsSurface) layoutCatalogActions(ctx ui.LayoutContext, x, width, bottom int, groups ...*ui.ActionBar) int {
	gap := s.tokens.ButtonGap()
	widths := make([]int, len(groups))
	rows := make([]int, len(groups))
	row, used := 0, 0
	for i, group := range groups {
		w := group.Measure(ctx, ui.Loose(1024, 1)).W
		if used > 0 && used+gap+w > width {
			row++
			used = 0
		}
		rows[i], widths[i] = row, min(w, width)
		if used > 0 {
			used += gap
		}
		used += widths[i]
	}
	first := bottom - row
	used = 0
	previous := -1
	for i, group := range groups {
		if rows[i] != previous {
			used = 0
		} else {
			used += gap
		}
		group.Layout(ctx, ui.Rect{X: x + used, Y: first + rows[i], W: widths[i], H: 1})
		used += widths[i]
		previous = rows[i]
	}
	return first
}

func (s *WorkspaceSettingsSurface) topPad() int {
	if s.windowed || s.Bounds().H <= 20 && s.dockHeaderInset == 0 {
		return 0
	}
	pad := 1
	if s.tokens != nil {
		pad = s.tokens.FormTitlePad()
	}
	return max(1, pad)
}

func (s *WorkspaceSettingsSurface) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	bg := cell.NoColor
	if s.tokens != nil {
		bg = s.tokens.Color(pageSurface)
	}
	ui.FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	ox, oy := originX+r.X, originY+r.Y
	if s.finder != nil {
		return
	}
	if s.finger {
		s.paintPhoneHeader(buf, ox, oy, bg)
	} else {
		s.paintPageHeader(buf, ox, oy, bg)
	}
	if s.remoteList() {
		s.paintRemoteList(buf, ox, oy)
	}
	if s.accountsOpen() {
		table := s.accounts.Bounds()
		if s.model.accountEditor == nil && len(s.model.accounts) == 0 {
			s.paintEmptyState(buf, ox+table.X, oy+table.Y+1, table.W, table.H-1, "No accounts yet", "Choose Add account to sign in or use an API key.", bg)
		} else if s.model.accountEditor == nil && len(s.model.accountRows()) == 0 {
			s.paintEmptyState(buf, ox+table.X, oy+table.Y+1, table.W, table.H-1, "No matching accounts", "Clear the search to see every account.", bg)
		}
	}
	s.paintStatus(buf, ox, oy, bg)
}

// NeedsFrame keeps the window animating while a live capability search runs.
func (s *WorkspaceSettingsSurface) NeedsFrame() bool { return s.NeedsAnimation() }

// NeedsAnimation asks for frame-rate ticks while a store search or the
// Language Tools read moves its progress rule, or a plan usage read shows
// its activity dots; the idle cadence would step them at two frames a second.
func (s *WorkspaceSettingsSurface) NeedsAnimation() bool {
	return s.model != nil && (s.capabilitiesOpen() && s.capCatalog.searching() || s.lspServersOpen() && s.lsp.loading() ||
		s.accountsOpen() && s.model.accountEditor != nil && s.model.planUsage.reading)
}

// formPageOpen reports whether the content pane shows the shared settings
// form: an ordinary preference page or the account editor.
func (s *WorkspaceSettingsSurface) formPageOpen() bool {
	if s.model == nil || s.remoteList() || s.agentsOpen() || s.capabilitiesOpen() || s.lspServersOpen() {
		return false
	}
	return !s.accountsOpen() || s.model.accountEditor != nil
}

// phone reports the phone layout: 60 usable columns or less. Touch needs
// visible links there for what a keyboard does with Ctrl+F and Esc.
func (s *WorkspaceSettingsSurface) phone() bool { return s.Bounds().W <= 60 }

// The dock owns the right edge of its title. Other placements put the
// page actions on the same row as the breadcrumb, never in the gap.
func (s *WorkspaceSettingsSurface) descriptionRow() int {
	if s.dockHeaderInset > 0 {
		return s.topPad() + 2
	}
	return s.topPad()
}

// A title, breadcrumb or compact navigator is followed by one empty row.
// A plain tab already has a title outside the page. A selection toolbar
// replaces its padding without moving the collection under the pointer.
func (s *WorkspaceSettingsSurface) bodyStart() int {
	y := s.topPad() + 2
	if s.dockHeaderInset > 0 {
		if s.showReset() || s.phone() || s.selectionCount() > 0 {
			y++
		}
	} else if !s.windowed && !s.phone() && !s.showReset() && len(s.paneTitleParts()) <= 1 && s.scopeLabel() == "" {
		y = max(1, s.topPad())
	}
	if line, _ := s.headerLine(); line != "" && s.selectionCount() == 0 {
		y += 2 // the line and a blank row
	}
	return y
}

// paintPageHeader draws only context the tab does not already provide.
func (s *WorkspaceSettingsSurface) paintPageHeader(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	x, w, y := ox+s.contentRect.X, s.contentRect.W, oy+s.topPad()
	if w <= 0 || !s.groupLink.Bounds().Empty() {
		return
	}
	if label := s.scopeLabel(); label != "" {
		used := s.backButton.Bounds().W
		if title := s.breadcrumb.TextWidth(); title > 0 {
			used += title + 2
		} else if nav := s.categoriesLink.Bounds(); !nav.Empty() && nav.Y == s.topPad() {
			used += nav.W + 2
		}
		end := w
		for _, link := range []*headerLink{s.reset, s.findLink} {
			if r := link.Bounds(); !r.Empty() && r.Y == s.topPad() {
				end = min(end, r.X-s.contentRect.X-2)
			}
		}
		buf.WriteString(x+used, y, rendering.TruncateVisual(label, max(0, end-used), "…"), s.tokens.Color(ui.ColorMuted), bg, 0)
	}
	if line, ink := s.headerLine(); line != "" {
		buf.WriteString(x, oy+s.bodyStart()-2, rendering.TruncateVisual(line, w, "…"), s.tokens.Color(ink), bg, 0)
	}
}

// scopeLabel names the workspace whose values a Workspace page changes. An
// Application page needs no label: it is the default.
func (s *WorkspaceSettingsSurface) scopeLabel() string {
	if s.model.Scope() != setting.ScopeWorkspace || s.workspaceName == "" || s.accountsOpen() {
		return ""
	}
	return "Workspace: " + s.workspaceName
}

// headerLine keeps validation, operation state and workspace provenance on the page.
func (s *WorkspaceSettingsSurface) headerLine() (string, ui.SemanticColor) {
	switch {
	case s.model.saveFailed != "":
		return s.model.saveFailed, ui.ColorError
	case s.model.SaveError() != "":
		// A value to correct is guidance, not a failure.
		return s.model.SaveError(), ui.ColorWarning
	case s.model.SaveProgress() != "":
		return s.model.SaveProgress(), ui.ColorMuted
	case s.model.Scope() == setting.ScopeApplication && s.model.workspaceOverridesPage(s.model.selected) && !s.editorOpen():
		return railWorkspaceMarker.Prefix(s.tokens.NerdFont(), "This workspace changes some of these values."), ui.ColorMuted
	}
	// Keep changing state in the page, not instructions next to the breadcrumb.
	if s.lspServersOpen() && (s.lsp.detail != nil || s.lsp.project.Checked() && s.lsp.draft == nil && (s.model.codeTools.inventory.Project.Limited || s.model.codeTools.inventory.Project.State != insight.AssemblyReady)) {
		return s.pageHint(), ui.ColorMuted
	}
	return "", ui.ColorMuted
}

// paintEmptyState draws the state of a collection without rows (ui.EmptyState).
func (s *WorkspaceSettingsSurface) paintEmptyState(buf *surface.CellBuffer, x, y, w, h int, title, body string, bg cell.Color) {
	if w <= 0 || h <= 0 {
		return
	}
	ui.EmptyState{Icon: s.emptyIcon(title), Title: title, Hint: body}.Paint(buf, 0, 0, ui.Rect{X: x, Y: y, W: w, H: h}, s.tokens, bg, s.finger)
}

// emptyIcon is a magnifier while a search hides the rows, else the page's own.
func (s *WorkspaceSettingsSurface) emptyIcon(title string) ui.ActionIcon {
	if strings.HasPrefix(title, "No match") || strings.HasPrefix(title, "Search") || strings.HasPrefix(title, "Find ") || strings.Contains(title, " matches") {
		return ui.NoMatches.Icon
	}
	if s.capCatalog != nil && s.capabilitiesOpen() {
		return s.capCatalog.kindIcon()
	}
	return ui.ActionIcon{Nerd: pageIcons[PageAccounts]}
}

// FieldHint is the current form's help for the shared shell footer. Invalid
// fields already show their errors next to the value; do not add a competing
// hint. Page guidance is the fallback for collections and navigation.
func (s *WorkspaceSettingsSurface) FieldHint(focused ui.ComponentID) string {
	if f := s.finder; f != nil {
		if item, ok := f.list.Selected(); ok {
			return item.Tooltip
		}
		return ""
	}
	form := s.ActiveForm()
	if s.remoteAdmin() && s.model.saveFailed != "" {
		return s.model.saveFailed
	}
	if s.remoteList() {
		if s.remoteTab() == "https" {
			return "Open a certificate to check its identity and use it."
		}
		return "Enter shows details. Shift+F10 opens actions."
	}
	if form == nil || form.ID() != focused {
		return s.pageHint()
	}
	field := form.HelpField()
	if field != nil && field.HasErrors() {
		return ""
	}
	if field == nil || field.DescriptionImportant || field.Description == "" {
		return s.pageHint()
	}
	return field.Description
}

// paintStatus fills the local operation-notice row. Field guidance is painted
// by the shell footer, and validation remains beside the field.
func (s *WorkspaceSettingsSurface) paintStatus(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	rect := s.statusRect
	if rect.Empty() {
		return
	}
	footer := s.footer()
	text := strings.Join(strings.Fields(footer.notice), " ")
	if text == "" {
		return
	}
	buf.WriteString(ox+rect.X, oy+rect.Y, rendering.TruncateVisual(text, rect.W, "…"), s.tokens.Color(footer.ink), bg, 0)
}

// Handle receives keys bubbled from focused children.
//
// Tab order: the header's reset link (when shown) → the page content → an
// editor's actions (when shown) → back to the start. Shift+Tab reverses.
// Esc goes back out of an open detail or editor; at a page's root it does
// nothing here, and closing belongs to the tab.
func (s *WorkspaceSettingsSurface) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.model == nil {
		return ui.EventResult{}
	}
	if s.model.locked() {
		return ui.EventResult{Handled: true}
	}
	if s.finder != nil {
		return s.findKey(ctx, evt)
	}
	// Custom events (paste, file drops) belong to the focused text control.
	// Rejecting them here left the value inserted but the horizontal
	// viewport stale until the next arrow key forced a re-layout.
	if !evt.IsKey() && evt.Kind != ui.EventCustom {
		return ui.EventResult{}
	}
	if evt.Kind == ui.EventCustom {
		if s.form != nil {
			return s.form.Handle(ui.EventContext{}, evt)
		}
		return ui.EventResult{}
	}
	if s.remoteList() {
		switch evt.Key.Code {
		case tea.KeyTab:
			if evt.Key.Mod.Contains(tea.ModShift) {
				s.focusID(s.remote.search.ID())
			} else {
				s.focusID(s.remote.actions.ID())
			}
			return remoteChanged(nil)
		case tea.KeyDelete:
			return s.remoteCatalogAction(ui.Action{ID: "settings.remote.remove"})
		case tea.KeyF5:
			return s.remoteCatalogAction(ui.Action{ID: "settings.remote.reload"})
		}
	}
	if evt.Key.Code == tea.KeyEsc {
		return s.cancelSettings()
	}
	return ui.EventResult{}
}

// HandleAction routes actions from the mounted controls to their Settings page.
func (s *WorkspaceSettingsSurface) HandleAction(ctx ui.EventContext, action ui.Action) ui.EventResult {
	if s.model != nil && s.model.locked() {
		return ui.EventResult{Handled: true}
	}
	if strings.HasPrefix(string(action.ID), "settings.capability.") {
		return s.capCatalog.HandleAction(ui.EventContext{}, action)
	}
	if action.ID == "settings.certificate.clear-ca" || action.ID == "settings.certificate.clear-client" {
		return s.clearCertificateFiles(action.ID == "settings.certificate.clear-client")
	}
	if field, ok := strings.CutPrefix(string(action.ID), pickCertificatePrefix); ok {
		return s.certificateFileChoice(field)
	}
	if s.remoteAdmin() {
		switch action.ID {
		case "tabs.activate":
			if s.pairingPage() {
				return ui.EventResult{Handled: true}
			}
			id, _ := action.Payload.(string)
			return s.switchRemoteTab(id, s.remote.tabs.ActivatedByPointer())
		case "tabs.enter":
			s.FocusForm()
			return remoteChanged(nil)
		case "form.exit.backward", "form.exit.forward":
			if s.footer().bar != nil && action.ID == "form.exit.forward" {
				s.FocusActions()
			} else {
				s.focusID(s.remote.tabs.ID())
			}
			return remoteChanged(nil)
		}
	}
	if strings.HasPrefix(string(action.ID), "settings.remote.") {
		return s.handleRemoteAccessAction(action)
	}
	if strings.HasPrefix(string(action.ID), "settings.code-tools.") {
		return s.handleCodeToolsAction(action)
	}
	switch action.ID {
	case ui.ActionToggleSection:
		if form := s.ActiveForm(); form != nil {
			id, _ := action.Payload.(string)
			form.ToggleSection(id)
			s.focusID(form.ID())
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case "settings.group":
		if first := s.firstMarked(); first != "" {
			msg := s.rowTarget(first)
			msg.Group = true
			return s.requestMenu(msg)
		}
		return ui.EventResult{Handled: true}
	case "settings.clear-group":
		return s.clearGroup()
	case "settings.categories":
		msg := CategoriesMsg{Target: s.model}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
	case "settings.find":
		return s.beginFind()
	case "settings.find.jump":
		return s.endFind(true)
	case "settings.find.back":
		return s.endFind(false)
	case rowMenuAction:
		switch row := action.Payload.(type) {
		case ui.VirtItem:
			return s.requestRowMenu(row.ID)
		case ui.TableRow:
			return s.requestRowMenu(row.ID)
		}
		return ui.EventResult{Handled: true}
	case "settings.breadcrumb.back":
		index, _ := action.Payload.(int)
		return s.backTo(index)
	case "settings.lsp.servers":
		return s.navigatePage(PageLanguageTools, "")
	case "form.changed":
		// Edits change footer geometry (clean/dirty/error), even when a
		// single-line control only invalidates paint. The surface owns those
		// status/button bounds; never wait for resize or a later focus move.
		invalidate := ui.InvalidateLayout | ui.InvalidatePaint
		if s.syncReplacedForm() {
			invalidate |= ui.InvalidateFocus
		}
		fieldID, _ := action.Payload.(string)
		if fieldID == "preset" {
			preview := ThemePreviewMsg{Target: s.model, Preset: s.model.value(catAppearance, "preset"), Change: s.model.ChangeSequence()}
			return ui.EventResult{
				Handled:    true,
				Invalidate: invalidate,
				Cmd:        func() tea.Msg { return preview },
			}
		}
		if frame, ok := s.model.framePreview(fieldID); ok {
			frame.Target = s.model
			return ui.EventResult{
				Handled:    true,
				Invalidate: invalidate,
				Cmd:        func() tea.Msg { return FramePreviewMsg(frame) },
			}
		}
		// Account connection changes rebuild their FormModel;
		// rebind the widget to paint the correct rows immediately.
		if s.model != nil && s.accountsOpen() && s.model.accountEditor != nil {
			changed := fieldID == accountFieldAuthType || fieldID == accountFieldProtocol || fieldID == openRouterScope
			if fieldID == accountFieldEndpoint && ((s.form.Field(openRouterNav) != nil) != s.model.accountEditor.routingAvailable() || s.model.agentModelsChanged(s.form.Field(accountFieldAgentModels) != nil)) {
				s.model.rebuildAccountsForm()
				changed = true
			}
			if changed {
				var cmd tea.Cmd
				if fieldID == openRouterScope {
					cmd = s.model.fetchOpenRouterDirectory()
				}
				s.refreshForm()
				return ui.EventResult{Handled: true, Invalidate: invalidate | ui.InvalidateFocus, Cmd: cmd}
			}
		}
		return ui.EventResult{Handled: true, Invalidate: invalidate}
	case "settings.account.connect":
		id, _ := action.Payload.(string)
		if s.accountsOpen() && s.model.chooseAccountConnection(strings.TrimPrefix(id, accountConnectPrefix)) {
			s.refreshForm()
			s.focusAccountStart()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case actionProxyCheck:
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: s.model.checkProxy()}
	case "settings.account.check":
		if !s.accountsOpen() {
			return ui.EventResult{Handled: true}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: s.model.checkAccountConnection()}
	case openRouterOpen:
		edit := s.model.accountEditor
		if !s.accountsOpen() || !edit.routingAvailable() || edit.connecting || s.model.accountBusy {
			return ui.EventResult{Handled: true}
		}
		edit.initOpenRouterEditor()
		edit.routing.open = true
		cmd := s.model.fetchOpenRouterDirectory()
		s.refreshForm()
		s.form.FocusField(openRouterScope)
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus, Cmd: cmd}
	case openRouterRemove:
		edit := s.model.accountEditor
		if !s.accountsOpen() || !edit.routingOpen() || s.model.accountBusy {
			return ui.EventResult{Handled: true}
		}
		edit.removeOpenRouterModel()
		cmd := s.model.fetchOpenRouterDirectory()
		s.model.accountError = ""
		s.refreshForm()
		s.form.FocusField(openRouterScope)
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus, Cmd: cmd}
	case "settings.account.begin-add":
		return s.openAccountEditor(true, "")
	case "settings.account.clone":
		return s.openAccountClone()
	case "settings.account.edit":
		return s.openAccountEditor(false, "")
	case "settings.account.cancel-edit":
		return s.backTo(0)
	case "settings.account.commit":
		if s.model.accountBusy || s.model.authWaitingID != "" || s.model.accountEditor != nil && s.model.accountEditor.connecting {
			return ui.EventResult{Handled: true}
		}
		change, err := s.model.accountEditChange()
		if err != nil {
			s.model.accountError = err.Error()
			if edit := s.model.accountEditor; edit != nil {
				if edit.routingOpen() && s.model.categories[catAccounts].Form.AnyErrors() {
					s.model.CancelOpenRouter()
					edit.routing.open = false
				}
				s.refreshForm()
				for _, field := range s.form.FieldStates() {
					if field.HasErrors() {
						s.form.FocusField(field.ID)
						s.FocusForm()
						break
					}
				}
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
		return s.submitAccountChange(change)
	case "settings.account.remove":
		if s.accounts.table.Marks().Count() > 0 && !s.model.accountBusy {
			return s.reviewAccountRows(s.accounts.table.MarkedRows())
		}
		if s.model.accountBusy {
			return ui.EventResult{Handled: true}
		}
		account, ok := s.model.accounts[s.model.accountID]
		if !ok {
			return ui.EventResult{Handled: true}
		}
		return s.requestPrompt(PromptMsg{Kind: PromptRemoveAccount, ID: account.ID, Label: setting.AccountName(s.model.accounts, account.ID)})
	case "settings.agent.confirm-remove":
		msg, ok := action.Payload.(PromptMsg)
		if !ok || msg.Kind != PromptRemoveAgent || !s.PromptRelevant(msg) {
			return ui.EventResult{Handled: true}
		}
		delete(s.model.agents.AgentProfiles, msg.ID)
		s.agents.notice = "Agent removed."
		s.agents.refreshRows()
		s.focusID(s.agents.table.ID())
		s.model.changed(false)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case "settings.account.confirm-remove-group":
		ids, _ := action.Payload.([]string)
		if s.model.accountBusy || len(ids) == 0 {
			return ui.EventResult{Handled: true}
		}
		s.accounts.table.Marks().Clear()
		s.model.accountRemovals, s.model.accountsRemoved = ids, 0
		return s.nextAccountRemoval()
	case "settings.agent.confirm-remove-group":
		msg, ok := action.Payload.(PromptMsg)
		if !ok || msg.Kind != PromptRemoveAgent || len(msg.IDs) == 0 || !s.PromptRelevant(msg) {
			return ui.EventResult{Handled: true}
		}
		for _, id := range msg.IDs {
			delete(s.model.agents.AgentProfiles, id)
		}
		s.agents.table.Marks().Clear()
		s.agents.notice = fmt.Sprintf("Removed %d agents.", len(msg.IDs))
		s.agents.refreshRows()
		s.focusID(s.agents.table.ID())
		s.model.changed(false)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case "settings.account.confirm-remove":
		id, _ := action.Payload.(string)
		if s.model.accountBusy || id == "" || id != s.model.accountID {
			return ui.EventResult{Handled: true}
		}
		change, err := s.model.accountSelectionChange("remove")
		if err != nil {
			return ui.EventResult{Handled: true}
		}
		change.RemovalPreview = setting.AccountRemovalPreview(s.accountRemovalSettings(), id)
		return s.submitAccountChange(change)
	case "settings.chatgpt.stop":
		if s.authBarShown() && s.model.authWaitingID != "" {
			s.CancelSignIn()
			s.model.rebuildAccountsForm()
			s.refreshForm()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case "settings.chatgpt.signin":
		if s.model.Scope() != setting.ScopeApplication || !s.authBarShown() || s.model.accountBusy || s.model.authWaitingID == s.model.accountEditor.draft.ID {
			return ui.EventResult{Handled: true}
		}
		target := s.model
		accountID, generation := target.SignInRequest()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		s.model.accountEditor.cancelSignIn = cancel
		s.model.authWaitingID = accountID
		s.model.accountError = ""
		delete(s.model.authErrors, accountID)
		s.model.rebuildAccountsForm()
		s.refreshForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: func() tea.Msg {
			defer cancel()
			creds, err := provider.SignInWithChatGPT(ctx, target.redeemSignIn)
			return ChatGPTSignInResultMsg{Target: target, AccountID: accountID, Generation: generation, Creds: creds, Err: err}
		}}
	case "settings.chatgpt.signout":
		if !s.authBarShown() || s.model.accountBusy || s.model.authWaitingID != "" {
			return ui.EventResult{Handled: true}
		}
		accountID := s.model.accountEditor.draft.ID
		target := s.model
		_, generation := target.SignInRequest()
		s.model.authWaitingID = ""
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ChatGPTSignOutMsg{Target: target, AccountID: accountID, Generation: generation} }}
	case "form.select.open":
		fieldID, _ := action.Payload.(string)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: s.model.OpenSelect(fieldID)}
	case "form.cancel":
		return s.cancelSettings()
	case "form.exit.backward":
		if s.accountsOpen() {
			if s.model.accountEditor != nil {
				s.accountEditorBar.FocusLast()
				s.focusID(s.controlID(WorkspaceSettingsEditorBarID))
			} else {
				s.FocusAccountList()
			}
		} else {
			s.focusBeforeContent()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "form.exit.forward":
		if s.accountsOpen() {
			if s.authBarShown() {
				s.accountAuthBar.FocusFirst()
				s.focusID(s.controlID(WorkspaceSettingsAuthBarID))
			} else if s.model.accountEditor != nil {
				s.focusID(s.controlID(WorkspaceSettingsEditorBarID))
			} else {
				s.focusID(s.controlID(WorkspaceSettingsAccountBarID))
			}
		} else {
			s.FocusActions()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.add.forward":
		s.FocusAccountList()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.add.backward":
		s.FocusAccountFilter()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.actions.forward":
		s.focusID(s.controlID(WorkspaceSettingsAccountMoreID))
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.actions.backward":
		s.FocusAccountList()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.more.forward":
		s.FocusStart()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.more.backward":
		s.focusID(s.controlID(WorkspaceSettingsAccountBarID))
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "account.editor.forward":
		s.FocusStart()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "account.editor.backward":
		if s.authBarShown() {
			s.accountAuthBar.FocusLast()
			s.focusID(s.controlID(WorkspaceSettingsAuthBarID))
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		s.form.FocusLast()
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "account.auth.forward":
		s.accountEditorBar.FocusFirst()
		s.focusID(s.controlID(WorkspaceSettingsEditorBarID))
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "account.auth.backward":
		s.form.FocusLast()
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case actionPlanManage, actionPlanRefresh, actionPlanReset, actionPlanResetConfirm:
		return s.handlePlanAction(action)
	case "settings.reset.next":
		s.form.FocusFirst()
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "settings.reset.previous", "actionbar.exit.backward":
		if action.ID == "settings.reset.previous" && s.footer().bar != nil {
			s.FocusActions()
		} else {
			s.form.FocusLast()
			s.FocusForm()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "actionbar.exit.forward":
		s.FocusStart()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "settings.reset":
		if !s.showReset() {
			return ui.EventResult{Handled: true}
		}
		edits, ok := s.model.PageResetEdits()
		if !ok {
			return ui.EventResult{Handled: true}
		}
		msg := ResetSectionMsg{Target: s.model, Scope: s.model.Scope(), Category: s.model.SelectedCategory(), Edits: edits}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
	case "settings.cancel":
		return s.cancelSettings()
	case "settings.discard.confirm":
		msg, ok := action.Payload.(PromptMsg)
		if !ok || !s.PromptRelevant(msg) {
			return ui.EventResult{Handled: true}
		}
		if msg.Kind == PromptDiscardSettings {
			s.CancelRemoteAccess()
			s.CancelCodeTools()
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CancelMsg{Target: s.model} }}
		}
		if msg.Kind != PromptDiscardEditor {
			return ui.EventResult{Handled: true}
		}
		if msg.agentEditor != nil {
			s.agents.closeDraft()
		} else if s.model.capabilityDraft != nil {
			s.capCatalog.leaveEditor()
		} else {
			s.model.cancelAccountEdit()
		}
		if next := msg.nextOpen; next != nil {
			return s.openCapabilityNavigation(*next)
		}
		s.refreshForm()
		if s.agentsOpen() {
			s.focusID(s.agents.table.ID())
		} else if s.accountsOpen() {
			s.FocusAccountList()
		} else {
			s.form.FocusFirst()
			s.FocusForm()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case ui.ActionSplitResize:
		return ui.EventResult{Handled: true}
	}
	return ui.EventResult{Action: &action}
}

func (s *WorkspaceSettingsSurface) openAccountEditor(create bool, providerID string) ui.EventResult {
	if !s.accountsOpen() || s.model.accountBusy {
		return ui.EventResult{Handled: true}
	}
	if err := s.model.beginAccountEdit(create, providerID); err != nil {
		s.model.accountError = err.Error()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	read := s.model.readPlanUsage()
	s.refreshForm()
	s.form.FocusFirst()
	s.FocusForm()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus, Cmd: read}
}

func (s *WorkspaceSettingsSurface) openAccountClone() ui.EventResult {
	if !s.accountsOpen() || s.model.accountBusy {
		return ui.EventResult{Handled: true}
	}
	if err := s.model.beginAccountClone(); err != nil {
		s.model.accountError = err.Error()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	s.refreshForm()
	s.form.FocusFirst()
	s.FocusForm()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
}

// focusAccountStart puts the caret where the chosen connection needs input:
// Sign in for ChatGPT, the key for a lab, the address for Custom.
func (s *WorkspaceSettingsSurface) focusAccountStart() {
	edit := s.model.accountEditor
	switch {
	case edit == nil:
		return
	case s.authBarShown():
		s.accountAuthBar.FocusFirst()
		s.focusID(s.controlID(WorkspaceSettingsAuthBarID))
		return
	case s.form.Field(accountFieldEndpoint) != nil && edit.draft.ProviderID == "custom":
		s.form.FocusField(accountFieldEndpoint)
	case s.form.Field(fieldAPIKey) != nil:
		s.form.FocusField(fieldAPIKey)
	default:
		s.form.FocusFirst()
	}
	s.FocusForm()
}

// FinishSignIn saves the account after a successful browser sign-in, so the
// person has nothing left to press. A saved account gets only its sign-in:
// other changes in the open editor stay there and wait for Update account.
func (s *WorkspaceSettingsSurface) FinishSignIn(msg ChatGPTSignInResultMsg) tea.Cmd {
	if s.model == nil || msg.Target != s.model || msg.Err != nil || msg.Creds == nil {
		return nil
	}
	edit := s.model.accountEditor
	if edit == nil || edit.draft.ID != msg.AccountID || edit.draft.OAuth == nil || edit.draft.OAuth.AccessToken != msg.Creds.AccessToken {
		return nil // stopped, or an older request
	}
	if edit.isNew || edit.original == nil {
		return s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.commit"}).Cmd
	}
	if s.model.accountBusy || edit.original.Connection.AuthType != provider.AuthChatGPT {
		return nil // the sign-in belongs to a connection that is not saved yet
	}
	after := provider.CloneAccount(*edit.original)
	after.OAuth = new(*msg.Creds)
	change := setting.AccountChange{ID: after.ID, ProviderID: after.ProviderID, Before: edit.original, After: &after}
	full, err := s.model.accountEditChange()
	edit.signInOnly = err != nil || !reflect.DeepEqual(*full.After, after) || full.ForgetCompaction
	return s.submitAccountChange(change).Cmd
}

func (s *WorkspaceSettingsSurface) submitAccountChange(change setting.AccountChange) ui.EventResult {
	s.model.accountBusy = true
	s.model.accountError = ""
	s.model.rebuildAccountsForm()
	s.refreshForm()
	s.syncAccountControls()
	owner := s.model
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: func() tea.Msg {
		return AccountChangeMsg{Target: owner, Change: change}
	}}
}

func (s *WorkspaceSettingsSurface) requestPrompt(msg PromptMsg) ui.EventResult {
	owner := s.model
	msg.Target, msg.scope = owner, owner.Scope()
	switch msg.Kind {
	case PromptRemoveAgent:
		if len(msg.IDs) > 0 {
			msg.beforeAgents = make(map[string][]byte, len(msg.IDs))
			for _, id := range msg.IDs {
				if msg.beforeAgents[id] = owner.agentProfileBytes(id); msg.beforeAgents[id] == nil {
					return ui.EventResult{Handled: true}
				}
			}
			break
		}
		msg.beforeAgent = owner.agentProfileBytes(msg.ID)
		if msg.beforeAgent == nil {
			return ui.EventResult{Handled: true}
		}
	case PromptRemoveAccount:
		if len(msg.IDs) > 0 {
			msg.beforeAccounts = make(map[string]provider.Account, len(msg.IDs))
			for _, id := range msg.IDs {
				msg.beforeAccounts[id] = provider.CloneAccount(owner.accounts[id])
			}
			msg.AccountUses = s.groupAccountUses(msg.IDs)
			break
		}
		before := provider.CloneAccount(owner.accounts[msg.ID])
		msg.beforeAccount = &before
		msg.AccountUses = setting.AccountUses(s.accountRemovalSettings(), msg.ID)
	case PromptDiscardEditor, PromptDiscardSettings:
		msg.Label = s.unfinishedEditor()
		if msg.Kind == PromptDiscardSettings || s.agentsOpen() && s.agents.dirty() {
			msg.agentEditor = s.agents.draft
			msg.agentDraft = formDraftBytes(s.agents.draft)
		}
		if msg.Kind == PromptDiscardSettings {
			msg.serverEditor, msg.serverDraft = s.lsp.draft, formDraftBytes(s.lsp.draft)
		}
		if owner.capabilityDraft != nil || msg.Kind == PromptDiscardSettings {
			msg.capabilityForm = owner.capabilityDraft
			msg.capabilityEditor = s.capCatalog
			msg.capabilityDraft = formDraftBytes(owner.capabilityDraft)
		}
		if owner.accountEditor != nil {
			owner.storeAccountForm()
			msg.accountEditor = owner.accountEditor
			msg.routingRevision = owner.accountEditor.routingRevision()
			draft := provider.CloneAccount(owner.accountEditor.draft)
			msg.accountDraft = &draft
		}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg {
		return msg
	}}
}

// reviewAccountRows asks once to remove every selected account.
func (s *WorkspaceSettingsSurface) reviewAccountRows(rows []ui.TableRow) ui.EventResult {
	var ids []string
	for _, row := range rows {
		if _, ok := s.model.accounts[row.ID]; ok {
			ids = append(ids, row.ID)
		}
	}
	switch len(ids) {
	case 0:
		return ui.EventResult{Handled: true}
	case 1:
		// The check stays until the account is gone: Keep account returns
		// to the same selection.
		s.model.selectAccount(ids[0])
		s.syncAccountControls()
		return s.requestPrompt(PromptMsg{Kind: PromptRemoveAccount, ID: ids[0], Label: setting.AccountName(s.model.accounts, ids[0])})
	}
	return s.requestPrompt(PromptMsg{Kind: PromptRemoveAccount, IDs: ids, Label: fmt.Sprintf("%d accounts", len(ids))})
}

// reviewAgentRows asks once to remove every selected reusable agent.
func (s *WorkspaceSettingsSurface) reviewAgentRows(rows []ui.TableRow) ui.EventResult {
	var ids []string
	for _, row := range rows {
		if id, ok := strings.CutPrefix(row.ID, "profile/"); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ui.EventResult{Handled: true}
	}
	return s.requestPrompt(PromptMsg{Kind: PromptRemoveAgent, IDs: ids, Label: fmt.Sprintf("%d agents", len(ids))})
}

// groupAccountUses lists what removing each account changes, under the
// account's name.
func (s *WorkspaceSettingsSurface) groupAccountUses(ids []string) []string {
	saved := s.accountRemovalSettings()
	var lines []string
	for _, id := range ids {
		lines = append(lines, setting.AccountName(s.model.accounts, id)+":")
		uses := setting.AccountUses(saved, id)
		if len(uses) == 0 {
			uses = []string{"No settings use it."}
		}
		for _, use := range uses {
			lines = append(lines, "  "+use)
		}
	}
	return lines
}

// nextAccountRemoval asks the core to remove the next confirmed account.
func (s *WorkspaceSettingsSurface) nextAccountRemoval() ui.EventResult {
	m := s.model
	for len(m.accountRemovals) > 0 {
		id := m.accountRemovals[0]
		m.accountRemovals = m.accountRemovals[1:]
		if _, ok := m.accounts[id]; !ok {
			continue
		}
		m.accountID = id
		change, err := m.accountSelectionChange("remove")
		if err != nil {
			continue
		}
		change.RemovalPreview = setting.AccountRemovalPreview(s.accountRemovalSettings(), id)
		return s.submitAccountChange(change)
	}
	return ui.EventResult{Handled: true}
}

// ContinueAccountRemovals removes the next account of a confirmed group
// after the core removed the previous one. When the group is complete it
// returns the text that reports the result.
func (s *WorkspaceSettingsSurface) ContinueAccountRemovals() (tea.Cmd, string) {
	m := s.model
	if m == nil || m.accountBusy {
		return nil, ""
	}
	if len(m.accountRemovals) > 0 {
		return s.nextAccountRemoval().Cmd, ""
	}
	removed := m.accountsRemoved
	m.accountsRemoved = 0
	if removed > 1 {
		return nil, fmt.Sprintf("Removed %d accounts.", removed)
	}
	return nil, "Account removed."
}

// Account removal writes the application layer, not a Settings draft.
func (s *WorkspaceSettingsSurface) accountRemovalSettings() setting.App {
	saved := s.model.appDefaults
	saved.Accounts = s.model.accounts
	saved.Capabilities.WebSearchRoutes = s.capCatalog.savedWebSearchRoutes()
	return saved
}

// PromptRelevant rejects queued actions from a closed, replaced, or switched
// settings page before opening another modal window above it.
func (s *WorkspaceSettingsSurface) PromptRelevant(msg PromptMsg) bool {
	if s.model == nil || s.model != msg.Target || s.model.accountBusy || s.model.locked() {
		return false
	}
	switch msg.Kind {
	case PromptRemoveCodeTools:
		return s.codeToolsPromptRelevant(msg)
	case PromptRevokeRemoteDevice:
		return s.remoteRevokeRelevant(msg)
	case PromptPlanReset:
		current, ok := s.model.planResetPrompt()
		return ok && s.accountsOpen() && msg.PlanReset != nil && current == *msg.PlanReset
	case PromptRemoveAgent:
		if len(msg.IDs) > 0 {
			if !s.agentsOpen() || s.model.Scope() != msg.scope || s.agents.draft != nil {
				return false
			}
			for _, id := range msg.IDs {
				if !slices.Equal(s.model.agentProfileBytes(id), msg.beforeAgents[id]) {
					return false
				}
			}
			return true
		}
		row, selected := s.agents.table.Selected()
		return s.agentsOpen() && s.model.Scope() == msg.scope && s.agents.draft == nil && s.agents.table.Marks().Count() == 0 &&
			selected && row.ID == "profile/"+msg.ID && msg.beforeAgent != nil && slices.Equal(s.model.agentProfileBytes(msg.ID), msg.beforeAgent)
	case PromptRemoveAccount:
		if len(msg.IDs) > 0 {
			if !s.accountsOpen() || len(s.model.accountRemovals) > 0 {
				return false
			}
			for _, id := range msg.IDs {
				current, ok := s.model.accounts[id]
				if !ok || !reflect.DeepEqual(current, msg.beforeAccounts[id]) {
					return false
				}
			}
			return slices.Equal(msg.AccountUses, s.groupAccountUses(msg.IDs))
		}
		current, ok := s.model.accounts[msg.ID]
		return ok && s.accountsOpen() && s.model.accountID == msg.ID && msg.beforeAccount != nil && reflect.DeepEqual(current, *msg.beforeAccount) &&
			slices.Equal(msg.AccountUses, setting.AccountUses(s.accountRemovalSettings(), msg.ID))
	case PromptDiscardEditor:
		if msg.scope != s.model.Scope() {
			return false
		}
		if msg.agentEditor != nil {
			return s.agentsOpen() && s.agents.draft == msg.agentEditor && s.agents.dirty() &&
				reflect.DeepEqual(formDraftBytes(s.agents.draft), msg.agentDraft)
		}
		if s.model.capabilityDraft != nil && msg.capabilityForm == s.model.capabilityDraft && msg.capabilityEditor == s.capCatalog {
			return reflect.DeepEqual(formDraftBytes(s.model.capabilityDraft), msg.capabilityDraft)
		}
		if s.accountsOpen() && s.model.accountEditor != nil && s.model.accountEditor == msg.accountEditor && msg.accountDraft != nil {
			s.model.storeAccountForm()
			return s.model.accountEditor.routingRevision() == msg.routingRevision && reflect.DeepEqual(s.model.accountEditor.draft, *msg.accountDraft)
		}
		return false
	case PromptDiscardSettings:
		return msg.Label != "" && s.unfinishedEditor() == msg.Label && s.closeDraftsRelevant(msg)
	case PromptRemoveCapability:
		return s.capabilitiesOpen() && s.capCatalog.removalRelevant(msg)
	case PromptRemoveSearchMethod:
		_, saved := s.capCatalog.savedWebSearchRoute(msg.ID)
		return s.capabilitiesOpen() && msg.capabilityEditor == s.capCatalog && s.capCatalog.builtinWebOpen() && saved && msg.CapabilityAction != nil &&
			reflect.DeepEqual(msg.capabilityDraft, s.capCatalog.entityBytes(s.capCatalog.id)) && s.model.capabilityPending == nil
	}
	return false
}

func (s *WorkspaceSettingsSurface) closeDraftsRelevant(msg PromptMsg) bool {
	if s.model.accountEditor != msg.accountEditor || s.agents.draft != msg.agentEditor ||
		s.lsp.draft != msg.serverEditor || s.model.capabilityDraft != msg.capabilityForm ||
		s.capCatalog != msg.capabilityEditor {
		return false
	}
	if s.model.accountEditor != nil {
		s.model.storeAccountForm()
		if msg.accountDraft == nil || s.model.accountEditor.routingRevision() != msg.routingRevision || !reflect.DeepEqual(s.model.accountEditor.draft, *msg.accountDraft) {
			return false
		}
	}
	return reflect.DeepEqual(formDraftBytes(s.agents.draft), msg.agentDraft) &&
		reflect.DeepEqual(formDraftBytes(s.lsp.draft), msg.serverDraft) &&
		reflect.DeepEqual(formDraftBytes(s.model.capabilityDraft), msg.capabilityDraft)
}

// cancelAccountEdit returns to the connection choice or the account list.
func (s *WorkspaceSettingsSurface) cancelAccountEdit() ui.EventResult {
	if s.model.accountBusy {
		return ui.EventResult{Handled: true}
	}
	// The second wizard step goes back to the choice and keeps the draft.
	if e := s.model.accountEditor; e != nil && e.isNew && !e.clone && !e.connecting {
		s.model.stopSignIn()
		e.connecting = true
		s.refreshForm()
		s.form.FocusField(accountConnectPrefix + e.seedID)
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
	}
	s.model.cancelAccountEdit()
	s.refreshForm()
	s.FocusAccountList()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
}

// backTo returns to the breadcrumb level at index. Each level is one Esc, so
// a click and the keyboard leave a detail the same way.
func (s *WorkspaceSettingsSurface) backTo(index int) ui.EventResult {
	result := ui.EventResult{Handled: true}
	for depth := len(s.paneTitleParts()) - 1; depth > max(0, index); {
		step := s.cancelSettings()
		next := len(s.paneTitleParts()) - 1
		if !step.Handled || next >= depth {
			break
		}
		result.Invalidate |= step.Invalidate
		if step.Action != nil {
			result.Action = step.Action
		}
		if step.Cmd != nil {
			result.Cmd = tea.Batch(result.Cmd, step.Cmd)
		}
		depth = next
	}
	return result
}

// cancelSettings is Esc: an open detail or editor goes back to its list. At a
// page's root Esc does nothing; closing belongs to the tab.
func (s *WorkspaceSettingsSurface) cancelSettings() ui.EventResult {
	if s.finder != nil {
		return s.endFind(false)
	}
	if s.remoteDetail() {
		return s.remoteCatalogAction(ui.Action{ID: "settings.remote.back"})
	}
	if s.capabilitiesOpen() && (s.capCatalog.detail || s.capCatalog.edit != "") {
		return s.capCatalog.back()
	}
	if _, own := s.agents.pinned(); s.agents.draft != nil && !own {
		s.model.SelectCategory(catAgents)
		s.syncModel()
		return s.agents.back()
	}
	if s.model.accountBusy {
		return ui.EventResult{Handled: true}
	}
	if s.accountsOpen() {
		if edit := s.model.accountEditor; edit != nil {
			if edit.routingOpen() {
				s.model.CancelOpenRouter()
				edit.routing.open = false
				s.model.storeAccountForm()
				if !edit.routingAvailable() {
					s.model.rebuildAccountsForm()
				}
				s.refreshForm()
				s.form.FocusField(openRouterNav)
				s.FocusForm()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
			}
			return s.cancelAccountEdit()
		}
	}
	if s.lspServersOpen() && s.lsp.draft != nil {
		return s.lsp.back()
	}
	if s.lspServersOpen() && (s.lsp.detail != nil || s.model.codeTools.preview != nil) {
		return s.lsp.backTool()
	}
	return ui.EventResult{}
}

func (s *WorkspaceSettingsSurface) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: s.TabTitle() + " settings"}
}

type settingsTableFilter struct {
	ui.Base
	field *ui.FilterField
	owner *WorkspaceSettingsSurface
}

// TextEditor is the search text: clipboard commands and the keyboard of a
// phone act on it.
func (s *settingsTableFilter) TextEditor() ui.TextClipboardTarget { return s.field.TextEditor() }

func (s *settingsTableFilter) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return s.field.Measure(ctx, cs)
}
func (s *settingsTableFilter) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (s *settingsTableFilter) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	s.field.Paint(buf, ox+s.Bounds().X, oy+s.Bounds().Y, ctx)
}
func (s *settingsTableFilter) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.owner == nil || s.owner.model == nil {
		return s.field.Handle(ctx, evt)
	}
	if s.owner.model.Saving() {
		return ui.EventResult{Handled: true}
	}
	if evt.IsKey() {
		switch evt.Key.Code {
		case tea.KeyTab:
			if evt.Key.Mod.Contains(tea.ModShift) {
				s.owner.focusBeforeContent()
			} else {
				s.owner.focusID(s.owner.controlID(WorkspaceSettingsAddID))
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyDown, tea.KeyEnter:
			s.owner.FocusAccountList()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	result := s.field.Handle(ctx, evt)
	if s.owner.model.accountQuery != s.field.Value() {
		s.owner.model.accountQuery = s.field.Value()
		s.owner.accounts.syncRows()
		s.owner.accounts.table.ResetResults()
		s.owner.syncAccountControls()
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return result
}
func (s *settingsTableFilter) Semantics() ui.Semantics       { return s.field.Semantics() }
func (s *settingsTableFilter) SetTokens(tokens *ui.TokenSet) { s.field.SetTokens(tokens) }

type settingsAccountTable struct {
	ui.Base
	table   *ui.Table
	owner   *WorkspaceSettingsSurface
	columns int
	tokens  *ui.TokenSet
	hover   *accountAgentHover
}

func (s *settingsAccountTable) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return s.table.Measure(ctx, cs)
}
func (s *settingsAccountTable) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	// A resize reflows the rows, so an anchored list would point at the old
	// geometry. The pointer opens it again on the next move.
	s.hover = nil
	columns := 2
	switch {
	case r.W >= 80, s.owner.finger: // a phone writes them on one line
		columns = 4
	case r.W >= 54:
		columns = 3
	}
	if columns != s.columns {
		s.columns = columns
		s.syncRows()
	}
	s.table.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (s *settingsAccountTable) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	s.table.Paint(buf, ox+s.Bounds().X, oy+s.Bounds().Y, ctx)
	// The host hovers one component at a time. When the pointer leaves the
	// table, no other event reaches it, so retire the list here.
	if s.hover != nil && !ctx.Hovered {
		s.hover = nil
	}
	s.paintAgentHover(buf, ox+s.Bounds().X, oy+s.Bounds().Y)
}
func (s *settingsAccountTable) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.owner != nil && s.owner.model != nil && (s.owner.model.accountBusy || s.owner.model.Saving()) {
		return ui.EventResult{Handled: true}
	}
	// A wheel over the open list scrolls its names, not the accounts.
	if evt.Kind == ui.EventMouseWheel && s.hover != nil && s.agentHoverRect().Contains(ctx.LocalX, ctx.LocalY) {
		switch evt.MouseWheel.Button {
		case tea.MouseWheelUp:
			s.hover.scroll.ScrollBy(-1)
		case tea.MouseWheelDown:
			s.hover.scroll.ScrollBy(1)
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	hoverChanged := s.syncAgentHover(ctx, evt)
	previous := s.owner.model.accountID
	result := s.table.Handle(ctx, evt)
	if hoverChanged {
		result.Invalidate |= ui.InvalidatePaint
	}
	if s.owner == nil || s.owner.model == nil {
		return result
	}
	if row, ok := s.table.Selected(); ok && (row.ID != previous || result.Invalidate&ui.InvalidateLayout != 0) {
		s.owner.model.selectAccount(row.ID)
		s.owner.syncAccountControls()
		result.Invalidate |= ui.InvalidatePaint
	}
	if evt.IsKey() {
		switch evt.Key.Code {
		case tea.KeyTab:
			if evt.Key.Mod.Contains(tea.ModShift) {
				s.owner.focusID(s.owner.controlID(WorkspaceSettingsAddID))
			} else {
				s.owner.focusID(s.owner.controlID(WorkspaceSettingsAccountBarID))
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	return result
}
func (s *settingsAccountTable) Semantics() ui.Semantics { return s.table.Semantics() }
func (s *settingsAccountTable) SetTokens(tokens *ui.TokenSet) {
	s.table.SetTokens(tokens)
	s.tokens = tokens
	if s.hover != nil {
		s.hover.bar.SetTokens(tokens)
	}
}
func (s *settingsAccountTable) syncRows() {
	if s.owner == nil || s.owner.model == nil {
		return
	}
	// The account's name leads: it is what agents and the header show. Narrow
	// tables keep, in order, the connection, the agents on the account and the
	// credentials state.
	cols := []ui.TableColumn{{ID: "name", Label: "Account"}, {ID: "connection", Label: "Connection"},
		{ID: "used", Label: "Used by"}, {ID: "status", Label: "Credentials"}}[:s.columns]
	if len(s.table.Columns()) != len(cols) {
		s.table.SetColumns(cols)
	}
	base := s.owner.model.accountRows()
	rows := make([]ui.TableRow, 0, len(base))
	for _, row := range base {
		cells := row.Cells
		if len(cells) != 4 {
			cells = []ui.TableCell{{Text: "Account row unavailable"}, {Text: "Reopen settings"}, {}, {}}
		}
		cells = cells[:s.columns]
		if len(cells) > 0 {
			cells[0].Icon = cmp.Or(s.tokens.AgentLogo(AccountAgent(s.owner.model.accounts[row.ID])), ui.AgentIcon.ForFont(s.tokens.NerdFont()))
		}
		rows = append(rows, ui.TableRow{ID: row.ID, Cells: cells, Payload: row.Payload})
	}
	old := s.table.Rows()
	changed := len(old) != len(rows)
	if !changed {
		for i := range rows {
			if old[i].ID != rows[i].ID || len(old[i].Cells) != len(rows[i].Cells) {
				changed = true
				break
			}
			for j := range rows[i].Cells {
				if old[i].Cells[j].Text != rows[i].Cells[j].Text || old[i].Cells[j].Icon != rows[i].Cells[j].Icon {
					changed = true
					break
				}
			}
			// The Used by cell states a count, so the names behind it change
			// only in the row's payload.
			if names, ok := old[i].Payload.([]string); ok && !changed {
				current, _ := rows[i].Payload.([]string)
				changed = !slices.Equal(names, current)
			}
		}
	}
	if changed {
		s.table.SetRows(rows)
		s.hover = nil
	}
	for index, row := range rows {
		if row.ID == s.owner.model.accountID {
			if index != s.table.SelectedIndex() {
				s.table.SelectIndex(index)
			}
			break
		}
	}
}

// accountAgentHover is the open agent list behind one Used by cell. It holds
// reading state only: the names, the cell it hangs from and the scroll.
type accountAgentHover struct {
	row    string
	names  []string
	cell   ui.Rect
	scroll *ui.ScrollModel
	bar    *ui.ScrollbarControl
}

// syncAgentHover opens the list for the Used by cell under the pointer and
// closes it when the pointer leaves both the cell and the open list.
func (s *settingsAccountTable) syncAgentHover(ctx ui.EventContext, evt ui.Event) bool {
	switch evt.Kind {
	case ui.EventMouseMotion:
		row, col, ok := s.table.CellAt(ctx.LocalX, ctx.LocalY)
		if ok && s.table.Columns()[col].ID == "used" {
			r := s.table.Rows()[row]
			if names, _ := r.Payload.([]string); len(names) > 0 {
				if s.hover != nil && s.hover.row == r.ID {
					return false
				}
				if cellRect, visible := s.table.CellBounds(row, col); visible {
					s.openAgentHover(r.ID, names, cellRect)
					return true
				}
			}
		}
		if s.hover != nil {
			if s.agentHoverRect().Contains(ctx.LocalX, ctx.LocalY) {
				return false
			}
			s.hover = nil
			return true
		}
	case ui.EventMouseClick, ui.EventKey:
		if s.hover != nil {
			s.hover = nil
			return true
		}
	}
	return false
}

func (s *settingsAccountTable) openAgentHover(row string, names []string, cellRect ui.Rect) {
	scroll := ui.NewScrollModel()
	scroll.SetContent(len(names))
	bar := ui.NewScrollbarControl(ui.NewID(s.ID(), "agents/scroll"), scroll, s.tokens)
	bar.SetSurfaceBackground(ui.ColorPopupBg)
	s.hover = &accountAgentHover{row: row, names: append([]string(nil), names...), cell: cellRect, scroll: scroll, bar: bar}
}

// agentHoverRect places the list beside its cell and keeps part of the table
// visible. It stays inside the table so the pointer keeps reaching the table
// while the list is open.
func (s *settingsAccountTable) agentHoverRect() ui.Rect {
	h := s.hover
	b := s.Bounds()
	if h == nil || b.W < 12 || b.H < 6 {
		return ui.Rect{}
	}
	inner := 0
	for _, name := range h.names {
		inner = max(inner, rendering.VisibleWidth(name))
	}
	w := min(max(12, inner+ui.TooltipChrome+ui.ScrollbarWidth), b.W)
	frame := s.agentHoverFrame()
	visible := len(h.names)
	for visible > 3 && frame.HeightFor(visible) > b.H-2 {
		visible--
	}
	hgt := frame.HeightFor(visible)
	y := h.cell.Y + 1
	if y+hgt > b.H {
		y = h.cell.Y - hgt
	}
	y = min(max(0, y), max(0, b.H-hgt))
	x := min(max(0, h.cell.X), max(0, b.W-w))
	h.scroll.SetViewport(visible)
	return ui.Rect{X: x, Y: y, W: w, H: hgt}
}

// agentHoverFrame is the window of the open list. It closes by leaving it, not
// with a close control.
func (s *settingsAccountTable) agentHoverFrame() *ui.WindowFrame {
	frame := ui.NewWindowFrame(ui.NewID(s.ID(), "agents"), ui.FramePopover, s.tokens)
	frame.SetTitle("Agents")
	frame.SetClosable(false)
	return frame
}

// paintAgentHover draws the open list over the rows: the shared popover frame,
// one agent name per row, and a scrollbar when the names do not fit.
func (s *settingsAccountTable) paintAgentHover(buf *surface.CellBuffer, ox, oy int) {
	h, r := s.hover, s.agentHoverRect()
	if h == nil || s.tokens == nil || r.W < 8 || r.H < 3 {
		return
	}
	frame := s.agentHoverFrame()
	frame.Layout(ui.LayoutContext{}, r)
	frame.Paint(buf, ox, oy, ui.PaintContext{})
	inner := frame.ContentBounds()
	// ContentBounds is frame-local; the frame itself sits at the popover's
	// rectangle inside this table.
	inner.X += r.X
	inner.Y += r.Y
	if inner.W < 2 || inner.H < 1 {
		return
	}
	barW := 0
	if h.scroll.Content() > inner.H {
		barW = min(ui.ScrollbarWidth, inner.W-1)
	}
	textW := max(1, inner.W-barW)
	fg, bg := s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorPopupBg)
	for i := 0; i < inner.H; i++ {
		idx := h.scroll.Offset() + i
		if idx >= len(h.names) {
			break
		}
		buf.WriteString(ox+inner.X, oy+inner.Y+i, rendering.TruncateVisual(h.names[idx], textW, "…"), fg, bg, 0)
	}
	if barW > 0 {
		h.bar.Layout(ui.LayoutContext{}, ui.Rect{X: inner.X + inner.W - barW, Y: inner.Y, W: barW, H: inner.H})
		h.bar.Paint(buf, ox, oy, ui.PaintContext{})
	}
}

var _ ui.Component = (*WorkspaceSettingsSurface)(nil)
var _ ui.Parent = (*WorkspaceSettingsSurface)(nil)
var _ ui.ActionHandler = (*WorkspaceSettingsSurface)(nil)

// headerLink is the page reset in the title row. Tab continues the page's
// keyboard cycle instead of stopping at the link.
type headerLink struct {
	*ui.ActionLink
}

func newHeaderLink(id ui.ComponentID, label, action string) *headerLink {
	link := ui.NewActionLink(id, label, action)
	link.SetInline(true)
	return &headerLink{ActionLink: link}
}

func (l *headerLink) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		action := "settings.reset.next"
		if evt.Key.Mod.Contains(tea.ModShift) {
			action = "settings.reset.previous"
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: action}}
	}
	return l.ActionLink.Handle(ctx, evt)
}
