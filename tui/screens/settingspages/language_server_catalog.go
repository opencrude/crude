package settingspages

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/insight/catalog"
	"crude/internal/fileuri"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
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
	more          *ui.ActionBar
	capacity      *ui.ActionLink
	draft         *ui.FormModel
	editing       string
	notice        string
	detailFields  []*ui.FieldState
	rows          map[string]languageToolRow
	detail        *languageToolRow
	detailPage    string
	history       bool
	filterTouched bool
	compact       bool
	// status is the row for notices above the actions, without the server
	// limit when that link shares the row.
	status ui.Rect
	// before is the server inventory when the editor opened: Back restores
	// it, so an abandoned Add or edit leaves nothing behind.
	before       map[string]setting.LSPLanguage
	beforeResets [][]string
	snapshotted  bool
}

// snapshot records the inventory once per editor session.
func (c *lspCatalog) snapshot() {
	if c.snapshotted {
		return
	}
	m := c.model()
	c.before, c.beforeResets, c.snapshotted = cloneLSPLanguages(m.lspLanguages), slices.Clone(m.resetPaths), true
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
				f.owner.owner.FocusScope()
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
	c.filter.SetPlaceholder("Search tools, languages and commands")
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
	c.rule.SetSurfaceBackground(ui.ColorPopupBg)
	c.table = ui.NewTable(owner.controlID("settings/language-servers/table"), t)
	c.table.SetActivateAction("lsp.open")
	c.table.SetContextAction("lsp.actions")
	c.table.SetShowHeader(true)
	c.table.SetColumnGap(2)
	c.table.SetColumns(c.columns(false, 13))
	c.listScroll = ui.NewScrollbarControl(owner.controlID("settings/language-servers/scroll"), c.table.Scroll(), t)
	c.listScroll.SetSurfaceBackground(ui.ColorPopupBg)
	c.listScroll.SetPointerTargetSize(1)
	c.tabs = ui.NewTabs(owner.controlID("settings/language-tools/detail-tabs"), t)
	c.tabs.SetChrome(ui.TabsPopup)
	c.form = newSettingsForm(owner.controlID(LanguageServerFormID), t)
	c.formScroll = ui.NewScrollbarControl(owner.controlID("settings/language-servers/form-scroll"), c.form.Scroll(), t)
	c.formScroll.SetSurfaceBackground(ui.ColorPopupBg)
	c.formScroll.SetPointerTargetSize(1)
	c.bar = ui.NewActionBar(owner.controlID("settings/language-servers/actions"), t)
	c.bar.SetAlignEnd(false)
	c.bar.SetExitActions("lsp.bar.forward", "lsp.bar.backward")
	c.bar.SetCancelAction("lsp.cancel")
	c.more = ui.NewActionBar(owner.controlID("settings/language-tools/more"), t)
	c.more.SetAlignEnd(false)
	c.more.SetExitActions("lsp.more.forward", "lsp.more.backward")
	c.more.SetCancelAction("lsp.cancel")
	c.capacity = ui.NewActionLink(owner.controlID("settings/language-tools/capacity"), "Server limit", "lsp.capacity")
	c.capacity.SetTokens(t)
	c.capacity.SetInline(true)
	return c
}

func (c *lspCatalog) model() *Model { return c.owner.model }

// inDetail reports a page below the collection: an editor, a tool, the
// history or a removal review.
func (c *lspCatalog) inDetail() bool {
	return c.draft != nil || c.detail != nil || c.history || c.model().codeTools.preview != nil
}

// loading reports that the collection is reading the installed tools.
func (c *lspCatalog) loading() bool {
	return c.model() != nil && c.model().codeTools.busy && !c.inDetail()
}

// syncModel adopts a replaced settings model, dropping any editor that
// belonged to the old one.
func (c *lspCatalog) syncModel() {
	if !c.owner.lspServersOpen() {
		c.detail, c.history = nil, false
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
	if c.draft == nil && (c.detail != nil || c.history || c.model().codeTools.preview != nil) {
		c.showDetail()
	}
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
		if c.project.Checked() && !inProject {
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
		if live := runtimeLabel(tool.instances(m.lspHealth)); live != "" {
			project = live
		}
		c.rows[tool.id] = tool
		cells := []ui.TableCell{{Text: tool.name}}
		if !c.compact {
			cells = append(cells, ui.TableCell{Text: languages, Role: ui.ColorMuted})
		}
		cells = append(cells, ui.TableCell{Text: owner, Role: ui.ColorMuted}, ui.TableCell{Text: project, Role: ui.ColorMuted})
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
		server, _ := c.model().lspServer(c.editing)
		// Save keeps the server and persists; Back restores the inventory
		// from when the editor opened.
		buttons := []ui.ActionBarButton{{Label: "Restore default", Action: "lsp.reset", Enabled: true}}
		if !server.builtin {
			label := "Remove"
			if c.inheritsConfiguration(c.editing) {
				label = "Use app defaults"
			}
			buttons = []ui.ActionBarButton{{Label: label, Action: "lsp.remove", Variant: ui.VariantDanger, Enabled: true}}
		}
		c.bar.SetButtons(append(buttons,
			ui.ActionBarButton{Label: "Save", Action: "lsp.save", Variant: ui.VariantPrimary, Enabled: true},
			ui.ActionBarButton{Label: "Back", Action: "lsp.cancel", Enabled: true})...)
		return
	}
	r := &c.model().codeTools
	if c.detail != nil || c.history || r.preview != nil {
		var buttons []ui.ActionBarButton
		if r.preview != nil || c.detail != nil && c.detail.managed != nil {
			buttons = append(buttons, ui.ActionBarButton{Label: "Remove", Action: "settings.code-tools.remove", Variant: ui.VariantDanger, Enabled: !r.busy && r.service != nil})
		} else if c.history {
			buttons = append(buttons, ui.ActionBarButton{Label: "Refresh", Action: "settings.code-tools.refresh", Enabled: !r.busy && r.service != nil})
			buttons = append(buttons, ui.ActionBarButton{Label: "Remove unused", Action: "settings.code-tools.remove-unused", Variant: ui.VariantDanger, Enabled: !r.busy && r.loaded && len(r.inventory.Tools) > 0})
		} else if c.detail != nil {
			if _, ok := c.detail.setupTarget(r.inventory.Project); ok {
				buttons = append(buttons, ui.ActionBarButton{Label: "Set up tools", Action: "lsp.setup", Variant: ui.VariantPrimary, Enabled: !r.busy})
			}
			switch runtimeState(c.detail.instances(c.model().lspHealth)) {
			case "Stopped":
				buttons = append(buttons, ui.ActionBarButton{Label: "Start", Action: "lsp.server.restart", Variant: ui.VariantPrimary, Enabled: true})
			case "Running", "Starting", "Failed":
				buttons = append(buttons,
					ui.ActionBarButton{Label: "Restart", Action: "lsp.server.restart", Variant: ui.VariantPrimary, Enabled: true},
					ui.ActionBarButton{Label: "Stop", Action: "lsp.server.stop", Enabled: true})
			}
		}
		buttons = append(buttons, ui.ActionBarButton{Label: "Back", Action: "lsp.tool.back", Enabled: !r.busy})
		c.bar.SetButtons(buttons...)
		return
	}
	buttons := []ui.ActionBarButton{
		{Label: "Set up tools", Action: "lsp.setup", Variant: ui.VariantPrimary, Enabled: true},
		{Label: "Add server", Action: "lsp.add", Enabled: true},
	}
	c.bar.SetButtons(buttons...)
	c.capacity.SetLabel(c.serverLimitCaption())
	c.more.SetButtons(
		ui.ActionBarButton{Label: "Actions", Action: "lsp.actions", Enabled: len(c.table.Rows()) > 0},
		ui.ActionBarButton{Label: "History", Action: "lsp.history", Enabled: r.service != nil},
		ui.ActionBarButton{Label: "Refresh", Action: "settings.code-tools.refresh", Enabled: !r.busy && r.service != nil},
	)
}

func (c *lspCatalog) historyFields(tool *insight.CodeTool) []*ui.FieldState {
	r := &c.model().codeTools
	var history strings.Builder
	for _, event := range r.inventory.History {
		if tool != nil && event.ToolID != tool.ID &&
			(event.ToolID != "" || event.Package != tool.Package || event.Version != tool.Version) {
			continue
		}
		fmt.Fprintf(&history, "%s  %s  %s %s\nBy: %s\nApproval: %s\n%s\n\n",
			codeToolTime(event.Time, "Time not recorded"), codeToolHistoryKind(event.Kind),
			event.Package, event.Version, event.By, event.Approval, event.Detail)
	}
	empty := "No events on this history page."
	fields := []*ui.FieldState{codeToolText("tool-history", "History", mapDefault(history.String(), empty))}
	if tool == nil && len(r.inventory.Unrecognized) > 0 {
		fields = append(fields, codeToolText("tool-unrecognized", "Other store entries",
			strings.Join(r.inventory.Unrecognized, "\n")+"\nCrude cannot remove these entries."))
	}
	if r.inventory.HistoryOffset > 0 {
		fields = append(fields, remoteOperation("settings.code-tools.newer", "Newer history", "Previous page", "Read newer history.", r.busy))
	}
	if r.inventory.HistoryOffset+len(r.inventory.History) < r.inventory.HistoryTotal {
		fields = append(fields, remoteOperation("settings.code-tools.older", "Older history", "Next page", "Read older history.", r.busy))
	}
	return fields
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
	case c.history:
		fields = c.historyFields(nil)
	case c.detail != nil:
		tool := c.detail
		items := []ui.TabItem{{ID: "overview", Label: "Overview"}, {ID: "launch", Label: "Launch"}}
		if tool.managed != nil {
			items = append(items, ui.TabItem{ID: "files", Label: "Files"}, ui.TabItem{ID: "history", Label: "History"})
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
		case "history":
			fields = c.historyFields(tool.managed)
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
			for _, server := range tool.instances(m.lspHealth) {
				line := "Server: " + mapDefault(runtimeState([]statuscenter.LSPServerHealth{server}), "Stopped")
				if root := server.RootURI; root != "" {
					// Show the folder as the user's system writes it, not as a URI.
					if path, err := fileuri.ToPath(root); err == nil {
						root = path
					}
					line += " · " + root
				}
				if server.Error != "" {
					line += "\n" + server.Error
				}
				languages.WriteString(line)
				languages.WriteString("\n")
			}
			switch {
			case tool.managed != nil:
				fields = append(fields, codeToolText("tool-overview", "Details", toolDescription(*tool.managed)))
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
						status = "Not installed for this project. Choose Set up tools to review your options."
						if _, ok := tool.setupTarget(r.inventory.Project); !ok {
							status = "Not installed for this project. Choose Back, then Set up tools to review your options."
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
		}
	}
	// Settings can reproject the inventory on every frame. Reusing an
	// identical detail form preserves the reader's scroll and selection.
	if !reflect.DeepEqual(c.detailFields, fields) {
		candidate := formModel(fields...)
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
	if cmd := c.owner.revealExistingRecord(PageLanguageTools, tool.id); cmd != nil {
		return ui.EventResult{Handled: true, Cmd: cmd}
	}
	c.detail, c.history, c.detailPage = &tool, false, page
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
	if r.preview != nil && (c.detail != nil || c.history) {
		c.model().cancelCodeTools()
		c.showDetail()
	} else {
		c.model().cancelCodeTools()
		r.detail, r.notice = "", ""
		c.detail, c.history = nil, false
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
	c.snapshot()
	c.editing, c.notice = id, ""
	c.draft = buildLSPServerForm(server)
	c.draft.OnChanged(func(string) { c.applyDraft() })
	c.form.SetForm(c.draft, "", "")
	c.form.FocusFirst()
	c.rebuildBar()
	c.owner.focusID(c.form.ID())
}

// applyDraft writes the editor into the settings draft after every edit,
// renaming a custom server only when its new identifier is valid and free.
func (c *lspCatalog) applyDraft() {
	m := c.model()
	server, ok := m.lspServer(c.editing)
	if !ok || c.draft == nil {
		return
	}
	id, cfg := lspServerFromForm(server, c.draft)
	if field := c.draft.Field(lspFieldID); field != nil && id != c.editing {
		field.Errors = nil
		_, taken := m.lspLanguages[id]
		switch {
		case !lspIDPattern.MatchString(id):
			field.Errors = []string{"Use a short lowercase name: letters, digits, - or _."}
			id = c.editing
		case taken || builtinLSP(id):
			field.Errors = []string{"Another server already uses " + id + "."}
			id = c.editing
		}
	}
	if id != c.editing {
		delete(m.lspLanguages, c.editing)
		c.editing = id
	}
	if m.lspLanguages == nil {
		m.lspLanguages = map[string]setting.LSPLanguage{}
	}
	m.lspLanguages[id] = cfg
	c.notice = ""
	if err := (setting.LSP{Languages: m.lspLanguages}).Validate(); err != nil {
		c.notice = err.Error()
	}
	m.syncLSPSummary()
	c.refreshRows()
	if m.onChange != nil {
		m.onChange()
	}
}

// builtinLSP reports a catalog language that has a language server.
func builtinLSP(id string) bool {
	c := catalog.Current()
	language, ok := c.Language(id)
	return ok && len(language.Servers) > 0
}

func (c *lspCatalog) closeEditor() {
	c.draft, c.editing, c.notice = nil, "", ""
	c.before, c.beforeResets, c.snapshotted = nil, nil, false
	c.detailFields = nil
	c.form.SetForm(nil, "", "")
	c.rebuildBar()
}

// back is the editor's Back and Esc: it restores the inventory from when
// the editor opened and returns to the list.
func (c *lspCatalog) back() ui.EventResult {
	if c.draft == nil {
		return ui.EventResult{}
	}
	m := c.model()
	id := c.editing
	if c.snapshotted {
		m.lspLanguages, m.resetPaths = c.before, c.beforeResets
		m.syncLSPSummary()
	}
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
	if m.onChange != nil {
		m.onChange()
	}
	return c.changed()
}

// save keeps the server and persists Settings; an incomplete server stays
// open with guidance instead of being saved half-defined.
func (c *lspCatalog) save() ui.EventResult {
	result := c.keep()
	if c.draft != nil {
		return result
	}
	result.Action = &ui.Action{ID: "settings.save"}
	return result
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

// keep closes the editor keeping its changes in the page (navigation away
// from a valid editor). A custom server that cannot run yet stays open.
func (c *lspCatalog) keep() ui.EventResult {
	if c.draft == nil {
		return ui.EventResult{}
	}
	c.draft.ValidateAll()
	if c.draft.AnyErrors() {
		c.notice = "Fill in the highlighted fields, or remove this server."
		return c.changed()
	}
	id := c.editing
	c.closeEditor()
	c.refreshRows()
	for index, row := range c.table.Rows() {
		if row.ID == id {
			c.table.SelectIndex(index)
		}
	}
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
	if m.onChange != nil {
		m.onChange()
	}
}

func (c *lspCatalog) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	m := c.model()
	if m == nil || m.Saving() {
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
	case "lsp.server.restart", "lsp.server.stop", "lsp.server.restart-all":
		control := LanguageServerControlMsg{Action: "restart", All: action.ID == "lsp.server.restart-all"}
		if action.ID == "lsp.server.stop" {
			control.Action = "stop"
		}
		if !control.All {
			if c.detail == nil {
				return c.changed()
			}
			for _, server := range c.detail.instances(m.lspHealth) {
				control.IDs = append(control.IDs, server.ID)
			}
			if len(control.IDs) == 0 {
				return c.changed()
			}
		}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return control }}
	case "lsp.open":
		return c.openTool()
	case "lsp.tool.back":
		return c.backTool()
	case "lsp.history":
		c.detail, c.history = nil, true
		c.showDetail()
		c.form.FocusFirst()
		c.owner.focusID(c.form.ID())
		return c.changed()
	case "lsp.edit":
		if server, ok := c.selected(); ok {
			if cmd := c.owner.revealExistingRecord(PageLanguageTools, server.id); cmd != nil {
				return ui.EventResult{Handled: true, Cmd: cmd}
			}
			c.begin(server.id)
		}
		return c.changed()
	case "lsp.add":
		c.snapshot()
		id := "custom"
		for n := 2; m.lspLanguages[id].Command != "" || m.lspLanguages[id].Extensions != nil; n++ {
			id = fmt.Sprintf("custom-%d", n)
		}
		c.mutate(func(m *Model) { m.lspLanguages[id] = setting.LSPLanguage{Enabled: true} })
		c.begin(id)
		if c.draft != nil {
			c.form.FocusField(lspFieldID)
		}
		return c.changed()
	case "lsp.toggle":
		if server, ok := c.selected(); ok {
			c.setEnabled([]lspServer{server}, !server.cfg.Enabled)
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
		if id != "" && !builtinLSP(id) {
			c.closeEditor()
			c.detail, c.history = nil, false
			m.codeTools.detail = ""
			c.removeConfiguration(id)
			c.owner.focusID(c.table.ID())
		}
		return c.changed()
	case "lsp.cancel":
		if c.draft != nil {
			return c.back()
		}
		if c.detail != nil || c.history || m.codeTools.preview != nil {
			return c.backTool()
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "settings.cancel"}}
	case "lsp.save":
		return c.save()
	case "lsp.bar.forward":
		if c.draft != nil || c.detail != nil || c.history || m.codeTools.preview != nil {
			c.owner.focusAfterDetail()
		} else if !c.more.Bounds().Empty() {
			c.more.FocusFirst()
			c.owner.focusID(c.more.ID())
		} else {
			c.owner.FocusActions()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "lsp.more.forward":
		c.owner.FocusActions()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "lsp.more.backward":
		c.bar.FocusLast()
		c.owner.focusID(c.bar.ID())
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "lsp.bar.backward":
		if c.draft != nil || c.detail != nil || c.history || m.codeTools.preview != nil {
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
			c.owner.FocusScope()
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
	children = append(children, c.bar, c.more, c.capacity)
	if (c.draft != nil || c.detail != nil || c.history || c.model().codeTools.preview != nil) && c.formScroll.Needed() {
		children = append(children, c.formScroll)
	} else if c.draft == nil && c.detail == nil && !c.history && c.model().codeTools.preview == nil && c.listScroll.Needed() {
		children = append(children, c.listScroll)
	}
	return children
}

func (c *lspCatalog) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (c *lspCatalog) Layout(ctx ui.LayoutContext, r ui.Rect) {
	c.SetBounds(r)
	if r.Empty() {
		for _, child := range []ui.Component{c.filter, c.project, c.installed, c.all, c.rule, c.table, c.listScroll, c.tabs, c.form, c.formScroll, c.bar, c.more, c.capacity} {
			child.Layout(ctx, ui.Rect{})
		}
		return
	}
	w, h := r.W, r.H
	if c.draft != nil || c.detail != nil || c.history || c.model().codeTools.preview != nil {
		c.filter.Layout(ctx, ui.Rect{})
		c.project.Layout(ctx, ui.Rect{})
		c.installed.Layout(ctx, ui.Rect{})
		c.all.Layout(ctx, ui.Rect{})
		c.rule.Layout(ctx, ui.Rect{})
		c.table.Layout(ctx, ui.Rect{})
		c.listScroll.Layout(ctx, ui.Rect{})
		c.more.Layout(ctx, ui.Rect{})
		c.capacity.Layout(ctx, ui.Rect{})
		tabH := 0
		if c.detail != nil && c.draft == nil && !c.history && c.model().codeTools.preview == nil {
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
	// The server limit is a link that ends the last action row. The more
	// actions wrap below the primary ones before the link leaves the row;
	// only a page too narrow for both moves it to the status row.
	primaryW := c.bar.Measure(ctx, ui.Loose(w, 1)).W
	moreW := c.more.Measure(ctx, ui.Loose(w, 1)).W
	capacityW := c.capacity.Measure(ctx, ui.Loose(w, 1)).W
	actionRows := 1
	capacityOnActions := true
	switch {
	case primaryW+2+moreW+2+capacityW <= w:
		c.bar.Layout(ctx, ui.Rect{Y: h - 1, W: primaryW, H: 1})
		c.more.Layout(ctx, ui.Rect{X: primaryW + 2, Y: h - 1, W: moreW, H: 1})
	case primaryW+2+moreW <= w && moreW+2+capacityW > w:
		c.bar.Layout(ctx, ui.Rect{Y: h - 1, W: primaryW, H: 1})
		c.more.Layout(ctx, ui.Rect{X: primaryW + 2, Y: h - 1, W: moreW, H: 1})
		capacityOnActions = false
	default:
		// Primary actions stay first when the row wraps.
		actionRows = min(2, h)
		capacityOnActions = moreW+2+capacityW <= w && actionRows == 2
		c.bar.Layout(ctx, ui.Rect{Y: h - actionRows, W: w, H: 1})
		moreRow := w
		if capacityOnActions {
			moreRow = moreW
		}
		c.more.Layout(ctx, ui.Rect{Y: h - 1, W: moreRow, H: min(1, actionRows-1)})
	}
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
	compact := w < 60
	if c.compact != compact {
		c.compact = compact
		c.refreshRows()
	}
	c.table.SetColumns(c.columns(compact, min(13, max(1, w-15))))
	gap := 2
	if compact {
		gap = 1
	}
	c.table.SetColumnGap(gap)
	statusY := max(0, h-actionRows-1)
	c.status = ui.Rect{Y: statusY, W: w, H: 1}
	if capacityOnActions {
		c.capacity.Layout(ctx, ui.Rect{X: w - capacityW, Y: h - 1, W: capacityW, H: 1})
	} else {
		c.capacity.Layout(ctx, ui.Rect{X: w - capacityW, Y: statusY, W: capacityW, H: 1})
		c.status.W = max(0, w-capacityW-1)
	}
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
func (c *lspCatalog) columns(compact bool, stateW int) []ui.TableColumn {
	if compact {
		return []ui.TableColumn{
			{ID: "tool", Label: "Tool", Track: ui.FractionGridTrack(1)},
			{ID: "installed", Label: "Installed by", Track: ui.FixedGridTrack(stateW)},
			{ID: "project", Label: "This project", Track: ui.FixedGridTrack(stateW)},
		}
	}
	return []ui.TableColumn{
		{ID: "tool", Label: "Tool", Track: ui.AutoGridTrack()},
		{ID: "languages", Label: "Languages", Track: ui.FractionGridTrack(1)},
		{ID: "installed", Label: "Installed by", Track: ui.FixedGridTrack(stateW)},
		{ID: "project", Label: "This project", Track: ui.FixedGridTrack(stateW)},
	}
}

func (c *lspCatalog) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := c.Bounds()
	if r.Empty() {
		return
	}
	tokens := c.owner.tokens
	bg := tokens.Color(ui.ColorPopupBg)
	if c.draft == nil && c.detail == nil && !c.history && len(c.table.Rows()) == 0 {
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
	} else if notice := c.model().codeTools.notice; notice != "" && c.draft == nil && c.detail == nil && !c.history {
		buf.WriteString(ox+r.X, oy+r.Y+statusY, rendering.TruncateVisual(notice, statusW, "…"), tokens.Color(ui.ColorMuted), bg, 0)
	} else if inventory := c.model().codeTools.inventory; len(inventory.Tools) > 0 && c.draft == nil && c.detail == nil && !c.history {
		text := "Crude tools use " + codeToolSize(inventory.TotalBytes) + "."
		buf.WriteString(ox+r.X, oy+r.Y+statusY, rendering.TruncateVisual(text, statusW, "…"), tokens.Color(ui.ColorMuted), bg, 0)
	}
}

func (c *lspCatalog) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Code == tea.KeyEsc && c.draft != nil {
		return c.back()
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyEsc && (c.detail != nil || c.history || c.model().codeTools.preview != nil) {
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
	c.more.SetTokens(tokens)
	c.capacity.SetTokens(tokens)
}
