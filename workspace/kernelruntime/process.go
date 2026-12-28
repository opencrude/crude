package kernelruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"crude/workspace/commandrun"
)

const (
	outputTailBytes  = 16 << 10
	processWaitGrace = 2 * time.Second
	socketDrainWait  = time.Second
	killWarnAfter    = 10 * time.Second
)

// connectionInfo is the Jupyter connection file
// (https://jupyter-client.readthedocs.io/en/stable/kernels.html#connection-files).
type connectionInfo struct {
	ShellPort       int    `json:"shell_port"`
	IOPubPort       int    `json:"iopub_port"`
	StdinPort       int    `json:"stdin_port"`
	ControlPort     int    `json:"control_port"`
	HBPort          int    `json:"hb_port"`
	IP              string `json:"ip"`
	Key             string `json:"key"`
	Transport       string `json:"transport"`
	SignatureScheme string `json:"signature_scheme"`
	KernelName      string `json:"kernel_name"`
}

// process is one generation of a kernel: its program, connection file,
// sockets and goroutines. Only the kernel that launched it uses it.
type process struct {
	gen      uint64
	session  string
	key      []byte
	connFile string
	pid      int
	stop     func() error
	output   *tailBuffer

	shell, control, stdin, iopub, hb *zsocket
	channels                         *websocket.Conn
	serverID                         string

	exited  chan struct{}
	exitErr error // written before exited closes

	iopubSeen chan struct{}
	iopubOnce sync.Once
	ready     chan struct{} // closed when the kernel answered kernel_info
	readyOnce sync.Once
	hbStop    chan struct{}
	hbReplies chan struct{}

	mu       sync.Mutex
	waiters  map[string]chan message
	retiring bool

	readers    sync.WaitGroup
	wg         sync.WaitGroup
	retireOnce sync.Once
}

func newProcess(gen uint64) *process {
	return &process{
		gen:       gen,
		session:   newUUID(),
		output:    &tailBuffer{limit: outputTailBytes},
		exited:    make(chan struct{}),
		iopubSeen: make(chan struct{}),
		ready:     make(chan struct{}),
		hbStop:    make(chan struct{}),
		hbReplies: make(chan struct{}, 1),
		waiters:   map[string]chan message{},
	}
}

// launch writes a connection file and starts the kernel program of
// generation gen. The program runs in its own process group (Unix) or job
// (Windows) so its whole tree can be ended.
func (k *kernel) launch(ctx context.Context, gen uint64) (*process, error) {
	if k.location != nil && k.location.server != nil {
		return k.openChannels(ctx, gen)
	}
	s := k.svc
	dir, err := s.ensureRuntimeDir()
	if err != nil {
		return nil, err
	}
	ports, err := freePorts(5)
	if err != nil {
		return nil, fmt.Errorf("reserve kernel ports: %w", err)
	}
	key := randomHex(32)
	p := newProcess(gen)
	p.key = []byte(key)
	p.connFile = filepath.Join(dir, fmt.Sprintf("kernel-%s-%d.json", k.id, gen))
	conn := connectionInfo{
		ShellPort: ports[0], IOPubPort: ports[1], StdinPort: ports[2], ControlPort: ports[3], HBPort: ports[4],
		IP: "127.0.0.1", Key: key, Transport: "tcp", SignatureScheme: "hmac-sha256", KernelName: k.spec.Name,
	}
	if err := writeConnectionFile(p.connFile, conn); err != nil {
		return nil, err
	}
	argv := substituteArgv(k.spec.Argv, map[string]string{"connection_file": p.connFile, "resource_dir": k.spec.ResourceDir})
	base := newEnvironment(s.opts.Route.Proxy().Environ(s.environ), runtime.GOOS)
	if k.location != nil && k.location.dir != "" {
		bin := filepath.Dir(argv[0])
		base = newEnvironment(base.merge(map[string]string{"PATH": bin + string(filepath.ListSeparator) + "$PATH"}), runtime.GOOS)
	}
	overrides := map[string]string{}
	maps.Copy(overrides, k.spec.Env)
	// jupyter_server names the notebook, and ipykernel ends itself when the
	// parent process (this core) is gone.
	overrides["JPY_SESSION_NAME"] = k.notebook
	if runtime.GOOS != "windows" {
		overrides["JPY_PARENT_PID"] = strconv.Itoa(os.Getpid())
	}
	env := base.merge(overrides)
	merged := newEnvironment(env, runtime.GOOS)
	program := lookPath(runtime.GOOS, argv[0], merged.get("PATH"), merged.get("PATHEXT"))
	if program == "" {
		_ = os.Remove(p.connFile)
		return nil, fmt.Errorf("the kernel program %q was not found", argv[0])
	}
	cmd := exec.Command(program, argv[1:]...)
	cmd.Dir = k.dir
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = p.output, p.output
	cmd.WaitDelay = processWaitGrace
	stop, wait, err := commandrun.StartPipeCommand(cmd)
	if err != nil {
		_ = os.Remove(p.connFile)
		return nil, fmt.Errorf("start the kernel: %w", err)
	}
	p.pid, p.stop = cmd.Process.Pid, stop

	endpoint := func(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }
	identity := []byte(p.session)
	p.shell = newSocket(zmtpDealer, endpoint(conn.ShellPort), identity)
	p.control = newSocket(zmtpDealer, endpoint(conn.ControlPort), identity)
	p.stdin = newSocket(zmtpDealer, endpoint(conn.StdinPort), identity)
	p.iopub = newSocket(zmtpSub, endpoint(conn.IOPubPort), nil)
	p.hb = newSocket(zmtpReq, endpoint(conn.HBPort), identity)

	p.readers.Add(5)
	go k.readLoop(p, "shell", p.shell)
	go k.readLoop(p, "control", p.control)
	go k.readLoop(p, "stdin", p.stdin)
	go k.readLoop(p, "iopub", p.iopub)
	go p.readHeartbeats()
	p.wg.Add(2)
	go func() {
		defer p.wg.Done()
		p.exitErr = wait()
		close(p.exited)
		p.finishSockets(socketDrainWait)
		p.readers.Wait()
		k.processExited(p)
	}()
	go k.heartbeat(p)
	return p, nil
}

func writeConnectionFile(path string, conn connectionInfo) error {
	data, err := json.Marshal(conn)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write the kernel connection file: %w", err)
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write the kernel connection file: %w", err)
	}
	return nil
}

// freePorts reserves n distinct free TCP ports on the loopback address.
func freePorts(n int) ([]int, error) {
	listeners := make([]net.Listener, 0, n)
	defer func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}()
	ports := make([]int, 0, n)
	for range n {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		listeners = append(listeners, l)
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}
	return ports, nil
}

func (p *process) sockets() []*zsocket {
	return []*zsocket{p.shell, p.control, p.stdin, p.iopub, p.hb}
}

// finishSockets lets each socket read what the exited kernel already sent.
func (p *process) finishSockets(wait time.Duration) {
	var wg sync.WaitGroup
	for _, sock := range p.sockets() {
		wg.Go(func() { sock.Finish(wait) })
	}
	wg.Wait()
}

func (p *process) hasExited() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

func (p *process) isRetiring() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.retiring
}

func (p *process) markReady() { p.readyOnce.Do(func() { close(p.ready) }) }

// send signs and sends one message. An empty msgID gets a new UUID.
func (p *process) send(ctx context.Context, channel string, msgType, msgID string, content any, metadata any, parent json.RawMessage) (header, error) {
	h := newHeader(p.session, msgID, msgType)
	encodedContent, err := json.Marshal(content)
	if err != nil {
		return h, err
	}
	m := message{Header: h, RawParent: parent, Content: encodedContent}
	if metadata != nil {
		if m.Metadata, err = json.Marshal(metadata); err != nil {
			return h, err
		}
	}
	if p.channels != nil {
		return h, p.sendEnvelope(ctx, channel, m)
	}
	sock := p.shell
	switch channel {
	case "control":
		sock = p.control
	case "stdin":
		sock = p.stdin
	}
	frames, err := encodeMessage(p.key, m)
	if err != nil {
		return h, err
	}
	return h, sock.Send(ctx, frames)
}

// request sends a message and waits for the reply whose parent is it.
func (p *process) request(ctx context.Context, channel string, msgType string, content any) (message, error) {
	msgID := newUUID()
	reply := make(chan message, 1)
	p.mu.Lock()
	p.waiters[msgID] = reply
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.waiters, msgID)
		p.mu.Unlock()
	}()
	if _, err := p.send(ctx, channel, msgType, msgID, content, nil, nil); err != nil {
		return message{}, err
	}
	select {
	case m := <-reply:
		return m, nil
	case <-p.exited:
		return message{}, ErrKernelDead
	case <-ctx.Done():
		return message{}, ctx.Err()
	}
}

// deliver hands a reply to the request that waits for it.
func (p *process) deliver(m message) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	reply, ok := p.waiters[m.Parent.MsgID]
	if !ok {
		return false
	}
	delete(p.waiters, m.Parent.MsgID)
	reply <- m
	return true
}

func (p *process) readHeartbeats() {
	defer p.readers.Done()
	for {
		if _, err := p.hb.Recv(); err != nil {
			return
		}
		select {
		case p.hbReplies <- struct{}{}:
		default:
		}
	}
}

// outputTail returns the end of the kernel's output for an error message.
func (p *process) outputTail() string {
	tail := strings.TrimSpace(p.output.String())
	if tail == "" {
		return ""
	}
	lines := strings.Split(tail, "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	return "\n" + strings.Join(lines, "\n")
}

// retire ends the process. A graceful retire first sends shutdown_request
// and waits until ctx ends; then it ends the process tree, closes the sockets,
// joins every goroutine and removes the connection file.
func (k *kernel) retire(ctx context.Context, p *process, graceful, restart bool) {
	p.retireOnce.Do(func() {
		p.mu.Lock()
		p.retiring = true
		p.mu.Unlock()
		if p.channels != nil {
			_ = p.channels.CloseNow()
			p.wg.Wait()
			return
		}
		if graceful && !p.hasExited() {
			// As jupyter_client: ask the kernel, then terminate the group,
			// each for half of the shutdown wait, then kill the tree.
			half := k.svc.shutdownWait / 2
			wait, cancel := context.WithTimeout(ctx, half)
			if _, err := p.request(wait, "control", "shutdown_request", map[string]any{"restart": restart}); err == nil {
				select {
				case <-p.exited:
				case <-wait.Done():
				}
			}
			cancel()
			if !p.hasExited() && ctx.Err() == nil && terminateProcessGroup(p.pid) == nil {
				select {
				case <-p.exited:
				case <-ctx.Done():
				case <-time.After(half):
				}
			}
		}
		if !p.hasExited() {
			if err := p.stop(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				k.svc.logf("kernelruntime: stop kernel %s: %v", k.id, err)
			}
		}
		select {
		case <-p.exited:
		case <-time.After(killWarnAfter):
			k.svc.logf("kernelruntime: kernel %s did not exit after it was stopped; waiting", k.id)
			<-p.exited
		}
		close(p.hbStop)
		for _, sock := range p.sockets() {
			sock.Close()
		}
		p.readers.Wait()
		p.wg.Wait()
		if err := os.Remove(p.connFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			k.svc.logf("kernelruntime: remove connection file: %v", err)
		}
	})
}

// tailBuffer keeps the last bytes written to it.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	data  []byte
}

func (t *tailBuffer) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, b...)
	if over := len(t.data) - t.limit; over > 0 {
		t.data = append(t.data[:0], t.data[over:]...)
	}
	return len(b), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}
