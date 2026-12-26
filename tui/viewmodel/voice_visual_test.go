package viewmodel

import (
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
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
	settings.UI.ShowIcons, settings.UI.UseNerdFont = new(false), new(false)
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
			v.App.stopVoice()
			v.App.openSettingsAt(setting.ScopeApplication, settingsui.PageVoice, "")
			return v, nil
		case tea.KeyF3:
			return v, v.App.chooseVoiceAgent()
		case tea.KeyF9:
			return v, tea.Quit
		}
	}
	_, cmd := v.App.Update(msg)
	return v, cmd
}
