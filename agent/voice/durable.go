package voice

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"crude/internal/audio"
	"crude/internal/retry"
)

// A lost connection opens again quickly at first. The person waits on the
// line, so the call gives up after reopenLimit. A connection that lived for
// reopenStable starts a new count.
const (
	reopenBase   = 300 * time.Millisecond
	reopenMax    = 5 * time.Second
	reopenLimit  = 2 * time.Minute
	reopenStable = 30 * time.Second
	openLimit    = 20 * time.Second // no new attempt after it
	// secondCall is when another call starts beside one that does not open.
	// On a real slow network 23 of 25 calls were open by then.
	secondCall = 3 * time.Second
	// saveLimit bounds the wait for the words before the loss.
	saveLimit = 5 * time.Second
	// The live service hears the person 0.6 to 2.7 seconds late. When the
	// upload is too slow, the sound waits in it: in one real call a stop came
	// through after a minute. The next connection starts with an empty queue
	// and had the same words in eight seconds. If all connections are slow, a
	// new one each time does not help.
	behindLimit = 6 * time.Second
	behindFor   = 2 * time.Second
	behindAgain = time.Minute
	// clockEvery is how often the service tells its clock, also in silence.
	clockEvery = 15 * time.Second
)

// errBehind ends a connection whose service hears the person much too late.
var errBehind = errors.New("the voice service fell behind the person")

// serviceClock compares the clock of the service, which tells how much of the
// call it has heard, with real time. That clock also runs while the microphone
// sends nothing.
type serviceClock struct {
	zero   time.Time     // when the clock started
	last   time.Duration // the newest time on it
	told   bool          // the service tells the clock by itself
	behind time.Time     // since when it is late, zero when it is not
	spoke  time.Time     // last sign of a reply that plays
}

func (c *serviceClock) see(e Event) {
	if e.Kind == EventSaid || e.Kind == EventAudio && audio.Level(e.Audio) > audio.AudibleLevel {
		c.spoke = time.Now()
	}
	if e.endMS > 0 {
		c.last = time.Duration(e.endMS) * time.Millisecond
		c.told = c.told || e.Kind == EventClock
		c.note(behindLimit)
	}
}

func (c *serviceClock) note(limit time.Duration) {
	if time.Since(c.zero)-c.last < limit {
		c.behind = time.Time{}
	} else if c.behind.IsZero() {
		c.behind = time.Now()
	}
}

// late reports that the service stays behind. A reply that plays ends first.
func (c *serviceClock) late() bool {
	if c.behind.IsZero() && c.told {
		c.note(clockEvery + behindLimit) // the service does not even tell the time
	}
	return !c.behind.IsZero() && time.Since(c.behind) >= behindFor && time.Since(c.spoke) >= behindFor
}

// errOffline reports sound that no service hears, because the connection is
// lost. The conversation goes on.
var errOffline = errors.New("the voice connection is lost")

// OpenDurable opens a Durable conversation. The first connection gets the same
// patience as a later one, but for less time: nothing is lost yet, and the
// person waits to hear that the network does not work.
func OpenDurable(ctx context.Context, open func(context.Context) (Conversation, error)) (Conversation, error) {
	for since, attempt := time.Now(), 1; ; attempt++ {
		first, err := dial(ctx, open)
		if err == nil {
			return Durable(ctx, first, open), nil
		}
		if !Lost(err) || ctx.Err() != nil || time.Since(since) >= openLimit {
			return nil, err
		}
		if err := retry.Wait(ctx, retry.Jitter(attempt, reopenBase, reopenMax)); err != nil {
			return nil, err
		}
	}
}

// dial opens one connection. On a bad network some media paths never work and
// the next one does, so it does not wait for the end of a slow one: the first
// of two calls that works wins.
func dial(ctx context.Context, open func(context.Context) (Conversation, error)) (Conversation, error) {
	type result struct {
		call int
		conv Conversation
		err  error
	}
	results := make(chan result, 2)
	var cancels []context.CancelFunc
	start := func() {
		call := len(cancels)
		attempt, cancel := context.WithCancel(ctx)
		cancels = append(cancels, cancel)
		go func() {
			conv, err := open(attempt)
			results <- result{call, conv, err}
		}()
	}
	start()
	second := time.NewTimer(secondCall)
	defer second.Stop()
	for open := 1; ; {
		select {
		case <-second.C:
			start()
			open++
		case r := <-results:
			open--
			if r.err != nil && open > 0 && Lost(r.err) {
				continue // the other call can still work
			}
			for call, cancel := range cancels {
				if r.err != nil || call != r.call {
					cancel()
				}
			}
			if open > 0 {
				go func() {
					if late := <-results; late.err == nil {
						_ = late.conv.Close()
					}
				}()
			}
			return r.conv, r.err
		}
	}
}

// Durable is one conversation over any number of connections. When a
// connection breaks for a cause that can pass, it opens the next one and the
// conversation goes on: EventLost, then EventBack. open must supply the
// conversation as it is at that moment. The caller's side stays the same, so
// work in progress keeps its place.
func Durable(ctx context.Context, first Conversation, open func(context.Context) (Conversation, error)) Conversation {
	ctx, cancel := context.WithCancel(ctx)
	d := &durable{ctx: ctx, cancel: cancel, open: open, silent: answersOnly(first), prompter: hearsNotes(first), events: make(chan Event, 64), done: make(chan struct{})}
	d.install(first)
	go d.run()
	return d
}

type durable struct {
	ctx    context.Context
	cancel context.CancelFunc
	open   func(context.Context) (Conversation, error)
	events chan Event
	done   chan struct{} // every connection has closed
	silent bool          // the service takes only answers
	// prompter means that the model takes notes while it speaks.
	prompter bool

	mu         sync.Mutex
	generation int
	line       *line // nil while the connection is lost
	// reports wait for the next connection, and note is the last quiet
	// message, which a new connection does not know.
	reports []string
	note    string
	slow    time.Time // when a connection was closed because it fell behind
}

// line is one connection. Its item and call IDs carry prefix, because a
// service can use the same IDs again on the next one. calls are the hand-offs
// that it can still answer.
type line struct {
	Conversation
	prefix string
	broken chan error
	calls  map[string]string
}

// install makes conv the current connection and takes what waited for it, in
// one step, so a report is either in the result or goes to conv itself.
func (d *durable) install(conv Conversation) (reports []string, note string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.generation++
	d.line = &line{Conversation: conv, prefix: strconv.Itoa(d.generation) + "/", broken: make(chan error, 1), calls: make(map[string]string)}
	reports, d.reports = d.reports, nil
	return reports, d.note
}

func (d *durable) current() *line {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.line
}

func (d *durable) run() {
	defer close(d.done)
	defer close(d.events)
	var closing sync.WaitGroup
	defer closing.Wait()
	defer d.cancel()
	var attempts int
	var since time.Time
	for {
		l := d.current()
		opened := time.Now()
		err := d.relay(l)
		if d.ctx.Err() != nil {
			err = nil // the owner closed it
		}
		if !Lost(err) {
			d.emit(Event{Kind: EventClosed, Err: err})
			_ = l.Close()
			return
		}
		d.mu.Lock()
		d.line = nil
		d.mu.Unlock()
		// A farewell can wait for a peer that is gone. The next connection
		// does not wait for it.
		closing.Go(func() { _ = l.Close() })
		saved := make(chan struct{})
		d.emit(Event{Kind: EventLost, Err: err, Saved: saved})
		select {
		case <-saved:
		case <-time.After(saveLimit):
		case <-d.ctx.Done():
		}
		if since.IsZero() || time.Since(opened) >= reopenStable {
			attempts, since = 0, time.Now()
		}
		if err = d.reopen(&attempts, since, err); err != nil {
			if d.ctx.Err() != nil {
				err = nil
			}
			d.emit(Event{Kind: EventClosed, Err: err})
			return
		}
	}
}

// relay delivers the events of one connection until it ends.
func (d *durable) relay(l *line) error {
	clock := serviceClock{zero: time.Now()}
	check := time.NewTicker(time.Second)
	defer check.Stop()
	for {
		select {
		case <-check.C:
			if clock.late() && (d.slow.IsZero() || time.Since(d.slow) >= behindAgain) {
				d.slow = time.Now()
				return errBehind
			}
		case <-d.ctx.Done():
			return d.ctx.Err()
		case err := <-l.broken:
			return err
		case e, ok := <-l.Events():
			if !ok {
				return nil
			}
			if e.Kind == EventClosed {
				return e.Err
			}
			if e.ItemID != "" {
				e.ItemID = l.prefix + e.ItemID
			}
			if e.Kind == EventCall && e.CallID != "" {
				id := l.prefix + e.CallID
				d.mu.Lock()
				l.calls[id] = e.CallID
				d.mu.Unlock()
				e.CallID = id
			}
			if clock.see(e); e.Kind != EventClock {
				d.emit(e)
			}
		}
	}
}

func (d *durable) reopen(attempts *int, since time.Time, cause error) error {
	for time.Since(since) < reopenLimit {
		*attempts++
		if err := retry.Wait(d.ctx, retry.Jitter(*attempts, reopenBase, reopenMax)); err != nil {
			return err
		}
		conv, err := dial(d.ctx, d.open)
		if err == nil {
			reports, note := d.install(conv)
			d.emit(Event{Kind: EventBack})
			if note != "" {
				_ = d.do(func(l *line) error { return l.Note(note) })
			}
			for _, report := range reports {
				_ = d.Tell(report)
			}
			return nil
		}
		if !Lost(err) {
			return err
		}
		cause = err
	}
	return cause
}

func (d *durable) emit(e Event) {
	select {
	case d.events <- e:
	case <-d.ctx.Done():
	}
}

// check keeps the conversation when only the connection failed. lost means
// that l did not take the message.
func (l *line) check(err error) (lost bool, _ error) {
	if err == nil || !Lost(err) {
		return false, err
	}
	select {
	case l.broken <- err:
	default:
	}
	return true, nil
}

// do sends what only the current connection needs.
func (d *durable) do(send func(*line) error) error {
	l := d.current()
	if l == nil {
		return errOffline
	}
	lost, err := l.check(send(l))
	if lost {
		return errOffline
	}
	return err
}

// Append returns errOffline for sound that nobody hears.
func (d *durable) Append(samples []int16) error {
	return d.do(func(l *line) error { return l.Append(samples) })
}

func (d *durable) Commit() error {
	return online(d.do(func(l *line) error { return l.Commit() }))
}

func (d *durable) Interrupt(played time.Duration) error {
	return online(d.do(func(l *line) error { return l.Interrupt(played) }))
}

func (d *durable) Note(text string) error {
	d.mu.Lock()
	d.note = text
	d.mu.Unlock()
	return online(d.do(func(l *line) error { return l.Note(text) }))
}

// online drops a message that means nothing on the next connection.
func online(err error) error {
	if errors.Is(err, errOffline) {
		return nil
	}
	return err
}

// Tell reaches the current connection or, exactly once, a later one.
func (d *durable) Tell(text string) error {
	for {
		l := d.current()
		if l != nil {
			lost, err := l.check(l.Tell(text))
			if !lost {
				return err
			}
		}
		if d.wait(l, text) {
			return nil
		}
	}
}

// wait keeps text for the next connection. It reports false when that one
// opened since the caller saw l.
func (d *durable) wait(l *line, text string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.line != nil && d.line != l {
		return false
	}
	d.reports = append(d.reports, text)
	return true
}

// Answer returns a result on the connection that asked for it. A hand-off of
// an earlier one has no address any more, so its result becomes a report.
func (d *durable) Answer(callID, output string) error {
	if l, id := d.take(callID); l != nil {
		if lost, err := l.check(l.Answer(id, output)); !lost {
			return err
		}
	}
	return d.Tell(output)
}

func (d *durable) Settle(callID, note string) error {
	l, id := d.take(callID)
	if l == nil {
		return nil // the connection that asked is gone
	}
	_, err := l.check(l.Settle(id, note))
	return err
}

// take returns the open connection that made the call and its own ID of it.
func (d *durable) take(callID string) (*line, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.line == nil {
		return nil, ""
	}
	id, known := d.line.calls[callID]
	if !known {
		return nil, ""
	}
	delete(d.line.calls, callID)
	return d.line, id
}

func (d *durable) answersOnly() bool { return d.silent }

func (d *durable) hearsNotes() bool { return d.prompter }

func (d *durable) Events() <-chan Event { return d.events }

// Close ends the conversation and waits until every connection has closed.
func (d *durable) Close() error {
	d.cancel()
	<-d.done
	return nil
}
