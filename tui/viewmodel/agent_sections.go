package viewmodel

import (
	"fmt"
	"hash/maphash"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/internal/damagedsession"
	"crude/tui/rendering"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/ui"
	"crude/workspace"
)

// The Agents view is an accordion of two sections, as in VS Code's side bar:
// the agents open in this workspace and the saved agents that are not open.
const (
	agentSectionCurrent  = "current"
	agentSectionPrevious = "previous"
	// sidebarItemPreviousPrefix keys a saved agent that is not open by its
	// session ID.
	sidebarItemPreviousPrefix   = "session:"
	sidebarItemSavedChildPrefix = "saved-child:"
	previousAgentsEmpty         = "No previous agents yet"
	// actionShowPreviousAgents is the palette command and Ctrl+Alt+S.
	actionShowPreviousAgents ui.ActionID = "agents.previous"
)

// agentSectionState is this shell's open state of the two sections for one
// workspace attachment. Until a user agent works, Previous agents is open, so
// earlier work is one click away. The first time a user agent starts a run,
// Current agents opens and Previous agents closes, once; after that only the
// user's own toggles change them.
type agentSectionState struct {
	owner             shellport.Workspace
	generation        uint64
	current, previous bool
	engaged           bool
	expandedFamilies  map[string]bool
	treeRevision      uint64
}

// previousAgentRows caches the Previous agents rows. They are rebuilt only
// when the registry is read again, an agent opens or closes, or the minute of
// their ages changes, so the per-frame publication is a slice identity check.
type previousAgentRows struct {
	registry, foreign, open, folds uint64
	searching, nerd                bool
	minute                         int64
	items                          []ui.ListItem
}

var openSessionSeed = maphash.MakeSeed()

// syncAgentSections starts a new attachment in the automatic state and makes
// the one automatic change when a user agent first works.
func (m *App) syncAgentSections() *agentSectionState {
	state := &m.agents.accordion
	if generation := m.workspaces.switchGen.Load(); state.owner != m.ws || state.generation != generation {
		m.agents.previousRows = previousAgentRows{}
		*state = agentSectionState{owner: m.ws, generation: generation, current: true, previous: true}
	}
	if !state.engaged && m.userAgentWorking() {
		state.engaged, state.current, state.previous = true, true, false
	}
	return state
}

// userAgentWorking reports whether an agent the user runs, not the
// workspace Errand, owns an unfinished turn.
func (m *App) userAgentWorking() bool {
	manager := m.ws.AgentMgr()
	if manager == nil {
		return false
	}
	sessions := m.ws.SessionsByAgent()
	for _, root := range manager.Orchestrators() {
		if workspace.SessionIsErrand(sessions[root.ID]) {
			continue
		}
		if root.IsActive() {
			return true
		}
		if _, working := agentSubtreeSummary(root); working {
			return true
		}
	}
	return false
}

// agentSections is the Agents view's projection. It runs every frame; the
// section specs live in the App so the publication does not allocate them.
func (m *App) agentSections(items []ui.ListItem) []activitylist.Section {
	state := m.syncAgentSections()
	previous, empty := m.previousAgentItems()
	// The leading New Agent command belongs to the panel, not the live tree.
	m.agents.sectionSpecs = [3]activitylist.Section{
		{ID: sidebarItemNewAgent, Items: items[:1]},
		{ID: agentSectionCurrent, Title: "Current agents", Items: items[1:], Expanded: state.current},
		{ID: agentSectionPrevious, Title: "Previous agents", Items: previous, Expanded: state.previous, CountRoots: true, Empty: empty},
	}
	if len(items) == 1 && m.phoneChrome() {
		// A phone shows no empty section: Current agents comes back with
		// the first agent.
		m.agents.sectionSpecs[1] = m.agents.sectionSpecs[2]
		return m.agents.sectionSpecs[:2]
	}
	return m.agents.sectionSpecs[:]
}

// toggleAgentSection applies a header click or key on one section.
func (m *App) toggleAgentSection(id string) {
	m.syncAgentSections().toggleSection(id)
	m.refreshActivityList()
}

func (state *agentSectionState) toggleSection(id string) {
	switch id {
	case agentSectionCurrent:
		state.current = !state.current
	case agentSectionPrevious:
		state.previous = !state.previous
	}
}

// toggleSavedFamily keeps the default folded state without altering live
// agents' fold choices. Search reveals branches without changing either.
func (m *App) toggleSavedFamily(id string) {
	m.syncAgentSections().toggleFamily(id)
}

func (state *agentSectionState) toggleFamily(id string) {
	if state.expandedFamilies == nil {
		state.expandedFamilies = make(map[string]bool)
	}
	if state.expandedFamilies[id] {
		delete(state.expandedFamilies, id)
	} else {
		state.expandedFamilies[id] = true
	}
	state.treeRevision++
}

// showPreviousAgents opens the Agents view on Previous agents with the
// keyboard on its first row: the palette's and Ctrl+Alt+S's way back to
// earlier work.
func (m *App) showPreviousAgents() {
	if m.activity.list == nil {
		return
	}
	m.setActivity(activityAgents, true)
	m.syncAgentSections().previous = true
	m.refreshActivityList()
	m.activity.list.RevealSection(agentSectionPrevious)
	m.setFocusTree()
	if m.rootHost != nil {
		m.rootHost.Focus(activitylist.ListID)
		m.rootHost.MarkComponentPaint(m.activity.list.ID())
	}
}

// previousAgentItems lists this workspace's saved agents that are not open,
// most recently used first, and the text Previous agents shows when there are none. An
// agent that never received a prompt has nothing to reopen and is left out.
func (m *App) previousAgentItems() ([]ui.ListItem, string) {
	rows := &m.agents.previousRows
	if !m.sidebarContentVisible() {
		return rows.items, previousAgentsEmpty
	}
	return m.savedAgentRows(rows, &m.agents.accordion, m.activity.searchingAgents())
}

// savedAgentRows shares the registry and row projection, not the browsing
// cursor, filter or family folds, between the sidebar and each pane.
func (m *App) savedAgentRows(rows *previousAgentRows, state *agentSectionState, searching bool) ([]ui.ListItem, string) {
	nerd := m.rootHost.Tokens().NerdFont()
	m.refreshWorkspaceSessions(false)
	cache := &m.workspaces.sessions
	if cache.err != nil {
		return nil, "Could not load previous agents. Reopen the workspace to retry."
	}
	now := time.Now()
	open := m.ws.SessionsByID()
	signature := uint64(len(open))
	for id := range open {
		signature += maphash.String(openSessionSeed, id)
	}
	foreign := m.agents.foreign.revision
	if rows.items != nil && rows.registry == cache.revision && rows.foreign == foreign && rows.open == signature && rows.folds == state.treeRevision && rows.searching == searching && rows.nerd == nerd && rows.minute == now.Unix()/60 {
		return rows.items, previousAgentsEmpty
	}
	items := make([]ui.ListItem, 0, len(cache.sessions))
	for _, agent := range m.earlierAgents() {
		if agent.entry != nil {
			items = append(items, m.foreignSessionItem(*agent.entry, now))
		} else {
			items = state.appendPreviousFamily(items, *agent.meta, now, searching, nerd)
		}
	}
	*rows = previousAgentRows{registry: cache.revision, foreign: foreign, open: signature, folds: state.treeRevision, searching: searching, nerd: nerd, minute: now.Unix() / 60, items: items}
	return items, previousAgentsEmpty
}

// previousAgentItem is one saved agent. Its title and outcome come from the
// committed history summary. Prompts are preview and copy evidence, not titles.
func previousAgentItem(meta sessiondb.SessionMeta, now time.Time, nerd bool) ui.ListItem {
	name := agentLine(meta.AgentName.String)
	title := agentLine(meta.HistoryTitle)
	imported := agentLine(meta.ImportedFrom)
	if imported != "" && title == "" {
		// An imported session's title is its source session's title.
		title = agentLine(meta.FirstPrompt.String)
	}
	label := firstNonempty(name, title, "Untitled agent")
	suffix := title
	if label == title {
		suffix = ""
	}
	if imported != "" {
		suffix = strings.TrimSpace(suffix + " · from " + imported)
		suffix = strings.TrimPrefix(suffix, "· ")
	}
	state := savedAgentState(meta.HistoryOutcome)
	icon, tone, outcome := state.icon.ForFont(nerd), state.tone, state.word
	summary := strings.TrimSpace(rendering.SanitizeForTerminal(meta.HistorySummary))
	item := ui.ListItem{
		ID: sidebarItemPreviousPrefix + meta.ID, Label: label, LabelSuffix: suffix, Prose: true, Icon: icon, IconTone: tone,
		SearchText: strings.Join([]string{summary, meta.Model, imported, title}, " "),
	}
	lines := []string{firstNonempty(title, label)}
	if summary != "" {
		lines = append(lines, "", summary)
	}
	facts := make([]string, 0, 5)
	if outcome != "" {
		facts = append(facts, outcome)
	}
	if meta.TurnCount > 0 {
		facts = append(facts, countNoun(meta.TurnCount, "prompt"))
	}
	if count := len(meta.HistoryChildren); count > 0 {
		facts = append(facts, countNoun(count, "subagent"))
	}
	if imported != "" {
		facts = append(facts, "imported from "+imported)
	}
	if len(facts) > 0 {
		lines = append(lines, "", strings.Join(facts, " · "))
	}
	identity := []string{name, agentLine(meta.Model)}
	if meta.LastUsedAt > 0 {
		used := time.Unix(0, meta.LastUsedAt)
		item.Detail = ui.RelativeAge(used, now)
		if meta.LastUsedAt != meta.CreatedAt {
			identity = append(identity, "Last used "+used.Format("Jan 2, 2006 15:04"))
		}
	}
	if meta.CreatedAt > 0 {
		created := time.Unix(0, meta.CreatedAt)
		identity = append(identity, "Started "+created.Format("Jan 2, 2006 15:04"))
	}
	var visible []string
	for _, fact := range identity {
		if fact != "" {
			visible = append(visible, fact)
		}
	}
	if len(visible) > 0 {
		lines = append(lines, strings.Join(visible, " · "))
	}
	if prompt := promptLine(meta.FirstPrompt.String); prompt != "" {
		lines = append(lines, "", "First prompt: "+rendering.TruncateVisual(prompt, 240, "…"))
	}
	item.Tooltip = strings.Join(lines, "\n")
	if meta.Damaged {
		markDamagedSession(&item)
	}
	return item
}

// appendPreviousFamily projects only the saved registry. Opening a root moves
// its family to the live inventory; merely browsing does not hydrate any logs.
func (state *agentSectionState) appendPreviousFamily(items []ui.ListItem, meta sessiondb.SessionMeta, now time.Time, searching, nerd bool) []ui.ListItem {
	root := previousAgentItem(meta, now, nerd)
	root.Foldable = len(meta.HistoryChildren) > 0 && !searching
	root.Folded = root.Foldable && !state.expandedFamilies[root.ID]
	if count := len(meta.HistoryChildren); count > 0 {
		root.Trailing = ui.RowBadges{fmt.Sprintf("+%d", count)}
	}
	items = append(items, root)
	if root.Folded || len(meta.HistoryChildren) == 0 {
		return items
	}
	byParent := make(map[string][]sessiondb.SavedSubagent)
	for _, child := range meta.HistoryChildren {
		byParent[child.ParentID] = append(byParent[child.ParentID], child)
	}
	var appendBranch func(string, int)
	appendBranch = func(parent string, depth int) {
		children := byParent[parent]
		for i, child := range children {
			item := previousChildItem(meta.ID, child, now, nerd)
			if meta.Damaged {
				markDamagedSession(&item)
			}
			item.Depth, item.TreeLast = depth, i == len(children)-1
			item.Foldable = len(byParent[child.ID]) > 0 && !searching
			item.Folded = item.Foldable && !state.expandedFamilies[item.ID]
			items = append(items, item)
			if !item.Folded {
				appendBranch(child.ID, depth+1)
			}
		}
	}
	appendBranch("", 1)
	return items
}

func markDamagedSession(item *ui.ListItem) {
	item.Detail = "Cannot open"
	item.Tooltip = damagedsession.Err.UserText() + "\n\n" + item.Tooltip
}

// previousChildTarget belongs to the saved row. A child is not a standalone
// resumable session; the same row always opens its owning root conversation.
type previousChildTarget struct{ rootSession string }

func previousChildItem(rootSession string, child sessiondb.SavedSubagent, now time.Time, nerd bool) ui.ListItem {
	name := firstNonempty(agentLine(child.Name), "Subagent")
	state := savedSubagentState(child)
	icon, tone, outcome := state.icon.ForFont(nerd), state.tone, state.word
	item := ui.ListItem{
		ID: sidebarItemSavedChildPrefix + child.ID, Label: name, Prose: true, Icon: icon, IconTone: tone,
		Payload: previousChildTarget{rootSession: rootSession},
	}
	lines := []string{name}
	if outcome != "" {
		lines = append(lines, outcome)
	}
	if child.CreatedAt > 0 {
		created := time.Unix(0, child.CreatedAt)
		item.Detail = ui.RelativeAge(created, now)
		lines = append(lines, "Started "+created.Format("Jan 2, 2006 15:04"))
	}
	item.Tooltip = strings.Join(append(lines, "", "Open parent agent"), "\n")
	return item
}

func agentLine(text string) string {
	return strings.Join(strings.Fields(rendering.SanitizeForTerminal(text)), " ")
}

// promptLine is the start of a prompt on one line. A row shows one line, so
// only the start of a long prompt is read.
func promptLine(prompt string) string {
	const lineBytes = 512
	if len(prompt) > lineBytes {
		cut := lineBytes
		for cut > 0 && !utf8.RuneStart(prompt[cut]) {
			cut--
		}
		prompt = prompt[:cut]
	}
	return agentLine(prompt)
}

// openPreviousAgent reopens a saved agent; it moves to Current agents when
// the core has opened it.
func (m *App) openPreviousAgent(id string) tea.Cmd {
	meta, ok := m.savedSession(id)
	if !ok {
		return nil
	}
	return m.launcherResumeSession(id, &meta)
}

// previousAgentMenu is the context menu of a saved agent's row.
func (m *App) previousAgentMenu(item ui.ListItem) *ui.ContextMenuState {
	id := strings.TrimPrefix(item.ID, sidebarItemPreviousPrefix)
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	valid := func() bool { return m.ws == owner && generation == m.workspaces.switchGen.Load() }
	meta, _ := m.savedSession(id)
	name := agentLine(meta.AgentName.String)
	title := firstNonempty(agentLine(meta.HistoryTitle), item.Label)
	return &ui.ContextMenuState{
		Title: activitybar.ViewAgents.Title(item.Label, m.rootHost.Tokens().NerdFont()),
		Sections: []ui.ContextMenuSection{
			{SectionLabel: "Agent", Items: []ui.ContextMenuItem{
				{Label: "Open agent", Mark: m.menuMark(ui.AgentIcon), Action: func() {
					if valid() {
						m.runDetachedAsyncCmd(m.openPreviousAgent(id))
					}
				}},
				m.renameAgentItem(meta.ID, "", name),
				{Label: "Delete agent…", Mark: m.menuMark(ui.TrashIcon), Danger: true, Disabled: meta.ID == "", Action: func() {
					if valid() {
						m.runDetachedAsyncCmd(m.previewSessionClear(id))
					}
				}},
				{Label: "Copy title", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(title) }},
				{Label: "Copy agent name", Mark: m.menuMark(ui.CopyIcon), Disabled: name == "", Action: func() { m.copyToClipboard(name) }},
				{Label: "Copy first prompt", Mark: m.menuMark(ui.CopyIcon), Disabled: meta.FirstPrompt.String == "", Action: func() { m.copyToClipboard(meta.FirstPrompt.String) }},
			}},
			m.agentViewActions(),
		},
	}
}

func (m *App) previousChildMenu(item ui.ListItem, target previousChildTarget) *ui.ContextMenuState {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return &ui.ContextMenuState{Title: activitybar.ViewAgents.Title(item.Label, m.rootHost.Tokens().NerdFont()), Sections: []ui.ContextMenuSection{
		{SectionLabel: "Subagent", Items: []ui.ContextMenuItem{
			{Label: "Open parent agent", Mark: m.menuMark(ui.AgentIcon), Action: func() {
				if m.ws == owner && m.workspaces.switchGen.Load() == generation {
					m.runDetachedAsyncCmd(m.openPreviousAgent(target.rootSession))
				}
			}},
			m.renameAgentItem(target.rootSession, strings.TrimPrefix(item.ID, sidebarItemSavedChildPrefix), item.Label),
			{Label: "Copy agent name", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(item.Label) }},
		}},
		m.agentViewActions(),
	}}
}

// actionShortcut is the live key hint of a registered action, if any.
func (m *App) actionShortcut(id ui.ActionID) string {
	if m.actionRegistry == nil {
		return ""
	}
	return ui.FormatShortcut(m.actionRegistry.HintFor(id))
}

// agentViewActions are the Agents view's own commands, at the end of every
// menu the view opens.
func (m *App) agentViewActions() ui.ContextMenuSection {
	return ui.ContextMenuSection{SectionLabel: "Agents", Items: append(m.newAgentItems(0),
		m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: "Show previous agents", Detail: m.actionShortcut(actionShowPreviousAgents), Action: m.showPreviousAgents}),
	)}
}
