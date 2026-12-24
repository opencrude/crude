package viewmodel

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/core/shellport"
	"crude/internal/providersim"
	"crude/internal/terminalvt"
	"crude/tui/rendering"
	"crude/tui/screens/backgroundjobs"
	"crude/tui/screens/shellterm"
	"crude/tui/ui"
)

// A real owned process with deterministic output gates, not sleeps for ordering.
func TestCommandOutputHelper(t *testing.T) {
	addr := os.Getenv("CRUDE_TEST_OUTPUT_ADDR")
	if addr == "" {
		return
	}
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		os.Exit(2)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(90 * time.Second))
	output := os.Stdout
	if dir := os.Getenv("CRUDE_JOB_LOG_DIR"); dir != "" {
		output, err = os.OpenFile(filepath.Join(dir, "build.log"), os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer output.Close()
	}
	_, _ = fmt.Fprint(output, "\x1b[32mREADY\x1b[0m\n")
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		switch scanner.Text() {
		case "history":
			for i := range 80 {
				_, _ = fmt.Fprintf(output, "output-line-%03d\n", i)
			}
		case "live":
			_, _ = fmt.Fprint(output, "progress 10%\rprogress 90%\nLIVE_MARKER\n")
		case "exit":
			_, _ = fmt.Fprint(output, "FINAL_MARKER\n")
			return
		default:
			if strings.HasPrefix(scanner.Text(), "LIVE_CHUNK_") {
				_, _ = fmt.Fprintln(output, scanner.Text())
			}
		}
	}
	// The journey ends the fixture with "exit". A broken control link fails
	// the job, so the journey sees it instead of a quiet stop.
	if err := scanner.Err(); err != nil {
		t.Fatalf("control connection: %v", err)
	}
}

type outputCloseRecorder struct {
	shellport.TerminalService
	closed chan string
}

func (r *outputCloseRecorder) Close(id string) { r.closed <- id }

func TestCommandOutputLateOpenReleasesOnlyItsOriginalService(t *testing.T) {
	app := newFullTestApp(t)
	original := &outputCloseRecorder{closed: make(chan string, 1)}
	replacement := &outputCloseRecorder{closed: make(chan string, 1)}
	old := &commandOutputWindow{key: "same-command", ws: app.ws, service: original, generation: app.workspaces.switchGen.Load(), cancel: func() {}}
	newer := &commandOutputWindow{key: old.key, ws: app.ws, service: replacement, generation: old.generation, cancel: func() {}}
	app.commandOutputs = map[string]*commandOutputWindow{old.key: newer}
	app.applyCommandOutputOpened(commandOutputOpenedMsg{view: old, info: terminalruntime.Info{ID: "old-view"}})
	select {
	case id := <-original.closed:
		if id != "old-view" {
			t.Fatal("late open closed a different reader")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late open leaked its resource")
	}
	select {
	case <-replacement.closed:
		t.Fatal("late open was retargeted to a replacement service")
	default:
	}
	if app.commandOutputs[old.key] != newer {
		t.Fatal("late open replaced the newer UI intent")
	}
}

func commandOutputJourney(t *testing.T, logs ...string) (remoteJourneyShell, net.Conn, string) {
	t.Helper()
	// The test runner may itself be a command with declared logs. Only the
	// fixture's managed log declaration should route its output to a file.
	t.Setenv("CRUDE_JOB_LOG_DIR", "")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	t.Setenv("CRUDE_TEST_OUTPUT_ADDR", listener.Addr().String())
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	var requests atomic.Int32
	server := providersim.New(t, providersim.WithModels(providersim.Chat, "test-model"))
	server.Respond(func(providersim.Request) providersim.Turn {
		if requests.Add(1) == 1 {
			params := map[string]any{"command": commandOutputFixtureScript(), "handle": "build"}
			if len(logs) > 0 {
				params["log_files"] = logs
			}
			return simulatedTool("build-call", "async_execute_command", params)
		}
		return simulatedAnswer("The build is running.")
	})
	rt := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(config *session.Config) {
		if runtime.GOOS == "windows" {
			config.Agents.Shell = "cmd"
		}
	})
	shell := newRemoteJourneyShell(t, rt, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	app := shell.app
	app.Tree.Visible = false
	app.ws.SetYoloForAgent(id, true)
	app.composer.input.SetInput("Start the build.")
	app.setFocusInput()
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		app.View()
		p := app.activeSessionProjection()
		return p != nil && p.backgroundJobs != nil && p.backgroundJobs.VisibleCount() == 1 && p.deck.IsOpen()
	})
	select {
	case conn := <-accepted:
		t.Cleanup(func() { _ = conn.Close() })
		return shell, conn, id
	case <-time.After(8 * time.Second):
		t.Fatal("the real background command did not connect")
	}
	return shell, nil, ""
}

func commandOutputFixtureScript() string {
	comment := "#"
	if runtime.GOOS == "windows" {
		comment = "rem"
	}
	return fmt.Sprintf("%s EXACT_COMMAND %s\n%q -test.run=^TestCommandOutputHelper$ -test.timeout=90s", comment,
		strings.Repeat("x", 170), os.Args[0])
}

func clickCommandDeck(t *testing.T, shell remoteJourneyShell, label string, observers ...func(tea.Msg)) {
	t.Helper()
	app := shell.app
	app.View()
	projection := app.activeSessionProjection()
	for _, child := range app.activeSessionProjection().backgroundJobs.Children() {
		if child.Semantics().Label != label {
			continue
		}
		r, ok := projection.deckHost.ScreenRect(child.ID())
		if !ok || r.Empty() {
			t.Fatal("deck control is not mounted")
		}
		x, y := app.sessions.deckRect.X+r.X+1, app.sessions.deckRect.Y+r.Y
		_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		runAppCommand(t, app, cmd, observers...)
		_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		runAppCommand(t, app, cmd, observers...)
		return
	}
	t.Fatalf("missing deck control %q", label)
}

func TestConnectedCommandOutputAndChatReveal(t *testing.T) {
	shell, process, agentID := commandOutputJourney(t)
	app := shell.app
	clickCommandDeck(t, shell, "Show build in the conversation")
	renderer := app.subPaneProjections.Existing(agentID).renderer
	expanded := false
	for _, msg := range app.ws.AgentMgr().Node(agentID).State.Messages.Messages() {
		if msg.ToolName == "async_execute_command" {
			expanded = renderer.DisclosureExpanded(msg.InternalID)
		}
	}
	if !expanded {
		t.Fatal("the real deck link did not expand the originating call")
	}
	// An exact link action captured before a tab switch must restore its
	// owner, even if that owner's tab was minimized in the meantime.
	var reveal backgroundjobs.RevealRequest
	for _, child := range app.activeSessionProjection().backgroundJobs.Children() {
		if child.Semantics().Label == "Show build in the conversation" {
			result := app.activeSessionProjection().backgroundJobs.HandleAction(ui.EventContext{}, ui.Action{ID: string(child.ID())})
			reveal = result.Action.Payload.(backgroundjobs.RevealRequest)
		}
	}
	remoteJourneyCreate(t, shell)
	app.MinimizeAgent(agentID)
	app.syncAgentWindowTabs()
	app.revealBackgroundJob(reveal)
	assertAgentIsPaintedView(t, app, agentID)
	clickCommandDeck(t, shell, "Show output of build")
	defer func() {
		if t.Failed() {
			for _, view := range app.commandOutputs {
				p, err := app.ws.Terminals().Rows(view.id, terminalvt.RowRequest{Start: -1})
				t.Logf("output=%s core=%q err=%v", view.id, terminalVisualText(p), err)
				if screen := app.terminals.screens[view.id]; screen != nil {
					t.Logf("screen bounds=%+v viewport=%+v", screen.Bounds(), screen.ViewportRead())
				}
			}
		}
	}()
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return strings.Contains(rendering.StripAnsi(app.View().RenderContent()), "READY")
	})
	var terminalID string
	for _, view := range app.commandOutputs {
		terminalID = view.id
		if view.command != commandOutputFixtureScript() {
			t.Fatal("the opened output did not retain the exact multiline command")
		}
	}
	screen := app.terminals.screens[terminalID]
	if screen == nil || !screen.ReadOnly() || len(app.ws.TermMgr().List()) != 0 {
		t.Fatal("Output did not mount a read-only terminal without creating a process")
	}
	if _, err := fmt.Fprintln(process, "history"); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		frame := rendering.StripAnsi(app.View().RenderContent())
		return strings.Contains(frame, "output-line-079")
	})
	key := func(code rune, mod tea.KeyMod) {
		_, cmd := app.Update(tea.KeyPressMsg{Code: code, Mod: mod})
		runAppCommand(t, app, cmd)
	}
	key(tea.KeyHome, 0)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return strings.Contains(rendering.StripAnsi(app.View().RenderContent()), "READY")
	})
	anchor := screen.ViewportRead()
	page, err := app.ws.Terminals().Rows(terminalID, terminalvt.RowRequest{Start: anchor.Start})
	if err != nil || !strings.Contains(terminalVisualText(page), "EXACT_COMMAND") {
		t.Fatalf("Home did not bring the command into the output viewport: %v", err)
	}
	if _, err := fmt.Fprintln(process, "live"); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		app.View()
		return screen.ViewportRead().Generation > anchor.Generation
	})
	if screen.ViewportRead().Start != anchor.Start ||
		!strings.Contains(rendering.StripAnsi(app.View().RenderContent()), "READY") {
		t.Fatal("new output moved the historical viewport")
	}
	key(tea.KeyEnd, 0)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return strings.Contains(rendering.StripAnsi(app.View().RenderContent()), "LIVE_MARKER")
	})
	key(tea.KeyHome, 0)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return screen.ViewportRead().Start == anchor.Start && strings.Contains(rendering.StripAnsi(app.View().RenderContent()), "READY")
	})
	key(tea.KeyEsc, 0)
	if app.overlayHost.IsOpen(ui.TerminalOverlayID(terminalID)) || len(app.commandOutputs) != 0 {
		t.Fatal("Escape did not close the viewer")
	}
	// Closing a reader leaves the command alive; reopening uses a fresh stream.
	clickCommandDeck(t, shell, "Show output of build")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return strings.Contains(rendering.StripAnsi(app.View().RenderContent()), "LIVE_MARKER")
	})
	if _, err := fmt.Fprintln(process, "exit"); err != nil {
		t.Fatal("closing the output window terminated the process")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return strings.Contains(rendering.StripAnsi(app.View().RenderContent()), "FINAL_MARKER")
	})
}

func TestConnectedCommandViewFollowsDeclaredFileWhileRunning(t *testing.T) {
	shell, process, _ := commandOutputJourney(t, "build.log")
	app := shell.app
	var opened terminalruntime.Info
	clickCommandDeck(t, shell, "Show output of build", func(msg tea.Msg) {
		if output, ok := msg.(commandOutputOpenedMsg); ok {
			opened = output.info
		}
	})
	painted := func() string { return rendering.StripAnsi(app.View().RenderContent()) }
	screen := app.terminals.screens[opened.ID]
	if screen == nil {
		t.Fatal("output did not mount")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		painted()
		return !screen.Bounds().Empty()
	})
	// Verify the core's initial receipt before any later resize can hide a
	// mismatch. A short log can already have been read at the initial size.
	bounds := screen.Bounds()
	wantCols, wantRows := terminalruntime.NormalizeSize(bounds.W, bounds.H)
	if opened.Cols != wantCols || opened.Rows != wantRows {
		t.Fatalf("output opened at %dx%d but mounted at %dx%d", opened.Cols, opened.Rows, wantCols, wantRows)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		text := painted()
		return strings.Contains(text, "[build.log]") && strings.Contains(text, "READY")
	})
	for _, view := range app.commandOutputs {
		window := app.overlayHost.Window(ui.TerminalOverlayID(view.id))
		if window == nil {
			t.Fatal("output window is not mounted")
		}
		_, cmd := app.Update(tea.WindowSizeMsg{Width: 76, Height: 26})
		runAppCommand(t, app, cmd)
		x, y := window.Position()
		w, h := window.Size()
		if x < 0 || y < 0 || x+w > 76 || y+h > 26 {
			t.Fatalf("output window clipped after terminal shrink: %d,%d %dx%d", x, y, w, h)
		}
	}
	if _, err := fmt.Fprintln(process, "live"); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		text := painted()
		return strings.Contains(text, "LIVE_MARKER") && strings.Contains(text, "progress 90%")
	})
	for i := range 3 {
		marker := fmt.Sprintf("LIVE_CHUNK_%d", i)
		if _, err := fmt.Fprintln(process, marker); err != nil {
			t.Fatal(err)
		}
		// Do not release the next write or exit until this one is visible.
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			text := painted()
			return strings.Contains(text, marker) && strings.Contains(text, "EXACT_COMMAND")
		})
	}
	if _, err := fmt.Fprintln(process, "exit"); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		text := painted()
		return strings.Contains(text, "FINAL_MARKER") && strings.Contains(text, "Finished")
	})
}

// The command is part of the output stream, so the output area takes every
// row below the heading and the window scrolls as one terminal.
func TestCommandOutputGivesTheWholeBodyToTheTerminal(t *testing.T) {
	app := newFullTestApp(t)
	script := strings.Repeat("echo step\n", 40)
	output := shellterm.New(app.Theme, "job-output", "")
	body := app.commandOutputBody(&commandOutputWindow{id: "job", command: script}, output)
	body.Layout(ui.LayoutContext{}, ui.Rect{W: 72, H: 20})
	if children := body.(*ui.Stack).Children(); len(children) != 2 || children[1] != ui.Component(output) {
		t.Fatalf("output body has %d parts; want the heading and the terminal", len(children))
	}
	if got := output.Bounds(); got.Y != 1 || got.H != 19 || got.W != 72 {
		t.Fatalf("terminal bounds = %+v; want every row below the heading", got)
	}
}

func TestConnectedCommandWorkspaceJobsWhileOwnerMinimized(t *testing.T) {
	shell, process, owner := commandOutputJourney(t)
	app := shell.app
	other := remoteJourneyCreate(t, shell)
	app.MinimizeAgent(owner)
	app.syncAgentWindowTabs()
	app.forceFrame()
	clickWorkspaceCount(t, app, "workspace.jobs", "1")
	jobs := app.sessions.projections.jobs
	click := func(label string) {
		t.Helper()
		app.View()
		for _, c := range jobs.Children() {
			if c.Semantics().Label == label {
				r, ok := app.screenRectOf(c.ID())
				if !ok || r.Empty() {
					t.Fatal("unmounted action", label)
				}
				rowJourneyClick(t, app, r.X+r.W/2, r.Y, tea.MouseLeft)
				return
			}
		}
		t.Fatalf("no %s: %s", label, shellText(app))
	}
	click("Show output of build")
	if _, err := fmt.Fprintln(process, "live"); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return strings.Contains(rendering.StripAnsi(app.View().RenderContent()), "LIVE_MARKER")
	})
	rowJourneyKey(t, app, tea.KeyEsc)
	if app.activeAgentTabID() != other || !app.AgentView.IsHidden(owner) || len(app.commandOutputs) != 0 {
		t.Fatal("inspecting output switched conversations or left the reader open")
	}
	click("Stop build")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		app.View()
		return jobs.RunningCount() == 0 && strings.Contains(shellText(app), "Stopped")
	})
	if _, ok := app.footerSegmentRect("workspace.jobs"); ok || app.activeAgentTabID() != other {
		t.Fatal("stopped job left the count or changed conversations")
	}
	click("Show build in the conversation")
	if app.activeAgentTabID() != owner {
		t.Fatal("the link did not return to the owning agent")
	}
}
