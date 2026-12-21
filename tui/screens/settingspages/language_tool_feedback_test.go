package settingspages

import (
	"testing"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
)

func customToolHarness(t *testing.T, enabled bool, w, h int) (*Model, *editorHarness, string) {
	t.Helper()
	cfg := setting.DefaultLSP()
	cfg.Languages["custom-fixture"] = setting.LSPLanguage{
		Enabled: enabled, Command: "custom-server", Extensions: []string{".fixture"}, LanguageID: "fixture",
	}
	m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	m.SelectCategory(catLanguageServers)
	harness := newEditorHarness(t, m, w, h)
	harness.surface.lsp.setScope(harness.surface.lsp.all)
	for id, tool := range harness.surface.lsp.rows {
		if tool.command == "custom-server" {
			return m, harness, id
		}
	}
	t.Fatal("custom tool row is missing")
	return nil, nil, ""
}

func feedbackText(t *testing.T, result ui.EventResult) string {
	t.Helper()
	if result.Cmd == nil {
		t.Fatal("the action gave no feedback")
	}
	msg, ok := result.Cmd().(LanguageToolFeedbackMsg)
	if !ok {
		t.Fatalf("feedback = %T", result.Cmd())
	}
	return msg.Text
}

func menuLabels(menu *ui.ContextMenuState) []string {
	var labels []string
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			labels = append(labels, item.Label)
		}
	}
	return labels
}

// A saved language change reaches the project plan after the core checks the
// project again. This project follows it without a manual Refresh.
func TestSavedLanguageChangeFollowsTheProjectPlan(t *testing.T) {
	m, s, stub := codeToolsFixture(t)
	stub.inventory.Project = insight.AssemblyPlan{State: insight.AssemblyReady, Generation: 4}
	applyCodeToolsCommand(t, m, s, "settings.code-tools.refresh")
	if cmd := s.RefreshProjectAfterSave(); cmd != nil {
		t.Fatal("a save without a language change read the tools again")
	}
	s.lsp.setEnabled([]lspServer{{id: "go", builtin: true}}, false)
	save, ok := m.PrepareSave()
	if !ok || len(save.Edits) == 0 {
		t.Fatal("the switch did not save")
	}
	if _, ok := s.SettleSave(m, nil); !ok {
		t.Fatal("save did not settle")
	}
	reads := stub.reads
	cmd := s.RefreshProjectAfterSave()
	if cmd == nil {
		t.Fatal("the saved language change did not check the project again")
	}
	if s.lsp.loading() || m.codeTools.notice != "" {
		t.Fatal("the background check replaced the page's loading state or notice")
	}
	// The core has not published the new plan yet: keep checking.
	next := m.applyCodeToolsResult(cmd().(CodeToolsResultMsg))
	if next == nil || stub.reads != reads+1 {
		t.Fatal("an unchanged plan stopped the checks")
	}
	stub.inventory.Project = insight.AssemblyPlan{State: insight.AssemblyReady, Generation: 5}
	if again := m.applyCodeToolsResult(next().(CodeToolsResultMsg)); again != nil {
		t.Fatal("the new plan did not end the checks")
	}
	if m.codeTools.inventory.Project.Generation != 5 || m.codeTools.planChecks != 0 {
		t.Fatalf("plan = %+v", m.codeTools.inventory.Project)
	}
}
