package memorybrowser

import (
	"crude/text/textsearch"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompthistory"
	"crude/tui/ui"
)

// PromptTableID identifies the application history table.
const PromptTableID ui.ComponentID = "memorybrowser/prompts"

func memoryTabs() []ui.TabItem {
	return []ui.TabItem{
		{ID: ModeKnowledge, Label: "Knowledge"},
		{ID: ModeEpisodes, Label: "Episodes"},
		{ID: ModePrompts, Label: "Prompts"},
	}
}

type promptTable struct {
	*ui.Table
	owner *Screen
}

func newPromptTable(owner *Screen, tokens *ui.TokenSet) *promptTable {
	t := ui.NewTable(PromptTableID, tokens)
	t.SetActivateAction("memorybrowser.prompt")
	t.SetSurfaceBackground(ui.ColorBg)
	t.SetMarkStyle(ui.RowChecksBesideText)
	t.SetShowHeader(true)
	t.SetRowActions("memorybrowser.row-menu")
	t.SetColumnGap(ui.TableMinGap)
	t.SetColumns([]ui.TableColumn{
		{ID: "prompt", Label: "Prompt"},
		{ID: "project", Label: "Project"},
	})
	return &promptTable{Table: t, owner: owner}
}

func (t *promptTable) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		switch {
		case evt.Key.Code == tea.KeyDelete:
			return t.owner.deleteSelected()
		case evt.Key.Code == tea.KeyTab:
			return t.owner.focusResult(t.owner.actionFocus())
		case evt.Key.Code == tea.KeyF10 && evt.Key.Mod.Contains(tea.ModShift):
			return t.owner.selectedRowMenu()
		case evt.Key.String() == "/":
			return t.owner.focusResult(SearchID)
		}
	}
	result := t.Table.Handle(ctx, evt)
	return t.owner.afterRowEvent(result)
}

// ApplyPrompts updates only the current application-history browse request.
func (s *Screen) ApplyPrompts(msg SearchMsg, entries []prompthistory.Entry, err error) bool {
	if !s.OwnsSearch(msg) || msg.Mode != ModePrompts {
		return false
	}
	s.loading, s.searchError = false, err
	if err == nil {
		rows := make([]ui.TableRow, 0, len(entries))
		query := strings.TrimSpace(msg.Query)
		match := textsearch.CompileFilter(query)
		for _, entry := range slices.Backward(entries) {

			if query != "" && !match.Match(entry.Text, entry.Project) {
				continue
			}
			preview, _, _ := strings.Cut(strings.TrimSpace(entry.Text), "\n")
			project := "Unknown"
			if entry.Project != "" {
				project = path.Base(strings.ReplaceAll(entry.Project, `\`, `/`))
			}
			rows = append(rows, ui.TableRow{ID: entry.ID, Cells: []ui.TableCell{{Text: preview, Icon: ui.MessagesIcon.ForFont(s.tokens.NerdFont())}, {Text: project, Role: ui.ColorMuted}}, Payload: entry})
		}
		s.prompts.SetRows(rows)
		if s.lastQuery != msg.Query {
			s.prompts.ResetResults()
			s.lastQuery = msg.Query
		}
	}
	s.syncStatus()
	s.syncActions()
	return true
}

func promptDetail(entry prompthistory.Entry) string {
	project := entry.Project
	if project == "" {
		project = "Unknown"
	}
	sent := time.Unix(entry.LastSeen, 0).Format("2006-01-02 15:04")
	return fmt.Sprintf("Project: %s\nLast sent: %s\n\n%s", project, sent, entry.Text)
}

func (s *Screen) hasRows() bool {
	if s.mode == ModePrompts {
		return len(s.prompts.Rows()) != 0
	}
	return len(s.list.list.Items()) != 0
}

func (s *Screen) collectionID() ui.ComponentID {
	if s.mode == ModePrompts {
		return PromptTableID
	}
	return ListID
}

func (s *Screen) selectedItem() (ui.ListItem, bool) {
	if s.mode == ModePrompts {
		row, ok := s.prompts.Selected()
		return promptListItem(row), ok
	}
	return s.list.list.Selected()
}

func promptListItem(row ui.TableRow) ui.ListItem {
	return ui.ListItem{ID: row.ID, Label: "Prompt", Payload: row.Payload}
}

// RowMenuMsg requests the standard row menu for an exact memory or prompt.
type RowMenuMsg struct {
	Target    *Screen
	Epoch     uint64
	Mode      string
	ID, Label string
}

func (s *Screen) selectedRowMenu() ui.EventResult {
	if item, ok := s.selectedItem(); ok {
		msg := s.rowMenu(item)
		return s.commandResult(func() tea.Msg { return msg })
	}
	return ui.EventResult{Handled: true}
}

func (s *Screen) rowMenu(item ui.ListItem) RowMenuMsg {
	return RowMenuMsg{Target: s, Epoch: s.epoch, Mode: s.mode, ID: item.ID, Label: item.Label}
}

// RowMenuAt finds the visible resource at a point in the collection.
func (s *Screen) RowMenuAt(y int) (RowMenuMsg, bool) {
	if !s.open || s.page != pageBrowse || s.loading || s.mutating {
		return RowMenuMsg{}, false
	}
	if s.mode == ModePrompts {
		row, ok := s.prompts.ItemAtRow(y)
		if !ok {
			return RowMenuMsg{}, false
		}
		return s.rowMenu(promptListItem(row)), true
	}
	item, ok := s.list.list.ItemAtRow(y)
	return s.rowMenu(item), ok
}

// CollectionID identifies the currently displayed resource collection.
func (s *Screen) CollectionID() ui.ComponentID { return s.collectionID() }

// ActivateRow revalidates the menu's exact owner, mode and resource before it acts.
func (s *Screen) ActivateRow(msg RowMenuMsg, remove bool) ui.EventResult {
	if msg.Target != s || msg.Epoch != s.epoch || msg.Mode != s.mode {
		return ui.EventResult{}
	}
	return s.openRow(msg.ID, remove)
}

func (s *Screen) openRow(id string, remove bool) ui.EventResult {
	if s.mutating || s.page != pageBrowse || id == "" {
		return ui.EventResult{Handled: true}
	}
	if s.mode == ModePrompts {
		for i, row := range s.prompts.Rows() {
			if row.ID == id {
				s.prompts.SelectIndex(i)
				break
			}
		}
	} else {
		for i, row := range s.list.list.Items() {
			if row.ID == id {
				s.list.list.SelectIndex(i)
				break
			}
		}
	}
	item, ok := s.selectedItem()
	if !ok || item.ID != id {
		return ui.EventResult{Handled: true}
	}
	if remove {
		return s.reviewRows(s.actionRows(id))
	}
	return s.inspectSelected()
}

func (s *Screen) marks() *ui.RowMarks {
	if s.mode == ModePrompts {
		return s.prompts.Marks()
	}
	return s.list.list.Marks()
}
func (s *Screen) afterRowEvent(result ui.EventResult) ui.EventResult {
	if result.Invalidate&ui.InvalidateLayout != 0 {
		s.syncActions()
		s.syncStatus()
	}
	return result
}
func (s *Screen) actionRows(id string) []ui.ListItem {
	if s.mode != ModePrompts {
		return s.list.list.ActionRows(id)
	}
	var out []ui.ListItem
	for _, row := range s.prompts.ActionRows(id) {
		out = append(out, promptListItem(row))
	}
	return out
}

// RowActions returns the checked count, copy text and touch selection commands.
func (s *Screen) RowActions(id string) (int, string, []ui.ContextMenuItem) {
	rows := s.actionRows(id)
	var texts []string
	for _, row := range rows {
		texts = append(texts, rowText(row))
	}
	items := s.list.list.SelectionItems(id)
	if s.mode == ModePrompts {
		items = s.prompts.SelectionItems(id)
	}
	for i := range items {
		act := items[i].Action
		items[i].Action = func() { act(); s.syncActions(); s.syncStatus() }
	}
	return len(rows), strings.Join(texts, "\n\n"), items
}
