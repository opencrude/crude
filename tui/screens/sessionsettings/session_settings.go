package sessionsettings

import (
	"crude/text/textsearch"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

const (
	ScreenID  ui.ComponentID = "session-settings"
	FormID    ui.ComponentID = "session-settings/form"
	ActionsID ui.ComponentID = "session-settings/actions"
	FilterID  ui.ComponentID = "session-settings/model-filter"
	ListID    ui.ComponentID = "session-settings/model-list"
)

const (
	fieldMainAgent         = "main-agent"
	fieldProvider          = "connection"
	fieldModel             = "model"
	fieldThinking          = "thinking-effort"
	fieldServiceTier       = "service-tier"
	fieldMultiAgent        = "multi-agent"
	fieldCodeIntelligence  = "code-intelligence"
	fieldMemory            = "memory-enabled"
	fieldMaxSubAgents      = "max-sub-agents"
	fieldContextCompaction = "context-compaction-percent"
	fieldContextRetention  = "context-retention-tokens"
)

// Live-inheritance markers, mirroring session.InheritMain/InheritWorkspace.
const (
	InheritMainMarker      = "main"
	InheritWorkspaceMarker = "workspace"
)

type SaveMsg struct {
	Target   *Screen
	Settings setting.Settings
}
type SaveAsWorkspaceMsg struct {
	Target   *Screen
	Settings setting.Settings
}
type CancelMsg struct{ Target *Screen }
type ResetMsg struct{ Target *Screen }

type FetchModelsMsg struct {
	Target     *Screen
	ProviderID string
	AccountID  string
	Generation uint64
}

type page uint8

const (
	rootPage page = iota
	rolePage
	modelPage
	providerPage
	agentPage
)

var agentRoles = []struct {
	Key  string
	Name string
}{
	{Key: "default", Name: "Main Agent"},
	{Key: "researcher", Name: "Researcher"},
	{Key: "crafter", Name: "Crafter"},
	{Key: "errand", Name: "Errand"},
	{Key: "memory", Name: "Memory Agent"},
}

// Screen edits per-session agent overrides using the shared native form
// system. Durable settings data is supplied by the workspace boundary; this
// screen owns only retained interaction state.
type Screen struct {
	incognito bool
	ui.Base
	tokens    *ui.TokenSet
	page      page
	role      string
	formModel *ui.FormModel
	form      *ui.Form
	actions   *ui.ActionBar
	buttons   []ui.ActionBarButton // the commands of the page (setActions)
	phone     bool                 // SetPhone
	headingY  int                  // the row of the model columns' headings, or -1

	base      setting.Settings
	effective setting.Settings
	localBase setting.SessionPreferences
	// workspaceCodeIntel is the workspace LSP switch a session without its
	// own code-intelligence override follows.
	workspaceCodeIntel bool
	overrides          map[string]setting.Category
	accounts           map[string]provider.Account
	fetchGeneration    map[string]uint64
	models             map[string][]setting.ModelEntry
	snapshot           *snapshot
	pickerBreadcrumb   *ui.Breadcrumbs
	scrollbar          *ui.ScrollbarControl
	filterEditing      bool
	modelFilter        *ui.FilterField
	modelList          *ui.List
	modelQuery         string
	ruleBleedX         int
	ruleBleedW         int
}

type snapshot struct {
	effective setting.Settings
	overrides map[string]setting.Category
}

// New builds the session settings screen from the base and effective settings.
func New(th *theme.Theme, effective, base setting.Settings, overrides map[string]setting.Category) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	s := &Screen{
		Base: ui.NewBase(ScreenID), tokens: ui.NewTokenSet(th),
		base: cloneSettings(base), effective: cloneSettings(effective),
		overrides: copyCategoryMap(overrides), accounts: make(map[string]provider.Account), fetchGeneration: make(map[string]uint64),
		models: make(map[string][]setting.ModelEntry),
	}
	s.form = ui.NewDockedForm(FormID, nil, "", "", s.tokens)
	s.form.SetStackBelow(1 << 16)
	s.form.SetHideDescriptions(true)
	s.scrollbar = ui.NewScrollbarControl(ui.NewID(ScreenID, "scroll"), s.form.Scroll(), s.tokens)
	s.localBase = setting.SessionPreferencesOf(s.effective)
	s.localBase.Overrides = copyCategoryMap(overrides)
	s.pickerBreadcrumb = ui.NewBreadcrumbs(ui.NewID(ScreenID, "picker-breadcrumb"))
	s.modelFilter = ui.NewFilterField(FilterID, s.tokens)
	s.modelFilter.SetPrompt(ui.SearchGlyphEnd(s.tokens))
	s.modelFilter.SetPromptPlacement(ui.PromptEnd)
	s.modelFilter.SetPlaceholder("Search")
	s.modelFilter.OnChanged(func(q string) {
		s.modelQuery = q
		s.modelList.Selection().ClearSelection()
		s.modelList.Scroll().ScrollTo(0)
		if s.page == modelPage {
			// Filtering projects the same choices the form measures. Only
			// account or catalog changes need to rebuild their metadata.
			s.syncModelList()
			return
		}
		s.syncPickerList()
	})
	s.modelList = ui.NewList(ListID, s.tokens)
	s.modelList.SetFlushRows(true)
	s.modelList.SetActivateAction("session-settings.model.select")
	s.modelList.SetActivateOnClick(true)
	s.modelList.SetDefaultRowBackground(ui.ColorBg)
	s.openRoot()
	return s
}

// ConfigureAccounts projects application-owned credentials into this session picker.
// It never copies them into session settings or overrides.
func (s *Screen) ConfigureAccounts(accounts map[string]provider.Account) {
	for id, old := range s.accounts {
		if !reflect.DeepEqual(old, accounts[id]) {
			key := sessionModelKey(old.ProviderID, id)
			delete(s.models, key)
			s.fetchGeneration[key]++
		}
	}
	s.accounts = make(map[string]provider.Account, len(accounts))
	for id, a := range accounts {
		s.accounts[id] = provider.CloneAccount(a)
	}
	if s.page == rolePage {
		s.openRole(s.role)
	} else if s.page == rootPage {
		s.openRoot()
	} else if s.pickerPage() {
		s.syncPickerList()
	}
}
func sessionModelKey(providerID, accountID string) string { return providerID + "/" + accountID }
func (s *Screen) accountLabel(id string) string {
	if id == "" {
		return "No account selected"
	}
	return setting.AccountName(s.accounts, id)
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.form.SetTokens(tokens)
	s.scrollbar.SetTokens(tokens)
	s.actions.SetTokens(tokens)
	if s.modelFilter != nil {
		s.modelFilter.SetTokens(tokens)
	}
	if s.modelList != nil {
		s.modelList.SetTokens(tokens)
		s.modelList.SetDefaultRowBackground(ui.ColorBg)
	}
}

// SetRuleBleed records the deck row geometry supplied by the parent
// PanelDeck so the picker's divider can span the row edge to edge while
// list rows stay in the padded column; width 0 keeps the divider bounded.
func (s *Screen) SetRuleBleed(offsetX, width int) { s.ruleBleedX, s.ruleBleedW = offsetX, width }

func (s *Screen) Children() []ui.Component {
	if s.pickerPage() {
		return []ui.Component{s.pickerBreadcrumb, s.scrollbar, s.actions}
	}
	if ui.CompactWidth(s.Bounds().W) {
		return []ui.Component{s.pickerBreadcrumb, s.form, s.scrollbar, s.actions}
	}
	return []ui.Component{s.form, s.actions}
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: s.PreferredHeight(cs.MaxW, cs.MaxH)})
}

var _ ui.PreferredHeightComponent = (*Screen)(nil)

// PreferredHeight returns the dock height for the current page at width.
func (s *Screen) PreferredHeight(width, maxHeight int) int {
	if ui.CompactWidth(width) {
		return maxHeight
	}
	const chrome = 2 // Dock divider and buttons.
	if s.pickerPage() {
		fixed := 2 + 1 + chrome // Breadcrumb, rule, filter and actions.
		choices := len(s.accounts)
		switch s.page {
		case modelPage:
			fixed++ // Column headings.
			// Budget for two-line choices from the complete catalog. A
			// filter must not move the picker as matches come and go.
			choices = 2 * len(s.modelOptions())
		case agentPage:
			choices = len(s.effective.Agents.AgentProfiles) + 1
		}
		// Keep the normal eight result lines on a short desktop and
		// share extra space on a tall one with the transcript.
		return min(maxHeight, max(fixed+8, min(fixed+choices, maxHeight/2)))
	}
	return min(maxHeight, s.form.PreferredHeightAtWidth(width, max(0, maxHeight-chrome))+chrome)
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if s.phone {
		s.layoutPhone(ctx, r)
		return
	}
	narrow := ui.CompactWidth(r.W)
	const chrome = 2
	bodyH := max(1, r.H-chrome)
	if s.pickerPage() {
		if s.page == modelPage {
			if w := ui.ModelPickerWidth(s.modelOptions(), s.tokens); w > 0 {
				r.W = min(r.W, w+ui.ScrollbarWidth+1)
			}
		}
		short := bodyH < 6 || narrow && r.H < 12
		s.actions.SetShowRule(!short)
		filter := ui.Rect{Y: 2, W: r.W, H: 1}
		actions := ui.Rect{Y: bodyH, W: r.W, H: chrome}
		if short {
			// A short session deck can leave only two rows for this picker.
			// Share the first row and keep the rest for selectable results.
			s.pickerBreadcrumb.Layout(ctx, ui.Rect{})
			back := s.actions.Measure(ctx, ui.Constraints{MaxW: r.W, MaxH: 1})
			actions = ui.Rect{W: back.W, H: min(1, r.H)}
			filter = ui.Rect{X: back.W + 1, W: max(0, r.W-back.W-1), H: actions.H}
			bodyH = r.H
		} else {
			s.layoutTrail(ctx, r.W)
		}
		s.actions.Layout(ctx, actions)
		s.modelFilter.Layout(ctx, filter)
		listY := filter.Y + filter.H
		maxRows := bodyH - listY
		modelRows := s.modelList.ModelRows()
		modelW := r.W
		if modelRows {
			// Keep model columns aligned when filtering hides the scrollbar.
			modelW = max(0, modelW-ui.ScrollbarWidth-1)
		}
		available := maxRows
		if short && maxRows <= 2 {
			available = 1
		}
		stride, header := s.modelList.ModelRowLayout(modelW, available, ctx.Touch && maxRows >= 4)
		s.headingY = -1
		if header {
			s.headingY = listY
			listY++
		}
		list := ui.Rect{Y: listY, W: r.W, H: max(0, bodyH-listY)}
		scroll := s.modelList.Scroll()
		prev := scroll.Viewport()
		s.scrollbar.SetScroll(scroll)
		viewport := list.H / stride
		list = s.scrollbar.LayoutRightIf(ctx, list, 0, scroll.Content() > viewport)
		// Keep the table still when filtering hides the scrollbar. The
		// blank cell before the track is outside the selectable rows.
		if modelRows {
			list.W = modelW
		} else if !s.scrollbar.Bounds().Empty() {
			list.W = max(1, list.W-1)
		}
		s.modelList.Layout(ctx, list)
		if prev != scroll.Viewport() {
			scroll.EnsureVisible(s.modelList.Selection().Index())
		}
		return
	}
	s.form.SetCompact(!narrow)
	s.actions.SetWrap(narrow)
	s.actions.SetShowRule(!narrow || r.H >= 9)
	if narrow {
		s.layoutNarrowForm(ctx, r)
		return
	}
	s.actions.SetLabel("session-settings.role.inherit-main", "Inherit from main")
	s.actions.SetLabel("session-settings.role.inherit-workspace", "Inherit from workspace")
	s.pickerBreadcrumb.Layout(ctx, ui.Rect{})
	s.form.SetBreadcrumb(s.breadcrumbParts(), "session-settings.breadcrumb")
	s.form.Layout(ctx, ui.Rect{X: 0, Y: 0, W: r.W, H: bodyH})
	s.actions.Layout(ctx, ui.Rect{X: 0, Y: max(0, r.H-chrome), W: r.W, H: chrome})
}

// layoutTrail keeps navigation outside the scrollable phone form and picker.
func (s *Screen) layoutTrail(ctx ui.LayoutContext, width int) {
	parts := s.breadcrumbParts()
	if titleW := rendering.VisibleWidth(ui.TitleBreadcrumb(parts...)); titleW > width && titleW-rendering.VisibleWidth("Session ") <= width {
		parts[0] = "Settings"
	}
	s.pickerBreadcrumb.SetTrail(parts, ui.TitleBreadcrumbSeparator, "session-settings.breadcrumb", len(parts)-1)
	s.pickerBreadcrumb.SetAppearance(s.tokens, ui.ColorBg, ui.ColorFg, false)
	s.pickerBreadcrumb.Layout(ctx, ui.Rect{W: width, H: 1})
}

// shortenActions fits the commands of an agent to a narrow page.
func (s *Screen) shortenActions() {
	s.actions.SetLabel("session-settings.role.inherit-main", "From main")
	s.actions.SetLabel("session-settings.role.inherit-workspace", "From workspace")
}

func (s *Screen) layoutNarrowForm(ctx ui.LayoutContext, r ui.Rect) {
	s.shortenActions()
	actions := min(s.actions.HeightAt(ctx, r.W, r.H), max(1, r.H-2))
	s.actions.Layout(ctx, ui.Rect{Y: max(0, r.H-actions), W: r.W, H: actions})
	height := max(0, r.H-actions)
	header := 0
	if height >= 3 {
		s.layoutTrail(ctx, r.W)
		header = 1
		if height >= 7 {
			header++
		}
	} else {
		s.pickerBreadcrumb.Layout(ctx, ui.Rect{})
	}
	s.form.SetBreadcrumb(nil, "")
	body := ui.Rect{Y: header, W: r.W, H: height - header}
	overflow := s.form.PreferredHeightAtWidth(body.W, body.H+1) > body.H
	s.scrollbar.SetScroll(s.form.Scroll())
	s.form.Layout(ctx, s.scrollbar.LayoutRightIf(ctx, body, 0, overflow))
}

// AcceptsText requests the touch keyboard only for deliberate filter edits.
func (s *Screen) AcceptsText() bool { return s.pickerPage() && s.filterEditing }

// InitialFocus returns the mounted input owner when a retained page reopens.
func (s *Screen) InitialFocus() ui.ComponentID {
	if s.pickerPage() {
		return ScreenID
	}
	return FormID
}

func (s *Screen) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	if !s.pickerPage() && (s.phone || s.form.Bounds().Y != 2) {
		return
	}
	r := s.Bounds()
	x, y := originX+r.X, originY+r.Y
	bg := s.tokens.Color(ui.ColorBg)
	divider := s.tokens.Color(ui.ColorPopupDivider)
	divX, divW := x, r.W
	if s.ruleBleedW-s.ruleBleedX > r.W {
		divX, divW = x-s.ruleBleedX, s.ruleBleedW
	}
	if !s.pickerBreadcrumb.Bounds().Empty() {
		buf.WriteString(divX, y+1, strings.Repeat(string(ui.FirstRune(ui.DefaultGlyphsFromTokens(s.tokens).BorderH, '─')), max(0, divW)), divider, bg, 0)
	}
	if !s.pickerPage() {
		return
	}
	s.modelFilter.Paint(buf, x, y, ctx)
	if s.page == modelPage && s.headingY >= 0 {
		s.modelList.PaintModelHeader(buf, x, y+s.headingY)
	}
	s.modelList.Paint(buf, x, y, ctx)
}

func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if !s.pickerPage() {
		return ui.EventResult{}
	}
	if evt.Kind == ui.EventMouseClick || evt.Kind == ui.EventMouseMotion || evt.Kind == ui.EventMouseWheel {
		fr := s.modelFilter.Bounds()
		if fr.Contains(ctx.LocalX, ctx.LocalY) {
			if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
				s.filterEditing = true
			}
			return s.modelFilter.Handle(ui.EventContext{
				Theme: ctx.Theme, Focused: true,
				LocalX: ctx.LocalX - fr.X, LocalY: ctx.LocalY - fr.Y,
				ScreenX: ctx.ScreenX, ScreenY: ctx.ScreenY,
			}, evt)
		}
		lr := s.modelList.Bounds()
		if lr.Contains(ctx.LocalX, ctx.LocalY) {
			res := s.modelList.Handle(ui.EventContext{
				Theme: ctx.Theme, Focused: true,
				LocalX: ctx.LocalX - lr.X, LocalY: ctx.LocalY - lr.Y,
				ScreenX: ctx.ScreenX, ScreenY: ctx.ScreenY,
			}, evt)
			if res.Action != nil && s.isPickerSelectAction(res.Action.ID) {
				return s.commitPickerAction()
			}
			return res
		}
		return ui.EventResult{}
	}
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	key := evt.Key
	if key.Code == tea.KeyEsc {
		if s.modelFilter.Value() != "" {
			return s.modelFilter.Handle(ctx, evt)
		}
		return s.cancelOrBack()
	}
	switch key.Code {
	case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd, tea.KeyEnter:
		res := s.modelList.Handle(ctx, evt)
		if res.Action != nil && s.isPickerSelectAction(res.Action.ID) {
			return s.commitPickerAction()
		}
		return res
	case tea.KeyTab:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: ActionsID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return s.modelFilter.Handle(ctx, evt)
}

func (s *Screen) isPickerSelectAction(id string) bool {
	return id == "session-settings.model.select" || id == "session-settings.provider.select" || id == "session-settings.agent.select"
}

func (s *Screen) commitPickerAction() ui.EventResult {
	switch s.page {
	case agentPage:
		if selected, ok := s.modelList.Selected(); ok && selected.Selectable() {
			id := selected.ID
			if id == "default" {
				id = ""
			}
			s.selectMainAgent(id)
			s.openRoot()
			return focusFormResult(ui.InvalidateLayout)
		}
		return ui.EventResult{Handled: true}
	case modelPage:
		s.commitModelSelection()
	case providerPage:
		s.commitProviderSelection()
	}
	s.openRole(s.role)
	return focusFormResult(ui.InvalidateLayout)
}

// applyModelToEffective stages a model picker selection into the effective
// settings so returning to the role page (which rebuilds the form from
// effective) keeps the picked model instead of reverting to the old value.
func (s *Screen) applyModelToEffective(id string) {
	if s.role == "" || id == "" {
		return
	}
	cfg := s.roleCategory(s.role)
	cfg.Inherit = ""
	cfg.Model = id
	if !strings.HasPrefix(s.role, "profile/") {
		setCategory(&s.effective, s.role, cfg)
	}
	key := s.role
	if key == "default" && s.effective.SessionMainAgent != "" {
		key = "root/" + s.effective.SessionMainAgent
	}
	over := s.overrides[key]
	over.Model = id
	over.Inherit = ""
	s.overrides[key] = over
	s.refreshNamedAgent(s.role)
}

// applyProviderToEffective stages a provider picker selection into the
// effective settings for the current role so the role page rebuild keeps it.
func (s *Screen) applyProviderToEffective(id string) {
	if s.role == "" || id == "" {
		return
	}
	account, ok := s.accounts[id]
	if !ok {
		return
	}
	cfg := s.roleCategory(s.role)
	if cfg.AccountID != id {
		cfg.Model = ""
	}
	cfg.Inherit = ""
	cfg.Provider = account.ProviderID
	cfg.AccountID = id
	if !strings.HasPrefix(s.role, "profile/") {
		setCategory(&s.effective, s.role, cfg)
	}
	key := s.role
	if key == "default" && s.effective.SessionMainAgent != "" {
		key = "root/" + s.effective.SessionMainAgent
	}
	over := s.overrides[key]
	over.AccountID = id
	over.Model = ""
	over.Inherit = ""
	s.overrides[key] = over
	s.refreshNamedAgent(s.role)
}

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "session-settings.breadcrumb":
		index, ok := action.Payload.(int)
		if ok && index == 0 && s.page != rootPage {
			if !s.stageRoleBeforePicker() {
				return focusFormResult(ui.InvalidateLayout)
			}
			s.openRoot()
			return focusFormResult(ui.InvalidateLayout)
		}
		if ok && index == 1 && s.pickerPage() && s.page != agentPage {
			s.openRole(s.role)
			return focusFormResult(ui.InvalidateLayout)
		}
		return ui.EventResult{Handled: true}
	case "session-settings.role.open":
		if !s.validForm() {
			return focusFormResult(ui.InvalidateLayout)
		}
		s.applyRootForm()
		role, _ := action.Payload.(string)
		s.openRole(role)
		return focusFormResult(ui.InvalidateLayout)
	case "session-settings.agent.open":
		if !s.validForm() {
			return focusFormResult(ui.InvalidateLayout)
		}
		s.openAgentPicker()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Action: &ui.Action{ID: "ui.focus", Payload: ScreenID}}
	case "session-settings.agent.select":
		return s.commitPickerAction()
	case "session-settings.model.open":
		if !s.stageRoleBeforePicker() {
			return focusFormResult(0)
		}
		return ui.EventResult{Handled: true, Cmd: s.openModelPicker(), Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Action: &ui.Action{ID: "ui.focus", Payload: ScreenID}}
	case "session-settings.provider.open":
		if !s.stageRoleBeforePicker() {
			return focusFormResult(0)
		}
		return ui.EventResult{Handled: true, Cmd: s.openProviderPicker(), Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Action: &ui.Action{ID: "ui.focus", Payload: ScreenID}}
	case "session-settings.model.select":
		s.commitModelSelection()
		s.openRole(s.role)
		return focusFormResult(ui.InvalidateLayout)
	case "session-settings.provider.select":
		s.commitProviderSelection()
		s.openRole(s.role)
		return focusFormResult(ui.InvalidateLayout)
	case "form.select.open":
		fieldID, _ := action.Payload.(string)
		return ui.EventResult{Handled: true, Cmd: s.openSelect(fieldID), Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "form.changed":
		if s.page == rolePage {
			if speed := s.formModel.Field(fieldServiceTier); speed != nil {
				speed.Inherited = speed.Value.String() == ""
			}
		}
		s.applyRootForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	case "form.cancel":
		return s.cancelOrBack()
	case "form.exit.backward":
		s.actions.FocusLast()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: ActionsID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "form.exit.forward":
		s.actions.FocusFirst()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: ActionsID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "actionbar.exit.backward":
		if s.pickerPage() {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: ScreenID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		s.form.FocusLast()
		return focusFormResult(0)
	case "actionbar.exit.forward":
		if s.pickerPage() {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: ScreenID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		s.form.FocusFirst()
		return focusFormResult(0)
	case "session-settings.save":
		if !s.validForm() {
			return focusFormResult(ui.InvalidateLayout)
		}
		msg := SaveMsg{Target: s, Settings: s.ToSettings()}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }, Invalidate: ui.InvalidatePaint}
	case "session-settings.save-workspace":
		if !s.validForm() {
			return focusFormResult(ui.InvalidateLayout)
		}
		msg := SaveAsWorkspaceMsg{Target: s, Settings: s.ToSettings()}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }, Invalidate: ui.InvalidatePaint}
	case actionCancel:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "panel.close"}, Cmd: func() tea.Msg { return CancelMsg{Target: s} }, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "session-settings.reset":
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ResetMsg{Target: s} }, Invalidate: ui.InvalidatePaint}
	case "session-settings.role.apply":
		if !s.stageRoleBeforePicker() {
			return focusFormResult(0)
		}
		s.openRoot()
		return focusFormResult(ui.InvalidateLayout)
	case actionBack:
		if s.page == agentPage {
			s.openRoot()
			return focusFormResult(ui.InvalidateLayout)
		}
		if s.pickerPage() {
			s.openRole(s.role)
			return focusFormResult(ui.InvalidateLayout)
		}
		s.openRoot()
		return focusFormResult(ui.InvalidateLayout)
	case "session-settings.role.inherit-main":
		s.inheritMain(s.role)
		s.openRoot()
		return focusFormResult(ui.InvalidateLayout)
	case "session-settings.role.inherit-workspace":
		s.inheritWorkspace(s.role)
		s.openRoot()
		return focusFormResult(ui.InvalidateLayout)
	case "session-settings.role.reset-workspace":
		s.resetRole(s.role)
		s.openRoot()
		return focusFormResult(ui.InvalidateLayout)
	}
	return ui.EventResult{Action: &action}
}

func focusFormResult(extra ui.Invalidation) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: FormID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint | extra}
}

// Picker navigation rebuilds the role form; stage valid edits before leaving
// so a speed or other field change is not silently lost on return.
func (s *Screen) stageRoleBeforePicker() bool {
	if s.page != rolePage {
		return true
	}
	if !s.validForm() {
		return false
	}
	s.applyRoleForm()
	return true
}

func (s *Screen) validForm() bool {
	s.formModel.ValidateAll()
	for _, field := range s.formModel.Fields() {
		if field.HasErrors() {
			s.form.FocusField(field.ID)
			return false
		}
	}
	return true
}

func (s *Screen) openRoot() {
	from := s.role
	if s.page == agentPage {
		from = fieldMainAgent
	}
	s.page, s.role = rootPage, ""
	model := ui.NewFormModel()
	for _, role := range agentRoles {
		cfg := s.roleCategory(role.Key)
		over := s.overrides[role.Key]
		_, overridden := s.overrides[role.Key]
		inheritedFrom := "workspace"
		if over.Inherit == "main" {
			inheritedFrom = "main agent"
		}
		field := &ui.FieldState{
			ID: role.Key, Label: role.Name, Type: ui.FieldNav,
			Columns:       []string{cfg.Model, s.accountLabel(cfg.AccountID)},
			Target:        "session-settings.role.open",
			Inherited:     !overridden,
			InheritedFrom: inheritedFrom,
		}
		if s.phone {
			phoneSource(field)
		}
		model.AddField(field)
	}
	names := make([]string, 0, len(s.effective.Agents.AgentProfiles))
	for name := range s.effective.Agents.AgentProfiles {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		key := "profile/" + name
		cfg := s.roleCategory(key)
		_, overridden := s.overrides[key]
		field := &ui.FieldState{
			ID: key, Label: name, Type: ui.FieldNav,
			Columns: []string{cfg.Model, s.accountLabel(cfg.AccountID)},
			Target:  "session-settings.role.open", Inherited: !overridden,
			InheritedFrom: "workspace",
		}
		if s.phone {
			phoneSource(field)
		}
		model.AddField(field)
	}
	model.AddField(ui.SpacerFieldState("roles-gap"))
	model.AddField(&ui.FieldState{
		ID: fieldMainAgent, Label: "Default agent", Type: ui.FieldNav,
		Value: ui.StringValue(s.effective.SessionMainAgent), Description: s.mainAgentLabel(), Columns: []string{s.mainAgentLabel()},
		Target: "session-settings.agent.open",
	})
	multi := ui.BoolFieldState(fieldMultiAgent, "Use sub-agents", s.effective.Agents.Enabled,
		"This agent can give parts of its work to others.")
	// Match the first value column of the existing compact agent table.
	if s.effective.SessionMultiAgent == nil {
		multi.Inherited = true
		multi.InheritedFrom = "workspace"
	}
	model.AddField(multi)
	memory := ui.BoolFieldState(fieldMemory, "Memory", s.memoryEnabled(), "Agents use and add to the memories of the workspace, and Crude keeps your prompts. Off keeps only the chat.")
	if s.incognito {
		memory.Disabled = true
		memory.Description = "Incognito keeps memory and saved prompts off."
	}
	model.AddField(memory)
	code := ui.BoolFieldState(fieldCodeIntelligence, "Code Intelligence", s.codeIntelligenceEnabled(),
		"Agents can ask the language tools for errors, definitions and references.")
	if s.effective.SessionCodeIntelligence == nil {
		code.Inherited = true
		code.InheritedFrom = "workspace"
	}
	model.AddField(code)
	limit := ui.TextFieldState(fieldMaxSubAgents, "Sub-agents at once", strconv.Itoa(s.maxSubAgents()),
		"More of them wait for a free place.")
	limit.Numeric = true
	limit.Validator = func(v ui.FieldValue) []string {
		value, err := strconv.Atoi(strings.TrimSpace(v.String()))
		if err != nil || value < 1 || value > setting.MaxConcurrentSubAgents {
			return []string{fmt.Sprintf("Enter 1 to %d.", setting.MaxConcurrentSubAgents)}
		}
		return nil
	}
	if s.effective.SessionMaxSubAgents == nil {
		limit.Inherited = true
		limit.InheritedFrom = "workspace"
	}
	model.AddField(limit)
	s.formModel = model
	s.form.SetForm(model, s.title(), "")
	if from != "" && ui.CompactWidth(s.Bounds().W) {
		s.form.FocusField(from)
	}
	s.setActions(rootActions()...)
	s.actions.SetEnabled("session-settings.save-workspace", s.effective.SessionMainAgent == "")
}

func (s *Screen) mainAgentOptions() []ui.FormOption {
	return MainAgentOptions(s.effective.Agents, s.effective.SessionMainAgent)
}

// MainAgentOptions lists the roles and agent profiles that can lead a
// session. A disabled choice stays listed only when it is current.
func MainAgentOptions(agents setting.Agents, current string) []ui.FormOption {
	options := []ui.FormOption{{ID: "default", Label: "Main Agent"}}
	for _, role := range agentRoles[1:4] {
		cfg := agents.Categories[role.Key]
		if cfg.Enabled == nil || *cfg.Enabled || current == role.Key {
			options = append(options, ui.FormOption{ID: role.Key, Label: role.Name, Disabled: cfg.Enabled != nil && !*cfg.Enabled})
		}
	}
	keys := make([]string, 0, len(agents.AgentProfiles))
	for name := range agents.AgentProfiles {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	for _, name := range keys {
		profile := agents.AgentProfiles[name]
		role := agents.Categories[profile.Category]
		enabled := (profile.Enabled == nil || *profile.Enabled) && (role.Enabled == nil || *role.Enabled)
		if profile.Category != memoryRole && (enabled || current == "profile/"+name) {
			options = append(options, ui.FormOption{ID: "profile/" + name, Label: name, Detail: profile.Description, Disabled: !enabled})
		}
	}
	return options
}

func (s *Screen) mainAgentLabel() string {
	id := s.effective.SessionMainAgent
	if id == "" {
		return "Main Agent"
	}
	for _, option := range s.mainAgentOptions() {
		if option.ID == id {
			return option.Label
		}
	}
	return strings.TrimPrefix(id, "profile/") + " (unavailable)"
}

func rootActions() []ui.ActionBarButton {
	return []ui.ActionBarButton{
		{ID: ui.NewID(ActionsID, "save"), Label: "Save", Action: "session-settings.save", Variant: ui.VariantPrimary, Enabled: true},
		{ID: ui.NewID(ActionsID, "cancel"), Label: "Cancel", Action: actionCancel, Variant: ui.VariantSecondary, Enabled: true},
		{ID: ui.NewID(ActionsID, "reset"), Label: "Reset", Action: "session-settings.reset", Variant: ui.VariantDanger, Enabled: true},
		// Least common action sits last so it never crowds Save/Cancel/Reset.
		{ID: ui.NewID(ActionsID, "save-workspace"), Label: "Save as workspace", Action: "session-settings.save-workspace", Variant: ui.VariantSecondary, Enabled: true},
	}
}

func (s *Screen) openRole(role string) {
	from := s.page
	name := ""
	for _, candidate := range agentRoles {
		if candidate.Key == role {
			name = candidate.Name
			break
		}
	}
	if profileName, ok := strings.CutPrefix(role, "profile/"); ok {
		if _, exists := s.effective.Agents.AgentProfiles[profileName]; exists {
			name = profileName
		}
	}
	if name == "" {
		return
	}
	s.page, s.role = rolePage, role
	cfg := s.roleCategory(role)
	thinking := cfg.ThinkingEffort
	if thinking == "" {
		thinking = "none"
	}
	model := ui.NewFormModel()
	model.AddField(&ui.FieldState{
		ID: fieldProvider, Label: "Account", Type: ui.FieldNav,
		Value: ui.StringValue(cfg.AccountID), Description: s.accountLabel(cfg.AccountID), Columns: []string{s.accountLabel(cfg.AccountID)},
		Target: "session-settings.provider.open",
	})
	model.AddField(&ui.FieldState{
		ID: fieldModel, Label: "Model", Type: ui.FieldNav,
		Value: ui.StringValue(cfg.Model), Description: cfg.Model,
		Target: "session-settings.model.open",
	})
	model.AddField(ui.ThinkingFieldState(fieldThinking, thinking, ""))
	key := role
	if key == "default" && s.effective.SessionMainAgent != "" {
		key = "root/" + s.effective.SessionMainAgent
	}
	inherit := ui.FormOption{ID: "", Label: "Inherit"}
	if s.overrides[key].ServiceTier == "" && cfg.ServiceTier != "" {
		inherit.Label = "Inherit (" + ui.SpeedLabel(cfg.ServiceTier) + ")"
	}
	// The same speed choices as Settings: only what this role's account can send.
	native, known := []string(nil), false
	if account, ok := s.accounts[cfg.AccountID]; ok {
		native, known = setting.ModelServiceTiers(account, s.models[sessionModelKey(account.ProviderID, cfg.AccountID)], cfg.Model)
	}
	current := s.overrides[key].ServiceTier
	choices, sends := provider.SpeedChoices(native, known, current)
	speed := ui.SegmentedFieldState(fieldServiceTier, "Speed", ui.SpeedOptions(inherit, choices, current, sends), current,
		"Fast and Ultrafast cost more. Flex is slower and cheaper.")
	if speed.Value.String() == "" {
		speed.Inherited = true
		speed.InheritedFrom = "workspace"
	}
	model.AddField(speed)
	localCompaction := s.overrides[key].ContextCompactionPercent
	compactionField := ui.CompactionFieldState(fieldContextCompaction, localCompaction,
		"A summary replaces old text at this size. Enter Auto or a percent. 0 is off.")
	if localCompaction == nil {
		inherited := setting.FormatCompactionChoice(cfg.ContextCompactionPercent)
		switch inherited {
		case "":
			inherited = "Auto"
		case "0":
			inherited = "Off"
		}
		compactionField.Placeholder = "Inherit (" + inherited + ")"
	}
	model.AddField(compactionField)
	retentionText := ""
	if cfg.ContextRetentionTokens != nil {
		retentionText = strconv.Itoa(*cfg.ContextRetentionTokens)
	}
	retentionField := ui.TextFieldState(fieldContextRetention, "Keep word for word", retentionText, "How much old text a summary keeps as it was. Empty keeps what fits.")
	retentionField.Numeric, retentionField.Unit, retentionField.Placeholder = true, "tokens", "Auto"
	retentionField.Validator = func(value ui.FieldValue) []string {
		trimmed := strings.TrimSpace(value.String())
		if trimmed == "" {
			return nil
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil || parsed < setting.MinContextRetentionTokens || parsed > setting.MaxContextRetentionTokens {
			return []string{"Leave blank for Auto, or enter 1,000–200,000."}
		}
		return nil
	}
	model.AddField(retentionField)
	model.Commit()
	s.formModel = model
	s.form.SetForm(model, s.title(name), "")
	if ui.CompactWidth(s.Bounds().W) {
		switch from {
		case modelPage:
			s.form.FocusField(fieldModel)
		case providerPage:
			s.form.FocusField(fieldProvider)
		}
	}
	buttons := []ui.ActionBarButton{
		{ID: ui.NewID(ActionsID, "apply"), Label: "Apply", Action: "session-settings.role.apply", Variant: ui.VariantPrimary, Enabled: true},
		{ID: ui.NewID(ActionsID, "back"), Label: "Back", Action: actionBack, Variant: ui.VariantSecondary, Enabled: true},
	}
	// The main agent is the source of "inherit from main"; it cannot inherit
	// from itself, so that button only appears on the other roles. Both
	// surfaces can point at the live workspace main agent.
	if role != "default" && !strings.HasPrefix(role, "profile/") {
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "inherit-main"), Label: "Inherit from main", Action: "session-settings.role.inherit-main", Variant: ui.VariantSecondary, Enabled: true})
	}
	// Named agents already follow their workspace profile. Reset removes that
	// profile's session pins, so a second "inherit" button would do the same.
	if !strings.HasPrefix(role, "profile/") {
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "inherit-workspace"), Label: "Inherit from workspace", Action: "session-settings.role.inherit-workspace", Variant: ui.VariantSecondary, Enabled: true, KeepWithNext: true})
	}
	buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "reset-workspace"), Label: "Reset", Action: "session-settings.role.reset-workspace", Variant: ui.VariantDanger, Enabled: true})
	s.setActions(buttons...)
}

func (s *Screen) cancelOrBack() ui.EventResult {
	switch s.page {
	case agentPage:
		s.openRoot()
		return focusFormResult(ui.InvalidateLayout)
	case modelPage, providerPage:
		s.openRole(s.role)
		return focusFormResult(ui.InvalidateLayout)
	case rolePage:
		s.openRoot()
		return focusFormResult(ui.InvalidateLayout)
	default:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "panel.close"}, Cmd: func() tea.Msg { return CancelMsg{Target: s} }, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
}

func (s *Screen) currentAccountID() string {
	if s.formModel != nil {
		if f := s.formModel.Field(fieldProvider); f != nil {
			return f.Value.String()
		}
	}
	return s.roleCategory(s.role).AccountID
}
func (s *Screen) currentProviderID() string {
	if id := s.currentAccountID(); id != "" {
		return s.accounts[id].ProviderID
	}
	cfg := s.roleCategory(s.role)
	if cfg.Provider != "" {
		return cfg.Provider
	}
	return s.effective.ProviderID
}

func (s *Screen) OpenModelPicker(role string) tea.Cmd {
	if role == "" {
		role = "default"
	}
	s.openRole(role)
	return s.openModelPicker()
}

// OpenAccountPicker routes recovery directly to the session's selected
// account, without assigning a new account implicitly.
func (s *Screen) OpenAccountPicker(role string) tea.Cmd {
	if role == "" {
		role = "default"
	}
	s.openRole(role)
	return s.openProviderPicker()
}

func (s *Screen) openModelPicker() tea.Cmd {
	if s.role == "" {
		s.openRole("default")
	}
	s.page = modelPage
	s.filterEditing = false
	s.modelQuery = ""
	if s.modelFilter != nil {
		s.modelFilter.SetValue("")
		s.modelFilter.SetPlaceholder("Search models")
	}
	if s.modelList != nil {
		s.modelList.SetActivateAction("session-settings.model.select")
	}
	s.syncPickerList()
	s.setActions(ui.ActionBarButton{ID: ui.NewID(ActionsID, "back"), Label: "Back", Action: actionBack, Variant: ui.VariantSecondary, Enabled: true})
	return s.fetchModelsCmd()
}

func (s *Screen) openProviderPicker() tea.Cmd {
	if s.role == "" {
		s.openRole("default")
	}
	s.page = providerPage
	s.filterEditing = false
	s.modelQuery = ""
	if s.modelFilter != nil {
		s.modelFilter.SetValue("")
		s.modelFilter.SetPlaceholder("Search accounts")
	}
	if s.modelList != nil {
		s.modelList.SetActivateAction("session-settings.provider.select")
	}
	s.syncPickerList()
	s.setActions(ui.ActionBarButton{ID: ui.NewID(ActionsID, "back"), Label: "Back", Action: actionBack, Variant: ui.VariantSecondary, Enabled: true})
	return nil
}

func (s *Screen) openAgentPicker() {
	s.applyRootForm()
	s.page, s.role, s.modelQuery = agentPage, "", ""
	s.filterEditing = false
	s.modelFilter.SetValue("")
	s.modelFilter.SetPlaceholder("Search agents")
	s.modelList.SetActivateAction("session-settings.agent.select")
	s.syncPickerList()
	s.setActions(ui.ActionBarButton{ID: ui.NewID(ActionsID, "back"), Label: "Back", Action: actionBack, Variant: ui.VariantSecondary, Enabled: true})
}

func (s *Screen) fetchModelsCmd() tea.Cmd {
	providerID := s.currentProviderID()
	if providerID == "" {
		return nil
	}
	accountID := s.currentAccountID()
	account, ok := s.accounts[accountID]
	if !ok || account.ProviderID != providerID {
		return nil
	}
	if _, loaded := s.models[sessionModelKey(providerID, accountID)]; loaded {
		return nil
	}
	key := sessionModelKey(providerID, accountID)
	s.fetchGeneration[key]++
	generation := s.fetchGeneration[key]
	return func() tea.Msg {
		return FetchModelsMsg{
			Target: s, ProviderID: providerID, AccountID: accountID, Generation: generation,
		}
	}
}

func (s *Screen) syncPickerList() {
	if s.page == agentPage {
		query := strings.TrimSpace(s.modelQuery)
		match := textsearch.CompileFilter(query)
		var items []ui.ListItem
		for _, option := range s.mainAgentOptions() {
			if !match.MatchRow(option.Label, option.Detail) {
				continue
			}
			items = append(items, ui.ListItem{ID: option.ID, Label: option.Label, Detail: option.Detail, Disabled: option.Disabled, Payload: option.ID})
		}
		if len(items) == 0 {
			items = []ui.ListItem{{ID: "empty", Label: "No matching agents", Disabled: true}}
		}
		s.setPickerItems(fieldMainAgent, items)
		return
	}
	if s.page == providerPage {
		s.syncProviderList()
		return
	}
	if field := s.formModel.Field(fieldModel); field != nil {
		field.Options = ui.ModelOptions(s.models[sessionModelKey(s.currentProviderID(), s.currentAccountID())])
	}
	s.syncModelList()
}

func (s *Screen) modelOptions() []ui.FormOption {
	if field := s.formModel.Field(fieldModel); field != nil {
		return field.Options
	}
	return nil
}

func (s *Screen) syncModelList() {
	if s.modelList == nil {
		return
	}
	providerID := s.currentProviderID()
	options := s.modelOptions()
	query := strings.TrimSpace(s.modelQuery)
	match := textsearch.CompileFilter(query)
	items := make([]ui.ListItem, 0, len(options))
	for _, option := range options {
		if query != "" && !match.Match(option.Label, option.ID, option.Detail) {
			continue
		}
		items = append(items, option.ListItem())
	}
	if len(items) == 0 {
		label := "No matching models"
		if _, loaded := s.models[sessionModelKey(providerID, s.currentAccountID())]; !loaded {
			label = "Fetching models…"
			if _, exists := s.accounts[s.currentAccountID()]; !exists {
				label = "Select an account first"
			}
		} else if query == "" {
			label = "This account returned no models"
		}
		items = append(items, ui.ListItem{ID: "empty", Label: label, Disabled: true})
	}
	s.setPickerItems(fieldModel, items)
}

func (s *Screen) syncProviderList() {
	if s.modelList == nil {
		return
	}
	query := strings.TrimSpace(s.modelQuery)
	match := textsearch.CompileFilter(query)
	items := []ui.ListItem{}
	for id := range s.accounts {
		label := s.accountLabel(id)
		if query == "" || match.Match(label) {
			items = append(items, ui.ListItem{ID: id, Label: label, Payload: id})
		}
	}
	slices.SortFunc(items, func(a, b ui.ListItem) int {
		if cmp := strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(items) == 0 {
		label := "No matching accounts"
		if len(s.accounts) == 0 {
			label = "No accounts. Add one in Application Settings > Accounts"
		}
		items = append(items, ui.ListItem{ID: "empty", Label: label, Disabled: true})
	}
	s.setPickerItems(fieldProvider, items)
}

func (s *Screen) setPickerItems(fieldID string, items []ui.ListItem) {
	saved := -1
	if current := s.savedChoice(fieldID); current != "" {
		saved = slices.IndexFunc(items, func(item ui.ListItem) bool { return item.ID == current })
	}
	if s.phone && saved >= 0 {
		items[saved].Active = true
		if fieldID != fieldModel { // the end of a model's row has its prices
			items[saved].Trailing = ui.RowBadges{ui.CheckIcon.ForFont(s.tokens.NerdFont())}
		}
	}
	// Opening the picker shows the saved value. A search starts at the
	// first match and later catalog updates keep the user's position.
	if s.modelQuery != "" {
		s.modelList.SetItemsStable(items)
		return
	}
	s.modelList.SetItems(items)
	if saved >= 0 {
		s.modelList.SelectIndex(saved)
	}
}

// savedChoice is the identity of the choice that a picker's field holds.
func (s *Screen) savedChoice(fieldID string) string {
	if s.formModel == nil {
		return ""
	}
	field := s.formModel.Field(fieldID)
	if field == nil {
		return ""
	}
	current := field.Value.String()
	if fieldID == fieldMainAgent && current == "" {
		return "default"
	}
	if current == "" {
		return field.Description
	}
	return current
}

func (s *Screen) commitModelSelection() {
	item, ok := s.modelList.Selected()
	if !ok || !item.Selectable() {
		return
	}
	id, _ := item.Payload.(string)
	if id == "" {
		id = item.ID
	}
	if s.formModel != nil {
		s.formModel.SetValue(fieldModel, ui.StringValue(id))
		if field := s.formModel.Field(fieldModel); field != nil {
			field.Description = item.Label
		}
	}
	s.applyModelToEffective(id)
}

func (s *Screen) commitProviderSelection() {
	item, ok := s.modelList.Selected()
	if !ok || !item.Selectable() {
		return
	}
	id, _ := item.Payload.(string)
	if id == "" {
		id = item.ID
	}
	if _, ok := s.accounts[id]; !ok {
		return
	}
	s.applyProvider(id)
	s.applyProviderToEffective(id)
}

func (s *Screen) applyProvider(providerID string) {
	if s.formModel == nil || providerID == "" {
		return
	}
	account, ok := s.accounts[providerID]
	if !ok {
		return
	}
	s.formModel.SetValue(fieldProvider, ui.StringValue(providerID))
	if field := s.formModel.Field(fieldProvider); field != nil {
		field.Description = s.accountLabel(providerID)
	}
	if field := s.formModel.Field(fieldModel); field != nil {
		field.Description = field.Value.String()
		field.Options = ui.ModelOptions(s.models[sessionModelKey(account.ProviderID, providerID)])
		field.Errors, field.Loading, field.LoadMessage = nil, false, ""
	}
}

func (s *Screen) openSelect(fieldID string) tea.Cmd {
	switch fieldID {
	case fieldModel:
		return s.openModelPicker()
	case fieldProvider:
		return s.openProviderPicker()
	}
	return nil
}

// ApplyModelsForAccount stores a model list when its fetch generation is still current.
func (s *Screen) ApplyModelsForAccount(providerID, accountID string, generation uint64, models []setting.ModelEntry) {
	if a, ok := s.accounts[accountID]; !ok || a.ProviderID != providerID || generation == 0 || s.fetchGeneration[sessionModelKey(providerID, accountID)] != generation {
		return
	}
	s.models[sessionModelKey(providerID, accountID)] = models
	if s.formModel != nil && s.currentProviderID() == providerID && s.currentAccountID() == accountID {
		if field := s.formModel.Field(fieldModel); field != nil {
			field.Options = ui.ModelOptions(models)
			field.Errors, field.Loading, field.LoadMessage = nil, false, ""
		}
	}
	switch s.page {
	case modelPage:
		s.syncModelList()
	case providerPage:
		s.syncPickerList()
	case rolePage:
		s.form.SetForm(s.formModel, s.title(s.roleName()), "")
	}
}

func (s *Screen) ApplyModelsErrorForAccount(providerID, accountID string, generation uint64, message string) {
	if a, ok := s.accounts[accountID]; !ok || a.ProviderID != providerID || generation == 0 || s.fetchGeneration[sessionModelKey(providerID, accountID)] != generation {
		return
	}
	if s.formModel != nil && s.currentProviderID() == providerID && s.currentAccountID() == accountID {
		if field := s.formModel.Field(fieldModel); field != nil {
			field.Errors, field.Loading, field.LoadMessage = []string{message}, false, ""
		}
	}
	switch s.page {
	case modelPage:
		if s.currentProviderID() != providerID || s.currentAccountID() != accountID {
			return
		}
		if s.modelList != nil {
			s.modelList.SetItems([]ui.ListItem{{ID: "error", Label: message, Disabled: true}})
		}
	case providerPage:
		s.syncPickerList()
	case rolePage:
		s.form.SetForm(s.formModel, s.title(s.roleName()), "")
	}
}

func (s *Screen) roleName() string {
	for _, role := range agentRoles {
		if role.Key == s.role {
			return role.Name
		}
	}
	if name, ok := strings.CutPrefix(s.role, "profile/"); ok {
		return name
	}
	return s.role
}

func (s *Screen) title(parts ...string) string {
	if ui.CompactWidth(s.Bounds().W) {
		return "" // The fixed trail is outside the scrolling phone form.
	}
	return ui.TitleBreadcrumb(append([]string{"Session Settings"}, parts...)...)
}

func (s *Screen) breadcrumbParts() []string {
	parts := []string{"Session Settings"}
	if s.page != rootPage && s.page != agentPage {
		parts = append(parts, s.roleName())
	}
	switch s.page {
	case modelPage:
		parts = append(parts, "Model")
	case providerPage:
		parts = append(parts, "Account")
	case agentPage:
		parts = append(parts, "Default agent")
	}
	return parts
}

func (s *Screen) pickerPage() bool {
	return s.page == modelPage || s.page == providerPage || s.page == agentPage
}

func (s *Screen) applyRootForm() {
	if s.page != rootPage || s.formModel == nil {
		return
	}
	if selected := s.formModel.Field(fieldMainAgent); selected != nil && selected.Value.String() != s.effective.SessionMainAgent {
		s.selectMainAgent(selected.Value.String())
	}
	if field := s.formModel.Field(fieldMaxSubAgents); field != nil {
		if value, err := strconv.Atoi(strings.TrimSpace(field.Value.String())); err == nil && value >= 1 &&
			value <= setting.MaxConcurrentSubAgents && value != s.maxSubAgents() {
			s.effective.SessionMaxSubAgents = &value
			field.Inherited, field.InheritedFrom = false, ""
		}
	}
	// Pin code intelligence only when the user changed it; an untouched row
	// keeps following the workspace.
	if field := s.formModel.Field(fieldCodeIntelligence); field != nil && ui.BoolFieldValue(field) != s.codeIntelligenceEnabled() {
		s.effective.SessionCodeIntelligence = new(ui.BoolFieldValue(field))
		field.Inherited, field.InheritedFrom = false, ""
	}
	if field := s.formModel.Field(fieldMemory); field != nil && ui.BoolFieldValue(field) != s.memoryEnabled() {
		s.effective.SessionMemoryEnabled = new(ui.BoolFieldValue(field))
	}
	field := s.formModel.Field(fieldMultiAgent)
	if field == nil {
		return
	}
	if !field.Value.Equal(field.Initial) {
		enabled := ui.BoolFieldValue(field)
		s.effective.Agents.Enabled = enabled
		s.effective.SessionMultiAgent = new(enabled)
		field.Inherited, field.InheritedFrom = false, ""
	}
}

func (s *Screen) selectMainAgent(id string) {
	base := s.base.Agents.Categories["default"]
	if previous, ok := s.overrides["default"]; ok {
		if previous.AccountID != "" {
			base.AccountID = previous.AccountID
		}
		if previous.Model != "" {
			base.Model = previous.Model
		}
		if previous.ThinkingEffort != "" {
			base.ThinkingEffort = previous.ThinkingEffort
		}
		if previous.ServiceTier != "" {
			base.ServiceTier = previous.ServiceTier
		}
	}
	selected := base
	if id != "" {
		role := id
		if after, ok := strings.CutPrefix(id, "profile/"); ok {
			profile := s.effective.Agents.AgentProfiles[after]
			role = profile.Category
		}
		if configured, ok := s.base.Agents.Categories[role]; ok {
			selected = configured
			if roleOverride, exists := s.overrides[role]; exists {
				if roleOverride.AccountID != "" {
					selected.AccountID = roleOverride.AccountID
				}
				if roleOverride.Model != "" {
					selected.Model = roleOverride.Model
				}
				if roleOverride.ThinkingEffort != "" {
					selected.ThinkingEffort = roleOverride.ThinkingEffort
				}
				if roleOverride.ServiceTier != "" {
					selected.ServiceTier = roleOverride.ServiceTier
				}
			}
			if selected.AccountID == "" {
				selected.AccountID = base.AccountID
			}
			if selected.Model == "" {
				selected.Model = base.Model
			}
		}
		if after, ok := strings.CutPrefix(id, "profile/"); ok {
			profile := s.effective.Agents.AgentProfiles[after]
			if profile.AccountID != "" {
				selected.AccountID = profile.AccountID
			}
			if profile.Model != "" {
				selected.Model = profile.Model
			}
			if profile.ThinkingEffort != "" {
				selected.ThinkingEffort = profile.ThinkingEffort
			}
			if profile.ServiceTier != "" {
				selected.ServiceTier = profile.ServiceTier
			}
		}
		if pin, ok := s.overrides["root/"+id]; ok {
			if pin.AccountID != "" {
				selected.AccountID = pin.AccountID
			}
			if pin.Model != "" {
				selected.Model = pin.Model
			}
			if pin.ThinkingEffort != "" {
				selected.ThinkingEffort = pin.ThinkingEffort
			}
			if pin.ServiceTier != "" {
				selected.ServiceTier = pin.ServiceTier
			}
		}
	}
	s.effective.SessionMainAgent = id
	setCategory(&s.effective, "default", selected)
	if field := s.formModel.Field(fieldMainAgent); field != nil {
		field.Value = ui.StringValue(id)
		field.Description = s.mainAgentLabel()
	}
	s.actions.SetEnabled("session-settings.save-workspace", id == "")
	if field := s.formModel.Field("default"); field != nil {
		field.Columns = []string{selected.Model, s.accountLabel(selected.AccountID)}
	}
}

func cloneIntPtr(src *int) *int {
	if src == nil {
		return nil
	}
	value := *src
	return &value
}

func (s *Screen) applyRoleForm() {
	if s.page != rolePage {
		return
	}
	cfg := s.roleCategory(s.role)
	cfg.AccountID = s.formModel.Field(fieldProvider).Value.String()
	if cfg.AccountID != "" {
		if a, ok := s.accounts[cfg.AccountID]; ok {
			cfg.Provider = a.ProviderID
		} else {
			return
		}
	}
	cfg.Model = s.formModel.Field(fieldModel).Value.String()
	cfg.ThinkingEffort = s.formModel.Field(fieldThinking).Value.String()
	compaction, err := setting.ParseCompactionChoice(s.formModel.Field(fieldContextCompaction).Value.String())
	if err != nil {
		return
	}
	cfg.ContextCompactionPercent = compaction
	cfg.ContextRetentionTokens = nil
	if text := strings.TrimSpace(s.formModel.Field(fieldContextRetention).Value.String()); text != "" {
		retention, err := strconv.Atoi(text)
		if err != nil || retention < setting.MinContextRetentionTokens || retention > setting.MaxContextRetentionTokens {
			return
		}
		cfg.ContextRetentionTokens = &retention
	}
	// A manual override never carries a live-inherit marker.
	cfg.Inherit = ""
	key := s.role
	if key == "default" && s.effective.SessionMainAgent != "" {
		key = "root/" + s.effective.SessionMainAgent
	}
	override := s.overrides[key]
	if !s.formModel.Field(fieldProvider).Value.Equal(s.formModel.Field(fieldProvider).Initial) {
		override.AccountID = cfg.AccountID
		override.PersistentFor = ""
	}
	if !s.formModel.Field(fieldModel).Value.Equal(s.formModel.Field(fieldModel).Initial) {
		override.Model = cfg.Model
		override.PersistentFor = ""
	}
	if !s.formModel.Field(fieldThinking).Value.Equal(s.formModel.Field(fieldThinking).Initial) {
		override.ThinkingEffort = cfg.ThinkingEffort
		override.PersistentFor = ""
	}
	if !s.formModel.Field(fieldServiceTier).Value.Equal(s.formModel.Field(fieldServiceTier).Initial) {
		override.ServiceTier = s.formModel.Field(fieldServiceTier).Value.String()
	}
	if !s.formModel.Field(fieldContextCompaction).Value.Equal(s.formModel.Field(fieldContextCompaction).Initial) {
		override.ContextCompactionPercent = cloneIntPtr(cfg.ContextCompactionPercent)
	}
	if !s.formModel.Field(fieldContextRetention).Value.Equal(s.formModel.Field(fieldContextRetention).Initial) {
		override.ContextRetentionTokens = cloneIntPtr(cfg.ContextRetentionTokens)
	}
	if len(setting.Edits(setting.Category{}, override)) != 0 {
		s.overrides[key] = override
	} else {
		delete(s.overrides, key)
	}
	if strings.HasPrefix(s.role, "profile/") {
		s.refreshNamedAgent(s.role)
		if s.effective.SessionMainAgent == s.role {
			s.selectMainAgent(s.role)
		}
	} else {
		var parent setting.Category
		switch {
		case s.role == "default" && s.effective.SessionMainAgent != "":
			parent = s.roleCategory(s.effective.SessionMainAgent)
		case override.Inherit == "main":
			parent = s.roleCategory("default")
		default:
			parent = categoryFor(s.base, s.base, s.role)
		}
		cfg.ServiceTier = override.ServiceTier
		if cfg.ServiceTier == "" {
			cfg.ServiceTier = parent.ServiceTier
		}
		if override.ContextCompactionPercent == nil {
			cfg.ContextCompactionPercent = cloneIntPtr(parent.ContextCompactionPercent)
		}
		if override.ContextRetentionTokens == nil {
			cfg.ContextRetentionTokens = cloneIntPtr(parent.ContextRetentionTokens)
		}
		setCategory(&s.effective, s.role, cfg)
	}
}

func (s *Screen) resetRole(role string) {
	if role == "default" && s.effective.SessionMainAgent != "" {
		delete(s.overrides, "root/"+s.effective.SessionMainAgent)
		s.selectMainAgent(s.effective.SessionMainAgent)
		return
	}
	// Remove this role's local choice. The preview matches the corresponding
	// parent role; only explicit Inherit from Main follows the session root.
	delete(s.overrides, role)
	if strings.HasPrefix(role, "profile/") {
		s.refreshNamedAgent(role)
		if s.effective.SessionMainAgent == role {
			s.selectMainAgent(role)
		}
		return
	}
	if role == memoryRole {
		clearCategory(&s.effective, role)
		s.effective.Memory.MemoryCategory = s.base.Memory.MemoryCategory
		return
	}
	setCategory(&s.effective, role, categoryFor(s.base, s.base, role))
}

// inheritMain points a sub-agent at the live session main agent. No values are
// copied: editing the main agent later propagates to this role.
func (s *Screen) inheritMain(role string) {
	if role == "default" {
		return
	}
	delete(s.overrides, role)
	setCategory(&s.effective, role, inheritCategory("main"))
	s.overrides[role] = setting.Category{Inherit: "main"}
}

// inheritWorkspace removes a role's local choices to follow its own parent.
func (s *Screen) inheritWorkspace(role string) {
	if role == "default" && s.effective.SessionMainAgent != "" {
		s.selectMainAgent("")
	}
	s.resetRole(role)
}

func inheritCategory(inherit string) setting.Category {
	return setting.Category{Inherit: inherit}
}

// ToSettings folds the edited form into the settings that the session saves.
func (s *Screen) ToSettings() setting.Settings {
	s.applyRootForm()
	settings := cloneSettings(s.effective)
	settings.Agents.Enabled = s.effective.Agents.Enabled
	settings.SessionMultiAgent = cloneBoolPtr(s.effective.SessionMultiAgent)
	settings.SessionCodeIntelligence = cloneBoolPtr(s.effective.SessionCodeIntelligence)
	settings.SessionMemoryEnabled = cloneBoolPtr(s.effective.SessionMemoryEnabled)
	settings.SessionMaxSubAgents = cloneIntPtr(s.effective.SessionMaxSubAgents)
	settings.SessionMainAgent = s.effective.SessionMainAgent
	// Keep the preview current even if Errand changed after the memory edit.
	// Only SessionOverrides is saved, never the inherited connection.
	if override, ok := s.overrides[memoryRole]; ok {
		cfg := s.roleCategory(memoryRole)
		if override.Inherit != "" {
			cfg = override
		}
		setCategory(&settings, memoryRole, cfg)
		settings.Memory.MemoryCategory = cfg
	}
	main := categoryFor(settings, s.base, "default")
	settings.ProviderID, settings.AccountID, settings.Model = main.Provider, main.AccountID, main.Model
	settings.APIStandard, settings.ThinkingEffort = main.APIStandard, main.ThinkingEffort
	if account, ok := s.accounts[main.AccountID]; ok {
		settings.ProviderURL = account.Connection.ProviderURL
		settings.APIStandard = account.Connection.APIStandard
	}
	settings.APIKey, settings.ProviderAPIKey = "", ""
	settings.SessionOverrides = copyCategoryMap(s.overrides)
	settings.SessionEdits = setting.Edits(s.localBase, setting.SessionPreferencesOf(settings))
	if settings.SessionEdits == nil {
		settings.SessionEdits = []setting.Edit{}
	}
	return settings
}

func (s *Screen) SaveSnapshot() {
	s.snapshot = &snapshot{effective: cloneSettings(s.effective), overrides: copyCategoryMap(s.overrides)}
}

func (s *Screen) RestoreSnapshot() {
	if s.snapshot == nil {
		return
	}
	s.effective, s.overrides = cloneSettings(s.snapshot.effective), copyCategoryMap(s.snapshot.overrides)
	s.openRoot()
}

// ResetToWorkspace drops every per-session override and returns to the workspace values.
func (s *Screen) ResetToWorkspace(base setting.Settings) {
	s.base, s.effective, s.overrides = cloneSettings(base), cloneSettings(base), make(map[string]setting.Category)
	s.localBase = setting.SessionPreferencesOf(s.effective)
	s.localBase.Overrides = copyCategoryMap(s.overrides)
	s.effective.SessionMultiAgent = nil
	s.effective.SessionCodeIntelligence = nil
	s.effective.SessionMemoryEnabled = nil
	s.effective.SessionMaxSubAgents = nil
	s.openRoot()
}

// SetInheritance replaces the base, effective and override settings that the form shows.
func (s *Screen) SetInheritance(effective, base setting.Settings, overrides map[string]setting.Category) {
	s.base, s.effective, s.overrides = cloneSettings(base), cloneSettings(effective), copyCategoryMap(overrides)
	s.localBase = setting.SessionPreferencesOf(s.effective)
	s.localBase.Overrides = copyCategoryMap(overrides)
	s.openRoot()
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Session settings"}
}

// memoryRole is the memory agent's role key. Unlike the sub-agent roles it has
// no workspace entry in Agents.Categories: its configuration is owned by
// Memory.MemoryCategory, so it resolves through that field.
const memoryRole = setting.MemoryRoleID

// roleCategory resolves the draft, including edits made since the session
// snapshot. A resolved Memory Agent row is not a pin: rebuild its connection
// from explicit choices so a Thinking-only edit keeps following Errand.
func (s *Screen) roleCategory(role string) setting.Category {
	cfg := categoryFor(s.effective, s.base, role)
	if role != memoryRole {
		return cfg
	}
	pin := s.overrides[memoryRole]
	if pin.Inherit != "" {
		return cfg
	}
	memory := s.base.Memory.MemoryCategory
	account, model := setting.InheritRoleModel(pin.AccountID, pin.Model, memory.AccountID, memory.Model)
	errand := categoryFor(s.effective, s.base, setting.ErrandRoleID)
	cfg.AccountID, cfg.Model = setting.InheritAgentModel(account, model, errand.AccountID, errand.Model)
	if cfg.Model == "" {
		cfg.Model = setting.CodexRoleModel(memoryRole, s.accounts[cfg.AccountID])
	}
	if a, ok := s.accounts[cfg.AccountID]; ok {
		cfg.Provider = a.ProviderID
	}
	return cfg
}

// categoryFor returns a role's effective category for display. It resolves
// live-inheritance markers so a role pointed at the main/workspace agent shows
// the inherited provider/model rather than an empty row.
//
//   - Inherit="main"      → the session's main agent (default category)
//   - Inherit="workspace" → the workspace baseline's main agent (base default)
//
// base is the workspace baseline (concrete, no markers), so a workspace marker
// always terminates at a real value; it must never be the same settings object
// as the one carrying the marker.
func categoryFor(settings, base setting.Settings, role string) setting.Category {
	if name, ok := strings.CutPrefix(role, "profile/"); ok {
		profile, exists := settings.Agents.AgentProfiles[name]
		if !exists {
			return setting.Category{}
		}
		parent := profile.Category
		switch parent {
		case "researcher", "crafter", "errand", memoryRole:
		default:
			return setting.Category{}
		}
		cfg := categoryFor(settings, base, parent)
		if profile.AccountID != "" {
			cfg.AccountID = profile.AccountID
		}
		if profile.Model != "" {
			cfg.Model = profile.Model
		}
		if profile.ThinkingEffort != "" {
			cfg.ThinkingEffort = profile.ThinkingEffort
		}
		if profile.ServiceTier != "" {
			cfg.ServiceTier = profile.ServiceTier
		}
		if profile.ContextCompactionPercent != nil {
			cfg.ContextCompactionPercent = cloneIntPtr(profile.ContextCompactionPercent)
		}
		if profile.ContextRetentionTokens != nil {
			cfg.ContextRetentionTokens = cloneIntPtr(profile.ContextRetentionTokens)
		}
		return cfg
	}
	if role == "" || role == "default" {
		if cfg, ok := settings.Agents.Categories["default"]; ok {
			if cfg.Inherit == InheritWorkspaceMarker && base.Agents.Categories != nil {
				return categoryFor(base, base, "default")
			}
			return cfg
		}
		return setting.Category{
			Provider: settings.ProviderID, AccountID: settings.AccountID, Model: settings.Model,
			ThinkingEffort: settings.ThinkingEffort,
		}
	}
	if cfg, ok := settings.Agents.Categories[role]; ok {
		switch cfg.Inherit {
		case InheritMainMarker:
			return categoryFor(settings, base, "default")
		case InheritWorkspaceMarker:
			return categoryFor(base, base, role)
		}
		return cfg
	}
	if role == memoryRole {
		return setting.CloneCategory(settings.Memory.MemoryCategory)
	}
	// A role with no explicit category inherits the session main agent.
	return categoryFor(settings, base, "default")
}

// refreshNamedAgent rebuilds the displayed profile from its workspace source
// and the session's sparse edits. It never rewrites the workspace catalog.
func (s *Screen) refreshNamedAgent(role string) {
	name, ok := strings.CutPrefix(role, "profile/")
	if !ok {
		return
	}
	profile, exists := s.base.Agents.AgentProfiles[name]
	if !exists {
		return
	}
	override := s.overrides[role]
	if override.AccountID != "" {
		profile.AccountID = override.AccountID
	}
	if override.Model != "" {
		profile.Model = override.Model
	}
	if override.ThinkingEffort != "" {
		profile.ThinkingEffort = override.ThinkingEffort
	}
	if override.ServiceTier != "" {
		profile.ServiceTier = override.ServiceTier
	}
	if override.ContextCompactionPercent != nil {
		profile.ContextCompactionPercent = cloneIntPtr(override.ContextCompactionPercent)
	}
	if override.ContextRetentionTokens != nil {
		profile.ContextRetentionTokens = cloneIntPtr(override.ContextRetentionTokens)
	}
	if s.effective.Agents.AgentProfiles == nil {
		s.effective.Agents.AgentProfiles = make(map[string]setting.AgentProfile)
	}
	s.effective.Agents.AgentProfiles[name] = profile
}

func setCategory(settings *setting.Settings, role string, cfg setting.Category) {
	if settings.Agents.Categories == nil {
		settings.Agents.Categories = make(map[string]setting.Category)
	}
	settings.Agents.Categories[role] = cfg
}

// clearCategory removes a role's session-level category so the role resolves
// through its own workspace-level source again. Used by the memory agent, whose
// workspace setting is Memory.MemoryCategory rather than the main agent.
func clearCategory(settings *setting.Settings, role string) {
	if settings.Agents.Categories != nil {
		delete(settings.Agents.Categories, role)
	}
}

func copyCategoryMap(src map[string]setting.Category) map[string]setting.Category {
	dst := make(map[string]setting.Category, len(src))
	for key, value := range src {
		value.AllowedTools = slices.Clone(value.AllowedTools)
		value.DeniedTools = slices.Clone(value.DeniedTools)
		value.SkillModes = maps.Clone(value.SkillModes)
		value.ContextCompactionPercent = cloneIntPtr(value.ContextCompactionPercent)
		value.ContextRetentionTokens = cloneIntPtr(value.ContextRetentionTokens)
		dst[key] = value
	}
	return dst
}

func cloneSettings(src setting.Settings) setting.Settings {
	dst := src
	dst.Capabilities = captypes.Clone(src.Capabilities)
	dst.Agents.AgentProfiles = setting.CloneAgentProfiles(src.Agents.AgentProfiles)
	dst.Agents.Categories = copyCategoryMap(src.Agents.Categories)
	dst.SessionOverrides = copyCategoryMap(src.SessionOverrides)
	dst.SessionMultiAgent = cloneBoolPtr(src.SessionMultiAgent)
	dst.SessionCodeIntelligence = cloneBoolPtr(src.SessionCodeIntelligence)
	dst.SessionMemoryEnabled = cloneBoolPtr(src.SessionMemoryEnabled)
	dst.SessionMaxSubAgents = cloneIntPtr(src.SessionMaxSubAgents)
	dst.SessionTurnLogs = cloneBoolPtr(src.SessionTurnLogs)
	// Memory.MemoryCategory is the memory role's workspace-level source; clone
	// its pointer so the base and effective layers never share one int.
	dst.Memory.MemoryCategory.ContextCompactionPercent = cloneIntPtr(src.Memory.MemoryCategory.ContextCompactionPercent)
	dst.Memory.MemoryCategory.ContextRetentionTokens = cloneIntPtr(src.Memory.MemoryCategory.ContextRetentionTokens)
	return dst
}

func cloneBoolPtr(src *bool) *bool {
	if src == nil {
		return nil
	}
	value := *src
	return &value
}

var _ ui.Component = (*Screen)(nil)
var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)

// SetWorkspaceCodeIntelligence supplies the inherited code-intelligence value.
func (s *Screen) SetWorkspaceCodeIntelligence(enabled bool) {
	if s.workspaceCodeIntel == enabled {
		return
	}
	s.workspaceCodeIntel = enabled
	if s.page == rootPage {
		s.openRoot()
	}
}

func (s *Screen) codeIntelligenceEnabled() bool {
	if s.effective.SessionCodeIntelligence != nil {
		return *s.effective.SessionCodeIntelligence
	}
	return s.workspaceCodeIntel
}

// SetIncognito keeps the session privacy floor visible through resets.
func (s *Screen) SetIncognito(enabled bool) {
	if s.incognito == enabled {
		return
	}
	s.incognito = enabled
	if !enabled {
		s.openRoot()
		return
	}
	if f := s.formModel.Field(fieldMemory); f != nil {
		f.Disabled = true
		f.Value = ui.BoolValue(false)
		f.Description = "Incognito keeps memory and saved prompts off."
	}
}

func (s *Screen) memoryEnabled() bool {
	if s.incognito {
		return false
	}
	return s.effective.SessionMemoryEnabled == nil || *s.effective.SessionMemoryEnabled
}

// maxSubAgents is the session's effective sub-agent limit.
func (s *Screen) maxSubAgents() int {
	switch {
	case s.effective.SessionMaxSubAgents != nil:
		return *s.effective.SessionMaxSubAgents
	case s.effective.Agents.MaxConcurrent > 0:
		return s.effective.Agents.MaxConcurrent
	}
	return 4
}
