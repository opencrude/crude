package settingspages

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestMarkdownHeadingChoices(t *testing.T) {
	for _, width := range []int{44, 120} {
		th := theme.DefaultDark()
		m := New(th, setting.App{}, nil)
		m.SelectCategory(catEditor)
		body := NewSurface(th, m)
		host := ui.NewHost(th, body)
		body.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
		host.Resize(width, 21)
		host.Layout()
		body.FocusForm()
		if !body.form.FocusField("markdown-headings") {
			t.Fatal("missing heading setting")
		}
		host.MarkLayout()
		host.Layout()
		if got := m.Edits(); len(got) != 0 {
			t.Fatalf("opening pins preferences: %v", got)
		}
		for _, want := range []string{"osc66", "graphics", "text"} {
			for _, code := range []rune{tea.KeyEnter, tea.KeyDown, tea.KeyEnter} {
				host.Handle(tea.KeyPressMsg{Code: code})
				host.Layout()
			}
			got := m.Edits()
			if len(got) != 1 || strings.Join(got[0].Path, ".") != "editor.markdown_headings" || string(got[0].After) != `"`+want+`"` {
				t.Fatalf("width %d: want %s, got %+v", width, want, got)
			}
		}
	}
}

func TestMarkdownHeadingWorkspaceOverride(t *testing.T) {
	app := setting.App{Editor: setting.Editor{MarkdownHeadings: setting.MarkdownHeadingsText}}
	stored := setting.WorkspaceOverrides{Editor: []byte(`{"tab_size":8}`)}
	m := NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(app, stored), nil, setting.ScopeWorkspace, app, stored)
	if len(m.Edits()) != 0 || m.value(catEditor, "markdown-headings") != setting.MarkdownHeadingsText {
		t.Fatal("opening the workspace did not inherit Standard text")
	}
	m.SetValueForTest(catEditor, "markdown-headings", setting.MarkdownHeadingsAuto)
	got := setting.MergeAppWorkspace(app, m.Overrides()).Editor
	if got.MarkdownHeadingsOrDefault() != setting.MarkdownHeadingsAuto || got.TabSize != 8 {
		t.Fatalf("explicit Automatic must override Standard text without changing tab size: %+v", got)
	}
}
