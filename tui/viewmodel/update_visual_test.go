package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

// Native capture: F4 observes only the last presented frame. Hover Crude,
// F2 publishes an installed release, F3 opens General, ordinary Right and Save
// edit and save, F6 releases the held save, and F9 exits. The release
// service is deterministic; production controls, paint and save routing run.
func TestUpdateVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_UPDATES") != "1" {
		t.Skip("dedicated sequential native capture")
	}
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateAvailable, Mode: setting.UpdatesNotify, Current: "v1.0.0", Latest: "v1.1.0", CheckedAt: time.Now()})
	w.status.Carrier = "local"
	w.status.CoreVersion = "v1.0.0"
	// Configure the original local owner before restoring its observation
	// wrapper. Unwrap intentionally accepts only the native Local port.
	app.ws = w.Workspace
	ws := wsOf(app)
	ws.Logger = stubLogger{}
	restrictSyntheticFixture(t, app, t.TempDir())
	app.ws = w
	cfg := ws.AppDefaults()
	cfg.Updates.Mode = setting.UpdatesNotify
	ws.SetAppDefaults(cfg)
	release := make(chan struct{})
	model := &updateVisualModel{App: app, port: w, release: release, proof: os.Getenv("CRUDE_UPDATE_PROOF")}
	defer model.releaseSave()
	ws.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		<-release
		after := setting.CloneApp(cfg)
		err := setting.ApplyEdits(&after, edits)
		return after, err
	}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	_, runErr := program.Run()
	model.releaseSave()
	app.StopAsyncIO()
	if runErr != nil {
		t.Fatal(runErr)
	}
	text := fmt.Sprintf("UPDATE_VISUAL phase=%d failures=%v\n", model.phase, model.failures)
	if model.phase != 6 || len(model.failures) != 0 {
		t.Fatal(text)
	}
	if err := os.WriteFile(model.proof, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

type updateVisualModel struct {
	*App
	port     *updateTestWorkspace
	release  chan struct{}
	released bool
	phase    int
	proof    string
	failures []string
}

func (*updateVisualModel) Init() tea.Cmd { return tickCmd() }
func (m *updateVisualModel) releaseSave() {
	if !m.released {
		m.released = true
		close(m.release)
	}
}
func (m *updateVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			m.port.update.State = coreprotocol.UpdateReady
			_, cmd := m.App.Update(workspace.StatusCenterHydratedMsg{})
			return m, cmd
		case tea.KeyF3:
			m.clearConnectionHover()
			m.openApplicationSettings()
			window := m.overlayHost.Window(ui.OverlayWorkspaceSettings)
			body := m.settingsSurface(window)
			for i, c := range body.Model().Categories() {
				if c.Name == "General" {
					body.Model().SelectCategory(i)
					break
				}
			}
			body.Model().EnterForm()
			body.SetModel(body.Model())
			body.FocusForm()
			if frame, ok := window.Content.(*ui.WindowFrameWidget); ok {
				frame.Host().MarkLayout()
			}
			window.MarkContentDirty()
			return m, nil
		case tea.KeyF4:
			return m, m.observeUpdateFrame()
		case tea.KeyF6:
			m.releaseSave()
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if _, ok := msg.(settingsui.SaveMsg); ok {
		progress := shellport.PreferencesSaveProgressMsg{Owner: m.ws, SaveID: m.preferencesSaveGeneration, Text: "Waiting for an account change to finish"}
		return m, tea.Batch(cmd, func() tea.Msg { return progress })
	}
	return m, cmd
}
func (m *updateVisualModel) observeUpdateFrame() tea.Cmd {
	src := m.compositor.CurrentSurface()
	grid := uv.NewScreenBuffer(src.Bounds().Dx(), src.Bounds().Dy())
	src.Draw(grid, grid.Bounds())
	var text strings.Builder
	for y := range grid.Height() {
		for x := range grid.Width() {
			text.WriteString(grid.CellAt(x, y).Content)
		}
		text.WriteByte('\n')
	}
	m.phase++
	want := ""
	switch m.phase {
	case 1:
		want = "v1.1.0 is available"
	case 2:
		want = "Install v1.1.0"
	case 3:
		want = "Restart to update"
	case 4:
		want = "Install updates"
		for _, label := range []string{"General", "Updates", "Layout", "Shortcut hints"} {
			if !strings.Contains(text.String(), label) {
				m.failures = append(m.failures, "General did not paint "+label)
			}
		}
		for _, category := range m.settingsSurface(m.overlayHost.Window(ui.OverlayWorkspaceSettings)).Model().Categories() {
			if category.Name == "Updates" {
				m.failures = append(m.failures, "the standalone Updates page remains")
			}
		}
	case 5:
		want = "Waiting"
		if !strings.Contains(text.String(), "account change") {
			m.failures = append(m.failures, "the held save hid its wait reason")
		}
	case 6:
		want = "Off"
		body := m.settingsSurface(m.overlayHost.Window(ui.OverlayWorkspaceSettings))
		if body == nil || body.Model().Saving() || len(body.Model().Edits()) != 0 || strings.Contains(text.String(), "Unsaved") || m.ws.LoadAppSettings().Updates.ModeOrDefault() != setting.UpdatesOff {
			m.failures = append(m.failures, "the completed save did not publish Off")
		}
	}
	if want == "" || !strings.Contains(text.String(), want) {
		m.failures = append(m.failures, fmt.Sprintf("phase %d did not paint %q", m.phase, want))
	}
	line := fmt.Sprintf("UPDATE_READY phase=%d\nGRID %dx%d failures=%v\n", m.phase, grid.Width(), grid.Height(), m.failures)
	return func() tea.Msg { return os.WriteFile(m.proof+".ready", []byte(line), 0600) }
}
