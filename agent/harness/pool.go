package harness

import (
	"context"
	"errors"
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
	// stopStarts cancels the starts that run when Close begins.
	startCtx   context.Context
	stopStarts context.CancelFunc
	reaper     sync.Once
	closed     chan struct{}
	once       sync.Once
}

// errPoolClosed refuses a turn that starts while Crude closes its agents.
var errPoolClosed = errors.New("the agent pool is closing")

type startCall struct {
	done chan struct{}
	p    *process
	err  error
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

// get returns the running process for an agent address and starts it when
// none runs. Concurrent callers for one address share one start. workspace
// is the host folder of the turn; only a clean room depends on it.
func (p *Pool) get(ctx context.Context, address provider.AgentAddress, workspace string) (*process, error) {
	p.init()
	key := poolKey(address, workspace)
	for {
		p.mu.Lock()
		if p.shut {
			p.mu.Unlock()
			return nil, errPoolClosed
		}
		if proc, ok := p.procs[key]; ok {
			if proc.alive() {
				proc.acquire()
				p.mu.Unlock()
				return proc, nil
			}
			delete(p.procs, key)
		}
		if call, ok := p.starting[key]; ok {
			p.mu.Unlock()
			select {
			case <-call.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if call.err != nil {
				return nil, call.err
			}
			continue
		}
		call := &startCall{done: make(chan struct{})}
		p.starting[key] = call
		p.starts.Add(1)
		poolCtx := p.startCtx
		p.mu.Unlock()

		call.p, call.err = p.startFenced(ctx, poolCtx, key, address, workspace)
		p.mu.Lock()
		delete(p.starting, key)
		var late *process
		switch {
		case call.err != nil:
		case p.shut:
			// Close ran while the program started: it never joins the pool.
			late, call.p, call.err = call.p, nil, errPoolClosed
		default:
			p.procs[key] = call.p
			call.p.acquire()
		}
		p.mu.Unlock()
		if late != nil {
			_ = late.close()
		}
		close(call.done)
		p.starts.Done()
		return call.p, call.err
	}
}

// startFenced starts a program and stops the start when the caller gives up
// or the pool closes.
func (p *Pool) startFenced(ctx, poolCtx context.Context, key string, address provider.AgentAddress, workspace string) (*process, error) {
	startCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(poolCtx, cancel)
	defer stop()
	proc, err := p.start(startCtx, key, address, workspace)
	if err != nil && poolCtx.Err() != nil {
		return nil, errPoolClosed
	}
	return proc, err
}

func (p *Pool) start(ctx context.Context, key string, address provider.AgentAddress, workspace string) (*process, error) {
	if room := address.CleanRoom; room != nil {
		var progress func(string)
		if p.Installer != nil {
			progress = p.Installer.Progress
		}
		proc, err := startCleanRoom(ctx, key, CleanRoom{Address: *room, Workspace: workspace}, progress)
		if err != nil && !errors.Is(err, context.Canceled) {
			return nil, turnloop.ExternalSetupError(err)
		}
		return proc, err
	}
	command, err := p.Installer.Resolve(ctx, address)
	if err != nil {
		return nil, turnloop.ExternalSetupError(err)
	}
	return startProcess(ctx, key, command)
}

// Forget closes every process of a clean room's workspace folder, so that
// nothing still holds the clean room when it is discarded.
func (p *Pool) Forget(address provider.AgentAddress, workspace string) {
	p.init()
	key := poolKey(address, workspace)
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
	p.mu.Unlock()
	go func() { _ = proc.close() }()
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
		var idle []*process
		p.mu.Lock()
		for key, proc := range p.procs {
			since, unused := proc.idleSince()
			if !proc.alive() || (unused && time.Since(since) > timeout) {
				idle = append(idle, proc)
				delete(p.procs, key)
			}
		}
		p.mu.Unlock()
		for _, proc := range idle {
			_ = proc.close()
		}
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
	p.mu.Lock()
	procs := p.procs
	p.procs = make(map[string]*process)
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, proc := range procs {
		wg.Go(func() { _ = proc.close() })
	}
	wg.Wait()
}
