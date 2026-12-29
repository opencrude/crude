package viewmodel

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/voicecall"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/voicelink"
)

// The capture uses synthetic activity and never opens a microphone.
func TestVoiceVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_VOICE") == "" {
		t.Skip("requires tuishot")
	}
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	restrictSyntheticFixture(t, app, root)
	app.AddOrchestrator("voice-visual")
	app.registerOverlayHandlers()
	settings := app.ws.AppDefaults()
	settings.Theme.Preset = "midnight"
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		const sound = `"input_modalities":[{"type":"audio"}],"output_modalities":[{"type":"audio"}],"endpoints":[{"event_schema":"openai_realtime"}]`
		_, _ = fmt.Fprintf(w, `{"data":[{"id":"example/new-live-1","name":"Example: New Live 1",%s},{"id":"example/new-live-1-mini","name":"Example: New Live 1 Mini",%s}]}`, sound, sound)
	}))
	defer router.Close()
	settings.Accounts = map[string]provider.Account{"router": {
		ID: "router", Label: "OpenRouter", ProviderID: "openrouter", APIKey: "x",
		Connection: provider.Template{Name: "OpenRouter", ProviderURL: router.URL + "/api/v1", APIStandard: "openai", AuthType: provider.AuthBearer},
	}}
	if os.Getenv("CRUDE_VISUAL_VOICE") == "plain" {
		settings.UI.ShowIcons, settings.UI.UseNerdFont = new(false), new(false)
	}
	wsOf(app).SetBackendConfig(&session.Config{Accounts: settings.Accounts, AccountManager: provider.NewAccountManager(settings.Accounts, nil)}, root)
	wsOf(app).SetAppDefaults(settings)
	app.ApplyThemePreset(themePresetFromSettings(settings))
	app.voice = voiceFeature{seq: 1, activity: voicelink.ActivityConverse, agentID: "voice-visual", status: voicecall.Status{State: voicelink.StateHearing, Heard: "Show the latest changes"}}
	model := &voiceVisual{captureShell{App: app}}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	_, err := program.Run()
	app.StopAsyncIO()
	if err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("CRUDE_VISUAL_PROOF"); path != "" {
		if err := os.WriteFile(path, []byte("VOICE_PASS\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

type voiceVisual struct{ captureShell }

func (v *voiceVisual) Init() tea.Cmd { return tickCmd() }
func (v *voiceVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF4:
			a := v.App
			a.stopVoice()
			cfg := a.ws.AppDefaults()
			cfg.Accounts = map[string]provider.Account{"speech": {ID: "speech", Label: "Speech", ProviderID: "groq"}}
			a.applyReadingSettings(cfg)
			node := a.AgentView.ActiveNode()
			node.State.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: "sample", Role: conversation.RoleAssistant, Content: "The build passed. I saved the report in the project folder."})
			a.syncAgentMessages(node.ID, true)
			a.forceFrame()
			return v, nil
		case tea.KeyF2:
			v.App.voice.call = nil
			v.App.stopVoice()
			v.App.openSettingsAt(setting.ScopeApplication, settingsui.PageVoice, "")
			return v, nil
		case tea.KeyF3:
			return v, v.App.chooseVoiceAgent()
		case tea.KeyF6:
			call := &v.App.voice
			call.call, call.replied, call.goodbye.leaving = &voicecall.Call{}, true, true
			call.status.State, call.status.Said, call.status.Open, call.status.Ready.Account = voicelink.StateLeaving, "Bye, Alex.", true, "OpenRouter"
			return v, nil
		case tea.KeyF7:
			v.App.voice.status.Heard, v.App.voice.status.Open = "", true
			return v, nil
		case tea.KeyF9:
			return v, tea.Quit
		}
	}
	_, cmd := v.App.Update(msg)
	return v, cmd
}
