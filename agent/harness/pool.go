package harness

import (
	"context"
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
	reaper   sync.Once
	closed   chan struct{}
	once     sync.Once
}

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
	}
	p.mu.Unlock()
	p.reaper.Do(func() { go p.reap() })
}

// get returns the running process for an agent address and starts it when
// none runs. Concurrent callers for one address share one start.
func (p *Pool) get(ctx context.Context, address provider.AgentAddress) (*process, error) {
	p.init()
	key := address.String()
	for {
		p.mu.Lock()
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
		p.mu.Unlock()

		call.p, call.err = p.start(ctx, key, address)
		p.mu.Lock()
		delete(p.starting, key)
		if call.err == nil {
			p.procs[key] = call.p
			call.p.acquire()
		}
		p.mu.Unlock()
		close(call.done)
		return call.p, call.err
	}
}

func (p *Pool) start(ctx context.Context, key string, address provider.AgentAddress) (*process, error) {
	command, err := p.Installer.Resolve(ctx, address)
	if err != nil {
		return nil, turnloop.ExternalSetupError(err)
	}
	return startProcess(ctx, key, command)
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

// Close ends every agent program of the pool.
func (p *Pool) Close() {
	p.init()
	p.once.Do(func() { close(p.closed) })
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
