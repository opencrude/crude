package terminalruntime

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"crude/internal/elevation"
	"crude/internal/terminalvt"
	"crude/types/usertext"
)

// ErrControl reports a missing or stale terminal control lease.
var ErrControl = errors.New("terminal control lease is missing or stale")

type controlHeldError struct{}

func (controlHeldError) Error() string { return "Another window or agent controls this terminal." }
func (controlHeldError) Unwrap() error { return ErrControl }

// ErrInputSequence reports an invalid sequence on an ordered input stream.
var ErrInputSequence = errors.New("terminal input sequence is invalid")

// Controller identifies one exact client connection, not a selected tab.
// A new connection must use a new Epoch. A workspace can be reopened on the
// same connection after the old subscription's claims have drained.
type Controller struct {
	ClientID string
	Epoch    uint64
}

// Lease binds control to one terminal, attachment and generation.
type Lease struct {
	TerminalID string
	Owner      Controller
	Generation uint64
}

// Projection contains detached terminal metadata and a bounded grid page.
type Projection struct {
	// ControlRevision changes on grant, takeover, or release, even without PTY output.
	ControlRevision uint64
	Info            Info
	Grid            terminalvt.Projection
	Generation      uint64
	Error           string
}

// EffectsMsg offers nonvisual child effects. Clipboard bytes are never
// applied by the service; downstream policy decides whether to offer them.
type EffectsMsg struct {
	ID      string
	Effects terminalvt.Effects
}

// ChangedMsg invalidates a retained reader without exposing raw PTY
// bytes or granting it query-reply authority.
type ChangedMsg struct {
	ID         string
	Generation uint64
}
type terminalResource struct {
	output          outputJournal
	command         *commandView
	engine          *terminalvt.Engine
	kept            *terminalRevival // the buffer it came back with, while nobody used it (saveRevival)
	lease           Lease
	controlRevision uint64
	generation      uint64
	err             string
	watchers        map[chan struct{}]struct{}
	inputStream     string
	inputSequence   uint64
	inputErrors     map[uint64]error
	typed           bool // the last text came from a person in a Crude window
}

// Input is one ordered intent, encoded only by the authoritative engine.
type Input struct {
	Lease      Lease
	Kind       string
	Key        terminalvt.Key
	Mouse      terminalvt.Mouse
	Data       []byte
	Focused    bool
	Cols, Rows int
}

// Service owns exactly one parser and reply source per managed PTY,
// including when no clients are attached. It must be constructed on an empty
// manager before creation; callers must create terminals through this service.
// Selection, scroll offsets, theme and placement belong to clients, not here.
type Service struct {
	mu             sync.Mutex
	manager        *Manager
	items          map[string]*terminalResource
	leaseSequence  uint64
	detached       map[Controller]uint64
	detachSequence uint64
	closed         bool
	idleFenced     bool
	creating       int
	commandWorkers sync.WaitGroup
	outputWaiters  int
	// reviveMu orders saving and reviving terminal buffers (terminal_revive.go).
	reviveMu   sync.Mutex
	revivePath string
	revived    bool
}

// NewService installs the parser owner on an empty manager.
func NewService(manager *Manager) (*Service, error) {
	if manager == nil {
		return nil, errors.New("terminal manager is nil")
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if len(manager.items) != 0 || manager.outputSink != nil {
		return nil, errors.New("terminal service requires an unclaimed empty manager")
	}
	s := &Service{manager: manager, items: make(map[string]*terminalResource), detached: make(map[Controller]uint64)}
	manager.outputSink = s
	return s, nil
}

func newPTYEngine(info Info, scrollback int) (*terminalvt.Engine, error) {
	return terminalvt.New(terminalvt.Options{
		Cols: info.Cols, Rows: info.Rows, ScrollbackLines: scrollback,
		ResizeKeepsScrollback: runtime.GOOS == "windows", // ConPTY redraws only its live grid.
	})
}

// Create starts a PTY with its parser in place before output arrives.
func (s *Service) Create(opts CreateOptions) (Info, error) {
	return s.CreateWithAccess(context.Background(), opts, "", nil)
}

// CreateWithAccess binds a non-serializable authorization to this PTY only.
func (s *Service) CreateWithAccess(ctx context.Context, opts CreateOptions, access string, grant elevation.Grant) (Info, error) {
	if access != "" && grant == nil {
		return Info{}, usertext.InputError("Request terminal access first.")
	}
	s.mu.Lock()
	closed := s.closed || s.idleFenced
	if !closed {
		s.creating++
	}
	s.mu.Unlock()
	if closed {
		return Info{}, errors.New("terminal service is closed")
	}
	defer func() { s.mu.Lock(); s.creating--; s.mu.Unlock() }()
	scrollback := s.manager.Settings().ScrollbackLines
	return s.manager.createPrepared(ctx, opts, func(info Info) error {
		e, err := newPTYEngine(info, scrollback)
		if err != nil {
			return err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			e.Close()
			return errors.New("terminal service is closed")
		}
		s.items[info.ID] = &terminalResource{engine: e}
		s.mu.Unlock()
		return nil
	}, access, grant)
}

// Send is the sole synchronous PTY byte ingress. Protocol replies are enqueued
// before downstream effects, and no PTY bytes are broadcast to clients.
func (s *Service) Send(msg any) {
	if exit, ok := msg.(ExitedMsg); ok {
		// A shell that a person ended, for example with exit, is done: its
		// terminal closes in every window. Other terminals keep their last
		// output: an agent still reads it, and a shell that ended by itself
		// must show why.
		ended := false
		s.mu.Lock()
		if r := s.items[exit.ID]; r != nil {
			ended = r.typed && s.manager.isInteractive(exit.ID)
			r.output.exit = &OutputEvent{ID: exit.ID, Kind: "exit", Sequence: r.output.sequence, Time: time.Now(), ExitCode: exit.ExitCode, ProcessState: exit.ProcessState, Error: exit.Err}
			s.notify(r)
		}
		s.mu.Unlock()
		if ended {
			s.Close(exit.ID)
		}
		return
	}
	out, ok := msg.(OutputMsg)
	if !ok {
		return
	}
	s.mu.Lock()
	r := s.items[out.ID]
	if r == nil {
		s.mu.Unlock()
		return
	}
	r.output.append(out.Data, time.Now())
	effects := r.engine.Feed(out.Data)
	r.generation++
	for _, reply := range effects.Replies {
		if err := s.manager.Write(out.ID, reply); err != nil {
			r.err = err.Error()
		}
	}
	// Metadata updates must not synchronously enter the UI while holding the
	// engine lock. Title publication is part of downstream effect delivery.
	s.manager.mu.Lock()
	if item := s.manager.items[out.ID]; item != nil {
		if effects.TitleChanged {
			if item.title == effects.Title {
				effects.TitleChanged = false
			} else {
				item.title = effects.Title
			}
		}
		if effects.CWDChanged {
			if item.cwd == effects.CWD {
				effects.CWDChanged = false
			} else {
				item.cwd = effects.CWD
			}
		}
	}
	s.manager.mu.Unlock()
	s.notify(r)
	s.mu.Unlock()
	effects.Replies = nil // replies have one owner; clients cannot replay them
	if effects.TitleChanged || effects.CWDChanged || effects.Bell || len(effects.Clipboard) > 0 {
		s.manager.emit(EffectsMsg{ID: out.ID, Effects: effects})
	}
}

// Subscribe observes latest-state invalidations directly, without involving the
// workspace actor. A slow viewer occupies one notification slot, never the PTY.
func (s *Service) Subscribe(id string) (<-chan struct{}, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.items[id]
	if r == nil {
		return nil, nil, fmt.Errorf("terminal %s not found", id)
	}
	ch, release := s.subscribeLocked(r)
	return ch, release, nil
}

func (s *Service) subscribeLocked(r *terminalResource) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	if r.watchers == nil {
		r.watchers = make(map[chan struct{}]struct{})
	}
	r.watchers[ch] = struct{}{}
	ch <- struct{}{}
	var once sync.Once
	return ch, func() { once.Do(func() { s.mu.Lock(); delete(r.watchers, ch); s.mu.Unlock() }) }
}

func (s *Service) notify(r *terminalResource) {
	for ch := range r.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// ApplyInput acknowledges every processed sequence, including rejected intents.
// Retransmission after a carrier failure never writes an accepted intent twice.
// The exact lease fences a replacement controller and bounds retained log state.
func (s *Service) ApplyInput(stream string, sequence, acknowledged uint64, input Input) (result error) {
	s.mu.Lock()
	defer func() {
		s.mu.Unlock()
		if result == nil && input.Kind == "rename" {
			s.publishName(input.Lease.TerminalID)
		}
	}()
	r, err := s.controlled(input.Lease)
	if err != nil {
		return err
	}
	if (r.inputStream != "" && r.inputStream != stream) || acknowledged > r.inputSequence ||
		sequence == 0 || sequence > r.inputSequence+1 {
		return ErrInputSequence
	}
	if sequence > r.inputSequence && sequence-acknowledged > 256 {
		return ErrBackpressure
	}
	// Rejected ordering is not admission: it cannot claim a fresh stream or
	// discard retained failure receipts using an otherwise plausible ACK.
	if r.inputStream == "" {
		r.inputStream = stream
	}
	for seq := range r.inputErrors {
		if seq <= acknowledged {
			delete(r.inputErrors, seq)
		}
	}
	if sequence <= r.inputSequence && sequence != 0 {
		err := r.inputErrors[sequence]
		return err
	}
	// Admission, mode-aware encoding, nonblocking writer enqueue and receipt
	// commit share one engine/control boundary. Releasing/reacquiring the same
	// lock between these stages let a fullscreen export overtake one key three
	// times and made lease replacement race the receipt commit.
	err = s.inputLocked(r, input)
	if err == nil && (input.Kind == "key" || input.Kind == "paste") {
		// Only windows use this stream. Agents and other clients send
		// their text with a request (Input, InputSequence, Key, Paste).
		r.typed = true
	}
	r.inputSequence = sequence
	if err != nil {
		if r.inputErrors == nil {
			r.inputErrors = make(map[uint64]error)
		}
		r.inputErrors[sequence] = err
	}
	return err
}

// Acquire claims an unowned terminal or returns the same controller’s lease.
func (s *Service) Acquire(id string, owner Controller) (Lease, error) {
	return s.acquire(id, owner, false, nil)
}

// TakeOver gives input control to owner even when another window holds it.
// It is the explicit user choice "Take input control", never an automatic
// claim: the previous controller's next input fails with ErrControl.
func (s *Service) TakeOver(id string, owner Controller) (Lease, error) {
	return s.acquire(id, owner, true, nil)
}

// Claim is how strongly a window asks for input control.
type Claim uint8

const (
	// ClaimFree takes control only when no window holds it.
	ClaimFree Claim = iota
	// ClaimFromAbsent also replaces a controller whose window lost its
	// connection. Only the core knows connections; a local service treats it
	// as ClaimFree.
	ClaimFromAbsent
	// ClaimTakeOver replaces any controller. It is the explicit user choice.
	ClaimTakeOver
)

// AcquireFromAbsent is Acquire for a service without connections.
func (s *Service) AcquireFromAbsent(id string, owner Controller) (Lease, error) {
	return s.Acquire(id, owner)
}

// TakeOverFrom replaces exactly holder, for example a controller whose window
// closed while its session waits to reconnect. Any other holder keeps control.
func (s *Service) TakeOverFrom(id string, holder, owner Controller) (Lease, error) {
	return s.acquire(id, owner, true, &holder)
}

// Controller reports the window that holds input control, if any.
func (s *Service) Controller(id string) (Controller, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.items[id]
	if r == nil || r.lease.Generation == 0 {
		return Controller{}, false
	}
	return r.lease.Owner, true
}

func (s *Service) acquire(id string, owner Controller, takeOver bool, from *Controller) (Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idleFenced {
		return Lease{}, ErrControl
	}
	r := s.items[id]
	if r == nil {
		return Lease{}, fmt.Errorf("terminal %s not found", id)
	}
	if r.command != nil {
		if r.command.owner != owner {
			return Lease{}, ErrControl
		}
	} else if info, ok := s.manager.Get(id); !ok || !info.Alive {
		return Lease{}, ErrControl
	}
	if owner.ClientID == "" || owner.Epoch == 0 || s.detached[owner] != 0 {
		return Lease{}, ErrControl
	}
	if r.lease.Owner == owner {
		return r.lease, nil
	}
	// A private command viewer is never taken over; it has one owner.
	if r.lease.Owner.ClientID != "" && (!takeOver || r.command != nil || from != nil && r.lease.Owner != *from) {
		return Lease{}, controlHeldError{}
	}
	s.leaseSequence++
	s.setLeaseLocked(r, Lease{id, owner, s.leaseSequence})
	return r.lease, nil
}

// Detach releases every control lease owned by a departing attachment.
func (s *Service) Detach(owner Controller) {
	s.detach(owner)
}

// BeginDetach immediately revokes the attachment. Only the admission owner
// may retire the fence, after cancelling private opens and draining every
// previously admitted claim. A later detach has its own fence.
func (s *Service) BeginDetach(owner Controller) func() {
	fence := s.detach(owner)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.detached[owner] == fence {
			delete(s.detached, owner)
		}
	}
}

func (s *Service) detach(owner Controller) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.detachSequence++
	s.detached[owner] = s.detachSequence
	for id, r := range s.items {
		if r.command != nil && r.command.owner == owner {
			r.command.cancel()
			delete(s.items, id)
			s.notify(r)
			r.engine.Close()
			continue
		}
		if r.lease.Owner == owner {
			s.leaseSequence++
			s.setLeaseLocked(r, Lease{})
		}
	}
	return s.detachSequence
}

// Release relinquishes exactly one current controller lease. A delayed release
// cannot revoke a replacement controller, even from the same client profile.
func (s *Service) Release(lease Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.controlled(lease)
	if err != nil {
		return err
	}
	s.leaseSequence++
	s.setLeaseLocked(r, Lease{})
	return nil
}

// ControlledBy reports whether this attachment currently holds the resource lease.
func (s *Service) ControlledBy(id string, owner Controller) bool {
	_, ok := s.ControllerLease(id, owner)
	return ok
}

// ControllerLease observes the exact current controller generation without
// acquiring, renewing or otherwise changing terminal authority.
func (s *Service) ControllerLease(id string, owner Controller) (Lease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.items[id]
	if r == nil || r.lease.Generation == 0 || r.lease.Owner != owner || s.detached[owner] != 0 {
		return Lease{}, false
	}
	return r.lease, true
}
func (s *Service) controlled(lease Lease) (*terminalResource, error) {
	r := s.items[lease.TerminalID]
	if r == nil || lease.Generation == 0 || r.lease != lease {
		return nil, ErrControl
	}
	if r.command == nil {
		if info, ok := s.manager.Get(lease.TerminalID); !ok || !info.Alive {
			return nil, ErrControl
		}
	}
	return r, nil
}

// Input applies one typed input intent if its lease is current.
func (s *Service) Input(lease Lease, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.controlled(lease)
	if err != nil {
		return err
	}
	if r.command != nil {
		return ErrControl
	}
	r.kept, r.typed = nil, false
	return s.manager.Write(lease.TerminalID, data)
}

// Key encodes a key through the terminal’s active keyboard mode.
func (s *Service) Key(lease Lease, key terminalvt.Key) error {
	return s.input(Input{Lease: lease, Kind: "key", Key: key})
}

// Mouse applies a mouse intent through the parser’s tracking mode.
func (s *Service) Mouse(lease Lease, mouse terminalvt.Mouse) error {
	return s.input(Input{Lease: lease, Kind: "mouse", Mouse: mouse})
}

// Paste encodes pasted bytes through the terminal’s active paste mode.
func (s *Service) Paste(lease Lease, data []byte) error {
	return s.input(Input{Lease: lease, Kind: "paste", Data: data})
}

// Clear clears the grid and history under the exact controller lease.
func (s *Service) Clear(lease Lease) error {
	return s.input(Input{Lease: lease, Kind: "clear"})
}

// Rename changes the user-visible name without changing the OSC window title.
func (s *Service) Rename(lease Lease, name string) error {
	err := s.input(Input{Lease: lease, Kind: "rename", Data: []byte(name)})
	if err == nil {
		s.publishName(lease.TerminalID)
	}
	return err
}

func (s *Service) publishName(id string) {
	if info, ok := s.manager.Get(id); ok {
		s.manager.emit(TitleMsg{ID: id, Title: info.DisplayName()})
	}
}

// Focus sends a focus intent through the active terminal mode.
func (s *Service) Focus(lease Lease, focused bool) error {
	return s.input(Input{Lease: lease, Kind: "focus", Focused: focused})
}

// Resize resizes the grid and its backing PTY under the exact lease.
func (s *Service) Resize(lease Lease, cols, rows int) error {
	return s.input(Input{Lease: lease, Kind: "resize", Cols: cols, Rows: rows})
}

func (s *Service) input(input Input) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.controlled(input.Lease)
	if err != nil {
		return err
	}
	if input.Kind == "key" || input.Kind == "paste" {
		r.typed = false
	}
	return s.inputLocked(r, input)
}

func (s *Service) inputLocked(r *terminalResource, input Input) error {
	id := input.Lease.TerminalID
	if r.command != nil && input.Kind != "resize" {
		// Focus reports have no target on a passive mirror. No other input
		// is permitted even when a client sends it directly to the core.
		if input.Kind == "focus" {
			return nil
		}
		return ErrControl
	}
	switch input.Kind {
	case "key", "paste", "clear":
		r.kept = nil
	}
	switch input.Kind {
	case "key":
		return s.manager.Write(id, r.engine.EncodeKey(input.Key))
	case "mouse":
		return s.manager.Write(id, r.engine.EncodeMouse(input.Mouse))
	case "paste":
		return s.manager.Write(id, r.engine.EncodePaste(input.Data))
	case "focus":
		return s.manager.Write(id, r.engine.EncodeFocus(input.Focused))
	case "resize":
		return s.resizeLocked(r, id, input.Cols, input.Rows)
	case "rename":
		if err := s.manager.rename(id, string(input.Data)); err != nil {
			return err
		}
		r.generation++
		s.notify(r)
		return nil
	case "clear":
		// Clear display and scrollback, not the child process or its input.
		// Preserve negotiated terminal modes (unlike a full RIS reset).
		r.engine.Clear()
		r.generation++
		s.notify(r)
		return nil
	default:
		return errors.New("invalid terminal input kind")
	}
}

func (s *Service) resizeLocked(r *terminalResource, id string, cols, rows int) error {
	cols, rows = NormalizeSize(cols, rows)
	if cols > terminalvt.MaxCols || rows > terminalvt.MaxRows {
		return terminalvt.ErrBounds
	}
	if r.command == nil {
		if err := s.manager.Resize(id, cols, rows); err != nil {
			return err
		}
	}
	if err := r.engine.Resize(cols, rows); err != nil {
		r.err = err.Error()
		return err
	}
	if r.command != nil {
		r.command.info.Cols, r.command.info.Rows = cols, rows
	}
	r.generation++
	s.notify(r)
	return nil
}

// Rows returns a detached bounded page; start=-1 requests the active grid.
func (s *Service) Rows(id string, request terminalvt.RowRequest) (Projection, error) {
	return s.rows(id, request, false)
}

// StreamRows exports only render-dirty active rows. Historical pages remain
// explicit bounded reads and never consume a viewer's acknowledgement state.
func (s *Service) StreamRows(id string, request terminalvt.RowRequest) (Projection, error) {
	return s.rows(id, request, true)
}

func (s *Service) rows(id string, request terminalvt.RowRequest, stream bool) (Projection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.items[id]
	if r == nil {
		return Projection{}, fmt.Errorf("terminal %s not found", id)
	}
	var grid terminalvt.Projection
	var err error
	if stream {
		grid, err = r.engine.StreamRows(request)
	} else {
		grid, err = r.engine.Rows(request)
	}
	if err != nil {
		return Projection{}, err
	}
	info, ok := s.manager.Get(id)
	if r.command != nil {
		info, ok = r.command.info, true
	}
	if !ok {
		return Projection{}, fmt.Errorf("terminal %s not found", id)
	}
	return Projection{Info: info, Grid: grid, Generation: r.generation, Error: r.err, ControlRevision: r.controlRevision}, nil
}

// Close closes one resource and releases its parser after its worker stops.
func (s *Service) Close(id string) {
	s.mu.Lock()
	r := s.items[id]
	delete(s.items, id)
	if r != nil {
		if r.command != nil {
			r.command.cancel()
		}
		s.notify(r)
		r.engine.Close()
	}
	s.mu.Unlock()
	// Never join a reader waiting to enter Send while holding the engine lock.
	if r != nil && r.command != nil {
		<-r.command.done
		return
	}
	s.manager.Close(id)
}

// CloseAll joins terminal and command-view work and releases their engines.
func (s *Service) CloseAll() {
	// Keep every interactive buffer before its process stops.
	s.saveRevival()
	s.mu.Lock()
	s.closed = true
	ids := make([]string, 0, len(s.items))
	for id := range s.items {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Close(id)
	}
	s.commandWorkers.Wait()
}

func (s *Service) setLeaseLocked(r *terminalResource, lease Lease) {
	r.lease, r.controlRevision = lease, s.leaseSequence
	r.inputStream, r.inputSequence, r.inputErrors = "", 0, nil
	s.notify(r)
}
