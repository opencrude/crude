package viewmodel

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/shellport"
	"crude/internal/elevation"
	"crude/internal/providersim"
	"crude/tui/rendering"
	"crude/tui/screens/confirmation"
	"crude/workspace"
	"crude/workspace/commandrun"
	"crude/workspace/terminalruntime"
)

func TestShellAccessConnectedRequest(t *testing.T) {
	if elevation.Elevated() {
		t.Skip("requires a standard host")
	}
	server := providersim.New(t)
	var calls atomic.Int32
	server.Respond(func(r providersim.Request) providersim.Turn {
		if calls.Add(1) == 1 {
			return simulatedCalls(providersim.ToolCall{ID: "ask-admin", Name: "crude_control", Arguments: `{"command":"agent.elevate","arguments":{}}`})
		}
		return simulatedAnswer("WORK CONTINUES")
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	both := []remoteJourneyShell{one, two}
	app := one.app
	remoteJourneyUntil(t, both, func() bool { return two.app.AgentView.ActiveID() == id && app.ws.ShellRights(id).Owner != "" })
	app.setFocusInput()
	app.composer.input.SetInput("/elevate")
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(app.agents.prompts) != 1 || !app.agents.prompts[0].request.needsPerson {
		t.Fatalf("slash command did not request consent: %s", paintedText(app))
	}
	app.cancelPromptConfirmation(app.agents.prompts[0].confirmation)
	if len(app.agents.prompts) != 0 || app.ws.ShellRights(id).Shell {
		t.Fatal("cancel granted access")
	}
	app.setFocusInput()
	app.composer.input.SetInput("Request permission and continue")
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	remoteJourneyUntil(t, both, func() bool { return len(app.agents.prompts) > 0 && len(two.app.agents.prompts) > 0 && calls.Load() > 1 })
	p := app.agents.prompts[0]
	if p.request.access == nil || p.offerAutoReview || app.ws.ShellRights(id).Pending == "" {
		t.Fatal("not a human-only approval")
	}
	if !app.ws.SetYoloForAgent(id, true) {
		t.Fatal("could not change review mode")
	}
	remoteJourneyUntil(t, both, func() bool { return two.app.ws.YoloForAgent(id) })
	if len(two.app.agents.prompts) != 1 || two.app.ws.ShellRights(id).Shell {
		t.Fatal("Full Access answered")
	}
	two.app.resolvePromptConfirmation(two.app.agents.prompts[0].confirmation, confirmation.ChoiceDeny)
	remoteJourneyUntil(t, both, func() bool { return len(app.agents.prompts) == 0 && app.ws.ShellRights(id).Pending == "" })
	if app.ws.ShellRights(id).Shell {
		t.Fatal("denial elevated the agent")
	}
}

type accessTestPort struct {
	shellport.Workspace
	view      commandrun.AccessView
	remote    bool
	decisions chan commandrun.AccessDecision
}

func (p *accessTestPort) ShellRights(string) commandrun.AccessView { return p.view }
func (p *accessTestPort) LocalHost() bool                          { return !p.remote }
func (p *accessTestPort) DecideShellAccess(_ context.Context, d commandrun.AccessDecision) (terminalruntime.Info, error) {
	if p.decisions != nil {
		p.decisions <- d
	}
	return terminalruntime.Info{}, nil
}

func accessPaintApp(t *testing.T) (*App, *accessTestPort) {
	t.Helper()
	root := t.TempDir()
	a := newEditorPaintApp(t, root)
	restrictSyntheticFixture(t, a, root)
	a.AddOrchestrator("access-visual")
	a.registerOverlayHandlers()
	settings := a.ws.AppDefaults()
	settings.UI.ShowIcons, settings.UI.UseNerdFont = new(false), new(false)
	wsOf(a).SetAppDefaults(settings)
	a.ApplyThemePreset(themePresetFromSettings(settings))
	p := &accessTestPort{Workspace: a.ws, view: commandrun.AccessView{Windows: true, Owner: "fixture", Core: true}}
	a.ws = p
	t.Cleanup(func() { a.ws = p.Workspace })
	return a, p
}
func TestShellAccessSmallDesktopAndPhone(t *testing.T) {
	a, p := accessPaintApp(t)
	defer a.StopAsyncIO()
	for _, size := range [][2]int{{106, 30}, {50, 14}, {38, 18}, {106, 30}} {
		a.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		useFinger(t, a, size[0] == 38)
		if text := paintedText(a); !strings.Contains(text, "Admin") {
			t.Fatalf("%v no status: %s", size, text)
		}
	}
	p.view.Core = false
	if strings.Contains(paintedText(a), "Admin") {
		t.Fatal("stale elevation")
	}
}
func TestAccessVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_ACCESS") == "" {
		t.Skip("requires tuishot")
	}
	a, p := accessPaintApp(t)
	v := &accessVisual{captureShell{App: a}, p}
	program := tea.NewProgram(v, tea.WithWidthMethod(ansi.GraphemeWidth))
	a.SetProgram(program)
	_, err := program.Run()
	a.StopAsyncIO()
	if err != nil {
		t.Fatal(err)
	}
}

type accessVisual struct {
	captureShell
	p *accessTestPort
}

func (v *accessVisual) Init() tea.Cmd { return tickCmd() }
func (v *accessVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF9:
			return v, tea.Quit
		case tea.KeyF2:
			v.p.view.Core = false
			return v, v.App.toggleAgentAccess("access-visual")
		case tea.KeyF3:
			v.App.confirmTerminalRights("")
			return v, nil
		}
	}
	_, cmd := v.App.Update(msg)
	return v, cmd
}

func TestShellAccessTerminalMenuAndRemoteRefusal(t *testing.T) {
	a, p := accessPaintApp(t)
	defer a.StopAsyncIO()
	p.view.Core = false
	a.ensureTermScreen("term-1", "Terminal")
	for _, phone := range []bool{false, true} {
		if phone {
			a.Update(tea.WindowSizeMsg{Width: 38, Height: 18})
			useFinger(t, a, true)
		}
		menu := a.terminalContextMenu("term-1")
		if menu == nil {
			t.Fatal("missing terminal menu")
		}
		found := 0
		for _, section := range menu.Sections {
			for _, item := range section.Items {
				switch item.Label {
				case "New elevated terminal", "Run as another user…":
					if !item.Disabled && item.Action != nil {
						found++
					}
				}
			}
		}
		if found != 2 {
			t.Fatalf("phone=%v: %d access actions", phone, found)
		}
	}
	p.remote = true
	a.toggleAgentAccess("access-visual")
	if len(a.agents.prompts) != 0 || !strings.Contains(noticeText(a), "UAC") {
		t.Fatal("remote slash request did not explain UAC")
	}
	a.confirmTerminalRights("")
	if a.overlayHost.IsOpen(terminalRightsOverlay) || !strings.Contains(noticeText(a), "UAC") {
		t.Fatalf("remote refusal: %q", noticeText(a))
	}
}

func TestShellAccessStatusRevoke(t *testing.T) {
	a, p := accessPaintApp(t)
	defer a.StopAsyncIO()
	p.view.Core = false
	p.view.Shell = true
	p.view.Generation = 9
	p.decisions = make(chan commandrun.AccessDecision, 1)
	a.Update(tea.WindowSizeMsg{Width: 38, Height: 18})
	useFinger(t, a, true)
	a.View()
	for y := range a.height {
		row := shellBufferRow(a, y)
		before, _, ok := strings.Cut(row, "Admin")
		if !ok {
			continue
		}
		x := rendering.VisibleWidth(before) + 1
		for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}} {
			_, cmd := a.Update(msg)
			runAppCommand(t, a, cmd)
		}
		select {
		case d := <-p.decisions:
			if d.Action != "revoke" || d.Generation != 9 || d.AgentID != "access-visual" {
				t.Fatal(d)
			}
			return
		case <-time.After(2 * time.Second):
			t.Fatal("tap did not revoke")
		}
	}
	t.Fatal("no Admin button")
}

// The terminal runs with the test process's ordinary token. Only the access
// metadata is synthetic. No user login, UAC, sudo or helper is involved.
type testAccountGrant struct{ done chan struct{} }

func (g testAccountGrant) Done() <-chan struct{} { return g.done }
func (g testAccountGrant) Close() error          { return nil }
func (g testAccountGrant) Start(_ context.Context, spec elevation.Launch) (elevation.Process, error) {
	return terminalruntime.StartAuthorized(spec)
}

func TestShellAccessOtherUserTerminalReview(t *testing.T) {
	if elevation.Elevated() {
		t.Skip("requires a standard host")
	}
	server := providersim.New(t)
	var calls atomic.Int32
	var terminal atomic.Value
	server.Respond(func(r providersim.Request) providersim.Turn {
		if calls.Add(1) == 1 {
			return simulatedCalls(providersim.ToolCall{ID: "use-protected", Name: "crude_control", Arguments: fmt.Sprintf(`{"command":"terminal.control","arguments":{"id":%q,"take_over":true}}`, terminal.Load())})
		}
		return simulatedAnswer("THE TURN CONTINUED")
	})
	root := t.TempDir()
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(ws *workspace.Workspace) {
		info, err := ws.Terminals.CreateWithAccess(t.Context(), terminalruntime.CreateOptions{CWD: root}, "reviewer", testAccountGrant{make(chan struct{})})
		if err != nil {
			t.Error(err)
			return
		}
		terminal.Store(info.ID)
	})
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	app := one.app
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{one}, fn) }
	until(func() bool { return app.activeAgentTabID() == id && app.ws.ShellRights(id).Owner != "" })
	app.setFocusInput()
	app.composer.input.SetInput("Use that terminal")
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	until(func() bool { return len(app.agents.prompts) > 0 && calls.Load() > 1 })
	v := app.ws.ShellRights(id)
	if v.Purpose != "use" || v.Account != "reviewer" || v.Terminal != terminal.Load() || v.Terminals || v.Shell {
		t.Fatalf("wrong scope: %+v", v)
	}
	app.resolvePromptConfirmation(app.agents.prompts[0].confirmation, confirmation.ChoiceAllow)
	until(func() bool { return app.ws.ShellRights(id).Terminals })
	if app.ws.ShellRights(id).Shell {
		t.Fatal("terminal authorization also upgraded agent commands")
	}
	runAppCommand(t, app, app.toggleAgentAccess(id))
	until(func() bool { return !app.ws.ShellRights(id).Terminals })
}
