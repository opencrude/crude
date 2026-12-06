package viewmodel

import (
	"strings"
	"testing"

	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

// A floating Errand request from another session waits while Settings is
// open, appears when Settings closes, and stores its answer's attachments in
// the asking session, never in the active session or its composer. Inspect
// agent moves the same draft with its chips.
func TestBackgroundRequestAttachmentsStayWithTheAskingSession(t *testing.T) {
	app := newPromptFamilyApp(t)
	wsOf(app).Logger = stubLogger{}
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 160, Height: 40})
	alpha, beta := wsOf(app).SessionsByAgent["alpha"], wsOf(app).SessionsByAgent["beta"]
	alpha.RefStore = promptrefs.New(alpha.SessionID, t.TempDir(), nil)
	beta.RefStore = promptrefs.New(beta.SessionID, t.TempDir(), nil)
	alpha.Settings = &workspace.SessionSettingsState{Effective: setting.Settings{SessionMainAgent: "errand"}}
	app.switchToAgentView("beta")
	app.composer.input.SetInput("keep the other session draft")
	app.MinimizeAgent("alpha")
	app.syncAgentWindowTabs()
	app.openSettings(setting.ScopeApplication)
	if !app.overlayHost.IsOpen(ui.OverlayWorkspaceSettings) {
		t.Fatal("fixture did not open the Settings window")
	}

	app.enqueueAgentQuestions(agentPromptRequest{agentID: "alpha", blockID: "background-question", kind: agentPromptQuestions,
		questionsJSON: `[{"header":"Log","question":"Paste the failing log"}]`})
	if app.agents.prompt != nil || len(app.agents.prompts) != 1 {
		t.Fatal("a modal request opened over the Settings window")
	}
	app.overlayHost.Close(ui.OverlayWorkspaceSettings)
	state := app.agents.prompt
	if state == nil || state.inline || state.question == nil {
		t.Fatal("the background Errand request did not open as a floating prompt after Settings closed")
	}
	if fw := app.windowManager.Focused(); fw == nil || fw.ID != string(ui.OverlayAgentPrompt) {
		t.Fatal("the request that opened when Settings closed does not have keyboard focus")
	}
	questionDockPaint(app)
	log := "BACKGROUND_LOG_MARKER\n" + strings.Repeat("frame at worker.go:17\n", 40)
	questionDockSend(t, app, tea.PasteMsg{Content: log})

	composer := state.question.CurrentComposer()
	if composer == nil || len(composer.ReferencedIDs()) != 1 {
		t.Fatalf("the floating answer did not attach the paste: %q", composer.Value())
	}
	if refs := alpha.RefStore.ListReferences(); len(refs) != 1 || !strings.Contains(refs[0].Content, "BACKGROUND_LOG_MARKER") {
		t.Fatalf("the attachment is not stored in the asking session: %d", len(refs))
	}
	if refs := beta.RefStore.ListReferences(); len(refs) != 0 {
		t.Fatalf("the active session received %d attachments of another session's request", len(refs))
	}
	if app.composer.input.Value() != "keep the other session draft" || len(app.composer.input.ReferencedIDs()) != 0 {
		t.Fatalf("the active composer changed: %q", app.composer.input.Value())
	}

	clickPresentedPromptText(t, app, "Inspect agent")
	if app.agents.prompt != nil || !state.inline || app.AgentView.ActiveID() != "alpha" {
		t.Fatal("Inspect agent did not move the request into the asking agent's deck")
	}
	if state.question.CurrentComposer() != composer || len(composer.ReferencedIDs()) != 1 {
		t.Fatal("Inspect agent lost the answer draft or its attachment")
	}
	result := state.question.Result()
	if ids := result.References["1"]; len(ids) != 1 || ids[0] != composer.ReferencedIDs()[0] {
		t.Fatalf("the answer does not carry its attachment: %+v", result.References)
	}
}
