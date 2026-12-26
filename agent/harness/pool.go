package harness

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"crude/agent/provider"
	"crude/agent/turnloop"
)

// DefaultIdleTimeout is how long an agent program with no running turn
// stays open. A warm program answers the next turn at once; most agents
// take seconds to start.
const DefaultIdleTimeout = 15 * time.Minute

// Pool keeps one running process for each agent command.
type Pool struct {
	Installer   *Installer
	IdleTimeout time.Duration

	mu       sync.Mutex
	procs    map[string]*process
	starting map[string]*startCall
	// shut is set by Close. After it no start begins, and a start that
	// ends after it closes its process instead of publishing it.
	shut bool
	// starts counts the starts that run, so Close waits for them.
	starts sync.WaitGroup
	// drops counts the programs that left the pool and still close.
	drops sync.WaitGroup
	// stopStarts cancels the starts that run when Close begins.
	startCtx   context.Context
	stopStarts context.CancelFunc
	reaper     sync.Once
	closed     chan struct{}
	once       sync.Once
}

// errPoolClosed refuses a turn that starts while Crude closes its agents.
var errPoolClosed = errors.New("the agent pool is closing")

// startCall is a start that runs. It belongs to the pool, not to the turn
// that asked for it: a first start downloads the agent, and a person who
// stops the turn, or sends the message again, must not start that over.
type startCall struct {
	done chan struct{}
	p    *process
	err  error

	mu      sync.Mutex
	text    string
	changed chan struct{}
}

func newStartCall() *startCall {
	return &startCall{done: make(chan struct{}), changed: make(chan struct{})}
}

// report tells every turn that waits for the start what Crude does.
func (c *startCall) report(text string) {
	c.mu.Lock()
	c.text = text
	close(c.changed)
	c.changed = make(chan struct{})
	c.mu.Unlock()
}

// wait returns when the start ended or ctx is done.
func (c *startCall) wait(ctx context.Context, status func(string)) error {
	shown := ""
	for {
		c.mu.Lock()
		text, changed := c.text, c.changed
		c.mu.Unlock()
		if text != shown && status != nil {
			status(text)
		}
		shown = text
		select {
		case <-c.done:
			return nil
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (p *Pool) init() {
	p.mu.Lock()
	if p.procs == nil {
		p.procs = make(map[string]*process)
		p.starting = make(map[string]*startCall)
		p.closed = make(chan struct{})
		p.startCtx, p.stopStarts = context.WithCancel(context.Background())
	}
	p.mu.Unlock()
	p.reaper.Do(func() { go p.reap() })
}

// get returns the running process of an agent and starts it when none runs.
// Turns that want one agent share one start. status, when set, receives what
// Crude does while the start takes long.
func (p *Pool) get(ctx context.Context, want launch, status func(string)) (*process, error) {
	p.init()
	p.mu.Lock()
	if p.shut {
		p.mu.Unlock()
		return nil, errPoolClosed
	}
	if proc, ok := p.procs[want.key]; ok {
		if proc.alive() {
			proc.acquire()
			p.mu.Unlock()
			return proc, nil
		}
		delete(p.procs, want.key)
	}
	call, ok := p.starting[want.key]
	if !ok {
		call = newStartCall()
		p.starting[want.key] = call
		p.starts.Go(func() { p.start(call, want) })
	}
	p.mu.Unlock()
	if err := call.wait(ctx, status); err != nil {
		return nil, err
	}
	if call.err != nil {
		return nil, call.err
	}
	call.p.acquire()
	if !call.p.alive() {
		call.p.release()
		return nil, call.p.failure("start", io.EOF)
	}
	return call.p, nil
}

// start runs one start to its end and publishes the process.
func (p *Pool) start(call *startCall, want launch) {
	proc, err := p.launch(p.startCtx, want, call.report)
	p.mu.Lock()
	delete(p.starting, want.key)
	var late *process
	switch {
	case err != nil && p.shut:
		err = errPoolClosed
	case err != nil:
	case p.shut:
		// Close ran while the program started: it never joins the pool.
		late, proc, err = proc, nil, errPoolClosed
	default:
		p.procs[want.key] = proc
	}
	call.p, call.err = proc, err
	p.mu.Unlock()
	if late != nil {
		_ = late.close()
	}
	close(call.done)
}

// launch finds the program of an agent, starts it and runs the handshake. A
// clean room starts its virtual machine instead.
func (p *Pool) launch(ctx context.Context, want launch, report func(string)) (*process, error) {
	if room := want.address.CleanRoom; room != nil {
		proc, err := startCleanRoom(ctx, want.key, CleanRoom{Address: *room, Workspace: want.workspace}, report)
		if err != nil && !errors.Is(err, context.Canceled) {
			return nil, turnloop.ExternalSetupError(err)
		}
		return proc, err
	}
	command, err := p.Installer.Resolve(ctx, want.address, report)
	if err != nil {
		return nil, turnloop.ExternalSetupError(err)
	}
	if err := want.prepare(&command); err != nil {
		return nil, turnloop.ExternalSetupError(err)
	}
	return startProcess(ctx, want.key, command, p.Installer.accountsDir())
}

// Forget closes the process of a clean room's workspace folder, so that
// nothing still holds the clean room when it is discarded.
func (p *Pool) Forget(address provider.AgentAddress, workspace string) {
	p.init()
	key := launch{address: address, key: address.String()}.inWorkspace(workspace).key
	p.mu.Lock()
	proc, ok := p.procs[key]
	if ok {
		delete(p.procs, key)
	}
	p.mu.Unlock()
	if ok {
		_ = proc.close()
	}
}

// drop closes a process that failed, so the next turn starts a fresh one.
func (p *Pool) drop(proc *process) {
	p.mu.Lock()
	if current, ok := p.procs[proc.key]; ok && current == proc {
		delete(p.procs, proc.key)
	}
	p.closeLaterLocked(proc)
	p.mu.Unlock()
}

// closeLaterLocked closes a program that left the pool. Close waits for it, but
// not for one that leaves the pool after Close began: Close ends that one.
func (p *Pool) closeLaterLocked(proc *process) {
	if p.shut {
		go func() { _ = proc.close() }()
		return
	}
	p.drops.Go(func() { _ = proc.close() })
}

func (p *Pool) reap() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-p.closed:
			return
		case <-ticker.C:
		}
		timeout := p.IdleTimeout
		if timeout <= 0 {
			timeout = DefaultIdleTimeout
		}
		p.mu.Lock()
		for key, proc := range p.procs {
			since, unused := proc.idleSince()
			if !proc.alive() || (unused && time.Since(since) > timeout) {
				delete(p.procs, key)
				p.closeLaterLocked(proc)
			}
		}
		p.mu.Unlock()
	}
}

// Close ends every agent program of the pool. It stops new starts, cancels
// and waits for the starts that run, and then closes every program.
func (p *Pool) Close() {
	p.init()
	p.once.Do(func() { close(p.closed) })
	p.mu.Lock()
	p.shut = true
	p.stopStarts()
	p.mu.Unlock()
	p.starts.Wait()
	p.Installer.updates.Wait()
	p.mu.Lock()
	procs := p.procs
	p.procs = make(map[string]*process)
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, proc := range procs {
		wg.Go(func() { _ = proc.close() })
	}
	wg.Wait()
	p.drops.Wait()
}
