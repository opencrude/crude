package settingspages

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/setting"
)

// A role has one editor, one destination in Settings and one storage root.
// An empty tab means the page has no preferences outside the editor.
type agentRole struct {
	key, label string
	index      int // backing category of the role
	page       int // destination in the navigator
	tab        string
}

var agentRoles = []agentRole{
	{"default", "Main Agent", catMain, catAgents, ""},
	{"researcher", "Researcher", catResearcher, catAgents, ""},
	{"crafter", "Crafter", catCrafter, catAgents, ""},
	{setting.ErrandRoleID, setting.ErrandName, catErrand, catErrandPage, "Background work"},
	{"memory", "Memory Agent", catMemory, catMemory, "Memories"},
	{"auto-review", "Auto Review Agent", catAutoReviewPolicy, catAutoReviewPolicy, ""},
}

func (r agentRole) path() []string {
	switch r.index {
	case catMemory:
		return []string{"memory", "memory_category"}
	case catAutoReviewPolicy:
		return []string{"safety", "auto_permission"}
	default:
		return []string{"agents", "Categories", r.key}
	}
}

func pinnedRole(category int) (agentRole, bool) {
	for _, r := range agentRoles {
		if r.page != catAgents && r.page == category {
			return r, true
		}
	}
	return agentRole{}, false
}

// roleForm creates the same fields for the editor and the navigator index.
// It never fetches a catalog or attaches a change handler.
func (m *Model) roleForm(index int, base setting.Category) *ui.FormModel {
	switch index {
	case catAutoReviewPolicy:
		return m.buildAutoReviewerForm()
	case catMemory:
		return m.buildAgentForm(base, false, m.recallFields()...)
	}
	form := m.buildAgentForm(base, index == catMain)
	if index == catErrand {
		form.Field(fieldModel).Description = errandModelHelp
		for _, field := range m.suggestionFields(m.agents.Suggestions) {
			form.AddField(field)
		}
	}
	return form
}

// rolePageTab is the tab with the page's own settings.
const rolePageTab = "page"

// RolePage returns the page that edits the agent id, such as "role/errand".
func RolePage(id string) Page {
	for _, role := range agentRoles {
		if id == "role/"+role.key {
			return pages[role.page]
		}
	}
	return PageAgents
}

// roleHasPage reports an agent that the Agents page does not list.
func roleHasPage(id string) bool { return RolePage(id) != PageAgents }

// pinned is the agent that the open page is about.
func (c *agentCatalog) pinned() (agentRole, bool) {
	if c.owner == nil || c.owner.model == nil {
		return agentRole{}, false
	}
	return pinnedRole(c.owner.model.selected)
}

// openPinned shows the agent of the page. Opening preferences alone must
// not start a provider request.
func (c *agentCatalog) openPinned() {
	page, ok := c.pinned()
	if !ok && c.draft != nil && roleHasPage(c.record) {
		// The same surface went on to the Agents page.
		c.clearDraft()
	}
	if !ok || c.draft != nil && c.record == "role/"+page.key {
		return
	}
	tab := c.page
	if c.record != "role/"+page.key {
		tab = rolePageTab
		if page.tab == "" {
			tab = "model"
		}
	}
	c.open("role/"+page.key, false)
	c.setPage(tab)
}

// TakeLoad returns the request that a page still needs after it opened.
func (s *WorkspaceSettingsSurface) TakeLoad() tea.Cmd {
	s.agents.syncModel()
	return s.agents.loadModels()
}

// pageForm is the form with the page's own settings.
func (c *agentCatalog) pageForm() *ui.FormModel {
	return c.model.categories[c.owner.model.selected].Form
}

// rolePageOpen reports a page that is about one agent of Crude.
func (s *WorkspaceSettingsSurface) rolePageOpen() bool {
	_, own := s.agents.pinned()
	return own
}
