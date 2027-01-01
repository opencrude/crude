package viewmodel

import (
	"fmt"
	"hash/maphash"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/agent/sessionimport"
	"crude/internal/damagedsession"
	"crude/tui/rendering"
	"crude/tui/screens/activitylist"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/agentstate"
)

// Chats is one list of every conversation of the workspace: the ones that are
// open, the ones that Crude saved, and the ones that another agent program
// keeps for this folder. A row has the logo of its model and a short title, and
// a mark only while something works, waits or is new. What works or waits comes
// first; the others follow in the order of their last use.

const (
	// sidebarItemPreviousPrefix keys a saved chat that is not open by its
	// session ID.
	sidebarItemPreviousPrefix   = "session:"
	sidebarItemSavedChildPrefix = "saved-child:"
	// actionShowPreviousAgents is the palette command and Ctrl+Alt+S.
	actionShowPreviousAgents ui.ActionID = "agents.previous"

	newChatTitle       = "New chat"
	incognitoChatTitle = "Incognito chat"
	unreadMark         = "●"
)

// chatRow is one chat with the agents that it shows below it.
type chatRow struct {
	rows   []ui.ListItem
	used   time.Time
	now    bool // it works or waits for the person
	rank   int  // among those
	pinned bool // it stays at the top
}

// chatRowsCache keeps the rows of one list. The saved ones are built again only
// when the registry was read again, a chat opened or closed, or the minute of
// their ages changed; the live ones are compared.
type chatRowsCache struct {
	registry, foreign, open, folds uint64
	searching                      bool
	tokens                         *ui.TokenSet
	minute                         int64
	saved, live                    []chatRow
	items                          []ui.ListItem
}

var openSessionSeed = maphash.MakeSeed()

// chatRows are the chats in groups: the pinned ones, what goes on now, then by
// the day of the last use. A search has every branch.
func (m *App) chatRows(cache *chatRowsCache, searching bool) []ui.ListItem {
	now := time.Now()
	fresh := m.readSavedChats(cache, searching, now)
	live := m.liveChats(searching)
	if !fresh && slices.EqualFunc(live, cache.live, sameChat) && cache.items != nil {
		return cache.items
	}
	cache.live = live
	cache.items = groupChats(sortedChats(cache), now)
	return cache.items
}

func sameChat(a, b chatRow) bool {
	return a.now == b.now && a.pinned == b.pinned && a.rank == b.rank && a.used.Equal(b.used) && activitylist.SameRows(a.rows, b.rows)
}

// sortedChats puts the pinned chats first, then what works or waits, then the
// rest by last use. A pinned chat keeps its place while it works.
func sortedChats(cache *chatRowsCache) []chatRow {
	chats := make([]chatRow, 0, len(cache.live)+len(cache.saved))
	chats = append(append(chats, cache.live...), cache.saved...)
	slices.SortStableFunc(chats, func(a, b chatRow) int {
		switch {
		case a.pinned != b.pinned:
			if a.pinned {
				return -1
			}
			return 1
		case a.pinned:
		case a.now != b.now:
			if a.now {
				return -1
			}
			return 1
		case a.now && a.rank != b.rank:
			return a.rank - b.rank
		}
		return b.used.Compare(a.used)
	})
	return chats
}

// chatGroup is the title over chats of one time.
func chatGroup(chat chatRow, now time.Time) string {
	switch {
	case chat.pinned:
		return "Pinned"
	case chat.now:
		return "Active"
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch {
	case !chat.used.Before(midnight):
		return "Today"
	case !chat.used.Before(midnight.AddDate(0, 0, -1)):
		return "Yesterday"
	case !chat.used.Before(midnight.AddDate(0, 0, -7)):
		return "Last 7 days"
	case !chat.used.Before(midnight.AddDate(0, 0, -30)):
		return "Last 30 days"
	}
	return "Older"
}

func groupChats(chats []chatRow, now time.Time) []ui.ListItem {
	items := make([]ui.ListItem, 0, len(chats)+12)
	title := ""
	for _, chat := range chats {
		if group := chatGroup(chat, now); group != title {
			if title = group; len(items) > 0 {
				items = append(items, ui.ListItem{Spacer: true})
			}
			items = append(items, ui.ListItem{ID: "group:" + title, Label: title, Header: true})
		}
		items = append(items, chat.rows...)
	}
	return items
}

// liveChats are the open chats, each with its agents.
func (m *App) liveChats(searching bool) []chatRow {
	manager := m.ws.AgentMgr()
	if manager == nil {
		return nil
	}
	m.refreshWorkspaceSessions(false)
	sessions := m.ws.SessionsByAgent()
	var chats []chatRow
	for _, root := range manager.Orchestrators() {
		session := sessions[root.ID]
		if root == nil || workspace.SessionIsErrand(session) || m.agents.closing[root.ID] != nil {
			continue
		}
		chat := chatRow{used: time.Now().Truncate(24 * time.Hour)}
		if session != nil {
			if meta, ok := m.savedSession(session.SessionID); ok {
				chat.used, chat.pinned = time.Unix(0, max(meta.LastUsedAt, meta.CreatedAt)), meta.Pinned
			}
		}
		state := m.liveAgentState(root)
		if below, ok := m.urgentDescendantState(root); ok && below.rank < state.rank {
			state = below
		}
		chat.rank = state.rank
		chat.now = !state.idle && state.rank <= agentRankBackground && state.word != stateFailed
		chat.rows = m.appendLiveAgent(nil, root, 0, true, searching, chat.used)
		chats = append(chats, chat)
	}
	return chats
}

// appendLiveAgent adds an agent of an open chat and the agents that it started.
func (m *App) appendLiveAgent(items []ui.ListItem, n *agentstate.Node, depth int, last, searching bool, used time.Time) []ui.ListItem {
	if n == nil {
		return items
	}
	state := m.liveAgentState(n)
	foldable := len(n.Children) > 0 && !searching
	count, working := 0, false
	folded := false
	if foldable {
		count, working = agentSubtreeSummary(n)
		folded = m.agents.branchFolded(n.ID, working)
	}
	// A closed branch shows its most urgent agent when that one needs more
	// attention than the agent itself.
	if folded {
		if below, ok := m.urgentDescendantState(n); ok && below.rank < state.rank {
			state = below
		}
	}
	name := m.agentName(n)
	item := ui.ListItem{
		ID: "agent:" + n.ID, Label: m.chatLabel(n), Prose: true, Icon: m.chatIcon(n), Depth: depth, TreeLast: last,
		Foldable: foldable, Folded: folded, Active: n.ID == m.AgentView.ActiveID(),
		SearchText: n.Model, SearchName: name,
	}
	if session := m.ws.SessionForAgent(n.ID); depth == 0 && session != nil {
		if meta, ok := m.savedSession(session.SessionID); ok && meta.ImportedFrom != "" {
			item.Icon = m.rootHost.Tokens().AwayIcon(item.Icon)
		}
	}
	m.markState(&item, state, m.agents.unread[n.ID], m.chatKindIcon(n.ID))
	if folded {
		item.Trailing = ui.RowBadges{fmt.Sprintf("%d", count)}
	}
	facts := []string{capitalizeFirst(state.word)}
	if name != item.Label {
		facts = append(facts, name)
	}
	facts = append(facts, n.Model)
	if depth == 0 && state.idle {
		facts = append(facts, usedAgo(used, time.Now()))
	}
	switch {
	case m.drivenAgent(n.ID):
		facts = append(facts, "Driven by an app over MCP")
	case m.AgentView.IsMinimized(n):
		facts = append(facts, "Tab closed")
	}
	item.Tooltip = chatTooltip(item.Label, facts...)
	items = append(items, item)
	if folded {
		return items
	}
	children := m.byUrgency(n.Children)
	for i, child := range children {
		items = m.appendLiveAgent(items, child, depth+1, i == len(children)-1, searching, used)
	}
	return items
}

// markState puts the state of a chat at the end of its row. One that rests has
// no mark; one with an answer that nobody saw yet has a dot.
func (m *App) markState(item *ui.ListItem, state agentState, unread bool, kind ui.ActionIcon) {
	nerd := m.rootHost.Tokens().NerdFont()
	switch {
	case !state.idle && state.rank == agentRankWorking:
		item.Detail, item.DetailTone, item.Busy = ui.ActivityArc(0), agentProgressTone, true
	case !state.idle && state.rank < agentRankWorking || state.rank == agentRankBackground:
		item.Detail, item.DetailTone = state.icon.ForFont(nerd), state.tone
	case unread:
		item.Detail, item.DetailTone = unreadMark, ui.ColorAccent2
	case kind != (ui.ActionIcon{}):
		item.Detail, item.DetailTone = kind.ForFont(nerd), agentQuietTone
	}
}

// chatTooltip is one or two lines: the whole title, and who works there. The
// panel at the right has the details.
func chatTooltip(title string, facts ...string) string {
	facts = slices.DeleteFunc(facts, func(fact string) bool { return fact == "" })
	if len(facts) == 0 {
		return title
	}
	return title + "\n" + strings.Join(facts, " · ")
}

func usedAgo(used, now time.Time) string {
	if used.IsZero() {
		return ""
	}
	age := ui.RelativeAge(used, now)
	if age == "now" {
		return "just now"
	}
	if strings.HasSuffix(age, "m") || strings.HasSuffix(age, "h") || strings.HasSuffix(age, "d") {
		return age + " ago"
	}
	return age
}

// chatLabel is the title of an open chat, or the name of an agent in it.
func (m *App) chatLabel(node *agentstate.Node) string {
	if node == nil || !node.IsOrchestrator() {
		return firstNonempty(m.agentName(node), "Subagent")
	}
	session := m.ws.SessionsByAgent()[node.ID]
	switch {
	case workspace.SessionIsErrand(session):
		return setting.ErrandName
	case m.incognitoAgent(node.ID):
		return incognitoChatTitle
	}
	if session != nil {
		if meta, ok := m.savedSession(session.SessionID); ok {
			if title := chatTitle(meta); title != "" {
				return title
			}
		}
	}
	if node.State != nil {
		if title := taskTitle(node.State.Messages.Brief()); title != "" {
			return title
		}
	}
	return newChatTitle
}

// chatTitle is the name that a person gave to a chat, or else its subject, or
// else the task that it began with. The name that Crude gives to an agent is
// not a title.
func chatTitle(meta sessiondb.SessionMeta) string {
	if name := agentLine(meta.AgentName.String); name != "" && meta.NameChosen {
		return name
	}
	return firstNonempty(agentLine(meta.HistoryTitle), taskTitle(meta.FirstPrompt.String))
}

// taskTitle is the first sentence of a task.
func taskTitle(prompt string) string {
	line := promptLine(prompt)
	for _, end := range []string{". ", "? ", "! ", ": "} {
		if first, _, more := strings.Cut(line, end); more && rendering.VisibleWidth(first) >= 12 {
			line = first
		}
	}
	return strings.TrimRight(rendering.TruncateVisual(line, 80, "…"), " .:")
}

// chatKindIcon marks a chat that differs from the others: nothing saves it, or
// another app drives it. The mark stands beside the logo while nothing else does.
func (m *App) chatKindIcon(id string) ui.ActionIcon {
	switch {
	case m.incognitoAgent(id):
		return ui.IncognitoIcon
	case m.drivenAgent(id):
		return ui.DrivenIcon
	}
	return ui.ActionIcon{}
}

// chatIcon is the logo of the program or of the model that an agent works with.
func (m *App) chatIcon(node *agentstate.Node) string {
	account, model := "", node.Model
	if session := m.ws.SessionForAgent(node.ID); session != nil && session.Settings != nil && node.IsOrchestrator() {
		account = session.Settings.Effective.AccountID
	}
	return m.modelIcon(account, model)
}

// modelIcon is the logo of an agent program, or else of the maker of a model,
// or else of the service of the account; without a logo it is the robot.
func (m *App) modelIcon(account, model string) string {
	tokens := m.rootHost.Tokens()
	service := ""
	for _, agent := range m.activity.agents.accounts {
		if agent.ID == account {
			if service = tokens.AgentLogo(agent.Provider); agent.Program && service != "" {
				return service
			}
			break
		}
	}
	return firstNonempty(tokens.ModelLogo(model), service, ui.AgentIcon.ForFont(tokens.NerdFont()))
}

// readSavedChats builds the rows of the chats that are not open. It reports
// whether they changed.
func (m *App) readSavedChats(cache *chatRowsCache, searching bool, now time.Time) bool {
	tokens := m.rootHost.Tokens()
	m.refreshWorkspaceSessions(false)
	registry := &m.workspaces.sessions
	open := m.ws.SessionsByID()
	signature := uint64(len(open))
	for id := range open {
		signature += maphash.String(openSessionSeed, id)
	}
	foreign := m.agents.foreign.revision
	if cache.items != nil && cache.registry == registry.revision && cache.foreign == foreign && cache.open == signature && cache.folds == m.agents.familyRevision &&
		cache.searching == searching && cache.tokens == tokens && cache.minute == now.Unix()/60 {
		return false
	}
	*cache = chatRowsCache{registry: registry.revision, foreign: foreign, open: signature, folds: m.agents.familyRevision, searching: searching, tokens: tokens, minute: now.Unix() / 60}
	for _, chat := range m.earlierAgents() {
		row := chatRow{used: chat.used()}
		if chat.entry != nil {
			row.rows = m.foreignRows(chat, now, searching)
		} else {
			row.rows, row.pinned = m.savedChatRows(*chat.meta, now, searching), chat.meta.Pinned
		}
		cache.saved = append(cache.saved, row)
	}
	return true
}

// savedChatItem is the row of a chat that is not open.
func (m *App) savedChatItem(meta sessiondb.SessionMeta, now time.Time) ui.ListItem {
	name, imported := agentLine(meta.AgentName.String), agentLine(meta.ImportedFrom)
	title := firstNonempty(chatTitle(meta), newChatTitle)
	item := ui.ListItem{
		ID: sidebarItemPreviousPrefix + meta.ID, Label: title, Prose: true, Icon: m.modelIcon(meta.AccountID, meta.Model),
		SearchName: name,
		SearchText: strings.Join([]string{strings.TrimSpace(rendering.SanitizeForTerminal(meta.HistorySummary)), meta.Model, imported}, " "),
	}
	outcome := ""
	if state := savedAgentState(meta.HistoryOutcome); state.tone != agentFinishedTone {
		outcome = state.word
	}
	if imported != "" {
		imported = "From " + imported
		item.Icon = m.rootHost.Tokens().AwayIcon(item.Icon)
	}
	if name == title {
		name = ""
	}
	item.Tooltip = chatTooltip(title, outcome, name, agentLine(meta.Model), imported, usedAgo(time.Unix(0, max(meta.LastUsedAt, meta.CreatedAt)), now))
	if meta.Damaged {
		m.markDamagedChat(&item)
	}
	return item
}

func (m *App) markDamagedChat(item *ui.ListItem) {
	item.Detail, item.DetailTone = ui.WarningIcon.ForFont(m.rootHost.Tokens().NerdFont()), ui.ColorError
	item.Tooltip = item.Label + "\n" + damagedsession.Err.UserText()
}

// savedChatRows is a saved chat with the agents that worked in it, as the
// registry knows them. Browsing reads no log.
func (m *App) savedChatRows(meta sessiondb.SessionMeta, now time.Time, searching bool) []ui.ListItem {
	root := m.savedChatItem(meta, now)
	root.Foldable = len(meta.HistoryChildren) > 0 && !searching
	root.Folded = root.Foldable && !m.agents.openFamilies[root.ID]
	if root.Folded {
		root.Trailing = ui.RowBadges{fmt.Sprintf("%d", len(meta.HistoryChildren))}
	}
	items := []ui.ListItem{root}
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
			item := m.savedAgentItem(meta.ID, child, now)
			if meta.Damaged {
				m.markDamagedChat(&item)
			}
			item.Depth, item.TreeLast = depth, i == len(children)-1
			item.Foldable = len(byParent[child.ID]) > 0 && !searching
			item.Folded = item.Foldable && !m.agents.openFamilies[item.ID]
			items = append(items, item)
			if !item.Folded {
				appendBranch(child.ID, depth+1)
			}
		}
	}
	appendBranch("", 1)
	return items
}

// previousChildTarget belongs to the saved row. An agent of a saved chat is not
// a chat of its own; the row always opens the chat that it worked in.
type previousChildTarget struct{ rootSession string }

func (m *App) savedAgentItem(rootSession string, child sessiondb.SavedSubagent, now time.Time) ui.ListItem {
	name := firstNonempty(agentLine(child.Name), "Subagent")
	state := savedSubagentState(child)
	item := ui.ListItem{
		ID: sidebarItemSavedChildPrefix + child.ID, Label: name, Prose: true, Icon: ui.AgentIcon.ForFont(m.rootHost.Tokens().NerdFont()),
		Payload: previousChildTarget{rootSession: rootSession},
	}
	if state.tone == agentProblemTone {
		item.Detail, item.DetailTone = state.icon.ForFont(m.rootHost.Tokens().NerdFont()), state.tone
	}
	started := ""
	if child.CreatedAt > 0 {
		started = usedAgo(time.Unix(0, child.CreatedAt), now)
	}
	item.Tooltip = chatTooltip(name, state.word, started)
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

// toggleFamily hides or shows the agents of a saved chat.
func (a *agentsFeature) toggleFamily(id string) {
	if a.openFamilies == nil {
		a.openFamilies = make(map[string]bool)
	}
	if a.openFamilies[id] {
		delete(a.openFamilies, id)
	} else {
		a.openFamilies[id] = true
	}
	a.familyRevision++
}

// followUnreadChats notes which chats finished while nobody looked at them. The
// dot goes when the person opens the chat.
func (m *App) followUnreadChats() {
	manager := m.ws.AgentMgr()
	if manager == nil {
		return
	}
	a := &m.agents
	if a.busy == nil {
		a.busy, a.unread = map[string]bool{}, map[string]bool{}
	}
	shown := m.chatsOnScreen()
	for _, root := range manager.Orchestrators() {
		busy := root.IsActive()
		switch {
		case shown[root.ID]:
			delete(a.unread, root.ID)
		case a.busy[root.ID] && !busy:
			a.unread[root.ID] = true
		case busy:
			delete(a.unread, root.ID)
		}
		a.busy[root.ID] = busy
	}
}

// chatsOnScreen are the agents whose tab is in front in a pane or a window.
func (m *App) chatsOnScreen() map[string]bool {
	shown := map[string]bool{}
	if m.Win == nil {
		return shown
	}
	for _, tab := range m.Win.Tabs() {
		if id := m.agentIDFromTabTitle(tab.Title); id != "" {
			if front := m.Win.GroupActiveTab(tab.Group); front != nil && front.ID == tab.ID {
				shown[id] = true
			}
		}
	}
	return shown
}

// showChats opens Chats with the keyboard on its first row: the way back to
// earlier work of the palette and of Ctrl+Alt+S.
func (m *App) showChats() {
	if m.activity.list == nil {
		return
	}
	m.setActivity(activityAgents, true)
	m.refreshActivityList()
	m.activity.list.RevealFirst()
	m.setFocusTree()
	if m.rootHost != nil {
		m.rootHost.Focus(activitylist.ListID)
		m.rootHost.MarkComponentPaint(m.activity.list.ID())
	}
}

// openPreviousAgent reopens a saved chat.
func (m *App) openPreviousAgent(id string) tea.Cmd {
	meta, ok := m.savedSession(id)
	if !ok {
		return nil
	}
	return m.launcherResumeSession(id, &meta)
}

// activateChatRow opens the chat of a row: an open one shows its tab; a saved
// one, or the chat of a saved agent, opens through open.
func (m *App) activateChatRow(item ui.ListItem, open func(string) tea.Cmd) tea.Cmd {
	if id, ok := strings.CutPrefix(item.ID, "agent:"); ok {
		m.restoreAgent(id)
		return nil
	}
	if target, ok := item.Payload.(previousChildTarget); ok {
		return open(target.rootSession)
	}
	if id, ok := strings.CutPrefix(item.ID, sidebarItemPreviousPrefix); ok {
		return open(id)
	}
	if entry, ok := item.Payload.(sessionimport.Entry); ok {
		return m.openForeignSession(entry)
	}
	return nil
}
