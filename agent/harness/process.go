package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/buildinfo"
	"crude/workspace/commandrun"
)

// stderrTailBytes bounds the diagnostics kept from an agent program. Agents
// can log without end; the tail is for the error that a person reads.
const stderrTailBytes = 8 << 10

// initializeTimeout bounds the handshake. A program that does not answer in
// this time is not an ACP agent, or it waits for input that Crude cannot see.
// The first start of a large program can take a minute on a slow computer,
// while its virus scanner reads it. The download is not part of this time.
const initializeTimeout = 3 * time.Minute

// process is one running agent program and its ACP connection. One process
// serves every session of one agent command: agents keep sessions apart by
// id, and a warm process starts the next turn at once.
type process struct {
	key     string
	dir     string
	command Command
	// root is the workspace folder as the agent sees it, when that is not
	// the host's folder. Only a clean room sets it.
	root string
	// isolated is a clean room: the agent has no file or terminal access to
	// this computer, so Crude offers none and refuses every such request.
	isolated bool
	conn     *acp.ClientSideConnection
	init     acp.InitializeResponse
	// steers reports that the agent takes input during a turn.
	steers bool
	stderr *stderrTail
	client *clientHandler

	closeOnce sync.Once
	closeErr  error
	done      chan struct{}

	stop func() error
	wait func() error
	in   io.WriteCloser
	out  io.ReadCloser

	mu       sync.Mutex
	users    int
	lastUsed time.Time
}

// startProcess starts an agent program and runs the ACP handshake.
func startProcess(ctx context.Context, key string, command Command, parent string) (*process, error) {
	// A pooled program can scan its current folder before initialize.
	// Neither the core's home nor a previous project belongs to this session.
	parent, err := filepath.Abs(parent)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, "start-")
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			_ = os.Remove(dir)
		}
	}()
	cmd := exec.Command(command.Path, command.Args...)
	cmd.Dir = dir
	cmd.Env = agentEnviron(cmd.Environ(), command.Unset, command.Env)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		_ = stdout.Close()
		_ = stdin.Close()
		return nil, err
	}
	cmd.Stderr = stderrWrite
	stop, wait, err := commandrun.StartPipeCommand(cmd)
	_ = stderrWrite.Close()
	if err != nil {
		_ = stdout.Close()
		_ = stdin.Close()
		_ = stderrRead.Close()
		return nil, fmt.Errorf("start %s: %w", command.displayName(), err)
	}
	started = true // process.close owns the folder now
	transport := &Transport{In: stdin, Out: stdout, Stderr: stderrRead, Stop: stop, Wait: wait}
	return connect(ctx, key, dir, command, transport, false)
}

// startCleanRoom starts a clean room through the installed starter and runs
// the ACP handshake with the Crude agent in it.
func startCleanRoom(ctx context.Context, key string, room CleanRoom, progress func(string)) (*process, error) {
	rooms, err := installedCleanRooms()
	if err != nil {
		return nil, err
	}
	transport, err := rooms.Start(ctx, room, progress)
	if err != nil {
		return nil, err
	}
	name := transport.Name
	if name == "" {
		name = cleanRoomName
	}
	command := Command{Agent: Agent{ID: provider.CleanRoomAgent, Name: name}}
	return connect(ctx, key, "", command, transport, true)
}

// connect runs the ACP handshake over a transport. dir is the start folder
// that the process removes when it closes; a clean room has none.
func connect(ctx context.Context, key, dir string, command Command, transport *Transport, isolated bool) (*process, error) {
	tail := newStderrTail()
	if transport.Stderr != nil {
		go func() {
			defer close(tail.done)
			if closer, ok := transport.Stderr.(io.Closer); ok {
				defer func() { _ = closer.Close() }()
			}
			_, _ = io.Copy(tail, transport.Stderr)
		}()
	} else {
		close(tail.done)
	}
	p := &process{
		key: key, dir: dir, command: command, stderr: tail,
		root: transport.Root, isolated: isolated,
		done: make(chan struct{}),
		stop: transport.Stop, wait: transport.Wait, in: transport.In, out: transport.Out,
		lastUsed: time.Now(),
	}
	p.client = newClientHandler(p)
	p.conn = acp.NewClientSideConnection(p.client, transport.In, transport.Out)
	go func() {
		select {
		case <-p.conn.Done():
			_ = p.close()
		case <-p.done:
		}
	}()
	if transport.Refusals != nil {
		go p.showRefusals(transport.Refusals)
	}

	initCtx, cancel := context.WithTimeout(ctx, initializeTimeout)
	defer cancel()
	title := "Crude"
	capabilities := acp.ClientCapabilities{
		Fs:          acp.FileSystemCapabilities{ReadTextFile: !command.OwnReads, WriteTextFile: true},
		Terminal:    true,
		Elicitation: &acp.ElicitationCapabilities{Form: &acp.ElicitationFormCapabilities{}},
		Plan:        &acp.PlanCapabilities{},
		Session: &acp.ClientSessionCapabilities{
			Compaction: &acp.CompactionCapabilities{},
			Notices:    &acp.NoticeCapabilities{},
			TokenUsage: &acp.TokenUsageCapabilities{},
		},
		// An agent that runs commands in a shell of its own sends what
		// they print, in pieces.
		Meta: acp.Meta{"terminal_output_delta": json.RawMessage("true")},
	}
	if isolated {
		// The clean room keeps its own copy of the workspace and runs its own
		// commands. It never reaches this computer's files or terminals.
		capabilities.Fs = acp.FileSystemCapabilities{}
		capabilities.Terminal = false
		capabilities.Meta = nil
	}
	init, err := p.conn.Initialize(initCtx, acp.InitializeRequest{
		ProtocolVersion:    acp.ProtocolVersionNumber,
		ClientInfo:         &acp.Implementation{Name: "crude", Title: &title, Version: buildinfo.Version},
		ClientCapabilities: capabilities,
	})
	if err != nil {
		_ = p.close()
		return nil, p.failure("start", err)
	}
	if init.ProtocolVersion != acp.ProtocolVersionNumber {
		_ = p.close()
		return nil, turnloop.ExternalSetupError(fmt.Errorf("%s uses ACP version %d; Crude uses version %d", command.displayName(), init.ProtocolVersion, acp.ProtocolVersionNumber))
	}
	if command.NoPictures {
		init.AgentCapabilities.PromptCapabilities.Image = false
	}
	p.init, p.steers = init, steersTurns(init)
	return p, nil
}

// showRefusals shows each refused guest message in the running turn of its
// session. A refusal with no running turn stays in the audit log only.
func (p *process) showRefusals(refusals <-chan Refusal) {
	for {
		select {
		case <-p.done:
			return
		case refusal, ok := <-refusals:
			if !ok {
				return
			}
			route := p.client.find(acp.SessionId(refusal.Session))
			if route == nil {
				continue
			}
			if sink, ok := route.current().(*turnSink); ok && sink != nil {
				sink.refused(refusal.Text)
			}
		}
	}
}

// agentDir is the session folder to send to the agent for a host folder.
func (p *process) agentDir(cwd string) string {
	if p.root != "" {
		return p.root
	}
	return cwd
}

// displayPath shows an agent's path as Crude shows it to the person.
func (p *process) displayPath(name string) string { return relativeToRoot(p.root, name) }

// steersTurns reports whether the agent offers the steering extension.
func steersTurns(init acp.InitializeResponse) bool {
	var steering struct {
		Supported bool `json:"supported"`
	}
	return json.Unmarshal(init.Meta["steering"], &steering) == nil && steering.Supported
}

// alive reports whether the connection is still open. The connection ends
// before close marks the process done, so a dead program never looks alive
// in the short time between the two.
func (p *process) alive() bool {
	select {
	case <-p.done:
		return false
	default:
	}
	if p.conn == nil {
		return true
	}
	select {
	case <-p.conn.Done():
		return false
	default:
		return true
	}
}

// failure explains an error of the connection with the program's own last
// diagnostics, because "connection closed" alone does not tell a person why.
func (p *process) failure(action string, err error) error {
	if err == nil {
		return nil
	}
	name := p.command.displayName()
	if !p.alive() || errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
		detail := p.stderr.text(200 * time.Millisecond)
		if detail != "" {
			return fmt.Errorf("%s stopped: %s", name, lastLines(detail, 6))
		}
		return fmt.Errorf("%s stopped", name)
	}
	if request, ok := errors.AsType[*acp.RequestError](err); ok {
		return fmt.Errorf("%s could not %s: %s", name, action, request.Message)
	}
	return fmt.Errorf("%s could not %s: %w", name, action, err)
}

// close ends the connection and the program's process tree.
func (p *process) close() error {
	p.closeOnce.Do(func() {
		defer close(p.done)
		p.client.close()
		exited, timerDone := make(chan struct{}), make(chan struct{})
		var stopErr error
		go func() {
			defer close(timerDone)
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case <-exited:
			case <-timer.C:
				stopErr = p.stop()
			}
		}()
		_ = p.in.Close()
		_ = p.out.Close()
		p.closeErr = p.wait()
		close(exited)
		<-timerDone
		if p.command.ToolDir != "" {
			_ = os.RemoveAll(p.command.ToolDir)
		}
		// Leave any files the program saved here intact.
		if p.dir != "" {
			_ = os.Remove(p.dir)
		}
		if stopErr != nil && !errors.Is(stopErr, os.ErrProcessDone) {
			p.closeErr = errors.Join(p.closeErr, stopErr)
		}
	})
	return p.closeErr
}

func (p *process) acquire() {
	p.mu.Lock()
	p.users++
	p.lastUsed = time.Now()
	p.mu.Unlock()
}

func (p *process) release() {
	p.mu.Lock()
	p.users--
	p.lastUsed = time.Now()
	p.mu.Unlock()
}

func (p *process) idleSince() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastUsed, p.users == 0
}

func (c Command) displayName() string {
	if strings.TrimSpace(c.Agent.Name) != "" {
		return c.Agent.Name
	}
	if c.Path != "" {
		return baseName(c.Path)
	}
	return "The agent"
}

func baseName(path string) string {
	path = strings.TrimRight(path, `/\`)
	if i := strings.LastIndexAny(path, `/\`); i >= 0 {
		path = path[i+1:]
	}
	return strings.TrimSuffix(path, ".exe")
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// stderrTail keeps the last bytes that a program wrote to stderr.
type stderrTail struct {
	mu   sync.Mutex
	data []byte
	done chan struct{}
}

func newStderrTail() *stderrTail { return &stderrTail{done: make(chan struct{})} }

func (t *stderrTail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, b...)
	if excess := len(t.data) - stderrTailBytes; excess > 0 {
		t.data = append(t.data[:0:0], t.data[excess:]...)
	}
	return len(b), nil
}

func (t *stderrTail) text(settle time.Duration) string {
	if settle > 0 {
		timer := time.NewTimer(settle)
		select {
		case <-t.done:
		case <-timer.C:
		}
		timer.Stop()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.data), "\uFFFD"))
}
