package settingspages

import (
	"bytes"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/capability"
	"crude/types/setting"
)

// Page identifies a settings category independently of its label and position.
type Page string

// Stable destinations used by navigation links and client view memory.
const (
	PageGeneral       Page = "general"
	PageAccounts      Page = "accounts"
	PageAgents        Page = "agents"
	PageConnection    Page = "connection"
	PageLanguageTools Page = "language-tools"
	PageSkills        Page = "skills"
	PageMCP           Page = "mcp"
	PageSources       Page = "sources"
	PageAcquisition   Page = "acquisition"
	PageRemoteAccess  Page = "remote-access"
	PageGit           Page = "git"
	PageProxy         Page = "proxy"
	PageVoice         Page = "voice"
	PageErrand        Page = "errand"
	PageMemory        Page = "memory"
	PageAutoReview    Page = "auto-review"
	PageCompaction    Page = "compaction"
)

var pages = [...]Page{
	catUI: PageGeneral, catAppearance: "appearance", catEditor: "editor",
	catTerminal: "terminal", catNotifications: "notifications", catHistory: "local-history", catGit: PageGit,
	catAccounts: PageAccounts, catAgents: PageAgents, catMemory: PageMemory, catErrandPage: PageErrand, catCompaction: PageCompaction,
	catNetworkConnection: PageConnection, catNetworkProxy: PageProxy,
	catNetworkCertificates: "certificates", catNetworkRemoteAccess: PageRemoteAccess,
	catSafety: "safety", catAutoReviewPolicy: PageAutoReview, catLSP: "code-intelligence",
	catLanguageServers: PageLanguageTools, catSkills: PageSkills, catMCP: PageMCP,
	catSources: PageSources, catAcquisition: PageAcquisition, catVoice: PageVoice,
}

// AllPages lists every page in the order of the navigator.
func AllPages() []Page { return slices.Clone(pages[:]) }

// Icon returns the page's tab glyph. With a plain terminal font, keep the
// page name rather than substituting an unrelated symbol.
func (p Page) Icon(nerdFont bool) string {
	if !nerdFont {
		return ""
	}
	return pageIcons[p]
}

var pageIcons = map[Page]string{
	PageGeneral:         "\uf1de",              // sliders
	"appearance":        "\uf1fc",              // paintbrush
	"editor":            "\uf044",              // pencil in square
	"terminal":          ui.TerminalIcon.Nerd,  // terminal
	"notifications":     "\uf0f3",              // bell
	"code-intelligence": ui.LightbulbIcon.Nerd, // light bulb; code brackets are too wide
	PageLanguageTools:   "\uf0ad",              // wrench
	"local-history":     ui.HistoryIcon.Nerd,   // history
	PageGit:             ui.BranchIcon.Nerd,    // branch, same as the rail
	PageAccounts:        ui.PersonIcon.Nerd,    // user
	PageAgents:          ui.AgentIcon.Nerd,     // robot, same as the rail
	PageErrand:          ui.ErrandIcon.Nerd,    // same as the rail
	PageMemory:          ui.MemoryIcon.Nerd,    // book
	PageCompaction:      "\uf066",              // nf-fa-compress, as on a chat that compacts
	PageSkills:          ui.SkillsIcon.Nerd,    // wand
	PageMCP:             ui.MCPIcon.Nerd,       // plug
	PageSources:         ui.DatabaseIcon.Nerd,  // database
	PageAcquisition:     "\uf019",              // download
	"safety":            "\uf132",              // shield
	PageAutoReview:      "\uf0e3",              // gavel
	PageConnection:      "\uf0ac",              // globe
	PageProxy:           "\uf0ec",              // exchange
	"certificates":      "\uf0a3",              // certificate
	"remote-access":     "\uf108",              // desktop
	PageVoice:           "\uf130",              // microphone
}

// CapabilityPage returns the Settings category for a capability kind.
func CapabilityPage(kind capability.Kind) Page {
	switch kind {
	case capability.KindSkill:
		return PageSkills
	case capability.KindMCP:
		return PageMCP
	default:
		return PageSources
	}
}

// Valid reports whether the page can be opened.
func (p Page) Valid() bool {
	for _, page := range pages {
		if p != "" && p == page {
			return true
		}
	}
	return false
}

// SelectPage selects a category without changing the model's scope.
func (m *Model) SelectPage(page Page) {
	for category, key := range pages {
		if key != "" && key == page {
			m.SelectCategory(category)
			return
		}
	}
}

// Page returns the category this model presents.
func (m *Model) Page() Page {
	if m.isAgentCategory(m.selected) {
		return PageAgents
	}
	if m.selected >= 0 && m.selected < len(pages) && pages[m.selected] != "" {
		return pages[m.selected]
	}
	return PageGeneral
}

// NavigationItems projects category navigation for the shell sidebar. Each
// page carries the text of every field it shows, so the sidebar search finds
// a page by any of its settings. The pages of agents also find their model fields.
func (m *Model) NavigationItems() []ui.ListItem {
	items := m.CategoryItems()
	for i := range items {
		item := &items[i]
		index, ok := item.Payload.(int)
		if !ok {
			continue
		}
		item.ID = string(pages[index])
		item.Payload = nil
		if m.categorySearch == nil {
			m.categorySearch = make(map[int]string)
		}
		if _, ok := m.categorySearch[index]; !ok {
			var text strings.Builder
			text.WriteString(m.categorySearchText(index, m.categories[index]))
			for _, role := range agentRoles {
				if role.page != index {
					continue
				}
				category := m.categories[role.index]
				if role.page != catAgents {
					base := m.agents.Categories[role.key]
					if role.index == catMemory {
						base = m.memoryAgent
					}
					category.Form = m.roleForm(role.index, base)
				}
				text.WriteByte(' ')
				text.WriteString(role.label)
				text.WriteByte(' ')
				text.WriteString(m.categorySearchText(role.index, category))
			}
			m.categorySearch[index] = text.String()
		}
		item.SearchText = m.categorySearch[index]
		item.Active = m.Page() == pages[index]
	}
	return items
}

// Busy reports a page reset or account write. Automatic saves are not busy:
// the page stays usable and can close while one runs.
func (s *WorkspaceSettingsSurface) Busy() bool { return s.model.locked() || s.model.accountBusy }

// Record identifies the detail currently displayed, if any.
func (s *WorkspaceSettingsSurface) Record() string {
	switch {
	case s.capabilitiesOpen() && (s.capCatalog.detail || s.capCatalog.edit != ""):
		return s.capCatalog.id
	case s.agentsOpen() && s.agents.draft != nil && s.agents.id != "":
		if _, own := s.agents.pinned(); own {
			return "" // the page itself
		}
		return s.agents.record
	case s.accountsOpen() && s.model.accountEditor != nil:
		return s.model.accountEditor.draft.ID
	case s.lspServersOpen() && s.lsp.draft != nil:
		return s.lsp.editing
	case s.lspServersOpen() && s.lsp.detail != nil:
		return s.lsp.detail.id
	}
	return ""
}

// HistoryPlace identifies a revisitable detail without saving draft values.
func (s *WorkspaceSettingsSurface) HistoryPlace() (record, section string) {
	if s.accountsOpen() && s.model.accountEditor != nil && s.model.accountEditor.isNew ||
		s.lspServersOpen() && s.lsp.adding || s.capabilitiesOpen() && !s.capCatalog.detail {
		return "", ""
	}
	if s.agentsOpen() && s.agents.draft != nil && s.agents.id != "" {
		return s.Record(), s.agents.page
	}
	return s.Record(), ""
}

// HasParent reports a navigable level inside this page, not a prior visit.
func (s *WorkspaceSettingsSurface) HasParent() bool {
	return !s.Busy() && (s.LocalBack() || s.Record() != "")
}

// LocalBack reports transient steps that must unwind before moving in history.
func (s *WorkspaceSettingsSurface) LocalBack() bool {
	return s.remoteDetail() || s.finder != nil || s.capabilitiesOpen() && (s.capCatalog.item != "" || s.capCatalog.detail && s.capCatalog.detailPage == pageReview) || s.accountsOpen() && s.model.accountEditor != nil && s.model.accountEditor.isNew ||
		s.agentsOpen() && s.agents.draft != nil && !s.agents.autoApply() ||
		s.capabilitiesOpen() && s.capCatalog.edit != "" ||
		s.lspServersOpen() && (s.lsp.adding || s.model.codeTools.preview != nil)
}

// HistoryBack leaves one level, with the same editor protections as navigation.
func (s *WorkspaceSettingsSurface) HistoryBack() tea.Cmd {
	if s.finder != nil {
		s.endFind(false)
		s.FocusForm()
		return nil
	}
	if s.agentsOpen() && s.agents.dirty() {
		return s.requestPrompt(PromptMsg{Kind: PromptDiscardEditor}).Cmd
	}
	if e := s.model.accountEditor; e != nil && s.model.accountEditorDirty() && (!e.isNew || e.clone || e.connecting) {
		return s.requestPrompt(PromptMsg{Kind: PromptDiscardEditor}).Cmd
	}
	return s.cancelSettings().Cmd
}

// RestorePlace navigates within a retained page. A different tab can have
// acquired unfinished work since it was last visited; never replace it.
func (s *WorkspaceSettingsSurface) RestorePlace(record, section string) tea.Cmd {
	if s.Busy() || s.LocalBack() {
		return nil
	}
	if s.Record() != record {
		if s.Unfinished() {
			return nil
		}
		if record == "" {
			return s.HistoryBack()
		}
		if s.agentsOpen() {
			if roleHasPage(record) {
				return nil
			}
			if id, named := strings.CutPrefix(record, "profile/"); named {
				if _, exists := s.model.agents.AgentProfiles[id]; !exists {
					return nil
				}
			}
			return s.ShowAgentPage(record, section)
		}
		return s.RestoreRecord(record)
	}
	if section != "" && s.agentsOpen() && s.agents.draft != nil && s.agents.page != section {
		s.agents.setPage(section)
		s.agents.form.FocusFirst()
		s.FocusForm()
		return s.agents.loadModels()
	}
	return nil
}

func (s *WorkspaceSettingsSurface) focusAfterDetail() { s.FocusStart() }

// RestoreRecord opens a saved record from its current source. It never restores
// unsaved edits or resumes the operations of the shell that saved the layout.
func (s *WorkspaceSettingsSurface) RestoreRecord(id string) tea.Cmd {
	if id == "" {
		return nil
	}
	switch s.model.Page() {
	case PageAccounts:
		if _, ok := s.model.accounts[id]; ok {
			s.model.selectAccount(id)
			return s.openAccountEditor(false, "").Cmd
		}
	case PageAgents:
		if roleHasPage(id) {
			return nil // saved before the agent had a page of its own
		}
		return s.ShowAgent(id)
	case PageMCP, PageSkills:
		kind := capability.KindMCP
		if s.model.Page() == PageSkills {
			kind = capability.KindSkill
		}
		return s.OpenCapabilities(kind, "", id).Cmd
	case PageLanguageTools:
		if row, ok := s.lsp.rows[id]; ok {
			return s.lsp.openToolRow(row).Cmd
		}
		s.lsp.begin(id)
	}
	return nil
}

// RememberedRecord returns a persisted identity, not an unsaved record name.
func (s *WorkspaceSettingsSurface) RememberedRecord() string {
	id := s.Record()
	if id == "" {
		return ""
	}
	if s.accountsOpen() {
		if _, ok := s.model.accounts[id]; !ok {
			return ""
		}
	}
	if s.agentsOpen() && strings.HasPrefix(id, "profile/") {
		if _, ok := s.model.AppSettings().Agents.AgentProfiles[strings.TrimPrefix(id, "profile/")]; !ok {
			return ""
		}
	}
	if s.capabilitiesOpen() && s.capCatalog.entry().ID != id {
		return ""
	}
	return id
}

// NavigateMsg requests a page or exact record in the originating scope.
type NavigateMsg struct {
	Target *Model
	Page   Page
	Record string
	Field  string
}

// TabTitle names the page's tab: its category.
func (s *WorkspaceSettingsSurface) TabTitle() string { return s.pageName() }

// Unfinished reports editor work that no save carries: a new account or agent,
// or an unsaved connection. Closing or leaving the page asks about it first.
func (s *WorkspaceSettingsSurface) Unfinished() bool { return s.unfinishedEditor() != "" }

func (s *WorkspaceSettingsSurface) navigatePage(page Page, record string) ui.EventResult {
	msg := NavigateMsg{Target: s.model, Page: page, Record: record}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

// FocusField moves focus to an exact preference field on the current page.
func (s *WorkspaceSettingsSurface) FocusField(id string) {
	if own, ok := s.agents.pinned(); ok {
		if s.agents.pageForm().Field(id) == nil {
			return
		}
		tab := rolePageTab
		if own.tab == "" {
			tab = "tools"
		}
		s.agents.setPage(tab)
		s.agents.form.FocusField(id)
		s.FocusForm()
		return
	}
	if s.form.FocusField(id) {
		s.FocusForm()
	}
}

// RefreshCleanPreferences adopts confirmed values when the page has nothing
// of its own in flight: no edit waiting for its save, no running save, no
// open editor and no value to correct. A save result still settles only the
// page that started it.
func (s *WorkspaceSettingsSurface) RefreshCleanPreferences(application, effective setting.App, overrides setting.WorkspaceOverrides) bool {
	if s.model.Saving() || s.Busy() || s.editorOpen() || !s.formPageOpen() && !s.rolePageOpen() || s.model.selected == catNetworkRemoteAccess ||
		s.model.unsavableReason() != "" || s.model.SaveDue() {
		return false
	}
	next := s.model.SavedModel(application, effective, overrides)
	if bytes.Equal(next.preferencesBase, s.model.preferencesBase) && reflect.DeepEqual(next.storedOverrides, s.model.storedOverrides) {
		return false
	}
	s.SetModel(next)
	return true
}
