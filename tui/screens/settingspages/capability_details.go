package settingspages

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/insight/catalog"
	"crude/text/textsearch"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

const capabilityPreviewLimit = 128 << 10

// openItem opens a skill or server in place of the collection.
func (c *capabilityCatalog) openItem(id, page string) ui.EventResult {
	c.saveListState()
	c.closeEditor()
	c.id, c.detail, c.item, c.acquisition = id, true, "", nil
	result := c.openPage(page)
	c.focusContent()
	return result
}

// openPage shows one page of the open item. Instructions and files load on
// their own; nothing else starts because a person looks at it.
func (c *capabilityCatalog) openPage(page string) ui.EventResult {
	c.saveListState()
	c.detailPage, c.item, c.facts = page, "", nil
	c.setMessage("", ui.ColorMuted)
	c.restoreFilter()
	c.form.Scroll().ScrollTo(0)
	c.syncDetail()
	if c.factsPage() {
		c.form.FocusFirst()
	}
	c.actions()
	if _, installed := c.model.capabilities.Skills[c.id]; c.kind == captypes.KindSkill && installed {
		switch page {
		case pageInstructions:
			return c.readFile("SKILL.md")
		case pageFiles:
			if c.files[c.id] == nil {
				return c.later(captypes.Action{Operation: "list-files", Kind: c.kind, ID: c.id})
			}
			return c.readFile(c.tree.ActiveID())
		}
	}
	return c.changed()
}

// syncDetail projects the current registration and connection into the open
// page. An unfinished input keeps its text and its focus.
func (c *capabilityCatalog) syncDetail() {
	if !c.detail || c.edit != "" {
		return
	}
	c.syncTabs()
	switch {
	case c.item != "":
	case c.factsPage():
		c.syncFacts()
	case c.collection():
		c.syncItems()
	case c.detailPage == pageFiles:
		c.syncFiles()
	}
	c.syncReader()
}

// tabbed reports a strip of tabs above the content. An item with one page,
// an editor and an open resource have none.
func (c *capabilityCatalog) tabbed() bool {
	return c.detail && c.edit == "" && c.item == "" && c.detailPage != pageReview && len(c.pages()) > 1
}

// pages are the tabs of the open item. A server shows Resources and Prompts
// only when it offers some.
func (c *capabilityCatalog) pages() []ui.TabItem {
	counted := func(id, label string, n int) ui.TabItem {
		if n > 0 {
			label = fmt.Sprintf("%s %d", label, n)
		}
		return ui.TabItem{ID: id, Label: label}
	}
	overview := ui.TabItem{ID: pageOverview, Label: "Overview"}
	if c.kind == captypes.KindSkill {
		if _, installed := c.model.capabilities.Skills[c.id]; !installed {
			return []ui.TabItem{overview}
		}
		return []ui.TabItem{overview, {ID: pageInstructions, Label: "Instructions"}, {ID: pageFiles, Label: "Files"}}
	}
	if _, installed := c.model.capabilities.Connections[c.id]; !installed {
		return []ui.TabItem{overview}
	}
	state := c.connectionState()
	pages := []ui.TabItem{overview, counted(pageTools, "Tools", len(state.Tools))}
	if c.builtinWebOpen() {
		pages = append(pages, ui.TabItem{ID: webSearchPage, Label: "Search methods"})
	}
	if len(state.Resources) > 0 || c.detailPage == pageResources {
		pages = append(pages, counted(pageResources, "Resources", len(state.Resources)))
	}
	if len(state.Prompts) > 0 || c.detailPage == pagePrompts {
		pages = append(pages, counted(pagePrompts, "Prompts", len(state.Prompts)))
	}
	return append(pages, ui.TabItem{ID: pageLog, Label: "Log"})
}

func (c *capabilityCatalog) syncTabs() { c.tabs.SetItems(c.pages(), c.detailPage) }

func (c *capabilityCatalog) entry() captypes.Entry {
	if c.id != "" {
		var found captypes.Entry
		for _, entry := range c.model.capabilityDiscovery[c.kind] {
			if entry.ID == c.id {
				if detail := c.publicDetail; detail.ID == entry.ID && detail.Source == entry.Source && detail.Repository == entry.Repository && detail.Version == entry.Version {
					entry.Picture, entry.Document = detail.Picture, detail.Document
				}
				found = entry
				break
			}
		}
		for _, entry := range c.installedEntries() {
			if entry.ID == c.id {
				return withListing(entry, found)
			}
		}
		if found.ID != "" {
			return found
		}
		if builtin, ok := captypes.Builtin(c.id); ok && c.kind == captypes.KindMCP {
			// The page can open before the core looked at the servers.
			return captypes.Entry{ID: c.id, Kind: c.kind, Name: builtin.Name, Description: builtin.Description, Installed: true, Transport: captypes.TransportBuiltin}
		}
	}
	return captypes.Entry{ID: c.id}
}

// withListing keeps the registration authoritative. Enrich it only with
// matching source information that the person already chose to read.
func withListing(installed, listing captypes.Entry) captypes.Entry {
	if installed.ID != listing.ID || installed.Source != listing.Source || installed.Kind != listing.Kind || installed.Source == "" {
		return installed
	}
	installed.Popularity, installed.Stars = listing.Popularity, listing.Stars
	installed.Publisher = mapDefault(installed.Publisher, listing.Publisher)
	installed.Website = mapDefault(installed.Website, listing.Website)
	installed.Repository = mapDefault(installed.Repository, listing.Repository)
	if installed.Version == listing.Version || listing.Version == "" {
		installed.Description = mapDefault(installed.Description, listing.Description)
		installed.Updated, installed.Picture = listing.Updated, listing.Picture
	}
	return installed
}

func (c *capabilityCatalog) connectionState() captypes.ConnectionState { return c.stateOf(c.id) }

func (c *capabilityCatalog) stateOf(id string) captypes.ConnectionState {
	for _, state := range c.model.capabilitySnapshot.Connections {
		if state.ID == id {
			return state
		}
	}
	return captypes.ConnectionState{ID: id, State: "not started", Cached: true}
}

// ---- Overview and review -------------------------------------------------

// syncFacts rebuilds the form of facts when one of them changed. A rebuilt
// form keeps its focus by field.
func (c *capabilityCatalog) syncFacts() {
	fields := c.overviewFields()
	if c.detailPage == pageReview {
		fields = c.reviewFields()
	}
	if !reflect.DeepEqual(c.facts, fields) {
		c.facts = fields
		c.form.SetForm(formModel(fields...), "", "")
	}
}

// fact is a line of read-only text. A fact that has no value has no line.
func fact(id, label, value string) []*ui.FieldState {
	if value = strings.TrimSpace(value); value == "" {
		return nil
	}
	return []*ui.FieldState{ui.ReadOnlyFieldState(id, label, value, "")}
}

func (c *capabilityCatalog) overviewFields() []*ui.FieldState {
	entry := c.entry()
	if !entry.Installed {
		return nil
	}
	var fields []*ui.FieldState
	if c.kind == captypes.KindSkill {
		fields = c.skillControls(entry)
		if !entry.Managed {
			fields = append(fields, fact("path", "Folder", entry.Path)...)
		}
	} else {
		fields = c.serverControls(entry)
	}
	if c.model.Scope() == setting.ScopeWorkspace {
		fields = append(fields, fact("origin", "Set in", mapState(entry.Origin == captypes.ScopeWorkspace, "This workspace", "Application Settings"))...)
	}
	return fields
}

// skillUse are the choices for when agents load a skill.
var skillUse = []ui.FormOption{{ID: "automatic", Label: "Automatic"}, {ID: "manual", Label: "When asked"}, {ID: "disabled", Label: "Off"}}

const skillUseHelp = "Automatic: when a task fits it. When asked: only after you name the skill."

func (c *capabilityCatalog) skillControls(entry captypes.Entry) []*ui.FieldState {
	mode := mapDefault(c.model.capabilities.Skills[c.id].Mode, "automatic")
	if c.turnedOff(c.id) {
		mode = "disabled"
	}
	if pending := c.pendingHere(); pending != nil {
		switch {
		case pending.Operation == "disable":
			mode = "disabled"
		case pending.Operation == "save-skill" && pending.Skill != nil:
			mode = pending.Skill.Mode
		}
	}
	fields := []*ui.FieldState{ui.SegmentedFieldState("mode", "Use", skillUse, mode, skillUseHelp)}
	switch entry.State {
	case "setup required":
		return append(fields, fact("status", "Status", "Needs setup. "+sentence(entry.Reason))...)
	case "unavailable":
		return append(fields, fact("status", "Status", "Failed. "+sentence(entry.Reason))...)
	}
	return fields
}

func (c *capabilityCatalog) serverControls(entry captypes.Entry) []*ui.FieldState {
	connection := c.model.capabilities.Connections[c.id]
	on := !connection.Disabled
	if pending := c.pendingHere(); pending != nil && (pending.Operation == "enable" || pending.Operation == "disable") {
		on = pending.Operation == "enable"
	}
	fields := []*ui.FieldState{ui.BoolFieldState("use", "Use this server", on, "Agents can use the tools of a server that is on.")}
	fields = append(fields, fact("status", "Status", c.serverStatus(entry))...)
	if c.signingIn() {
		fields = append(fields, fact("auth-url", "Sign-in page", c.connectionState().AuthURL)...)
		back := ui.TextFieldState("auth-return", "Return address", "", "If the browser cannot open Crude, paste the address that it shows here.")
		for _, field := range c.facts {
			if field.ID == back.ID {
				back = field // the person can be typing in it
			}
		}
		fields = append(fields, back)
	}
	link := func(id, label, value, operation, help string) *ui.FieldState {
		return &ui.FieldState{ID: id, Label: label, Type: ui.FieldNav, Target: "settings.capability." + operation, Columns: []string{value}, Description: help}
	}
	if connection.IsBuiltinWeb() {
		return append(fields,
			link("methods", "Search methods", c.webMethodsSummary(), "open-search-methods", "Also search with an account that you have."),
			link("connection", "Provider keys", c.storedKeysSummary(connection), "edit", "Optional keys give better results."))
	}
	return append(fields, link("connection", "Connection", launchSummary(connection), "edit", "The address or program, its values and its limits."))
}

// launchSummary says what Crude opens or runs for a server. A shell receives
// the arguments of a program only as a marker: they can hold secrets.
func launchSummary(connection captypes.ConnectionConfig) string {
	if connection.Transport != "stdio" {
		return connection.URL
	}
	switch {
	case connection.PackageID != "":
		return connection.Command + " " + connection.PackageID + mapState(connection.Version != "", " "+connection.Version, "")
	case storedArguments(connection.Args):
		return connection.Command + " with saved arguments"
	}
	return strings.TrimSpace(connection.Command + " " + joinShellWords(connection.Args))
}

func (c *capabilityCatalog) storedKeysSummary(connection captypes.ConnectionConfig) string {
	builtin, _ := captypes.Builtin(connection.Command)
	stored := 0
	for _, secret := range builtin.Secrets {
		if slices.Contains(c.model.capabilitySnapshot.StoredSecrets, secret.Name) {
			stored++
		}
	}
	if stored == 0 {
		return "None"
	}
	return fmt.Sprintf("%d stored", stored)
}

// serverStatus says how an installed server is and what to do next.
func (c *capabilityCatalog) serverStatus(entry captypes.Entry) string {
	connection, state := c.model.capabilities.Connections[entry.ID], c.stateOf(entry.ID)
	if pending := c.pendingFor(entry.ID); pending != nil {
		switch pending.Operation {
		case "connect":
			return "Connecting…"
		case "sign-in":
			return "Waiting for you to sign in…"
		}
	}
	switch entry.State {
	case "disabled":
		return "Off. Agents cannot use it."
	case "connected":
		if count := len(state.Tools); count > 0 {
			return "Connected. " + countLabel("It has 1 tool.", "It has %d tools.", count)
		}
		return "Connected."
	case "approval required":
		return "Needs approval. Crude did not run " + launchSummary(connection) + " yet. It runs with your permissions, so approve only a program that you trust."
	case "setup required":
		return "Needs setup. Enter these values in Connection: " + sentence(missingInputs(entry.Reason))
	case "needs sign-in":
		return "Needs sign-in. Choose Sign in and continue in your browser."
	case "failed", "unavailable":
		return "Failed. " + sentence(mapDefault(entry.Reason, state.Error))
	}
	return "Ready. It starts when an agent needs it."
}

// missingInputs keeps the names from the core's list of missing values.
func missingInputs(reason string) string {
	names := strings.TrimPrefix(reason, "Configure required inputs: ")
	return strings.NewReplacer("environment ", "", "header ", "").Replace(names)
}

// pendingHere is the running request of the open item.
func (c *capabilityCatalog) pendingHere() *captypes.Action { return c.pendingFor(c.id) }

func (c *capabilityCatalog) pendingFor(id string) *captypes.Action {
	if pending := c.model.capabilityPending; pending != nil && pending.ID == id && pending.Kind == c.kind {
		return pending
	}
	return nil
}

func (c *capabilityCatalog) signingIn() bool {
	state := c.connectionState()
	return state.AuthPending && state.AuthURL != ""
}

// applyFact sends a switch of the overview at once.
func (c *capabilityCatalog) applyFact(id string) ui.EventResult {
	field := c.form.Field(id)
	if field == nil {
		return c.changed()
	}
	value := field.FieldState().Value.String()
	switch id {
	case "use":
		return c.submit(captypes.Action{Operation: mapState(value == "on", "enable", "disable"), Kind: c.kind, ID: c.id})
	case "mode":
		if value == "disabled" {
			return c.submit(captypes.Action{Operation: "disable", Kind: c.kind, ID: c.id})
		}
		skill, installed := c.model.capabilities.Skills[c.id]
		if !installed {
			return c.changed()
		}
		skill.Mode, skill.Disabled = value, false
		return c.submit(captypes.Action{Operation: "save-skill", Kind: c.kind, ID: c.id, Skill: &skill})
	}
	return c.changed()
}

// capabilityStep is the one thing to do next for a server.
type capabilityStep struct{ label, operation string }

func (c *capabilityCatalog) nextStep(entry captypes.Entry) capabilityStep {
	if c.kind != captypes.KindMCP || !entry.Installed {
		return capabilityStep{}
	}
	switch entry.State {
	case "connected", "disabled":
		return capabilityStep{}
	case "approval required":
		return capabilityStep{"Approve and connect", "approve"}
	case "setup required", "unavailable":
		return capabilityStep{"Set up", "edit"}
	case "needs sign-in":
		return capabilityStep{"Sign in", "sign-in"}
	case "failed":
		return capabilityStep{"Try again", "connect"}
	}
	return capabilityStep{"Connect", "connect"}
}

// approve lets a local program run and connects to it. The page shows the
// exact program beside this command.
func (c *capabilityCatalog) approve() ui.EventResult {
	connection, ok := captypes.Clone(c.model.capabilities).Connections[c.id]
	if !ok {
		return c.changed()
	}
	connection.LaunchApproved = true
	return c.submit(
		captypes.Action{Operation: "save-connection", Kind: c.kind, ID: c.id, Connection: &connection},
		captypes.Action{Operation: "connect", Kind: c.kind, ID: c.id})
}

func (c *capabilityCatalog) finishSignIn() ui.EventResult {
	address := ""
	if field := c.form.Field("auth-return"); field != nil {
		address = strings.TrimSpace(field.FieldState().Value.String())
	}
	if address == "" {
		c.setMessage("Paste the return address first.", ui.ColorWarning)
		c.form.FocusField("auth-return")
		c.owner.focusID(c.form.ID())
		return c.changed()
	}
	return c.submit(captypes.Action{Operation: "auth-return", Kind: c.kind, ID: c.id, Content: address})
}

func (c *capabilityCatalog) detailActions() []ui.ActionBarButton {
	entry := c.entry()
	if c.detailPage == pageReview {
		return []ui.ActionBarButton{primaryButton(c.reviewCommand(), "confirm-acquisition"), capabilityButton("Cancel", "back")}
	}
	if !entry.Installed {
		if entry.State == "unsupported" {
			return nil
		}
		return []ui.ActionBarButton{primaryButton("Install", "install")}
	}
	if c.kind == captypes.KindSkill {
		return c.skillActions(entry)
	}
	return c.serverActions(entry)
}

// reviewCommand is what the open review leads to.
func (c *capabilityCatalog) reviewCommand() string {
	return mapState(c.acquisition != nil && c.acquisition.Operation == "update", "Update", "Install")
}

func (c *capabilityCatalog) skillActions(entry captypes.Entry) []ui.ActionBarButton {
	if c.detailPage != pageOverview {
		if entry.Managed {
			return []ui.ActionBarButton{capabilityButton("Make a copy to edit", "make-local-copy")}
		}
		return []ui.ActionBarButton{capabilityButton("Open in editor", "open-file")}
	}
	var buttons []ui.ActionBarButton
	if c.updatable(entry) {
		buttons = append(buttons, capabilityButton("Check for update", "update"))
	}
	if entry.Managed {
		buttons = append(buttons, capabilityButton("Make a copy", "make-local-copy"))
	} else {
		buttons = append(buttons, capabilityButton("Change folder", "edit"))
	}
	return append(buttons, c.removeButton()...)
}

func (c *capabilityCatalog) serverActions(entry captypes.Entry) []ui.ActionBarButton {
	var buttons []ui.ActionBarButton
	if c.item != "" {
		add := capabilityButton("Add to chat", "stage-context")
		add.Enabled = c.itemReady()
		return []ui.ActionBarButton{primaryButton("Read", mapState(c.detailPage == pagePrompts, "prompt", "resource")), add}
	}
	if c.detailPage == webSearchPage {
		return c.webSearchActions()
	}
	if c.signingIn() && c.detailPage == pageOverview {
		buttons = append(buttons, primaryButton("Open sign-in page", "open-auth-url"), capabilityButton("Finish sign-in", "auth-return"))
	} else if step := c.nextStep(entry); step.operation != "" {
		buttons = append(buttons, primaryButton(step.label, step.operation))
	}
	connected := entry.State == "connected"
	switch c.detailPage {
	case pageTools:
		if connected {
			buttons = append(buttons, capabilityButton("Refresh", "refresh-tools"))
		}
		return buttons
	case pageOverview:
	default:
		return buttons
	}
	if connected {
		buttons = append(buttons, capabilityButton("Disconnect", "disconnect"))
		if c.model.capabilities.Connections[c.id].SignsInInBrowser() {
			buttons = append(buttons, capabilityButton("Sign out", "sign-out"))
		}
	}
	if c.updatable(entry) {
		buttons = append(buttons, capabilityButton("Check for update", "update"))
	}
	return append(buttons, c.removeButton()...)
}

func (c *capabilityCatalog) removeButton() []ui.ActionBarButton {
	switch {
	case c.inherited(c.id):
		return []ui.ActionBarButton{capabilityButton("Use Application settings", "reset-inherited")}
	case !c.removable(c.id):
		return nil
	}
	return []ui.ActionBarButton{dangerButton("Remove", "remove")}
}

// updatable reports an item whose source can have a newer version under the
// same identity. A package has its version in its identity, and a pinned
// repository changes only with its pin.
func (c *capabilityCatalog) updatable(entry captypes.Entry) bool {
	source, ok := c.model.capabilities.Sources[entry.Source]
	switch {
	case !ok || source.Disabled:
		return false
	case source.Kind == "repository":
		return source.Revision != entry.Version
	}
	return entry.PackageType == "" && source.Kind != "local"
}

// ---- Tools, resources and prompts ----------------------------------------

// syncItems projects what the server offered on the open tab.
func (c *capabilityCatalog) syncItems() {
	state := c.connectionState()
	c.filter.SetPlaceholder(mapState(c.detailPage == webSearchPage, "Search methods", "Search "+c.detailPage))
	match := textsearch.CompileFilter(c.filter.Value())
	var rows []ui.TableRow
	add := func(id string, payload any, about, name string, facts ...string) {
		if !match.MatchRow(append(facts, id, name, about)...) {
			return
		}
		cells := []ui.TableCell{{Text: name}}
		for _, text := range facts {
			cells = append(cells, ui.TableCell{Text: strings.Join(strings.Fields(text), " "), Role: ui.ColorMuted})
		}
		rows = append(rows, ui.TableRow{ID: id, Payload: payload, Cells: cells})
	}
	var labels []string
	switch c.detailPage {
	case pageTools:
		labels = []string{"Tool", "Use"}
		if slices.ContainsFunc(state.Tools, func(tool captypes.Tool) bool { return effectLabel(tool.Effect) != "" }) {
			labels = append(labels, "Can")
		}
		grants := c.model.capabilities.Connections[c.id].Grants
		for _, tool := range state.Tools {
			facts := []string{mapState(grants[tool.OriginalName].Disabled, "Off", "On"), effectLabel(tool.Effect)}
			add(tool.OriginalName, tool, tool.Description, tool.OriginalName, facts[:len(labels)-1]...)
		}
	case pageResources:
		labels = []string{"Resource", "Type"}
		for _, resource := range state.Resources {
			add(resource.URI, resource, resource.Description, mapDefault(resource.Name, resource.URI), resource.MIMEType)
		}
	case pagePrompts:
		labels = []string{"Prompt", "Asks for"}
		for _, prompt := range state.Prompts {
			var names []string
			for _, argument := range prompt.Arguments {
				names = append(names, argument.Name)
			}
			add(prompt.Name, prompt, prompt.Description, prompt.Name, strings.Join(names, ", "))
		}
	case webSearchPage:
		labels = []string{"Account", "Model", "Status"}
		for _, route := range c.savedWebSearchRoutes() {
			add(route.ID, route, "", c.webRouteAccountLabel(route), c.webRouteModelLabel(route), c.webRouteStatus(route))
		}
	}
	columns := make([]ui.TableColumn, len(labels))
	for i, label := range labels {
		columns[i] = ui.TableColumn{ID: strings.ToLower(label), Label: label}
	}
	c.items.SetColumns(columns)
	c.items.SetRows(rows)
	c.caption.width = 0
	c.restoreRow(c.items, c.views[c.viewKey()])
}

var toolEffects = []ui.FormOption{{ID: "", Label: "Not set"}, {ID: "read", Label: "Read"}, {ID: "write", Label: "Change"}, {ID: "delete", Label: "Delete"}, {ID: "execute", Label: "Run programs"}, {ID: "communication", Label: "Send messages"}}

// effectLabel says what a tool can do. It is empty until a person set it.
func effectLabel(effect captypes.Effect) string {
	for _, option := range toolEffects[1:] {
		if option.ID == string(effect) {
			return option.Label
		}
	}
	return ""
}

func (c *capabilityCatalog) emptyItems() (title, body string) {
	noun := c.detailPage
	switch {
	case c.filter.Value() != "":
		return "No matches", "Clear the search to see everything."
	case c.detailPage == webSearchPage:
		return "No account methods yet", "Free engines and provider keys search already. Choose Add method to also search with an account."
	case c.entry().State == "connected":
		return "No " + noun, "This server has none."
	}
	return "No " + noun + " yet", "Connect this server to see its " + noun + "."
}

// openRow opens the selected row of a tab.
func (c *capabilityCatalog) openRow() ui.EventResult {
	row, ok := c.items.Selected()
	if !ok || !c.collection() {
		return c.changed()
	}
	switch value := row.Payload.(type) {
	case captypes.WebSearchRoute:
		return c.webRouteOperation("edit-route", nil)
	case captypes.Tool:
		return c.beginGrant(value)
	case captypes.Resource, captypes.Prompt:
		c.saveListState()
		c.item = row.ID
		c.setMessage("", ui.ColorMuted)
		c.form.SetForm(c.itemForm(), "", "")
		c.form.Scroll().ScrollTo(0)
		c.form.FocusFirst()
		c.syncReader()
		c.actions()
		c.focusContent()
		// Reading needs no input here. Anything else waits for Read.
		if prompt, asks := value.(captypes.Prompt); c.entry().State == "connected" && (!asks || len(prompt.Arguments) == 0) {
			return c.fetchItem()
		}
	}
	return c.changed()
}

// toolRowActions adds the commands of tools to their menu.
func (c *capabilityCatalog) toolRowActions(rows []ui.TableRow, add addRowAction) {
	for _, on := range []bool{true, false} {
		var names []string
		for _, row := range rows {
			if tool, ok := row.Payload.(captypes.Tool); ok && c.model.capabilities.Connections[c.id].Grants[tool.OriginalName].Disabled == on {
				names = append(names, tool.OriginalName)
			}
		}
		if len(names) > 0 {
			add(mapState(on, "Turn on", "Turn off"), func() ui.EventResult { return c.switchTools(names, on) })
		}
	}
}

// switchTools turns tools of the open server on or off in one save.
func (c *capabilityCatalog) switchTools(names []string, on bool) ui.EventResult {
	connection, ok := captypes.Clone(c.model.capabilities).Connections[c.id]
	if !ok {
		return c.changed()
	}
	if connection.Grants == nil {
		connection.Grants = make(map[string]captypes.ToolGrant)
	}
	for _, name := range names {
		grant := connection.Grants[name]
		grant.Disabled = !on
		if grant == (captypes.ToolGrant{}) {
			delete(connection.Grants, name)
		} else {
			connection.Grants[name] = grant
		}
	}
	return c.submit(captypes.Action{Operation: "save-connection", Kind: c.kind, ID: c.id, Connection: &connection})
}

func (c *capabilityCatalog) openResource() (captypes.Resource, bool) {
	for _, resource := range c.connectionState().Resources {
		if c.detailPage == pageResources && resource.URI == c.item {
			return resource, true
		}
	}
	return captypes.Resource{URI: c.item}, false
}

func (c *capabilityCatalog) openPrompt() (captypes.Prompt, bool) {
	for _, prompt := range c.connectionState().Prompts {
		if c.detailPage == pagePrompts && prompt.Name == c.item {
			return prompt, true
		}
	}
	return captypes.Prompt{Name: c.item}, false
}

func (c *capabilityCatalog) itemName() string {
	if resource, ok := c.openResource(); ok {
		return mapDefault(resource.Name, resource.URI)
	}
	return c.item
}

// itemForm holds the inputs of the open resource or prompt. It stays while
// the server refreshes, so typed text is never lost.
func (c *capabilityCatalog) itemForm() *ui.FormModel {
	key := c.viewKey()
	if form := c.forms[key]; form != nil {
		return form
	}
	var fields []*ui.FieldState
	if c.detailPage == pagePrompts {
		prompt, _ := c.openPrompt()
		for _, argument := range prompt.Arguments {
			field := ui.TextFieldState("argument/"+argument.Name, sentenceLabel(argument.Name), "", mapDefault(argument.Description, "A value for this prompt."))
			field.Required = argument.Required
			fields = append(fields, field)
		}
	} else {
		field := ui.TextFieldState("uri", "Address", c.item, "Change it to read another resource of this server.")
		field.Required = true
		fields = append(fields, field)
	}
	form := formModel(fields...)
	c.forms[key] = form
	return form
}

func (c *capabilityCatalog) itemInputs() []*ui.FieldState {
	if form := c.forms[c.viewKey()]; form != nil {
		return form.Fields()
	}
	return nil
}

// sentenceLabel writes a parameter name as a label: "repo_name" is "Repo name".
func sentenceLabel(name string) string {
	words := strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == '-' }), " ")
	if words == "" {
		return name
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

func (c *capabilityCatalog) fetchItem() ui.EventResult {
	form := c.forms[c.viewKey()]
	if c.item == "" || form == nil {
		return c.changed()
	}
	form.ValidateAll()
	if form.AnyErrors() {
		c.setMessage("Enter the marked values first.", ui.ColorWarning)
		return c.changed()
	}
	action := captypes.Action{Operation: "resource", Kind: c.kind, ID: c.id}
	if c.detailPage == pagePrompts {
		action.Operation, action.Content, action.Arguments = "prompt", c.item, make(map[string]string)
		for _, field := range form.Fields() {
			action.Arguments[strings.TrimPrefix(field.ID, "argument/")] = field.Value.String()
		}
	} else {
		action.Content = form.Field("uri").Value.String()
	}
	return c.submit(action)
}

// itemReady reports a fetched text that belongs to the current inputs.
func (c *capabilityCatalog) itemReady() bool {
	preview, ok := c.preview[c.viewKey()]
	return ok && preview.usable() && reflect.DeepEqual(preview.draft, formDraftBytes(c.forms[c.viewKey()])) &&
		reflect.DeepEqual(preview.entity, c.entityBytes(c.id))
}

func (c *capabilityCatalog) addToChat() ui.EventResult {
	if !c.itemReady() {
		c.setMessage("Choose Read first. The text must match these values.", ui.ColorWarning)
		return c.changed()
	}
	preview := c.preview[c.viewKey()]
	return c.submit(captypes.Action{Operation: "stage-context", Kind: c.kind, ID: c.id, Content: preview.content,
		Arguments: map[string]string{"operation": preview.action.Operation, "source": preview.action.Content, "sequence": fmt.Sprint(preview.sequence)}})
}

// ---- Text: instructions, files, log and results --------------------------

// capabilityTree is the file list of a skill. Tab continues to the file.
type capabilityTree struct {
	*ui.Tree
	owner *capabilityCatalog
}

func (tree *capabilityTree) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	c := tree.owner
	if event.IsKey() && event.Key.Code == tea.KeyTab {
		if event.Key.Mod.Contains(tea.ModShift) {
			c.beforeContent()
		} else {
			c.owner.focusID(c.reader.ID())
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return tree.Tree.Handle(ctx, event)
}

func (c *capabilityCatalog) syncFiles() {
	paths := c.files[c.id]
	items := make([]ui.TreeItem, 0, len(paths))
	selected := 0
	for i, path := range paths {
		items = append(items, ui.TreeItem{ID: path, Label: path, Payload: path})
		if path == c.openPath() {
			selected = i
		}
	}
	c.tree.SetItems(items)
	if len(items) > 0 {
		c.tree.SelectIndex(selected)
	}
}

// openPath is the file that the reader shows.
func (c *capabilityCatalog) openPath() string {
	if c.detailPage == pageFiles {
		return mapDefault(c.views[c.viewKey()].selected, "SKILL.md")
	}
	return "SKILL.md"
}

// readFile shows a file of the open skill and reads it when it is not here.
func (c *capabilityCatalog) readFile(path string) ui.EventResult {
	if path == "" {
		return c.changed()
	}
	key := c.viewKey()
	if c.detailPage == pageFiles {
		state := c.views[key]
		state.selected = path
		c.views[key] = state
	}
	c.syncReader()
	if _, ok := c.preview[c.fileKey(path)]; ok {
		return c.changed()
	}
	return c.later(captypes.Action{Operation: "read-file", Kind: c.kind, ID: c.id, Content: path})
}

func (c *capabilityCatalog) fileKey(path string) string { return "file/" + c.id + "/" + path }

// syncReader shows the text of the open page. Text that refreshes in place
// keeps the reader's scroll.
func (c *capabilityCatalog) syncReader() {
	key, text := c.viewKey(), ""
	switch {
	case c.detailPage == pageOverview:
		c.showOverview(c.entry())
		return
	case c.item != "":
		text = "Choose Read to see the text here."
		if preview, ok := c.preview[key]; ok {
			text = preview.text()
		} else if c.pendingHere() != nil {
			text = "Reading…"
		}
	case c.detailPage == pageInstructions || c.detailPage == pageFiles:
		path := c.openPath()
		key += "/" + path
		text = "Reading " + path + "…"
		if preview, ok := c.preview[c.fileKey(path)]; ok {
			text = preview.text()
		}
		if c.markdownFile() {
			c.document.show(key, text, "", "", "")
			return
		}
	case c.detailPage == pageLog:
		text = c.logText()
	case c.detailPage == webSearchPage:
		text = c.webSearchText()
	default:
		return
	}
	if c.readerKey == key && c.reader.Value() == text {
		return
	}
	offset := 0
	if c.readerKey == key {
		offset = c.reader.ScrollOffset()
	}
	c.readerKey = key
	c.reader.SetValue(text)
	c.reader.SetCursorFlat(0)
	c.reader.SetScrollOffset(offset)
}

func (c *capabilityCatalog) markdownFile() bool {
	return c.detailPage == pageInstructions || c.detailPage == pageFiles && catalog.Current().PreviewForPath(c.openPath()) == catalog.PreviewMarkdown
}

func (c *capabilityCatalog) readerID() ui.ComponentID {
	if c.markdownFile() || c.detailPage == pageOverview {
		return c.document.ID()
	}
	return c.reader.ID()
}

// logText is what the server reported since Crude started.
func (c *capabilityCatalog) logText() string {
	state := c.connectionState()
	var parts []string
	if state.Error != "" {
		parts = append(parts, "Last problem\n"+sentence(state.Error))
	}
	if len(state.Logs) > 0 {
		parts = append(parts, "Messages\n"+strings.Join(state.Logs, "\n"))
	}
	if output := strings.TrimSpace(state.Stderr); output != "" {
		parts = append(parts, "Program output\n"+output)
	}
	if len(parts) == 0 {
		return "Nothing yet. Messages appear here after this server connects."
	}
	return boundedCapabilityText(strings.Join(parts, "\n\n"))
}

func boundedCapabilityText(body string) string {
	if len(body) <= capabilityPreviewLimit {
		return body
	}
	end := capabilityPreviewLimit
	for end > 0 && !utf8.RuneStart(body[end]) {
		end--
	}
	return body[:end] + "\n[The text continues. Crude shows the first 128 KiB.]"
}

// capabilityPreview is a text that the person asked for, with the inputs and
// the registration it was read from.
type capabilityPreview struct {
	action        captypes.Action
	content       string
	sequence      uint64
	draft, entity []byte
}

// usable reports a complete answer that can become part of a chat.
func (p capabilityPreview) usable() bool {
	var response captypes.Result
	return json.Unmarshal([]byte(p.content), &response) == nil && !response.IsError && !response.Unknown && len(p.content) <= 1<<20
}

func (p capabilityPreview) text() string {
	if p.action.Operation == "read-file" {
		return boundedCapabilityText(p.content)
	}
	var response captypes.Result
	if json.Unmarshal([]byte(p.content), &response) != nil {
		return boundedCapabilityText(p.content)
	}
	var body strings.Builder
	if response.IsError {
		body.WriteString("The server returned an error. You cannot add this to a chat.\n")
	}
	if response.Unknown {
		body.WriteString("Crude cannot tell if the request finished. Check the result before you try again.\n")
	}
	for _, content := range response.Content {
		body.WriteString(content.Text)
		if content.Data != "" {
			fmt.Fprintf(&body, "[A file: %s]", mapDefault(content.MIMEType, "unknown type"))
		}
		body.WriteString("\n")
	}
	if len(response.Structured) > 0 {
		body.Write(response.Structured)
	}
	return boundedCapabilityText(strings.TrimRight(body.String(), "\n"))
}
