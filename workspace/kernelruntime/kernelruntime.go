// Package kernelruntime is the core-owned Jupyter kernel service. It
// discovers installed kernel specs, starts a kernel only on request, owns
// its process tree, connection file and ZeroMQ connections, and retains the
// kernel's messages as numbered events that shells read with a long poll.
//
// Every run and event carries the kernel generation. A restart starts a new
// generation with a new process, ports and key; messages of a retired
// generation are dropped. Kernel credentials and connection files never
// leave this package.
//
// The ZeroMQ transport is a small ZMTP 3.0 client in this package (zmtp.go):
// it bounds received frames, cancels a stalled handshake and joins its
// goroutines on close.
package kernelruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"crude/internal/buildinfo"
	"crude/internal/network"
)

const (
	defaultStartTimeout = 60 * time.Second
	defaultShutdownWait = 5 * time.Second
	defaultHBInterval   = 3 * time.Second
	defaultHBMaxMisses  = 4
	sendTimeout         = 10 * time.Second
	requestTimeout      = 10 * time.Second
	maxWait             = 30 * time.Second
	defaultEventLimit   = 256
	maxEventLimit       = 4096
)

// Options configures a Service.
type Options struct {
	// Route is how notebook servers are reached; kernels get its proxy.
	Route *network.Route
	// RuntimeDir is the private folder for connection files. It is created
	// with mode 0700. It defaults to a folder in the Crude data root.
	RuntimeDir string
	// SearchPaths are Jupyter data folders searched before the standard ones.
	SearchPaths []string
	// Environ is the base environment for discovery and kernels. It defaults
	// to os.Environ().
	Environ []string
	// Logf receives diagnostics. It defaults to discarding them.
	Logf func(format string, args ...any)
	// MaxEvents and MaxEventBytes bound each kernel's retained events. They
	// default to 8192 events and 32 MiB.
	MaxEvents     int
	MaxEventBytes int
}

// Service owns the kernels that it starts.
type Service struct {
	opts    Options
	environ []string

	ctx    context.Context
	cancel context.CancelFunc

	startTimeout time.Duration
	shutdownWait time.Duration
	hbInterval   time.Duration
	hbMaxMisses  int

	mu        sync.Mutex
	kernels   map[string]*kernel
	sources   map[string]*location
	closed    bool
	closeOnce sync.Once
	dirMu     sync.Mutex
}

// New returns a Service. It starts no process and touches no file.
func New(opts Options) *Service {
	environ := opts.Environ
	if environ == nil {
		environ = os.Environ()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		opts:         opts,
		environ:      append([]string(nil), environ...),
		ctx:          ctx,
		cancel:       cancel,
		startTimeout: defaultStartTimeout,
		shutdownWait: defaultShutdownWait,
		hbInterval:   defaultHBInterval,
		hbMaxMisses:  defaultHBMaxMisses,
		kernels:      map[string]*kernel{},
		sources:      map[string]*location{},
	}
}

func (s *Service) logf(format string, args ...any) {
	if s.opts.Logf != nil {
		s.opts.Logf(format, args...)
	}
}

func (s *Service) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// bind returns ctx, also cancelled when the service closes.
func (s *Service) bind(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}

func (s *Service) ensureRuntimeDir() (string, error) {
	s.dirMu.Lock()
	defer s.dirMu.Unlock()
	dir := s.opts.RuntimeDir
	if dir == "" {
		home, err := buildinfo.Home()
		if err != nil {
			return "", fmt.Errorf("find the Crude data folder: %w", err)
		}
		dir = filepath.Join(home, buildinfo.DataDir(), "kernels")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create the kernel runtime folder: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("protect the kernel runtime folder: %w", err)
	}
	return dir, nil
}

func (s *Service) lookup(id string) (*kernel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	k, ok := s.kernels[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrKernelNotFound, id)
	}
	return k, nil
}

func (s *Service) remove(k *kernel) {
	s.mu.Lock()
	if s.kernels[k.id] == k {
		delete(s.kernels, k.id)
	}
	s.mu.Unlock()
	k.mu.Lock()
	if !k.removed {
		k.removed = true
		close(k.gone)
		close(k.notify)
		k.notify = make(chan struct{})
	}
	k.mu.Unlock()
}

// Start opens a kernel of req.Spec for req.Notebook and returns when the
// kernel answered kernel_info_request. The kernel is listed while it starts.
func (s *Service) Start(ctx context.Context, req StartRequest) (Info, error) {
	if !filepath.IsAbs(req.Notebook) {
		return Info{}, errors.New("the notebook path must be absolute")
	}
	if strings.TrimSpace(req.Spec) == "" {
		return Info{}, errors.New("choose a kernel")
	}
	spec, loc, err := s.resolveSpec(ctx, req.SourceID, req.Spec)
	if err != nil {
		return Info{}, err
	}
	dir := req.Dir
	if dir == "" {
		dir = filepath.Dir(req.Notebook)
	}
	if !filepath.IsAbs(dir) {
		return Info{}, errors.New("the kernel folder must be absolute")
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return Info{}, fmt.Errorf("the kernel folder %s does not exist", dir)
	}
	k := &kernel{
		svc:        s,
		id:         randomHex(8),
		notebook:   filepath.Clean(req.Notebook),
		spec:       spec,
		location:   loc,
		dir:        dir,
		startedAt:  time.Now().UnixMilli(),
		generation: 1,
		state:      KernelStarting,
		runs:       map[string]*run{},
		ring:       newEventRing(s.opts.MaxEvents, s.opts.MaxEventBytes),
		notify:     make(chan struct{}),
		gone:       make(chan struct{}),
	}
	k.lifeMu.Lock()
	defer k.lifeMu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Info{}, ErrClosed
	}
	if loc != nil && s.sources[req.SourceID] != loc {
		s.mu.Unlock()
		return Info{}, errSourceChanged
	}
	s.kernels[k.id] = k
	s.mu.Unlock()
	k.mu.Lock()
	k.emitKernelStateLocked("starting", "")
	k.mu.Unlock()
	ctx, cancel := s.bind(ctx)
	defer cancel()
	if err := k.boot(ctx, 1, "started"); err != nil {
		k.mu.Lock()
		k.state = KernelDead
		k.endRunsLocked(k.generation, RunFailed)
		k.emitKernelStateLocked("start_failed", err.Error())
		k.mu.Unlock()
		if cleanup := k.deleteRemote(); cleanup != nil {
			return Info{}, errors.Join(err, cleanup)
		}
		s.remove(k)
		return Info{}, err
	}
	return k.info(), nil
}

// List returns every kernel, oldest first.
func (s *Service) List() []Info {
	s.mu.Lock()
	kernels := make([]*kernel, 0, len(s.kernels))
	for _, k := range s.kernels {
		kernels = append(kernels, k)
	}
	s.mu.Unlock()
	infos := make([]Info, 0, len(kernels))
	for _, k := range kernels {
		infos = append(infos, k.info())
	}
	sort.Slice(infos, func(i, j int) bool {
		if infos[i].StartedAtMs != infos[j].StartedAtMs {
			return infos[i].StartedAtMs < infos[j].StartedAtMs
		}
		return infos[i].ID < infos[j].ID
	})
	return infos
}

// Execute queues code in a kernel. A kernel that starts or restarts receives
// the request when it is ready. Runs are sent in call order.
func (s *Service) Execute(ctx context.Context, req ExecuteRequest) (RunInfo, error) {
	k, err := s.lookup(req.Kernel)
	if err != nil {
		return RunInfo{}, err
	}
	k.execMu.Lock()
	defer k.execMu.Unlock()
	k.mu.Lock()
	if k.removed {
		k.mu.Unlock()
		return RunInfo{}, fmt.Errorf("%w: %s", ErrKernelNotFound, req.Kernel)
	}
	if k.state == KernelDead {
		k.mu.Unlock()
		return RunInfo{}, ErrKernelDead
	}
	r := &run{
		info: RunInfo{
			RunID:        newUUID(),
			CellID:       req.CellID,
			SourceDigest: req.SourceDigest,
			Generation:   k.generation,
			Owner:        req.Owner,
		},
		code:         req.Code,
		allowStdin:   req.AllowStdin,
		storeHistory: req.StoreHistory,
	}
	k.seenLocked(req.Owner)
	k.addRunLocked(r)
	p := k.proc
	send := k.ready && p != nil
	r.sent = send
	k.mu.Unlock()
	if send {
		if err := k.sendExecute(ctx, p, r); err != nil {
			return k.runInfo(r), err
		}
	}
	return k.runInfo(r), nil
}

func (k *kernel) runInfo(r *run) RunInfo {
	k.mu.Lock()
	defer k.mu.Unlock()
	info := r.info
	if !r.final {
		info.Writer = k.writerLocked(r)
	}
	return info
}

// Events returns retained events with Seq > req.After. When none follows
// After it waits up to req.WaitMs for one. Any number of callers may poll.
func (s *Service) Events(ctx context.Context, req EventsRequest) (EventsPage, error) {
	k, err := s.lookup(req.Kernel)
	if err != nil {
		return EventsPage{}, err
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultEventLimit
	}
	limit = min(limit, maxEventLimit)
	wait := min(time.Duration(max(req.WaitMs, 0))*time.Millisecond, maxWait)
	var timer <-chan time.Time
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		timer = t.C
	}
	k.mu.Lock()
	k.pollBeginLocked(req.Owner)
	k.mu.Unlock()
	defer func() {
		k.mu.Lock()
		k.pollEndLocked(req.Owner)
		k.mu.Unlock()
	}()
	for {
		k.mu.Lock()
		events, truncated := k.ring.after(req.After, limit)
		if len(events) > 0 || timer == nil || k.removed {
			page := EventsPage{Events: events, Truncated: truncated, Info: k.infoLocked()}
			page.Next = min(req.After, k.ring.last())
			if len(events) > 0 {
				page.Next = events[len(events)-1].Seq
			}
			k.mu.Unlock()
			return page, nil
		}
		notify := k.notify
		k.mu.Unlock()
		select {
		case <-notify:
		case <-timer:
			timer = nil
		case <-ctx.Done():
			return EventsPage{}, ctx.Err()
		case <-s.ctx.Done():
			return EventsPage{}, ErrClosed
		}
	}
}

// InputReply answers the stdin prompt of runID.
func (s *Service) InputReply(ctx context.Context, kernelID, runID, value string) error {
	k, err := s.lookup(kernelID)
	if err != nil {
		return err
	}
	k.mu.Lock()
	pending, p := k.pending, k.proc
	if pending == nil || pending.req.RunID != runID || p == nil {
		k.mu.Unlock()
		return ErrNoInputRequest
	}
	k.pending = nil
	content := map[string]any{"value": value}
	if pending.req.Password {
		content = map[string]any{}
	}
	encoded, _ := json.Marshal(content)
	if r := k.runs[runID]; r != nil {
		k.emitRunLocked(r, MsgInputReply, encoded, "")
	} else {
		k.emitLocked(Event{MsgType: MsgInputReply, Content: encoded, State: k.state})
	}
	k.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	_, err = p.send(ctx, "stdin", "input_reply", "", map[string]any{"value": value}, nil, pending.parent)
	return err
}

// Interrupt interrupts the running cell. A kernel with interrupt_mode
// "message", and every kernel on Windows, gets interrupt_request on the
// control channel; otherwise its process group gets SIGINT.
func (s *Service) Interrupt(ctx context.Context, kernelID string) error {
	k, err := s.lookup(kernelID)
	if err != nil {
		return err
	}
	k.mu.Lock()
	p, ready, state := k.proc, k.ready, k.state
	k.mu.Unlock()
	if state == KernelDead {
		return ErrKernelDead
	}
	if !ready || p == nil {
		return ErrKernelNotReady
	}
	if p.channels != nil {
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		return k.location.server.call(ctx, http.MethodPost, "kernels/"+p.serverID+"/interrupt", nil, nil)
	}
	if k.spec.InterruptMode == "message" || !signalInterruptSupported {
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		_, err := p.request(ctx, "control", "interrupt_request", map[string]any{})
		return err
	}
	return interruptProcessGroup(p.pid)
}

// Restart ends the kernel process and starts a new generation with new
// ports and key. Unfinished runs of older generations are aborted.
func (s *Service) Restart(ctx context.Context, kernelID string) (Info, error) {
	k, err := s.lookup(kernelID)
	if err != nil {
		return Info{}, err
	}
	k.lifeMu.Lock()
	defer k.lifeMu.Unlock()
	ctx, cancel := s.bind(ctx)
	defer cancel()
	k.execMu.Lock()
	k.mu.Lock()
	if k.removed {
		k.mu.Unlock()
		k.execMu.Unlock()
		return Info{}, fmt.Errorf("%w: %s", ErrKernelNotFound, kernelID)
	}
	old := k.proc
	k.proc, k.ready = nil, false
	k.generation++
	gen := k.generation
	k.state = KernelRestarting
	k.pending = nil
	k.endRunsLocked(gen-1, RunAborted)
	k.emitKernelStateLocked("restarting", "")
	k.mu.Unlock()
	k.execMu.Unlock()
	if old != nil {
		k.retire(ctx, old, true, true)
	}
	if err := k.boot(ctx, gen, "restarted"); err != nil {
		k.mu.Lock()
		if k.generation == gen && !k.removed {
			k.state = KernelDead
			k.endRunsLocked(gen, RunFailed)
			k.emitKernelStateLocked("start_failed", err.Error())
		}
		info := k.infoLocked()
		k.mu.Unlock()
		return info, err
	}
	return k.info(), nil
}

// Shutdown asks the kernel to end, ends its process tree when it does not,
// removes its connection file and forgets it. Later calls for its ID fail
// with ErrKernelNotFound; pollers receive the final kernel_state event.
func (s *Service) Shutdown(ctx context.Context, kernelID string) error {
	k, err := s.lookup(kernelID)
	if err != nil {
		return err
	}
	return k.shutdown(ctx)
}

func (k *kernel) shutdown(ctx context.Context) error {
	k.lifeMu.Lock()
	defer k.lifeMu.Unlock()
	k.execMu.Lock()
	k.mu.Lock()
	if k.removed {
		k.mu.Unlock()
		k.execMu.Unlock()
		return nil
	}
	p := k.proc
	k.proc, k.ready = nil, false
	k.state = KernelDead
	k.pending = nil
	k.endRunsLocked(k.generation, RunAborted)
	k.emitKernelStateLocked("shutdown", "")
	k.mu.Unlock()
	k.execMu.Unlock()
	if p != nil {
		k.retire(ctx, p, true, false)
	}
	if err := k.deleteRemote(); err != nil {
		return err
	}
	k.svc.remove(k)
	return nil
}

// Complete asks the kernel for completions at cursor, counted in Unicode
// code points.
func (s *Service) Complete(ctx context.Context, kernelID, code string, cursor int) (CompleteReply, error) {
	k, err := s.lookup(kernelID)
	if err != nil {
		return CompleteReply{}, err
	}
	k.mu.Lock()
	p, ready, state := k.proc, k.ready, k.state
	k.mu.Unlock()
	if state == KernelDead {
		return CompleteReply{}, ErrKernelDead
	}
	if !ready || p == nil {
		return CompleteReply{}, ErrKernelNotReady
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	m, err := p.request(ctx, "shell", "complete_request", map[string]any{"code": code, "cursor_pos": cursor})
	if err != nil {
		return CompleteReply{}, err
	}
	var c struct {
		Matches     []string `json:"matches"`
		CursorStart int      `json:"cursor_start"`
		CursorEnd   int      `json:"cursor_end"`
		Status      string   `json:"status"`
	}
	if err := json.Unmarshal(m.Content, &c); err != nil {
		return CompleteReply{}, fmt.Errorf("decode complete_reply: %w", err)
	}
	return CompleteReply{Matches: c.Matches, CursorStart: c.CursorStart, CursorEnd: c.CursorEnd, Status: c.Status}, nil
}

// Close shuts down every kernel the service owns, cancels starts in
// progress and joins all goroutines. Later calls fail with ErrClosed.
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		clear(s.sources)
		kernels := make([]*kernel, 0, len(s.kernels))
		for _, k := range s.kernels {
			kernels = append(kernels, k)
		}
		s.mu.Unlock()
		s.cancel()
		var wg sync.WaitGroup
		for _, k := range kernels {
			wg.Go(func() {
				if err := k.shutdown(context.Background()); err != nil {
					s.logf("kernelruntime: %v", err)
				}
			})
		}
		wg.Wait()
	})
}
