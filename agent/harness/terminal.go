package harness

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"sync"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"

	"crude/internal/network"
	"crude/workspace/commandrun"
)

// terminals runs the commands that agents start with terminal/create. A
// command runs as an owned process tree, so killing it or closing the agent
// also ends every process that it started.
type terminals struct {
	proxy network.Proxy

	mu   sync.Mutex
	next int
	all  map[acp.TerminalId]*terminal
	// released keeps the output of terminals that the agent released until
	// their session ends: an agent can name a terminal in a tool result
	// after it released it, and the transcript keeps that output.
	released map[acp.TerminalId]*terminal
	// closed is set when the process closes: a command that starts after
	// that is stopped at once.
	closed bool
}

func newTerminals(proxy network.Proxy) *terminals {
	return &terminals{proxy: proxy, all: make(map[acp.TerminalId]*terminal), released: make(map[acp.TerminalId]*terminal)}
}

// terminal keeps a command's whole output in a file of its own, not in
// memory, until the agent releases the terminal. The agent's
// outputByteLimit, when it gives one, is how much of the newest output
// terminal/output returns; without one, it returns all of it.
type terminal struct {
	session acp.SessionId
	stop    func() error
	exited  chan struct{}

	mu     sync.Mutex
	file   *os.File
	size   int64
	limit  int64 // -1: no limit
	status *acp.TerminalExitStatus
	err    error
}

// create starts a command in dir. live reports whether the session is still
// open; it is checked under the lock that session release and close take, so
// a command that starts while its session is released is stopped and never
// kept.
func (t *terminals) create(request acp.CreateTerminalRequest, dir string, live func() bool) (acp.TerminalId, error) {
	if request.Command == "" {
		return "", errors.New("the command is empty")
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return "", errors.New("the agent is closing")
	}
	t.next++
	id := acp.TerminalId(fmt.Sprintf("term-%d", t.next))
	t.mu.Unlock()

	cmd := exec.Command(request.Command, request.Args...)
	cmd.Dir = dir
	cmd.Env = t.proxy.Environ(os.Environ())
	for _, variable := range request.Env {
		cmd.Env = append(cmd.Env, variable.Name+"="+variable.Value)
	}
	file, err := os.CreateTemp("", "crude-terminal-*.log")
	if err != nil {
		return "", err
	}
	// The file has no name once it is open: the output goes when the
	// terminal does, also if Crude stops.
	_ = os.Remove(file.Name())
	read, write, err := os.Pipe()
	if err != nil {
		_ = file.Close()
		return "", err
	}
	cmd.Stdout, cmd.Stderr = write, write
	stop, wait, err := commandrun.StartAgentPipeCommand(cmd)
	_ = write.Close()
	if err != nil {
		_ = read.Close()
		_ = file.Close()
		return "", err
	}
	limit := int64(-1)
	if request.OutputByteLimit != nil {
		limit = int64(min(*request.OutputByteLimit, uint64(1<<62)))
	}
	term := &terminal{session: request.SessionId, stop: stop, exited: make(chan struct{}), file: file, limit: limit}
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		defer func() { _ = read.Close() }()
		_, _ = io.Copy(term, read)
	}()
	go func() {
		err := wait()
		<-copied
		term.finish(cmd, err)
	}()
	t.mu.Lock()
	if t.closed || (live != nil && !live()) {
		t.mu.Unlock()
		term.kill()
		return "", errors.New("the session closed while the command started")
	}
	t.all[id] = term
	t.mu.Unlock()
	return id, nil
}

func (t *terminals) get(session acp.SessionId, id acp.TerminalId) (*terminal, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	term, ok := t.all[id]
	if !ok || term.session != session {
		return nil, acp.NewResourceNotFound(string(id))
	}
	return term, nil
}

// output returns the output of a terminal of a session, also of one that
// the agent released, for the transcript.
func (t *terminals) output(session acp.SessionId, id acp.TerminalId) (*terminal, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	term, ok := t.all[id]
	if !ok {
		term, ok = t.released[id]
	}
	return term, ok && term.session == session
}

func (t *terminals) release(session acp.SessionId, id acp.TerminalId) error {
	t.mu.Lock()
	term, ok := t.all[id]
	if ok && term.session == session {
		delete(t.all, id)
		t.released[id] = term
	}
	t.mu.Unlock()
	if !ok || term.session != session {
		return acp.NewResourceNotFound(string(id))
	}
	term.stopCommand()
	return nil
}

func (t *terminals) releaseSession(session acp.SessionId) {
	t.mu.Lock()
	var ended []*terminal
	for id, term := range t.all {
		if term.session == session {
			ended = append(ended, term)
			delete(t.all, id)
		}
	}
	for id, term := range t.released {
		if term.session == session {
			ended = append(ended, term)
			delete(t.released, id)
		}
	}
	t.mu.Unlock()
	for _, term := range ended {
		term.kill()
	}
}

func (t *terminals) closeAll() {
	t.mu.Lock()
	t.closed = true
	all := t.all
	t.all = make(map[acp.TerminalId]*terminal)
	maps.Copy(all, t.released)
	t.released = make(map[acp.TerminalId]*terminal)
	t.mu.Unlock()
	for _, term := range all {
		term.kill()
	}
}

// Write adds output to the terminal's file.
func (t *terminal) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.file == nil {
		return len(data), nil
	}
	n, err := t.file.WriteAt(data, t.size)
	t.size += int64(n)
	if err != nil && t.err == nil {
		t.err = err
	}
	// A full disk ends the copy; the command keeps running.
	return n, err
}

func (t *terminal) finish(cmd *exec.Cmd, err error) {
	status := &acp.TerminalExitStatus{}
	if state := cmd.ProcessState; state != nil {
		if signal := exitSignal(state); signal != "" {
			status.Signal = &signal
		} else if code := state.ExitCode(); code >= 0 {
			exitCode := uint32(code)
			status.ExitCode = &exitCode
		}
	} else if err != nil {
		failed := uint32(1)
		status.ExitCode = &failed
	}
	t.mu.Lock()
	t.status = status
	t.mu.Unlock()
	close(t.exited)
}

// snapshot returns the output: all of it, or the newest bytes within the
// agent's limit. Truncation drops the oldest bytes and never cuts a
// character, as the protocol asks.
func (t *terminal) snapshot() (string, bool, *acp.TerminalExitStatus) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var status *acp.TerminalExitStatus
	if t.status != nil {
		copied := *t.status
		status = &copied
	}
	if t.file == nil {
		return "", false, status
	}
	start := int64(0)
	if t.limit >= 0 && t.size > t.limit {
		start = t.size - t.limit
	}
	data := make([]byte, t.size-start)
	n, _ := t.file.ReadAt(data, start)
	data = data[:n]
	truncated := start > 0
	if truncated {
		cut := 0
		for cut < len(data) && !utf8.RuneStart(data[cut]) {
			cut++
		}
		data = data[cut:]
	}
	return string(data), truncated, status
}

// stopCommand ends the command and keeps its output.
func (t *terminal) stopCommand() {
	select {
	case <-t.exited:
	default:
		_ = t.stop()
	}
}

// kill ends the command and drops its output.
func (t *terminal) kill() {
	t.stopCommand()
	go func() {
		// The copy ends when the command's processes end.
		<-t.exited
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.file != nil {
			_ = t.file.Close()
			t.file = nil
		}
	}()
}
