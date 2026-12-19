package viewmodel

import (
	"fmt"
	"os"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
)

// Dedicated tuishot fixture: only the transport observation is
// controlled. The production App, header, ticks, pointer/focus and overlay paths
// remain intact; no provider, user configuration or real backend is disturbed.
func TestConnectionHealthVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_CONNECTION_HEALTH") != "1" {
		t.Skip("dedicated sequential native capture")
	}
	app, _ := newRealShellApp(t)
	app.AddOrchestrator("connection-preview")
	app.composer.input.SetInput("This draft stays yours")
	w := &connectionHealthWorkspace{Workspace: app.ws, status: shellport.RemoteStatus{
		State: "connected", Carrier: "web", RTT: 38 * time.Millisecond,
		CoreVersion: "v0.8.0-rc.1", CoreBuildID: "c0dec0dec0dec0de",
	}}
	app.ws = w
	app.SetRemoteManager(&fakeRemoteManager{}, "development")
	app.remotes.snapshot = remoteconn.Snapshot{Connections: []remoteconn.Connection{{ID: "development", Name: "Development", URL: "https://dev.example", Fingerprint: "abcdefghijklmnopqrstuvwxyz234567"}}}
	model := &connectionHealthVisualModel{App: app, link: w, t: t}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	app.StopAsyncIO()
}

type connectionHealthVisualModel struct {
	captureShell
	link                          *connectionHealthWorkspace
	t                             *testing.T
	light                         bool
	ready, sawWordmark, sawSignal bool
}

func (*connectionHealthVisualModel) Init() tea.Cmd { return tickCmd() }

func (m *connectionHealthVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		fixtureKey := true
		switch key.Code {
		case tea.KeyF2:
			m.link.status = shellport.RemoteStatus{State: "connecting"}
		case tea.KeyF3:
			m.link.status = shellport.RemoteStatus{State: "connected", Carrier: "web", RTT: 520 * time.Millisecond}
		case tea.KeyF4:
			m.link.status = shellport.RemoteStatus{State: "reconnecting", Notice: "The previous link stopped responding. Restoring the connection automatically."}
		case tea.KeyF5:
			m.link.status = shellport.RemoteStatus{State: "offline", Notice: "The selected core is unavailable."}
		case tea.KeyF6:
			m.link.status = shellport.RemoteStatus{State: "connected", Carrier: "web", RTT: 38 * time.Millisecond}
		case tea.KeyF7:
			m.light = !m.light
			preset := "dark"
			if m.light {
				preset = "light"
			}
			m.App.ApplyThemePreset(preset)
		case tea.KeyF9:
			if m.App.composer.input.Value() != "This draft stays yours" || m.App.rootHost.HasPointerCapture() {
				m.t.Error("capture lost the draft or left a gesture captured")
			}
			if !m.sawWordmark || !m.sawSignal {
				m.t.Error("native journey did not open details from both header indicators")
			}
			if path := os.Getenv("CRUDE_VISUAL_PROOF"); path != "" {
				if err := os.WriteFile(path, fmt.Appendf(nil, "connection-health native journey: wordmark=%t signal=%t failed=%t\n", m.sawWordmark, m.sawSignal, m.t.Failed()), 0600); err != nil {
					m.t.Error(err)
				}
			}
			return m, tea.Quit
		default:
			fixtureKey = false
		}
		if fixtureKey {
			m.App.forceFrame()
			return m, nil
		}
	}
	_, cmd := m.App.Update(msg)
	markCaptureReady(m.t, m.App, &m.ready)
	if hover := m.App.connectionHover; hover != nil {
		m.sawWordmark = m.sawWordmark || hover.action == shellheader.ConnectionAction
		m.sawSignal = m.sawSignal || hover.action == shellheader.ConnectionSignalAction
	}
	return m, cmd
}

// The capture driver can wait for the actual first dialog instead of sending
// Escape while a cold Windows test process is still starting.
func markCaptureReady(t *testing.T, app *App, ready *bool) {
	path := os.Getenv("CRUDE_CAPTURE_EVIDENCE")
	if path == "" || *ready || !app.overlayHost.IsOpen(ui.OverlayWorkspaceTrust) {
		return
	}
	*ready = true
	if err := os.WriteFile(path, []byte("ready\n"), 0o600); err != nil {
		t.Error(err)
	}
}
