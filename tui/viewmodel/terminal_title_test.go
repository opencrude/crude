package viewmodel

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"crude/workspace/eventbus"
	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/internal/terminalvt"
)

// noopTeaModel satisfies tea.Model so tests can stand up a Program whose
// msgs channel (unbuffered) is never drained, exactly the hazard a
// synchronous bus.Send from inside Update would hit.
type noopTeaModel struct{}

func (noopTeaModel) Init() tea.Cmd                       { return nil }
func (noopTeaModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return noopTeaModel{}, nil }
func (noopTeaModel) View() tea.View                      { return tea.View{} }

// Parser effects arrive from the service worker; applying the immutable title
// must not echo it through the synchronous bus on the update thread.
func TestTerminalTitleOutputDoesNotDeadlockOrDuplicate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("/bin/cat PTY workload")
	}
	app := newFullTestApp(t)
	info, err := createAppTerminal(t, app, terminalruntime.CreateOptions{Command: "/bin/cat", CWD: t.TempDir(), Cols: 40, Rows: 10, Title: "cat"})
	if err != nil {
		t.Fatal(err)
	}
	app.dockTerminal(info.ID)
	sink := &terminalJourneySink{}
	bus := eventbus.New()
	bus.SetSink(sink)
	wsOf(app).TermMgr.SetEventSink(bus)
	done := make(chan struct{})
	go func() {
		termSvc(app).Send(terminalruntime.OutputMsg{ID: info.ID, Data: []byte("\x1b]2;crude-title\x07")})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("service blocked publishing title")
	}
	sink.mu.Lock()
	messages := append([]any(nil), sink.messages...)
	sink.mu.Unlock()
	titles := 0
	var title terminalruntime.EffectsMsg
	for _, msg := range messages {
		if fx, ok := msg.(terminalruntime.EffectsMsg); ok && fx.Effects.TitleChanged {
			titles++
			title = fx
		}
	}
	if titles != 1 {
		t.Fatalf("observed %d title effects; want exactly one", titles)
	}
	bus.SetSink(programMessageSink{program: tea.NewProgram(noopTeaModel{})})
	defer bus.SetSink(nil)
	updated := make(chan struct{})
	go func() { _, _ = app.Update(title); close(updated) }()
	select {
	case <-updated:
	case <-time.After(5 * time.Second):
		t.Fatal("Update re-entered synchronous bus on title effect")
	}
	if got, _ := app.ws.TermMgr().Get(info.ID); got.Title != "crude-title" {
		t.Fatalf("manager title=%q", got.Title)
	}
	if got := app.terminals.screens[info.ID].Title(); got != info.DisplayName() {
		t.Fatalf("screen title=%q", got)
	}
}

// OSC 52 is an inert offer, not permission to write this shell's clipboard.
func TestTerminalClipboardOutputRequiresExplicitCopy(t *testing.T) {
	app := newTestApp(t)
	screen := app.ensureTermScreen("osc52", "cat")
	app.terminals.leases = map[string]terminalruntime.Lease{"osc52": {TerminalID: "osc52", Owner: app.terminals.controller(), Generation: 1}}
	writes := 0
	screen.SetCopy(func(string) tea.Cmd { writes++; return func() tea.Msg { return nil } })
	done := make(chan tea.Cmd, 1)
	go func() {
		_, cmd := app.Update(terminalruntime.EffectsMsg{ID: "osc52", Effects: terminalvt.Effects{Clipboard: [][]byte{[]byte("hello")}}})
		done <- cmd
	}()
	select {
	case cmd := <-done:
		runTerminalCommand(t, app, cmd)
		if writes != 0 {
			t.Fatal("child offer automatically wrote system clipboard")
		}
		if !strings.Contains(testStatusText(app), "Copy offered text") {
			t.Fatal("clipboard offer was not explained to the user")
		}
		if app.terminals.clipboard["osc52"] != "hello" {
			t.Fatal("complete clipboard offer was not retained")
		}
		app.openTerminalControlMenu("osc52")
		items := app.LastContextMenu.Sections[0].Items
		found := false
		for _, item := range items {
			found = found || item.Label == "Copy offered text"
		}
		if !found {
			t.Fatal("clipboard offer has no explicit copy action")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("clipboard offer blocked Update")
	}
}

// Regression: selecting another workspace from the launcher calls
// Workspace.SwitchProject on the Bubble Tea update goroutine. That closes all
// terminals. Close must not synchronously echo TerminalClosedMsg through the
// event bus: Program.Send waits for the update loop that is already inside
// CloseAll, freezing the whole TUI.
func TestWorkspaceSwitchTerminalCloseAllDoesNotReenterEventBus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("in-app PTYs are unix-only")
	}
	app := newTestApp(t)
	mgr := wsOf(app).TermMgr
	info, err := createAppTerminal(t, app, terminalruntime.CreateOptions{
		Command: "/bin/cat",
		CWD:     t.TempDir(),
		Cols:    40,
		Rows:    10,
		Title:   "cat",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	bus := eventbus.New()
	mgr.SetEventSink(bus)
	// Never run this program. Its message channel has no receiver, exactly as
	// when Program.Send is called recursively from the active Update pass.
	bus.SetSink(programMessageSink{program: tea.NewProgram(noopTeaModel{})})

	done := make(chan struct{})
	go func() {
		termSvc(app).CloseAll()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("CloseAll deadlocked by publishing back into the active update loop")
	}
	bus.SetSink(nil)

	if _, ok := mgr.Get(info.ID); ok {
		t.Fatal("terminal survived CloseAll")
	}
	for _, event := range bus.RecentEvents(16) {
		if strings.Contains(event, "TerminalClosedMsg") {
			t.Fatalf("explicit close echoed a lifecycle event: %s", event)
		}
	}
}
