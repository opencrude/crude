package kernelruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"
)

const (
	maxRetainedRuns = 256
	maxInfoFinished = 16
	// pollerForget drops the record of a client that stopped polling.
	pollerForget = 10 * time.Minute
)

// pollerGrace is how long a client stays live after its last poll ends. It
// covers the gap between two polls of one client. Tests make it shorter.
var pollerGrace = 3 * time.Second

// kernel is one notebook kernel across its generations.
type kernel struct {
	svc       *Service
	id        string
	notebook  string
	spec      Spec
	location  *location
	remoteID  string // server-owned kernel identity under lifeMu
	dir       string
	startedAt int64

	// lifeMu serializes start, restart and shutdown. execMu orders
	// execute_request sends against the moment a generation becomes ready.
	// Lock order: lifeMu, execMu, mu.
	lifeMu sync.Mutex
	execMu sync.Mutex

	mu         sync.Mutex
	generation uint64
	state      string
	ready      bool
	proc       *process
	banner     string
	language   LanguageInfo
	runs       map[string]*run
	order      []*run
	pending    *pendingInput
	ring       eventRing
	notify     chan struct{}
	gone       chan struct{}
	removed    bool
	// pollers records the clients that send an Owner token, for
	// RunInfo.Writer.
	pollers map[string]*poller
}

// poller is the poll activity of one client token.
type poller struct {
	active int
	last   time.Time
}

type run struct {
	info         RunInfo
	code         string
	allowStdin   bool
	storeHistory bool
	sent         bool
	replied      bool
	idle         bool
	status       string
	final        bool
}

type pendingInput struct {
	req    InputRequest
	parent json.RawMessage
}

func (k *kernel) nowMs() int64 { return time.Now().UnixMilli() }

// emitLocked retains an event and wakes every poller.
func (k *kernel) emitLocked(e Event) Event {
	if e.Generation == 0 {
		e.Generation = k.generation
	}
	e.TimeMs = k.nowMs()
	e = k.ring.add(e)
	close(k.notify)
	k.notify = make(chan struct{})
	return e
}

func (k *kernel) emitKernelStateLocked(reason, detail string) {
	content := map[string]any{"state": k.state, "reason": reason, "generation": k.generation}
	if detail != "" {
		content["detail"] = detail
	}
	encoded, _ := json.Marshal(content)
	k.emitLocked(Event{MsgType: MsgKernelState, Content: encoded, State: k.state})
}

func (k *kernel) emitRunLocked(r *run, msgType string, content json.RawMessage, state string) Event {
	if state == "" {
		state = r.info.State
	}
	return k.emitLocked(Event{
		Generation:     r.info.Generation,
		RunID:          r.info.RunID,
		CellID:         r.info.CellID,
		MsgType:        msgType,
		Content:        content,
		State:          state,
		ExecutionCount: r.info.ExecutionCount,
	})
}

func (k *kernel) setRunStateLocked(r *run, state string) Event {
	r.info.State = state
	content := map[string]any{"state": state}
	if r.status != "" && r.final {
		content["status"] = r.status
	}
	encoded, _ := json.Marshal(content)
	return k.emitRunLocked(r, MsgRunState, encoded, state)
}

func (k *kernel) addRunLocked(r *run) {
	k.runs[r.info.RunID] = r
	k.order = append(k.order, r)
	e := k.setRunStateLocked(r, RunQueued)
	r.info.FirstSeq = e.Seq
}

// finishRunLocked ends a run with a final state.
func (k *kernel) finishRunLocked(r *run, state string) {
	if r.final {
		return
	}
	r.final = true
	if !r.sent {
		r.code = "" // Startup failed or shutdown cancelled this queued cell.
	}
	r.info.Writer = k.writerLocked(r)
	if k.pending != nil && k.pending.req.RunID == r.info.RunID {
		k.pending = nil
	}
	k.setRunStateLocked(r, state)
	k.pruneRunsLocked()
}

// endRunsLocked finishes every unfinished run of a generation older than or
// equal to maxGen.
func (k *kernel) endRunsLocked(maxGen uint64, state string) {
	// Finishing prunes k.order, so iterate over a copy.
	for _, r := range slices.Clone(k.order) {
		if !r.final && r.info.Generation <= maxGen {
			k.finishRunLocked(r, state)
		}
	}
}

func (k *kernel) pruneRunsLocked() {
	finished := 0
	for _, r := range k.order {
		if r.final {
			finished++
		}
	}
	if finished <= maxRetainedRuns {
		return
	}
	drop := finished - maxRetainedRuns
	kept := k.order[:0]
	for _, r := range k.order {
		if r.final && drop > 0 {
			drop--
			delete(k.runs, r.info.RunID)
			continue
		}
		kept = append(kept, r)
	}
	clear(k.order[len(kept):])
	k.order = kept
}

func (k *kernel) infoLocked() Info {
	info := Info{
		ID:           k.id,
		Source:       k.spec.Source,
		Notebook:     k.notebook,
		Spec:         k.spec.Name,
		DisplayName:  k.spec.DisplayName,
		Language:     k.spec.Language,
		Generation:   k.generation,
		State:        k.state,
		Banner:       k.banner,
		LanguageInfo: k.language,
		StartedAtMs:  k.startedAt,
	}
	if info.Language == "" {
		info.Language = k.language.Name
	}
	finished := 0
	for _, r := range k.order {
		if r.final {
			finished++
		}
	}
	skip := max(0, finished-maxInfoFinished)
	for _, r := range k.order {
		if r.final && skip > 0 {
			skip--
			continue
		}
		ri := r.info
		if !r.final {
			ri.Writer = k.writerLocked(r)
		}
		info.Runs = append(info.Runs, ri)
	}
	if k.pending != nil {
		pending := k.pending.req
		info.Pending = &pending
	}
	return info
}

// pollBeginLocked records that the client owner started a poll.
func (k *kernel) pollBeginLocked(owner string) {
	if owner == "" {
		return
	}
	if k.pollers == nil {
		k.pollers = map[string]*poller{}
	}
	p := k.pollers[owner]
	if p == nil {
		p = &poller{}
		k.pollers[owner] = p
	}
	p.active++
	p.last = time.Now()
}

// pollEndLocked records that a poll of owner ended and forgets clients that
// stopped polling long ago.
func (k *kernel) pollEndLocked(owner string) {
	if owner == "" {
		return
	}
	now := time.Now()
	if p := k.pollers[owner]; p != nil {
		p.active = max(0, p.active-1)
		p.last = now
	}
	for token, p := range k.pollers {
		if p.active == 0 && now.Sub(p.last) > pollerForget {
			delete(k.pollers, token)
		}
	}
}

// seenLocked records activity of owner without a poll, for example a run
// that it started.
func (k *kernel) seenLocked(owner string) {
	if owner == "" {
		return
	}
	k.pollBeginLocked(owner)
	k.pollEndLocked(owner)
}

// liveLocked reports whether owner polls now or polled a moment ago.
func (k *kernel) liveLocked(owner string, now time.Time) bool {
	p := k.pollers[owner]
	return p != nil && (p.active > 0 || now.Sub(p.last) <= pollerGrace)
}

// writerLocked returns the client that writes r's outputs: the owner while
// it is live, else the live client with the smallest token, else the owner.
func (k *kernel) writerLocked(r *run) string {
	owner := r.info.Owner
	if owner == "" {
		return ""
	}
	now := time.Now()
	if k.liveLocked(owner, now) {
		return owner
	}
	best := ""
	for token := range k.pollers {
		if k.liveLocked(token, now) && (best == "" || token < best) {
			best = token
		}
	}
	if best == "" {
		return owner
	}
	return best
}

func (k *kernel) info() Info {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.infoLocked()
}

// readLoop decodes the messages of one socket of p.
func (k *kernel) readLoop(p *process, channel string, sock *zsocket) {
	defer p.readers.Done()
	for {
		frames, err := sock.Recv()
		if err != nil {
			return
		}
		m, err := decodeMessage(p.key, frames)
		if err != nil {
			k.svc.logf("kernelruntime: drop %s message from kernel %s: %v", channel, k.id, err)
			continue
		}
		k.receive(p, channel, m)
	}
}

func (k *kernel) receive(p *process, channel string, m message) {
	if channel == "iopub" {
		p.iopubOnce.Do(func() { close(p.iopubSeen) })
	}
	if (channel == "shell" || channel == "control") && p.deliver(m) {
		return
	}
	k.handle(p, channel, m)
}

// handle applies one message of the current generation. Messages from a
// retired process are dropped: their parent belongs to an older generation.
func (k *kernel) handle(p *process, channel string, m message) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.proc != p || k.removed {
		return
	}
	r := k.runs[m.Parent.MsgID]
	switch channel {
	case "iopub":
		k.handleIOPubLocked(r, m)
	case "shell":
		if m.Header.MsgType == "execute_reply" && r != nil {
			k.handleExecuteReplyLocked(r, m)
		}
	case "stdin":
		if m.Header.MsgType == "input_request" {
			k.handleInputRequestLocked(r, m)
		}
	}
}

func (k *kernel) handleIOPubLocked(r *run, m message) {
	switch m.Header.MsgType {
	case "status":
		var c struct {
			ExecutionState string `json:"execution_state"`
		}
		_ = json.Unmarshal(m.Content, &c)
		if k.ready && (k.state == KernelIdle || k.state == KernelBusy) {
			switch c.ExecutionState {
			case "busy":
				k.state = KernelBusy
			case "idle":
				k.state = KernelIdle
			}
		}
		if r == nil {
			return
		}
		k.emitRunLocked(r, m.Header.MsgType, m.Content, k.state)
		switch c.ExecutionState {
		case "busy":
			k.markRunningLocked(r)
		case "idle":
			r.idle = true
			k.maybeFinishLocked(r)
		}
	case "execute_input", "execute_result":
		var c struct {
			ExecutionCount int `json:"execution_count"`
		}
		_ = json.Unmarshal(m.Content, &c)
		if r == nil {
			k.emitLocked(Event{MsgType: m.Header.MsgType, Content: m.Content, ExecutionCount: c.ExecutionCount})
			return
		}
		if c.ExecutionCount > 0 {
			r.info.ExecutionCount = c.ExecutionCount
		}
		if m.Header.MsgType == "execute_input" {
			k.markRunningLocked(r)
		}
		k.emitRunLocked(r, m.Header.MsgType, m.Content, "")
	case "stream", "display_data", "update_display_data", "error", "clear_output":
		if r == nil {
			// Output without a known parent, such as an update from a
			// background thread, still belongs to this generation.
			k.emitLocked(Event{MsgType: m.Header.MsgType, Content: m.Content, State: k.state})
			return
		}
		k.emitRunLocked(r, m.Header.MsgType, m.Content, "")
	}
}

func (k *kernel) markRunningLocked(r *run) {
	if r.info.State == RunQueued {
		k.setRunStateLocked(r, RunRunning)
	}
}

func (k *kernel) handleExecuteReplyLocked(r *run, m message) {
	var c struct {
		Status         string `json:"status"`
		ExecutionCount int    `json:"execution_count"`
	}
	_ = json.Unmarshal(m.Content, &c)
	r.replied, r.status = true, c.Status
	if c.ExecutionCount > 0 {
		r.info.ExecutionCount = c.ExecutionCount
	}
	k.emitRunLocked(r, m.Header.MsgType, m.Content, "")
	k.maybeFinishLocked(r)
}

// maybeFinishLocked ends a run once both its execute_reply and its final
// idle status arrived; only then were all its outputs published. An aborted
// request may have no status messages.
func (k *kernel) maybeFinishLocked(r *run) {
	if r.final || !r.replied || (!r.idle && r.status != "aborted") {
		return
	}
	switch r.status {
	case "ok":
		k.finishRunLocked(r, RunDone)
	case "aborted":
		k.finishRunLocked(r, RunAborted)
	default:
		k.finishRunLocked(r, RunFailed)
	}
}

func (k *kernel) handleInputRequestLocked(r *run, m message) {
	var c struct {
		Prompt   string `json:"prompt"`
		Password bool   `json:"password"`
	}
	_ = json.Unmarshal(m.Content, &c)
	req := InputRequest{Prompt: c.Prompt, Password: c.Password}
	if r != nil {
		req.RunID = r.info.RunID
	}
	k.pending = &pendingInput{req: req, parent: append(json.RawMessage(nil), m.RawHeader...)}
	if r == nil {
		k.emitLocked(Event{MsgType: m.Header.MsgType, Content: m.Content, State: k.state})
		return
	}
	k.emitRunLocked(r, m.Header.MsgType, m.Content, "")
}

// processExited reports a kernel that ended without a shutdown or restart.
func (k *kernel) processExited(p *process) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.proc != p || !k.ready || p.isRetiring() {
		return
	}
	detail := "the kernel process ended"
	if p.channels != nil {
		detail = errChannels.Error()
	} else if p.exitErr != nil {
		detail = fmt.Sprintf("the kernel process ended: %v", p.exitErr)
	}
	k.markDeadLocked(p, "died", detail)
}

func (k *kernel) markDeadLocked(p *process, reason, detail string) {
	k.ready = false
	k.state = KernelDead
	k.pending = nil
	k.endRunsLocked(p.gen, RunFailed)
	k.emitKernelStateLocked(reason, detail)
}

// heartbeat pings the kernel. When several pings in a row get no answer,
// the kernel is marked dead and its process tree is ended.
func (k *kernel) heartbeat(p *process) {
	defer p.wg.Done()
	select {
	case <-p.ready:
	case <-p.hbStop:
		return
	case <-p.exited:
		return
	}
	interval := k.svc.hbInterval
	misses := 0
	for {
		select {
		case <-p.hbStop:
			return
		case <-p.exited:
			return
		case <-time.After(interval):
		}
		select {
		case <-p.hbReplies:
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), interval)
		err := p.hb.Send(ctx, [][]byte{[]byte("ping")})
		if err == nil {
			select {
			case <-p.hbReplies:
			case <-ctx.Done():
				err = ctx.Err()
			case <-p.hbStop:
				cancel()
				return
			}
		}
		cancel()
		if err == nil {
			misses = 0
			continue
		}
		misses++
		if misses < k.svc.hbMaxMisses {
			continue
		}
		k.mu.Lock()
		dead := k.proc == p && k.ready && !p.isRetiring()
		if dead {
			k.markDeadLocked(p, "heartbeat", "the kernel stopped answering")
		}
		k.mu.Unlock()
		if dead {
			_ = p.stop()
		}
		return
	}
}

// kernelInfoReply is the part of kernel_info_reply that Info reports.
type kernelInfoReply struct {
	Status          string `json:"status"`
	ProtocolVersion string `json:"protocol_version"`
	Banner          string `json:"banner"`
	LanguageInfo    struct {
		Name           string          `json:"name"`
		Version        string          `json:"version"`
		MIMEType       string          `json:"mimetype"`
		FileExtension  string          `json:"file_extension"`
		PygmentsLexer  string          `json:"pygments_lexer"`
		CodeMirrorMode json.RawMessage `json:"codemirror_mode"`
	} `json:"language_info"`
}

func (r kernelInfoReply) languageInfo() LanguageInfo {
	info := LanguageInfo{
		Name:          r.LanguageInfo.Name,
		Version:       r.LanguageInfo.Version,
		MIMEType:      r.LanguageInfo.MIMEType,
		FileExtension: r.LanguageInfo.FileExtension,
		PygmentsLexer: r.LanguageInfo.PygmentsLexer,
	}
	// codemirror_mode is a mode name or an object with a name.
	var mode string
	if json.Unmarshal(r.LanguageInfo.CodeMirrorMode, &mode) == nil {
		info.CodeMirrorMode = mode
	} else {
		var object struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(r.LanguageInfo.CodeMirrorMode, &object) == nil {
			info.CodeMirrorMode = object.Name
		}
	}
	return info
}

// boot launches generation gen and waits until it is ready.
func (k *kernel) boot(ctx context.Context, gen uint64, reason string) error {
	p, err := k.launch(ctx, gen)
	if err != nil {
		return err
	}
	k.mu.Lock()
	k.proc = p
	k.mu.Unlock()
	reply, err := k.awaitReady(ctx, p)
	if err == nil && p.hasExited() {
		err = ErrKernelDead
	}
	if err != nil {
		k.retire(context.Background(), p, false, false)
		k.mu.Lock()
		if k.proc == p {
			k.proc = nil
		}
		k.mu.Unlock()
		return fmt.Errorf("the kernel did not start: %w%s", err, p.outputTail())
	}
	k.becomeReady(p, reply, reason)
	return nil
}

// awaitReady waits for kernel_info_reply and then for the iopub
// subscription to deliver a message, so no output of a first cell is lost.
func (k *kernel) awaitReady(ctx context.Context, p *process) (kernelInfoReply, error) {
	ctx, cancel := context.WithTimeout(ctx, k.svc.startTimeout)
	defer cancel()
	var info kernelInfoReply
	m, err := p.request(ctx, "shell", "kernel_info_request", map[string]any{})
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(m.Content, &info); err != nil {
		return info, fmt.Errorf("decode kernel_info_reply: %w", err)
	}
	for {
		select {
		case <-p.iopubSeen:
			return info, nil
		case <-p.exited:
			return info, ErrKernelDead
		case <-ctx.Done():
			return info, ctx.Err()
		case <-time.After(250 * time.Millisecond):
			// The kernel publishes a status for each request; repeat one
			// until the subscription is live.
			if _, err := p.send(ctx, "shell", "kernel_info_request", "", map[string]any{}, nil, nil); err != nil {
				return info, err
			}
		}
	}
}

// becomeReady publishes the ready generation and sends the runs that were
// queued while it started.
func (k *kernel) becomeReady(p *process, reply kernelInfoReply, reason string) {
	k.execMu.Lock()
	defer k.execMu.Unlock()
	k.mu.Lock()
	if k.proc != p {
		k.mu.Unlock()
		return
	}
	k.ready = true
	k.state = KernelIdle
	k.banner = reply.Banner
	k.language = reply.languageInfo()
	k.emitKernelStateLocked(reason, "")
	var queued []*run
	for _, r := range k.order {
		if !r.sent && !r.final && r.info.Generation == p.gen {
			r.sent = true
			queued = append(queued, r)
		}
	}
	k.mu.Unlock()
	p.markReady()
	for _, r := range queued {
		// A failed send fails the run, which its pollers see.
		if err := k.sendExecute(context.Background(), p, r); err != nil {
			k.svc.logf("kernelruntime: kernel %s: %v", k.id, err)
		}
	}
}

// sendExecute sends a run's execute_request; a failed send fails the run.
// The caller holds execMu.
func (k *kernel) sendExecute(ctx context.Context, p *process, r *run) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	content := map[string]any{
		"code":             r.code,
		"silent":           false,
		"store_history":    r.storeHistory,
		"user_expressions": map[string]any{},
		"allow_stdin":      r.allowStdin,
		"stop_on_error":    true,
	}
	// Once marked sent, only this sender owns the source. Rejoining shells
	// use the digest and event history, never a replay of the cell.
	r.code = ""
	var metadata any
	if r.info.CellID != "" {
		metadata = map[string]any{"cellId": r.info.CellID}
	}
	_, err := p.send(ctx, "shell", "execute_request", r.info.RunID, content, metadata, nil)
	if err != nil {
		k.mu.Lock()
		k.finishRunLocked(r, RunFailed)
		k.mu.Unlock()
		return fmt.Errorf("send the cell to the kernel: %w", err)
	}
	return nil
}
