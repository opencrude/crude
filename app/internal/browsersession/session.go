package browsersession

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"crude/core/remotelink"
	"crude/internal/termstream"
)

// Config describes one connection from this browser to a core.
type Config struct {
	// Seed is this browser's device identity, or nil before it pairs.
	Seed []byte
	// CoreFingerprint pins the core: the paired core, or the one that a
	// pairing link names. Empty only for pairing without a link.
	CoreFingerprint string
	Pair            bool
	DeviceName      string
	Size            termstream.Size
	// Resume opens the workspace that was used last instead of the choice.
	Resume bool
	// Call is the conversation still open on this page, if any.
	Call string
}

// Events receives what a session learns. Calls come from the
// session's goroutine, in order.
type Events interface {
	display
	// Pairing shows the emoji. The person answers with Session.Answer.
	Pairing(comparison remotelink.Comparison)
	// Paired reports a new pairing: the identity to keep and the core
	// to pin from now on.
	Paired(seed []byte, core, device string)
	// Connected reports that the shell's stream is open.
	Connected()
	Notify(n termstream.Notification)
	Withdraw(key string)
	// Keyboard asks the page to show the on-screen keyboard in a
	// termstream keyboard mode, or to hide it (termstream.KeyboardHidden).
	Keyboard(mode byte)
	// PickFiles asks the page to open the device's file chooser and offer
	// the chosen files as a drop at the zero-based cell.
	PickFiles(cell termstream.Cell)
	// Touch tells the page what fingers can do on the screen now.
	Touch(state termstream.Touch)
	Ahead(rows termstream.Ahead)
	// RunOn moves the shell to the place that the person chose.
	RunOn(choice string)
	// Sound drives the page's microphone and speakers: a checked
	// KindSound payload. The page answers with Session.Audio.
	Sound(payload []byte)
}

// maxQueuedAudio is how much device audio may wait for the link (about a
// second). Only one-shot devices can drop stale sound. Talk has its own
// bounded window and cannot skip a numbered period.
const maxQueuedAudio = 48 << 10

// maxQueuedInput bounds input that the link has not yet taken. A paste
// larger than this ends the session instead of growing without limit.
const maxQueuedInput = 8 << 20

type queuedFrame struct {
	kind    termstream.Kind
	payload []byte
}

// Session is one connection from this browser to a core: the device
// link and the shell's terminal stream over it.
type Session struct {
	config  Config
	events  Events
	filter  *outputFilter
	confirm chan bool

	mu      sync.Mutex
	queue   []queuedFrame
	queued  int
	wake    chan struct{}
	closed  bool
	size    termstream.Size
	cancel  context.CancelFunc
	failure error
}

// New prepares a session; Run connects it.
func New(config Config, events Events) *Session {
	s := &Session{config: config, events: events, confirm: make(chan bool, 1), wake: make(chan struct{}, 1), size: config.Size}
	s.filter = newOutputFilter(sessionDisplay{s})
	s.filter.setGeometry(geometryOf(config.Size))
	return s
}

func geometryOf(size termstream.Size) geometry {
	g := geometry{cols: size.Cols, rows: size.Rows}
	if size.Cols > 0 && size.Rows > 0 {
		g.cellWidth, g.cellHeight = size.Width/size.Cols, size.Height/size.Rows
	}
	return g
}

// sessionDisplay sends the filter's replies back through the session.
type sessionDisplay struct{ s *Session }

func (d sessionDisplay) Terminal(p []byte)              { d.s.events.Terminal(p) }
func (d sessionDisplay) Reply(p []byte)                 { d.s.Input(p) }
func (d sessionDisplay) Graphics(change GraphicsChange) { d.s.events.Graphics(change) }
func (d sessionDisplay) Clipboard(text string)          { d.s.events.Clipboard(text) }
func (d sessionDisplay) Drop(fields string)             { d.s.events.Drop(fields) }

// Run connects over carrier and serves the stream until it ends. It returns
// the shell's Close frame, or the error that ended the link.
func (s *Session) Run(parent context.Context, carrier remotelink.Carrier) (termstream.Close, error) {
	ctx, err := s.begin(parent)
	if err != nil {
		_ = carrier.Close()
		return termstream.Close{}, err
	}
	defer s.cancel()

	var identity *remotelink.Identity
	if s.config.Seed != nil {
		identity, err = remotelink.IdentityFromSeed(s.config.Seed)
	} else if s.config.Pair {
		identity, err = remotelink.NewIdentity()
	} else {
		err = errors.New("this browser is not paired")
	}
	if err != nil {
		_ = carrier.Close()
		return termstream.Close{}, err
	}
	link, result, err := remotelink.Connect(ctx, carrier, remotelink.ClientConfig{
		Identity:        identity,
		CoreFingerprint: s.config.CoreFingerprint,
		Pair:            s.config.Pair,
		DeviceName:      s.config.DeviceName,
		Confirm:         s.ask,
	})
	if err != nil {
		return termstream.Close{}, err
	}
	defer link.Close()
	if result.Paired {
		s.events.Paired(identity.Seed(), result.Core.Fingerprint(), result.DeviceID)
	}
	return s.serve(parent, ctx, link)
}

// RunShell serves the stream of a shell that runs on this device, until it
// ends. It returns the shell's Close frame, or the error that ended it.
func (s *Session) RunShell(parent context.Context, shell io.ReadWriteCloser) (termstream.Close, error) {
	defer shell.Close()
	ctx, err := s.begin(parent)
	if err != nil {
		return termstream.Close{}, err
	}
	defer s.cancel()
	return s.serve(parent, ctx, shell)
}

// begin arms Close for one run.
func (s *Session) begin(parent context.Context) (context.Context, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, context.Canceled
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	return ctx, nil
}

// serve exchanges the terminal stream with a shell over conn.
func (s *Session) serve(parent, ctx context.Context, conn io.ReadWriteCloser) (termstream.Close, error) {
	// A read waits for the shell alone. Closing the stream is what ends it
	// when the page closes the session or the input queue fails.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	stream := termstream.NewWriter(conn)
	s.mu.Lock()
	size := s.size
	s.mu.Unlock()
	if err := stream.Write(termstream.KindHello, termstream.EncodeHello(termstream.Hello{Version: termstream.Version, Size: size, Resume: s.config.Resume, Call: s.config.Call})); err != nil {
		return termstream.Close{}, err
	}
	s.events.Connected()

	writeErr := make(chan error, 1)
	go func() {
		err := s.pump(ctx, stream)
		if err != nil {
			s.cancel()
		}
		writeErr <- err
	}()
	reader := termstream.NewReader(conn)
	for {
		frame, err := reader.Read()
		if err != nil {
			s.cancel()
			return termstream.Close{}, s.endCause(parent, err, <-writeErr)
		}
		switch frame.Kind {
		case termstream.KindOutput:
			s.filter.write(frame.Data)
		case termstream.KindNotify:
			n, err := termstream.DecodeNotification(frame.Data)
			if err != nil {
				return termstream.Close{}, err
			}
			s.events.Notify(n)
		case termstream.KindWithdraw:
			s.events.Withdraw(string(frame.Data))
		case termstream.KindKeyboard:
			if len(frame.Data) != 1 {
				return termstream.Close{}, fmt.Errorf("%w: keyboard frame of %d bytes", termstream.ErrFrame, len(frame.Data))
			}
			s.events.Keyboard(frame.Data[0])
		case termstream.KindPickFiles:
			cell, err := termstream.DecodeCell(frame.Data)
			if err != nil {
				return termstream.Close{}, err
			}
			s.events.PickFiles(cell)
		case termstream.KindTouch:
			state, err := termstream.DecodeTouch(frame.Data)
			if err != nil {
				return termstream.Close{}, err
			}
			s.events.Touch(state)
		case termstream.KindAhead:
			rows, err := termstream.DecodeAhead(frame.Data)
			if err != nil {
				return termstream.Close{}, err
			}
			s.events.Ahead(rows)
		case termstream.KindRunOn:
			choice := string(frame.Data)
			if !termstream.ValidRunOn(choice) {
				return termstream.Close{}, fmt.Errorf("%w: unknown place for the shell", termstream.ErrFrame)
			}
			s.events.RunOn(choice)
		case termstream.KindSound:
			if !termstream.ValidSound(frame.Data) {
				return termstream.Close{}, fmt.Errorf("%w: sound frame", termstream.ErrFrame)
			}
			s.events.Sound(frame.Data)
		case termstream.KindClose:
			c, err := termstream.DecodeClose(frame.Data)
			if err != nil {
				return termstream.Close{}, err
			}
			return c, nil
		default:
			return termstream.Close{}, fmt.Errorf("%w: unexpected frame %d from the shell", termstream.ErrFrame, frame.Kind)
		}
	}
}

// endCause names why a running stream ended: the page closed it, the input
// queue overflowed, the link failed in either direction, or the shell went
// away without its Close frame.
func (s *Session) endCause(parent context.Context, readErr, writeErr error) error {
	s.mu.Lock()
	failure, closed := s.failure, s.closed
	s.mu.Unlock()
	switch {
	case failure != nil:
		return failure
	case closed:
		return context.Canceled
	case parent.Err() != nil:
		return parent.Err()
	case writeErr != nil:
		return writeErr
	case errors.Is(readErr, io.EOF):
		return io.ErrUnexpectedEOF // a shell ends with a Close frame
	}
	return readErr
}

// ask shows the emoji and waits for the person.
func (s *Session) ask(ctx context.Context, comparison remotelink.Comparison) (bool, error) {
	s.events.Pairing(comparison)
	select {
	case ok := <-s.confirm:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// Answer delivers the person's answer to the emoji question.
func (s *Session) Answer(match bool) {
	select {
	case s.confirm <- match:
	default:
	}
}

// pump writes queued frames to the link, in order, on one goroutine, so a
// caller on the page's event loop never waits for the network.
func (s *Session) pump(ctx context.Context, stream *termstream.Writer) error {
	for {
		s.mu.Lock()
		frames := s.queue
		s.queue = nil
		failure := s.failure
		s.mu.Unlock()
		if failure != nil {
			return failure
		}
		for i, f := range frames {
			if err := stream.Write(f.kind, f.payload); err != nil {
				return err
			}
			// A blocked write still owns every unsent frame in this batch.
			// Return capacity only as the link accepts each frame.
			frames[i] = queuedFrame{}
			s.mu.Lock()
			if s.closed || s.failure != nil {
				err := s.failure
				s.mu.Unlock()
				return err
			}
			s.queued -= len(f.payload)
			s.mu.Unlock()
		}
		select {
		case <-s.wake:
		case <-ctx.Done():
			return nil
		}
	}
}

func (s *Session) enqueue(kind termstream.Kind, payload []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.failure != nil {
		return false
	}
	if len(payload) > maxQueuedInput-s.queued {
		s.failure = errors.New("the shell is not taking input")
		s.queue, s.queued = nil, 0
		if s.cancel != nil {
			s.cancel()
		}
		return false
	}
	s.queued += len(payload)
	if kind == termstream.KindInput {
		// Input is a byte stream. Pack consecutive keystrokes while
		// the link is busy, without crossing resize or event frames.
		if n := len(s.queue); n != 0 {
			last := &s.queue[n-1]
			if last.kind == kind && len(last.payload)+len(payload) <= termstream.MaxPayload {
				last.payload = append(last.payload, payload...)
				return true // the queue already has a wake
			}
		}
		payload = append([]byte(nil), payload...)
	}
	s.queue = append(s.queue, queuedFrame{kind, payload})
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return true
}

// Input sends keyboard, mouse and paste bytes to the shell.
func (s *Session) Input(p []byte) {
	for len(p) > 0 {
		n := min(len(p), termstream.MaxPayload)
		if !s.enqueue(termstream.KindInput, p[:n]) {
			return
		}
		p = p[n:]
	}
}

// Resize reports the page's new size.
func (s *Session) Resize(size termstream.Size) {
	if !size.Valid() {
		return
	}
	s.mu.Lock()
	s.size = size
	s.mu.Unlock()
	s.filter.setGeometry(geometryOf(size))
	s.enqueue(termstream.KindResize, termstream.EncodeSize(size, nil))
}

// Event reports a page event, such as a click on a notification.
func (s *Session) Event(e termstream.Event) {
	s.enqueue(termstream.KindEvent, termstream.EncodeEvent(e))
}

// Audio sends one period of the page's sound devices (a KindAudio
// payload). Talk controls and numbered periods must arrive in order.
func (s *Session) Audio(p []byte) {
	in, err := termstream.DecodeAudio(p)
	if err != nil {
		return
	}
	s.mu.Lock()
	busy := s.queued+len(p) > maxQueuedAudio
	s.mu.Unlock()
	if !busy || in.Kind == termstream.AudioPeriod || in.Kind == termstream.AudioBack || in.Kind == termstream.AudioFailed {
		s.enqueue(termstream.KindAudio, append([]byte(nil), p...))
	}
}

// Close ends the session.
func (s *Session) Close() {
	s.mu.Lock()
	s.closed = true
	s.queue, s.queued = nil, 0
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
