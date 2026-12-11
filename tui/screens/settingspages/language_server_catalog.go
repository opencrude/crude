package settingspages

import (
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/insight/catalog"
	"crude/internal/fileuri"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
)

const (
	lspCatalogID ui.ComponentID = "settings/language-servers"
	// LanguageServerFormID is the retained per-server editor form.
	LanguageServerFormID ui.ComponentID = "settings/language-servers/form"
)

var lspIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// lspCatalog is the unified language-tools collection and its configuration
// editors. Installed-tool operations retain the separate store owner.
type lspCatalog struct {
	ui.Base
	owner         *WorkspaceSettingsSurface
	filter        *lspCatalogFilter
	project       *lspToolFilter
	installed     *lspToolFilter
	all           *lspToolFilter
	rule          *ui.ProgressRule
	table         *ui.Table
	listScroll    *ui.ScrollbarControl
	tabs          *ui.Tabs
	form          *ui.Form
	formScroll    *ui.ScrollbarControl
	bar           *ui.ActionBar
	draft         *ui.FormModel
	editing       string
	notice        string
	detailFields  []*ui.FieldState
	rows          map[string]languageToolRow
	detail        *languageToolRow
	detailPage    string
	filterTouched bool
	compact       bool
	// status is the full-width row for notices above the actions.
	status ui.Rect
	adding bool
}

type lspCatalogFilter struct {
	*ui.FilterField
	owner *lspCatalog
}

func (f *lspCatalogFilter) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		switch evt.Key.Code {
		case tea.KeyDown, tea.KeyEnter:
			f.owner.owner.focusID(f.owner.table.ID())
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyTab:
			if evt.Key.Mod.Contains(tea.ModShift) {
				f.owner.owner.focusBeforeContent()
			} else {
				f.owner.focusScope()
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	before := f.Value()
	result := f.FilterField.Handle(ctx, evt)
	if f.Value() != before {
		f.owner.refreshRows()
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return result
}

// lspToolFilter is one segment of the This project / Installed / All scope.
// The three segments are one keyboard stop: Tab enters the chosen segment,
// Left/Right choose the neighbouring scope (the ends hold), Up returns to the
// search and Down or Tab continues to the table.
type lspToolFilter struct {
	*ui.ToggleButton
	owner *lspCatalog
}

func (f *lspToolFilter) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	c := f.owner
	if evt.IsKey() {
		scopes := c.scopes()
		index := slices.Index(scopes, f)
		switch evt.Key.Code {
		case tea.KeyTab:
			if evt.Key.Mod.Contains(tea.ModShift) {
				c.owner.focusID(c.filter.ID())
			} else {
				c.owner.focusID(c.table.ID())
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyUp:
			c.owner.focusID(c.filter.ID())
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyDown:
			c.owner.focusID(c.table.ID())
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyLeft, tea.KeyRight:
			next := index - 1
			if evt.Key.Code == tea.KeyRight {
				next = index + 1
			}
			if next < 0 || next >= len(scopes) {
				return ui.EventResult{Handled: true}
			}
			c.setScope(scopes[next])
			c.owner.focusID(scopes[next].ID())
			return c.changed()
		}
	}
	return f.ToggleButton.Handle(ctx, evt)
}

func (c *lspCatalog) scopes() []*lspToolFilter {
	return []*lspToolFilter{c.project, c.installed, c.all}
}

// setScope makes one segment the page's scope.
func (c *lspCatalog) setScope(scope *lspToolFilter) {
	c.filterTouched = true
	for _, candidate := range c.scopes() {
		candidate.SetChecked(candidate == scope)
	}
	c.refreshRows()
}

// focusScope focuses the chosen segment, so the scope is one keyboard stop.
func (c *lspCatalog) focusScope() {
	for _, scope := range c.scopes() {
		if scope.Checked() {
			c.owner.focusID(scope.ID())
			return
		}
	}
	c.owner.focusID(c.all.ID())
}

func newLSPCatalog(owner *WorkspaceSettingsSurface) *lspCatalog {
	t := owner.tokens
	c := &lspCatalog{Base: ui.NewBase(owner.controlID(lspCatalogID)), owner: owner}
	c.filter = &lspCatalogFilter{FilterField: ui.NewFilterField(owner.controlID("settings/language-servers/search"), t), owner: c}
	c.filter.SetPlaceholder("Search language tools")
	c.filter.SetPrompt(ui.SearchGlyphEnd(t))
	c.filter.SetPromptPlacement(ui.PromptEnd)
	c.project = &lspToolFilter{ToggleButton: ui.NewToggleButton(owner.controlID("settings/language-tools/project"), "This project", "lsp.filter-project", t), owner: c}
	c.installed = &lspToolFilter{ToggleButton: ui.NewToggleButton(owner.controlID("settings/language-servers/installed"), "Installed", "lsp.filter-installed", t), owner: c}
	c.all = &lspToolFilter{ToggleButton: ui.NewToggleButton(owner.controlID("settings/language-tools/all"), "All", "lsp.filter-all", t), owner: c}
	c.project.SetChip(true)
	c.installed.SetChip(true)
	c.all.SetChip(true)
	c.all.SetChecked(true)
	c.rule = ui.NewProgressRule(owner.controlID("settings/language-tools/progress"), t)
	c.rule.SetSurfaceBackground(pageSurface)
	c.table = ui.NewTable(owner.controlID("settings/language-servers/table"), t)
	c.table.SetActivateAction("lsp.open")
	c.table.SetContextAction("lsp.actions")
	c.table.SetShowHeader(true)
	c.table.SetColumnGap(2)
	c.listScroll = ui.NewScrollbarControl(owner.controlID("settings/language-servers/scroll"), c.table.Scroll(), t)
	c.listScroll.SetSurfaceBackground(pageSurface)
	c.listScroll.SetPointerTargetSize(1)
	c.tabs = ui.NewTabs(owner.controlID("settings/language-tools/detail-tabs"), t)
	c.tabs.SetChrome(ui.TabsPopup)
	c.form = newSettingsForm(owner.controlID(LanguageServerFormID), t)
	c.formScroll = ui.NewScrollbarControl(owner.controlID("settings/language-servers/form-scroll"), c.form.Scroll(), t)
	c.formScroll.SetSurfaceBackground(pageSurface)
	c.formScroll.SetPointerTargetSize(1)
	c.bar = ui.NewActionBar(owner.controlID("settings/language-servers/actions"), t)
	c.bar.SetAlignEnd(false)
	c.bar.SetWrap(true)
	c.bar.SetExitActions("lsp.bar.forward", "lsp.bar.backward")
	c.bar.SetCancelAction("lsp.cancel")
	onPage(c.project, c.installed, c.all, c.table, c.tabs, c.bar)
	return c
}

func (c *lspCatalog) model() *Model { return c.owner.model }

// inDetail reports a page below the collection: an editor, a tool, the
// or a removal review.
func (c *lspCatalog) inDetail() bool {
	return c.draft != nil || c.detail != nil || c.model().codeTools.preview != nil
}

// loading reports that the collection is reading the installed tools.
func (c *lspCatalog) loading() bool {
	return c.model() != nil && c.model().codeTools.busy && !c.inDetail()
}

// syncModel adopts a replaced settings model, dropping any editor that
// belonged to the old one.
func (c *lspCatalog) syncModel() {
	if !c.owner.lspServersOpen() {
		c.detail = nil
		c.detailFields = nil
	}
	if c.draft != nil {
		if _, ok := c.model().lspServer(c.editing); !ok {
			c.closeEditor()
		}
	}
	if !c.filterTouched && c.model().codeTools.loaded && c.model().codeTools.inventory.Project.State == insight.AssemblyReady {
		c.project.SetChecked(true)
		c.installed.SetChecked(false)
		c.all.SetChecked(false)
	}
	c.refreshRows()
	if c.detail != nil && c.detail.managed != nil && c.model().codeTools.detail != "" {
		// Use the latest store observation for an open identity, not the row
		// copy captured when the detail first opened.
		for _, tool := range c.model().codeTools.inventory.Tools {
			if tool.ID == c.model().codeTools.detail {
				latest := tool
				c.detail.managed = &latest
				break
			}
		}
	}
	if c.detail != nil && c.detail.managed != nil && c.model().codeTools.detail == "" &&
		!c.model().codeTools.busy && c.model().codeTools.preview == nil {
		c.detail = nil
	}
	if c.draft == nil && (c.detail != nil || c.model().codeTools.preview != nil) {
		c.refreshOpenTool()
	}
}

func (c *lspCatalog) refreshOpenTool() {
	if c.detail != nil {
		m := c.model()
		for _, row := range languageToolRows(m.lspServers(), m.codeTools.inventory) {
			if row.id == c.detail.id {
				c.detail = &row
				break
			}
		}
	}
	c.showDetail()
}

func (c *lspCatalog) refreshRows() {
	m := c.model()
	if m == nil {
		return
	}
	query := strings.ToLower(strings.TrimSpace(c.filter.Value()))
	var rows []ui.TableRow
	c.rows = make(map[string]languageToolRow)
	for _, tool := range languageToolRows(m.lspServers(), m.codeTools.inventory) {
		if c.installed.Checked() && tool.managed == nil && tool.external == nil {
			continue
		}
		project, inProject := tool.projectState(m.codeTools.inventory.Project)
		live := runtimeLabel(c.instances(tool))
		if c.project.Checked() && !inProject && live == "" {
			continue
		}
		languages := tool.languages()
		var search strings.Builder
		search.WriteString(tool.name)
		search.WriteString(" ")
		search.WriteString(tool.command)
		search.WriteString(" ")
		search.WriteString(languages)
		for _, server := range tool.servers {
			search.WriteString(" ")
			search.WriteString(server.id)
			search.WriteString(" ")
			search.WriteString(server.name)
			search.WriteString(" ")
			search.WriteString(strings.Join(server.def.Exts, " "))
			search.WriteString(" ")
			search.WriteString(strings.Join(server.cfg.Extensions, " "))
			search.WriteString(" ")
			search.WriteString(strings.Join(server.cfg.Args, " "))
		}
		if query != "" && !strings.Contains(strings.ToLower(search.String()), query) {
			continue
		}
		owner := c.installedBy(tool)
		if live != "" {
			project = live
		}
		c.rows[tool.id] = tool
		cells := []ui.TableCell{{Text: tool.name}}
		if !c.compact {
			cells = append(cells, ui.TableCell{Text: languages, Role: ui.ColorMuted}, ui.TableCell{Text: owner, Role: ui.ColorMuted})
		}
		cells = append(cells, ui.TableCell{Text: project, Role: ui.ColorMuted})
		if m.Scope() == setting.ScopeWorkspace {
			priority := ""
			if tool.runtimeKey() != "" {
				priority = strconv.Itoa(c.toolPriority(tool))
			}
			cells = append(cells, ui.TableCell{Text: priority, Role: ui.ColorMuted})
		}
		rows = append(rows, ui.TableRow{ID: tool.id, Cells: cells})
	}
	c.table.SetRows(rows)
	c.rebuildBar()
}

// installedBy is the Installed by cell for one tool.
func (c *lspCatalog) installedBy(tool languageToolRow) string {
	m := c.model()
	project, inProject := tool.projectState(m.codeTools.inventory.Project)
	switch {
	case tool.managed != nil:
		return "Crude"
	case tool.external != nil:
		return "Outside Crude"
	case inProject && project == "Not installed":
		return "Not installed"
	case m.codeTools.busy:
		return "Checking"
	default:
		return "Not checked"
	}
}

// detailState is the open tool's subtitle: who installed it and its state
// in this project.
func (c *lspCatalog) detailState() string {
	if c.detail == nil {
		return ""
	}
	tool := *c.detail
	owner := map[string]string{
		"Crude":         "Installed by Crude",
		"Outside Crude": "Installed outside Crude",
		"Not installed": "Not installed",
		"Checking":      "Crude is checking this tool",
	}[c.installedBy(tool)]
	if owner == "" {
		owner = "Crude has not checked this tool"
	}
	if state, inProject := tool.projectState(c.model().codeTools.inventory.Project); inProject && state != "Not installed" {
		return owner + " · " + state + " in this project"
	}
	return owner
}

func (c *lspCatalog) selected() (lspServer, bool) {
	row, ok := c.table.Selected()
	if !ok {
		return lspServer{}, false
	}
	tool, ok := c.rows[row.ID]
	if !ok || len(tool.servers) == 0 {
		return lspServer{}, false
	}
	return tool.servers[0], true
}

func (c *lspCatalog) rebuildBar() {
	if c.draft != nil {
		if c.adding {
			c.bar.SetButtons(
				ui.ActionBarButton{Label: "Add server", Action: "lsp.add.confirm", Variant: ui.VariantPrimary, Enabled: true},
				ui.ActionBarButton{Label: "Cancel", Action: "lsp.cancel", Enabled: true})
			return
		}
		server, _ := c.model().lspServer(c.editing)
		buttons := []ui.ActionBarButton{{Label: "Restore default", Action: "lsp.reset", Enabled: true}}
		if !server.builtin {
			label := "Remove"
			if c.inheritsConfiguration(c.editing) {
				label = "Use app defaults"
			}
			buttons = []ui.ActionBarButton{{Label: label, Action: "lsp.remove", Variant: ui.VariantDanger, Enabled: true}}
		}
		c.bar.SetButtons(append(buttons,
			ui.ActionBarButton{Label: "Back", Action: "lsp.cancel", Enabled: true})...)
		return
	}
	r := &c.model().codeTools
	if c.detail != nil || r.preview != nil {
		var buttons []ui.ActionBarButton
		if r.preview != nil {
			buttons = append(buttons, ui.ActionBarButton{Label: "Remove", Action: "settings.code-tools.remove", Variant: ui.VariantDanger, Enabled: !r.busy && r.service != nil})
		} else {
			if _, ok := c.detail.setupTarget(r.inventory.Project); ok {
				buttons = append(buttons, ui.ActionBarButton{Label: "Set up servers with Errand", Action: "lsp.setup", Variant: ui.VariantPrimary, Enabled: !r.busy})
			}
			for _, action := range c.runtimeActions(*c.detail) {
				buttons = append(buttons, ui.ActionBarButton{Label: action.label, Action: "lsp.server." + action.request.Action, Enabled: true})
			}
			if c.detail.managed != nil && r.service != nil {
				buttons = append(buttons, ui.ActionBarButton{Label: "Remove", Action: "settings.code-tools.remove", Variant: ui.VariantDanger, Enabled: !r.busy})
			}
		}
		buttons = append(buttons, ui.ActionBarButton{Label: "Back", Action: "lsp.tool.back", Enabled: !r.busy})
		c.bar.SetButtons(buttons...)
		return
	}
	setup, add, workspace := "Set up servers with Errand", "Add server manually", "Workspace servers"
	if c.shortListActions() {
		setup, add, workspace = "Set up", "Add", "Servers"
	}
	buttons := []ui.ActionBarButton{
		{Label: setup, Action: "lsp.setup", Variant: ui.VariantPrimary, Enabled: true},
		{Label: add, Action: "lsp.add", Enabled: true},
		{Label: "Refresh", Action: "settings.code-tools.refresh", Enabled: !r.busy && r.service != nil},
		{Label: workspace, Action: "lsp.workspace.menu", Enabled: true, KeepWithNext: true},
		{Label: c.serverLimitCaption(), Action: "lsp.capacity", Enabled: true},
	}
	for i := range buttons {
		buttons[i].ID = ui.NewID(c.bar.ID(), buttons[i].Action)
	}
	c.bar.SetButtons(buttons...)
}

func (c *lspCatalog) shortListActions() bool {
	w := c.Bounds().W
	return w > 0 && w < 48
}

func (c *lspCatalog) toolPriority(tool languageToolRow) int {
	return setting.LSP{ServerPriorities: c.model().lspPriorities}.ServerPriority(tool.command, tool.runtimeKey())
}

// showDetail composes the existing exact store accounting with each applicable
// per-language launch editor. Store paths are never inferred from a command.
func (c *lspCatalog) showDetail() {
	m, r := c.model(), &c.model().codeTools
	var fields []*ui.FieldState
	switch {
	case r.preview != nil:
		c.detailFields = nil
		c.form.SetForm(buildCodeToolRemovalForm(r.preview), "", "")
		c.rebuildBar()
		return
	case c.detail != nil:
		tool := c.detail
		items := []ui.TabItem{{ID: "overview", Label: "Overview"}, {ID: "launch", Label: "Launch"}}
		if tool.managed != nil {
			items = append(items, ui.TabItem{ID: "files", Label: "Files"})
		}
		c.tabs.SetItems(items, c.detailPage)
		c.detailPage = c.tabs.ActiveID()
		switch c.detailPage {
		case "launch":
			for _, old := range tool.servers {
				server, ok := m.lspServer(old.id)
				if !ok {
					continue
				}
				status := "On"
				if !server.cfg.Enabled {
					status = "Off"
				}
				fields = append(fields, &ui.FieldState{
					ID: "configure/" + server.id, Label: "Configure " + server.name, Type: ui.FieldNav,
					Target: "lsp.configure/" + server.id, Columns: []string{status},
					Description: "Change the command, arguments and settings for this language.",
				})
			}
			if len(fields) == 0 {
				fields = append(fields, codeToolText("tool-launch-empty", "Launch", "No language configuration uses this tool."))
			}
		case "files":
			fields = append(fields, codeToolText("tool-files", "Files", toolFiles(*tool.managed)))
		default:
			// The subtitle states who installed the tool; Overview gives the
			// facts. Long paths and digests keep the full row width.
			var languages strings.Builder
			languages.WriteString("Languages: ")
			languages.WriteString(mapDefault(tool.languages(), "None"))
			languages.WriteString("\n")
			if problem := tool.launchProblem(r.inventory.Project); problem != "" {
				languages.WriteString(problem)
				languages.WriteString("\n")
			}
			for _, server := range c.instances(*tool) {
				line := "Server: " + mapDefault(serverRuntimeState(server), "Stopped")
				if root := server.RootURI; root != "" {
					// Show the folder as the user's system writes it, not as a URI.
					if path, err := fileuri.ToPath(root); err == nil {
						root = path
					}
					line += " · " + root
				}
				if server.Executable != "" {
					line += "\nProgram: " + server.Executable
				} else if server.Command != "" {
					line += "\nCommand: " + server.Command
				}
				if server.Error != "" {
					line += "\n" + server.Error
				}
				languages.WriteString(line)
				languages.WriteString("\n")
			}
			switch {
			case tool.managed != nil:
				fields = append(fields, codeToolText("tool-overview", "Details", languages.String()+"\n"+toolDescription(*tool.managed)))
			case tool.external != nil:
				t := tool.external
				fields = append(fields, codeToolText("tool-overview", "Details", languages.String()+
					"Command: "+t.Command+"\nExecutable: "+t.Executable+"\n\nCrude did not install this tool and cannot remove it."))
			default:
				// The subtitle already says the tool was not checked.
				status := ""
				if state, inProject := tool.projectState(r.inventory.Project); inProject {
					switch state {
					case "Not installed":
						status = "Not installed for this project. Choose Set up servers with Errand to review your options."
						if _, ok := tool.setupTarget(r.inventory.Project); !ok {
							status = "Not installed for this project. Choose Back, then Set up servers with Errand to review your options."
						}
					case "Off":
						status = "This tool is off for this project. Open Launch to change its configuration."
					case "Ready":
						status = "The project resolved this tool, but its installation source is not known."
					default:
						status = "Project status: " + state + ". Open Launch to review its configuration."
					}
				}
				fields = append(fields, codeToolText("tool-overview", "Details", languages.String()+
					strings.TrimSpace("Command: "+mapDefault(tool.command, "Not set")+"\n\n"+status)))
			}
			if key := tool.runtimeKey(); m.Scope() == setting.ScopeWorkspace && key != "" {
				priority := lspNumberField("server-priority", "Start priority", "", c.toolPriority(*tool), setting.DefaultServerPriority,
					"Lower numbers start first. This does not stop running servers.")
				if existing := c.form.Field("server-priority"); existing != nil {
					priority = existing.FieldState()
				}
				fields = append([]*ui.FieldState{priority}, fields...)
			}
			for _, action := range c.toolActions(*tool) {
				if action.id != "review" { // The exact managed removal has its own action button.
					text := mapDefault(map[string]string{"enable": "Turn on", "disable": "Turn off", "remove": "Remove"}[action.id], "Open")
					fields = append(fields, remoteOperation("lsp.tool."+action.id, action.label, text, "", false))
				}
			}
		}
	}
	// Settings can reproject the inventory on every frame. Reusing an
	// identical detail form preserves the reader's scroll and selection.
	if !reflect.DeepEqual(c.detailFields, fields) {
		candidate := formModel(fields...)
		if priority := candidate.Field("server-priority"); priority != nil {
			key, command := c.detail.runtimeKey(), c.detail.command
			candidate.OnChanged(func(id string) {
				if id != priority.ID || priority.HasErrors() {
					return
				}
				rank := parseOpt(priority.Value.String(), setting.DefaultServerPriority)
				if m.lspPriorities == nil {
					m.lspPriorities = make(map[string]int)
				}
				fallback := setting.DefaultServerPriority
				if key != command {
					fallback = setting.LSP{ServerPriorities: m.lspPriorities}.ServerPriority(command, "")
				}
				if rank == fallback {
					delete(m.lspPriorities, key)
				} else {
					m.lspPriorities[key] = rank
				}
				m.changed(true)
			})
		}
		c.detailFields = fields
		c.form.SetForm(candidate, "", "")
	}
	c.rebuildBar()
}

func (c *lspCatalog) openTool() ui.EventResult {
	row, ok := c.table.Selected()
	if !ok {
		return c.changed()
	}
	tool, ok := c.rows[row.ID]
	if !ok {
		return c.changed()
	}
	return c.openToolRow(tool, "overview")
}

func (c *lspCatalog) openToolRow(tool languageToolRow, page string) ui.EventResult {
	c.detail, c.detailPage = &tool, page
	c.detailFields = nil
	c.model().codeTools.detail = ""
	if tool.managed != nil {
		c.model().codeTools.detail = tool.managed.ID
	}
	c.showDetail()
	c.form.FocusFirst()
	c.owner.focusID(c.tabs.ID())
	return c.changed()
}

func (c *lspCatalog) backTool() ui.EventResult {
	r := &c.model().codeTools
	if r.preview != nil && (c.detail != nil) {
		c.model().cancelCodeTools()
		c.showDetail()
	} else {
		c.model().cancelCodeTools()
		r.detail, r.notice = "", ""
		c.detail = nil
		c.detailFields = nil
		c.form.SetForm(nil, "", "")
		c.refreshRows()
		c.owner.focusID(c.table.ID())
	}
	return c.changed()
}

// begin opens the editor for one server.
func (c *lspCatalog) begin(id string) {
	server, ok := c.model().lspServer(id)
	if !ok {
		return
	}
	c.openServerForm(server, false)
}

func (c *lspCatalog) openServerForm(server lspServer, adding bool) {
	c.editing, c.notice, c.adding = server.id, "", adding
	c.draft = buildLSPServerForm(server)
	if field := c.draft.Field(lspFieldID); field != nil {
		field.Validator = func(value ui.FieldValue) []string {
			id := strings.TrimSpace(value.String())
			if !lspIDPattern.MatchString(id) {
				return []string{"Use a short lowercase name: letters, digits, - or _."}
			}
			if _, taken := c.model().lspLanguages[id]; (taken || builtinLSP(id)) && (c.adding || id != c.editing) {
				return []string{"Another server already uses " + id + "."}
			}
			return nil
		}
	}
	c.draft.OnChanged(func(id string) {
		if !c.adding {
			c.applyDraft(typedField(c.draft.Field(id)))
		}
	})
	c.form.SetForm(c.draft, "", "")
	c.form.FocusFirst()
	c.rebuildBar()
	c.owner.focusID(c.form.ID())
}

// applyDraft publishes only a valid server. Invalid text remains local to
// the editor, so Back cannot revert an earlier accepted change.
func (c *lspCatalog) applyDraft(typed bool) bool {
	m := c.model()
	server, ok := m.lspServer(c.editing)
	if c.adding {
		server, ok = lspServer{id: c.editing}, true
	}
	if !ok || c.draft == nil {
		return false
	}
	c.draft.ValidateAll()
	if c.draft.AnyErrors() {
		c.notice = "Correct the highlighted fields."
		return false
	}
	id, cfg := lspServerFromForm(server, c.draft)
	languages := cloneLSPLanguages(m.lspLanguages)
	if languages == nil {
		languages = make(map[string]setting.LSPLanguage)
	}
	if !c.adding && id != c.editing {
		delete(languages, c.editing)
	}
	languages[id] = cfg
	if err := (setting.LSP{Languages: languages}).Validate(); err != nil {
		c.notice = err.Error()
		return false
	}
	m.lspLanguages, c.editing, c.notice = languages, id, ""
	c.draft.Commit()
	m.syncLSPSummary()
	c.refreshRows()
	m.changed(typed)
	return true
}

// builtinLSP reports a catalog language that has a language server.
func builtinLSP(id string) bool {
	c := catalog.Current()
	language, ok := c.Language(id)
	return ok && len(language.Servers) > 0
}

func (c *lspCatalog) closeEditor() {
	c.draft, c.editing, c.notice = nil, "", ""
	c.adding = false
	c.detailFields = nil
	c.form.SetForm(nil, "", "")
	c.rebuildBar()
}

func (c *lspCatalog) selectRow(id string) {
	for index, row := range c.table.Rows() {
		if tool, ok := c.rows[row.ID]; ok {
			for _, server := range tool.servers {
				if server.id == id {
					c.table.SelectIndex(index)
					return
				}
			}
		}
	}
}

// back leaves the editor without changing the last accepted configuration.
func (c *lspCatalog) back() ui.EventResult {
	id := c.editing
	c.closeEditor()
	c.refreshRows()
	c.selectRow(id)
	c.rebuildBar()
	if c.detail != nil {
		c.showDetail()
		c.owner.focusID(c.form.ID())
	} else {
		c.owner.focusID(c.table.ID())
	}
	return c.changed()
}

func (c *lspCatalog) changed() ui.EventResult {
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
}

func (c *lspCatalog) mutate(fn func(m *Model)) {
	m := c.model()
	if m.lspLanguages == nil {
		m.lspLanguages = map[string]setting.LSPLanguage{}
	}
	fn(m)
	m.syncLSPSummary()
	c.refreshRows()
	m.changed(false)
}

func (c *lspCatalog) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	m := c.model()
	if m == nil || m.locked() {
		return ui.EventResult{Handled: true}
	}
	if after, ok := strings.CutPrefix(string(action.ID), "lsp.configure/"); ok {
		c.begin(after)
		return c.changed()
	}
	switch action.ID {
	case "tabs.activate", "tabs.enter":
		if c.detail != nil && c.draft == nil && m.codeTools.preview == nil {
			if id, ok := action.Payload.(string); ok && id == c.tabs.ActiveID() {
				c.detailPage = id
				c.showDetail()
				c.form.FocusFirst()
				if action.ID == "tabs.enter" || c.tabs.ActivatedByPointer() {
					c.owner.focusID(c.form.ID())
				}
			}
			return c.changed()
		}
	case "lsp.filter-project", "lsp.filter-installed", "lsp.filter-all":
		scope := map[string]*lspToolFilter{"lsp.filter-project": c.project, "lsp.filter-installed": c.installed, "lsp.filter-all": c.all}[action.ID]
		c.setScope(scope)
		c.owner.focusID(scope.ID())
		return c.changed()
	case "lsp.setup":
		message := OpenProjectToolsMsg{Target: m, Generation: m.codeTools.generation, Selection: insight.ProjectToolSetupRequest{Explicit: true}}
		if c.detail != nil {
			message.ToolID = c.detail.id
			var ok bool
			message.Selection, ok = c.detail.setupTarget(m.codeTools.inventory.Project)
			if !ok {
				return c.changed()
			}
		}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return message }}
	case "lsp.server.start", "lsp.server.stop", "lsp.server.restart":
		if c.detail != nil && m.codeTools.preview == nil {
			for _, runtime := range c.runtimeActions(*c.detail) {
				if string(action.ID) == "lsp.server."+runtime.request.Action {
					return c.controlResult(runtime.request)
				}
			}
		}
		return c.changed()
	case "lsp.workspace.menu":
		if !c.inDetail() {
			msg := LanguageToolActionsMsg{Target: m}
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
		}
		return c.changed()
	case "lsp.open":
		return c.openTool()
	case "lsp.tool.back":
		return c.backTool()
	case "lsp.tool.edit", "lsp.tool.remove", "lsp.tool.enable", "lsp.tool.disable":
		if c.detail != nil {
			return c.applyToolAction(*c.detail, strings.TrimPrefix(string(action.ID), "lsp.tool."))
		}
		return c.changed()
	case "lsp.add":
		c.openServerForm(lspServer{id: "custom", cfg: setting.LSPLanguage{Enabled: true}}, true)
		return c.changed()
	case "lsp.add.confirm":
		if c.adding && c.applyDraft(false) {
			return c.back()
		}
		return c.changed()
	case "lsp.actions":
		row, ok := c.table.Selected()
		if exact, explicit := action.Payload.(ui.TableRow); explicit {
			row, ok = exact, true
		}
		if !ok || c.inDetail() {
			return c.changed()
		}
		msg := LanguageToolActionsMsg{Target: m, ToolID: row.ID}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
	case "lsp.capacity":
		return c.owner.openServerLimit()
	case "lsp.reset":
		id := c.editing
		if id == "" {
			if server, ok := c.selected(); ok {
				id = server.id
			}
		}
		if builtinLSP(id) {
			// The default entry is on and follows the catalog.
			c.mutate(func(m *Model) {
				m.lspLanguages[id] = setting.DefaultLSP().Languages[id]
				if m.Scope() == setting.ScopeWorkspace {
					m.lspLanguages[id] = m.appDefaults.LSP.Languages[id]
					m.resetWorkspacePath("lsp", "languages", id)
				}
			})
			if c.draft != nil {
				c.begin(id)
			}
		}
		return c.changed()
	case "lsp.remove":
		id := c.editing
		if id == "" {
			if server, ok := c.selected(); ok {
				id = server.id
			}
		}
		if !c.adding && id != "" && !builtinLSP(id) {
			c.closeEditor()
			c.detail = nil
			m.codeTools.detail = ""
			c.removeConfiguration(id)
			c.owner.focusID(c.table.ID())
		}
		return c.changed()
	case "lsp.cancel":
		if c.draft != nil {
			return c.back()
		}
		if c.detail != nil || m.codeTools.preview != nil {
			return c.backTool()
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "settings.cancel"}}
	case "lsp.bar.forward":
		if c.draft != nil || c.detail != nil || m.codeTools.preview != nil {
			c.owner.focusAfterDetail()
		} else {
			c.owner.FocusActions()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "lsp.bar.backward":
		if c.draft != nil || c.detail != nil || m.codeTools.preview != nil {
			c.form.FocusLast()
			c.owner.focusID(c.form.ID())
		} else {
			c.owner.focusID(c.table.ID())
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "form.exit.forward":
		c.owner.focusID(c.bar.ID())
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "form.exit.backward", "form.cancel":
		if action.ID == "form.cancel" {
			if c.draft != nil {
				return c.back()
			}
			return c.backTool()
		}
		if c.detail != nil && c.draft == nil && m.codeTools.preview == nil {
			c.owner.focusID(c.tabs.ID())
		} else {
			c.owner.focusBeforeContent()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

func (c *lspCatalog) Children() []ui.Component {
	children := []ui.Component{c.filter, c.project, c.installed, c.all, c.rule, c.table, c.tabs, c.form}
	if c.Bounds().Empty() {
		return children
	}
	children = append(children, c.bar)
	if (c.draft != nil || c.detail != nil || c.model().codeTools.preview != nil) && c.formScroll.Needed() {
		children = append(children, c.formScroll)
	} else if c.draft == nil && c.detail == nil && c.model().codeTools.preview == nil && c.listScroll.Needed() {
		children = append(children, c.listScroll)
	}
	return children
}

func (c *lspCatalog) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (c *lspCatalog) Layout(ctx ui.LayoutContext, r ui.Rect) {
	shortActions := c.shortListActions()
	c.SetBounds(r)
	if r.Empty() {
		for _, child := range []ui.Component{c.filter, c.project, c.installed, c.all, c.rule, c.table, c.listScroll, c.tabs, c.form, c.formScroll, c.bar} {
			child.Layout(ctx, ui.Rect{})
		}
		return
	}
	w, h := r.W, r.H
	if c.draft != nil || c.detail != nil || c.model().codeTools.preview != nil {
		c.filter.Layout(ctx, ui.Rect{})
		c.project.Layout(ctx, ui.Rect{})
		c.installed.Layout(ctx, ui.Rect{})
		c.all.Layout(ctx, ui.Rect{})
		c.rule.Layout(ctx, ui.Rect{})
		c.table.Layout(ctx, ui.Rect{})
		c.listScroll.Layout(ctx, ui.Rect{})
		tabH := 0
		if c.detail != nil && c.draft == nil && c.model().codeTools.preview == nil {
			tabH = min(ui.StripHeight, h)
		}
		c.tabs.Layout(ctx, ui.Rect{W: w, H: tabH})
		formH := max(0, h-tabH)
		c.form.Layout(ctx, ui.Rect{Y: tabH, W: max(1, w-2), H: formH})
		c.formScroll.Layout(ctx, ui.Rect{X: w - ui.ScrollbarWidth, Y: tabH, W: ui.ScrollbarWidth, H: formH})
		if !c.formScroll.Needed() {
			c.formScroll.Layout(ctx, ui.Rect{})
		}
		return
	}
	if shortActions != c.shortListActions() {
		c.rebuildBar()
	}
	actionRows := min(h, c.bar.PreferredHeightAtWidth(w))
	c.bar.Layout(ctx, ui.Rect{Y: h - actionRows, W: w, H: actionRows})
	c.tabs.Layout(ctx, ui.Rect{})
	c.form.Layout(ctx, ui.Rect{})
	c.formScroll.Layout(ctx, ui.Rect{})
	// One toolbar like the other collections: the search first, then the
	// scope segments on the same row. Narrow panes wrap the scope below.
	scopeW := 0
	for _, scope := range c.scopes() {
		scopeW += scope.Measure(ctx, ui.Loose(w, 1)).W
	}
	row := 0
	x := 0
	if w-scopeW-2 >= 28 {
		searchW := w - scopeW - 2
		c.filter.Layout(ctx, ui.Rect{W: searchW, H: 1})
		x = searchW + 2
	} else {
		c.filter.Layout(ctx, ui.Rect{W: w, H: 1})
		row++
	}
	for _, scope := range c.scopes() {
		scopeW := min(max(0, w-x), scope.Measure(ctx, ui.Loose(w, 1)).W)
		scope.Layout(ctx, ui.Rect{X: x, Y: row, W: scopeW, H: 1})
		x += scopeW
	}
	row++
	// The rule separates the toolbar from the tools and moves while Crude
	// reads them.
	c.rule.SetActive(c.loading())
	c.rule.Layout(ctx, ui.Rect{Y: row, W: w, H: 1})
	// The rule is the top edge of the table, so the captions follow it.
	tableY := row + 1
	// With the workspace priority column, switch to compact before the
	// tool and languages lose most of their width.
	compact := w < 60 || c.model().Scope() == setting.ScopeWorkspace && w < 80
	if c.compact != compact {
		c.compact = compact
		c.refreshRows()
	}
	c.table.SetColumns(c.columns(compact))
	gap := 2
	if compact {
		gap = 1
	}
	c.table.SetColumnGap(gap)
	statusY := max(0, h-actionRows-1)
	c.status = ui.Rect{Y: statusY, W: w, H: 1}
	tableH := max(1, h-actionRows-1-tableY)
	// The table spans the toolbar's width unless it needs the scrollbar.
	tableW := w
	if c.listScroll.NeededForViewport(tableH - 1) {
		tableW = max(1, w-2)
	}
	c.table.Layout(ctx, ui.Rect{Y: tableY, W: tableW, H: tableH})
	c.listScroll.Layout(ctx, ui.Rect{X: w - ui.ScrollbarWidth, Y: tableY + 1, W: ui.ScrollbarWidth, H: max(1, tableH-1)})
	if !c.listScroll.Needed() {
		c.listScroll.Layout(ctx, ui.Rect{})
	}
}

// columns returns the table columns. The tool name keeps its natural width,
// so the languages get the rest of the row instead of a fixed share.
func (c *lspCatalog) columns(compact bool) []ui.TableColumn {
	columns := []ui.TableColumn{{ID: "tool", Label: "Tool", Track: ui.AutoGridTrack()}}
	if compact {
		columns[0].Track = ui.FractionGridTrack(1)
	} else {
		columns = append(columns,
			ui.TableColumn{ID: "languages", Label: "Languages", Track: ui.FractionGridTrack(1)},
			ui.TableColumn{ID: "installed", Label: "Installed by", Track: ui.FixedGridTrack(13)})
	}
	columns = append(columns, ui.TableColumn{ID: "project", Label: "This project", Track: ui.FixedGridTrack(13)})
	if c.model().Scope() == setting.ScopeWorkspace {
		label, width := "Start priority", 14
		if compact {
			label, width = "Priority", 8
		}
		columns = append(columns, ui.TableColumn{ID: "priority", Label: label, Track: ui.FixedGridTrack(width)})
	}
	return columns
}

func (c *lspCatalog) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := c.Bounds()
	if r.Empty() {
		return
	}
	tokens := c.owner.tokens
	bg := tokens.Color(pageSurface)
	if c.draft == nil && c.detail == nil && len(c.table.Rows()) == 0 {
		message := "Clear the search, or add a server for another language."
		if c.installed.Checked() {
			message = "Crude found no matching installed tools. Clear Installed to see all tools."
		} else if c.project.Checked() {
			message = "No matching project tools. Choose All to see the catalog."
			if c.model().codeTools.inventory.Project.State != insight.AssemblyReady {
				message = "Crude has not finished checking this project. Choose Refresh."
			}
		}
		c.owner.paintEmptyState(buf, ox+r.X, oy+r.Y+c.table.Bounds().Y+1, r.W, "No matching tools", message, bg)
	}
	statusY, statusW := c.status.Y, c.status.W
	if c.notice != "" && c.draft == nil {
		buf.WriteString(ox+r.X, oy+r.Y+statusY, rendering.TruncateVisual(c.notice, statusW, "…"), tokens.Color(ui.ColorError), bg, 0)
	} else if notice := c.model().codeTools.notice; notice != "" && c.draft == nil && c.detail == nil {
		buf.WriteString(ox+r.X, oy+r.Y+statusY, rendering.TruncateVisual(notice, statusW, "…"), tokens.Color(ui.ColorMuted), bg, 0)
	} else if inventory := c.model().codeTools.inventory; len(inventory.Tools) > 0 && c.draft == nil && c.detail == nil {
		text := "Crude tools use " + codeToolSize(inventory.TotalBytes) + "."
		buf.WriteString(ox+r.X, oy+r.Y+statusY, rendering.TruncateVisual(text, statusW, "…"), tokens.Color(ui.ColorMuted), bg, 0)
	}
}

func (c *lspCatalog) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Code == tea.KeyEsc && c.draft != nil {
		return c.back()
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyEsc && (c.detail != nil || c.model().codeTools.preview != nil) {
		return c.backTool()
	}
	// Tab leaves the table for the actions; Shift+Tab returns to the scope.
	// Enter or a click on the already-focused selection opens the tool.
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		if evt.Key.Mod.Contains(tea.ModShift) && !c.inDetail() {
			c.focusScope()
		} else {
			c.owner.focusID(c.bar.ID())
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

func (c *lspCatalog) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Language Tools"}
}

func (c *lspCatalog) SetTokens(tokens *ui.TokenSet) {
	c.filter.SetTokens(tokens)
	c.project.SetTokens(tokens)
	c.installed.SetTokens(tokens)
	c.all.SetTokens(tokens)
	c.rule.SetTokens(tokens)
	c.table.SetTokens(tokens)
	c.tabs.SetTokens(tokens)
	c.listScroll.SetTokens(tokens)
	c.form.SetTokens(tokens)
	c.formScroll.SetTokens(tokens)
	c.bar.SetTokens(tokens)
}
