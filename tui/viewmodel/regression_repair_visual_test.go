package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/agentstate"
)

// Native scripts/tuishot.sh journey, sequentially at 160x40 and 80x24.
// F2 opens Problems; Down/Right/End read its full message; F4 observes.
// F3 seeds a draft; ordinary Escape/Ctrl+Z clear and restore it.
// F5 opens Language Tools; wheel, F6, move outside, F6 verifies retained scroll.
// F9 checks the observations and exits. No provider or user data is used.
func TestRegressionRepairVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_REGRESSION_REPAIR") != "1" {
		t.Skip("requires the dedicated terminal capture workflow")
	}
	app := newFullTestApp(t)
	ws := wsOf(app)
	ws.Logger = stubLogger{}
	restrictSyntheticFixture(t, app, t.TempDir())
	app.AddOrchestrator("draft-owner")
	app.ActiveSession = workspace.NewSession("draft-owner", t.TempDir(), nil, stubLogger{})
	ws.SessionsByAgent = map[string]*workspace.Session{"draft-owner": app.ActiveSession}
	app.maybeHydrateComposerDraft()
	ws.AgentMgr.AddOrchestrator("errand-fixture", agentstate.New("errand-fixture", nil, nil))
	ws.SessionsByAgent["errand-fixture"] = &workspace.Session{
		SessionID: "errand-fixture", AgentID: "errand-fixture",
		Settings: &workspace.SessionSettingsState{Effective: setting.Settings{SessionMainAgent: "errand"}},
	}
	app.AgentView.SetHidden("errand-fixture", true)
	app.setActivity(activityAgents, true)
	requireErrandAbsentFromAgentList(t, app)
	path := filepath.Join(app.ws.RootPath(), "example.go")
	app.applyLSPDiagnostics(path, insight.Diagnostics{
		ID: "visual-problem", State: insight.Current, Freshness: insight.FreshCurrent,
		Diagnostics: []insight.LSPDiagnostic{{
			Line: 14, Col: 0, Severity: insight.DiagError, Source: "compiler",
			Message: strings.Repeat("The declaration is not valid. Remove this text or replace it with a declaration. ", 32) + "FINAL_SENTENCE.",
		}},
	})
	model := &regressionRepairVisualModel{App: app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	result := fmt.Sprintf("REGRESSION_REPAIR expanded=%v clear=%v undo=%v scroll=%v\n",
		model.expanded, model.cleared, model.undone, model.scrolled)
	if path := os.Getenv("CRUDE_REGRESSION_REPAIR_RESULT"); path != "" {
		if err := os.WriteFile(path, []byte(result), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !model.expanded || !model.cleared || !model.undone || !model.scrolled {
		t.Fatal(result)
	}
}

const regressionRepairDraft = "Keep this draft after Escape.\nUndo restores the complete text."

type regressionRepairVisualModel struct {
	captureShell
	expanded, cleared, undone, scrolled bool
	scrollBefore                        int
}

func (m *regressionRepairVisualModel) Init() tea.Cmd { return tickCmd() }
func (m *regressionRepairVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			if os.Getenv("CRUDE_VISUAL_PROBLEMS_EDGE") == "1" {
				for i, file := range []string{"control.go", "page.go"} {
					m.App.applyLSPDiagnostics(filepath.Join(m.App.ws.RootPath(), file), insight.Diagnostics{
						ID: "edge-" + file, State: insight.Current, Freshness: insight.FreshCurrent,
						Diagnostics: []insight.LSPDiagnostic{{Line: 58 + 80*i, Col: 22, Severity: insight.DiagWarning, Source: "checker", Message: "Check the text at the end of this row."}},
					})
				}
			}
			m.App.toggleWorkspacePanel(termdock.PanelProblems)
			return m, nil
		case tea.KeyF3:
			if m.App.terminals.dock != nil && m.App.terminals.dock.IsOpen() {
				m.App.toggleWorkspacePanel(termdock.PanelProblems)
			}
			m.App.composer.input.SetInput(regressionRepairDraft)
			m.App.setFocusInput()
			return m, nil
		case tea.KeyF4:
			m.expanded = m.expanded || strings.Contains(ansi.Strip(m.View().RenderContent()), "FINAL_SENTENCE.")
			return m, nil
		case tea.KeyF5:
			m.App.openWorkspaceSettings()
			fw := m.App.activeSettingsPage()
			if body := fw; body != nil {
				for i, category := range body.Model().Categories() {
					if category.Name == "Language Tools" {
						body.Model().SelectCategory(i)
						break
					}
				}
				body.SetModel(body.Model())
				if frame := settingsHostForTest(m.App, fw); frame != nil {
					frame.MarkLayout()
				}
				m.App.markSettingsChanged(fw)
			}
			return m, nil
		case tea.KeyF6:
			m.View()
			if fw := m.App.activeSettingsPage(); fw != nil {
				if frame := settingsHostForTest(m.App, fw); frame != nil {
					if table, ok := frame.Component(fw.ControlID("settings/language-servers/table")).(*ui.Table); ok {
						offset := table.Scroll().Offset()
						if m.scrollBefore > 0 && offset == m.scrollBefore {
							m.scrolled = true
						}
						m.scrollBefore = offset
					}
				}
			}
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if key, ok := msg.(tea.KeyPressMsg); ok {
		if key.Code == tea.KeyEsc && m.App.composer.input.Value() == "" {
			m.cleared = true
		}
		if key.Code == 'z' && key.Mod.Contains(tea.ModCtrl) && m.cleared && m.App.composer.input.Value() == regressionRepairDraft {
			m.undone = true
		}
	}
	return m, cmd
}

// TestProblemsEdgeVisual opens a dock with right-aligned counts and source
// positions. It does not depend on a language server being installed.
func TestProblemsEdgeVisual(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_PROBLEMS_EDGE") != "1" {
		t.Skip("dedicated terminal capture")
	}
	app, _ := newRealShellApp(t)
	paneJourneySize(app, 114, 32)
	openEditorTabs(t, app, "menu.go")
	program := tea.NewProgram(&regressionRepairVisualModel{App: app}, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ansi.Strip(app.View().RenderContent()), "control.go") {
		t.Fatal("problem rows not mounted")
	}
}
