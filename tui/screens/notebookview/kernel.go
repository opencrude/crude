package notebookview

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"time"

	"crude/core/shellport"
	"crude/text/nbformat"
	"crude/tui/ui"
	"crude/workspace/kernelruntime"
)

// Poller timing.
const (
	pollWaitMs   = 20_000
	backoffFirst = time.Second
	backoffMax   = 10 * time.Second
	earlyLimit   = 4096
)

// kernelLink is the kernel the notebook uses, as the last answer described it.
type kernelLink struct {
	source      kernelruntime.Source
	id          string
	spec        string
	displayName string
	language    string
	generation  uint64
	state       string // a kernelruntime kernel state; "" when no kernel
}

// pendingRun is a run request that the kernel service has not accepted yet.
type pendingRun struct {
	local   uint64
	cellKey string
	code    string
	digest  string
}

// runRecord binds a run to its cell, the source that ran and the kernel
// generation.
type runRecord struct {
	cellKey    string
	digest     string
	generation uint64
	state      string
	// started reports that the run began, so it owns the cell outputs.
	started bool
	// cleared reports that the old outputs were removed for this run.
	cleared bool
	// own reports that this screen started the run.
	own bool
	// writes reports that this screen writes the run's outputs into the
	// document. Exactly one client writes them: kernelruntime.RunInfo.Writer.
	// Another screen on the same kernel shows the run and reads the outputs
	// from the shared document.
	writes bool
	// firstSeq is the sequence number of the run's first event, where a
	// rebuild of its outputs starts.
	firstSeq uint64
	// rebuilding reports that the run's outputs are read again from the
	// kernel; held keeps the run's newer events until the rebuild ends.
	rebuilding bool
	held       []kernelruntime.Event
}

// inputPrompt is a stdin request of one of this screen's runs.
type inputPrompt struct {
	runID    string
	cellKey  string
	prompt   string
	password bool
	sending  bool
}

// Worker results. Each carries the screen ID and the attachment epoch.
type (
	discoverMsg struct {
		id      ui.ComponentID
		epoch   uint64
		abs     string
		kernels []kernelruntime.Info
		kerr    error
		specs   []kernelruntime.Spec
		serr    error
	}
	startMsg struct {
		id    ui.ComponentID
		epoch uint64
		info  kernelruntime.Info
		err   error
	}
	eventsMsg struct {
		id     ui.ComponentID
		epoch  uint64
		kernel string
		sync   bool
		page   kernelruntime.EventsPage
		err    error
	}
	executeMsg struct {
		id    ui.ComponentID
		epoch uint64
		local uint64
		run   kernelruntime.RunInfo
		err   error
	}
	controlMsg struct {
		id     ui.ComponentID
		epoch  uint64
		kind   string
		kernel string
		info   kernelruntime.Info
		err    error
	}
	answerMsg struct {
		id     ui.ComponentID
		epoch  uint64
		prompt *inputPrompt
		err    error
	}
	completeMsg struct {
		id    ui.ComponentID
		epoch uint64
		seq   uint64
		reply kernelruntime.CompleteReply
		err   error
	}
)

// Control kinds.
const (
	controlInterrupt = "interrupt"
	controlRestart   = "restart"
	controlShutdown  = "shutdown"
)

// SetKernels sets the kernel service. nil means there is none: the notebook
// can still be edited, and the toolbar says that no kernel service is
// available. A new service retires the old attachment.
func (s *Screen) SetKernels(k shellport.NotebookKernels) {
	if s.kernels == k {
		return
	}
	s.kernels = k
	s.choice = kernelruntime.Spec{}
	s.detach()
	s.specs, s.specsErr = nil, nil
	s.discover()
	s.refreshStatus()
}

// detach forgets the kernel and every run, and retires the attachment
// generation. The kernel itself keeps running.
func (s *Screen) detach() {
	s.retireSession()
	s.kernel = kernelLink{}
	s.queue, s.inflight = nil, nil
	clear(s.runs)
	clear(s.early)
	clear(s.rebuilt)
	s.input = nil
	s.field.SetValue("")
	s.dirty = true
}

// discover asks the service for the running kernels and the installed specs,
// once per attachment generation, after the document path is known.
func (s *Screen) discover() {
	k := s.k
	if s.closed || s.kernels == nil || !s.hasDoc || s.path == "" || k.discovered || k.discovering {
		return
	}
	k.discovering = true
	service, path, id, post := s.kernels, s.path, s.ID(), s.post
	go func() {
		msg := discoverMsg{id: id, epoch: k.epoch}
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		msg.abs = abs
		msg.kernels, msg.kerr = service.ListKernels(k.ctx)
		msg.specs, msg.serr = service.KernelSpecs(k.ctx, kernelruntime.SourceRequest{})
		post(msg)
	}()
}

func (s *Screen) applyDiscover(msg discoverMsg) {
	k := s.k
	k.discovering, k.discovered, k.abs = false, true, msg.abs
	k.refreshing = false
	s.specs, s.specsErr = msg.specs, msg.serr
	s.refreshStatus()
	if s.chooserOpen {
		defer s.updateChooser()
	}
	if msg.kerr != nil {
		s.failQueue()
		s.setFailure("Crude cannot read the running kernels", msg.kerr)
		k.discovered = false
		return
	}
	var disconnected *kernelruntime.Info
	for i := len(msg.kernels) - 1; i >= 0; i-- {
		info := &msg.kernels[i]
		if !sameNotebook(info.Notebook, msg.abs) || s.choice.Name != "" && (s.choice.Source.ID != info.Source.ID || s.choice.Name != info.Spec) {
			continue
		}
		if info.State != kernelruntime.KernelDead {
			s.attach(*info)
			return
		}
		// Closed channels do not mean the server stopped its process. Keep
		// shutdown and restart reachable, but prefer a live attachment.
		if info.Source.Remote && disconnected == nil {
			disconnected = info
		}
	}
	if disconnected != nil {
		s.attach(*disconnected)
		return
	}
	s.pump()
}

// sameNotebook compares two absolute notebook paths.
func sameNotebook(a, b string) bool {
	return a != "" && filepath.Clean(a) == filepath.Clean(b)
}

// attach uses info's kernel: it adopts the kernel's queued and running runs
// of this notebook and starts the poller at the newest event.
func (s *Screen) attach(info kernelruntime.Info) {
	s.kernel = kernelLink{source: info.Source, id: info.ID, spec: info.Spec, displayName: info.DisplayName, language: info.Language,
		generation: info.Generation, state: info.State}
	for _, run := range info.Runs {
		if run.State != kernelruntime.RunQueued && run.State != kernelruntime.RunRunning {
			continue
		}
		if run.Generation != info.Generation || s.cellIndex(run.CellID) < 0 {
			continue
		}
		s.runs[run.RunID] = &runRecord{cellKey: run.CellID, digest: run.SourceDigest, generation: run.Generation,
			state: run.State, started: run.State == kernelruntime.RunRunning, cleared: true, firstSeq: run.FirstSeq}
	}
	if info.Pending != nil {
		s.setPending(info.Pending)
	}
	s.k.synced, s.k.after = false, 0
	s.poll(0)
	s.refreshStatus()
	s.dirty = true
}

// chooseSpec never infers an external location from a notebook. An explicit
// choice that disappeared must not fall through to a different source.
func (s *Screen) chooseSpec() (kernelruntime.Spec, bool) {
	if s.choice.Name != "" {
		for _, sp := range s.specs {
			if sp.Source.ID == s.choice.Source.ID && sp.Name == s.choice.Name {
				return sp, true
			}
		}
		return kernelruntime.Spec{}, false
	}
	var name, language string
	if s.nb != nil {
		ks, _ := s.nb.Kernelspec()
		name, language = ks.Name, s.nb.Language()
	}
	var match kernelruntime.Spec
	for _, sp := range s.specs {
		if sp.Source.ID != "" || (language != "" && !strings.EqualFold(language, sp.Language)) {
			continue
		}
		if name != "" && strings.EqualFold(name, sp.Name) {
			return sp, true
		}
		if language != "" && match.Name == "" {
			match = sp
		}
	}
	return match, match.Name != ""
}

// startKernel starts spec for the notebook on a worker.
func (s *Screen) startKernel(spec kernelruntime.Spec) {
	k := s.k
	if k.starting || s.kernels == nil {
		return
	}
	k.starting = true
	s.kernel = kernelLink{source: spec.Source, spec: spec.Name, displayName: spec.DisplayName, language: spec.Language,
		state: kernelruntime.KernelStarting}
	service, abs, id, post := s.kernels, k.abs, s.ID(), s.post
	go func() {
		info, err := service.StartKernel(k.ctx, abs, spec.Source.ID, spec.Name)
		post(startMsg{id: id, epoch: k.epoch, info: info, err: err})
	}()
	s.refreshStatus()
}

func (s *Screen) applyStart(msg startMsg) {
	s.k.starting = false
	if s.chooserOpen {
		defer s.updateChooser()
	}
	if msg.err != nil {
		remote := s.kernel.source.Remote
		s.kernel = kernelLink{}
		s.failQueue()
		s.setFailure("The kernel did not start", msg.err)
		s.refreshStatus()
		if remote {
			// A failed start may still own a server kernel. Re-read the
			// core's inventory, without reconnecting or retrying the cell.
			s.k.discovered = false
			s.discover()
		}
		return
	}
	s.attach(msg.info)
}

// failQueue drops the runs that wait for a kernel.
func (s *Screen) failQueue() {
	s.queue, s.inflight = nil, nil
	s.dirty = true
}

// A second shell may observe a running server kernel without agreeing to
// send its source or input to that server. Only a picker choice grants that.
func (s *Screen) canSendToKernel() bool {
	return !s.kernel.source.Remote || (s.choice.Source.ID == s.kernel.source.ID && s.choice.Name == s.kernel.spec)
}

// pump moves the run queue forward: it starts a kernel when the first run
// needs one, and sends one ExecuteCell call at a time, in order.
func (s *Screen) pump() {
	if s.closed || len(s.queue) == 0 || s.inflight != nil || s.kernels == nil {
		return
	}
	k := s.k
	if !k.discovered {
		s.discover()
		return
	}
	if !s.canSendToKernel() {
		s.failQueue()
		s.setMessage("Choose the server kernel before you send code.", true)
		return
	}
	if s.kernel.id != "" && s.kernel.state == kernelruntime.KernelDead {
		if s.kernel.source.ID != "" {
			s.failQueue()
			s.setMessage("The kernel stopped. Restart it or shut it down.", true)
			return
		}
		// The kernel died: find or start another one for the waiting runs.
		queue := s.queue
		s.detach()
		s.queue = queue
		s.discover()
		return
	}
	if s.kernel.id == "" {
		if k.starting {
			return
		}
		spec, ok := s.chooseSpec()
		if !ok {
			s.failQueue()
			s.setMessage("No match. Choose a kernel or set one up.", true)
			return
		}
		s.startKernel(spec)
		return
	}
	if !k.synced || s.kernel.state == kernelruntime.KernelStarting || s.kernel.state == kernelruntime.KernelRestarting {
		return
	}
	run := s.queue[0]
	s.queue = s.queue[1:]
	s.inflight = run
	service, kernel, id, post := s.kernels, s.kernel.id, s.ID(), s.post
	req := kernelruntime.ExecuteRequest{Kernel: kernel, CellID: run.cellKey, Code: run.code, SourceDigest: run.digest,
		AllowStdin: true, StoreHistory: true, Owner: s.owner}
	go func() {
		info, err := service.ExecuteCell(k.ctx, req)
		post(executeMsg{id: id, epoch: k.epoch, local: run.local, run: info, err: err})
	}()
}

func (s *Screen) applyExecute(msg executeMsg) {
	run := s.inflight
	if run == nil || run.local != msg.local {
		return
	}
	s.inflight = nil
	if msg.err != nil {
		if errors.Is(msg.err, kernelruntime.ErrKernelNotReady) || strings.Contains(msg.err.Error(), kernelruntime.ErrKernelNotReady.Error()) {
			// The kernel is still starting: send the run again when it is ready.
			s.queue = append([]*pendingRun{run}, s.queue...)
			return
		}
		s.queue = nil
		s.setFailure("The cell did not run", msg.err)
		s.dirty = true
		clear(s.early)
		return
	}
	rec := &runRecord{cellKey: run.cellKey, digest: run.digest, generation: msg.run.Generation, state: msg.run.State,
		own: true, writes: msg.run.Writer == "" || msg.run.Writer == s.owner, firstSeq: msg.run.FirstSeq}
	s.runs[msg.run.RunID] = rec
	early := s.early[msg.run.RunID]
	clear(s.early)
	for _, ev := range early {
		s.applyEvent(ev)
	}
	s.dirty = true
	s.pump()
}

// poll reads the next page of kernel events on a worker after delay. The
// first page of an attachment only learns the newest sequence, so old output
// never comes back into the document.
func (s *Screen) poll(delay time.Duration) {
	k := s.k
	if s.closed || s.kernels == nil || s.kernel.id == "" || k.polling {
		return
	}
	k.polling = true
	service, kernel, id, post, owner := s.kernels, s.kernel.id, s.ID(), s.post, s.owner
	sync, after := !k.synced, k.after
	go func() {
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-k.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		req := kernelruntime.EventsRequest{Kernel: kernel, After: after, WaitMs: pollWaitMs, Owner: owner}
		if sync {
			req.After, req.WaitMs = math.MaxUint64, 0
		}
		page, err := service.KernelEvents(k.ctx, req)
		if k.ctx.Err() != nil {
			return
		}
		post(eventsMsg{id: id, epoch: k.epoch, kernel: kernel, sync: sync, page: page, err: err})
	}()
}

// nextBackoff doubles the poller's wait after an error, up to backoffMax.
func nextBackoff(d time.Duration) time.Duration {
	if d <= 0 {
		return backoffFirst
	}
	return min(2*d, backoffMax)
}

func (s *Screen) applyEvents(msg eventsMsg) {
	k := s.k
	k.polling = false
	if msg.kernel != s.kernel.id {
		return
	}
	if msg.err != nil {
		if errors.Is(msg.err, kernelruntime.ErrKernelNotFound) || strings.Contains(msg.err.Error(), kernelruntime.ErrKernelNotFound.Error()) {
			s.detach()
			s.setMessage("The kernel stopped. Run a cell to start a new kernel.", true)
			s.refreshStatus()
			return
		}
		k.backoff = nextBackoff(k.backoff)
		s.setFailure("Crude cannot read the kernel output. It tries again in "+seconds(k.backoff), msg.err)
		s.poll(k.backoff)
		return
	}
	if k.backoff > 0 {
		k.backoff = 0
		s.clearMessage()
	}
	page := msg.page
	k.after = page.Next
	if msg.sync {
		k.synced = true
	} else {
		if page.Truncated {
			s.setMessage("Some kernel output came too fast and is not shown.", true)
		}
		for _, ev := range page.Events {
			s.applyEvent(ev)
		}
	}
	s.updateInfo(page.Info)
	s.pump()
	s.poll(0)
}

// updateInfo takes the kernel state, generation and stdin prompt from a
// snapshot.
func (s *Screen) updateInfo(info kernelruntime.Info) {
	if info.ID == "" || info.ID != s.kernel.id {
		return
	}
	if info.Generation < s.kernel.generation {
		return
	}
	if info.Generation != s.kernel.generation {
		s.newGeneration(info.Generation)
	}
	changed := s.kernel.state != info.State
	if info.State != "" {
		s.kernel.state = info.State
	}
	if info.DisplayName != "" {
		s.kernel.displayName = info.DisplayName
	}
	if info.Spec != "" {
		s.kernel.spec = info.Spec
	}
	if info.Language != "" {
		s.kernel.language = info.Language
	}
	// A prompt ends with its input_reply event or its run; a snapshot only
	// adds one, since it may be older than the events of its page.
	if info.Pending != nil {
		s.setPending(info.Pending)
	}
	s.syncWriters(info)
	s.refreshStatus()
	if changed && s.chooserOpen {
		s.updateChooser()
	}
}

// newGeneration drops the runs of an older kernel generation: a restart
// ended them.
func (s *Screen) newGeneration(gen uint64) {
	s.kernel.generation = gen
	for id, run := range s.runs {
		if run.generation != gen {
			s.finishRun(id, run, kernelruntime.RunAborted)
		}
	}
	s.dirty = true
}

// setPending shows the stdin prompt of one of this screen's runs.
func (s *Screen) setPending(p *kernelruntime.InputRequest) {
	if p == nil || !s.canSendToKernel() {
		if s.input != nil {
			s.input = nil
			s.field.SetValue("")
			s.dirty = true
		}
		return
	}
	run, ok := s.runs[p.RunID]
	if !ok {
		return
	}
	if s.input != nil && s.input.runID == p.RunID {
		return
	}
	s.controlSeq++
	s.input = &inputPrompt{runID: p.RunID, cellKey: run.cellKey, prompt: p.Prompt, password: p.Password}
	s.field.SetValue("")
	s.field.SetPassword(p.Password)
	s.field.SetPlaceholder("Your answer")
	if p.Password {
		s.field.SetPlaceholder("Password")
	}
	s.revealInput = true
	s.dirty = true
}

// answerInput sends the stdin answer on a worker.
func (s *Screen) answerInput(value string) {
	in := s.input
	if in == nil || in.sending || s.kernels == nil || !s.canSendToKernel() {
		return
	}
	in.sending = true
	s.dirty = true
	k, service, kernel, id, post := s.k, s.kernels, s.kernel.id, s.ID(), s.post
	go func() {
		err := service.AnswerKernelInput(k.ctx, kernel, in.runID, value)
		post(answerMsg{id: id, epoch: k.epoch, prompt: in, err: err})
	}()
}

func (s *Screen) applyAnswer(msg answerMsg) {
	if s.input == nil || s.input != msg.prompt {
		return
	}
	if msg.err != nil {
		s.input.sending = false
		s.setFailure("The kernel did not take the input", msg.err)
		return
	}
	s.setPending(nil)
}

// control interrupts, restarts or shuts down the kernel on a worker.
func (s *Screen) control(kind string) {
	if s.kernels == nil || s.kernel.id == "" {
		return
	}
	k, service, kernel, id, post := s.k, s.kernels, s.kernel.id, s.ID(), s.post
	if kind == controlRestart {
		s.kernel.state = kernelruntime.KernelRestarting
		s.queue = nil
		s.refreshStatus()
	}
	go func() {
		msg := controlMsg{id: id, epoch: k.epoch, kind: kind, kernel: kernel}
		switch kind {
		case controlInterrupt:
			msg.err = service.InterruptKernel(k.ctx, kernel)
		case controlRestart:
			msg.info, msg.err = service.RestartKernel(k.ctx, kernel)
		case controlShutdown:
			msg.err = service.ShutdownKernel(k.ctx, kernel)
		}
		post(msg)
	}()
}

func (s *Screen) applyControl(msg controlMsg) {
	if msg.kernel != s.kernel.id {
		return
	}
	if msg.err != nil {
		s.setFailure("The kernel did not "+msg.kind, msg.err)
		return
	}
	switch msg.kind {
	case controlInterrupt:
		s.setMessage("The kernel got the interrupt.", false)
	case controlRestart:
		s.newGeneration(msg.info.Generation)
		s.updateInfo(msg.info)
		s.setMessage("The kernel restarted. All variables are gone.", false)
	case controlShutdown:
		s.detach()
		s.setMessage("The kernel is shut down. Run a cell to start it again.", false)
	}
	s.refreshStatus()
}

// queueRun adds the run of one code cell to the queue.
func (s *Screen) queueRun(c *nbformat.Cell) {
	if c == nil || c.Type != nbformat.CellCode {
		return
	}
	if s.path == "" {
		s.setMessage("Save the notebook before you run cells.", true)
		return
	}
	if s.kernels == nil {
		s.setMessage("Cells cannot run here: no kernel service is available.", true)
		return
	}
	s.localSeq++
	src := c.Source()
	s.queue = append(s.queue, &pendingRun{local: s.localSeq, cellKey: c.Key(), code: src, digest: nbformat.SourceDigest(src)})
	s.dirty = true
}

// cellRunState returns "running", "queued" or "" for a cell.
func (s *Screen) cellRunState(key string) string {
	state := ""
	for _, run := range s.runs {
		if run.cellKey != key {
			continue
		}
		switch run.state {
		case kernelruntime.RunRunning:
			return "running"
		case kernelruntime.RunQueued:
			state = "queued"
		}
	}
	if state != "" {
		return state
	}
	if s.inflight != nil && s.inflight.cellKey == key {
		return "queued"
	}
	for _, run := range s.queue {
		if run.cellKey == key {
			return "queued"
		}
	}
	return ""
}

// complete asks the kernel for completions at the editor's caret.
func (s *Screen) complete(code string, cursor int) bool {
	if s.kernels == nil || s.kernel.id == "" || !s.canSendToKernel() {
		return false
	}
	s.completeSeq++
	k, service, kernel, id, post, seq := s.k, s.kernels, s.kernel.id, s.ID(), s.post, s.completeSeq
	go func() {
		ctx, cancel := context.WithTimeout(k.ctx, 10*time.Second)
		defer cancel()
		reply, err := service.CompleteCode(ctx, kernel, code, cursor)
		post(completeMsg{id: id, epoch: k.epoch, seq: seq, reply: reply, err: err})
	}()
	return true
}

func seconds(d time.Duration) string {
	n := int(d / time.Second)
	if n == 1 {
		return "1 second"
	}
	return itoa(n) + " seconds"
}
