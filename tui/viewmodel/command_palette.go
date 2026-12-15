package viewmodel

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/text/textsearch"
	"crude/tui/editor"
	"crude/tui/screens/connectionpopover"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/panelchrome"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/insight"
	"crude/types/setting"
)

// paletteCategories orders the palette's groups. Every palette entry belongs
// to one of them; an action with another category is a registry mistake and
// is left out rather than shown under an unlabeled group.
var paletteCategories = []string{"Session", "File", "View", "Git", "App"}

// paletteOrder is the deliberate order within each group: the commands used
// most come first. Every palette command is listed.
var paletteOrder = []string{
	// Session
	"agent.newSession", "composer.toggle", "file.attach", "agents.previous", "app.copyLastAssistant",
	"memory.browse", "board.browse", "plan.review", "plan.send", "plan.implement", "plan.evidence",
	"capabilities.pick", "capabilities.pick.mcp",
	// File
	"pane.open-file", "search.file.open", "search.project.open", "search.project.replace", "lsp.outline", "file.newBuffer",
	"file.new", "file.close", "file.revealInTree", "file.language", "file.encoding", "history.open",
	"history.snapshot", "editor.privateRecovery",
	// View
	"view.toggle.sidebar", "terminal.toggle", "terminal.new", "terminal.picker", "terminal.menu",
	"view.activity.workspaces", "lsp.problems", "status.overview", "performance.open", "markdown.preview",
	"markdown.split", "markdown.source", "lsp.inlayShow", "lsp.inlayHide", "lsp.inlayRefresh", "notifications.test",
	// Git
	"view.activity.git", "git.review", "git.history", "git.lfs.install", "git.lfs.pull",
	// App
	"settings.open", "settings.workspace", "settings.skills", "settings.mcp", "app.toggleTheme", "settings.languageServers", "lsp.restart", "remote.connect", "remote.switch",
	"remote.health", "update.check", "update.restart", "diagnostics.report", "app.quit",
}

type cmdEntry struct {
	ID       string
	Label    string
	Shortcut string
	Category string
	// Icon is the optional Nerd Font glyph alongside the command name.
	Icon  string
	Icons ui.ActionIcon
}

// paletteEntriesFromRegistry lists the commands that make sense from
// anywhere, with the live shortcut that also runs them. Surface-bound actions
// (DisplayOnly hints, Contextual or FocusContext actions) stay with their
// surface's keys and menus.
func paletteEntriesFromRegistry(registry *ui.ActionRegistry) []cmdEntry {
	order := make(map[string]int, len(paletteCategories))
	for i, category := range paletteCategories {
		order[category] = i
	}
	rank := make(map[string]int, len(paletteOrder))
	for i, id := range paletteOrder {
		rank[id] = i
	}
	position := func(id string) int {
		if i, ok := rank[id]; ok {
			return i
		}
		return len(paletteOrder) // a command added without an order goes last
	}
	var entries []cmdEntry
	for _, a := range registry.All() {
		if a.ID == "palette.open" || a.DisplayOnly || a.Contextual || a.FocusContext != "" {
			continue
		}
		if _, ok := order[a.Category]; !ok {
			continue
		}
		entries = append(entries, cmdEntry{
			ID:       string(a.ID),
			Label:    a.Label,
			Shortcut: ui.FormatShortcut(registry.HintFor(a.ID)),
			Category: a.Category,
			Icon:     a.Icon.Text,
			Icons:    a.Icon,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if a, b := order[entries[i].Category], order[entries[j].Category]; a != b {
			return a < b
		}
		return position(entries[i].ID) < position(entries[j].ID)
	})
	return entries
}

// showIn keeps only the commands that can act now and shows one icon set:
// Nerd Font glyphs when enabled. The command name is sufficient otherwise.
func (m *commandPaletteModel) showIn(nerdFont bool, available func(id string) bool) {
	shown := m.items[:0]
	for _, entry := range m.items {
		if available != nil && !available(entry.ID) {
			continue
		}
		entry.Icon = ""
		if nerdFont {
			entry.Icon = entry.Icons.Nerd
		}
		shown = append(shown, entry)
	}
	m.items = shown
	m.applyFilter()
}

// paletteCommandAvailable reports whether a palette command can act now.
// A command that could only explain why it does nothing is left out: plan
// commands need a proposed plan, file commands an open editor, Markdown views
// a Markdown file, Git commands a repository and update commands a release
// build. Reading this never starts work.
func (m *App) paletteCommandAvailable(id string) bool {
	var ed *editor.Editor
	if m.EditorState != nil && m.EditorState.Editor != nil && m.EditorState.Editor.IsOpen() {
		ed = m.EditorState.Editor
	}
	switch id {
	case "plan.review":
		_, ok := m.latestPlanRevision(m.activeRootAgent())
		return ok
	case "plan.send", "plan.implement":
		if doc, ok := m.planDocumentOf(ed); ok {
			return doc.revision.Outcome == ""
		}
		revision, ok := m.latestPlanRevision(m.activeRootAgent())
		return ok && revision.Outcome == ""
	case "plan.evidence":
		agentID := m.activeRootAgent()
		if doc, ok := m.planDocumentOf(ed); ok {
			agentID = doc.agentID
		}
		review, _ := m.ws.PlanReviewForAgent(agentID)
		return slices.ContainsFunc(review.Revisions, func(r conversation.PlanRevision) bool { return len(r.Evidence) > 0 })
	case "file.close":
		return m.Win != nil && m.Win.ActiveTab() != nil
	case "file.revealInTree":
		return ed != nil && ed.FilePath() != "" && m.Tree != nil && m.Tree.Model != nil
	case "file.language":
		return ed != nil
	case "file.encoding":
		return ed != nil && !ed.ReadOnly() && (ed.FilePath() == "" || m.editor.live[ed.Primary()] != nil)
	case "lsp.outline":
		service := m.ws.LSPMgr()
		if ed == nil || ed.FilePath() == "" || service == nil {
			return false
		}
		connected, status, _ := service.Status()
		return connected && status == editor.LSPConnected
	case "lsp.inlayShow", "lsp.inlayHide", "lsp.inlayRefresh":
		service := m.ws.LSPMgr()
		if ed == nil || ed.FilePath() == "" || service == nil {
			return false
		}
		if enabled, _ := service.InlayHintsState(); !enabled {
			return false
		}
		hidden := m.lsp.inlays[ed] != nil && m.lsp.inlays[ed].hidden
		if id == "lsp.inlayShow" {
			return hidden
		}
		return !hidden
	case "markdown.preview", "markdown.split", "markdown.source":
		return m.activeMarkdown() != nil
	case "git.review", "git.history", "git.lfs.install", "git.lfs.pull":
		return m.git.panel != nil && m.git.panel.Snapshot().RepositoryRoot != ""
	case "view.activity.git":
		return m.git.panel != nil
	case "terminal.menu":
		return m.currentTerminalID() != ""
	case "capabilities.pick", "capabilities.pick.mcp":
		return m.ActiveSession != nil
	case "app.copyLastAssistant":
		return m.activeMsgList() != nil
	case "history.open":
		return m.history.panel != nil
	case "history.snapshot":
		return m.ws.LocalHistory() != nil
	case "update.check", "update.restart":
		updates, ok := m.ws.(shellport.Updates)
		if !ok {
			return false
		}
		status, observed := updates.UpdateStatus()
		if observed && status.State == coreprotocol.UpdateDevelopment {
			return false
		}
		return id == "update.check" || observed && status.State == coreprotocol.UpdateReady
	}
	return true
}

type commandPaletteModel struct {
	th                *theme.Theme
	items             []cmdEntry
	filtered          []cmdEntry
	filterEd          *ui.TextEdit // shared rune-safe filter engine
	idx               int
	callback          func(cmdID string) tea.Cmd
	width             int
	height            int
	searchPlaceholder string
}

// filterText returns the current filter query.
func (m *commandPaletteModel) filterText() string {
	if m.filterEd == nil {
		return ""
	}
	return m.filterEd.Value()
}

func newCommandPaletteModel(th *theme.Theme, callback func(cmdID string) tea.Cmd, registry *ui.ActionRegistry) *commandPaletteModel {
	m := &commandPaletteModel{
		th:       th,
		items:    paletteEntriesFromRegistry(registry),
		filterEd: ui.NewTextEdit(),
		callback: callback,
	}
	m.applyFilter()
	return m
}

// applyFilter keeps category order for an empty query. A query matches only
// command labels (and the group name), never descriptions, and results are
// ranked so the obvious command is first: exact, prefix, word prefix,
// substring, multi-word, group name, then initials or an in-order
// subsequence of the label.
func (m *commandPaletteModel) applyFilter() {
	f := textsearch.CompileFilter(strings.TrimSpace(m.filterText()))
	query := strings.ToLower(strings.TrimSpace(m.filterText()))
	if query == "" {
		m.filtered = append(m.filtered[:0], m.items...)
	} else {
		type ranked struct {
			entry cmdEntry
			score int
		}
		var matches []ranked
		for _, item := range m.items {
			if f.Regex() {
				if f.Match(item.Label, item.Category) {
					matches = append(matches, ranked{item, 0})
				}
				continue
			}
			if score, ok := paletteMatch(item, query); ok {
				matches = append(matches, ranked{item, score})
			}
		}
		sort.SliceStable(matches, func(i, j int) bool { return matches[i].score < matches[j].score })
		m.filtered = m.filtered[:0]
		for _, match := range matches {
			m.filtered = append(m.filtered, match.entry)
		}
	}
	m.idx = 0
}

func paletteMatch(item cmdEntry, query string) (int, bool) {
	label := strings.ToLower(item.Label)
	words := strings.Fields(label)
	switch {
	case label == query:
		return 0, true
	case strings.HasPrefix(label, query):
		return 1, true
	}
	for _, word := range words {
		if strings.HasPrefix(word, query) {
			return 2, true
		}
	}
	if strings.Contains(label, query) {
		return 3, true
	}
	// "git hist", "file save": every term starts a word of the group or label.
	if terms := strings.Fields(query); len(terms) > 1 {
		candidates := append(words, strings.ToLower(item.Category))
		all := true
		for _, term := range terms {
			found := false
			for _, word := range candidates {
				if strings.HasPrefix(word, term) {
					found = true
					break
				}
			}
			if !found {
				all = false
				break
			}
		}
		if all {
			return 4, true
		}
	}
	if strings.HasPrefix(strings.ToLower(item.Category), query) {
		return 5, true
	}
	var initials strings.Builder
	for _, word := range words {
		initials.WriteString(word[:1])
	}
	if strings.HasPrefix(initials.String(), query) {
		return 6, true
	}
	if paletteSubsequence(label, query) {
		return 7, true
	}
	return 0, false
}

func paletteSubsequence(text, query string) bool {
	q := []rune(query)
	i := 0
	for _, r := range text {
		if i < len(q) && r == q[i] {
			i++
		}
	}
	return i == len(q)
}

// listItems groups the empty-query list under category headers; a filtered
// list is one ranked run with no headers, so the best match is always first.
func (m *commandPaletteModel) listItems() []ui.ListItem {
	items := make([]ui.ListItem, 0, len(m.filtered)+2*len(paletteCategories))
	grouped := strings.TrimSpace(m.filterText()) == ""
	current := ""
	for _, entry := range m.filtered {
		if grouped && entry.Category != current {
			if current != "" {
				items = append(items, ui.ListItem{Separator: true, Label: "─"})
			}
			items = append(items, ui.ListItem{Header: true, Label: entry.Category})
			current = entry.Category
		}
		items = append(items, ui.ListItem{
			ID:      entry.ID,
			Label:   entry.Label,
			Detail:  entry.Shortcut,
			Icon:    entry.Icon,
			Payload: entry,
		})
	}
	return items
}

func (m *App) toggleCommandPalette() (tea.Model, tea.Cmd) {
	if m.windowManager.Window("command-palette") != nil {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		return m, nil
	}

	model := newCommandPaletteModel(m.Theme, func(cmdID string) tea.Cmd {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		return m.executePaletteCommand(cmdID)
	}, m.actionRegistry)
	model.showIn(panelchrome.NerdFont(m.Theme), m.paletteCommandAvailable)

	return m.openCommandPicker(model, "Command Palette")
}

func (m *App) openCommandPicker(model *commandPaletteModel, title string) (tea.Model, tea.Cmd) {
	// Labels and shortcuts are short; half the screen, clamped to [52, 72].
	palW := min(min(max(m.width/2, 52), 72), m.width-4)

	// Height scales with the command count; chrome eats 4 rows (title,
	// search, divider and a breath of margin).
	palH := max(min(min(max(12+len(model.items), 16), 28), m.height-6), 6)
	model.width = palW
	model.height = palH

	frame := ui.BuildCommandPaletteFrame(m.Theme, ui.CommandPaletteSpec{
		Title:             title,
		SearchPlaceholder: model.searchPlaceholder,
		Items:             model.listItems(),
		Selected:          0,
		Width:             palW,
		Height:            palH,
	})
	// The search field edits the model's filter TextEdit directly.
	if search := ui.CommandPaletteSearch(frame); search != nil {
		search.BindEdit(model.filterEd)
	}

	fw := wm.NewFloatingWindow(string(ui.OverlayCommandPalette), "", frame,
		palW, palH,
		wm.WithDecoration(false),
		wm.WithResizable(false),
		wm.WithClosable(true),
		wm.WithClickOutside(wm.ClickOutsideKeepRoute),
	)
	fw.SetPosition((m.width-palW)/2, 2)
	m.overlayHost.Open(ui.OverlayCommandPalette, fw, ui.DefaultOverlayPolicy(), func() {
		m.commandPaletteModel = nil
	})

	m.commandPaletteModel = model
	return m, nil
}

// refreshCommandPaletteFrame repaints the existing command-palette frame.
// Filtering updates List items at the mutation site; navigation must not call
// SetItems here because that resets selection to the first selectable row.
func (m *App) refreshCommandPaletteFrame() {
	if m.windowManager == nil || m.commandPaletteModel == nil {
		return
	}
	fw := m.windowManager.Window("command-palette")
	if fw == nil {
		return
	}
	fw.MarkContentDirty()
}

// handleCommandPaletteInput routes a keypress or bracketed paste to the
// command palette frame. Navigation keys and Enter go to the List; text
// editing, clipboard chords and pastes go to the search TextField through the
// shared overlay text path. Returns whether the frame should be refreshed and
// any command emitted by an activated palette action or a clipboard chord.
func (m *App) handleCommandPaletteInput(input tea.Msg) (bool, tea.Cmd) {
	if m.commandPaletteModel == nil {
		return false, nil
	}
	fw := m.windowManager.Window("command-palette")
	if fw == nil {
		return false, nil
	}
	cw, ok := fw.Content.(*ui.ComponentWidget)
	if !ok || cw == nil {
		return false, nil
	}
	search := ui.CommandPaletteSearch(cw)
	list := ui.CommandPaletteList(cw)
	if search == nil || list == nil {
		return false, nil
	}

	msg, isKey := input.(tea.KeyPressMsg)
	if !isKey {
		return m.commandPaletteText(fw, search, list, input)
	}
	// Navigation keys → List
	switch msg.Code {
	case tea.KeyUp:
		list.Handle(ui.EventContext{}, ui.KeyEvent(msg))
		m.syncPaletteModelFromList(list)
		return true, nil
	case tea.KeyDown:
		list.Handle(ui.EventContext{}, ui.KeyEvent(msg))
		m.syncPaletteModelFromList(list)
		return true, nil
	case tea.KeyPgUp:
		list.Handle(ui.EventContext{}, ui.KeyEvent(msg))
		m.syncPaletteModelFromList(list)
		return true, nil
	case tea.KeyPgDown:
		list.Handle(ui.EventContext{}, ui.KeyEvent(msg))
		m.syncPaletteModelFromList(list)
		return true, nil
	case tea.KeyHome:
		list.Handle(ui.EventContext{}, ui.KeyEvent(msg))
		m.syncPaletteModelFromList(list)
		return true, nil
	case tea.KeyEnd:
		list.Handle(ui.EventContext{}, ui.KeyEvent(msg))
		m.syncPaletteModelFromList(list)
		return true, nil
	case tea.KeyEnter:
		// Activate the selected command
		item, ok := list.Selected()
		if !ok || !item.Selectable() {
			return false, nil
		}
		entry, isEntry := item.Payload.(cmdEntry)
		if !isEntry {
			return false, nil
		}
		cb := m.commandPaletteModel.callback
		if cb != nil {
			return false, cb(entry.ID)
		}
		return false, nil
	}

	return m.commandPaletteText(fw, search, list, msg)
}

// commandPaletteText edits the palette query through the search TextField
// (bound to the model's filter TextEdit) and re-filters on change. A Ctrl+V
// result re-enters here while the same palette is still open.
func (m *App) commandPaletteText(fw *wm.FloatingWindow, search *ui.TextField, list *ui.List, msg tea.Msg) (bool, tea.Cmd) {
	model := m.commandPaletteModel
	deliver := func(content string) tea.Cmd {
		if m.commandPaletteModel != model {
			return nil
		}
		_, cmd := m.handleCommandPaletteInput(tea.PasteMsg{Content: content})
		return cmd
	}
	changed, cmd := m.routeOverlayText(fw, search, msg, deliver)
	if changed {
		model.applyFilter()
		list.SetItems(model.listItems())
	}
	return changed, cmd
}

// syncPaletteModelFromList updates m.idx from the List selection.
func (m *App) syncPaletteModelFromList(list *ui.List) {
	if list == nil || m.commandPaletteModel == nil {
		return
	}
	item, ok := list.Selected()
	if !ok {
		return
	}
	// Count selectable items before the selected one to get the flat item index.
	items := list.Items()
	count := 0
	for _, it := range items {
		if !it.Selectable() {
			continue
		}
		if it.ID == item.ID && it.Label == item.Label {
			m.commandPaletteModel.idx = count
			return
		}
		count++
	}
}

// cycleNextThemePreset advances the active theme to the next preset in
// theme.AllPresetNames and persists the choice. Wraps around. The
// applyThemePreset path also rewrites all chrome/host tokens and
// invalidates content caches, so the UI repaints with the new palette
// on the very next frame.
func (m *App) cycleNextThemePreset() tea.Cmd {
	names := theme.AllPresetNames
	if len(names) == 0 {
		return nil
	}
	current := theme.PresetName(m.Theme)
	idx := 0
	for i, n := range names {
		if n == current {
			idx = i
			break
		}
	}
	next := names[(idx+1)%len(names)]
	before := m.ws.AppDefaults()
	s := setting.CloneApp(before)
	s.Theme.Preset = next
	return m.saveSettingsShortcut(setting.ScopeApplication, setting.Edits(before, s), "Theme: "+next, nil, 0)
}

func (m *App) executePaletteCommand(cmdID string) tea.Cmd {
	if cmd, handled := m.handleMainPaneCommand(cmdID); handled {
		return cmd
	}
	if m.handleMarkdownCommand(cmdID) {
		return nil
	}
	var cmds []tea.Cmd

	switch cmdID {
	case "composer.toggle":
		m.toggleComposer()
		return nil

	case "plan.evidence":
		return m.browsePlanEvidence()
	case "plan.review":
		return m.reviewLatestPlan()
	case "plan.send":
		return m.settleActivePlan(conversation.PlanReviewFeedback)
	case "plan.implement":
		return m.settleActivePlan(conversation.PlanReviewImplement)
	case "plan.addComment":
		return m.editPlanCommentAtCaret()
	case "plan.nextComment":
		m.stepPlanComment(true)
		return nil
	case "plan.previousComment":
		m.stepPlanComment(false)
		return nil

	case "remote.connect", "remote.switch":
		return m.OpenRemotes()
	case "remote.health":
		m.openConnectionHover(shellheader.ConnectionAction)
		if fw := m.overlayHost.Window(ui.OverlayConnectionHealth); fw != nil {
			m.connectionHover.widget.Focus(connectionpopover.DetailID)
			m.windowManager.FocusWindow(fw.ID)
		}
		return nil

	case "settings.open":
		m.openApplicationSettings()

	case "settings.workspace":
		m.openWorkspaceSettings()
	case "settings.skills":
		return m.openCapabilityManager(captypes.KindSkill, "", "")
	case "settings.mcp":
		return m.openCapabilityManager(captypes.KindMCP, "", "")
	case "capabilities.pick":
		return m.openCapabilityPickerTab(captypes.KindSkill, "")
	case "capabilities.pick.mcp":
		return m.openCapabilityPickerTab(captypes.KindMCP, "")
	case "status.overview":
		m.toggleWorkspacePanel(termdock.PanelWorkspace)
	case "lsp.restart":
		m.refreshLSP()
	case "settings.languageServers":
		m.openSettingsAt(setting.ScopeWorkspace, settingsui.PageLanguageTools, "")
	case "lsp.problems":
		m.toggleWorkspacePanel(termdock.PanelProblems)

	case string(actionShowPreviousAgents):
		m.showPreviousAgents()

	case "memory.browse":
		_, command := m.toggleMemoryBrowser()
		return command

	case "performance.open":
		return m.togglePerformancePanel()

	case "history.open":
		return m.openLocalHistory()
	case "notifications.test":
		m.testDesktopNotification()
	case "update.check":
		return m.runUpdateAction(coreprotocol.UpdateCheckMethod)
	case "update.restart":
		return m.runUpdateAction(coreprotocol.UpdateRestartMethod)
	case "diagnostics.report":
		return m.saveDiagnosticsReport()
	case "history.snapshot":
		return m.captureHistoryCmd()

	case "view.toggle.sidebar":
		m.ToggleSidebar()

	case "view.activity.workspaces":
		return m.toggleActivity(activityWorkspaces)
	case "terminal.picker":
		m.openTerminalPicker()
	case "board.browse":
		return m.openBoardBrowser()
	case "view.activity.git":
		return m.toggleGitPanel()
	case "git.review":
		return m.openGitReview("", "")
	case "git.history":
		return m.openGitPanel(gitpanel.ModeHistory)
	case "git.lfs.install":
		return m.gitLargeFiles("install")
	case "git.lfs.pull":
		return m.gitLargeFiles("pull")
	case "terminal.new":
		return m.openNewTerminal()
	case "terminal.toggle":
		return m.toggleTerminalFocus()
	case "terminal.menu":
		m.openCurrentTerminalMenu()

	case "file.attach":
		m.openFilePicker(m.sessionDraft())

	case "file.new":
		// startNewFileInTree requires a target directory. Prefer the
		// active editor's parent so the new file lands next to the
		// currently-open one. Fall back to the project root.
		dir := m.ws.RootPath()
		if m.EditorState.Editor != nil && m.EditorState.Editor.IsOpen() {
			if fp := m.EditorState.Editor.FilePath(); fp != "" {
				dir = filepath.Dir(fp)
			}
		}
		m.startNewFileInTree(dir)
	case "file.newBuffer":
		return m.createPaneUntitled(m.Win.ActiveGroup())
	case "file.encoding":
		return m.openEncodingMenu(m.EditorState.Editor)
	case "file.language":
		return m.openFileLanguageMenu(m.EditorState.Editor)

	case "editor.privateRecovery":
		return m.OpenEditorRecoveryBrowser()

	case "file.close":
		if m.hostTabActive() {
			return m.handleAgentTabClose(m.Win.ActiveIndex())
		}
		m.closeEditorTab()

	case "file.revealInTree":
		if m.Tree != nil && m.Tree.Model != nil && m.EditorState.Editor != nil && m.EditorState.Editor.IsOpen() {
			if fp := m.EditorState.Editor.FilePath(); fp != "" {
				if tab := m.Win.TabByID(m.EditorState.ActiveTab); tab != nil {
					return m.beginUserTreeReveal(fp, m.paneOwner(tab.ID, tab.Group))
				}
			}
		}

	case "lsp.outline":
		return m.requestDocumentSymbolsCmd()
	case "lsp.definition":
		return m.requestNavigationCmd(insight.LSPNavigationDefinition)
	case "lsp.typeDefinition":
		return m.requestNavigationCmd(insight.LSPNavigationTypeDefinition)
	case "lsp.implementation":
		return m.requestNavigationCmd(insight.LSPNavigationImplementation)
	case "lsp.references":
		return m.requestNavigationCmd(insight.LSPNavigationReferences)
	case "lsp.inlayInspect":
		return m.openInlayInspectorCmd()
	case "lsp.inlayShow", "lsp.inlayRefresh":
		m.setInlayViewHidden(false)
		return m.syncInlayHints()
	case "lsp.inlayHide":
		m.setInlayViewHidden(true)

	case "agent.newSession":
		return m.launcherNewSession()

	case "search.project.open":
		m.toggleFindInFiles()

	case "search.file.open":
		_, cmd := m.toggleGoToFile()
		return cmd

	case "search.project.replace":
		m.toggleReplaceInFiles()

	case "app.toggleTheme":
		cmds = append(cmds, m.cycleNextThemePreset())

	case "app.copyLastAssistant":
		return m.copyLastChatText(false)

	case "app.quit":
		// Route through the hierarchical quit ladder so it closes the
		// active tab / shows the launcher instead of hard-exiting while
		// tabs or agents are open. Same behavior as the Ctrl+Q binding.
		_, quitCmd := m.handleQuit()
		return quitCmd
	}

	if len(cmds) > 0 {
		return tea.Batch(cmds...)
	}
	return nil
}
