package settingspages

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/setting"
)

func analysisModel(app setting.App, stored setting.WorkspaceOverrides) *Model {
	return NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(app, stored), nil, setting.ScopeWorkspace, app, stored)
}

func TestWorkspaceAnalysisTrustNativeForm(t *testing.T) {
	for _, size := range []ui.Size{{W: 160, H: 38}, {W: 80, H: 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m := analysisModel(setting.App{}, setting.WorkspaceOverrides{})
			m.SelectCategory(catLSP)
			s := NewSurface(theme.DefaultDark(), m)
			frame := ui.NewWindowFrameWidget(theme.DefaultDark(), "trust-settings", ui.FrameWindow, "Settings", s, nil, true, size.W, size.H)
			s.SetFocusHandler(frame.Focus)
			host := frame.Host()
			host.Resize(size.W, size.H)
			host.Layout()
			s.form.FocusFirst()
			s.FocusForm()
			host.Layout()
			if m.categories[catLSP].Form.Fields()[0].ID != "analysis.trust" || s.form.HelpField() == nil || s.form.HelpField().ID != "analysis.trust" {
				t.Fatal("Trust is not the first control")
			}
			field := m.fieldAt(catLSP, "analysis.trust")
			if field.Type != ui.FieldCycle || field.Style != ui.StyleSegmented || field.ReadOnly ||
				len(field.Options) != 3 || field.Options[0].Label != "Ask when the folder opens" || field.Options[1].Label != "Restricted" || field.Options[2].Label != "Trusted" {
				t.Fatalf("not the native three-choice Trust control: %+v", field)
			}
			buf := surface.NewCellBuffer(size.W, size.H)
			host.Paint(buf)
			plain := bufferPlain(buf)
			ask := "Ask when the folder opens"
			for _, text := range []string{"Trust", ask} {
				if !strings.Contains(plain, text) {
					t.Fatalf("missing %q:\n%s", text, plain)
				}
			}
			if size.W == 160 && !strings.Contains(plain, "Trusted") {
				t.Fatalf("wide form omitted the Trusted choice:\n%s", plain)
			}
			if hint := s.FieldHint(host.Focused()); !strings.HasPrefix(hint, "Restricted blocks project tools.") ||
				strings.Contains(plain, "Restricted blocks project tools.") {
				t.Fatalf("Trust help did not move to shared guidance: %q", hint)
			}
			if m.AppSettings().Analysis.Trust != setting.AnalysisUndecided || m.hasUnsavedPreferences() || len(m.Edits()) != 0 {
				t.Fatal("opening Trust changed its default or dirtied preferences")
			}
			if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyRight}); !result.Handled {
				t.Fatal("human keyboard choice was not handled")
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
			host.MarkLayout()
			host.Layout()
			host.Paint(buf)
			wantChoice := "Trusted"
			if m.AppSettings().Analysis.Trust != setting.AnalysisTrusted ||
				!strings.Contains(bufferPlain(buf), wantChoice) || !m.categoryDirty(catLSP) {
				t.Fatalf("choice not collected and painted:\n%s", bufferPlain(buf))
			}
			edits := m.Edits()
			if len(edits) != 1 || strings.Join(edits[0].Path, ".") != "analysis.trust" ||
				string(edits[0].After) != `"trusted"` {
				t.Fatalf("Trust wrote unrelated leaves: %+v", edits)
			}
			msg, ok := m.PrepareSave()
			if !ok || msg.Scope != setting.ScopeWorkspace || len(msg.Edits) != 1 {
				t.Fatalf("bad scoped save: %+v", msg)
			}
			m.FinishSave(errors.New("fixture persistence failure"))
			if !m.categoryDirty(catLSP) || m.SaveError() == "" {
				t.Fatal("failed save lost the trust draft")
			}
		})
	}
}

func TestApplicationAnalysisTrustCannotGrant(t *testing.T) {
	app := setting.App{Analysis: setting.WorkspaceAnalysis{Trust: setting.AnalysisTrusted}}
	stored := setting.WorkspaceOverrides{Analysis: json.RawMessage(`{"trust":"trusted"}`)}
	m := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, stored)
	m.SelectCategory(catLSP)
	s := NewSurface(theme.DefaultDark(), m)
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(140, 32)
	host.Layout()
	buf := surface.NewCellBuffer(140, 32)
	host.Paint(buf)
	if !strings.Contains(bufferPlain(buf), "Workspace only") || strings.Contains(bufferPlain(buf), "Trusted") {
		t.Fatal("application page exposes a trust grant", bufferPlain(buf))
	}
	if field := m.fieldAt(catLSP, "analysis.trust"); !field.ReadOnly || len(field.Options) != 0 {
		t.Fatal("application Trust is editable")
	}
	m.SetValueForTest(catLSP, "analysis.trust", "trusted")
	m.SetValueForTest(catEditor, "tab-size", "8")
	for _, edit := range m.Edits() {
		if edit.Path[0] == "analysis" {
			t.Fatal("application writes carried a grant", edit)
		}
	}
	if m.AppSettings().Analysis.Trust != setting.AnalysisUndecided || !m.workspaceOverridesPage(catLSP) || m.workspaceOverridesPage(catLanguageServers) {
		t.Fatal("application grant or workspace page marker is wrong")
	}
	reset, _ := m.PageResetEdits()
	for _, edit := range reset {
		if edit.Path[0] == "analysis" {
			t.Fatal("application reset writes analysis")
		}
	}
}

func TestAnalysisScopeAndSearch(t *testing.T) {
	stored := setting.WorkspaceOverrides{Analysis: json.RawMessage(`{"trust":"trusted"}`)}
	m := analysisModel(setting.App{}, stored)
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace, setting.ScopeApplication, setting.ScopeWorkspace} {
		m.SetScope(scope)
		f := m.fieldAt(catLSP, "analysis.trust")
		if f.ReadOnly != (scope == setting.ScopeApplication) || m.hasUnsavedPreferences() || len(m.Edits()) != 0 {
			t.Fatalf("scope change created an editable app grant or dirty form: %s %+v", scope, m.Edits())
		}
		if scope == setting.ScopeWorkspace && m.AppSettings().Analysis.Trust != setting.AnalysisTrusted {
			t.Fatal("workspace scope lost the workspace grant")
		}
	}
	for _, query := range []string{"Trust", "analysis.trust", "Ask when the folder opens", "Restricted", "Trusted"} {
		if !slices.Contains(searchPages(m, query), catLSP) {
			t.Fatalf("%q did not find Code Intelligence", query)
		}
	}
}

func TestAnalysisScopeDoesNotReauthorizeAStoredButBlockedGrant(t *testing.T) {
	stored := setting.WorkspaceOverrides{
		Analysis: json.RawMessage(`{"trust":"trusted"}`), AnalysisRootIdentity: "old-directory",
	}
	// The core observed a different or unavailable directory and resolved the
	// current effective choice to Undecided. The form cannot undo that
	// adjudication by re-merging raw persisted choices during a scope round trip.
	m := NewScoped(theme.DefaultDark(), setting.App{Analysis: setting.DefaultWorkspaceAnalysis()}, nil,
		setting.ScopeWorkspace, setting.App{}, stored)
	m.SetScope(setting.ScopeApplication)
	m.SetScope(setting.ScopeWorkspace)
	if m.AppSettings().Analysis.Trust != setting.AnalysisUndecided || len(m.Edits()) != 0 {
		t.Fatal("form scope re-merged a root-blocked stored grant as current execution trust")
	}
	// An application observation, even with a forged application value and a
	// remembered workspace overlay, cannot supply a verified workspace policy.
	m = NewScoped(theme.DefaultDark(), setting.App{Analysis: setting.WorkspaceAnalysis{Trust: setting.AnalysisTrusted}}, nil,
		setting.ScopeApplication, setting.App{}, stored)
	m.SetScope(setting.ScopeWorkspace)
	if m.AppSettings().Analysis.Trust != setting.AnalysisUndecided || len(m.Edits()) != 0 {
		t.Fatal("application-to-workspace scope switch synthesized execution authority")
	}
}

func TestAnalysisResetAndRebaseOwnership(t *testing.T) {
	// Even an invalid application-owned grant can never become the reset parent.
	app := setting.App{Analysis: setting.WorkspaceAnalysis{Trust: setting.AnalysisTrusted}}
	stored := setting.WorkspaceOverrides{
		Analysis: json.RawMessage(`{"trust":"trusted"}`),
		LSP:      json.RawMessage(`{"enabled":false,"languages":{"go":{"enabled":false}}}`),
	}
	m := analysisModel(app, stored)
	m.SelectCategory(catLSP)
	m.SetValueForTest(catAppearance, "sidebar-width", "45")
	reset, ok := m.PageResetEdits()
	if !ok {
		t.Fatal("Code Intelligence reset unavailable")
	}
	nextStored := applyResetToOverrides(t, stored, reset)
	if len(nextStored.Analysis) != 0 || !strings.Contains(string(nextStored.LSP), `"languages"`) {
		t.Fatal("reset kept analysis or removed the server inventory", nextStored)
	}
	next := m.SectionResetModel(app, setting.MergeAppWorkspace(app, nextStored), nextStored, catLSP)
	if next.AppSettings().Analysis.Trust != setting.AnalysisUndecided || next.AppSettings().UI.SidebarWidth != 45 {
		t.Fatal("reset inherited application trust or consumed unrelated draft")
	}
	for _, edit := range next.Edits() {
		if edit.Path[0] == "analysis" || edit.Path[0] == "lsp" {
			t.Fatal("reset replayed the old page draft", edit)
		}
	}

	// An unrelated committed reset retains pending Trust.
	m = analysisModel(setting.App{}, setting.WorkspaceOverrides{})
	m.SetValueForTest(catLSP, "analysis.trust", "trusted")
	m.SelectCategory(catEditor)
	next = m.SectionResetModel(setting.App{}, setting.MergeAppWorkspace(setting.App{}, setting.WorkspaceOverrides{}), setting.WorkspaceOverrides{}, catEditor)
	if next.AppSettings().Analysis.Trust != setting.AnalysisTrusted || !next.hasUnsavedPreferences() {
		t.Fatal("unrelated reset consumed off-page Trust")
	}
	saved := next.Overrides()
	clean := next.SavedModel(setting.App{}, setting.MergeAppWorkspace(setting.App{}, saved), saved)
	if clean.hasUnsavedPreferences() || len(clean.Edits()) != 0 || clean.AppSettings().Analysis.Trust != setting.AnalysisTrusted {
		t.Fatal("saved Trust was not rebased cleanly")
	}
}

func TestAnalysisTrustControlAdmissionIncludesOffPageDraft(t *testing.T) {
	m := analysisModel(setting.App{}, setting.WorkspaceOverrides{})
	m.SelectCategory(catLSP)
	s := NewSurface(theme.DefaultDark(), m)
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(140, 32)
	host.Layout()
	id := ui.NewID(WorkspaceSettingsFormID, "analysis.trust")
	if _, path := s.controlField(id); path != "analysis.trust" {
		t.Fatal("Trust does not have its canonical path", path)
	}
	for _, verb := range []string{"set_value", "select"} {
		desc, err := host.DescribeControl(id, ui.ControlOperation{Verb: verb, ItemID: "trusted", Value: json.RawMessage(`"trusted"`)})
		if err != nil {
			t.Fatal(err)
		}
		effect, human, err := s.ControlMetadata(id, desc.ID)
		if err != nil || !human || effect != control.Authority || s.ControlValueAllowed(id) {
			t.Fatal("generic Trust operation admitted", verb, effect, human, err)
		}
	}
	before := s.ControlEditGeneration()
	m.SetValueForTest(catLSP, "analysis.trust", "trusted")
	m.SelectCategory(catEditor)
	s.syncModel()
	host.MarkLayout()
	host.Layout()
	if s.ControlEditGeneration() <= before {
		t.Fatal("off-page draft did not fence controls")
	}
	if effect, human, err := s.ControlMetadata(WorkspaceSettingsResetID, "settings.reset"); err != nil || !human || effect != control.Authority {
		t.Fatal("page reset was admitted for agents", effect, human, err)
	}
	// Ordinary fields remain ordinary.
	effect, human, err := s.ControlMetadata(ui.NewID(WorkspaceSettingsFormID, "tab-size"), "form.changed")
	if err != nil || human || effect != control.Write {
		t.Fatal("ordinary field stopped being editable", effect, human, err)
	}
}

func TestAnalysisTrustSurvivesServerResetAndBack(t *testing.T) {
	m := analysisModel(setting.App{}, setting.WorkspaceOverrides{})
	m.SetValueForTest(catLSP, "analysis.trust", "trusted")
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catLanguageServers)
	s.syncModel()
	s.lsp.begin("go")
	s.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.reset"})
	if m.AppSettings().Analysis.Trust != setting.AnalysisTrusted {
		t.Fatal("server Restore default changed Trust")
	}
	s.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.cancel"})
	if m.AppSettings().Analysis.Trust != setting.AnalysisTrusted {
		t.Fatal("leaving the server editor changed Trust")
	}
}

func TestInvalidAnalysisTrustBlocksSave(t *testing.T) {
	m := analysisModel(setting.App{}, setting.WorkspaceOverrides{})
	m.SetValueForTest(catLSP, "analysis.trust", "unrestricted")
	if _, ok := m.PrepareSave(); ok || m.Saving() || m.SaveError() == "" {
		t.Fatal("invalid trust escaped the native form validator")
	}
}

func TestAnalysisChoiceRemovalAndLaterChoice(t *testing.T) {
	stored := setting.WorkspaceOverrides{Analysis: json.RawMessage(`{"trust":"trusted"}`)}
	m := analysisModel(setting.App{}, stored)
	m.SetValueForTest(catLSP, fieldAnalysisTrust, "")
	edits := m.Edits()
	if len(edits) != 1 || !slices.Equal(edits[0].Path, []string{"analysis"}) || edits[0].After != nil {
		t.Fatalf("Ask must remove the analysis object: %+v", edits)
	}
	cleared := applyResetToOverrides(t, stored, edits)
	if len(cleared.Analysis) != 0 {
		t.Fatalf("choice remained stored: %s", cleared.Analysis)
	}
	for _, choice := range []string{"restricted", "trusted"} {
		m.SetValueForTest(catLSP, fieldAnalysisTrust, choice)
		updated := applyResetToOverrides(t, stored, m.Edits())
		if string(updated.Analysis) != `{"trust":"`+choice+`"}` {
			t.Fatalf("later %s choice not stored: %s", choice, updated.Analysis)
		}
	}
	unchanged := analysisModel(setting.App{}, setting.WorkspaceOverrides{})
	if len(unchanged.Edits()) != 0 {
		t.Fatalf("unchanged Ask produced edits: %+v", unchanged.Edits())
	}
}
