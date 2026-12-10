package settingspages

import (
	"bytes"
	"reflect"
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
)

var pages = [...]Page{
	catUI: PageGeneral, catAppearance: "appearance", catEditor: "editor",
	catTerminal: "terminal", catNotifications: "notifications", catHistory: "local-history",
	catAccounts: PageAccounts, catAgents: PageAgents, catMemory: "memory",
	catNetworkConnection: PageConnection, catNetworkProxy: "proxy",
	catNetworkCertificates: "certificates", catNetworkRemoteAccess: "remote-access",
	catSafety: "safety", catAutoReviewPolicy: "auto-review", catLSP: "code-intelligence",
	catLanguageServers: PageLanguageTools, catSkills: PageSkills, catMCP: PageMCP,
	catSources: PageSources, catAcquisition: PageAcquisition,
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

// NavigationItems projects category navigation for the shell sidebar.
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
			m.categorySearch[index] = m.categorySearchText(index, m.categories[index])
		}
		item.SearchText = m.categorySearch[index]
		item.Active = m.Page() == pages[index]
	}
	return items
}

// Unsaved reports the same pending facts used by Save and discard prompts.
func (s *WorkspaceSettingsSurface) Unsaved() bool { return s.hasUnsavedDrafts() }

// Busy reports whether a write prevents closing the page.
func (s *WorkspaceSettingsSurface) Busy() bool { return s.model.Saving() || s.model.accountBusy }

// Record identifies the detail currently displayed, if any.
func (s *WorkspaceSettingsSurface) Record() string {
	switch {
	case s.capabilitiesOpen() && (s.capCatalog.detail || s.capCatalog.edit != ""):
		return s.capCatalog.id
	case s.agentsOpen() && s.agents.id != "":
		if s.agents.roleIndex >= 0 {
			return "role/" + s.agents.id
		}
		return "profile/" + s.agents.id
	case s.accountsOpen() && s.model.accountEditor != nil:
		return s.model.accountEditor.draft.ID
	case s.lspServersOpen() && s.lsp.draft != nil:
		return s.lsp.editing
	case s.lspServersOpen() && s.lsp.detail != nil:
		return s.lsp.detail.id
	}
	return ""
}

func (s *WorkspaceSettingsSurface) focusAfterDetail() { s.FocusScope() }

func (m *Model) categoryMatches(index int, category Category, query string) bool {
	return strings.Contains(strings.ToLower(m.categorySearchText(index, category)), query)
}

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
		return s.ShowAgent(id)
	case PageMCP, PageSkills:
		kind := capability.KindMCP
		if s.model.Page() == PageSkills {
			kind = capability.KindSkill
		}
		return s.OpenCapabilities(kind, "", id).Cmd
	case PageLanguageTools:
		if row, ok := s.lsp.rows[id]; ok {
			return s.lsp.openToolRow(row, "overview").Cmd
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

// SetRecordOwner lets the shell reveal an existing draft before a catalog
// starts editing the same record in another placement.
func (s *WorkspaceSettingsSurface) SetRecordOwner(fn func(Page, string) bool) { s.recordOwner = fn }

func (s *WorkspaceSettingsSurface) revealExistingRecord(page Page, id string) tea.Cmd {
	if id == "" || s.recordOwner == nil || !s.recordOwner(page, id) {
		return nil
	}
	return s.navigatePage(page, id).Cmd
}

func (s *WorkspaceSettingsSurface) navigatePage(page Page, record string) ui.EventResult {
	msg := NavigateMsg{Target: s.model, Page: page, Record: record}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

// FocusField moves focus to an exact preference field on the current page.
func (s *WorkspaceSettingsSurface) FocusField(id string) {
	if s.form.FocusField(id) {
		s.FocusForm()
	}
}

// RefreshCleanPreferences adopts confirmed values only when the page owns no
// unsaved work or editor. A Save receipt still settles only its own draft.
func (s *WorkspaceSettingsSurface) RefreshCleanPreferences(application, effective setting.App, overrides setting.WorkspaceOverrides) bool {
	if s.Unsaved() || s.Busy() || s.editorOpen() || !s.formPageOpen() || s.model.selected == catNetworkRemoteAccess {
		return false
	}
	next := s.model.SavedModel(application, effective, overrides)
	if bytes.Equal(next.preferencesBase, s.model.preferencesBase) && reflect.DeepEqual(next.storedOverrides, s.model.storedOverrides) {
		return false
	}
	s.SetModel(next)
	return true
}
