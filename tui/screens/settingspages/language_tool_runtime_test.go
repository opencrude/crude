package settingspages

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
)

func TestLanguageToolDoesNotClaimAnotherExecutableWithTheSameName(t *testing.T) {
	root := t.TempDir()
	row := languageToolRow{command: filepath.Join(root, "first", "fixture-server")}
	health := []statuscenter.LSPServerHealth{
		{ID: "other", Command: filepath.Join(root, "second", "fixture-server"), Connected: true},
		{ID: "own", Command: row.command, Connected: true},
	}
	if got := row.instances(health); len(got) != 1 || got[0].ID != "own" {
		t.Fatalf("server at another path changed the row count or targets: %+v", got)
	}
}

func TestLanguageToolPrioritySavesOnlyTheSelectedWorkspaceTool(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{LSP: setting.DefaultLSP()}, nil)
	m.SetScope(setting.ScopeWorkspace)
	m.SelectCategory(catLanguageServers)
	h := newEditorHarness(t, m, 50, 22)
	s := h.surface
	const toolID = "configured/gopls"
	priorityCell := func() string {
		for _, row := range s.lsp.table.Rows() {
			if row.ID == toolID && len(row.Cells) == 3 {
				return row.Cells[2].Text
			}
		}
		t.Fatal("compact tool row has no priority cell")
		return ""
	}
	if got := priorityCell(); got != "1000" {
		t.Fatalf("listed priority = %q, want 1000", got)
	}
	menu := s.LanguageToolActions(LanguageToolActionsMsg{Target: m, ToolID: toolID}, func(ui.EventResult) {})
	var opened bool
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == "Set start priority…" {
				t.Fatal("the row menu repeats the priority field from Overview")
			}
			if item.Label == "Open details" {
				item.Action()
				opened = true
			}
		}
	}
	if !opened {
		t.Fatal("row menu cannot open the tool")
	}
	if field := s.lsp.form.Field("server-priority"); field == nil || field.FieldState().Value.String() != "1000" {
		t.Fatal("default rank is absent")
	}
	if !s.lsp.form.FocusField("server-priority") {
		t.Fatal("Overview has no priority field")
	}
	s.focusID(s.lsp.form.ID())
	h.host.MarkLayout()
	h.host.Layout()
	if h.host.Focused() != s.lsp.form.ID() {
		t.Fatal("cannot focus the priority field")
	}
	h.press(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	h.press(tea.KeyPressMsg{Code: '0', Text: "0"})
	h.press(tea.KeyPressMsg{Code: tea.KeyEsc})
	if got := priorityCell(); got != "0" {
		t.Fatalf("list still shows %q after editing the priority", got)
	}
	save, ok := m.PrepareSave()
	if !ok || len(save.Edits) != 1 || !slices.Equal(save.Edits[0].Path, []string{"lsp", "server_priorities", "gopls"}) || string(save.Edits[0].After) != "0" {
		t.Fatalf("priority edit: %+v", save.Edits)
	}
	overlays := setting.WorkspaceOverrides{}
	if err := setting.ApplyEdits(&overlays, save.Edits); err != nil {
		t.Fatal(err)
	}
	app := setting.App{LSP: setting.DefaultLSP()}
	effective := setting.MergeAppWorkspace(app, overlays)
	if effective.LSP.ServerPriority("gopls", "") != 0 || setting.MergeAppWorkspace(app, setting.WorkspaceOverrides{}).LSP.ServerPriority("gopls", "") != 1000 {
		t.Fatal("priority did not round-trip as a workspace-only edit")
	}
}

func TestLanguageToolScrolledNonselectedRowGetsOnlyItsOwnRunningServers(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{LSP: setting.DefaultLSP()}, nil)
	m.SelectCategory(catLanguageServers)
	h := newEditorHarness(t, m, 50, 22)
	s, c := h.surface, h.surface.lsp
	h.host.MarkLayout()
	h.host.Layout()
	rect, shown := s.LanguageToolsTableBounds(h.host)
	if !shown || rect.H < 3 {
		t.Fatalf("a phone should have more than one tool row: %+v", rect)
	}
	selected, _ := c.table.Selected()
	for range 4 {
		h.host.Handle(tea.MouseWheelMsg{X: rect.X + 1, Y: rect.Y + 1, Button: tea.MouseWheelDown})
	}
	row, ok := c.table.ItemAtRow(1)
	if c.table.Scroll().Offset() == 0 || !ok || row.ID == selected.ID {
		t.Fatal("fixture did not scroll away from its selected tool")
	}
	tool := c.rows[row.ID]
	root := t.TempDir()
	m.Update(LanguageServerHealthMsg{Target: m, Root: root, Servers: []statuscenter.LSPServerHealth{
		{ID: "own", InstanceID: "instance", Command: tool.command, WorkspaceRoot: root, Connected: true},
		{ID: "foreign", InstanceID: "other", Command: tool.command, WorkspaceRoot: t.TempDir(), Connected: true},
	}})
	s.SetModel(m)
	h.host.Layout()
	hit, ok := s.LanguageToolAt(h.host, rect.X+1, rect.Y+1)
	if !ok || hit.ToolID != row.ID {
		t.Fatalf("hit wrong scrolled tool: %+v", hit)
	}
	var got LanguageServerControlMsg
	menu := s.LanguageToolActions(hit, func(r ui.EventResult) { got = r.Cmd().(LanguageServerControlMsg) })
	if menu == nil || menu.Title != tool.name || menu.Sections[0].Items[0].Label != "Stop" {
		t.Fatalf("selected stale menu: %+v", menu)
	}
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if strings.Contains(item.Label, " all servers") || strings.Contains(item.Label, "Server limit") {
				t.Fatal("workspace action entered row menu", item.Label)
			}
		}
	}
	menu.Sections[0].Items[0].Action()
	if len(got.Requests) != 1 || got.Requests[0].All || !slices.Equal(got.Requests[0].Targets, []insight.LSPServerTarget{{ID: "own", InstanceID: "instance"}}) {
		t.Fatalf("stop crossed tool scope: %+v", got)
	}
}
