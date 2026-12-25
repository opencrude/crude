package remote

import (
	"context"
	"slices"
	"sync"
	"time"

	"crude/workspace/terminalruntime"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/core/shellport"
	"crude/internal/terminalvt"
)

// terminalReplica mirrors the core's PTY inventory for synchronous shell reads.
// The core owns every PTY and its one parser; this shell holds only a lease.
type terminalReplica struct {
	w           *Workspace
	infos       []terminalruntime.Info
	leaseMu     sync.Mutex
	leases      map[string]terminalruntime.Lease
	streamMu    sync.Mutex
	grids       map[string]*terminalGrid
	inputs      map[string]*coreclient.TerminalInputStream
	inputLeases map[string]terminalruntime.Lease
	modes       map[string]terminalvt.Modes
	projections map[string]terminalruntime.Projection
	predicted   map[string]terminalruntime.Projection
	prediction  terminalPredictionPolicy
	display     time.Duration
}

// terminalGrid is one exact mounted subscription generation. Its context also
// cancels application waits; cancelling only the transport would leave a queued
// frame waiting for an Update that may never run after detach.
type terminalGrid struct {
	*coreclient.TerminalSubscription
	ctx           context.Context
	cancel        context.CancelFunc
	client        *coreclient.Client
	echoConfirmed bool // exact cursor run; never assume a new prompt echoes input
}

type terminalInputFailure struct {
	grid  *terminalGrid
	lease terminalruntime.Lease
}

var (
	_ shellport.TerminalService          = (*terminalReplica)(nil)
	_ shellport.TerminalManager          = (*terminalReplica)(nil)
	_ shellport.StreamingTerminals       = (*terminalReplica)(nil)
	_ shellport.TerminalInventoryBarrier = (*terminalReplica)(nil)
)

func (w *Workspace) Terminals() shellport.TerminalService { return w.terminals }
func (w *Workspace) TermMgr() shellport.TerminalManager   { return w.terminals }

// EnsureTerminals returns the core-owned service; creation happens in the core.
func (w *Workspace) EnsureTerminals() (shellport.TerminalService, error) {
	return w.terminals, nil
}

func (t *terminalReplica) Get(id string) (terminalruntime.Info, bool) {
	for _, info := range t.infos {
		if info.ID == id {
			return info, true
		}
	}
	return terminalruntime.Info{}, false
}

func (t *terminalReplica) List() []terminalruntime.Info { return slices.Clone(t.infos) }

func (t *terminalReplica) ownsClipboard(offer coreprotocol.TerminalClipboard, owner coreprotocol.Owner) bool {
	t.leaseMu.Lock()
	defer t.leaseMu.Unlock()
	lease, ok := t.leases[offer.TerminalID]
	return ok && offer.Generation != 0 && lease.Generation == offer.Generation &&
		lease.Owner.ClientID == owner.ClientID && lease.Owner.Epoch == owner.Epoch
}

// install adopts a fresh inventory and derives the exit/title messages the
// shell would have received from an in-process terminal manager.
func (t *terminalReplica) install(infos []terminalruntime.Info) []any {
	var follow []any
	for _, next := range infos {
		previous, known := t.Get(next.ID)
		if known && previous.Alive && !next.Alive {
			follow = append(follow, terminalruntime.ExitedMsg{ID: next.ID, ExitCode: next.ExitCode, Err: next.ExitErr})
		}
		if known && previous.Title != next.Title {
			follow = append(follow, terminalruntime.TitleMsg{ID: next.ID, Title: next.Title})
		}
	}
	// A terminal closed by another owner (a peer shell or Crude control) leaves
	// the inventory entirely; this shell must unmount it like an exit.
	for _, previous := range t.infos {
		if !slices.ContainsFunc(infos, func(next terminalruntime.Info) bool { return next.ID == previous.ID }) {
			t.stopStreams(previous.ID)
			t.leaseMu.Lock()
			delete(t.leases, previous.ID)
			t.leaseMu.Unlock()
			follow = append(follow, terminalruntime.ExitedMsg{ID: previous.ID, ExitCode: previous.ExitCode, Err: previous.ExitErr})
		}
	}
	t.infos = slices.Clone(infos)
	return follow
}

func (t *terminalReplica) fetch(ctx context.Context) ([]terminalruntime.Info, error) {
	var infos coreprotocol.TerminalInfos
	err := t.w.call(ctx, coreprotocol.TerminalList, &coreprotocol.Empty{}, &infos)
	return infos, err
}

// Acquire takes control for this connection. The core binds the lease to the
// connection's own identity; the shell's local controller value is not trusted.
func (t *terminalReplica) Acquire(id string, _ terminalruntime.Controller) (terminalruntime.Lease, error) {
	return t.control(id, terminalruntime.ClaimFree)
}

// AcquireFromAbsent claims control for input typed in this window. It also
// replaces a controller whose window lost its connection.
func (t *terminalReplica) AcquireFromAbsent(id string, _ terminalruntime.Controller) (terminalruntime.Lease, error) {
	return t.control(id, terminalruntime.ClaimFromAbsent)
}

// TakeOver is the explicit user choice to type here while another window
// holds input control.
func (t *terminalReplica) TakeOver(id string, _ terminalruntime.Controller) (terminalruntime.Lease, error) {
	return t.control(id, terminalruntime.ClaimTakeOver)
}

func (t *terminalReplica) control(id string, claim terminalruntime.Claim) (terminalruntime.Lease, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	lease, err := t.w.rpc().ControlTerminal(ctx, id, claim)
	if err == nil {
		t.leaseMu.Lock()
		if t.leases == nil {
			t.leases = make(map[string]terminalruntime.Lease)
		}
		t.leases[id] = lease
		t.leaseMu.Unlock()
	}
	return lease, err
}

func (t *terminalReplica) Detach(terminalruntime.Controller) {
	t.streamMu.Lock()
	for id := range t.grids {
		t.stopStreamsLocked(id)
	}
	for id := range t.inputs {
		t.stopStreamsLocked(id)
	}
	t.streamMu.Unlock()
	t.leaseMu.Lock()
	leases := t.leases
	t.leases = nil
	t.leaseMu.Unlock()
	for _, lease := range leases {
		t.w.services.push(func(ctx context.Context) {
			_ = t.w.call(ctx, coreprotocol.TerminalRelease, &lease, &coreprotocol.Empty{})
		})
	}
}

func (t *terminalReplica) Create(opts terminalruntime.CreateOptions) (terminalruntime.Info, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return t.w.rpc().CreateTerminal(ctx, opts)
}

// AwaitInventory reuses the topic's one applied-publication barrier. It does not
// fetch state, write the replica, or turn a private create receipt into inventory.
func (t *terminalReplica) AwaitInventory(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, callTimeout)
	defer cancel()
	stop := context.AfterFunc(t.w.ctx, cancel)
	defer stop()
	if err := ctx.Err(); err != nil {
		return err
	}
	return t.w.refreshTopicApplied(ctx, coreprotocol.TopicTerminalInventory)
}

func (t *terminalReplica) Close(id string) {
	t.stopStreams(id)
	t.leaseMu.Lock()
	delete(t.leases, id)
	t.leaseMu.Unlock()
	t.w.services.push(func(ctx context.Context) {
		_ = t.w.call(ctx, coreprotocol.TerminalClose, coreprotocol.TerminalIDRequest{ID: id}, &coreprotocol.Empty{})
	})
}

func (t *terminalReplica) Rows(id string, request terminalvt.RowRequest) (terminalruntime.Projection, error) {
	t.streamMu.Lock()
	if grid := t.grids[id]; grid != nil {
		viewport := request
		if request.Count > 0 {
			viewport.Start = request.ViewportStart
		}
		grid.SetViewport(viewport)
	}
	t.streamMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return t.w.rpc().TerminalRows(ctx, id, request)
}

func (t *terminalReplica) Focus(lease terminalruntime.Lease, focused bool) error {
	return t.SendInput(terminalruntime.Input{Lease: lease, Kind: "focus", Focused: focused})
}

func (t *terminalReplica) Key(lease terminalruntime.Lease, key terminalvt.Key) error {
	return t.SendInput(terminalruntime.Input{Lease: lease, Kind: "key", Key: key})
}

func (t *terminalReplica) Mouse(lease terminalruntime.Lease, mouse terminalvt.Mouse) error {
	return t.SendInput(terminalruntime.Input{Lease: lease, Kind: "mouse", Mouse: mouse})
}

func (t *terminalReplica) Paste(lease terminalruntime.Lease, data []byte) error {
	return t.SendInput(terminalruntime.Input{Lease: lease, Kind: "paste", Data: data})
}

func (t *terminalReplica) Rename(lease terminalruntime.Lease, name string) error {
	return t.SendInput(terminalruntime.Input{Lease: lease, Kind: "rename", Data: []byte(name)})
}
func (t *terminalReplica) Clear(lease terminalruntime.Lease) error {
	return t.SendInput(terminalruntime.Input{Lease: lease, Kind: "clear"})
}

func (t *terminalReplica) Resize(lease terminalruntime.Lease, cols, rows int) error {
	return t.SendInput(terminalruntime.Input{Lease: lease, Kind: "resize", Cols: cols, Rows: rows})
}

func (t *terminalReplica) StartGrid(id string) {
	t.streamMu.Lock()
	defer t.streamMu.Unlock()
	if t.grids == nil {
		t.grids = make(map[string]*terminalGrid)
		t.modes = make(map[string]terminalvt.Modes)
		t.projections = make(map[string]terminalruntime.Projection)
		t.predicted = make(map[string]terminalruntime.Projection)
	}
	rpc := t.w.rpc()
	if old := t.grids[id]; old != nil {
		if old.client == rpc.Client && old.ctx.Err() == nil {
			return
		}
		t.stopStreamsLocked(id)
	}
	ctx, cancel := context.WithCancel(t.w.ctx)
	grid := &terminalGrid{ctx: ctx, cancel: cancel, client: rpc.Client}
	t.grids[id] = grid
	grid.TerminalSubscription = rpc.Client.SubscribeTerminalApplied(ctx, rpc.ID, id, func(p terminalruntime.Projection, err error) error {
		return t.publishTerminalFrame(grid, shellport.TerminalFrameMsg{Service: t, ID: id, Projection: p, Err: err, Frame: grid})
	})
	if t.display > 0 {
		grid.SetDisplayInterval(t.display)
	}
}

// publishTerminalFrame runs only off Update. FIFO admission is not application:
// the subscription holds its ACK until the owning Update completes this receipt.
func (t *terminalReplica) publishTerminalFrame(grid *terminalGrid, msg shellport.TerminalFrameMsg) error {
	select {
	case <-t.w.busSet:
	case <-grid.ctx.Done():
		return grid.ctx.Err()
	case <-grid.client.Done():
		return coreclient.ErrClosed
	}
	done := make(chan error, 1)
	msg.Applied = done
	if !t.w.sendContext(grid.ctx, msg) {
		return context.Canceled
	}
	select {
	case err := <-done:
		return err
	case <-grid.ctx.Done():
		return grid.ctx.Err()
	case <-grid.client.Done():
		return coreclient.ErrClosed
	}
}

// ApplyTerminalFrame is called by the owning Update before painting the frame.
// No transport callback advances modes, prediction or authoritative caches.
func (t *terminalReplica) ApplyTerminalFrame(msg *shellport.TerminalFrameMsg) error {
	t.streamMu.Lock()
	defer t.streamMu.Unlock()
	grid, ok := msg.Frame.(*terminalGrid)
	failure, inputFailure := msg.Frame.(terminalInputFailure)
	if inputFailure {
		grid = failure.grid
		ok = t.inputLeases[msg.ID] == failure.lease
	}
	client, _ := t.w.conn()
	if !ok || grid == nil || t.grids[msg.ID] != grid || grid.ctx.Err() != nil || grid.client != client {
		return context.Canceled
	}
	select {
	case <-client.Done():
		return context.Canceled
	default:
	}
	if inputFailure {
		grid.echoConfirmed = false
		if _, pending := t.predicted[msg.ID]; pending {
			msg.Projection = t.projections[msg.ID]
			delete(t.predicted, msg.ID)
		}
	} else if msg.Err == nil {
		next, old := msg.Projection, t.projections[msg.ID]
		prediction, active := t.predicted[msg.ID]
		delete(t.predicted, msg.ID)
		if lease := t.inputLeases[msg.ID]; lease.Generation != 0 && next.ControlRevision > lease.Generation {
			if input := t.inputs[msg.ID]; input != nil {
				input.Cancel()
			}
			delete(t.inputs, msg.ID)
			delete(t.inputLeases, msg.ID)
			grid.echoConfirmed = false
			active = false
		}
		if active {
			remaining, matched, compatible := reconcileEcho(old, prediction, next)
			grid.echoConfirmed = compatible && (matched || grid.echoConfirmed)
			if compatible && remaining.Grid.Cells != nil {
				t.predicted[msg.ID] = remaining
				if grid.echoConfirmed {
					msg.Prediction = &remaining
				}
			}
		} else if old.Generation != next.Generation || old.Grid.Cursor != next.Grid.Cursor || old.Grid.HistoryEpoch != next.Grid.HistoryEpoch {
			grid.echoConfirmed = false
		}
		t.modes[msg.ID] = next.Grid.Modes
		t.projections[msg.ID] = next
	}
	return nil
}

func (t *terminalReplica) SendInput(input terminalruntime.Input) error {
	id := input.Lease.TerminalID
	t.streamMu.Lock()
	defer t.streamMu.Unlock()
	if input.Kind == "mouse" && input.Mouse.Action == terminalvt.MouseMotion && !t.modes[id].MouseTracking {
		return nil
	}
	if t.inputs == nil {
		t.inputs = make(map[string]*coreclient.TerminalInputStream)
		t.inputLeases = make(map[string]terminalruntime.Lease)
	}
	stream := t.inputs[id]
	if stream != nil && t.inputLeases[id] != input.Lease {
		stream.Cancel()
		delete(t.predicted, id)
		if grid := t.grids[id]; grid != nil {
			grid.echoConfirmed = false
		}
		stream = nil
	}
	if stream == nil {
		grid := t.grids[id]
		rpc := t.w.rpc()
		stream = rpc.Client.OpenTerminalInput(t.w.ctx, rpc.ID, id, func(err error) {
			if grid != nil {
				_ = t.publishTerminalFrame(grid, shellport.TerminalFrameMsg{Service: t, ID: id, Err: err, Frame: terminalInputFailure{grid: grid, lease: input.Lease}})
			}
		})
		t.inputs[id] = stream
		t.inputLeases[id] = input.Lease
		if t.display > 0 {
			stream.SetDisplayInterval(t.display)
		}
	}
	if input.Kind != "key" && input.Kind != "focus" && input.Kind != "resize" || input.Kind == "key" && predictionText(input.Key) == "" || (input.Kind == "focus" && !input.Focused) {
		delete(t.predicted, id)
		if grid := t.grids[id]; grid != nil {
			grid.echoConfirmed = false
		}
	}
	return stream.Submit(input)
}

// PredictiveKey runs on Update after successful admission, never sends to the
// synchronous event bus. Any authoritative frame (including mismatch) replaces
// this provisional underline; errors explicitly roll it back to the authority.
func (t *terminalReplica) PredictiveKey(id string, key terminalvt.Key) (terminalruntime.Projection, bool) {
	carrier, rtt := t.w.rpc().Client.Carrier()
	t.streamMu.Lock()
	defer t.streamMu.Unlock()
	p, ok := t.projections[id]
	predicted, active := t.predicted[id]
	if active {
		p = predicted
	}
	if !t.prediction.update(carrier, rtt, active) || !ok || t.inputLeases[id].Generation == 0 {
		return p, false
	}
	p, ok = terminalPrediction(p, key, t.prediction.flag)
	if ok {
		t.predicted[id] = p
	}
	return p, ok && t.grids[id] != nil && t.grids[id].echoConfirmed
}

// terminalPredictionPolicy is mosh's adaptive display (terminaloverlay.cc) on
// its send interval, ceil(SRTT/2) clamped to 20–250 ms: show predictions above
// 30 ms until 20 ms with none outstanding; underline above 80 ms until 50 ms.
type terminalPredictionPolicy struct{ show, flag bool }

func (p *terminalPredictionPolicy) update(carrier corewire.Carrier, rtt time.Duration, active bool) bool {
	if carrier == "" || carrier == corewire.CarrierLocal {
		*p = terminalPredictionPolicy{}
		return false
	}
	interval := min(max(rtt/2, 20*time.Millisecond), 250*time.Millisecond)
	if interval > 30*time.Millisecond {
		p.show = true
	} else if interval <= 20*time.Millisecond && !active {
		p.show = false
	}
	if interval > 80*time.Millisecond {
		p.flag = true
	} else if interval <= 50*time.Millisecond {
		p.flag = false
	}
	return p.show
}

func terminalPrediction(p terminalruntime.Projection, key terminalvt.Key, flag bool) (terminalruntime.Projection, bool) {
	g := p.Grid
	text := predictionText(key)
	if text == "" || g.Synchronized || g.Modes.AltScreen || g.Modes.MouseTracking || !g.Cursor.Visible || g.Start != g.Total-g.GridRows {
		return p, false
	}
	x, y := g.Cursor.X, g.Cursor.Y
	if y < 0 || y >= len(g.Cells) || x < 0 || x >= g.Cols-1 || len(g.Cells[y]) != g.Cols || g.Cells[y][x].Width != 1 {
		return p, false
	}
	g.Cells = append([][]terminalvt.Cell(nil), g.Cells...)
	g.Cells[y] = append([]terminalvt.Cell(nil), g.Cells[y]...)
	g.Cells[y][x].Text = text
	g.Cells[y][x].Style.Underline = flag
	g.Cursor.X++
	p.Grid = g
	return p, true
}

// Shift can produce an ordinary printable character. Other modifiers describe
// commands, not echo. Space sometimes arrives as a named key without text.
func predictionText(key terminalvt.Key) string {
	if key.Mod&^terminalvt.ModShift != 0 {
		return ""
	}
	if key.Code == terminalvt.KeySpace && key.Text == "" {
		return " "
	}
	if len(key.Text) != 1 || key.Text[0] < ' ' || key.Text[0] > '~' {
		return ""
	}
	return key.Text
}

// Keep only the unmatched suffix when the PTY confirms a prefix at the same
// cursor. Unrelated output, reflow or different text wins immediately. Never
// install this row in the canonical grid used for selection and copy.
func reconcileEcho(old, predicted, next terminalruntime.Projection) (remaining terminalruntime.Projection, matched, compatible bool) {
	a, b, p := old.Grid, next.Grid, predicted.Grid
	y, start, end := a.Cursor.Y, a.Cursor.X, p.Cursor.X
	x := b.Cursor.X
	if b.Modes != a.Modes || b.Synchronized || !b.Cursor.Visible || b.Modes.AltScreen || b.Modes.MouseTracking || b.Start != b.Total-b.GridRows || b.Cursor.Y != y || y < 0 || y >= len(b.Cells) || y >= len(a.Cells) || y >= len(p.Cells) || start < 0 || x < start || x > end || end > len(b.Cells[y]) || end > len(p.Cells[y]) || end > len(a.Cells[y]) {
		return
	}
	// A resize can repaint the same prompt at the same cursor before an echo
	// arrives. Compare the actual prompt and target span, not frame generations.
	for i := range end {
		c := b.Cells[y][i]
		if i >= start && i < x {
			if c.Text != p.Cells[y][i].Text || c.Width != 1 {
				return
			}
			continue
		}
		if c != a.Cells[y][i] {
			return
		}
	}
	if x == end {
		return remaining, true, true
	}
	b.Cells = slices.Clone(b.Cells)
	b.Cells[y] = slices.Clone(b.Cells[y])
	copy(b.Cells[y][x:end], p.Cells[y][x:end])
	b.Cursor.X = end
	next.Grid = b
	return next, x > start, true
}

func (t *terminalReplica) SetViewport(id string, request terminalvt.RowRequest) {
	t.streamMu.Lock()
	defer t.streamMu.Unlock()
	if grid := t.grids[id]; grid != nil {
		grid.SetViewport(request)
	}
}

func (t *terminalReplica) stopStreams(id string) {
	t.streamMu.Lock()
	defer t.streamMu.Unlock()
	t.stopStreamsLocked(id)
}
func (t *terminalReplica) stopStreamsLocked(id string) {
	grid, input := t.grids[id], t.inputs[id]
	delete(t.grids, id)
	delete(t.inputs, id)
	delete(t.inputLeases, id)
	delete(t.modes, id)
	delete(t.projections, id)
	delete(t.predicted, id)
	// Cancel never waits on Update. The core client owns and joins workers at
	// workspace shutdown, including cancelled inventory subscriptions.
	if grid != nil {
		grid.cancel()
		grid.Cancel()
	}
	if input != nil {
		input.Cancel()
	}
}
