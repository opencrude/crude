package settingspages

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

// Search methods are account routes of the built-in web connection. The list
// is a detail collection page; one route opens in its own editor.
const (
	webSearchPage   = "search"
	webRouteEditor  = "web-search-route"
	webRouteOn      = "route-on"
	webRouteAccount = "route-account"
	webRouteModel   = "route-model"
)

func (c *capabilityCatalog) builtinWebOpen() bool {
	return c.kind == captypes.KindMCP && c.model.capabilities.Connections[c.id].IsBuiltinWeb()
}

// savedWebSearchRoutes reads the published Application search methods. A
// workspace cannot add or redirect them, so both scopes read the same list.
func (c *capabilityCatalog) savedWebSearchRoutes() []captypes.WebSearchRoute {
	model := c.model
	if model.capabilitySnapshot.Generation > 0 {
		return model.capabilitySnapshot.Settings.WebSearchRoutes
	}
	return model.appDefaults.Capabilities.WebSearchRoutes
}

func (c *capabilityCatalog) savedWebSearchRoute(id string) (captypes.WebSearchRoute, bool) {
	for _, route := range c.savedWebSearchRoutes() {
		if route.ID == id {
			return route, true
		}
	}
	return captypes.WebSearchRoute{}, false
}

func protocolLabel(account provider.Account) string {
	if protocol, ok := provider.ProtocolByID(account.Connection.APIStandard); ok {
		return protocol.Info().Name
	}
	return mapDefault(account.Connection.APIStandard, "Unknown protocol")
}

func (c *capabilityCatalog) webRouteAccountLabel(route captypes.WebSearchRoute) string {
	return setting.AccountName(c.model.accounts, route.Account)
}

func (c *capabilityCatalog) webRouteObservation(route captypes.WebSearchRoute) (captypes.WebSearchObservation, bool) {
	observation, ok := c.model.capabilitySnapshot.WebSearch[route.ID]
	return observation, ok
}

func latencyText(milliseconds int64) string {
	latency := time.Duration(milliseconds) * time.Millisecond
	if latency < time.Second {
		return fmt.Sprintf("%d ms", latency.Milliseconds())
	}
	return fmt.Sprintf("%.1f s", latency.Seconds())
}

// webRouteStatus is the row status: Off, or the latest outcome of a route
// that is on.
func (c *capabilityCatalog) webRouteStatus(route captypes.WebSearchRoute) string {
	if route.Disabled {
		return "Off"
	}
	if supported, _ := provider.WebSearchSupport(c.model.accounts[route.Account]); !supported {
		return "On · Account unavailable"
	}
	observation, ok := c.webRouteObservation(route)
	switch {
	case !ok:
		return "On · Not checked yet"
	case observation.Working:
		return "On · Working · " + latencyText(observation.LatencyMS)
	default:
		return "On · Failed"
	}
}

// webRouteModelLabel is the model of a route. Some accounts search without one.
func (c *capabilityCatalog) webRouteModelLabel(route captypes.WebSearchRoute) string {
	if supported, needsModel := provider.WebSearchSupport(c.model.accounts[route.Account]); supported && !needsModel {
		return "Not used"
	}
	return route.Model
}

// webMethodsSummary says what a web search asks now.
func (c *capabilityCatalog) webMethodsSummary() string {
	on := 0
	for _, route := range c.savedWebSearchRoutes() {
		if !route.Disabled {
			on++
		}
	}
	if on == 0 {
		return "Free engines"
	}
	return "Free engines and " + countLabel("1 account", "%d accounts", on)
}

// webSearchText is the last result of the selected method.
func (c *capabilityCatalog) webSearchText() string {
	about := "Every method that is on runs with each search. Pages that more methods find come first. Charges can apply."
	if c.model.capabilityScope() == captypes.ScopeWorkspace {
		about = "Search methods belong to Application Settings. Switch to Application to change them."
	}
	route, ok := c.selectedWebSearchRoute()
	if !ok {
		return about
	}
	account := c.model.accounts[route.Account]
	supported, _ := provider.WebSearchSupport(account)
	result := "Not checked yet. Choose Test, or run a web search."
	if account.ID == "" {
		result = "This account is no longer available. Open the method and choose another account."
	} else if !supported {
		result = "This account cannot search the web. Open the method and choose another account."
	} else if observation, ok := c.webRouteObservation(route); ok {
		checked := time.Unix(observation.At, 0).Format("15:04")
		if observation.Working {
			result = fmt.Sprintf("Working. %s in %s at %s.", countLabel("1 source", "%d sources", observation.Results), latencyText(observation.LatencyMS), checked)
		} else {
			result = fmt.Sprintf("Failed at %s. %s", checked, observation.Detail)
		}
	}
	return c.webRouteAccountLabel(route) + ": " + result + "\n\n" + about
}

func (c *capabilityCatalog) webSearchActions() []ui.ActionBarButton {
	if c.model.capabilityScope() != captypes.ScopeApplication {
		return nil
	}
	_, selected := c.selectedWebSearchRoute()
	add := primaryButton("Add method", "add-route")
	add.Enabled = len(c.savedWebSearchRoutes()) < captypes.MaxWebSearchRoutes
	buttons := []ui.ActionBarButton{add, capabilityButton("Edit", "edit-route"), capabilityButton("Test", "test-route"), dangerButton("Remove", "remove-route")}
	for i := range buttons[1:] {
		buttons[i+1].Enabled = selected
	}
	return buttons
}

// webRouteOperation runs a command on the selected method or the open editor.
func (c *capabilityCatalog) webRouteOperation(operation string, payload any) ui.EventResult {
	if c.dirty() && (operation == "add-route" || operation == "edit-route") {
		return c.owner.requestPrompt(PromptMsg{Kind: PromptDiscardEditor})
	}
	if operation == "add-route" {
		return c.openWebRouteEditor(captypes.WebSearchRoute{ID: newWebSearchRouteID()})
	}
	if operation == "confirm-remove-route" {
		request, ok := payload.(captypes.Action)
		if !ok || request.WebSearchRoute == nil || request.Operation != captypes.RemoveWebSearchRoute {
			return c.changed()
		}
		return c.submit(request)
	}
	route, ok := c.selectedWebSearchRoute()
	if operation == "test-route" && c.edit == webRouteEditor {
		var err error
		if route, err = c.webRouteDraft(); err != nil {
			c.setMessage(sentence(err.Error()), ui.ColorWarning)
			return c.changed()
		}
		ok = true
	}
	if !ok {
		c.setMessage("Select a search method first.", ui.ColorWarning)
		return c.changed()
	}
	switch operation {
	case "edit-route":
		return c.openWebRouteEditor(route)
	case "test-route":
		return c.submit(c.webRouteAction(captypes.TestWebSearchRoute, route))
	}
	request := c.webRouteAction(captypes.RemoveWebSearchRoute, route)
	label := c.webRouteAccountLabel(route)
	if route.Model != "" {
		label += " · " + route.Model
	}
	return c.owner.requestPrompt(PromptMsg{Kind: PromptRemoveSearchMethod, ID: route.ID, Label: label, CapabilityAction: &request, capabilityDraft: c.entityBytes(c.id), capabilityEditor: c})
}

func (c *capabilityCatalog) selectedWebSearchRoute() (captypes.WebSearchRoute, bool) {
	row, ok := c.items.Selected()
	if !ok || !c.builtinWebOpen() {
		return captypes.WebSearchRoute{}, false
	}
	route, valid := row.Payload.(captypes.WebSearchRoute)
	return route, valid
}

func newWebSearchRouteID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return "r" + hex.EncodeToString(raw[:])
}

// openWebRouteEditor edits a saved route or a new one. It never starts a
// search.
func (c *capabilityCatalog) openWebRouteEditor(route captypes.WebSearchRoute) ui.EventResult {
	model := c.model
	if !c.builtinWebOpen() {
		return c.changed()
	}
	c.saveListState()
	c.edit = webRouteEditor
	c.setMessage("", ui.ColorMuted)
	c.webRoute = route
	on := ui.BoolFieldState(webRouteOn, "Use this method", !route.Disabled, "Every method that is on runs with each search.")
	account := ui.SelectFieldState(webRouteAccount, "Account", route.Account, nil, "")
	account.Placeholder = "Choose an account"
	modelField := ui.ModelFieldState(webRouteModel, "Model", route.Model, nil, "Choose a model that can search the web, or enter its exact ID.")
	if model.capabilityScope() != captypes.ScopeApplication {
		on.Disabled, account.Disabled, modelField.Disabled = true, true, true
	}
	model.capabilityDraft = formModel(on, account, modelField)
	model.syncWebRouteAccount()
	model.syncWebRouteModel()
	c.webRouteAccount = route.Account
	c.facts = nil
	c.form.SetForm(model.capabilityDraft, "", "")
	c.baseline = formDraftBytes(model.capabilityDraft)
	c.form.FocusField(webRouteAccount)
	c.owner.focusID(c.form.ID())
	result := c.changed()
	result.Cmd = c.prefetchWebRouteModels()
	c.actions()
	return result
}

// Update the choices in place. Replacing the form would discard the draft,
// the live filter and the list cursor when another Settings page saves.
func (m *Model) syncWebRouteAccount() {
	if m.capabilityDraft == nil {
		return
	}
	account := m.capabilityDraft.Field(webRouteAccount)
	if account == nil {
		return
	}
	selected := account.Value.String()
	options := make([]ui.FormOption, 0, len(m.accounts))
	for id, account := range m.accounts {
		if supported, _ := provider.WebSearchSupport(account); supported {
			options = append(options, ui.FormOption{ID: id, Label: setting.AccountName(m.accounts, id)})
		}
	}
	sort.Slice(options, func(i, j int) bool {
		if strings.EqualFold(options[i].Label, options[j].Label) {
			return options[i].ID < options[j].ID
		}
		return strings.ToLower(options[i].Label) < strings.ToLower(options[j].Label)
	})
	hasAccounts := len(options) != 0
	if selected != "" && !slices.ContainsFunc(options, func(option ui.FormOption) bool { return option.ID == selected }) {
		options = append(options, ui.FormOption{ID: selected, Label: setting.AccountName(m.accounts, selected) + " (unavailable)", Disabled: true})
	}
	accountHelp := "Crude sends each search query to this account. Charges can apply."
	if !hasAccounts {
		accountHelp = "No account can search the web. Add an account that supports web search in Accounts."
	}
	account.Options = options
	if supported, _ := provider.WebSearchSupport(m.accounts[selected]); !supported {
		account.Description = accountHelp
	}
}

// syncWebRouteModel follows the chosen account: a protocol that searches
// without a model shows Not used; other protocols list the account's models.
func (m *Model) syncWebRouteModel() {
	form := m.capabilityDraft
	if form == nil || form.Field(webRouteModel) == nil {
		return
	}
	accountID := form.Field(webRouteAccount).Value.String()
	entry := m.accounts[accountID]
	supported, needsModel := provider.WebSearchSupport(entry)
	field := form.Field(webRouteModel)
	field.Options = nil
	field.Disabled = !supported || !needsModel || m.capabilityScope() != captypes.ScopeApplication
	field.Loading, field.LoadMessage = false, ""
	// The help row shows only the focused field, and a disabled Model row
	// cannot take focus, so the account help also states the model choice.
	account := form.Field(webRouteAccount)
	switch {
	case !supported:
		field.Placeholder = "Choose an account first"
		field.Description = "Choose an account that can search the web."
	case !needsModel:
		form.SetValue(webRouteModel, ui.StringValue(""))
		field.Placeholder = "Not used"
		field.Description = protocolLabel(entry) + " searches with the account. It does not use a model."
		account.Description = field.Description + " Crude sends each search query to this account. Charges can apply."
	default:
		field.Placeholder = "Choose or enter a model ID"
		field.Description = "Choose a model that can search the web, or enter its exact ID."
		field.Options = ui.ModelOptions(m.models[accountModelKey(entry.ProviderID, accountID)])
		account.Description = "This account uses a model for search. Choose the model next. Charges can apply."
	}
	m.capabilityRevision++
}

func (c *capabilityCatalog) prefetchWebRouteModels() tea.Cmd {
	model := c.model
	form := model.capabilityDraft
	if form == nil {
		return nil
	}
	field := form.Field(webRouteModel)
	if field == nil || field.Disabled || field.Loading || len(field.Options) != 0 {
		return nil
	}
	accountID := form.Field(webRouteAccount).Value.String()
	account := model.accounts[accountID]
	if _, loaded := model.models[accountModelKey(account.ProviderID, accountID)]; loaded {
		return nil
	}
	field.Loading, field.LoadMessage = true, "Fetching models…"
	return model.fetchModelsForAccountCmd(account.ProviderID, accountID)
}

// setWebRouteModels receives an account's model list for an open editor.
func (m *Model) setWebRouteModels(providerID, accountID string, models []setting.ModelEntry, problem string) {
	form := m.capabilityDraft
	if form == nil {
		return
	}
	account, field := form.Field(webRouteAccount), form.Field(webRouteModel)
	if field == nil || account == nil || account.Value.String() != accountID || m.accounts[accountID].ProviderID != providerID {
		return
	}
	m.capabilityRevision++
	field.Loading, field.LoadMessage = false, ""
	if problem == "" {
		field.Options = ui.ModelOptions(models)
	} else {
		field.Description = "Could not list models. Enter the exact model ID or check the account."
	}
}

// webRouteDraft reads the editor into one route. It checks only what the
// user must still choose; the workspace validates the account again.
func (c *capabilityCatalog) webRouteDraft() (captypes.WebSearchRoute, error) {
	form := c.model.capabilityDraft
	route := c.webRoute
	route.Account = form.Field(webRouteAccount).Value.String()
	route.Model = strings.TrimSpace(form.Field(webRouteModel).Value.String())
	route.Disabled = !ui.BoolFieldValue(form.Field(webRouteOn))
	supported, needsModel := provider.WebSearchSupport(c.model.accounts[route.Account])
	switch {
	case route.Account == "":
		return route, fmt.Errorf("choose an account for this search method")
	case !supported:
		return route, fmt.Errorf("this account cannot search the web. Choose another account")
	case !needsModel:
		route.Model = ""
	case route.Model == "":
		return route, fmt.Errorf("choose a model for this search method")
	}
	return route, nil
}

func (c *capabilityCatalog) webRouteAction(operation string, route captypes.WebSearchRoute) captypes.Action {
	return captypes.Action{Operation: operation, Kind: captypes.KindMCP, ID: captypes.WebConnectionID, Scope: captypes.ScopeApplication, WebSearchRoute: &route}
}

// OpenWebSearchMethods opens Search methods of the built-in web connection.
// It shares the normal dirty-draft guard and never starts a search.
func (s *WorkspaceSettingsSurface) OpenWebSearchMethods() ui.EventResult {
	return s.openCapabilityNavigation(capabilityNavigation{kind: captypes.KindMCP, id: captypes.WebConnectionID, page: webSearchPage})
}
