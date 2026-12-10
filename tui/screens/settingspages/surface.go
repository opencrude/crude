package settingspages

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/insight"
	"crude/types/setting"
)

const (
	WorkspaceSettingsSurfaceID       ui.ComponentID = "workspace-settings"
	WorkspaceSettingsScopeID         ui.ComponentID = "workspace-settings/scope"
	WorkspaceSettingsSearchID        ui.ComponentID = "workspace-settings/search"
	WorkspaceSettingsListID          ui.ComponentID = "workspace-settings/categories"
	WorkspaceSettingsFormID          ui.ComponentID = "workspace-settings/form"
	WorkspaceSettingsActionID        ui.ComponentID = "workspace-settings/actions"
	WorkspaceSettingsResetBarID      ui.ComponentID = "workspace-settings/reset-bar"
	WorkspaceSettingsSaveID          ui.ComponentID = "workspace-settings/save"
	WorkspaceSettingsCancelID        ui.ComponentID = "workspace-settings/cancel"
	WorkspaceSettingsResetID         ui.ComponentID = "workspace-settings/reset"
	WorkspaceSettingsListScrollID    ui.ComponentID = "workspace-settings/list-scroll"
	WorkspaceSettingsFormScrollID    ui.ComponentID = "workspace-settings/form-scroll"
	WorkspaceSettingsDividerID       ui.ComponentID = "workspace-settings/divider"
	WorkspaceSettingsAccountsID      ui.ComponentID = "workspace-settings/accounts"
	WorkspaceSettingsAddID           ui.ComponentID = "workspace-settings/account-add"
	WorkspaceSettingsAccountBarID    ui.ComponentID = "workspace-settings/account-actions"
	WorkspaceSettingsAccountScrollID ui.ComponentID = "workspace-settings/account-scroll"
	WorkspaceSettingsEditorBarID     ui.ComponentID = "workspace-settings/account-editor-actions"
	WorkspaceSettingsAuthBarID       ui.ComponentID = "workspace-settings/account-auth-actions"
	WorkspaceSettingsAccountMoreID   ui.ComponentID = "workspace-settings/account-more-actions"
	WorkspaceSettingsAccountFilterID ui.ComponentID = "workspace-settings/account-filter"
	WorkspaceSettingsCloseBarID      ui.ComponentID = "workspace-settings/close"
	workspaceSettingsInset                          = 2
	workspaceSettingsGap                            = 3
)

// WorkspaceSettingsSurface composes native category navigation, the shared
// FormModel/Form controls, and the shared ActionBar without a legacy bridge.
type WorkspaceSettingsSurface struct {
	ui.Base
	breadcrumb       *ui.Breadcrumbs
	model            *Model
	tokens           *ui.TokenSet
	scope            *settingsScopeStrip
	search           *settingsSearchField
	categories       *settingsCategoryList
	accounts         *settingsAccountTable
	accountFilter    *settingsTableFilter
	accountAdd       *ui.ActionBar
	accountBar       *ui.ActionBar
	accountMoreBar   *ui.ActionBar
	accountEditorBar *ui.ActionBar
	accountAuthBar   *ui.ActionBar
	accountScroll    *ui.ScrollbarControl
	form             *ui.Form
	agents           *agentCatalog
	capCatalog       *capabilityCatalog
	lsp              *lspCatalog
	reset            *ui.ActionBar
	actions          *ui.ActionBar
	closeBar         *ui.ActionBar // Close beside an editor's decisions
	listScroll       *ui.ScrollbarControl
	formScroll       *ui.ScrollbarControl
	divider          *ui.SplitDivider
	railRect         ui.Rect
	contentRect      ui.Rect
	helpRect         ui.Rect // the breathing row above the footer rule
	noticeRect       ui.Rect // the footer slot left of status and buttons
	footerStatus     ui.Rect
	pendingStatus    ui.ActionSpans
	focus            func(ui.ComponentID)
	// planButtons records whether the auth bar carries the plan usage actions.
	planButtons bool
}

// pageHeaderRows is the shared page heading every settings page reserves:
// title (breadcrumb), subtitle, and one breathing row before the body.
const pageHeaderRows = 3

// footerRows is the shared footer: its rule and one row holding the scope
// switch, a separator, the page notice, the unsaved status and the buttons.
// Field help reads in the body's last row, the breathing row above the rule.
const footerRows = 2

// newSettingsForm is the one configuration every settings page form uses:
// one row per field with a breathing row between fields; each field's
// explanation reads in the help row above the footer, never beside or beneath
// the control.
func newSettingsForm(id ui.ComponentID, tokens *ui.TokenSet) *ui.Form {
	form := ui.NewForm(id, nil, "", "", tokens)
	form.SetFieldGap(1)
	form.SetHideDescriptions(true)
	form.SetArrowExitsForm(true)
	return form
}

// pageFooter is what the active page publishes to the shared footer.
type pageFooter struct {
	// bar holds the page's decision buttons (Apply/Save/Install and Back).
	// Nil keeps the window's own Save and Close.
	bar *ui.ActionBar
	// origin is the screen-local origin of the bar's parent; bar bounds stay
	// parent-local so actions keep bubbling through their owning page.
	origin ui.Rect
	// help is the hovered field, otherwise the focused field, of the page's
	// form; its description fills the help row above the footer rule.
	help   *ui.FieldState
	notice string
	ink    ui.SemanticColor
}

func NewSurface(th *theme.Theme, model *Model) *WorkspaceSettingsSurface {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &WorkspaceSettingsSurface{Base: ui.NewBase(WorkspaceSettingsSurfaceID), model: model, tokens: tokens}
	s.breadcrumb = ui.NewBreadcrumbs(ui.NewID(s.ID(), "breadcrumb"))
	s.scope = newSettingsScopeStrip(s, tokens)
	s.search = &settingsSearchField{Base: ui.NewBase(WorkspaceSettingsSearchID), field: ui.NewFilterField(WorkspaceSettingsSearchID, tokens), owner: s}
	s.search.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.search.field.SetPromptPlacement(ui.PromptEnd)
	s.search.field.SetPlaceholder("Search settings")
	s.search.field.SetSubmitAction("")
	s.search.field.SetBackgroundColor(tokens.Color(ui.ColorPopupSubtleBg))
	s.search.field.SetPromptColor(tokens.Color(ui.ColorAccent))
	s.categories = &settingsCategoryList{Base: ui.NewBase(WorkspaceSettingsListID), list: ui.NewList(WorkspaceSettingsListID, tokens), owner: s}
	s.categories.list.SetActivateAction("settings.category.open")
	s.categories.list.SetActivateOnClick(true)
	s.categories.list.SetSelectionMarker(false)
	s.categories.list.SetRowPainter(s.paintRailRow)
	s.accounts = &settingsAccountTable{Base: ui.NewBase(WorkspaceSettingsAccountsID), table: ui.NewTable(WorkspaceSettingsAccountsID, tokens), owner: s, tokens: tokens}
	s.accounts.table.SetActivateAction("settings.account.edit")
	s.accounts.table.SetShowHeader(true)
	s.accounts.table.SetColumnGap(2)
	s.accountFilter = &settingsTableFilter{Base: ui.NewBase(WorkspaceSettingsAccountFilterID), field: ui.NewFilterField(WorkspaceSettingsAccountFilterID, tokens), owner: s}
	s.accountFilter.field.SetPlaceholder("Search accounts")
	s.accountFilter.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.accountFilter.field.SetPromptPlacement(ui.PromptEnd)
	s.accountScroll = ui.NewScrollbarControl(WorkspaceSettingsAccountScrollID, s.accounts.table.Scroll(), tokens)
	s.accountScroll.SetSurfaceBackground(ui.ColorPopupBg)
	s.accountScroll.SetPointerTargetSize(1)
	s.form = newSettingsForm(WorkspaceSettingsFormID, tokens)
	s.agents = newAgentCatalog(s)
	s.capCatalog = newCapabilityCatalog(s)
	s.lsp = newLSPCatalog(s)
	s.listScroll = ui.NewScrollbarControl(WorkspaceSettingsListScrollID, s.categories.list.Scroll(), tokens)
	s.listScroll.SetSurfaceBackground(ui.ColorPopupBg)
	s.listScroll.SetPointerTargetSize(1)
	s.formScroll = ui.NewScrollbarControl(WorkspaceSettingsFormScrollID, s.form.Scroll(), tokens)
	s.formScroll.SetSurfaceBackground(ui.ColorPopupBg)
	s.formScroll.SetPointerTargetSize(1)
	split := ui.NewSplitModel(ui.Horizontal)
	split.SetDividerSize(workspaceSettingsGap)
	split.SetMinSizes(12, 20)
	split.SetDefaultSize(s.leftWidth)
	s.divider = ui.NewSplitDivider(WorkspaceSettingsDividerID, split)
	s.divider.SetTokens(tokens)
	s.divider.SetColorRole(ui.ColorPopupDivider)
	// The rail/content rule must carry the popup fill explicitly: the settings
	// body is a floating window, and a transparent (inherit) rule reads as a
	// background-less strip inside it.
	s.divider.SetSurfaceBackground(ui.ColorPopupBg)
	s.accountAdd = ui.NewActionBar(WorkspaceSettingsAddID, tokens,
		ui.ActionBarButton{Label: "Add account", Action: "settings.account.begin-add", Variant: ui.VariantPrimary, Enabled: true})
	s.accountAdd.SetAlignEnd(false)
	s.accountAdd.SetExitActions("accounts.add.forward", "accounts.add.backward")
	s.accountBar = ui.NewActionBar(WorkspaceSettingsAccountBarID, tokens,
		ui.ActionBarButton{Label: "Edit", Action: "settings.account.edit", Enabled: false},
		ui.ActionBarButton{Label: "Clone", Action: "settings.account.clone", Enabled: false})
	s.accountBar.SetAlignEnd(false)
	s.accountBar.SetExitActions("accounts.actions.forward", "accounts.actions.backward")
	s.accountMoreBar = ui.NewActionBar(WorkspaceSettingsAccountMoreID, tokens,
		ui.ActionBarButton{Label: "Remove", Action: "settings.account.remove", Variant: ui.VariantDanger, Enabled: false})
	s.accountMoreBar.SetAlignEnd(false)
	s.accountMoreBar.SetExitActions("accounts.more.forward", "accounts.more.backward")
	s.accountEditorBar = ui.NewActionBar(WorkspaceSettingsEditorBarID, tokens,
		ui.ActionBarButton{Label: "Add account", Action: "settings.account.commit", Variant: ui.VariantPrimary, Enabled: true},
		ui.ActionBarButton{Label: "Back", Action: "settings.account.cancel-edit", Enabled: true})
	s.accountEditorBar.SetExitActions("account.editor.forward", "account.editor.backward")
	s.accountEditorBar.SetCancelAction("settings.cancel")
	s.accountAuthBar = ui.NewActionBar(WorkspaceSettingsAuthBarID, tokens, authBarButtons(false)...)
	s.accountAuthBar.SetAlignEnd(false)
	s.accountAuthBar.SetWrap(true)
	s.accountAuthBar.SetExitActions("account.auth.forward", "account.auth.backward")
	s.accountAuthBar.SetCancelAction("settings.cancel")
	s.closeBar = ui.NewActionBar(WorkspaceSettingsCloseBarID, tokens,
		ui.ActionBarButton{Label: "Close", Action: "settings.close", Variant: ui.VariantSecondary, Enabled: true})
	s.closeBar.SetExitActions("settings.closebar.forward", "settings.closebar.backward")
	s.closeBar.SetCancelAction("settings.cancel")
	s.rebuildActions()
	s.bindModel()
	s.syncModel()
	return s
}

// bindModel subscribes the surface to field edits so Save and the rail's
// unsaved markers follow the draft immediately.
func (s *WorkspaceSettingsSurface) bindModel() {
	if s.model == nil {
		return
	}
	s.model.onChange = func() {
		s.syncSaveState()
		s.categories.syncItems()
	}
}

func (s *WorkspaceSettingsSurface) rebuildActions() {
	s.actions = ui.NewActionBar(WorkspaceSettingsActionID, s.tokens,
		ui.ActionBarButton{ID: WorkspaceSettingsSaveID, Label: "Save", Action: "settings.save", Variant: ui.VariantPrimary, Enabled: true},
		ui.ActionBarButton{ID: WorkspaceSettingsCancelID, Label: "Cancel", Action: "settings.close", Variant: ui.VariantSecondary, Enabled: true},
	)
	s.actions.SetCancelAction("settings.cancel")
	s.reset = nil
	if s.model != nil {
		// One page reset per scope: a workspace page returns to the
		// Application settings, an application page to built-in defaults.
		label := "Restore defaults"
		if s.model.Scope() == setting.ScopeWorkspace {
			label = "Use Application settings"
		}
		s.reset = ui.NewActionBar(WorkspaceSettingsResetBarID, s.tokens,
			ui.ActionBarButton{ID: WorkspaceSettingsResetID, Label: label, Action: "settings.reset", Variant: ui.VariantDanger, Enabled: true},
		)
		s.reset.SetAlignEnd(false)
		s.reset.SetExitActions("resetbar.exit.forward", "resetbar.exit.backward")
	}
	s.syncAccountControls()
	// Replacing the bars drops button bounds. Re-layout into the current
	// surface rect so the next paint still shows Save/Cancel without waiting
	// for a host size-change (SetModel used to hit this on overlay ticks).
	if !s.Bounds().Empty() {
		s.Layout(ui.LayoutContext{}, s.Bounds())
	}
}

func (s *WorkspaceSettingsSurface) accountsOpen() bool {
	return s.model != nil && s.model.Scope() == setting.ScopeApplication && s.model.SelectedCategory() == catAccounts
}

func (s *WorkspaceSettingsSurface) agentsOpen() bool {
	return s.model != nil && s.model.SelectedCategory() == catAgents
}

func (s *WorkspaceSettingsSurface) lspServersOpen() bool {
	return s.model != nil && s.model.SelectedCategory() == catLanguageServers
}

func (s *WorkspaceSettingsSurface) capabilitiesOpen() bool {
	return s.model != nil && (s.model.SelectedCategory() == catSkills || s.model.SelectedCategory() == catMCP || s.model.SelectedCategory() == catSources)
}

// showReset reports whether the visible page offers its reset: preference
// pages on their root view only (an open editor shows its own decisions).
func (s *WorkspaceSettingsSurface) showReset() bool {
	return s.reset != nil && s.model != nil && s.model.CanResetPage() && !s.editorOpen()
}

func (s *WorkspaceSettingsSurface) syncAccountControls() {
	if s.model == nil {
		return
	}
	busy := s.model.accountBusy || s.model.Saving()
	_, ok := s.model.accounts[s.model.accountID]
	for _, action := range []string{"settings.account.edit", "settings.account.clone"} {
		s.accountBar.SetEnabled(action, ok && !busy)
	}
	s.accountMoreBar.SetEnabled("settings.account.remove", ok && !busy)
	s.accountAdd.SetEnabled("settings.account.begin-add", !busy)
	if s.model.accountEditor != nil {
		label := "Save changes"
		if s.model.accountEditor.isNew {
			label = "Add account"
		}
		s.accountEditorBar.SetLabel("settings.account.commit", label)
		a := s.model.accountEditor.draft
		if a.Connection.AuthType == provider.AuthChatGPT {
			s.syncPlanButtons(busy)
			signIn := "Sign in"
			if a.OAuth != nil && a.OAuth.AccessToken != "" {
				signIn = "Reconnect"
			}
			s.accountAuthBar.SetLabel("settings.chatgpt.signin", signIn)
			s.accountAuthBar.SetEnabled("settings.chatgpt.signout", a.OAuth != nil && !busy)
		}
	}
	s.accountAuthBar.SetEnabled("settings.chatgpt.signin", !busy && (s.model.accountEditor == nil || s.model.authWaitingID != s.model.accountEditor.draft.ID))
	s.accountEditorBar.SetEnabled("settings.account.commit", !busy)
	s.accountEditorBar.SetEnabled("settings.account.cancel-edit", !busy)
	s.actions.SetEnabled("settings.save", !busy && s.hasUnsavedDrafts())
	s.actions.SetEnabled("settings.close", !busy)
	if s.reset != nil {
		s.reset.SetEnabled("settings.reset", !busy)
	}
}

func (s *WorkspaceSettingsSurface) Children() []ui.Component {
	// The form keeps its Host identity even while a table owns the content
	// area. This lets a category switch focus its first input before the next
	// frame's layout, without painting or hit-testing an empty form over rows.
	children := []ui.Component{s.scope, s.search, s.categories, s.form, s.agents, s.capCatalog, s.lsp, s.breadcrumb}
	children = append(children, s.pendingStatus.Children()...)
	switch {
	case s.accountsOpen() && s.model.accountEditor != nil:
		children = append(children, s.accountEditorBar)
		if s.model.accountEditor.draft.Connection.AuthType == provider.AuthChatGPT {
			children = append(children, s.accountAuthBar)
		}
	case s.accountsOpen():
		children = append(children, s.accounts, s.accountFilter, s.accountAdd, s.accountBar, s.accountMoreBar)
		if s.accountScroll.Needed() {
			children = append(children, s.accountScroll)
		}
	default:
	}
	if s.footer().bar == nil {
		children = append(children, s.actions)
		if s.showReset() {
			children = append(children, s.reset)
		}
	} else {
		children = append(children, s.closeBar)
	}
	if s.listScroll != nil && s.listScroll.Needed() {
		children = append(children, s.listScroll)
	}
	if s.formScroll != nil && s.formScroll.Needed() && s.formPageOpen() {
		children = append(children, s.formScroll)
	}
	if s.divider != nil {
		children = append(children, s.divider)
	}
	return children
}
func (s *WorkspaceSettingsSurface) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	if s.agents != nil {
		s.agents.SetTokens(tokens)
	}
	if s.capCatalog != nil {
		s.capCatalog.SetTokens(tokens)
	}
	if s.lsp != nil {
		s.lsp.SetTokens(tokens)
	}
	if s.scope != nil {
		s.scope.SetTokens(tokens)
	}
	if s.search != nil {
		s.search.SetTokens(tokens)
		s.search.field.SetBackgroundColor(tokens.Color(ui.ColorPopupSubtleBg))
		s.search.field.SetPromptColor(tokens.Color(ui.ColorAccent))
	}
	if s.categories != nil {
		s.categories.SetTokens(tokens)
	}
	if s.accounts != nil {
		s.accounts.SetTokens(tokens)
	}
	if s.accountFilter != nil {
		s.accountFilter.SetTokens(tokens)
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
	if s.reset != nil {
		s.reset.SetTokens(tokens)
	}
	if s.actions != nil {
		s.actions.SetTokens(tokens)
	}
	if s.closeBar != nil {
		s.closeBar.SetTokens(tokens)
	}
	if s.listScroll != nil {
		s.listScroll.SetTokens(tokens)
	}
	if s.formScroll != nil {
		s.formScroll.SetTokens(tokens)
	}
	if s.divider != nil {
		s.divider.SetTokens(tokens)
		s.divider.SetColorRole(ui.ColorPopupDivider)
	}
	if s.search != nil {
		s.search.field.SetPrompt(ui.SearchGlyphEnd(tokens))
		s.search.field.SetPromptPlacement(ui.PromptEnd)
	}
}
func (s *WorkspaceSettingsSurface) SetFocusHandler(fn func(ui.ComponentID)) { s.focus = fn }
func (s *WorkspaceSettingsSurface) FocusScope()                             { s.focusID(WorkspaceSettingsScopeID) }
func (s *WorkspaceSettingsSurface) FocusSearch()                            { s.focusID(WorkspaceSettingsSearchID) }
func (s *WorkspaceSettingsSurface) FocusCategories()                        { s.focusID(WorkspaceSettingsListID) }
func (s *WorkspaceSettingsSurface) FocusForm() {
	if s.lspServersOpen() {
		if s.lsp.draft != nil || s.lsp.detail != nil || s.lsp.history || s.model.codeTools.preview != nil {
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
	s.focusID(WorkspaceSettingsFormID)
}
func (s *WorkspaceSettingsSurface) FocusAccountList()   { s.focusID(WorkspaceSettingsAccountsID) }
func (s *WorkspaceSettingsSurface) FocusAccountFilter() { s.focusID(WorkspaceSettingsAccountFilterID) }
func (s *WorkspaceSettingsSurface) FocusAccountAdd()    { s.focusID(WorkspaceSettingsAddID) }

func (s *WorkspaceSettingsSurface) ShowAccounts() {
	s.model.SelectAccounts()
	s.syncModel()
	if len(s.model.accounts) == 0 {
		s.FocusAccountAdd()
	} else {
		s.FocusAccountFilter()
	}
}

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

// ShowAgentPage opens one agent on one of its tabs, for example "suggestions".
// An empty page keeps the first tab.
func (s *WorkspaceSettingsSurface) ShowAgentPage(id, page string) tea.Cmd {
	s.model.SetScope(setting.ScopeApplication)
	s.model.SelectCategory(catAgents)
	s.syncModel()
	cmd := s.agents.begin(id, false)
	if page != "" && s.agents.draft != nil {
		s.agents.setPage(page)
	}
	return cmd
}

// ShowNetworkConnection reconciles the retained form and category list together;
// selecting the model alone leaves the old surface mounted until another input.
func (s *WorkspaceSettingsSurface) ShowNetworkConnection() {
	s.model.SelectCategory(catNetworkConnection)
	s.syncModel()
	s.FocusForm()
}

// ShowLanguageTools opens the combined language tool collection.
func (s *WorkspaceSettingsSurface) ShowLanguageTools() ui.EventResult {
	result := s.openCategory(catLanguageServers)
	if s.lspServersOpen() {
		s.FocusForm()
	}
	return result
}
func (s *WorkspaceSettingsSurface) FocusReset() {
	if s.showReset() {
		s.focusID(WorkspaceSettingsResetBarID)
		return
	}
	if !s.focusPendingStatus() {
		s.FocusActions()
	}
}

func (s *WorkspaceSettingsSurface) focusPendingStatus() bool {
	if controls := s.pendingStatus.Children(); len(controls) != 0 {
		s.focusID(controls[0].ID())
		return true
	}
	return false
}

func (s *WorkspaceSettingsSurface) focusBeforePendingStatus() {
	switch {
	case s.accountsOpen() && s.model.accountEditor == nil:
		s.focusID(WorkspaceSettingsAccountMoreID)
	case s.showReset() && s.footer().bar == nil:
		s.focusID(WorkspaceSettingsResetBarID)
	default:
		s.form.FocusLast()
		s.FocusForm()
	}
}

// FocusActions focuses the footer's buttons: the active page's decision bar
// when it has one, otherwise the window's Save and Close.
func (s *WorkspaceSettingsSurface) FocusActions() {
	if bar := s.footer().bar; bar != nil {
		s.focusID(bar.ID())
		return
	}
	s.focusID(WorkspaceSettingsActionID)
}
func (s *WorkspaceSettingsSurface) focusID(id ui.ComponentID) {
	if s.focus != nil {
		s.focus(id)
	}
}

func (s *WorkspaceSettingsSurface) SetModel(model *Model) {
	if s.model != nil && s.model != model {
		s.model.cancelCodeTools()
		s.lsp.detail, s.lsp.history = nil, false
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
	s.search.owner, s.categories.owner = s, s
	s.syncModel()
}

// SetScopeModel binds a fresh draft from the other settings layer. Keep the
// existing controls and view position when the page belongs to both scopes.
func (s *WorkspaceSettingsSurface) SetScopeModel(model *Model) {
	previous := s.model
	model.SetSearchQuery(previous.searchText())
	model.SelectCategory(previous.SelectedCategory())
	if model.SelectedCategory() == previous.SelectedCategory() {
		model.pane = previous.pane
	}
	s.CancelRemoteAccess()
	s.SetModel(model)
}

func (s *WorkspaceSettingsSurface) scopeChange(scope setting.Scope) tea.Cmd {
	msg := ScopeMsg{Target: s.model, Scope: scope}
	return func() tea.Msg { return msg }
}

func (s *WorkspaceSettingsSurface) Model() *Model { return s.model }

// RailScrollForTest exposes the category rail's viewport so tests can assert
// the reader's scroll position across pointer resyncs.
func (s *WorkspaceSettingsSurface) RailScrollForTest() *ui.ScrollModel {
	return s.categories.list.Scroll()
}

// FinishSave applies an asynchronous persistence result only to the exact
// retained model that emitted the request. Failures keep the draft mounted and
// editable for retry.
func (s *WorkspaceSettingsSurface) FinishSave(target *Model, err error) bool {
	if s == nil || s.model == nil || target == nil || s.model != target || !target.Saving() {
		return false
	}
	s.model.FinishSave(err)
	s.syncModel()
	if !s.Bounds().Empty() {
		s.Layout(ui.LayoutContext{}, s.Bounds())
	}
	return true
}

// WindowTitle is the frame title of the floating settings window. It names the
// window's scope and nothing else: navigation inside the window is reported by
// the right pane's own title (see PaneTitle), never by mutating the window
// frame the user has already positioned.
func (s *WorkspaceSettingsSurface) WindowTitle() string {
	if s.model != nil && s.model.Scope() == setting.ScopeWorkspace {
		return "Workspace Settings"
	}
	return "Application Settings"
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
	if s.capabilitiesOpen() {
		parts := []string{s.capCatalog.title()}
		if s.capCatalog.id != "" && (s.capCatalog.detail || s.capCatalog.edit != "") {
			parts = append(parts, mapDefault(s.capCatalog.entry().Name, s.capCatalog.id))
		}
		if s.capCatalog.edit == webRouteEditor {
			parts = append(parts, "Search method")
		}
		return parts
	}
	if s.lspServersOpen() {
		if s.model.codeTools.preview != nil {
			return []string{"Language Tools", "Review removal"}
		}
		if s.lsp.draft == nil {
			if s.lsp.detail != nil {
				return []string{"Language Tools", s.lsp.detail.name}
			}
			if s.lsp.history {
				return []string{"Language Tools", "History"}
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
	if s.model.accountEditor != nil {
		action := "Edit account"
		if s.model.accountEditor.isNew {
			action = "Add account"
		}
		return []string{"Accounts", action}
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

// pageCount is the quiet collection size shown after a list page's title.
func (s *WorkspaceSettingsSurface) pageCount() string {
	if s.model == nil || len(s.paneTitleParts()) > 1 {
		return ""
	}
	switch {
	case s.accountsOpen():
		if n := len(s.model.accounts); n > 0 {
			return strconv.Itoa(n)
		}
	case s.agentsOpen():
		if n := len(s.agents.table.Rows()); n > 0 {
			return strconv.Itoa(n)
		}
	case s.lspServersOpen():
		if n := len(s.lsp.table.Rows()); n > 0 {
			return strconv.Itoa(n)
		}
	case s.capabilitiesOpen():
		if !s.capCatalog.detail && s.capCatalog.edit == "" && s.capCatalog.choosing == "" {
			if n := len(s.capCatalog.store.Items()); n > 0 {
				return strconv.Itoa(n)
			}
		}
	}
	return ""
}

// pageSubtitle is the one-line purpose beneath the title. Editors describe
// the thing being edited; list and preference pages describe the page.
func (s *WorkspaceSettingsSurface) pageSubtitle() string {
	if s.model == nil {
		return ""
	}
	switch {
	case s.accountsOpen() && s.model.accountEditor != nil:
		if s.model.accountEditor.isNew {
			return "Connect a provider. Credentials stay on this computer."
		}
		return "Connection, credentials and transport for this account."
	case s.agentsOpen() && s.agents.draft != nil:
		return "Model, instructions and tool access for this agent."
	case s.lspServersOpen() && s.lsp.draft != nil:
		return "Command, files and environment for this server. Changes save with the window."
	case s.lspServersOpen() && s.lsp.detail != nil:
		return s.lsp.detailState()
	case s.lspServersOpen() && s.lsp.history:
		return "Review the history of tools installed by Crude."
	case s.lspServersOpen() && s.lsp.project.Checked() && s.model.codeTools.inventory.Project.State == insight.AssemblyScanning:
		return "Crude is checking this project. Choose Refresh to check again."
	case s.lspServersOpen() && s.lsp.project.Checked() && s.model.codeTools.inventory.Project.State != insight.AssemblyReady:
		return "The project tools are not available. Choose Refresh to check again."
	case s.lspServersOpen() && s.lsp.project.Checked() && s.model.codeTools.inventory.Project.Limited:
		return "This project check was limited. Some tools may be missing."
	case s.lspServersOpen() && s.lsp.installed.Checked():
		return "Shows Crude tools and external tools found for this project."

	case s.capabilitiesOpen() && s.capCatalog.choosing != "":
		return "Choose " + strings.TrimPrefix(s.capCatalog.choosing, "filter-") + " · Enter applies · Esc returns"
	case s.capabilitiesOpen() && s.capCatalog.edit == webRouteEditor:
		return "Save the method to use it in new searches."
	case s.capabilitiesOpen() && s.capCatalog.edit != "":
		noun := map[captypes.Kind]string{captypes.KindSkill: "skill", captypes.KindMCP: "connection"}[s.capCatalog.kind]
		return "Changes apply when you save this " + mapDefault(noun, "source") + "."
	case s.capabilitiesOpen() && s.capCatalog.detail:
		entry := s.capCatalog.entry()
		state := "Installed"
		if !entry.Installed {
			state = "Not installed"
		}
		if entry.Description != "" {
			return state + " · " + entry.Description
		}
		return state
	}
	if s.model.selected < 0 || s.model.selected >= len(s.model.categories) {
		return ""
	}
	if s.model.selected == catMain {
		return s.model.categories[catAgents].Description
	}
	return s.model.categories[s.model.selected].Description
}

// syncSaveState enables Save only when there is something to save.
func (s *WorkspaceSettingsSurface) syncSaveState() {
	if s.model == nil || s.actions == nil {
		return
	}
	busy := s.model.accountBusy || s.model.Saving()
	s.actions.SetEnabled("settings.save", !busy && s.hasUnsavedDrafts())
}

// RequestClose closes the whole window after any necessary discard decision.
func (s *WorkspaceSettingsSurface) RequestClose() ui.EventResult {
	if s.model == nil || s.model.accountBusy || s.model.Saving() {
		return ui.EventResult{Handled: true}
	}
	// A close request supersedes any pending page or scope navigation.
	s.model.nextCategory, s.model.nextScope = -1, ""
	s.capCatalog.nextOpen = nil
	if s.hasUnsavedDrafts() {
		return s.requestPrompt(PromptDiscardSettings, "", "", 0)
	}
	s.CancelRemoteAccess()
	s.CancelCodeTools()
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CancelMsg{} }}
}

// editorOpen reports an open editor on any settings page.
func (s *WorkspaceSettingsSurface) editorOpen() bool {
	return s.model.accountEditor != nil || s.agents.draft != nil || s.lsp.draft != nil || s.model.capabilityDraft != nil
}

func (s *WorkspaceSettingsSurface) hasUnsavedDrafts() bool {
	return s.pendingSettings().any()
}

func (s *WorkspaceSettingsSurface) syncModel() {
	if s.model == nil {
		return
	}
	s.agents.syncModel()
	s.lsp.syncModel()
	s.search.field.SetValue(s.model.searchText())
	s.categories.syncItems()
	s.accounts.syncRows()
	s.syncAccountControls()
	if s.scope != nil {
		s.scope.sync()
	}
	s.refreshForm()
}
func (s *WorkspaceSettingsSurface) refreshForm() {
	if s.model == nil || s.model.selected < 0 || s.model.selected >= len(s.model.categories) {
		s.form.SetForm(nil, "", "")
		return
	}
	category := s.model.categories[s.model.selected]
	if s.agentsOpen() || s.capabilitiesOpen() || s.lspServersOpen() {
		s.form.SetForm(nil, "", "")
	} else {
		s.form.SetForm(category.Form, "", "")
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
func (s *WorkspaceSettingsSurface) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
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
	}
	innerW := max(1, r.W-workspaceSettingsInset*2)
	s.divider.Model().SetMaxFirst(max(12, innerW*2/3))
	rail, content := s.divider.LayoutSplit(ctx, ui.Rect{X: workspaceSettingsInset, W: innerW, H: r.H})
	s.railRect = rail
	railX, leftW := rail.X, rail.W
	formX, formW := content.X, content.W
	s.actions.SetLabel("settings.save", "Save")
	s.actions.SetLabel("settings.close", "Close")
	if s.reset != nil {
		label := "Restore defaults"
		if s.model.Scope() == setting.ScopeWorkspace && s.model.SelectedCategory() != catLSP {
			label = "Use Application settings"
		}
		s.reset.SetLabel("settings.reset", label)
	}
	topPad := s.topPad()
	ruleY := max(0, r.H-footerRows)
	footerY := min(r.H-1, ruleY+1)
	searchY := topPad
	catY, catH := topPad+2, max(1, ruleY-1-(topPad+2))
	bodyY := topPad + pageHeaderRows
	// Collections have no field help: their final action row sits directly
	// above the footer rule. Forms reserve a breathing row and field help.
	bodyBottom := ruleY
	collection := s.accountsOpen() && s.model.accountEditor == nil ||
		s.agentsOpen() && s.agents.draft == nil ||
		s.capabilitiesOpen() && s.capCatalog.edit == "" && !s.capCatalog.detail ||
		s.lspServersOpen() && s.lsp.draft == nil && s.lsp.detail == nil && !s.lsp.history && s.model.codeTools.preview == nil
	if !collection {
		bodyBottom -= 2
	}
	bodyBottom = max(bodyY+1, bodyBottom)
	formH := max(1, bodyBottom-bodyY)
	s.contentRect = ui.Rect{X: formX, Y: topPad, W: formW, H: max(1, ruleY-topPad)}
	// Forms explain their hovered/focused field above the rule; collections
	// use that row for their bottom-anchored actions instead.
	s.helpRect = ui.Rect{X: formX, Y: ruleY - 1, W: formW, H: 1}
	if collection {
		s.helpRect = ui.Rect{}
	}
	s.search.Layout(ctx, ui.Rect{X: railX, Y: searchY, W: leftW, H: 1})
	s.categories.Layout(ctx, ui.Rect{X: railX, Y: catY, W: leftW, H: catH})
	formRect := ui.Rect{X: formX, Y: bodyY, W: formW, H: formH}
	if s.accountsOpen() {
		if s.model.accountEditor != nil {
			if s.model.accountEditor.draft.Connection.AuthType == provider.AuthChatGPT {
				authH := max(1, s.accountAuthBar.PreferredHeightAtWidth(formW))
				formRect.H = max(1, formRect.H-1-authH)
				authY := bodyY + min(formRect.H, s.form.PreferredHeight(formRect.H)) + 1
				s.accountAuthBar.Layout(ctx, ui.Rect{X: formX, Y: authY, W: formW, H: authH})
			}
		} else {
			s.accountEditorBar.Layout(ctx, ui.Rect{})
			s.accountFilter.Layout(ctx, ui.Rect{X: formX, Y: bodyY, W: formW, H: 1})
			actionY := s.layoutCatalogActions(ctx, formX, formW, bodyBottom-1, s.accountAdd, s.accountBar, s.accountMoreBar)
			// Keep one row between the table and actions for errors/progress.
			tableY := bodyY + 2
			tableH := max(1, actionY-tableY-2)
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
		s.agents.Layout(ctx, ui.Rect{X: formX, Y: bodyY, W: formW, H: formH})
	} else {
		s.agents.Layout(ctx, ui.Rect{})
	}
	if s.capabilitiesOpen() {
		s.capCatalog.Layout(ctx, ui.Rect{X: formX, Y: bodyY, W: formW, H: formH})
	} else {
		s.capCatalog.Layout(ctx, ui.Rect{})
	}
	if s.lspServersOpen() {
		s.lsp.Layout(ctx, ui.Rect{X: formX, Y: bodyY, W: formW, H: formH})
	} else {
		s.lsp.Layout(ctx, ui.Rect{})
	}
	if s.agentsOpen() || s.capabilitiesOpen() || s.lspServersOpen() || s.accountsOpen() && s.model.accountEditor == nil {
		s.form.Layout(ctx, ui.Rect{})
	} else {
		s.form.Layout(ctx, formRect)
	}
	if s.listScroll != nil && s.listScroll.Needed() {
		barW := min(ui.ScrollbarWidth+1, leftW)
		stroke := min(ui.ScrollbarWidth, barW)
		s.categories.Layout(ctx, ui.Rect{X: railX, Y: catY, W: max(1, leftW-barW), H: catH})
		s.listScroll.Layout(ctx, ui.Rect{X: railX + leftW - stroke, Y: catY, W: stroke, H: catH})
	} else if s.listScroll != nil {
		s.listScroll.Layout(ctx, ui.Rect{})
	}
	if s.formPageOpen() && s.formScroll != nil && s.formScroll.Needed() {
		barW := min(ui.ScrollbarWidth+1, formRect.W)
		stroke := min(ui.ScrollbarWidth, barW)
		s.form.Layout(ctx, ui.Rect{X: formRect.X, Y: formRect.Y, W: max(1, formRect.W-barW), H: formRect.H})
		s.formScroll.Layout(ctx, ui.Rect{X: formRect.X + formRect.W - stroke, Y: formRect.Y, W: stroke, H: formRect.H})
	} else if s.formScroll != nil {
		s.formScroll.Layout(ctx, ui.Rect{})
	}
	if s.scope != nil {
		s.scope.Layout(ctx, ui.Rect{X: railX, Y: footerY, W: leftW, H: 1})
	}
	parts := s.paneTitleParts()
	if len(parts) == 0 {
		parts = []string{s.pageName()}
	}
	parents := 0
	if len(parts) > 1 && !s.model.Saving() {
		parents = 1
	}
	s.breadcrumb.SetTrail(parts, s.breadcrumbSeparator(), "settings.breadcrumb.back", parents)
	s.breadcrumb.SetAppearance(s.tokens, ui.ColorPopupBg, ui.ColorAccent, true)
	s.breadcrumb.Layout(ctx, ui.Rect{X: formX, Y: topPad, W: formW, H: min(1, max(0, r.H-topPad))})
	s.layoutFooter(ctx, formX, formW, footerY)
}

// footerSlot is one footer button group and the origin its parent-local
// bounds are relative to.
type footerSlot struct {
	bar    *ui.ActionBar
	origin ui.Rect
}

// footerButtons lists the footer's button groups from the right edge in:
// Close is always the rightmost; an editor's decisions stand before it in
// place of Save; Reset section (workspace scope) leads Save.
func (s *WorkspaceSettingsSurface) footerButtons() []footerSlot {
	if footer := s.footer(); footer.bar != nil {
		return []footerSlot{{bar: s.closeBar}, {bar: footer.bar, origin: footer.origin}}
	}
	slots := []footerSlot{{bar: s.actions}}
	if s.showReset() {
		slots = append(slots, footerSlot{bar: s.reset})
	}
	return slots
}

// footerStatusText is the unsaved/saving/error status shown beside Save.
func (s *WorkspaceSettingsSurface) footerStatusText() (text, compact string, ink cell.Color) {
	if s.model == nil {
		return "", "", cell.NoColor
	}
	switch {
	case s.model.Saving():
		if waiting := s.model.SaveProgress(); waiting != "" {
			return waiting, "Waiting", s.tokens.Color(ui.ColorMuted)
		}
		return "Saving…", "", s.tokens.Color(ui.ColorMuted)
	case s.model.SaveError() != "":
		return s.model.SaveError(), "", s.tokens.Color(ui.ColorError)
	case s.hasUnsavedDrafts():
		marker := s.tokens.Glyphs().Modified
		return marker + " Unsaved changes", marker + " Unsaved", s.tokens.Color(ui.ColorWarning)
	}
	return "", "", cell.NoColor
}

const (
	footerStatusMinW = 10 // Keep "Unsaved"/"Saving"/an error prefix readable.
	footerStatusMaxW = 40
)

// layoutFooter places the footer row right to left: buttons, then the status
// beside them; the page notice takes the columns to the left.
func (s *WorkspaceSettingsSurface) layoutFooter(ctx ui.LayoutContext, formX, formW, footerY int) {
	gap := s.tokens.ButtonGap()
	slots := s.footerButtons()
	if s.footer().bar == nil {
		required := func() int {
			width := footerStatusMinW
			for _, slot := range slots {
				width += slot.bar.Measure(ctx, ui.Loose(formW, 1)).W + gap
			}
			return width
		}
		if s.showReset() && required() > formW {
			// Keep the real reset action, but shorten its caption before it
			// crowds out dirty/save-error status on a constrained frame.
			// Its confirmation still names the exact page and reset effect.
			s.reset.SetLabel("settings.reset", "Reset")
		}
		// At the smallest native window, shortening Reset alone is not
		// enough. Group gaps yield before the current save state is clipped.
		// Keep the same budget while clean, so editing does not move buttons.
		for gap > 0 && required() > formW {
			gap--
		}
	}
	for _, bar := range []*ui.ActionBar{s.actions, s.closeBar, s.reset} {
		if bar != nil {
			bar.Layout(ctx, ui.Rect{})
		}
	}
	groupX := formX + formW
	for _, slot := range slots {
		w := min(max(0, groupX-formX), slot.bar.Measure(ctx, ui.Loose(formW, 1)).W)
		x := groupX - w
		slot.bar.Layout(ctx, ui.Rect{X: x - slot.origin.X, Y: footerY - slot.origin.Y, W: w, H: 1})
		groupX = x - gap
	}
	s.footerStatus = ui.Rect{}
	s.pendingStatus.Begin(s.ID(), s.tokens)
	if text, _, _ := s.footerStatusText(); text != "" {
		// The minimum budget includes a separating cell even when button
		// groups touch. Never paint "Waiting[" or "Unsaved[".
		if gap == 0 && groupX > formX {
			groupX--
		}
		w := min(footerStatusMaxW, rendering.VisibleWidth(text), max(0, groupX-formX))
		s.footerStatus = ui.Rect{X: groupX - w, Y: footerY, W: w, H: 1}
		if !s.model.Saving() && s.model.SaveError() == "" {
			if rendering.VisibleWidth(text) > w {
				text = s.tokens.Glyphs().Modified + " Unsaved"
			}
			s.pendingStatus.Place(ctx, s.footerStatus, text, "settings.pending", "", ui.SpanStyle{
				Ink: ui.ColorWarning, Surface: ui.ColorPopupBg, Tooltip: s.pendingSettingsDetail(s.pendingSettings()),
				TabForward: "settings.pending.next", TabBackward: "settings.pending.previous",
			})
		}
		groupX -= w + gap
	}
	s.pendingStatus.End()
	s.noticeRect = ui.Rect{X: formX, Y: footerY, W: max(0, groupX-formX-gap), H: 1}
}

// footer resolves what the active page publishes to the shared footer.
func (s *WorkspaceSettingsSurface) footer() pageFooter {
	footer := pageFooter{ink: ui.ColorWarning}
	if s.model == nil {
		return footer
	}
	switch {
	case s.agentsOpen() && s.agents.draft != nil:
		footer.bar, footer.origin, footer.notice = s.agents.bar, s.agents.Bounds(), s.agents.notice
		footer.help = s.agents.form.HelpField()
	case s.lspServersOpen() && (s.lsp.draft != nil || s.lsp.detail != nil || s.lsp.history || s.model.codeTools.preview != nil):
		footer.bar, footer.origin = s.lsp.bar, s.lsp.Bounds()
		footer.notice, footer.ink = s.lsp.notice, ui.ColorError
		if s.lsp.draft == nil {
			footer.notice, footer.ink = s.model.codeTools.notice, ui.ColorMuted
		}
		footer.help = s.lsp.form.HelpField()
	case s.capabilitiesOpen() && (s.capCatalog.edit != "" || s.capCatalog.detail):
		footer.bar, footer.origin = s.capCatalog.bar, s.capCatalog.Bounds()
		footer.notice, footer.ink = s.capCatalog.statusText(), ui.ColorMuted
		if !s.capCatalog.form.Bounds().Empty() {
			footer.help = s.capCatalog.form.HelpField()
		}
	case s.accountsOpen() && s.model.accountEditor != nil:
		footer.bar, footer.help = s.accountEditorBar, s.form.HelpField()
		switch {
		case s.model.accountError != "":
			footer.notice, footer.ink = s.model.accountError, ui.ColorError
		case s.model.accountBusy:
			footer.notice, footer.ink = "Saving account…", ui.ColorMuted
		}
	case s.formPageOpen():
		footer.help = s.form.HelpField()
		if s.model.selected == catNetworkRemoteAccess {
			footer.notice, footer.ink = s.model.remoteAccess.notice, ui.ColorMuted
			if strings.Contains(footer.notice, "unavailable:") || strings.Contains(footer.notice, "failed:") {
				footer.ink = ui.ColorError
			}
		}
	}
	return footer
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
	pad := 1
	if s.tokens != nil {
		pad = s.tokens.FormTitlePad()
	}
	if pad < 1 {
		return 1
	}
	return pad
}

func (s *WorkspaceSettingsSurface) leftWidth(width int) int {
	leftW := 24
	if s.model != nil {
		for _, category := range s.model.categories {
			leftW = max(leftW, rendering.VisibleWidth(category.Name)+5)
		}
	}
	if maxLeft := width / 3; maxLeft > 0 && leftW > maxLeft {
		leftW = maxLeft
	}
	return max(12, leftW)
}

func (s *WorkspaceSettingsSurface) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	bg, divider := cell.NoColor, cell.NoColor
	if s.tokens != nil {
		bg = s.tokens.Color(ui.ColorPopupBg)
		divider = s.tokens.Color(ui.ColorPopupDivider)
	}
	ui.FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	ox, oy := originX+r.X, originY+r.Y
	searchY := oy + s.topPad() + 1
	for x := ox + s.railRect.X; x < ox+s.railRect.X+s.railRect.W; x++ {
		buf.Set(x, searchY, cell.NewCell(ui.FirstRune(ui.DefaultGlyphsFromTokens(s.tokens).BorderH, '-'), divider, bg, 0))
	}
	s.paintPageHeader(buf, ox, oy, bg)
	muted := s.tokens.Color(ui.ColorMuted)
	if s.accountsOpen() {
		contentX, contentW := s.contentRect.X, s.contentRect.W
		bodyY := s.topPad() + pageHeaderRows
		if s.model.accountEditor == nil && len(s.model.accounts) == 0 {
			s.paintEmptyState(buf, ox+contentX, oy+bodyY+3, contentW, "No accounts yet", "Add an account to connect a provider. Every agent and session picks from these.", bg)
		} else if s.model.accountEditor == nil && len(s.model.accountRows()) == 0 {
			s.paintEmptyState(buf, ox+contentX, oy+bodyY+3, contentW, "No matching accounts", "Clear the search to see every account.", bg)
		}
		noticeY := s.accountBar.Bounds().Y - 1
		if s.accountAdd.Bounds().Y < s.accountBar.Bounds().Y {
			noticeY = s.accountAdd.Bounds().Y - 1
		}
		if s.model.accountEditor == nil && s.model.accountError != "" {
			buf.WriteString(ox+contentX, oy+noticeY, rendering.TruncateVisual(s.model.accountError, contentW, ""), s.tokens.Color(ui.ColorError), bg, 0)
		} else if s.model.accountEditor == nil && s.model.accountBusy {
			buf.WriteString(ox+contentX, oy+noticeY, "Saving account…", muted, bg, 0)
		}
	}
	s.paintHelp(buf, ox, oy, bg)
	s.paintNotice(buf, ox, oy, bg)
	// This separator is above the entire footer, not a tab baseline.
	ruleY := max(0, r.H-footerRows)
	for x := 0; x < r.W; x++ {
		buf.Set(ox+x, oy+ruleY, cell.NewCell(ui.FirstRune(s.tokens.Glyphs().BorderH, '-'), divider, bg, 0))
	}
	s.paintFooterStatus(buf, ox, oy, bg)
}

// paintRailRow paints one category: the indented name, plus a warning-ink
// marker when the page holds unsaved edits.
func (s *WorkspaceSettingsSurface) paintRailRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	fg, bg := tokens.ListRowColors(state)
	if state == ui.StateDefault || state == ui.StateDisabled {
		bg = tokens.Color(ui.ColorPopupBg)
	}
	fg, _ = tokens.MenuInk(state, fg)
	attr := cell.Attrs(0)
	if state == ui.StateFocused || state == ui.StateSelected {
		attr = cell.AttrBold
	}
	indent := max(0, tokens.FormIndent())
	markerW := 0
	if item.Detail != "" {
		markerW = rendering.VisibleWidth(item.Detail) + 1
		ink := ui.ColorWarning
		if item.Detail == railWorkspaceMarker {
			ink = ui.ColorMuted
		}
		buf.WriteString(x+width-markerW, y, item.Detail, tokens.Color(ink), bg, 0)
	}
	buf.WriteString(x+indent, y, rendering.TruncateVisual(item.Label, max(1, width-indent-markerW-1), "…"), fg, bg, attr)
}

// NeedsFrame keeps the window animating while a live capability search runs.
func (s *WorkspaceSettingsSurface) NeedsFrame() bool { return s.NeedsAnimation() }

// NeedsAnimation asks for frame-rate ticks while a store search or the
// Language Tools read moves its progress rule; the idle cadence would step
// it at two frames a second.
func (s *WorkspaceSettingsSurface) NeedsAnimation() bool {
	return s.model != nil && (s.capabilitiesOpen() && s.capCatalog.searching() || s.lspServersOpen() && s.lsp.loading())
}

// formPageOpen reports whether the content pane shows the shared settings
// form: an ordinary preference page or the account editor.
func (s *WorkspaceSettingsSurface) formPageOpen() bool {
	if s.model == nil || s.agentsOpen() || s.capabilitiesOpen() || s.lspServersOpen() {
		return false
	}
	return !s.accountsOpen() || s.model.accountEditor != nil
}

// paintPageHeader draws the one heading every settings page shares: the
// title (or breadcrumb trail, whose parents read as quiet links), an
// optional muted count, and the page's one-line purpose.
func (s *WorkspaceSettingsSurface) paintPageHeader(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	x, w, y := ox+s.contentRect.X, s.contentRect.W, oy+s.topPad()
	if w <= 0 {
		return
	}
	muted := s.tokens.Color(ui.ColorMuted)
	used := s.breadcrumb.TextWidth()
	if count := s.pageCount(); count != "" && used+2 < w {
		buf.WriteString(x+used+2, y, rendering.TruncateVisual(count, w-used-2, ""), muted, bg, 0)
	}
	if subtitle := s.pageSubtitle(); subtitle != "" {
		if s.model.Scope() == setting.ScopeApplication && s.model.workspaceOverridesPage(s.model.selected) {
			subtitle = "◇ Workspace overrides some values · switch scope to review"
		}
		buf.WriteString(x, y+1, rendering.TruncateVisual(subtitle, w, "…"), muted, bg, 0)
	}
}

// paintEmptyState draws the shared empty-collection message: a bold line and
// a wrapped muted explanation.
func (s *WorkspaceSettingsSurface) paintEmptyState(buf *surface.CellBuffer, x, y, w int, title, body string, bg cell.Color) {
	buf.WriteString(x, y, rendering.TruncateVisual(title, w, "…"), s.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
	for index, line := range rendering.WordWrap(body, max(1, w)) {
		if index > 1 {
			break
		}
		buf.WriteString(x, y+1+index, line, s.tokens.Color(ui.ColorMuted), bg, 0)
	}
}

// paintNotice fills the footer's left slot with the page notice (a pending
// decision, an error, an operation's progress) on one row.
func (s *WorkspaceSettingsSurface) paintNotice(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	rect := s.noticeRect
	footer := s.footer()
	notice := strings.TrimSpace(strings.ReplaceAll(footer.notice, "\n", " "))
	if rect.Empty() || notice == "" {
		return
	}
	buf.WriteString(ox+rect.X, oy+rect.Y, rendering.TruncateVisual(notice, rect.W, "…"), s.tokens.Color(footer.ink), bg, 0)
}

// paintHelp explains the hovered (else focused) field in the help row above
// the footer rule: its validation errors in error ink, otherwise its
// description. One row; a longer explanation ends with "…".
func (s *WorkspaceSettingsSurface) paintHelp(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	rect, field := s.helpRect, s.footer().help
	if rect.Empty() {
		return
	}
	text, ink := "", s.tokens.Color(ui.ColorMuted)
	if s.model != nil && s.model.Saving() && s.model.SaveProgress() != "" {
		// Locked fields have no useful hover help. Keep the wait reason
		// readable here when the constrained footer can only say Waiting.
		text = s.model.SaveProgress()
	} else if field != nil {
		text = strings.TrimSpace(field.Description)
		if len(field.Errors) > 0 {
			text, ink = strings.Join(field.Errors, " · "), s.tokens.Color(ui.ColorError)
		}
	}
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return
	}
	buf.WriteString(ox+rect.X, oy+rect.Y, rendering.TruncateVisual(text, rect.W, "…"), ink, bg, 0)
}

// paintFooterStatus states unsaved work beside Save, so a disabled Save and a
// clean page read the same way everywhere.
func (s *WorkspaceSettingsSurface) paintFooterStatus(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	if len(s.pendingStatus.Children()) != 0 {
		return
	}
	rect := s.footerStatus
	text, compact, ink := s.footerStatusText()
	if rect.W <= 0 || text == "" {
		return
	}
	if compact != "" && rendering.VisibleWidth(text) > rect.W && rendering.VisibleWidth(compact) <= rect.W {
		text = compact
	}
	text = rendering.TruncateVisual(text, rect.W, "…")
	buf.WriteString(ox+rect.X+rect.W-rendering.VisibleWidth(text), oy+rect.Y, text, ink, bg, 0)
}

// Handle receives keys bubbled from focused children (search TextField leaves
// Up/Down/Esc unhandled).
//
// Region Tab order (documented + tested): search → categories → form →
// reset (workspace) → actions → scope → wrap. Shift+Tab reverses. Form Tab
// first walks fields, then emits form.exit.forward/backward to leave the form.
//
// Esc behaviour:
//   - search with non-empty query: clear query (handled by search field)
//   - form (no select open): leave form → categories (form.exit.backward)
//   - categories / empty search / actions / surface: CancelMsg (close +
//     revert live theme preview to the last saved preset)
func (s *WorkspaceSettingsSurface) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.model == nil {
		return ui.EventResult{}
	}
	if s.model.Saving() {
		return ui.EventResult{Handled: true}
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
	key := evt.Key
	switch key.Code {
	case tea.KeyUp:
		if s.capCatalog.dirty() {
			return ui.EventResult{Handled: true}
		}
		if s.accountsOpen() && s.model.accountEditor != nil {
			return ui.EventResult{Handled: true}
		}
		if s.model.MoveCategory(-1) {
			s.categories.syncItems()
			s.refreshForm()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case tea.KeyDown:
		if s.capCatalog.dirty() {
			return ui.EventResult{Handled: true}
		}
		if s.accountsOpen() && s.model.accountEditor != nil {
			return ui.EventResult{Handled: true}
		}
		if s.model.MoveCategory(1) {
			s.categories.syncItems()
			s.refreshForm()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case tea.KeyTab:
		if key.Mod.Contains(tea.ModShift) {
			s.FocusScope()
		} else {
			s.model.SetSearchQuery(s.search.field.Value())
			s.categories.syncItems()
			s.refreshForm()
			s.FocusCategories()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidateLayout | ui.InvalidatePaint}
	case tea.KeyEsc:
		return s.cancelSettings()
	}
	return ui.EventResult{}
}

func (s *WorkspaceSettingsSurface) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if s.model != nil && s.model.Saving() {
		return ui.EventResult{Handled: true}
	}
	if strings.HasPrefix(string(action.ID), "settings.capability.") {
		return s.capCatalog.HandleAction(ui.EventContext{}, action)
	}
	if strings.HasPrefix(string(action.ID), "settings.remote.") {
		return s.handleRemoteAccessAction(action)
	}
	if strings.HasPrefix(string(action.ID), "settings.code-tools.") {
		return s.handleCodeToolsAction(action)
	}
	switch action.ID {
	case "settings.breadcrumb.back":
		switch {
		case s.accountsOpen() && s.model.accountEditor != nil:
			return s.cancelAccountEdit()
		case s.agentsOpen() && s.agents.draft != nil:
			return s.agents.back()
		case s.capabilitiesOpen() && (s.capCatalog.detail || s.capCatalog.edit != ""):
			return s.capCatalog.back()
		case s.lspServersOpen() && s.lsp.draft != nil:
			return s.lsp.back()
		case s.lspServersOpen() && (s.lsp.detail != nil || s.lsp.history || s.model.codeTools.preview != nil):
			return s.lsp.backTool()
		}
		return ui.EventResult{Handled: true}
	case "settings.lsp.servers":
		s.model.SelectCategory(catLanguageServers)
		s.syncModel()
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case "form.changed":
		// Edits change footer geometry (clean/dirty/error), even when a
		// single-line control only invalidates paint. The surface owns those
		// status/button bounds; never wait for resize or a later focus move.
		invalidate := ui.InvalidateLayout | ui.InvalidatePaint
		fieldID, _ := action.Payload.(string)
		if fieldID == "preset" {
			preset := s.model.value(catAppearance, "preset")
			return ui.EventResult{
				Handled:    true,
				Invalidate: invalidate,
				Cmd:        func() tea.Msg { return ThemePreviewMsg{Preset: preset} },
			}
		}
		if frame, ok := s.model.framePreview(fieldID); ok {
			return ui.EventResult{
				Handled:    true,
				Invalidate: invalidate,
				Cmd:        func() tea.Msg { return FramePreviewMsg(frame) },
			}
		}
		// Account connection changes rebuild their FormModel;
		// rebind the widget to paint the correct rows immediately.
		if s.model != nil && s.accountsOpen() && (fieldID == accountFieldSeed || fieldID == accountFieldAuthType || fieldID == accountFieldProtocol) {
			s.refreshForm()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
		return ui.EventResult{Handled: true, Invalidate: invalidate}
	case "settings.account.begin-add":
		return s.openAccountEditor(true, "")
	case "settings.account.clone":
		return s.openAccountClone()
	case "settings.account.edit":
		return s.openAccountEditor(false, "")
	case "settings.account.cancel-edit":
		return s.cancelAccountEdit()
	case "settings.account.commit":
		if s.model.accountBusy {
			return ui.EventResult{Handled: true}
		}
		change, err := s.model.accountEditChange()
		if err != nil {
			s.model.accountError = err.Error()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return s.submitAccountChange(change)
	case "settings.account.remove":
		if s.model.accountBusy {
			return ui.EventResult{Handled: true}
		}
		account, ok := s.model.accounts[s.model.accountID]
		if !ok {
			return ui.EventResult{Handled: true}
		}
		return s.requestPrompt(PromptRemoveAccount, account.ID, setting.AccountName(s.model.accounts, account.ID), 0)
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
	case "settings.chatgpt.signin":
		if s.model.Scope() != setting.ScopeApplication || s.model.accountEditor == nil || s.model.accountBusy || s.model.accountEditor.draft.Connection.AuthType != provider.AuthChatGPT || s.model.authWaitingID == s.model.accountEditor.draft.ID {
			return ui.EventResult{Handled: true}
		}
		accountID, generation := s.model.SignInRequest()
		s.model.authWaitingID = accountID
		s.model.rebuildAccountsForm()
		s.refreshForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
			defer cancel()
			creds, err := provider.SignInWithChatGPT(ctx)
			return ChatGPTSignInResultMsg{AccountID: accountID, Generation: generation, Creds: creds, Err: err}
		}}
	case "settings.chatgpt.signout":
		if s.model.accountEditor == nil || s.model.accountEditor.draft.Connection.AuthType != provider.AuthChatGPT || s.model.accountBusy {
			return ui.EventResult{Handled: true}
		}
		accountID := s.model.accountEditor.draft.ID
		_, generation := s.model.SignInRequest()
		s.model.authWaitingID = ""
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ChatGPTSignOutMsg{AccountID: accountID, Generation: generation} }}
	case "form.select.open":
		fieldID, _ := action.Payload.(string)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: s.model.OpenSelect(fieldID)}
	case "form.cancel":
		if s.accountsOpen() {
			return s.cancelSettings()
		} else {
			s.FocusCategories()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "form.exit.backward":
		if s.accountsOpen() {
			if s.model.accountEditor != nil {
				s.accountEditorBar.FocusLast()
				s.focusID(WorkspaceSettingsEditorBarID)
			} else {
				s.FocusAccountList()
			}
		} else {
			s.FocusCategories()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "form.exit.forward":
		if s.accountsOpen() {
			if s.authBarShown() {
				s.accountAuthBar.FocusFirst()
				s.focusID(WorkspaceSettingsAuthBarID)
			} else if s.model.accountEditor != nil {
				s.focusID(WorkspaceSettingsEditorBarID)
			} else {
				s.focusID(WorkspaceSettingsAccountBarID)
			}
		} else {
			s.FocusReset()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.add.forward":
		s.FocusAccountList()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.add.backward":
		s.FocusAccountFilter()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.actions.forward":
		s.focusID(WorkspaceSettingsAccountMoreID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.actions.backward":
		s.FocusAccountList()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.more.forward":
		if !s.focusPendingStatus() {
			s.FocusActions()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "accounts.more.backward":
		s.focusID(WorkspaceSettingsAccountBarID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "account.editor.forward":
		s.focusID(WorkspaceSettingsCloseBarID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "account.editor.backward":
		if s.authBarShown() {
			s.accountAuthBar.FocusLast()
			s.focusID(WorkspaceSettingsAuthBarID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		s.form.FocusLast()
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "account.auth.forward":
		s.accountEditorBar.FocusFirst()
		s.focusID(WorkspaceSettingsEditorBarID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "account.auth.backward":
		s.form.FocusLast()
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case actionPlanRefresh, actionPlanReset, actionPlanResetConfirm:
		return s.handlePlanAction(action)
	case "resetbar.exit.backward":
		s.form.FocusLast()
		s.FocusForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "resetbar.exit.forward":
		if !s.focusPendingStatus() {
			s.FocusActions()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "actionbar.exit.backward":
		if !s.focusPendingStatus() {
			s.focusBeforePendingStatus()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "settings.closebar.forward":
		s.FocusScope()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "settings.closebar.backward":
		if bar := s.footer().bar; bar != nil && !s.focusPendingStatus() {
			bar.FocusLast()
			s.focusID(bar.ID())
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "actionbar.exit.forward":
		s.FocusScope()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "settings.pending":
		return s.requestPrompt(PromptPendingSettings, "", s.pendingSettingsDetail(s.pendingSettings()), 0)
	case "settings.pending.next":
		s.FocusActions()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "settings.pending.previous":
		s.focusBeforePendingStatus()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "settings.save":
		if s.model.capabilityDraft != nil {
			s.capCatalog.message = "Save or discard the capability draft first."
			s.capCatalog.focusContent()
			return s.capCatalog.changed()
		}
		if s.agents.draft != nil {
			s.model.SelectCategory(catAgents)
			s.agents.notice = "Apply or discard the agent draft before saving settings."
			s.syncModel()
			s.FocusForm()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
		if s.model.accountBusy || s.model.accountEditor != nil {
			return ui.EventResult{Handled: true}
		}
		if category, fieldID, valid := s.model.validateNetworkSettings(); !valid {
			s.model.SelectCategory(category)
			s.model.EnterForm()
			s.categories.syncItems()
			s.refreshForm()
			s.form.FocusField(fieldID)
			s.FocusForm()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
		if !s.model.BeginSave() {
			if s.model.SaveError() != "" {
				s.syncModel()
				if s.model.invalidWrapColumn() {
					s.form.FocusField(fieldWordWrapColumn)
				}
				s.FocusForm()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
			}
			return ui.EventResult{Handled: true}
		}
		s.syncAccountControls()
		target := s.model
		scope := target.Scope()
		edits := target.Edits()
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg {
			return SaveMsg{Target: target, Scope: scope, Edits: edits}
		}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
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
	case "settings.scope":
		id, _ := action.Payload.(string)
		next := setting.ScopeApplication
		if id == scopeTabWorkspace {
			next = setting.ScopeWorkspace
		}
		if s.model.Scope() == next {
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		if s.capCatalog.dirty() {
			s.model.nextScope = next
			return s.requestPrompt(PromptDiscardEditor, "", "", 0)
		}
		if s.model.capabilityDraft != nil {
			s.capCatalog.closeEditor()
		}
		if s.model.hasUnsavedPreferences() {
			s.model.nextScope = next
			return s.requestPrompt(PromptDiscardSettings, "", "", 0)
		}
		if s.agents.draft != nil {
			if s.agents.dirty() {
				s.model.nextScope = next
				return s.agents.back()
			}
			s.agents.closeDraft()
		}
		if s.model.accountEditor != nil {
			result := s.leaveAccountEdit()
			if result.Cmd != nil {
				s.model.nextScope = next
				return result
			}
		}
		return ui.EventResult{Handled: true, Cmd: s.scopeChange(next)}
	case "settings.cancel":
		return s.cancelSettings()
	case "settings.close":
		return s.RequestClose()
	case "settings.discard.stay":
		s.model.nextCategory, s.model.nextScope = -1, ""
		s.capCatalog.nextOpen = nil
		return ui.EventResult{Handled: true}
	case "settings.discard.confirm":
		kind, _ := action.Payload.(PromptKind)
		if kind == PromptDiscardSettings {
			if s.model.nextScope != "" {
				scope := s.model.nextScope
				s.model.nextCategory, s.model.nextScope = -1, ""
				return ui.EventResult{Handled: true, Cmd: s.scopeChange(scope)}
			}
			s.model.nextCategory, s.model.nextScope = -1, ""
			s.CancelRemoteAccess()
			s.CancelCodeTools()
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CancelMsg{} }}
		}
		if kind != PromptDiscardEditor {
			return ui.EventResult{Handled: true}
		}
		if s.model.capabilityDraft != nil {
			s.capCatalog.closeEditor()
			s.capCatalog.detail = false
			s.capCatalog.syncRows()
		} else {
			s.model.cancelAccountEdit()
		}
		if next := s.capCatalog.nextOpen; next != nil {
			s.capCatalog.nextOpen = nil
			return s.openCapabilityNavigation(*next)
		}
		s.refreshForm()
		if s.model.nextScope != "" {
			scope := s.model.nextScope
			s.model.nextCategory, s.model.nextScope = -1, ""
			return ui.EventResult{Handled: true, Cmd: s.scopeChange(scope)}
		}
		if s.model.nextCategory >= 0 {
			s.model.SelectCategory(s.model.nextCategory)
			s.model.nextCategory = -1
			s.refreshForm()
		}
		if s.accountsOpen() {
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

// openCategory is the one page-navigation path for the rail and search. An
// open editor closes first; unsaved editor work asks before it is discarded
// and the navigation resumes after the decision.
func (s *WorkspaceSettingsSurface) openCategory(index int) ui.EventResult {
	handled := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	if s.model == nil || index < 0 || index >= len(s.model.categories) {
		return handled
	}
	if s.capCatalog.dirty() {
		s.model.nextCategory = index
		s.categories.syncItems()
		return s.requestPrompt(PromptDiscardEditor, "", "", 0)
	}
	if s.model.capabilityDraft != nil {
		s.capCatalog.closeEditor()
	}
	if s.model.accountEditor != nil {
		if change := s.leaveAccountEdit(); change.Cmd != nil {
			s.model.nextCategory = index
			s.categories.syncItems()
			return ui.EventResult{Handled: true, Cmd: change.Cmd, Invalidate: change.Invalidate | handled.Invalidate | ui.InvalidateFocus}
		}
	}
	if s.agents.draft != nil {
		if s.agents.dirty() {
			s.model.nextCategory = index
			s.model.SelectCategory(catAgents)
			s.syncModel()
			return s.agents.leave()
		}
		s.agents.closeDraft()
	}
	if s.lsp.draft != nil {
		// Server edits are already in the draft; an incomplete server stays
		// open with guidance rather than being half-saved.
		if s.lsp.keep(); s.lsp.draft != nil {
			s.model.SelectCategory(catLanguageServers)
			s.syncModel()
			return handled
		}
	}
	s.model.SelectCategory(index)
	s.categories.syncItems()
	s.refreshForm()
	return handled
}

func (s *WorkspaceSettingsSurface) openAccountEditor(create bool, providerID string) ui.EventResult {
	if !s.accountsOpen() || s.model.accountBusy {
		return ui.EventResult{Handled: true}
	}
	if err := s.model.beginAccountEdit(create, providerID); err != nil {
		s.model.accountError = err.Error()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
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
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	s.refreshForm()
	s.form.FocusFirst()
	s.FocusForm()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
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

func (s *WorkspaceSettingsSurface) requestPrompt(kind PromptKind, id, label string, count int) ui.EventResult {
	owner := s.model
	msg := PromptMsg{Target: owner, Kind: kind, ID: id, Label: label, RelatedCount: count}
	switch kind {
	case PromptRemoveAccount:
		before := provider.CloneAccount(owner.accounts[id])
		msg.beforeAccount = &before
		msg.AccountUses = setting.AccountUses(s.accountRemovalSettings(), id)
	case PromptDiscardEditor, PromptDiscardSettings:
		if kind == PromptDiscardSettings {
			msg.Label = s.pendingSettingsDetail(s.pendingSettings())
			msg.preferences = owner.preferenceDraftDigest()
			msg.agentEditor = s.agents.draft
			msg.agentDraft = formDraftBytes(s.agents.draft)
			msg.serverEditor, msg.serverDraft = s.lsp.draft, formDraftBytes(s.lsp.draft)
			msg.capabilityForm = owner.capabilityDraft
		}
		if owner.capabilityDraft != nil || kind == PromptDiscardSettings {
			msg.capabilityEditor = s.capCatalog
			msg.capabilityDraft = formDraftBytes(owner.capabilityDraft)
		}
		if owner.accountEditor != nil {
			owner.storeAccountForm()
			msg.accountEditor = owner.accountEditor
			draft := provider.CloneAccount(owner.accountEditor.draft)
			msg.accountDraft = &draft
		}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg {
		return msg
	}}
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
	if s.model == nil || s.model != msg.Target || s.model.accountBusy || s.model.Saving() {
		return false
	}
	switch msg.Kind {
	case PromptPendingSettings:
		return msg.Label != "" && msg.Label == s.pendingSettingsDetail(s.pendingSettings())
	case PromptRemoveCodeTools:
		return s.codeToolsPromptRelevant(msg)
	case PromptRevokeRemoteDevice:
		return s.remoteRevokeRelevant(msg)
	case PromptPlanReset:
		current, ok := s.model.planResetPrompt()
		return ok && s.accountsOpen() && msg.PlanReset != nil && current == *msg.PlanReset
	case PromptRemoveAccount:
		current, ok := s.model.accounts[msg.ID]
		return ok && s.accountsOpen() && s.model.accountID == msg.ID && msg.beforeAccount != nil && reflect.DeepEqual(current, *msg.beforeAccount) &&
			slices.Equal(msg.AccountUses, setting.AccountUses(s.accountRemovalSettings(), msg.ID))
	case PromptDiscardEditor:
		if s.model.capabilityDraft != nil && msg.capabilityEditor == s.capCatalog {
			return reflect.DeepEqual(formDraftBytes(s.model.capabilityDraft), msg.capabilityDraft)
		}
		if s.accountsOpen() && s.model.accountEditor != nil && s.model.accountEditor == msg.accountEditor && msg.accountDraft != nil {
			s.model.storeAccountForm()
			return reflect.DeepEqual(s.model.accountEditor.draft, *msg.accountDraft)
		}
		return false
	case PromptDiscardSettings:
		pending := s.pendingSettings()
		return pending.any() && s.pendingSettingsDetail(pending) == msg.Label &&
			s.model.preferenceDraftDigest() == msg.preferences && s.closeDraftsRelevant(msg)
	case PromptRemoveCapability:
		return s.capabilitiesOpen() && msg.capabilityEditor == s.capCatalog && msg.ID == s.capCatalog.id && msg.CapabilityAction != nil && reflect.DeepEqual(msg.capabilityDraft, s.capCatalog.entityBytes()) && s.model.capabilityPending == nil
	case PromptRemoveSearchMethod:
		_, saved := s.capCatalog.savedWebSearchRoute(msg.ID)
		return s.capabilitiesOpen() && msg.capabilityEditor == s.capCatalog && s.capCatalog.builtinWebOpen() && saved && msg.CapabilityAction != nil &&
			reflect.DeepEqual(msg.capabilityDraft, s.capCatalog.entityBytes()) && s.model.capabilityPending == nil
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
		if msg.accountDraft == nil || !reflect.DeepEqual(s.model.accountEditor.draft, *msg.accountDraft) {
			return false
		}
	}
	return reflect.DeepEqual(formDraftBytes(s.agents.draft), msg.agentDraft) &&
		reflect.DeepEqual(formDraftBytes(s.lsp.draft), msg.serverDraft) &&
		reflect.DeepEqual(formDraftBytes(s.model.capabilityDraft), msg.capabilityDraft)
}

// cancelAccountEdit is the account editor's Back and Esc: it discards the
// editor's changes and returns to the account list.
func (s *WorkspaceSettingsSurface) cancelAccountEdit() ui.EventResult {
	if s.model.accountBusy {
		return ui.EventResult{Handled: true}
	}
	s.model.cancelAccountEdit()
	s.refreshForm()
	s.FocusAccountList()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
}

// leaveAccountEdit runs when navigation (not Back) would close the account
// editor: changed edits are confirmed first, then the navigation resumes.
func (s *WorkspaceSettingsSurface) leaveAccountEdit() ui.EventResult {
	if s.model.accountBusy {
		return ui.EventResult{Handled: true}
	}
	if s.model.accountEditorDirty() {
		return s.requestPrompt(PromptDiscardEditor, "", "", 0)
	}
	return s.cancelAccountEdit()
}

// cancelSettings is Esc: an open editor goes back to its list, and the root
// closes the window without saving.
func (s *WorkspaceSettingsSurface) cancelSettings() ui.EventResult {
	if s.model != nil && s.model.Saving() {
		return ui.EventResult{Handled: true}
	}
	if s.capabilitiesOpen() && (s.capCatalog.detail || s.capCatalog.edit != "") {
		return s.capCatalog.back()
	}
	if s.agents.draft != nil {
		s.model.SelectCategory(catAgents)
		s.syncModel()
		return s.agents.back()
	}
	if s.model.accountBusy {
		return ui.EventResult{Handled: true}
	}
	if s.accountsOpen() {
		if s.model.accountEditor != nil {
			return s.cancelAccountEdit()
		}
	}
	if s.lspServersOpen() && s.lsp.draft != nil {
		return s.lsp.back()
	}
	if s.lspServersOpen() && (s.lsp.detail != nil || s.lsp.history || s.model.codeTools.preview != nil) {
		return s.lsp.backTool()
	}
	return s.RequestClose()
}

func (s *WorkspaceSettingsSurface) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Workspace settings"}
}

type settingsSearchField struct {
	ui.Base
	field *ui.FilterField
	owner *WorkspaceSettingsSurface
}

func (s *settingsSearchField) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return s.field.Measure(ctx, cs)
}
func (s *settingsSearchField) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (s *settingsSearchField) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	s.field.Paint(buf, ox+s.Bounds().X, oy+s.Bounds().Y, ctx)
}
func (s *settingsSearchField) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.owner == nil || s.owner.model == nil {
		return s.field.Handle(ctx, evt)
	}
	if s.owner.model.Saving() {
		return ui.EventResult{Handled: true}
	}
	result := s.field.Handle(ctx, evt)
	if evt.Kind == ui.EventMouseClick && s.owner.form.CloseOpenSelects() {
		result.Invalidate |= ui.InvalidatePaint | ui.InvalidateLayout
	}
	s.owner.model.SetSearchActive(true)
	if evt.IsKey() {
		key := evt.Key
		switch key.Code {
		case tea.KeyEnter:
			s.owner.model.SetSearchQuery(s.field.Value())
			// Entering a search result navigates like a rail click,
			// closing (or asking about) any open editor first.
			if navigation := s.owner.openCategory(s.owner.model.searchTarget()); navigation.Cmd != nil {
				return navigation
			}
			s.owner.model.EnterForm()
			s.owner.categories.syncItems()
			s.owner.refreshForm()
			if s.owner.accountsOpen() {
				s.owner.FocusAccountFilter()
			} else {
				s.owner.form.FocusFirst()
				s.owner.FocusForm()
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		case tea.KeyTab:
			if key.Mod.Contains(tea.ModShift) {
				s.owner.FocusScope()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
			}
			s.owner.model.SetSearchQuery(s.field.Value())
			s.owner.categories.syncItems()
			s.owner.refreshForm()
			s.owner.FocusCategories()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
		// Esc with a non-empty query is cleared by the FilterField itself;
		// Esc with an empty query is unhandled so the surface cancels.
	}
	s.owner.model.SetSearchQuery(s.field.Value())
	s.owner.categories.syncItems()
	s.owner.refreshForm()
	if result.Invalidate == 0 {
		result.Invalidate = ui.InvalidateLayout | ui.InvalidatePaint
	} else {
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return result
}
func (s *settingsSearchField) Semantics() ui.Semantics       { return s.field.Semantics() }
func (s *settingsSearchField) SetTokens(tokens *ui.TokenSet) { s.field.SetTokens(tokens) }

type settingsCategoryList struct {
	ui.Base
	list  *ui.List
	owner *WorkspaceSettingsSurface
}

// settingsTableFilter is the retained search field for the application account table.
// Its query changes the table projection, never the saved accounts.
type settingsTableFilter struct {
	ui.Base
	field *ui.FilterField
	owner *WorkspaceSettingsSurface
}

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
				s.owner.FocusCategories()
			} else {
				s.owner.focusID(WorkspaceSettingsAddID)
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
		s.owner.syncAccountControls()
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return result
}
func (s *settingsTableFilter) Semantics() ui.Semantics       { return s.field.Semantics() }
func (s *settingsTableFilter) SetTokens(tokens *ui.TokenSet) { s.field.SetTokens(tokens) }

func (s *settingsCategoryList) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return s.list.Measure(ctx, cs)
}
func (s *settingsCategoryList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.list.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (s *settingsCategoryList) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	s.list.Paint(buf, ox+s.Bounds().X, oy+s.Bounds().Y, ctx)
}
func (s *settingsCategoryList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.owner != nil && s.owner.model != nil && s.owner.model.Saving() {
		return ui.EventResult{Handled: true}
	}
	result := s.list.Handle(ctx, evt)
	if s.owner == nil || s.owner.model == nil {
		return result
	}
	if evt.Kind == ui.EventMouseClick && s.owner.form.CloseOpenSelects() {
		result.Invalidate |= ui.InvalidatePaint | ui.InvalidateLayout
	}
	if selected, ok := s.list.Selected(); ok {
		// A different page, or a click on the current page while one of
		// its editors is open (back to that page's top level). Hover and
		// wheel never navigate.
		reopen := evt.Kind == ui.EventMouseClick && s.owner.editorOpen()
		if index, ok := selected.Payload.(int); ok && (index != s.owner.model.SelectedCategory() || reopen) {
			navigation := s.owner.openCategory(index)
			if navigation.Cmd != nil || s.owner.model.SelectedCategory() != index {
				return navigation
			}
			result.Invalidate |= navigation.Invalidate
		}
	}
	if evt.IsKey() {
		key := evt.Key
		switch key.Code {
		case tea.KeyTab:
			if key.Mod.Contains(tea.ModShift) {
				s.owner.FocusSearch()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
			}
			s.owner.model.EnterForm()
			s.owner.refreshForm()
			if s.owner.accountsOpen() {
				s.owner.FocusAccountFilter()
			} else {
				s.owner.form.FocusFirst()
				s.owner.FocusForm()
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		case tea.KeyEnter, tea.KeyRight:
			s.owner.model.EnterForm()
			s.owner.refreshForm()
			if s.owner.accountsOpen() {
				s.owner.FocusAccountFilter()
			} else {
				s.owner.form.FocusFirst()
				s.owner.FocusForm()
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
	}
	return result
}
func (s *settingsCategoryList) Semantics() ui.Semantics       { return s.list.Semantics() }
func (s *settingsCategoryList) SetTokens(tokens *ui.TokenSet) { s.list.SetTokens(tokens) }

// syncItems reconciles the rail rows with the model. It re-anchors the
// viewport only when the selected category actually moved; keyboard
// navigation, a deep link, or a filtered row disappearing.
//
// The popup forwards every pointer event its children do not consume through
// HandleEvent → SetModel → syncModel, so this runs several times while the
// mouse merely crosses the window. Re-anchoring unconditionally snapped a
// wheel-scrolled rail back onto the selected category (the reported "sidebar
// jumps when I scroll then move the mouse or click"). A pointer resync keeps
// the same selection, so it must leave the reader's viewport alone.
func (s *settingsCategoryList) syncItems() {
	if s.owner == nil || s.owner.model == nil {
		return
	}
	previous := -1
	if current, ok := s.list.Selected(); ok {
		if index, ok := current.Payload.(int); ok {
			previous = index
		}
	}
	items := s.owner.model.CategoryItems()
	s.list.SetItemsStable(items)
	target := s.owner.model.SelectedCategory()
	for index, item := range items {
		if selected, ok := item.Payload.(int); ok && selected == target {
			// Select directly: List.SelectIndex would also re-anchor the
			// viewport, and choosing a page is not itself a scroll request.
			s.list.Selection().SetIndex(index)
			if previous != target {
				s.list.Scroll().EnsureVisible(index)
			}
			break
		}
	}
}

// settingsAccountTable retains row selection and scroll through ordinary
// paints. Clicking a different row selects it; Enter or a second click edits.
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
	case r.W >= 80:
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
	if row, ok := s.table.Selected(); ok && row.ID != previous {
		s.owner.model.selectAccount(row.ID)
		s.owner.syncAccountControls()
		result.Invalidate |= ui.InvalidatePaint
	}
	if evt.IsKey() {
		switch evt.Key.Code {
		case tea.KeyTab:
			if evt.Key.Mod.Contains(tea.ModShift) {
				s.owner.focusID(WorkspaceSettingsAddID)
			} else {
				s.owner.focusID(WorkspaceSettingsAccountBarID)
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
	cols := []ui.TableColumn{{ID: "name", Label: "Account", Track: ui.FractionGridTrack(3)}, {ID: "connection", Label: "Connection", Track: ui.FractionGridTrack(2)},
		{ID: "used", Label: "Used by", Track: ui.FractionGridTrack(3)}, {ID: "status", Label: "Credentials", Track: ui.FractionGridTrack(2)}}[:s.columns]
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
				if old[i].Cells[j].Text != rows[i].Cells[j].Text {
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
	visible := min(len(h.names), max(3, b.H-4))
	hgt := visible + 2
	y := h.cell.Y + 1
	if y+hgt > b.H {
		y = h.cell.Y - hgt
	}
	y = min(max(0, y), max(0, b.H-hgt))
	x := min(max(0, h.cell.X), max(0, b.W-w))
	h.scroll.SetViewport(visible)
	return ui.Rect{X: x, Y: y, W: w, H: hgt}
}

// paintAgentHover draws the open list over the rows: the shared popover frame,
// one agent name per row, and a scrollbar when the names do not fit.
func (s *settingsAccountTable) paintAgentHover(buf *surface.CellBuffer, ox, oy int) {
	h, r := s.hover, s.agentHoverRect()
	if h == nil || s.tokens == nil || r.W < 8 || r.H < 3 {
		return
	}
	frame := ui.NewWindowFrame(ui.NewID(s.ID(), "agents"), ui.FramePopover, s.tokens)
	frame.SetTitle("Agents")
	// The list is a reading surface: it closes by leaving it, not with a
	// close control.
	frame.SetClosable(false)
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

// Settings scope is a two-state toggle, not a content tab bar.
const (
	scopeTabApplication = "scope:application"
	scopeTabWorkspace   = "scope:workspace"
)

type settingsScopeStrip struct {
	ui.Base
	owner       *WorkspaceSettingsSurface
	application *scopeChoice
	workspace   *scopeChoice
}

func newSettingsScopeStrip(owner *WorkspaceSettingsSurface, tokens *ui.TokenSet) *settingsScopeStrip {
	s := &settingsScopeStrip{Base: ui.NewBase(WorkspaceSettingsScopeID), owner: owner}
	s.application = &scopeChoice{ToggleButton: ui.NewToggleButton(WorkspaceSettingsScopeID+"/application", " Application ", "settings.scope", tokens), target: scopeTabApplication}
	s.workspace = &scopeChoice{ToggleButton: ui.NewToggleButton(WorkspaceSettingsScopeID+"/workspace", " Workspace ", "settings.scope", tokens), target: scopeTabWorkspace}
	s.application.SetSwitchChrome(true)
	s.workspace.SetSwitchChrome(true)
	s.sync()
	return s
}

// sync projects the model's scope onto the strip.
func (s *settingsScopeStrip) sync() {
	workspace := s.owner != nil && s.owner.model != nil && s.owner.model.Scope() == setting.ScopeWorkspace
	s.application.SetChecked(!workspace)
	s.workspace.SetChecked(workspace)
	busy := s.owner != nil && s.owner.model != nil && s.owner.model.Saving()
	s.application.SetDisabled(busy)
	s.workspace.SetDisabled(busy)
}

func (s *settingsScopeStrip) SetTokens(tokens *ui.TokenSet) {
	s.application.SetTokens(tokens)
	s.workspace.SetTokens(tokens)
}

func (s *settingsScopeStrip) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: 24, H: 1})
}

func (s *settingsScopeStrip) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.sync()
	s.application.SetLabel(" Application ")
	s.workspace.SetLabel(" Workspace ")
	left := 13
	if r.W < 24 {
		s.application.SetLabel("Application")
		s.workspace.SetLabel("Workspace")
		left = min(12, r.W/2+1)
	}
	if r.W < 21 {
		s.application.SetLabel("App")
		s.workspace.SetLabel("Work")
		left = min(6, r.W/2)
	}
	s.application.Layout(ctx, ui.Rect{W: min(left, r.W), H: min(r.H, 1)})
	s.workspace.Layout(ctx, ui.Rect{X: left, W: max(0, min(11, r.W-left)), H: min(r.H, 1)})
}

func (s *settingsScopeStrip) Children() []ui.Component {
	return []ui.Component{s.application, s.workspace}
}

type scopeChoice struct {
	*ui.ToggleButton
	target string
}

func (c *scopeChoice) PointerFocusTarget() ui.ComponentID { return WorkspaceSettingsScopeID }
func (c *scopeChoice) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	result := c.ToggleButton.Handle(ctx, evt)
	if result.Action != nil {
		result.Action.Payload = c.target
	}
	return result
}
func (c *scopeChoice) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	result, err := c.ToggleButton.HandleControl(ctx, op)
	if result.Action != nil {
		result.Action.Payload = c.target
	}
	return result, err
}

func (s *settingsScopeStrip) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.owner == nil {
		return ui.EventResult{}
	}
	if s.owner.model != nil && s.owner.model.Saving() {
		return ui.EventResult{Handled: true}
	}
	if evt.IsKey() {
		key := evt.Key
		switch key.Code {
		case tea.KeyTab:
			if key.Mod.Contains(tea.ModShift) {
				s.owner.FocusActions()
			} else {
				s.owner.FocusSearch()
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyUp:
			s.owner.FocusCategories()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyLeft:
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "settings.scope", Payload: scopeTabApplication}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		case tea.KeyRight:
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "settings.scope", Payload: scopeTabWorkspace}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		case tea.KeyEnter, tea.KeySpace:
			next := scopeTabWorkspace
			if s.workspace.Checked() {
				next = scopeTabApplication
			}
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "settings.scope", Payload: next}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
	}

	return ui.EventResult{}
}

func (s *settingsScopeStrip) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleButton, Label: "Settings scope", Value: string(s.owner.model.Scope())}
}
