package settingspages

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/statuscenter"
)

func chooseToolMenu(t *testing.T, menu *ui.ContextMenuState, label string) {
	t.Helper()
	if menu == nil {
		t.Fatal("no menu")
	}
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == label && !item.Disabled {
				item.Action()
				return
			}
		}
	}
	t.Fatalf("menu has no %s: %q", label, menuLabels(menu))
}

// The row menu offers the tool page's actions, so the person does not have
// to open the page. Each action changes the tool and reports the result.
func TestLanguageToolMenuOffersThePageActions(t *testing.T) {
	m, h, id := customToolHarness(t, true, 120, 30)
	s := h.surface
	var results []ui.EventResult
	apply := func(r ui.EventResult) { results = append(results, r) }
	menu := func() *ui.ContextMenuState {
		return s.LanguageToolActions(LanguageToolActionsMsg{Target: m, ToolID: id}, apply)
	}
	if got, want := menuLabels(menu()), []string{"Disable", "Remove", "Edit configuration", "Open details"}; !slices.Equal(got, want) {
		t.Fatalf("stopped tool menu = %q, want %q", got, want)
	}
	// A running server adds Stop and Restart; a stopped one offers Start.
	tool := s.lsp.rows[id]
	m.Update(LanguageServerHealthMsg{Target: m, Servers: []statuscenter.LSPServerHealth{{ID: "custom-fixture", InstanceID: "one", Command: tool.command, Connected: true}}})
	s.SetModel(m)
	if got := menuLabels(menu()); !slices.Equal(got[:2], []string{"Stop", "Restart"}) {
		t.Fatalf("running tool menu = %q", got)
	}
	chooseToolMenu(t, menu(), "Stop")
	msg, ok := results[len(results)-1].Cmd().(LanguageServerControlMsg)
	if !ok || msg.Subject != "custom-server" || len(msg.Requests) != 1 || msg.Requests[0].Action != "stop" {
		t.Fatalf("Stop request = %#v", results[len(results)-1].Cmd())
	}
	m.Update(LanguageServerHealthMsg{Target: m, Servers: []statuscenter.LSPServerHealth{{ID: "custom-fixture", InstanceID: "one", Command: tool.command, Status: "Stopped"}}})
	s.SetModel(m)
	if got := menuLabels(menu()); got[0] != "Start" || slices.Contains(got, "Stop") {
		t.Fatalf("stopped server menu = %q", got)
	}
	chooseToolMenu(t, menu(), "Disable")
	if got := feedbackText(t, results[len(results)-1]); m.lspLanguages["custom-fixture"].Enabled || got != "custom-server is off in application settings." {
		t.Fatalf("Disable feedback = %q", got)
	}
	chooseToolMenu(t, menu(), "Enable")
	if got := feedbackText(t, results[len(results)-1]); !m.lspLanguages["custom-fixture"].Enabled || got != "custom-server is on in application settings." {
		t.Fatalf("Enable feedback = %q", got)
	}
	chooseToolMenu(t, menu(), "Remove")
	if _, kept := m.lspLanguages["custom-fixture"]; kept || s.lsp.inDetail() {
		t.Fatal("Remove did not delete the server from the list")
	}
	if got := feedbackText(t, results[len(results)-1]); got != "Removed custom-server. Crude did not delete any program." {
		t.Fatalf("Remove feedback = %q", got)
	}
}

// The tool page is one page without tabs. Its action bar has the same
// actions as the row menu, at desktop and phone sizes.
func TestLanguageToolPageHasTheSameActions(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {50, 22}} {
		m, h, id := customToolHarness(t, false, size[0], size[1])
		s := h.surface
		s.lsp.openToolRow(s.lsp.rows[id])
		h.host.MarkLayout()
		h.host.Layout()
		if got := s.lsp.bar.ButtonLabels(); !slices.Equal(got, []string{"Enable", "Remove"}) {
			t.Fatalf("%v: page actions = %q", size, got)
		}
		click := func(action string) ui.EventResult {
			t.Helper()
			h.host.MarkLayout()
			h.host.Layout()
			bar, ok := h.host.ScreenRect(s.lsp.bar.ID())
			button, shown := s.lsp.bar.ButtonBounds(action)
			if !ok || !shown || button.Empty() || button.X+button.W > s.lsp.bar.Bounds().W {
				t.Fatalf("%v: %s is not on the action bar: %+v", size, action, button)
			}
			return h.host.Handle(tea.MouseClickMsg{X: bar.X + button.X + 1, Y: bar.Y + button.Y, Button: tea.MouseLeft})
		}
		if got := feedbackText(t, click("lsp.tool.enable")); got != "custom-server is on in application settings." || !m.lspLanguages["custom-fixture"].Enabled {
			t.Fatalf("%v: Enable feedback = %q", size, got)
		}
		if got := s.lsp.bar.ButtonLabels(); !slices.Equal(got, []string{"Disable", "Remove"}) {
			t.Fatalf("%v: Enable did not become Disable: %q", size, got)
		}
		if got := feedbackText(t, click("lsp.tool.remove")); !strings.HasPrefix(got, "Removed custom-server.") || s.lsp.detail != nil {
			t.Fatalf("%v: Remove feedback = %q, page open = %v", size, got, s.lsp.detail != nil)
		}
	}
}

// Selecting several tools offers the same actions once for all of them. A
// joint action acts only on the tools it applies to and reports one result.
func TestLanguageToolJointActions(t *testing.T) {
	m, h, _ := customToolHarness(t, true, 120, 30)
	s := h.surface
	table := s.lsp.table
	rows := table.Rows()
	running := s.lsp.rows[rows[0].ID]
	m.Update(LanguageServerHealthMsg{Target: m, Servers: []statuscenter.LSPServerHealth{{ID: "first", InstanceID: "one", Command: running.command, Connected: true}}})
	s.SetModel(m)
	table.Marks().Toggle(rows[0].ID)
	table.Marks().Toggle(rows[1].ID)
	var results []ui.EventResult
	menu := s.RowMenu(s.rowTarget(rows[0].ID), func(r ui.EventResult) { results = append(results, r) }, func(string) tea.Cmd { return nil })
	if menu == nil || menu.Title != "2 selected" {
		t.Fatalf("joint menu = %+v", menu)
	}
	labels := menuLabels(menu)
	for _, want := range []string{"Stop 1 of 2", "Restart 1 of 2", "Disable 1 of 2"} {
		if !slices.Contains(labels, want) {
			t.Fatalf("joint menu has no %s: %q", want, labels)
		}
	}
	if slices.Contains(labels, "Open details") || slices.Contains(labels, "Edit configuration") {
		t.Fatalf("joint menu offers a single-tool action: %q", labels)
	}
	chooseToolMenu(t, menu, "Stop 1 of 2")
	msg, ok := results[len(results)-1].Cmd().(LanguageServerControlMsg)
	if !ok || msg.Subject != running.name || len(msg.Requests) != 1 || msg.Requests[0].Targets[0].ID != "first" {
		t.Fatalf("joint Stop acted on the wrong tools: %#v", results[len(results)-1].Cmd())
	}
	table.Marks().Toggle(rows[0].ID)
	table.Marks().Toggle(rows[1].ID)
	menu = s.RowMenu(s.rowTarget(rows[0].ID), func(r ui.EventResult) { results = append(results, r) }, func(string) tea.Cmd { return nil })
	// Only the running tool offers Disable; the other is a catalog
	// suggestion, which offers Remove instead.
	chooseToolMenu(t, menu, "Disable")
	if got := feedbackText(t, results[len(results)-1]); got != running.name+" is off in application settings." || table.Marks().Count() != 0 {
		t.Fatalf("joint Disable feedback = %q, marks = %d", got, table.Marks().Count())
	}
}

// Remove works on one row or on a selection, including catalog servers that
// Crude only suggests. A removed suggestion is off and leaves This project;
// All still lists it with Enable. A mixed selection keeps Remove and acts on
// the rows it applies to.
func TestLanguageToolRemoveOneOrManyRows(t *testing.T) {
	m, h, custom := customToolHarness(t, true, 120, 30)
	s := h.surface
	table := s.lsp.table
	var suggestions []string
	for _, row := range table.Rows() {
		if tool := s.lsp.rows[row.ID]; tool.catalogOnly() && len(suggestions) < 2 {
			s.lsp.setEnabled(tool.servers, true)
			suggestions = append(suggestions, row.ID)
		}
	}
	s.SetModel(m)
	if len(suggestions) != 2 {
		t.Fatalf("catalog suggestions = %q", suggestions)
	}
	var results []ui.EventResult
	apply := func(r ui.EventResult) { results = append(results, r) }
	one := s.LanguageToolActions(LanguageToolActionsMsg{Target: m, ToolID: suggestions[0]}, apply)
	if labels := menuLabels(one); !slices.Contains(labels, "Remove") || slices.Contains(labels, "Disable") {
		t.Fatalf("catalog suggestion menu = %q", labels)
	}
	// Two suggestions and a server you added: one Remove for all three.
	for _, id := range append(slices.Clone(suggestions), custom) {
		table.Marks().Toggle(id)
	}
	menu := s.RowMenu(s.rowTarget(custom), apply, func(string) tea.Cmd { return nil })
	chooseToolMenu(t, menu, "Remove")
	if got := feedbackText(t, results[len(results)-1]); got != "Removed 3 tools. To use them again, choose All, then Enable." {
		t.Fatalf("joint Remove feedback = %q", got)
	}
	if _, kept := m.lspLanguages["custom-fixture"]; kept || table.Marks().Count() != 0 {
		t.Fatal("joint Remove kept the server you added or the selection")
	}
	s.SetModel(m)
	for _, id := range suggestions {
		tool, listed := s.lsp.rows[id]
		if !listed || !s.lsp.hasToolAction(tool, "enable") || s.lsp.hasToolAction(tool, "remove") {
			t.Fatalf("All does not offer Enable for removed %s", id)
		}
	}
}
