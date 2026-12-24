// Package corestop is the view of crude --core-stop: what Crude does now, the
// decision when a stop would interrupt it, and the stop itself. It draws on the
// lines below the command, without a full screen, and leaves the result there.
package corestop

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/usertext"
)

// Core is the running core that the person wants to stop.
type Core interface {
	Status(ctx context.Context) (coreprotocol.CoreStatus, error)
	// Stop asks the core to stop. Without force it can refuse.
	Stop(ctx context.Context, force bool) (coreprotocol.ShutdownResult, error)
	// Settle returns when a core that accepted a stop has saved its work and
	// ended.
	Settle(ctx context.Context) error
}

// Result is how the view ended.
type Result struct {
	Stopped bool  // the core accepted the stop
	Err     error // the stop could not be asked for or confirmed
}

type phase int

const (
	phaseRead   phase = iota // what runs is not known yet
	phaseAsk                 // the person decides
	phaseWait                // the stop waits for the agents
	phaseStop                // the core saves and ends
	phaseDone                // it ended
	phaseKept                // it keeps running
	phaseFailed              // the stop has no known result
)

const (
	readEvery   = time.Second
	readLimit   = 10 * time.Second
	stopLimit   = 30 * time.Second
	settleLimit = 2 * time.Minute
	slowAfter   = 10 * time.Second
	frameEvery  = ui.ActivityBlinkPhaseMillis * time.Millisecond / 2
)

type model struct {
	ctx    context.Context
	core   Core
	tokens *ui.TokenSet
	force  bool
	now    func() time.Time

	phase  phase
	status coreprotocol.CoreStatus
	known  bool   // status was read
	reason string // why the core refused, when status does not show it
	choice int
	width  int
	frame  int
	since  time.Time // of phaseStop
	reads  int       // the reading that counts; an older one is not repeated
	result Result
}

type (
	statusMsg struct {
		status coreprotocol.CoreStatus
		err    error
		reads  int
	}
	stopMsg struct {
		result coreprotocol.ShutdownResult
		err    error
	}
	settleMsg struct{ err error }
	readMsg   struct{ reads int }
	frameMsg  struct{}
)

// Run shows the stop of core until it ended or the person keeps it running.
func Run(ctx context.Context, core Core, th *theme.Theme, force bool, options ...tea.ProgramOption) (Result, error) {
	m := newModel(ctx, core, th, force)
	_, err := tea.NewProgram(m, append([]tea.ProgramOption{tea.WithContext(ctx)}, options...)...).Run()
	return m.result, err
}

func newModel(ctx context.Context, core Core, th *theme.Theme, force bool) *model {
	if th == nil {
		th = theme.DefaultDark()
	}
	return &model{ctx: ctx, core: core, tokens: ui.NewTokenSet(th), force: force, now: time.Now, width: widest + 1}
}

func (m *model) Init() tea.Cmd { return tea.Batch(m.read(), nextFrame()) }

func nextFrame() tea.Cmd { return tea.Tick(frameEvery, func(time.Time) tea.Msg { return frameMsg{} }) }

func (m *model) read() tea.Cmd {
	m.reads++
	reads := m.reads
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, readLimit)
		defer cancel()
		status, err := m.core.Status(ctx)
		return statusMsg{status, err, reads}
	}
}

func (m *model) stop(force bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, stopLimit)
		defer cancel()
		result, err := m.core.Stop(ctx, force)
		return stopMsg{result, err}
	}
}

func (m *model) settle() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, settleLimit)
		defer cancel()
		return settleMsg{m.core.Settle(ctx)}
	}
}

// working reports work that ends by itself: agents, and what the core finishes.
func working(status coreprotocol.CoreStatus) bool {
	return slices.ContainsFunc(status.Workspaces, func(w coreprotocol.WorkspaceStatus) bool {
		return w.Active.Any() || w.Operations > 0 || w.ObservationError != ""
	})
}

// interrupts reports whether a stop now would take something from the person.
func interrupts(status coreprotocol.CoreStatus) bool {
	return status.Clients > 0 || working(status) || programs(status) > 0
}

type choice struct {
	label string
	key   rune
	do    func(*model) tea.Cmd
}

func (m *model) choices() []choice {
	now := choice{"Stop now", 's', func(m *model) tea.Cmd { return m.begin(true) }}
	keep := choice{"Keep running", 'k', func(m *model) tea.Cmd { m.phase = phaseKept; return tea.Quit }}
	if m.phase == phaseWait || len(busyNames(m.status)) == 0 {
		return []choice{now, keep}
	}
	return []choice{{"Wait, then stop", 'w', func(m *model) tea.Cmd { m.phase, m.choice = phaseWait, 1; return nil }}, now, keep}
}

func (m *model) begin(force bool) tea.Cmd {
	m.reason, m.phase, m.since = "", phaseStop, m.now()
	return m.stop(force)
}

func (m *model) slow() bool { return m.now().Sub(m.since) > slowAfter }

func (m *model) failure() string {
	return usertext.Join("Crude could not confirm that it stopped", usertext.Reason(m.result.Err))
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case frameMsg:
		m.frame = int(m.now().UnixMilli() % (ui.ActivityBlinkCycleMillis * 1000))
		return m, nextFrame()
	case readMsg:
		if msg.reads == m.reads && (m.phase == phaseAsk || m.phase == phaseWait) {
			return m, m.read()
		}
	case statusMsg:
		return m, m.applyStatus(msg)
	case stopMsg:
		return m, m.applyStop(msg)
	case settleMsg:
		m.phase = phaseDone
		if msg.err != nil {
			m.phase, m.result.Err = phaseFailed, msg.err
		}
		return m, tea.Quit
	case tea.KeyPressMsg:
		return m, m.key(msg)
	}
	return m, nil
}

func (m *model) applyStatus(msg statusMsg) tea.Cmd {
	if msg.reads != m.reads {
		return nil
	}
	again := tea.Tick(readEvery, func(time.Time) tea.Msg { return readMsg{msg.reads} })
	if msg.err == nil && m.phase != phaseStop {
		m.status, m.known = msg.status, true
		m.choice = min(m.choice, len(m.choices())-1)
	}
	switch m.phase {
	case phaseRead:
		// A core of another version cannot say what it does. Its own answer
		// to the stop still protects the work.
		if m.force || msg.err != nil || !interrupts(m.status) {
			return m.begin(m.force)
		}
		m.phase = phaseAsk
		return again
	case phaseAsk, phaseWait:
		switch {
		case msg.err != nil, m.phase == phaseWait && working(m.status), m.phase == phaseAsk && interrupts(m.status):
			return again
		}
		// The work ended. Only an open window or a program that the person
		// saw before the choice is left.
		return m.begin(m.phase == phaseWait)
	}
	return nil
}

func (m *model) applyStop(msg stopMsg) tea.Cmd {
	switch {
	case msg.err != nil:
		m.phase, m.result.Err = phaseFailed, msg.err
		return tea.Quit
	case !msg.result.Accepted:
		m.phase, m.reason, m.choice = phaseAsk, usertext.Sentence(oneLine(msg.result.Reason)), 0
		return m.read()
	}
	m.result.Stopped = true
	return m.settle()
}

func (m *model) key(key tea.KeyPressMsg) tea.Cmd {
	leave := key.Code == tea.KeyEsc || key.Code == 'q' || key.Code == 'c' && key.Mod.Contains(tea.ModCtrl)
	if m.phase != phaseAsk && m.phase != phaseWait {
		if leave && m.phase != phaseStop {
			m.phase = phaseKept
			return tea.Quit
		}
		if leave { // the core goes on without this view
			return tea.Quit
		}
		return nil
	}
	choices := m.choices()
	switch {
	case leave:
		m.phase = phaseKept
		return tea.Quit
	case key.Code == tea.KeyLeft, key.Code == tea.KeyTab && key.Mod.Contains(tea.ModShift):
		m.choice = (m.choice + len(choices) - 1) % len(choices)
	case key.Code == tea.KeyRight, key.Code == tea.KeyTab:
		m.choice = (m.choice + 1) % len(choices)
	case key.Code == tea.KeyEnter:
		return choices[m.choice].do(m)
	default:
		for _, c := range choices {
			if key.Code == c.key {
				return c.do(m)
			}
		}
	}
	return nil
}

func (m *model) View() tea.View { return tea.NewView(m.render()) }
