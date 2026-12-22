package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/tui/screens/sessionsettings"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellheader"
	"crude/types/setting"
	"crude/workspace"
)

// TestModelPickerVisualAcceptance opens a real picker with deterministic
// catalog metadata. CRUDE_VISUAL_MODEL_SURFACE selects session (default),
// settings or header. Session can hold an overflowing result until F5
// with CRUDE_VISUAL_MODEL_FETCH=1. Use scripts/tuishot and F9 to finish.
func TestModelPickerVisualAcceptance(t *testing.T) {
	mode := os.Getenv("CRUDE_VISUAL_MODEL_PICKER")
	if mode == "" {
		t.Skip("dedicated terminal capture")
	}
	model := newModelPickerCapture(t, mode, os.Getenv("CRUDE_VISUAL_MODEL_SURFACE"), os.Getenv("CRUDE_VISUAL_MODEL_FETCH") == "1")
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	model.App.SetProgram(program)
	defer installDetachedMessageSinkForTest(model.App, program.Send)()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if model.failure != nil {
		t.Fatal(model.failure)
	}
	if !model.finished {
		t.Fatal("model picker capture did not finish")
	}
}

func TestModelPickerFixtureOpensSettings(t *testing.T) {
	model := newModelPickerCapture(t, "plain", "settings", false)
	for _, w := range []int{38, 120} {
		if !model.opened {
			_, cmd := model.Update(tea.WindowSizeMsg{Width: w, Height: 27})
			if model.failure != nil {
				t.Fatal(model.failure)
			}
			runAppCommand(t, model.App, cmd)
		} else {
			paneJourneySize(model.App, w, 27)
		}
		display := ansi.Strip(model.App.View().RenderContent())
		for _, want := range []string{"Studio Reasoner", "Cache/1M", "$0.20"} {
			if !strings.Contains(display, want) {
				t.Fatalf("width %d: rendered settings model picker missing %q:\n%s", w, want, display)
			}
		}
	}
}

func TestModelPickerUsesAvailablePaneBeforeClipping(t *testing.T) {
	for _, screen := range []string{"session", "header", "settings"} {
		t.Run(screen, func(t *testing.T) {
			model := newModelPickerCapture(t, "nerd", screen, false)
			for _, w := range []int{160, 80, 200} {
				if !model.opened {
					_, cmd := model.Update(tea.WindowSizeMsg{Width: w, Height: 38})
					if model.failure != nil {
						t.Fatal(model.failure)
					}
					runAppCommand(t, model.App, cmd)
				} else {
					paneJourneySize(model.App, w, 38)
				}
				display := ansi.Strip(model.App.View().RenderContent())
				want := []string{"Cache/1M", "$0.025"}
				if w > 80 {
					want = append(want, "Northstar Multimodal Instruct Preview", "northstar/northstar-multimodal-instruct-2026-12")
				} else {
					want = append(want, "2026-12")
				}
				for _, label := range want {
					if !strings.Contains(display, label) {
						t.Fatalf("width %d missing %q:\n%s", w, label, display)
					}
				}
			}
		})
	}
}

func newModelPickerCapture(t *testing.T, mode, screen string, hold bool) *modelPickerCapture {
	t.Helper()
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(w *workspace.Workspace) {
		settings := w.AppDefaults()
		settings.UI.UseNerdFont = new(mode == "nerd" || mode == "touch")
		settings.Agents.Categories = map[string]setting.Category{"default": {AccountID: "test", Model: "test-model"}}
		settings.Accounts = map[string]provider.Account{"test": {ID: "test", Label: "Studio", ProviderID: "openai", Connection: provider.Template{
			Name: "Studio", ProviderURL: "http://127.0.0.1:1", APIStandard: "openai", AuthType: provider.AuthProtocol,
		}}}
		w.SetAppDefaults(settings)
	})
	sh := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, sh)
	app := sh.app
	app.setTouch(mode == "touch")
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	models := modelPickerFixtureModels()
	if hold {
		for c := 'a'; c <= 'z'; c++ {
			models = append(models, setting.ModelEntry{ID: "model-" + string(c), ContextWindow: 128000, SupportsTools: true})
		}
	}
	return &modelPickerCapture{
		App:     app,
		surface: screen,
		agent:   id,
		models:  models,
		hold:    hold,
	}
}

func modelPickerFixtureModels() []setting.ModelEntry {
	return []setting.ModelEntry{
		{ID: "test-model", Name: "Studio Reasoner", ContextWindow: 272000, MaxContextWindow: 872000, MaxOutput: 128000, InputPrice: 2e-6, OutputPrice: 10e-6, CacheReadPrice: 0.2e-6, Modalities: []string{"image", "pdf"}, SupportsTools: true},
		{ID: "northstar/northstar-multimodal-instruct-2026-12", Name: "Northstar Multimodal Instruct Preview", ContextWindow: 1000000, MaxOutput: 128000, InputPrice: 8e-6, OutputPrice: 40e-6, CacheReadPrice: 0.025e-6, Modalities: []string{"image", "pdf", "video", "audio"}, SupportsTools: true},
		{ID: "cedar/cedar-search-32k-2026-11", Name: "Cedar Search 32K", ContextWindow: 32000, MaxOutput: 8000, OutputPrice: 0.5e-6, CacheReadPrice: 0.000125e-6, SupportsTools: true},
		{ID: "maple/fast-instruct-v3", Name: "Maple Fast Instruct", ContextWindow: 128000, InputPrice: 0.125e-6, Modalities: []string{"image"}},
		{ID: "decision-small", Decision: true, ContextWindow: 32000},
		{ID: "private-model-with-no-catalog-prices"},
	}
}

type modelPickerCapture struct {
	captureShell
	surface  string
	agent    string
	models   []setting.ModelEntry
	hold     bool
	result   *sessionSettingsModelsResultMsg
	opened   bool
	finished bool
	failure  error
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
			m.finished = m.opened && m.result == nil
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if _, ok := msg.(tea.WindowSizeMsg); ok && !m.opened {
		m.opened = true
		next, err := m.open()
		if err != nil {
			m.failure = err
			return m, tea.Quit
		}
		return m, tea.Batch(cmd, next)
	}
	return m, cmd
}

func (m *modelPickerCapture) open() (tea.Cmd, error) {
	switch m.surface {
	case "", "session":
		m.App.openSessionSettings()
		screen := m.App.sessionSettings()
		req := screen.OpenModelPicker("default")().(sessionsettings.FetchModelsMsg)
		if m.hold {
			m.result = &sessionSettingsModelsResultMsg{target: screen, providerID: req.ProviderID, accountID: req.AccountID, generation: req.Generation, models: m.models}
		} else {
			screen.ApplyModelsForAccount(req.ProviderID, req.AccountID, req.Generation, m.models)
		}
		projection := m.App.activeSessionDeck()
		projection.deckFocus = sessionsettings.ScreenID
		projection.deckHost.MarkLayout()
	case "settings":
		widget, _ := m.App.openSettingsAt(setting.ScopeApplication, settingsui.PageAgents, "")
		if widget == nil {
			return nil, fmt.Errorf("Agents Settings did not open")
		}
		fetch := widget.ShowMainAgent()
		if fetch == nil {
			return nil, fmt.Errorf("Main Agent settings did not request models")
		}
		req, ok := fetch().(settingsui.FetchModelsMsg)
		if !ok {
			return nil, fmt.Errorf("Main Agent did not open its model catalog")
		}
		_, _ = m.App.Update(settingsui.ModelsMsg{Target: req.Target, ProviderID: req.ProviderID, AccountID: req.AccountID, Generation: req.Generation, Models: m.models})
		// The Agent editor starts on Account; Model is its next field.
		m.App.paintShellFrame()
		_, tab := m.App.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		_, cmd := m.App.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		return tea.Batch(tab, cmd), nil
	case "header":
		m.App.openAgentSelector(shellheader.ActionMsg{Action: shellheader.ModelAction, TargetID: "agent:" + m.agent})
		menu := m.App.agents.headerMenu
		if menu == nil || m.App.LastContextMenu == nil || m.App.LastContextMenu.Title != "Model" {
			return nil, fmt.Errorf("the agent header model selector did not open")
		}
		m.App.applyHeaderModels(headerModelsMsg{target: menu, menu: m.App.LastContextMenu, account: menu.identity.AccountID, models: m.models})
	default:
		return nil, fmt.Errorf("unknown model picker surface %q", m.surface)
	}
	return nil, nil
}
