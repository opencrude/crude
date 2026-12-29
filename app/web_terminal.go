package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"crude/app/webshell"
	"crude/core/remoteaccess"
	"crude/core/remotelink"
	"crude/internal/buildinfo"
	"crude/internal/termstream"
	"crude/workspace"
)

// webTerminals relays browser terminals to the shells that the core hosts
// for paired devices. A device has at most one shell. A browser that
// connects again within the session grace period gets the same shell back,
// redrawn for its screen; the shell stops when the grace period ends, when
// the device is revoked or when remote access turns off.
type webTerminals struct {
	ctx    context.Context
	access *remoteaccess.Authority
	logger workspace.Logger
	start  func(device string, resume bool) (shellProcess, error)

	mu     sync.Mutex
	shells map[string]*hostedShell
	closed bool
	wg     sync.WaitGroup
}

// shellProcess is a running web shell: the stream into it and out of it.
type shellProcess interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	// Wait returns when the process has exited.
	Wait() error
	// Kill ends the process at once.
	Kill()
}

// hostedShell is one device's running shell and the browser that views it.
type hostedShell struct {
	device  string
	process shellProcess
	in      *termstream.Writer
	cancel  context.CancelFunc

	mu      sync.Mutex
	viewer  *webViewer
	idle    *time.Timer
	ending  *termstream.Close // why the shell is being stopped, once known
	stopped chan struct{}     // closed when the process has exited
}

// webViewer is one browser connection to a shell.
type webViewer struct {
	link io.ReadWriteCloser
	out  *termstream.Writer
	once sync.Once
}

// end sends why the stream ends, then closes the link. A browser that stopped
// reading gets the link closed after webViewerEndWait instead, so ending a
// viewer never waits on the network for long.
func (v *webViewer) end(reason termstream.Close) {
	v.once.Do(func() {
		timer := time.AfterFunc(webViewerEndWait, func() { _ = v.link.Close() })
		_ = v.out.Write(termstream.KindClose, termstream.EncodeClose(reason))
		timer.Stop()
		_ = v.link.Close()
	})
}

const (
	// webHelloTimeout bounds the wait for a viewer's first frame after the
	// link is up.
	webHelloTimeout = 30 * time.Second
	// webShellStopWait is how long a shell may take to save drafts and
	// detach after its input closed, before it is killed.
	webShellStopWait = 10 * time.Second
	// webViewerEndWait bounds the send of a viewer's Close frame.
	webViewerEndWait = 2 * time.Second
	// webLinkHandshakeTimeout bounds a link's handshake. A pairing waits for
	// two people, so it may take most of the owner's pairing window.
	webLinkHandshakeTimeout = 5 * time.Minute
)

func newWebTerminals(ctx context.Context, access *remoteaccess.Authority, logger workspace.Logger) *webTerminals {
	return &webTerminals{ctx: ctx, access: access, logger: logger, start: startWebShellProcess, shells: make(map[string]*hostedShell)}
}

// serve runs one browser terminal connection: the end-to-end handshake,
// which pairs a new device or authenticates a paired one, then the terminal
// stream inside the link.
//
// roundTrips carries the measured round trip of the connection, which the
// shell shows as its connection signal.
func (t *webTerminals) serve(ctx context.Context, carrier remotelink.Carrier, roundTrips <-chan time.Duration) error {
	handshake, cancel := context.WithTimeout(ctx, webLinkHandshakeTimeout)
	link, device, err := remotelink.Accept(handshake, carrier, t.access.Identity(), t.access)
	cancel()
	if err != nil {
		return err
	}
	viewer := &webViewer{link: link, out: termstream.NewWriter(link)}
	frames := termstream.NewReader(link)
	hello, err := readHello(frames, link)
	if err != nil {
		if errors.Is(err, errViewerVersion) {
			viewer.end(termstream.Close{Reason: termstream.CloseVersion, Message: "This page is from another Crude version. Reload it."})
		}
		_ = link.Close()
		return err
	}
	shell, err := t.attach(device.DeviceID, viewer, hello)
	if err != nil {
		viewer.end(termstream.Close{Reason: termstream.CloseFailed, Message: "Crude could not start a shell: " + err.Error()})
		return err
	}
	measured, stop := context.WithCancel(ctx)
	var relay sync.WaitGroup
	relay.Go(func() { shell.relayRoundTrips(measured, viewer, roundTrips) })
	err = shell.relayInput(viewer, frames)
	stop()
	relay.Wait()
	t.detach(shell, viewer)
	return err
}

// relayRoundTrips tells the shell how its viewer's connection does, until ctx
// ends or another viewer replaces this one.
func (s *hostedShell) relayRoundTrips(ctx context.Context, viewer *webViewer, roundTrips <-chan time.Duration) {
	for {
		select {
		case <-ctx.Done():
			return
		case rtt := <-roundTrips:
			s.mu.Lock()
			current := s.viewer == viewer
			s.mu.Unlock()
			event := termstream.Event{Kind: termstream.EventLink, Key: strconv.FormatInt(rtt.Microseconds(), 10)}
			if !current || s.in.Write(termstream.KindEvent, termstream.EncodeEvent(event)) != nil {
				return
			}
		}
	}
}

var errViewerVersion = errors.New("web terminal: the viewer speaks another stream version")

// readHello reads the viewer's first frame. A viewer that sends nothing in
// time is closed.
func readHello(frames *termstream.Reader, link io.Closer) (termstream.Hello, error) {
	timer := time.AfterFunc(webHelloTimeout, func() { _ = link.Close() })
	defer timer.Stop()
	frame, err := frames.Read()
	if err != nil {
		return termstream.Hello{}, err
	}
	if frame.Kind != termstream.KindHello {
		return termstream.Hello{}, errors.New("web terminal: the first frame is not a hello")
	}
	if termstream.HelloVersion(frame.Data) != termstream.Version {
		return termstream.Hello{}, errViewerVersion
	}
	hello, err := termstream.DecodeHello(frame.Data)
	if err != nil {
		return termstream.Hello{}, err
	}
	if !hello.Size.Valid() {
		return termstream.Hello{}, errors.New("web terminal: invalid size")
	}
	return hello, nil
}

// attach gives the viewer the device's shell, starting one when none runs.
// A viewer that the device had open elsewhere is told it was replaced.
func (t *webTerminals) attach(device string, viewer *webViewer, hello termstream.Hello) (*hostedShell, error) {
	for {
		shell, previous, stopping, err := t.attachOnce(device, viewer, hello)
		if previous != nil {
			// Outside the lock: the old browser may be slow to hear it.
			previous.end(termstream.Close{Reason: termstream.CloseReplaced, Message: "You opened Crude in another tab on this device."})
		}
		if stopping == nil {
			return shell, err
		}
		// The device's last shell is exiting. Wait for it outside the lock,
		// then start a new one.
		select {
		case <-stopping:
		case <-t.ctx.Done():
			return nil, t.ctx.Err()
		}
	}
}

// attachOnce returns the shell, or the channel to wait on while the device's
// last shell exits, and the viewer that the new one replaced.
func (t *webTerminals) attachOnce(device string, viewer *webViewer, hello termstream.Hello) (shell *hostedShell, previous *webViewer, stopping <-chan struct{}, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.ctx.Err() != nil {
		return nil, nil, nil, errors.New("remote access is closing")
	}
	if err := t.access.CheckDevice(t.ctx, device); err != nil {
		return nil, nil, nil, err
	}
	// The shell, not the paired device, owns the active conversation.
	kind, data := termstream.KindAttach, termstream.EncodeSize(hello.Size, nil)
	if hello.Call != "" {
		kind, data = termstream.KindRejoin, termstream.EncodeHello(hello)
	}
	if running := t.shells[device]; running != nil {
		running.mu.Lock()
		defer running.mu.Unlock()
		if running.ending != nil {
			return nil, nil, running.stopped, nil
		}
		if err := running.in.Write(kind, data); err != nil {
			return nil, nil, running.stopped, nil // its input is gone: it is exiting
		}
		previous = running.viewer
		running.viewer = viewer
		if running.idle != nil {
			running.idle.Stop()
			running.idle = nil
		}
		return running, previous, nil, nil
	}
	process, err := t.start(device, hello.Resume)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx, cancel := context.WithCancel(t.ctx)
	shell = &hostedShell{device: device, process: process, in: termstream.NewWriter(process.Stdin()), cancel: cancel, viewer: viewer, stopped: make(chan struct{})}
	if err := shell.in.Write(kind, data); err != nil {
		process.Kill()
		_ = process.Wait()
		cancel()
		return nil, nil, nil, err
	}
	t.shells[device] = shell
	t.wg.Add(3)
	go t.relayOutput(shell)
	go t.watchDevice(ctx, shell)
	go func() {
		defer t.wg.Done()
		<-ctx.Done()
		// After a normal exit this changes nothing: the shell already ended.
		// The core stops, often to start again as a newer Crude: the page
		// comes back by itself.
		t.stop(shell, termstream.Close{Reason: termstream.CloseStopping})
	}()
	return shell, nil, nil, nil
}

// relayInput moves the viewer's frames into the shell until the viewer
// leaves or another viewer replaces it.
func (s *hostedShell) relayInput(viewer *webViewer, frames *termstream.Reader) error {
	for {
		frame, err := frames.Read()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		switch frame.Kind {
		case termstream.KindInput, termstream.KindEvent:
		case termstream.KindAudio:
			if _, err := termstream.DecodeAudio(frame.Data); err != nil {
				return err
			}
		case termstream.KindResize:
			size, err := termstream.DecodeSize(frame.Data)
			if err != nil || !size.Valid() {
				return errors.New("web terminal: invalid size")
			}
		default:
			return fmt.Errorf("web terminal: unexpected frame %d from the viewer", frame.Kind)
		}
		s.mu.Lock()
		current := s.viewer == viewer
		s.mu.Unlock()
		if !current {
			return nil
		}
		if err := s.in.Write(frame.Kind, frame.Data); err != nil {
			return err
		}
	}
}

// detach starts the grace period when the leaving viewer still owns the
// shell. The shell stops when no viewer came back by its end.
func (t *webTerminals) detach(shell *hostedShell, viewer *webViewer) {
	_ = viewer.link.Close()
	shell.mu.Lock()
	defer shell.mu.Unlock()
	if shell.viewer != viewer || shell.ending != nil {
		return
	}
	shell.viewer = nil
	grace := t.access.GracePeriod()
	shell.idle = time.AfterFunc(grace, func() {
		shell.mu.Lock()
		idle := shell.viewer == nil
		shell.mu.Unlock()
		if idle {
			t.stop(shell, termstream.Close{Reason: termstream.CloseExited})
		}
	})
}

// relayOutput moves the shell's frames to its current viewer until the
// shell exits. Output while no viewer is attached is dropped: the next
// viewer gets a full redraw.
func (t *webTerminals) relayOutput(shell *hostedShell) {
	defer t.wg.Done()
	frames := termstream.NewReader(shell.process.Stdout())
	var closing *termstream.Close
	for {
		frame, err := frames.Read()
		if err != nil {
			break
		}
		switch frame.Kind {
		case termstream.KindOutput, termstream.KindNotify, termstream.KindWithdraw, termstream.KindKeyboard, termstream.KindPickFiles, termstream.KindTouch, termstream.KindAhead, termstream.KindRunOn, termstream.KindSound:
		case termstream.KindClose:
			if c, err := termstream.DecodeClose(frame.Data); err == nil {
				closing = &c
			}
			continue
		default:
			continue // a shell from this binary sends nothing else
		}
		shell.mu.Lock()
		viewer := shell.viewer
		shell.mu.Unlock()
		if viewer != nil && viewer.out.Write(frame.Kind, frame.Data) != nil {
			// A slow or gone browser must not stop the shell: its link
			// closes and its grace period starts.
			_ = viewer.link.Close()
		}
	}
	waitErr := shell.process.Wait()
	t.mu.Lock()
	if t.shells[shell.device] == shell {
		delete(t.shells, shell.device)
	}
	t.mu.Unlock()
	shell.mu.Lock()
	reason := closing
	if shell.ending != nil && shell.ending.Reason != "" {
		reason = shell.ending
	}
	if reason == nil {
		message := "Crude's shell stopped."
		if waitErr != nil {
			message = "Crude's shell stopped: " + waitErr.Error()
		}
		reason = &termstream.Close{Reason: termstream.CloseFailed, Message: message}
	}
	if shell.ending == nil {
		shell.ending = reason
	}
	viewer := shell.viewer
	shell.viewer = nil
	if shell.idle != nil {
		shell.idle.Stop()
	}
	shell.mu.Unlock()
	if viewer != nil {
		viewer.end(*reason)
	}
	close(shell.stopped)
	shell.cancel()
}

// watchDevice stops the shell when its device is revoked. Revocation also
// closes the shell's core session, so nothing it does after counts.
func (t *webTerminals) watchDevice(ctx context.Context, shell *hostedShell) {
	defer t.wg.Done()
	var revision uint64
	for {
		view, err := t.access.Watch(ctx, revision)
		if err != nil {
			return
		}
		revision = view.Revision
		if t.access.CheckDevice(ctx, shell.device) != nil {
			if ctx.Err() == nil {
				t.stop(shell, termstream.Close{Reason: termstream.CloseRevoked, Message: "This device was removed from Crude, or remote access was turned off."})
			}
			return
		}
	}
}

// stop asks the shell to quit: its input closes, so it saves drafts and
// detaches. A shell that does not exit in time is killed. The first reason
// given is the one the viewer sees.
func (t *webTerminals) stop(shell *hostedShell, reason termstream.Close) {
	shell.mu.Lock()
	if shell.ending == nil {
		shell.ending = &reason
	} else if shell.ending.Reason == "" {
		*shell.ending = reason
	}
	viewer := shell.viewer
	shell.mu.Unlock()
	if viewer != nil && reason.Reason != "" {
		viewer.end(reason)
	}
	_ = shell.process.Stdin().Close()
	select {
	case <-shell.stopped:
	case <-time.After(webShellStopWait):
		shell.process.Kill()
	}
}

// closeAll stops every shell, as when remote access turns off.
func (t *webTerminals) closeAll() {
	t.mu.Lock()
	shells := make([]*hostedShell, 0, len(t.shells))
	for _, shell := range t.shells {
		shells = append(shells, shell)
	}
	t.mu.Unlock()
	var wg sync.WaitGroup
	for _, shell := range shells {
		wg.Go(func() {
			t.stop(shell, termstream.Close{Reason: termstream.CloseRevoked, Message: "Remote access was turned off on the computer that runs Crude."})
		})
	}
	wg.Wait()
}

// wait refuses new shells and joins every shell's relays. Call it after the
// endpoint's sockets are joined.
func (t *webTerminals) wait() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.closeAll()
	t.wg.Wait()
}

// execShell is a web shell started as a child process of the core.
type execShell struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	waited chan struct{}
	err    error
}

func (p *execShell) Stdin() io.WriteCloser { return p.stdin }
func (p *execShell) Stdout() io.Reader     { return p.stdout }
func (p *execShell) Kill()                 { _ = p.cmd.Process.Kill() }
func (p *execShell) Wait() error {
	<-p.waited
	return p.err
}

// startWebShellProcess starts this executable as the device's web shell. Its
// environment says the terminal is Ghostty's and drops what names the core's
// own terminal, so the shell neither probes nor wraps for that terminal.
func startWebShellProcess(device string, resume bool) (shellProcess, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	home, err := buildinfo.Home()
	if err != nil {
		return nil, err
	}
	args := []string{"-web-shell", device}
	if resume {
		args = append(args, "-web-shell-resume")
	}
	cmd := exec.Command(program, args...)
	cmd.Env = webShellEnv(home, os.Environ())
	cmd.Dir = home
	cmd.SysProcAttr = detachedProcAttr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &execShell{cmd: cmd, stdin: stdin, stdout: stdout, waited: make(chan struct{})}
	// The shell writes its own log. Its stderr carries only what happens
	// before that log opens; keep the last lines for the failure message.
	var tail lastLines
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		tail.read(stderr)
	}()
	go func() {
		<-stderrDone
		p.err = cmd.Wait()
		if p.err != nil {
			if line := tail.last(); line != "" {
				p.err = fmt.Errorf("%w: %s", p.err, line)
			}
		}
		close(p.waited)
	}()
	return p, nil
}

// webShellEnvDrop names variables of the core's own terminal session.
var webShellEnvDrop = []string{
	"TERM", "COLORTERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "TERM_SESSION_ID", "TMUX", "TMUX_PANE", "STY",
	"WT_SESSION", "WT_PROFILE_ID", "SSH_TTY", "SSH_CONNECTION", "SSH_CLIENT", "KITTY_WINDOW_ID", "KITTY_PID",
	"WEZTERM_PANE", "WEZTERM_EXECUTABLE", "VTE_VERSION", "COLORFGBG", "ITERM_SESSION_ID", "ITERM_PROFILE",
	"LC_TERMINAL", "LC_TERMINAL_VERSION", "ALACRITTY_WINDOW_ID", "GHOSTTY_RESOURCES_DIR", "WINDOWID",
	expectedCoreOwnerEnv, buildinfo.HomeEnv,
}

func webShellEnv(home string, environ []string) []string {
	env := make([]string, 0, len(environ)+4)
	for _, value := range environ {
		key, _, _ := strings.Cut(value, "=")
		drop := false
		for _, name := range webShellEnvDrop {
			if strings.EqualFold(key, name) {
				drop = true
				break
			}
		}
		if !drop {
			env = append(env, value)
		}
	}
	return append(env, "TERM="+webShellTerm, "COLORTERM=truecolor", "TERM_PROGRAM=ghostty", buildinfo.HomeEnv+"="+home)
}

// lastLines keeps the last nonempty line of a stream, bounded in size.
type lastLines struct {
	mu   sync.Mutex
	line string
}

func (l *lastLines) read(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" {
			l.mu.Lock()
			l.line = webshell.Clip(line, 300)
			l.mu.Unlock()
		}
	}
	if scanner.Err() != nil {
		// A line over the limit stops Scan before EOF. Keep draining the
		// pipe so the child can exit and Wait can finish.
		_, _ = io.Copy(io.Discard, r)
		l.mu.Lock()
		if l.line == "" {
			l.line = "Crude could not read the shell error."
		}
		l.mu.Unlock()
	}
}

func (l *lastLines) last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.line
}
