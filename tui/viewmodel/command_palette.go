package viewmodel

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessionimport"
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
	"crude/tui/screens/workspacehub"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/voicelink"
	"crude/workspace"
)

// paletteCategories orders the palette's groups. Every palette entry belongs
// to one of them; an action with another category is a registry mistake and
// is left out rather than shown under an unlabeled group.
var paletteCategories = []string{"Editor", "Session", "File", "View", "Git", "App"}

// paletteEditorCommands act on the editor of the active tab. The palette
// shows them in the Editor group only while that tab is an open editor,
// like the editor commands of other IDEs.
var paletteEditorCommands = []string{
	"file.save", "edit.find", "edit.replace", "edit.gotoLine", "edit.format", "edit.formatProject",
	"lsp.definition", "lsp.typeDefinition", "lsp.implementation", "lsp.references", "lsp.codeActions",
	"ai.ask", "ai.suggest", "plan.addComment", "plan.nextComment", "plan.previousComment", "edit.blame", "edit.actions",
}

// paletteRecentCategory heads the commands this window ran last.
const paletteRecentCategory = "Recently used"

// paletteOrder is the deliberate order within each group: the commands used
// most come first. Every palette command is listed.
var paletteOrder = append(slices.Clone(paletteEditorCommands),
	// Session
	"agent.newSession", "agent.newIncognito", "agent.newWith", "agent.options", "agent.restore",
	"file.attach", "agents.previous", "app.copyLastAssistant", "prompt.history",
	"voice.talk", "voice.choose", "voice.dictate", "voice.read", "voice.stop", "voice.settings",
	"memory.browse", "board.browse", "plan.review", "plan.send", "plan.implement", "plan.evidence",
	"capabilities.pick", "capabilities.pick.mcp",
	// File
	"pane.open-file", "search.file.open", "search.project.open", "search.project.replace", "lsp.outline", "file.newBuffer",
	"file.new", "file.close", "file.revealInTree", "file.language", "file.encoding", "history.open",
	"history.snapshot", "editor.privateRecovery",
	// View
	"view.toggle.sidebar", detailsCommand, "terminal.toggle", "terminal.new", "terminal.picker", "terminal.menu", "view.jobs",
	"view.activity.workspaces", "chat.compact", "chat.full", "lsp.problems", "status.overview", "workspace.cost", "workspace.storage", "performance.open", "markdown.preview",
	"markdown.split", "markdown.source", "lsp.inlayShow", "lsp.inlayHide", "lsp.inlayRefresh", "notifications.test",
	// Git
	"view.activity.git", "git.review", "git.history", "git.conflicts", "git.lfs.install", "git.lfs.pull",
	// App
	"settings.open", "settings.workspace", "settings.accounts", "settings.skills", "settings.mcp", "app.toggleTheme", "settings.proxy", "settings.languageServers", "lsp.restart", "remote.connect", "remote.switch",
	"remote.add", "remote.pair", "remote.health", "update.check", "update.restart", "app.reportBug", "diagnostics.report", "app.quit",
)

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
// anywhere, with the live shortcut that also runs them, and the Editor group
// of the active editor. Other surface-bound actions (DisplayOnly hints,
// Contextual or FocusContext actions) stay with their surface's keys and menus.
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
		category := a.Category
		switch {
		case slices.Contains(paletteEditorCommands, string(a.ID)):
			category = "Editor"
		case a.ID == "palette.open" || a.DisplayOnly || a.Contextual || a.FocusContext != "":
			continue
		}
		if _, ok := order[category]; !ok {
			continue
		}
		entries = append(entries, cmdEntry{
			ID:       string(a.ID),
			Label:    a.Label,
			Shortcut: ui.FormatShortcut(registry.HintFor(a.ID)),
			Category: category,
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
	if slices.Contains(paletteEditorCommands, id) {
		return m.paletteEditorCommandAvailable(id)
	}
	switch id {
	case "file.attach", "capabilities.pick", "capabilities.pick.mcp":
		// These act on the selected agent's next prompt or session.
		return m.promptAgentShown()
	case shellheader.AgentAction:
		return m.activeAgentTabID() != "" && m.promptAgentShown()
	case "agent.newIncognito":
		_, ok := m.ws.(shellport.IncognitoSessions)
		return ok
	case "agent.restore":
		return m.hasRestorableAgents()
	case "agents.previous", "search.file.open", "search.project.open", "search.project.replace", "settings.workspace":
		return m.workspaceFolderOpen()
	case "file.new":
		return m.workspaceFolderOpen() && m.Tree != nil && m.Tree.Model != nil
	case "remote.connect":
		return !m.connectionHealth().remote
	case "remote.switch":
		return m.connectionHealth().remote
	case "lsp.restart":
		return m.ws.LSPMgr() != nil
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
	case "chat.compact", "chat.full":
		return m.chatBrief() == (id == "chat.full")
	case "git.review", "git.history", "git.lfs.install", "git.lfs.pull":
		return m.git.panel != nil && m.git.panel.Snapshot().RepositoryRoot != ""
	case "git.conflicts":
		return m.git.panel != nil && len(m.git.panel.Snapshot().ConflictedPaths()) > 0
	case "view.jobs":
		return m.sessions.projections != nil && m.sessions.projections.jobs.VisibleCount() > 0
	case "view.activity.git":
		return m.git.panel != nil
	case "terminal.menu":
		return m.currentTerminalID() != ""
	case "app.copyLastAssistant":
		return m.promptAgentShown() && m.activeMsgList() != nil
	case "voice.choose":
		return len(m.ws.AgentMgr().AllNodes()) > 0
	case "voice.talk":
		return m.voice.activity == voicelink.ActivityConverse || m.activeAgentTabID() != ""
	case "voice.dictate":
		return m.activeAgentTabID() != ""
	case "voice.read":
		return m.voice.activity == voicelink.ActivitySpeak || m.promptAgentShown() && m.activeMsgList() != nil
	case "voice.stop":
		return m.voice.running()
	case "prompt.history":
		return m.composer.history != nil && m.activeAgentTabID() != ""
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

// paletteEditor is the editor of the active tab: Editor commands act on
// what the user sees, never on an editor behind another tab.
func (m *App) paletteEditor() *editor.Editor {
	if m.EditorState == nil || m.EditorState.Editor == nil || !m.EditorState.Editor.IsOpen() || m.Win == nil {
		return nil
	}
	if tab := m.Win.ActiveTab(); tab == nil || tab.ID != m.EditorState.ActiveTab {
		return nil
	}
	return m.EditorState.Editor
}

// paletteEditorCommandAvailable keeps only the editor commands that can act
// on the active editor.
func (m *App) paletteEditorCommandAvailable(id string) bool {
	if m.activeLargeView() != nil {
		return id == "edit.gotoLine"
	}
	ed := m.paletteEditor()
	if ed == nil {
		return false
	}
	switch id {
	case "edit.blame":
		return m.editorHasGit(ed)
	case "edit.find", "edit.gotoLine", "edit.actions":
		return true
	case "edit.formatProject":
		return !ed.ReadOnly() && m.workspaceFolderOpen()
	case "lsp.definition", "lsp.typeDefinition", "lsp.implementation", "lsp.references", "lsp.codeActions":
		service := m.ws.LSPMgr()
		if ed.FilePath() == "" || service == nil {
			return false
		}
		connected, status, _ := service.Status()
		return connected && status == editor.LSPConnected
	case "plan.addComment", "plan.nextComment", "plan.previousComment":
		_, ok := m.planDocumentOf(ed)
		return ok
	}
	return !ed.ReadOnly()
}

// promptAgentShown reports a selected agent that is not minimized and whose
// session is the active one: the agent whose prompt Attach File writes. The
// launcher and a window of minimized agents have none.
func (m *App) promptAgentShown() bool {
	id := m.AgentView.ActiveID()
	return id != "" && m.ActiveSession != nil && !m.AgentView.IsHidden(id) && m.ws.SessionForAgent(id) == m.ActiveSession
}

// workspaceFolderOpen reports a workspace folder: project search, Go to File
// and workspace settings need one; a single open file is not enough.
func (m *App) workspaceFolderOpen() bool {
	root := m.ws.RootPath()
	return root != "" && root != "." && !m.fileOnly()
}

// hasRestorableAgents reads only the retained lists; it never reloads them.
func (m *App) hasRestorableAgents() bool {
	if manager := m.ws.AgentMgr(); manager != nil {
		sessions := m.ws.SessionsByAgent()
		for _, root := range manager.Orchestrators() {
			if !workspace.SessionIsErrand(sessions[root.ID]) && m.AgentView.IsMinimized(root) {
				return true
			}
		}
	}
	open := m.ws.SessionsByID()
	for _, meta := range m.workspaces.sessions.sessions {
		if open[meta.ID] == nil && (meta.TurnCount > 0 || meta.MessageCount > 0) {
			return true
		}
	}
	return m.agents.foreign.owner == m.ws && slices.ContainsFunc(m.agents.foreign.entries, func(entry sessionimport.Entry) bool { return entry.Imported == "" })
}

type commandPaletteModel struct {
	th       *theme.Theme
	items    []cmdEntry
	filtered []cmdEntry
	// recent lists the commands this window ran last, newest first.
	recent            []string
	filterEd          *ui.TextEdit // shared rune-safe filter engine
	idx               int
	callback          func(cmdID string) tea.Cmd
	width             int
	height            int
	searchPlaceholder string
	phone             bool // shown as a phone sheet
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
					matches = append(matches, ranked{item, f.CasePenalty(item.Label, item.Category)})
				}
				continue
			}
			if score, ok := paletteMatch(item, query); ok {
				matches = append(matches, ranked{item, score*2 + f.CasePenalty(item.Label, item.Category)})
			}
		}
		// Equal matches put the commands used last first.
		sort.SliceStable(matches, func(i, j int) bool {
			if matches[i].score != matches[j].score {
				return matches[i].score < matches[j].score
			}
			return m.recentRank(matches[i].entry.ID) < m.recentRank(matches[j].entry.ID)
		})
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

// recentRank is the position of a command among the recent ones; others
// follow them.
func (m *commandPaletteModel) recentRank(id string) int {
	if i := slices.Index(m.recent, id); i >= 0 {
		return i
	}
	return len(m.recent)
}

// listItems groups the empty-query list under category headers, after the
// commands used last; a filtered list is one ranked run with no headers, so
// the best match is always first.
func (m *commandPaletteModel) listItems() []ui.ListItem {
	if len(m.filtered) == 0 && len(m.items) > 0 {
		return []ui.ListItem{{Label: "No command matches. Try another word.", Disabled: true}}
	}
	items := make([]ui.ListItem, 0, len(m.filtered)+2*len(paletteCategories)+2)
	grouped := strings.TrimSpace(m.filterText()) == ""
	row := func(entry cmdEntry) ui.ListItem {
		item := ui.ListItem{ID: entry.ID, Label: entry.Label, Detail: entry.Shortcut, Icon: entry.Icon, Payload: entry}
		if m.phone {
			item.Detail = "" // a finger has no keyboard to press it with
		}
		return item
	}
	var recent []string
	if grouped {
		for _, id := range m.recent {
			if i := slices.IndexFunc(m.filtered, func(e cmdEntry) bool { return e.ID == id }); i >= 0 {
				if len(recent) == 0 {
					items = append(items, ui.ListItem{Header: true, Label: paletteRecentCategory})
				}
				recent = append(recent, id)
				items = append(items, row(m.filtered[i]))
			}
		}
	}
	current := ""
	for _, entry := range m.filtered {
		if slices.Contains(recent, entry.ID) {
			continue
		}
		if grouped && entry.Category != current {
			if (current != "" || len(recent) > 0) && !m.phone { // a phone's titles separate
				items = append(items, ui.ListItem{Separator: true, Label: "─"})
			}
			items = append(items, ui.ListItem{Header: true, Label: entry.Category})
			current = entry.Category
		}
		items = append(items, row(entry))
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
		m.palette.remember(cmdID)
		return m.executePaletteCommand(cmdID)
	}, m.actionRegistry)
	for i, entry := range model.items {
		if entry.ID == "edit.blame" {
			if ed := m.paletteEditor(); ed != nil && ed.BlameShown() {
				model.items[i].Label = "Hide Git Blame"
			}
		}
		if entry.ID == "voice.talk" {
			if node := m.ws.AgentMgr().Node(m.activeAgentTabID()); node != nil {
				model.items[i].Label = "Talk with " + m.agentName(node)
			}
			if m.voice.activity == voicelink.ActivityConverse {
				if m.voice.manual {
					model.items[i].Label = "End Voice Turn"
				} else {
					model.items[i].Label = "End Conversation"
				}
			}
		}
	}
	model.recent = slices.Clone(m.palette.recent)
	model.showIn(panelchrome.NerdFont(m.Theme), m.paletteCommandAvailable)

	return m.openCommandPicker(model, "Command Palette")
}

// paletteChromeRows are the rows of the palette that are not commands: its two
// edges, the query, the line below it and a blank row before the lower edge.
const paletteChromeRows = 5

func (m *App) openCommandPicker(model *commandPaletteModel, title string) (tea.Model, tea.Cmd) {
	// Labels and shortcuts are short; half the screen, clamped to [52, 72].
	palW := min(min(max(m.width/2, 52), 72), m.width-4)

	// Height scales with the command count; chrome eats 4 rows (title,
	// search, divider and a breath of margin).
	palH := max(min(min(max(12+len(model.items), 16), 28), m.height-6), 6)
	model.width = palW
	model.height = palH
	model.phone = m.phoneChrome()

	frame := ui.BuildCommandPaletteFrame(m.Theme, ui.CommandPaletteSpec{
		Title:             title,
		SearchPlaceholder: model.searchPlaceholder,
		Items:             model.listItems(),
		Selected:          0,
		Width:             palW,
		Height:            palH,
		Phone:             model.phone,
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
		m.palette.model = nil
	})

	m.palette.model = model
	return m, nil
}

// refreshCommandPaletteFrame repaints the existing command-palette frame.
// Filtering updates List items at the mutation site; navigation must not call
// SetItems here because that resets selection to the first selectable row.
func (m *App) refreshCommandPaletteFrame() {
	if m.windowManager == nil || m.palette.model == nil {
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
	if m.palette.model == nil {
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
		cb := m.palette.model.callback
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
	model := m.palette.model
	deliver := func(content string) tea.Cmd {
		if m.palette.model != model {
			return nil
		}
		_, cmd := m.handleCommandPaletteInput(tea.PasteMsg{Content: content})
		return cmd
	}
	changed, cmd := m.routeOverlayText(fw, search, msg, deliver)
	if changed {
		model.applyFilter()
		items := model.listItems()
		list.SetItems(items)
		if !model.phone {
			// The top stays; a short result has no empty window below it.
			fw.SetSize(model.width, min(model.height, len(items)+paletteChromeRows))
		}
	}
	return changed, cmd
}

// syncPaletteModelFromList updates m.idx from the List selection.
func (m *App) syncPaletteModelFromList(list *ui.List) {
	if list == nil || m.palette.model == nil {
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
			m.palette.model.idx = count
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
	m.logAction("palette", cmdID)
	if slices.Contains(paletteEditorCommands, cmdID) {
		if cmdID == "edit.gotoLine" && m.activeLargeView() != nil {
			m.openGoToLine()
			return nil
		}
		// The palette closed over the same editor; it acts like the key.
		if m.paletteEditor() == nil {
			return nil
		}
		cmd, _ := m.runEditorContextAction(ui.ActionID(cmdID))
		return cmd
	}
	if cmd, handled := m.handleMainPaneCommand(cmdID); handled {
		return cmd
	}
	if m.handleMarkdownCommand(cmdID) {
		return nil
	}
	var cmds []tea.Cmd

	switch cmdID {
	case shellheader.AgentAction:
		return m.openAgentSelector(shellheader.ActionMsg{Action: shellheader.AgentAction, TargetID: "agent:" + m.activeAgentTabID()})
	case "view.jobs":
		return m.showWorkspacePage(workspacehub.TabJobs)
	case "workspace.cost":
		return m.showWorkspacePage(workspacehub.TabOverview)
	case "workspace.storage":
		return m.showWorkspacePage(workspacehub.TabStorage)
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
	case "remote.add", "remote.pair":
		page := remotePageAdd
		if cmdID == "remote.pair" {
			page = remotePagePair
		}
		cmd := m.OpenRemotes()
		m.openRemotePage(page)
		return cmd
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
	case "settings.accounts":
		m.openApplicationAccounts()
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
	case "settings.proxy":
		scope := setting.ScopeApplication
		if m.workspaceFolderOpen() {
			scope = setting.ScopeWorkspace
		}
		m.openSettingsAt(scope, settingsui.PageProxy, "")
	case "settings.languageServers":
		m.openSettingsAt(setting.ScopeWorkspace, settingsui.PageLanguageTools, "")
	case "lsp.problems":
		m.toggleWorkspacePanel(termdock.PanelProblems)

	case string(actionShowPreviousAgents):
		m.showChats()

	case "memory.browse":
		_, command := m.toggleMemoryBrowser()
		return command

	case "performance.open":
		return m.togglePerformancePanel()

	case "prompt.history":
		return m.openPromptHistory()
	case "history.open":
		return m.openLocalHistory()
	case "notifications.test":
		m.testDesktopNotification()
	case "update.check":
		return m.runUpdateAction(coreprotocol.UpdateCheckMethod)
	case "update.restart":
		return m.runUpdateAction(coreprotocol.UpdateRestartMethod)
	case "app.reportBug":
		m.openBugReport(bugReportDraft{})
	case "diagnostics.report":
		return m.saveDiagnosticsReport()
	case "history.snapshot":
		return m.captureHistoryCmd()

	case detailsCommand:
		return m.toggleDetails(true)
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
	case "git.conflicts":
		return m.openGitMergeDialog()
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

	case "lsp.outline", "lsp.inlayInspect", "lsp.inlayShow", "lsp.inlayRefresh":
		if m.paletteEditor() != nil {
			cmd, _ := m.runEditorContextAction(ui.ActionID(cmdID))
			return cmd
		}
	case "lsp.inlayHide":
		m.setInlayViewHidden(true)

	case "agent.newSession":
		return m.launcherNewSession()
	case "agent.newIncognito":
		return m.startNewAgent(newAgentRequest{incognito: true})
	case "agent.newWith":
		return m.openAgentChoice(m.newAgentWithMenu(0))
	case "agent.restore":
		if m.emptyPaneActive() {
			m.openRestoreAgentForGroup(m.Win.ActiveGroup())
			return nil
		}
		return m.openAgentChoice(m.restoreAgentMenu(0))

	case "search.project.open":
		m.toggleFindInFiles()

	case "search.file.open":
		_, cmd := m.toggleGoToFile()
		return cmd

	case "search.project.replace":
		m.toggleReplaceInFiles()

	case "app.toggleTheme":
		cmds = append(cmds, m.cycleNextThemePreset())

	case "chat.compact", "chat.full":
		return m.setChatBrief(cmdID == "chat.compact")

	case "app.copyLastAssistant":
		return m.copyLastChatText(false)

	case "voice.choose":
		return m.chooseVoiceAgent()
	case "voice.settings":
		m.openSettingsAt(setting.ScopeApplication, settingsui.PageVoice, "")
		return nil
	case "voice.talk":
		return m.toggleVoiceTalk()
	case "voice.dictate":
		return m.toggleVoiceDictation()
	case "voice.read":
		return m.toggleReadReply()
	case "voice.stop":
		m.stopVoice()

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

// chooseVoiceAgent uses the same searchable, touch-aware picker as other
// commands. The ID, not the label or focused pane, owns the conversation.
func (m *App) chooseVoiceAgent() tea.Cmd {
	generation := m.workspaces.switchGen.Load()
	model := newCommandPaletteModel(m.Theme, func(id string) tea.Cmd {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		node := m.ws.AgentMgr().Node(id)
		if generation != m.workspaces.switchGen.Load() || node == nil || node.State == nil || (!node.IsOrchestrator() && !node.IsActive()) {
			m.Feedback.NotifyInfo("The agent is no longer available. Choose another agent.")
			return nil
		}
		m.restoreAgent(id)
		if m.activeAgentTabID() != id {
			return nil
		}
		return m.startVoice(voicelink.ActivityConverse, id, voicelink.Start{})
	}, m.actionRegistry)
	model.items = nil
	for _, node := range m.ws.AgentMgr().AllNodes() {
		if node.State == nil || (!node.IsOrchestrator() && !node.IsActive()) {
			continue
		}
		label := m.agentName(node)
		if node.Parent != nil {
			label += " · " + m.agentName(node.Parent)
		}
		model.items = append(model.items, cmdEntry{ID: node.ID, Label: label, Shortcut: m.agentStatus(node.ID)})
	}
	model.searchPlaceholder = "Find an agent"
	model.applyFilter()
	_, cmd := m.openCommandPicker(model, "Talk with an agent")
	return cmd
}
