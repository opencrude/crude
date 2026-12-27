package corestop

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/usertext"
)

// Waiting is what a new window shows while the Crude before it still closes:
// a few lines below the command, in the look of --core-stop. It leaves
// nothing behind.
type Waiting struct {
	program *tea.Program
	done    chan struct{}
}

// ShowWaiting starts the view. Ctrl+C or Esc ends it and calls cancel.
func ShowWaiting(th *theme.Theme, cancel func(), options ...tea.ProgramOption) *Waiting {
	// The caller owns the interrupt signal of this process.
	w := &Waiting{tea.NewProgram(newWaiting(th, cancel), append([]tea.ProgramOption{tea.WithoutSignalHandler()}, options...)...), make(chan struct{})}
	go func() {
		defer close(w.done)
		_, _ = w.program.Run()
	}()
	return w
}

// Say replaces the explanation, for example with who is still at work.
func (w *Waiting) Say(text string) { w.program.Send(sayMsg(text)) }

// Close returns when the terminal is free for the next view.
func (w *Waiting) Close() {
	w.program.Send(endMsg{})
	<-w.done
}

type (
	sayMsg string
	endMsg struct{}
)

type waiting struct {
	tokens *ui.TokenSet
	cancel func()
	now    func() time.Time
	since  time.Time
	why    string
	width  int
	ended  bool
}

func newWaiting(th *theme.Theme, cancel func()) *waiting {
	if th == nil {
		th = theme.DefaultDark()
	}
	return &waiting{tokens: ui.NewTokenSet(th), cancel: cancel, now: time.Now, since: time.Now(), width: widest + 1,
		why: "It saves your work. This window opens after that."}
}

func (m *waiting) Init() tea.Cmd { return nextFrame() }

func (m *waiting) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case frameMsg:
		return m, nextFrame()
	case sayMsg:
		m.why = usertext.Sentence(oneLine(string(msg)))
	case endMsg:
		m.ended = true
		return m, tea.Quit
	case tea.KeyPressMsg:
		if msg.Code == tea.KeyEsc || msg.Code == 'c' && msg.Mod.Contains(tea.ModCtrl) {
			m.ended = true
			m.cancel()
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m *waiting) render() string {
	if m.ended {
		return ""
	}
	title := line{{text: ui.ActivityDot(int(m.now().UnixMilli() % (ui.ActivityBlinkCycleMillis * 1000))), role: ui.ColorAccent}, plain(" Waiting for Crude to close…")}
	if waited := m.now().Sub(m.since); waited > slowAfter {
		title = append(title, quiet(fmt.Sprintf("  %d seconds", int(waited.Seconds()))))
	}
	room := roomFor(m.width)
	return paint(m.tokens, room, append([]line{title}, notes(m.why+" Press Ctrl+C to cancel.", room)...))
}

func (m *waiting) View() tea.View { return tea.NewView(m.render()) }
