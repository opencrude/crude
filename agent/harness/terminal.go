package harness

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"

	"crude/workspace/commandrun"
)

// defaultTerminalOutput bounds the output that Crude keeps for a terminal
// when the agent gives no limit.
const defaultTerminalOutput = 1 << 20

// maxTerminals bounds the terminals that one process can hold open.
const maxTerminals = 64

// terminals runs the commands that agents start with terminal/create. A
// command runs as an owned process tree, so killing it or closing the agent
// also ends every process that it started.
type terminals struct {
	mu   sync.Mutex
	next int
	all  map[acp.TerminalId]*terminal
	// closed is set when the process closes: a command that starts after
	// that is stopped at once.
	closed bool
}

func newTerminals() *terminals { return &terminals{all: make(map[acp.TerminalId]*terminal)} }

type terminal struct {
	session acp.SessionId
	stop    func() error
	exited  chan struct{}

	mu        sync.Mutex
	output    []byte
	limit     int
	truncated bool
	status    *acp.TerminalExitStatus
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
	if len(t.all) >= maxTerminals {
		t.mu.Unlock()
		return "", fmt.Errorf("the agent has %d open terminals; release one first", maxTerminals)
	}
	t.next++
	id := acp.TerminalId(fmt.Sprintf("term-%d", t.next))
	t.mu.Unlock()

	cmd := exec.Command(request.Command, request.Args...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	for _, variable := range request.Env {
		cmd.Env = append(cmd.Env, variable.Name+"="+variable.Value)
	}
	read, write, err := os.Pipe()
	if err != nil {
		return "", err
	}
	cmd.Stdout, cmd.Stderr = write, write
	stop, wait, err := commandrun.StartPipeCommand(cmd)
	_ = write.Close()
	if err != nil {
		_ = read.Close()
		return "", err
	}
	limit := defaultTerminalOutput
	if request.OutputByteLimit != nil {
		limit = int(min(*request.OutputByteLimit, 64<<20))
	}
	term := &terminal{session: request.SessionId, stop: stop, exited: make(chan struct{}), limit: limit}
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

func (t *terminals) release(session acp.SessionId, id acp.TerminalId) error {
	t.mu.Lock()
	term, ok := t.all[id]
	if ok && term.session == session {
		delete(t.all, id)
	}
	t.mu.Unlock()
	if !ok || term.session != session {
		return acp.NewResourceNotFound(string(id))
	}
	term.kill()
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
	t.mu.Unlock()
	for _, term := range all {
		term.kill()
	}
}

// Write keeps the newest output within the limit. Truncation drops the
// oldest bytes and never cuts a character, as the protocol asks.
func (t *terminal) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.output = append(t.output, data...)
	if excess := len(t.output) - t.limit; excess > 0 {
		cut := excess
		for cut < len(t.output) && !utf8.RuneStart(t.output[cut]) {
			cut++
		}
		t.output = append(t.output[:0:0], t.output[cut:]...)
		t.truncated = true
	}
	return len(data), nil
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

func (t *terminal) snapshot() (string, bool, *acp.TerminalExitStatus) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var status *acp.TerminalExitStatus
	if t.status != nil {
		copied := *t.status
		status = &copied
	}
	return string(t.output), t.truncated, status
}

func (t *terminal) kill() {
	select {
	case <-t.exited:
		return
	default:
	}
	_ = t.stop()
}
