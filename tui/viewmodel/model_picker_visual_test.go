package viewmodel

import (
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/sessionsettings"
	"crude/types/setting"
	"crude/workspace"
)

// TestModelPickerVisualAcceptance opens the real session picker with a
// deterministic account response. Set CRUDE_VISUAL_MODEL_FETCH=1 to hold
// an overflowing result until F5. Use scripts/tuishot and F9 to finish.
func TestModelPickerVisualAcceptance(t *testing.T) {
	mode := os.Getenv("CRUDE_VISUAL_MODEL_PICKER")
	if mode == "" {
		t.Skip("dedicated terminal capture")
	}
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(w *workspace.Workspace) {
		settings := w.AppDefaults()
		settings.UI.UseNerdFont = new(mode == "nerd" || mode == "touch")
		w.SetAppDefaults(settings)
	})
	sh := newRemoteJourneyShell(t, runtime, t.TempDir())
	remoteJourneyCreate(t, sh)
	app := sh.app
	app.setTouch(mode == "touch")
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	app.openSessionSettings()
	screen := app.sessionSettings()
	req := screen.OpenModelPicker("default")().(sessionsettings.FetchModelsMsg)
	hold := os.Getenv("CRUDE_VISUAL_MODEL_FETCH") == "1"
	var models []setting.ModelEntry
	for _, name := range []string{"unknown-model", "decision-small", "chat-long", "gpt-6.2-astra", "gpt-6.3-astra", "image-only", "test-model", "media-large"} {
		m := setting.ModelEntry{ID: name, ContextWindow: 1100000, MaxOutput: 128000, InputPrice: 2e-6, OutputPrice: 10e-6, Modalities: []string{"image", "pdf"}, SupportsTools: true}
		switch name {
		case "unknown-model":
			m = setting.ModelEntry{ID: name}
		case "decision-small":
			m.Decision = !hold
			m.ContextWindow, m.MaxOutput, m.InputPrice, m.OutputPrice = 32000, 8000, 0.1e-6, 0.5e-6
		case "chat-long":
			m.ContextWindow, m.MaxContextWindow = 272000, 872000
		case "gpt-6.3-astra":
			m.Modalities = []string{"image", "pdf", "audio"}
			m.ContextWindow, m.InputPrice, m.OutputPrice = 1000000, 8e-6, 40e-6
		case "image-only":
			m = setting.ModelEntry{ID: name, Modalities: []string{"image"}, InputPrice: 5e-6, OutputPrice: 10e-6}
		case "media-large", "test-model":
			m.Modalities = []string{"image", "pdf", "video", "audio"}
		}
		models = append(models, m)
	}
	model := &modelPickerCapture{App: app}
	if hold {
		for c := 'a'; c <= 'z'; c++ {
			models = append(models, setting.ModelEntry{ID: "model-" + string(c), ContextWindow: 128000, SupportsTools: true})
		}
		model.result = &sessionSettingsModelsResultMsg{target: screen, providerID: req.ProviderID, accountID: req.AccountID, generation: req.Generation, models: models}
	} else {
		screen.ApplyModelsForAccount(req.ProviderID, req.AccountID, req.Generation, models)
	}
	projection := app.activeSessionDeck()
	projection.deckFocus = sessionsettings.ScreenID
	projection.deckHost.MarkLayout()
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	defer installDetachedMessageSinkForTest(app, program.Send)()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if !model.finished {
		t.Fatal("model picker capture did not finish")
	}
}

type modelPickerCapture struct {
	captureShell
	result   *sessionSettingsModelsResultMsg
	finished bool
}

func (m *modelPickerCapture) Init() tea.Cmd { return tickCmd() }

func (m *modelPickerCapture) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF5:
			if m.result != nil {
				msg, m.result = *m.result, nil
			}
		case tea.KeyF9:
			m.finished = m.App.sessionSettings() != nil && m.result == nil
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
