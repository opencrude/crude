package corestop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/rendering"
	"crude/workspace"
)

type fakeCore struct {
	status coreprotocol.CoreStatus
	err    error
	answer coreprotocol.ShutdownResult
	stops  []bool
}

func (c *fakeCore) Status(context.Context) (coreprotocol.CoreStatus, error) { return c.status, c.err }
func (c *fakeCore) Stop(_ context.Context, force bool) (coreprotocol.ShutdownResult, error) {
	c.stops = append(c.stops, force)
	return c.answer, nil
}
func (c *fakeCore) Settle(context.Context) error { return nil }

func folder(names ...string) coreprotocol.WorkspaceStatus {
	w := coreprotocol.WorkspaceStatus{Root: "/work/crude", Active: workspace.ActiveWork{Turns: len(names)}}
	for _, name := range names {
		w.Chats = append(w.Chats, coreprotocol.ChatStatus{Name: name, Work: "Working"})
	}
	w.Chats = append(w.Chats, coreprotocol.ChatStatus{Name: "Bo"}, coreprotocol.ChatStatus{Name: "Meera"})
	return w
}

func fixture(core *fakeCore, force bool) *model {
	m := newModel(context.Background(), core, nil, force)
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return at }
	core.status.StartedAt = at.Add(-3 * time.Hour)
	return m
}

// step runs one command that answers at once, never a timer.
func step(t *testing.T, m *model, cmd tea.Cmd) tea.Cmd {
	t.Helper()
	if cmd == nil {
		t.Fatal("nothing happens next")
	}
	_, next := m.Update(cmd())
	return next
}

func screen(m *model) string { return rendering.StripAnsi(m.render()) }

func has(t *testing.T, m *model, words ...string) {
	t.Helper()
	for _, word := range words {
		if !strings.Contains(screen(m), word) {
			t.Fatalf("no %q in:\n%s", word, screen(m))
		}
	}
}

// Agents at rest do not need a decision: the stop saves them and says so.
func TestIdleCoreStopsAtOnce(t *testing.T) {
	core := &fakeCore{answer: coreprotocol.ShutdownResult{Accepted: true}}
	core.status.Workspaces = []coreprotocol.WorkspaceStatus{folder()}
	m := fixture(core, false)
	next := step(t, m, m.read())
	has(t, m, "running for 3 hours", "/work/crude", "Bo and Meera", "Stopping Crude", "It saves your work")
	next = step(t, m, next)
	step(t, m, next)
	has(t, m, "Bo and Meera  Saved", "Everything is saved", "Run crude to open it again")
	if !m.result.Stopped || len(core.stops) != 1 || core.stops[0] {
		t.Fatalf("result %+v after stops %v", m.result, core.stops)
	}
}

// A stop that would interrupt an agent names it and asks. Waiting stops when
// the agent is done.
func TestWorkingAgentIsNamedAndWaitedFor(t *testing.T) {
	core := &fakeCore{answer: coreprotocol.ShutdownResult{Accepted: true}}
	core.status.Workspaces = []coreprotocol.WorkspaceStatus{folder("Yaretzi")}
	m := fixture(core, false)
	m.Update(m.read()())
	has(t, m, "Yaretzi  Working", "Yaretzi is at work. After a stop it can go on", "Wait, then stop", "Stop now", "Keep running")
	if len(core.stops) != 0 {
		t.Fatal("asked the core to stop before the person decided")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	has(t, m, "Crude stops when Yaretzi is done")
	m.Update(m.read()()) // still at work
	if len(core.stops) != 0 {
		t.Fatal("did not wait")
	}
	core.status.Workspaces = []coreprotocol.WorkspaceStatus{folder()}
	step(t, m, step(t, m, step(t, m, m.read())))
	has(t, m, "Crude stopped. Everything is saved.")
}

func TestStopNowSaysWhoCanGoOn(t *testing.T) {
	core := &fakeCore{answer: coreprotocol.ShutdownResult{Accepted: true}}
	core.status.Workspaces = []coreprotocol.WorkspaceStatus{folder("Yaretzi", "Kaleo")}
	m := fixture(core, false)
	m.Update(m.read()())
	has(t, m, "Yaretzi and Kaleo are at work")
	_, next := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	step(t, m, step(t, m, next))
	has(t, m, "Yaretzi  Stopped. Open the chat to go on.", "Kaleo    Stopped.", "Crude stopped.")
	if len(core.stops) != 1 || !core.stops[0] || strings.Contains(screen(m), "Everything is saved") {
		t.Fatalf("stops %v:\n%s", core.stops, screen(m))
	}
}

// Esc keeps Crude, at any time before the stop.
func TestEscKeepsCrudeRunning(t *testing.T) {
	for _, before := range []rune{0, tea.KeyEnter} {
		core := &fakeCore{}
		core.status.Workspaces = []coreprotocol.WorkspaceStatus{folder("Yaretzi")}
		m := fixture(core, false)
		m.Update(m.read()())
		if before != 0 {
			m.Update(tea.KeyPressMsg{Code: before})
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		has(t, m, "Crude keeps running.")
		if m.result.Stopped || len(core.stops) != 0 {
			t.Fatalf("%+v %v", m.result, core.stops)
		}
	}
}

// An open window and a program in a terminal are reasons to ask too, but there
// is nothing to wait for.
func TestWindowsAndProgramsAreNamed(t *testing.T) {
	core := &fakeCore{}
	core.status.Clients = 1
	core.status.Workspaces = []coreprotocol.WorkspaceStatus{{Root: "/work/site", TerminalWork: []string{"Terminal 2 is running npm"}}}
	m := fixture(core, false)
	m.Update(m.read()())
	has(t, m, "Terminal 2 is running npm.", "A stop ends the program in the terminal.", "A stop closes the open Crude window.", "Stop now", "Keep running")
	if strings.Contains(screen(m), "Wait") {
		t.Fatalf("offers to wait for a program that may never end:\n%s", screen(m))
	}
}

// A core of another version cannot say what it does. It still protects the
// work: its refusal is shown and the person decides.
func TestUnknownCoreStillRefuses(t *testing.T) {
	core := &fakeCore{err: errors.New("build_mismatch"), answer: coreprotocol.ShutdownResult{Reason: "Cannot stop the core: Yaretzi has active work."}}
	m := fixture(core, false)
	next := step(t, m, m.read())
	m.Update(next())
	has(t, m, "Yaretzi has active work", "Stop now", "Keep running")
	core.answer = coreprotocol.ShutdownResult{Accepted: true}
	_, next = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	step(t, m, step(t, m, next))
	has(t, m, "Crude stopped.")
	if len(core.stops) != 2 || core.stops[0] || !core.stops[1] {
		t.Fatalf("stops %v", core.stops)
	}
}

func TestUnconfirmedStopIsNotASuccess(t *testing.T) {
	m := fixture(&fakeCore{}, true)
	m.phase = phaseStop
	m.Update(stopMsg{err: errors.New("connection reset")})
	has(t, m, "Crude could not confirm that it stopped")
	if m.result.Stopped || m.result.Err == nil {
		t.Fatalf("%+v", m.result)
	}
}

func TestNarrowTerminalKeepsEveryLine(t *testing.T) {
	core := &fakeCore{}
	core.status.Workspaces = []coreprotocol.WorkspaceStatus{folder("Yaretzi", "Kaleo", "Kasper", "Roisin", "Yusuf")}
	m := fixture(core, false)
	m.Update(tea.WindowSizeMsg{Width: 44, Height: 20})
	m.Update(m.read()())
	has(t, m, "Yaretzi, Kaleo, Kasper and 2 more", "Keep running")
	for row := range strings.SplitSeq(screen(m), "\n") {
		if rendering.VisibleWidth(row) > 43 {
			t.Fatalf("a row is too wide: %q", row)
		}
	}
}

// The explanation of a slow stop is whole on every width.
func TestSlowStopTextIsNotCut(t *testing.T) {
	for _, width := range []int{34, 80, 200} {
		m := fixture(&fakeCore{}, true)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 20})
		m.phase, m.since = phaseStop, m.now().Add(-time.Minute)
		text := strings.Join(strings.Fields(screen(m)), " ")
		if strings.Contains(strings.ReplaceAll(text, "Crude…", ""), "…") || !strings.Contains(text, "You can close the terminal: the stop goes on.") {
			t.Fatalf("width %d:\n%s", width, screen(m))
		}
	}
}

func TestWaitingNamesTheWaitAndCanBeCancelled(t *testing.T) {
	cancelled := false
	at := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	m := newWaiting(nil, func() { cancelled = true })
	m.now = func() time.Time { return at }
	m.since = at
	view := func() string { return strings.Join(strings.Fields(rendering.StripAnsi(m.render())), " ") }
	if got := view(); got != "● Waiting for Crude to close… It saves your work. This window opens after that. Press Ctrl+C to cancel." && !strings.HasSuffix(got, "Press Ctrl+C to cancel.") {
		t.Fatal(got)
	}
	at = at.Add(24 * time.Second)
	if got := view(); !strings.Contains(got, "24 seconds") {
		t.Fatal(got)
	}
	m.Update(sayMsg("Yaretzi is at work."))
	if got := view(); !strings.Contains(got, "Yaretzi is at work.") || !strings.Contains(got, "Ctrl+C") {
		t.Fatal(got)
	}
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !cancelled || strings.TrimSpace(view()) != "" {
		t.Fatalf("cancelled=%v, the view leaves %q", cancelled, view())
	}
}

func TestReportIsPlainText(t *testing.T) {
	core := &fakeCore{}
	core.status.Workspaces = []coreprotocol.WorkspaceStatus{folder("Yaretzi")}
	m := fixture(core, false)
	text := Report(core.status, m.now())
	if strings.Contains(text, "\x1b") || !strings.Contains(text, "Yaretzi  Working") || !strings.Contains(text, "Bo and Meera  Ready") || strings.Contains(text, "=0") {
		t.Fatalf("report:\n%s", text)
	}
}
