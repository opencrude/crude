package voice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"crude/agent/prompt"

	"github.com/coder/websocket"
)

// wireConv is one connection of a scripted service.
type wireConv struct {
	events chan Event
	fail   error // every send fails with it

	mu   sync.Mutex
	sent []string
	once sync.Once
}

func newWireConv() *wireConv { return &wireConv{events: make(chan Event, 16)} }

func (c *wireConv) send(kind, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail != nil {
		return c.fail
	}
	c.sent = append(c.sent, kind+":"+text)
	return nil
}

func (c *wireConv) log() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sent)
}

func (c *wireConv) Append([]int16) error          { return c.send("audio", "") }
func (c *wireConv) Commit() error                 { return c.send("commit", "") }
func (c *wireConv) Interrupt(time.Duration) error { return c.send("interrupt", "") }
func (c *wireConv) Tell(text string) error        { return c.send("tell", text) }
func (c *wireConv) Note(text string) error        { return c.send("note", text) }
func (c *wireConv) Answer(id, out string) error   { return c.send("answer "+id, out) }
func (c *wireConv) Settle(id, note string) error  { return c.send("settle "+id, note) }
func (c *wireConv) Events() <-chan Event          { return c.events }
func (c *wireConv) Close() error                  { c.once.Do(func() { close(c.events) }); return nil }

var errWire = &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset")}

func await(t *testing.T, conv Conversation, want EventKind) Event {
	t.Helper()
	e, ok := <-conv.Events()
	if !ok || e.Kind != want {
		t.Fatalf("event %+v (open %v), want kind %d", e, ok, want)
	}
	return e
}

// The network breaks while the agent works. The call goes on, the result that
// arrives meanwhile is told once, and the first connection gets nothing more.
func TestDurableConversationOutlivesItsConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, second := newWireConv(), newWireConv()
		saved, dials := false, 0
		conv := Durable(t.Context(), first, func(context.Context) (Conversation, error) {
			if dials++; dials < 4 {
				return nil, errWire
			}
			if !saved {
				t.Error("the new connection does not know the last words")
			}
			return second, nil
		})
		first.events <- Event{Kind: EventCall, CallID: "item-1"}
		call := await(t, conv, EventCall)
		_ = conv.Note("tests run")
		first.events <- Event{Kind: EventClosed, Err: errWire}
		lost := await(t, conv, EventLost)
		if err := conv.Append(make([]int16, 480)); !errors.Is(err, errOffline) {
			t.Fatalf("speech during the gap: %v", err)
		}
		if err := conv.Answer(call.CallID, "The test passes."); err != nil {
			t.Fatal(err)
		}
		if err := conv.Settle(call.CallID, prompt.VoiceSuperseded); err != nil {
			t.Fatal(err)
		}
		if err := conv.Settle(call.CallID, prompt.VoiceReported); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		saved = true
		close(lost.Saved)
		await(t, conv, EventBack)
		synctest.Wait()
		if want := []string{"note:tests run", "tell:" + prompt.VoiceReconnected, "tell:The test passes."}; !slices.Equal(second.log(), want) {
			t.Fatalf("the next connection got %q", second.log())
		}
		if want := []string{"note:tests run"}; !slices.Equal(first.log(), want) {
			t.Fatalf("the broken connection got %q", first.log())
		}
		// The service uses the same ID again. Only the new hand-off gets it.
		second.events <- Event{Kind: EventCall, CallID: "item-1", ItemID: "item-1"}
		again := await(t, conv, EventCall)
		if again.CallID == call.CallID {
			t.Fatal("two hand-offs have one address")
		}
		_ = conv.Answer(call.CallID, "Old result.")
		_ = conv.Answer(again.CallID, "New result.")
		_ = conv.Settle(again.CallID, prompt.VoiceSuperseded)
		if got := second.log()[3:]; !slices.Equal(got, []string{"tell:Old result.", "answer item-1:New result."}) {
			t.Fatalf("results went to %q", got)
		}
		second.events <- Event{Kind: EventHeard, Text: "go on", Final: true}
		if e := await(t, conv, EventHeard); e.Text != "go on" {
			t.Fatalf("heard %+v", e)
		}
		_ = conv.Close()
		for e := range conv.Events() {
			if e.Kind != EventClosed || e.Err != nil {
				t.Fatalf("closing the call reported %+v", e)
			}
		}
	})
}

func TestDurableReplacesAConnectionThatCannotSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, second := newWireConv(), newWireConv()
		first.fail = errWire
		conv := Durable(t.Context(), first, func(context.Context) (Conversation, error) { return second, nil })
		defer conv.Close()
		if err := conv.Tell("The build is ready."); err != nil {
			t.Fatal(err)
		}
		close(await(t, conv, EventLost).Saved)
		await(t, conv, EventBack)
		synctest.Wait()
		if !slices.Contains(second.log(), "tell:The build is ready.") {
			t.Fatalf("the report was lost: %q", second.log())
		}
	})
}

// Results arrive at any moment of a loss. Each is told exactly once.
func TestDurableTellsEachReportOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lines := []*wireConv{newWireConv()}
		var mu sync.Mutex
		conv := Durable(t.Context(), lines[0], func(context.Context) (Conversation, error) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, newWireConv())
			return lines[len(lines)-1], nil
		})
		go func() {
			for e := range conv.Events() {
				if e.Saved != nil {
					close(e.Saved)
				}
			}
		}()
		var tellers sync.WaitGroup
		for i := range 400 {
			tellers.Go(func() {
				time.Sleep(time.Duration(i) * 5 * time.Millisecond)
				if err := conv.Tell(fmt.Sprintf("report %d", i)); err != nil {
					t.Error(err)
				}
			})
		}
		for range 4 {
			time.Sleep(400 * time.Millisecond)
			mu.Lock()
			last := lines[len(lines)-1]
			mu.Unlock()
			last.mu.Lock()
			last.fail = errWire
			last.mu.Unlock()
		}
		tellers.Wait()
		time.Sleep(time.Minute)
		_ = conv.Close()
		told := make(map[string]int)
		for _, l := range lines {
			for _, sent := range l.log() {
				if strings.HasPrefix(sent, "tell:report") {
					told[sent]++
				}
			}
		}
		for i := range 400 {
			if n := told[fmt.Sprintf("tell:report %d", i)]; n != 1 {
				t.Errorf("report %d was told %d times", i, n)
			}
		}
	})
}

// Close leaves no connection behind, also one that opens at that moment.
func TestDurableCloseJoinsEveryConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, late := newWireConv(), newWireConv()
		conv := Durable(t.Context(), first, func(ctx context.Context) (Conversation, error) {
			<-ctx.Done()
			time.Sleep(time.Second) // the handshake wins against the hang-up
			return late, nil
		})
		first.events <- Event{Kind: EventClosed, Err: errWire}
		close(await(t, conv, EventLost).Saved)
		time.Sleep(10 * time.Second)
		_ = conv.Close()
		for name, c := range map[string]*wireConv{"lost": first, "late": late} {
			select {
			case _, open := <-c.events:
				if open {
					t.Errorf("the %s connection is open", name)
				}
			default:
				t.Errorf("the %s connection is open", name)
			}
		}
	})
}

func TestDurableGivesUp(t *testing.T) {
	for _, test := range []struct {
		name   string
		cause  error // ends the first connection
		redial error
		least  time.Duration
		most   time.Duration
		text   string
	}{
		{"network stays down", errWire, errWire, reopenLimit, reopenLimit + 10*time.Second, "Check the network"},
		{"account refused", errWire, &StatusError{Status: 401}, 0, 10 * time.Second, "refused the voice request"},
		{"person closed it", nil, nil, 0, time.Second, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := newWireConv()
				start := time.Now()
				conv := Durable(t.Context(), first, func(context.Context) (Conversation, error) { return nil, test.redial })
				first.events <- Event{Kind: EventClosed, Err: test.cause}
				if test.cause != nil {
					close(await(t, conv, EventLost).Saved)
				}
				e := await(t, conv, EventClosed)
				if took := time.Since(start); took < test.least || took > test.most {
					t.Fatalf("ended after %v", took)
				}
				if test.text != "" && !strings.Contains(PublicError(e.Err), test.text) {
					t.Fatalf("the person reads %q", PublicError(e.Err))
				}
			})
		})
	}
}

// A service that takes the call and drops it at once must not be dialed forever.
func TestDurableStopsAFlappingConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := func() Conversation {
			c := newWireConv()
			c.events <- Event{Kind: EventClosed, Err: errWire}
			return c
		}
		dials, start := 0, time.Now()
		conv := Durable(t.Context(), broken(), func(context.Context) (Conversation, error) { dials++; return broken(), nil })
		for e := range conv.Events() {
			if e.Saved != nil {
				close(e.Saved)
			}
		}
		if took := time.Since(start); took > reopenLimit+10*time.Second || dials > 60 {
			t.Fatalf("%d dials in %v", dials, took)
		}
	})
}

type pinger struct {
	answers int // how many pings get an answer
	closed  bool
}

func (p *pinger) Ping(ctx context.Context) error {
	if p.answers--; p.answers >= 0 {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}
func (p *pinger) CloseNow() error { p.closed = true; return nil }

func TestHeartbeatFindsASilentLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start, p := time.Now(), &pinger{answers: 2}
		beat(p, nil)
		if took := time.Since(start); !p.closed || took > 3*beatEvery+beatLimit {
			t.Fatalf("closed %v after %v", p.closed, took)
		}
		if p := (&pinger{}); true {
			beat(p, nil)
			if p.closed {
				t.Fatal("a service that ignores pings lost its call")
			}
		}
	})
}

// The core joins its voice activity before acknowledging shell detach.
// A speech service that never replies to a WebSocket close must not own
// the core session's one-second local drain budget.
func TestDurableHangupDoesNotWaitForService(t *testing.T) {
	for _, account := range []string{"openai", "google"} {
		t.Run(account, func(t *testing.T) {
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				socket, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = socket.CloseNow() }()
				if _, _, err = socket.Read(r.Context()); err != nil {
					return
				}
				if account == "google" {
					serverSend(r.Context(), socket, map[string]any{"setupComplete": map[string]any{}})
				}
				<-release
			}))
			defer server.Close()
			defer close(release)
			c := client(t, account, server.URL, Realtime)
			c.service.Path = strings.Replace(server.URL, "http", "ws", 1) + "/live"
			conv, err := c.Converse(t.Context(), ConversationConfig{})
			if err != nil {
				t.Fatal(err)
			}
			call := Durable(t.Context(), conv, func(context.Context) (Conversation, error) {
				t.Error("reopened a cancelled call")
				return nil, context.Canceled
			})
			start := time.Now()
			if err := call.Close(); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(start); took >= time.Second {
				t.Fatalf("a stalled voice provider held shell cleanup for %s", took)
			}
		})
	}
}

// The reason of a lost media path must reach the owner, not a silent end.
func TestLostMediaPathNamesTheNetwork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		_, _, _ = conn.Read(r.Context())
	}))
	defer server.Close()
	c := client(t, "openai", server.URL, Realtime)
	conn, _, err := websocket.Dial(t.Context(), server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := c.newRealtime(conn)
	go r.read(conn)
	start := time.Now()
	r.lose(errNoPath)
	e := await(t, r, EventClosed)
	if !errors.Is(e.Err, errNoPath) || !Lost(e.Err) || !strings.Contains(PublicError(e.Err), "Check the network") {
		t.Fatalf("closed with %v: %q", e.Err, PublicError(e.Err))
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the loss showed after %v", took)
	}
	_ = r.Close()
}

func TestLostNeedsNoProofOfTheNetwork(t *testing.T) {
	for _, test := range []struct {
		err  error
		lost bool
	}{
		{errWire, true}, {io.ErrUnexpectedEOF, true}, {context.DeadlineExceeded, true}, {errors.New("new kind of break"), true},
		{websocket.CloseError{Code: websocket.StatusGoingAway}, true}, {&StatusError{Status: 503}, true},
		{&StatusError{Status: 401}, false}, {&StatusError{Status: 429}, false}, {errMediaProxy, false}, {PlainError("x"), false},
		{websocket.CloseError{Code: websocket.StatusPolicyViolation}, false}, {context.Canceled, false}, {nil, false},
	} {
		if Lost(test.err) != test.lost {
			t.Errorf("Lost(%v) = %v", test.err, !test.lost)
		}
	}
}
