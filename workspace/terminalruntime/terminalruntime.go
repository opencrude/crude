// Package terminalruntime owns embedded PTYs, terminal grids, input leases and revival.
package terminalruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"crude/agent/hostshell"
	"crude/internal/elevation"
	"crude/internal/network"
	"crude/types/setting"

	"crude/workspace/fileio"
)

// Grid size limits and defaults are shared by the emulator and the PTY.
const (
	MinCols = 8
	MinRows = 2

	DefaultCols = 80
	DefaultRows = 24

	ptyWriteQueueCap = 1 << 20
)

var (
	// ErrBackpressure means the bounded asynchronous PTY input queue
	// cannot accept a complete write without exceeding its memory limit. No
	// bytes from the rejected write were queued.
	ErrBackpressure = errors.New("terminal input queue full")

	// terminalIDSequence is process-scoped rather than manager-scoped. A
	// workspace switch replaces Manager while old Bubble Tea messages
	// may still be queued; IDs must not be reused by the replacement manager.
	terminalIDSequence atomic.Uint64

	errPTYWriterClosed = errors.New("terminal writer closed")
	errPTYWriterNoSink = errors.New("terminal writer has no sink")
)

// NormalizeSize applies the one grid-size floor shared by the
// workspace PTY and the TUI emulator.
func NormalizeSize(cols, rows int) (int, int) {
	if cols < MinCols {
		cols = MinCols
	}
	if rows < MinRows {
		rows = MinRows
	}
	return cols, rows
}

// Placement is presentation-owned; workspace only stores it so the
// activity list can show docked vs floating without importing tui.
type Placement uint8

// Placement values describe the shell surface that shows a terminal.
const (
	Docked Placement = iota
	Floating
	Tab
)

// Info is a presentation-neutral snapshot of one PTY session.
type Info struct {
	Access       bool   // immutable; never derived from OSC or the editable name
	Account      string // empty for an administrator terminal
	HostWindows  bool
	ProcessState ProcessState
	ID           string
	Title        string
	Name         string
	Number       int
	CWD          string
	PID          int
	Cols         int
	Rows         int
	Placement    Placement
	Alive        bool
	ExitCode     int
	ExitErr      string
	// Command is the launch program, never its arguments, environment or OSC title.
	Command string
	// Shell identifies a launch through the configured terminal shell.
	Shell bool
	// Zero times mean that the process boundary was not observed.
	StartedAt, EndedAt time.Time
}

// DisplayName is independent of application-supplied OSC window titles.
func (info Info) DisplayName() string {
	if role := info.Role(); role != "" {
		return role + " · " + info.BaseName()
	}
	return info.BaseName()
}

// Role names the rights of a terminal that does not run as the person who
// started Crude. It is empty for every other terminal.
func (info Info) Role() string {
	switch {
	case !info.Access:
		return ""
	case info.Account != "":
		return "User: " + info.Account
	case info.HostWindows:
		return "Administrator"
	}
	return "Root"
}

// BaseName is the name a person can edit, or the number of the terminal.
func (info Info) BaseName() string {
	if info.Name != "" {
		return info.Name
	}
	if info.Number > 0 {
		return fmt.Sprintf("Terminal %d", info.Number)
	}
	return "Terminal"
}

// ValidateName accepts short printable UTF-8 terminal names only.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 {
		return errors.New("use a name with 1 to 64 characters")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("use a name without control characters")
		}
	}
	return nil
}

// CreateOptions configures a new in-app terminal.
type CreateOptions struct {
	CWD     string
	Command string
	Args    []string
	Cols    int
	Rows    int
	Title   string
}

// OutputMsg is PTY stdout/stderr bytes for one session.
type OutputMsg struct {
	ID   string
	Data []byte
}

// EventDetail summarizes the message for the event bus log.
func (m OutputMsg) EventDetail() string {
	return fmt.Sprintf("id=%s bytes=%d", m.ID, len(m.Data))
}

// ExitedMsg is published when the PTY child process ends.
type ExitedMsg struct {
	ProcessState ProcessState
	ID           string
	ExitCode     int
	Err          string
}

// EventDetail summarizes the message for the event bus log.
func (m ExitedMsg) EventDetail() string {
	return fmt.Sprintf("id=%s code=%d", m.ID, m.ExitCode)
}

// TitleMsg is published when the child sets the window title (OSC).
type TitleMsg struct {
	ID    string
	Title string
}

// EventDetail summarizes the message for the event bus log.
func (m TitleMsg) EventDetail() string {
	return fmt.Sprintf("id=%s title=%s", m.ID, m.Title)
}

// Manager owns workspace-scoped interactive PTY sessions.
type Manager struct {
	mu         sync.Mutex
	items      map[string]*terminalSession
	order      []string
	bus        Sink
	outputSink Sink
	root       string
	host       HostInfo
	settings   setting.Terminal
	// shellEnvironment is the sole retained base for this workspace's new
	// terminals. Nil means no same-host shell has supplied one. Never expose it
	// through Settings, Host, inventory, persistence or diagnostics.
	shellEnvironment *terminalShellEnvironment
	route            *network.Route
	shellInventory   hostshell.Inventory
	nextNumber       int
}

type terminalShellEnvironment struct {
	env    []string
	search hostshell.SearchEnvironment
}

type terminalSession struct {
	access    bool
	account   string
	state     ProcessState
	id        string
	title     string
	name      string
	number    int
	cwd       string
	cols      int
	rows      int
	placement Placement
	alive     bool
	// interactive marks the configured login shell; any other command is
	// itself the program the terminal runs.
	interactive        bool
	program            string
	startedAt, endedAt time.Time
	exitCode           int
	exitErr            string
	io                 terminalIO
	writer             *ptyWriter
	outputSink         Sink
	readDone           chan struct{}
}

// ptyWriter serializes PTY stdin on a dedicated goroutine so the UI
// thread (and Ghostty write_pty replies during Feed) never block on a
// full slave input buffer.
type ptyWriter struct {
	mu        sync.Mutex
	cond      *sync.Cond
	sink      terminalIO
	queue     [][]byte
	queued    int
	accepting bool
	writeErr  error
	done      chan struct{}
}

func newPtyWriter(sink terminalIO) *ptyWriter {
	w := &ptyWriter{sink: sink, accepting: true, done: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	go w.run()
	return w
}

func (w *ptyWriter) Write(p []byte) (int, error) {
	if w == nil {
		return 0, errPTYWriterClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	if !w.accepting {
		err := w.writeErr
		if err == nil {
			err = errPTYWriterClosed
		}
		w.mu.Unlock()
		return 0, err
	}
	if len(p) > ptyWriteQueueCap-w.queued {
		err := fmt.Errorf(
			"%w: queued=%d incoming=%d capacity=%d",
			ErrBackpressure,
			w.queued,
			len(p),
			ptyWriteQueueCap,
		)
		w.mu.Unlock()
		return 0, err
	}
	buf := make([]byte, len(p))
	copy(buf, p)
	w.queue = append(w.queue, buf)
	w.queued += len(buf)
	w.cond.Signal()
	w.mu.Unlock()
	return len(p), nil
}

func (w *ptyWriter) stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.accepting = false
	w.queue = nil
	w.queued = 0
	w.cond.Broadcast()
	w.mu.Unlock()
}

func (w *ptyWriter) wait(d time.Duration) {
	if w == nil {
		return
	}
	select {
	case <-w.done:
	case <-time.After(d):
	}
}

func (w *ptyWriter) run() {
	defer close(w.done)
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && w.accepting {
			w.cond.Wait()
		}
		if len(w.queue) == 0 {
			w.mu.Unlock()
			return
		}
		buf := w.queue[0]
		w.queue[0] = nil
		w.queue = w.queue[1:]
		if len(w.queue) == 0 {
			w.queue = nil
		}
		w.queued -= len(buf)
		sink := w.sink
		w.mu.Unlock()
		if sink == nil {
			w.fail(errPTYWriterNoSink)
			return
		}
		if err := writeTerminalBytes(sink, buf); err != nil {
			w.fail(fmt.Errorf("terminal writer: %w", err))
			return
		}
	}
}

func (w *ptyWriter) fail(err error) {
	w.mu.Lock()
	if w.writeErr == nil {
		w.writeErr = err
	}
	w.accepting = false
	w.queue = nil
	w.queued = 0
	w.cond.Broadcast()
	w.mu.Unlock()
}

func writeTerminalBytes(sink terminalIO, p []byte) error {
	for len(p) > 0 {
		n, err := sink.Write(p)
		if n < 0 || n > len(p) {
			return io.ErrShortWrite
		}
		if n > 0 {
			p = p[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

type terminalIO interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	SetSize(cols, rows int) error
	Close() error
	Wait() (exitCode int, err error)
	Pid() int
}

// NewManager creates an empty manager. Call SetEventSink so PTY
// output reaches the TUI.
func NewManager(rootPath string) *Manager {
	return &Manager{
		items:    make(map[string]*terminalSession),
		root:     rootPath,
		host:     DetectHost(),
		settings: setting.NormalizeTerminal(setting.Terminal{}),
	}
}

// SetEventSink attaches the receiver for terminal lifecycle events and unmanaged output.
func (m *Manager) SetEventSink(bus Sink) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.bus = bus
	m.mu.Unlock()
}

// SetOutputSink selects the sole PTY byte consumer for subsequently created
// terminals. Existing sessions retain their captured sink. A nil sink uses the
// event bus for the current shell path; status events always use the event bus.
func (m *Manager) SetOutputSink(sink Sink) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.outputSink = sink
	m.mu.Unlock()
}

// SetSettings selects the shell, environment and scrollback for terminals
// created afterwards; running terminals keep what they started with.
func (m *Manager) SetSettings(settings setting.Terminal) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.settings = setting.NormalizeTerminal(settings)
	m.mu.Unlock()
}

// SetShellEnvironment replaces the in-memory base after a successful same-host
// attach. The latest such attach wins; remote/absent attaches do not call this.
// Running terminals keep their original environment.
func (m *Manager) SetShellEnvironment(env []string) {
	if m == nil {
		return
	}
	var snapshot *terminalShellEnvironment
	if env != nil {
		detached := slices.Clone(env)
		snapshot = &terminalShellEnvironment{env: detached, search: hostshell.SearchEnvironmentFrom(detached)}
	}
	m.mu.Lock()
	m.shellEnvironment = snapshot
	m.mu.Unlock()
}

// DetectShells observes the host executables available to new terminals, using
// the same launch environment as CreatePrepared. Call it off the UI and actor.
func (m *Manager) DetectShells() []setting.TerminalShell {
	if m == nil {
		return hostshell.Detect()
	}
	m.mu.Lock()
	base := m.shellEnvironment
	m.mu.Unlock()
	return m.detectShells(base)
}

func (m *Manager) detectShells(base *terminalShellEnvironment) []setting.TerminalShell {
	if base == nil {
		return hostshell.Detect()
	}
	return m.shellInventory.Detect(base.search)
}

// Settings returns the configuration new terminals start with.
func (m *Manager) Settings() setting.Terminal {
	if m == nil {
		return setting.NormalizeTerminal(setting.Terminal{})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return setting.CloneTerminal(m.settings)
}

// Host returns the detected outer terminal / multiplexer.
func (m *Manager) Host() HostInfo {
	if m == nil {
		return DetectHost()
	}
	return m.host
}

var terminalEnvironmentVariable = regexp.MustCompile(`\$\{(env:[^{}]+|workspaceFolder)\}`)

// terminalEnviron resolves only the supported VS Code variable forms, once,
// against the unmodified base. Overrides cannot depend on map iteration order
// or recursively expand values inherited from the shell.
func terminalEnviron(base []string, overrides map[string]string, root string) []string {
	values := make(map[string]string, len(base))
	for _, entry := range base {
		key, value, _ := strings.Cut(entry, "=")
		values[environmentKey(key)] = value
	}
	env := PTYEnviron(base)
	for _, key := range slices.Sorted(maps.Keys(overrides)) {
		value := terminalEnvironmentVariable.ReplaceAllStringFunc(overrides[key], func(variable string) string {
			name := variable[2 : len(variable)-1]
			if name == "workspaceFolder" {
				return root
			}
			return values[environmentKey(strings.TrimPrefix(name, "env:"))]
		})
		env = setEnv(env, key, value)
	}
	return env
}

// SetRoute gives new terminals the proxy of route.
func (m *Manager) SetRoute(route *network.Route) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.route = route
}

// Create starts a new PTY session. Command empty means the user shell.
func (m *Manager) Create(opts CreateOptions) (Info, error) {
	return m.CreatePrepared(opts, nil)
}

// CreatePrepared installs an exact-identity consumer before any PTY reader or
// exit publisher starts. A failed preparation closes and removes only that PTY.
// prepare must not start consuming the PTY itself.
func (m *Manager) CreatePrepared(opts CreateOptions, prepare func(Info) error) (Info, error) {
	return m.createPrepared(context.Background(), opts, prepare, "", nil)
}

// StartAuthorized runs inside the OS-authorized helper, not the shell.
func StartAuthorized(spec elevation.Launch) (elevation.Process, error) {
	return startTerminalIO(spec.Path, spec.Args, spec.Env, spec.Dir, spec.Cols, spec.Rows)
}

func (m *Manager) createPrepared(ctx context.Context, opts CreateOptions, prepare func(Info) error, access string, grant elevation.Grant) (Info, error) {
	if m == nil {
		return Info{}, fmt.Errorf("terminal manager is nil")
	}
	// Checkout deletion and admission of a PTY using it share one mutation
	// boundary. A terminal cannot appear between final retention check/removal.
	unlock, err := fileio.LockMutationContext(context.Background())
	if err != nil {
		return Info{}, err
	}
	defer unlock()
	cols, rows := opts.Cols, opts.Rows
	if cols <= 0 {
		cols = DefaultCols
	}
	if rows <= 0 {
		rows = DefaultRows
	}
	cols, rows = NormalizeSize(cols, rows)
	cwd := opts.CWD
	if cwd == "" {
		cwd = m.root
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	id := fmt.Sprintf("t%d", terminalIDSequence.Add(1))
	title := opts.Title
	if title == "" {
		title = "Terminal"
	}
	m.mu.Lock()
	settings := setting.CloneTerminal(m.settings)
	attached, route := m.shellEnvironment, m.route
	m.mu.Unlock()
	var base []string
	if attached == nil {
		base = os.Environ()
	} else {
		base = attached.env
		if settings.LoginShell == "" {
			// The attaching shell already initialized PATH. Only explicit On
			// lets a login profile replace it.
			settings.LoginShell = "off"
		}
	}
	command, args := opts.Command, opts.Args
	interactive := command == ""
	if interactive {
		var shells []setting.TerminalShell
		if settings.Shell != setting.TerminalShellCustom {
			shells = m.detectShells(attached)
		}
		var err error
		if command, args, err = setting.ResolveTerminalLaunch(settings, shells); err != nil {
			return Info{}, err
		}
	}
	env := terminalEnviron(route.Proxy().Environ(base), settings.Environment, m.root)
	if interactive && settings.Shell == setting.TerminalShellCustom && filepath.Base(command) == command {
		// Both exec.Command and CreateProcess otherwise search the parent's
		// PATH for a name before applying an explicit child environment.
		path := hostshell.SearchEnvironmentFrom(env).LookPath(command)
		if path == "" {
			return Info{}, fmt.Errorf("could not start the terminal. Command %q was not found on PATH. Set its path in Settings › Terminal", command)
		}
		command = path
	}
	var io terminalIO
	if grant != nil {
		io, err = grant.Start(ctx, elevation.Launch{Path: command, Args: args, Env: env, Dir: cwd, Cols: cols, Rows: rows, TTY: true, Interactive: true})
	} else {
		io, err = startTerminalIO(command, args, env, cwd, cols, rows)
	}
	if err != nil {
		if interactive {
			return Info{}, fmt.Errorf("could not start the terminal shell %q. Check Command in Settings › Terminal: %w", command, err)
		}
		return Info{}, fmt.Errorf("start %s: %w", command, err)
	}
	sess := &terminalSession{
		access: grant != nil, account: access,
		id:          id,
		title:       title,
		cwd:         cwd,
		cols:        cols,
		rows:        rows,
		placement:   Docked,
		alive:       true,
		interactive: interactive,
		program:     filepath.Base(command),
		startedAt:   time.Now().UTC(),
		io:          io,
		writer:      newPtyWriter(io),
		readDone:    make(chan struct{}),
	}
	m.mu.Lock()
	m.nextNumber++
	sess.number = m.nextNumber
	sess.outputSink = m.outputSink
	if sess.outputSink == nil && m.bus != nil {
		sess.outputSink = m.bus
	}
	m.items[id] = sess
	m.order = append(m.order, id)
	info := sess.info()
	m.mu.Unlock()
	if prepare != nil {
		if err := prepare(info); err != nil {
			m.Close(id)
			return Info{}, fmt.Errorf("prepare terminal %s: %w", id, err)
		}
	}
	go m.readLoop(sess)
	go m.waitLoop(sess)
	return info, nil
}

// List returns terminals in creation order.
func (m *Manager) List() []Info {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.order))
	for _, id := range m.order {
		if s := m.items[id]; s != nil {
			out = append(out, s.info())
		}
	}
	return out
}

// Get returns one session snapshot.
func (m *Manager) Get(id string) (Info, bool) {
	if m == nil {
		return Info{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.items[id]
	if s == nil {
		return Info{}, false
	}
	return s.info(), true
}

// Write sends bytes to the PTY (keystrokes, paste).
func (m *Manager) Write(id string, data []byte) error {
	if m == nil {
		return fmt.Errorf("terminal manager is nil")
	}
	if len(data) == 0 {
		return nil
	}
	m.mu.Lock()
	s := m.items[id]
	m.mu.Unlock()
	if s == nil || s.writer == nil {
		return fmt.Errorf("terminal %s not found", id)
	}
	_, err := s.writer.Write(data)
	if err != nil {
		return fmt.Errorf("terminal %s write: %w", id, err)
	}
	return nil
}

// Resize updates the PTY winsize.
func (m *Manager) Resize(id string, cols, rows int) error {
	if m == nil {
		return fmt.Errorf("terminal manager is nil")
	}
	cols, rows = NormalizeSize(cols, rows)
	m.mu.Lock()
	s := m.items[id]
	m.mu.Unlock()
	if s == nil || s.io == nil {
		return fmt.Errorf("terminal %s not found", id)
	}
	if err := s.io.SetSize(cols, rows); err != nil {
		return fmt.Errorf("terminal %s resize to %dx%d: %w", id, cols, rows, err)
	}
	m.mu.Lock()
	if m.items[id] == s {
		s.cols, s.rows = cols, rows
	}
	m.mu.Unlock()
	return nil
}

// SetTitle stores an application OSC title, not the user-visible terminal name.
func (m *Manager) SetTitle(id, title string) {
	if m == nil || title == "" {
		return
	}
	m.mu.Lock()
	changed := false
	if s := m.items[id]; s != nil && s.title != title {
		s.title = title
		changed = true
	}
	m.mu.Unlock()
	if changed {
		m.emit(TitleMsg{ID: id, Title: title})
	}
}

func (m *Manager) rename(id, name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.items[id]
	if s == nil {
		return fmt.Errorf("terminal %s not found", id)
	}
	s.name = strings.TrimSpace(name)
	return nil
}

// SetCWD records the child's reported working directory (OSC 7). No event
// is published: snapshots pick it up on the next List/Get.
func (m *Manager) SetCWD(id, cwd string) {
	if m == nil || cwd == "" {
		return
	}
	m.mu.Lock()
	if s := m.items[id]; s != nil {
		s.cwd = cwd
	}
	m.mu.Unlock()
}

// SetPlacement records docked vs floating for the activity list.
func (m *Manager) SetPlacement(id string, p Placement) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if s := m.items[id]; s != nil {
		s.placement = p
	}
	m.mu.Unlock()
}

// Close kills the PTY and removes the session.
//
// Close is an explicit command, often called from Bubble Tea's Update
// goroutine (terminal close actions and workspace switches). It deliberately
// does not echo a completion event through the event bus: eventbus.Bus.Send calls
// Program.Send synchronously, which would wait on the same Update goroutine
// and deadlock. Callers already own the corresponding presentation teardown.
func (m *Manager) Close(id string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	s := m.items[id]
	if s == nil {
		m.mu.Unlock()
		return
	}
	delete(m.items, id)
	for i, existing := range m.order {
		if existing == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	m.mu.Unlock()
	if s.writer != nil {
		s.writer.stop()
	}
	if s.io != nil {
		_ = s.io.Close()
	}
	if s.writer != nil {
		s.writer.wait(2 * time.Second)
	}
}

// CloseAll tears down every PTY. Safe to call from Workspace.Close.
func (m *Manager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	ids := append([]string(nil), m.order...)
	m.mu.Unlock()
	for _, id := range ids {
		m.Close(id)
	}
}

func (m *Manager) readLoop(s *terminalSession) {
	defer close(s.readDone)
	buf := make([]byte, 8192)
	for {
		n, err := s.io.Read(buf)
		if n > 0 {
			data := make([]byte, n)
			copy(data, buf[:n])
			if s.outputSink != nil {
				s.outputSink.Send(OutputMsg{ID: s.id, Data: data})
			}
		}
		if err != nil {
			return
		}
	}
}

func (m *Manager) waitLoop(s *terminalSession) {
	code, err := s.io.Wait()
	endedAt := time.Now().UTC()
	// Retain the exited view, not a live input worker or its queued bytes.
	s.writer.stop()
	// Never publish exit ahead of the reader's final accepted bytes. Close does
	// not join these publishers: a downstream synchronous bus may be UI-owned.
	<-s.readDone
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	m.mu.Lock()
	if existing := m.items[s.id]; existing == s {
		state := processExitState(s.io, code, err)
		existing.alive = false
		existing.endedAt = endedAt
		existing.state = state
		existing.exitCode = code
		existing.exitErr = errStr
		m.mu.Unlock()
		exit := ExitedMsg{ID: s.id, ProcessState: state, ExitCode: code, Err: errStr}
		if s.outputSink != nil {
			s.outputSink.Send(exit)
		}
		m.emit(exit)
		return
	}
	m.mu.Unlock()
}

// isInteractive reports a terminal that runs the user's shell, not its own
// command.
func (m *Manager) isInteractive(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.items[id]
	return s != nil && s.interactive
}

func (m *Manager) emit(msg any) {
	m.mu.Lock()
	bus := m.bus
	m.mu.Unlock()
	if bus != nil {
		bus.Send(msg)
	}
}

func (s *terminalSession) info() Info {
	pid := 0
	if s.io != nil {
		pid = s.io.Pid()
	}
	state := s.state
	if state == "" {
		if s.alive {
			state = ProcessRunning
		} else {
			state = ProcessExited
		}
	}
	return Info{
		Access: s.access, Account: s.account, HostWindows: runtime.GOOS == "windows" && s.access,
		ProcessState: state,
		ID:           s.id,
		Title:        s.title,
		Name:         s.name,
		Number:       s.number,
		CWD:          s.cwd,
		PID:          pid,
		Cols:         s.cols,
		Rows:         s.rows,
		Placement:    s.placement,
		Alive:        s.alive,
		ExitCode:     s.exitCode,
		ExitErr:      s.exitErr,
		Shell:        s.interactive,
		Command:      s.program,
		StartedAt:    s.startedAt,
		EndedAt:      s.endedAt,
	}
}
