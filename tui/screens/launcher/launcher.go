// Package launcher provides the workspace home surface.
package launcher

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/projectstore"
)

// The page and its parts, for focus, actions and tests. The desktop page and
// the phone page use the same IDs for the controls that both have.
const (
	ScreenID           = "launcher"
	NewSessionID       = "launcher/new-session"
	LeadID             = "launcher/lead"
	NewWorkspaceID     = "launcher/new-workspace"
	TerminalID         = "launcher/terminal"
	GitID              = "launcher/git"
	WorkspacesHeaderID = "launcher/workspaces-header"
	WorkspaceListID    = "launcher/workspaces"
	SearchID           = "launcher/search"
	ScrollbarID        = "launcher/workspaces-scrollbar"
	ChatListID         = "launcher/chats"
	RetryID            = "launcher/retry"
	SkillsID           = "launcher/skills"
	MCPID              = "launcher/mcp"
	ContinueID         = "launcher/continue"
	EmptyID            = "launcher/empty"
)

type ItemKind int

const (
	ItemNewSession ItemKind = iota
	ItemOpenFolder
	ItemWorkspace
	// ItemContinue goes back to a chat.
	ItemContinue
)

type WorkspaceEntry struct {
	ID, Name, Path, DisplayPath string
	SessionCount                int
	activity                    projectstore.Activity
}
type Item struct {
	Kind      ItemKind
	Workspace *WorkspaceEntry
}
type ActivateMsg struct {
	Screen        *Screen
	Kind          ItemKind
	WorkspacePath string
	Chat          ui.ListItem // of ItemContinue
	// Prompt is what the new session starts with. It is empty for a session that
	// only opens.
	Prompt string
}
type CommandMsg struct {
	Screen           *Screen
	Action, TargetID string
}

// The actions of the page's own controls.
const (
	newSessionAction  = "launcher.new-session"
	continueAction    = "launcher.continue"
	openFolderAction  = "launcher.open-folder"
	activateRowAction = "launcher.open"
	activateChatRow   = "launcher.open-chat"
	rowMenuAction     = "launcher.row-menu"
	retryAction       = "launcher.retry"

	// LeadAction asks for the menu of the agents that can lead a session.
	LeadAction = "launcher.lead"
	// TerminalAction and GitAction open those panels.
	TerminalAction = "launcher.terminal"
	GitAction      = "launcher.git"
)

// FocusHost moves the keyboard and tells where it is.
type FocusHost interface {
	Focus(id ui.ComponentID) bool
	Focused() ui.ComponentID
}

// Place is what the prompt says about the workspace.
type Place struct {
	Branch  string
	Changes string // the changes of Git in a few characters, or nothing
	// Lead names the agent that leads a new session, and Model the account and
	// the model that it runs on. Logo is the mark of that model.
	Lead, Model, Logo string
}

// Screen is workspace home, the page of a workspace without an open tab. It
// starts with one field: what the person writes there is the first message of a
// new session. Below it are the chats to go on with and the other workspaces. A
// mouse and keys get the desktop page (home.go), and a finger gets touch cards
// and rows (phone.go). Both show the same catalog, search and focus.
//
// Screen receives snapshots and emits owner-tagged intents; it never performs
// filesystem, provider, or persistence work.
type Screen struct {
	ui.Base
	tokens          *ui.TokenSet
	registry        *ui.ActionRegistry
	cwd, cwdDisplay string
	infos           []projectstore.Info // the catalog, without the open workspace
	chats           []ui.ListItem       // the agents to go on with, the most important first
	filtered        []int
	filterOn        bool
	focused         ui.ComponentID
	host            FocusHost
	loading         bool
	loadError       string
	starting        bool // a requested session is still opening
	frame           int
	minute          int64 // of the times in the rows
	nerd            bool
	phone           bool // the phone page is laid out
	place           Place

	search        *searchWrapper
	list          *pageRows
	scrollbar     *ui.ScrollbarControl
	empty         *workspaceEmpty
	retry         *ui.ActionLink
	openWorkspace *ui.Button
	placeTitle    *sectionTitle
	newSession    *Card // of the phone page
	resume        *Card
	home          *homePage
}

// New creates the page. The owner gives it its workspaces and its focus host.
func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	s := &Screen{Base: ui.NewBase(ScreenID), tokens: ui.NewTokenSet(th), registry: ui.DefaultRegistry(), focused: NewSessionID}
	s.newSession = NewCard(NewSessionID, s.tokens, newSessionAction)
	s.resume = NewCard(ContinueID, s.tokens, continueAction)
	s.openWorkspace = ui.NewButton(NewWorkspaceID, "New workspace", openFolderAction)
	s.placeTitle = &sectionTitle{Base: ui.NewBase(WorkspacesHeaderID), owner: s}
	s.empty = &workspaceEmpty{Base: ui.NewBase(EmptyID), owner: s}
	field := ui.NewFilterField(SearchID, s.tokens)
	field.SetPrompt(ui.SearchGlyphEnd(s.tokens))
	field.SetPromptPlacement(ui.PromptEnd)
	field.SetPlaceholder("Search workspaces")
	field.SetSubmitAction("")
	s.search = &searchWrapper{Base: ui.NewBase(SearchID), owner: s, field: field}
	rows := NewWorkspaceRows(WorkspaceListID, s.tokens, activateRowAction)
	rows.SetRowActions(rowMenuAction)
	s.list = &pageRows{Base: ui.NewBase(WorkspaceListID), owner: s, rows: rows, label: "Workspaces"}
	s.scrollbar = ui.NewScrollbarControl(ScrollbarID, rows.Scroll(), s.tokens)
	s.retry = ui.NewActionLink(RetryID, "Try again", retryAction)
	s.home = newHomePage(s)
	s.SetTokens(s.tokens)
	return s
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	nerd := tokens.NerdFont()
	redraw := nerd != s.nerd
	s.nerd = nerd
	s.search.SetTokens(tokens)
	s.search.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.list.rows.SetTokens(tokens)
	s.scrollbar.SetTokens(tokens)
	s.retry.SetTokens(tokens)
	s.newSession.SetTokens(tokens)
	s.resume.SetTokens(tokens)
	s.openWorkspace.SetTokens(tokens)
	s.openWorkspace.SetVariant(ui.VariantSecondary)
	s.openWorkspace.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	s.home.setTokens(tokens)
	s.syncCards()
	if redraw {
		s.syncList()
		s.home.sync()
	}
}

// SetRegistry gives the page the live key bindings.
func (s *Screen) SetRegistry(registry *ui.ActionRegistry) {
	if registry != nil {
		s.registry = registry
	}
}

// SetFocusHost connects the page to the shell's keyboard focus.
func (s *Screen) SetFocusHost(host FocusHost) {
	s.host = host
	s.syncFocus()
}

func (s *Screen) focusID(id ui.ComponentID) {
	s.focused = id
	if s.host != nil {
		s.host.Focus(id)
	}
}

// SyncFocus puts the keyboard on the page's last control.
func (s *Screen) SyncFocus() { s.syncFocus() }

// OwnsFocus reports whether a control of the page has the keyboard.
func (s *Screen) OwnsFocus(id ui.ComponentID) bool {
	return id == ScreenID || strings.HasPrefix(string(id), string(ScreenID)+"/")
}

// SetAnimation moves the clock of the page and reports what it changed.
func (s *Screen) SetAnimation(frame int, _ float64) bool {
	before := s.frame
	s.frame = frame
	changed := false
	if s.phone {
		changed = s.syncCards()
	} else {
		changed = s.home.setFrame(before, frame)
	}
	if minute := time.Now().Unix() / 60; minute != s.minute && len(s.infos) > 0 {
		s.syncList()
		return true
	}
	return changed
}

// Loading reports a catalog read that has not ended.
func (s *Screen) Loading() bool { return s.loading }

// SetSessionStarting shows that a requested session is still opening, so a
// slow core never leaves the page looking idle or broken.
func (s *Screen) SetSessionStarting(on bool) bool {
	changed := s.starting != on
	s.starting = on
	return s.syncCards() || changed
}

// SessionStarting reports a session that is still opening.
func (s *Screen) SessionStarting() bool { return s.starting }

// SetPlace gives the prompt the facts of the workspace and reports a change.
func (s *Screen) SetPlace(place Place) bool {
	if s.place == place {
		return false
	}
	s.place = place
	s.home.sync()
	return true
}

// SetPrompt replaces the text of the prompt. The owner clears it when the
// session that got the text is open.
func (s *Screen) SetPrompt(text string) { s.home.prompt.field.SetValue(text) }

// Prompt is the text that a new session would start with.
func (s *Screen) Prompt() string { return strings.TrimSpace(s.home.prompt.field.Value()) }

// BeginLoad starts a read of the workspaces for the folder cwd.
func (s *Screen) BeginLoad(cwd string) {
	if cwd != s.cwd {
		s.filterOn = false
		s.search.field.SetValue("")
		s.focused = NewSessionID
		s.SetData(cwd, nil)
		s.SetChats(nil)
		s.SetPrompt("")
		s.home.resetCapabilities()
		s.list.rows.Scroll().ScrollTo(0)
	}
	s.loading, s.loadError = true, ""
	s.home.rule.SetActive(true)
	if s.focused == RetryID {
		s.focusID(NewSessionID)
	}
}

// FinishLoad ends the workspace load and shows either the entries or the failure.
func (s *Screen) FinishLoad(cwd string, infos []projectstore.Info, err error) {
	s.loading = false
	s.home.rule.SetActive(false)
	if err != nil {
		s.loadError = LoadErrorText(err)
		return
	}
	s.loadError = ""
	s.SetData(cwd, infos)
}

// SetData lists the saved workspaces around the current directory.
func (s *Screen) SetData(cwd string, infos []projectstore.Info) {
	s.cwd, s.cwdDisplay = cwd, cwd
	s.infos = make([]projectstore.Info, 0, len(infos))
	for _, w := range infos {
		if w.ProjectDir == cwd {
			s.cwdDisplay = w.ShortPath()
			continue
		}
		s.infos = append(s.infos, w)
	}
	s.rebuildItems()
	s.home.sync()
}

func (s *Screen) entry(index int) WorkspaceEntry {
	w := s.infos[index]
	return WorkspaceEntry{ID: w.ID, Name: projectstore.DisplayName(w), Path: w.ProjectDir, DisplayPath: w.ShortPath(), SessionCount: w.SessionCount, activity: w.Activity}
}

// SetWorkspaceActivity changes badges only. The list keeps the same resources,
// focus, query, and scroll geometry.
func (s *Screen) SetWorkspaceActivity(activity map[string]projectstore.Activity) bool {
	changed := false
	for i := range s.infos {
		row := &s.infos[i]
		if summary := activity[row.ID]; row.Activity != summary {
			row.Activity = summary
			changed = true
		}
	}
	if changed {
		s.syncList()
	}
	return changed
}

// SetChats gives the page the agents to go on with and reports a change.
func (s *Screen) SetChats(chats []ui.ListItem) bool {
	if slices.EqualFunc(s.chats, chats, func(a, b ui.ListItem) bool {
		return a.ID == b.ID && a.Label == b.Label && a.LabelSuffix == b.LabelSuffix && a.Detail == b.Detail && a.Icon == b.Icon && a.IconTone == b.IconTone && a.IconMark == b.IconMark && a.Tooltip == b.Tooltip
	}) {
		return false
	}
	s.chats = chats
	s.syncCards()
	s.home.syncChats()
	return true
}

// FilterActive reports whether the search has the keys or a query.
func (s *Screen) FilterActive() bool { return s.filterOn }

// Query is the text of the search.
func (s *Screen) Query() string { return s.search.field.Value() }

// SelectedWorkspacePath is the workspace under the cursor of the list.
func (s *Screen) SelectedWorkspacePath() string {
	if item, ok := s.list.rows.Selected(); ok && !item.Disabled {
		return item.ID
	}
	return ""
}

// SelectedItem is the item that has the keyboard, or nil when that is a control
// of the page.
func (s *Screen) SelectedItem() *Item {
	switch s.current() {
	case NewSessionID:
		return &Item{Kind: ItemNewSession}
	case ContinueID:
		return &Item{Kind: ItemContinue}
	case NewWorkspaceID:
		return &Item{Kind: ItemOpenFolder}
	case WorkspaceListID, SearchID:
		if index := s.list.rows.SelectedIndex(); index >= 0 && index < len(s.filtered) {
			entry := s.entry(s.filtered[index])
			return &Item{Kind: ItemWorkspace, Workspace: &entry}
		}
	}
	return nil
}

// WorkspaceCount is the number of the other workspaces, found or not.
func (s *Screen) WorkspaceCount() int { return len(s.infos) }

// ListScrollOffset returns the workspace list's scroll position.
func (s *Screen) ListScrollOffset() int { return s.list.rows.Scroll().Offset() }

// SetListScroll restores a scroll position of the workspace list.
func (s *Screen) SetListScroll(offset int) { s.list.rows.Scroll().ScrollTo(offset) }

// RemoveWorkspace takes a workspace off the page.
func (s *Screen) RemoveWorkspace(id string) {
	if i := slices.IndexFunc(s.infos, func(w projectstore.Info) bool { return w.ID == id }); i >= 0 {
		s.infos = slices.Delete(s.infos, i, i+1)
		s.rebuildItems()
	}
}

func (s *Screen) rebuildItems() {
	s.filtered = rankWorkspaces(s.infos, s.Query(), true)
	s.syncList()
}

func (s *Screen) syncList() {
	s.minute = time.Now().Unix() / 60
	s.list.rows.showRanked(s.infos, s.filtered, s.Query(), s.nerd)
}

func (s *Screen) command(action, id string) ui.EventResult {
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CommandMsg{Screen: s, Action: action, TargetID: id} }}
}

// Semantics describes the page.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Workspace home"}
}
