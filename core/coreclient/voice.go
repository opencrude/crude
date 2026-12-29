package coreclient

import (
	"context"
	"sync"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/callstream"
	"crude/types/usertext"
	"crude/types/voicelink"
)

// VoiceStream holds one attachment to a voice activity. Only a browser
// conversation has a delivery window across carrier changes.
type VoiceStream struct {
	client    *Client
	workspace string
	id        string
	window    *callstream.Window[voicelink.Up]
	opened    time.Time
	writer    context.CancelFunc
	written   chan struct{}
	closed    bool
	carrier   corewire.Conn
	s         corewire.Stream
	reader    *corewire.Reader
	sendMu    sync.Mutex
	stop      func() bool
	once      sync.Once
	endOnce   sync.Once
}

var _ voicelink.Link = (*VoiceStream)(nil)

// OpenVoice starts a voice activity in a workspace. Audio travels in the
// input class, ahead of bulk and interactive traffic and uncompressed.
func (c *Client) OpenVoice(ctx context.Context, workspaceID string, start voicelink.Start) (*VoiceStream, error) {
	return c.openVoice(ctx, workspaceID, &start, randomID(), nil)
}

func (c *Client) openVoice(ctx context.Context, workspaceID string, start *voicelink.Start, id string, window *callstream.Window[voicelink.Up]) (*VoiceStream, error) {
	conn, err := c.current(ctx)
	if err != nil {
		return nil, err
	}
	s, err := conn.OpenStream(ctx, corewire.ClassInput)
	if err != nil {
		return nil, err
	}
	// Interrupt a blocked opening write if Stop beats the handshake.
	stopOpening := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stopOpening()
	open := coreprotocol.Open{Kind: coreprotocol.StreamLive, ID: id, WorkspaceID: workspaceID, Topic: coreprotocol.TopicVoice}
	if window != nil {
		open.Key, open.Since = callstream.Return, window.Accepted()
	} else if start.Activity == voicelink.ActivityConverse && conn.Carrier() == corewire.CarrierWeb {
		open.Key = callstream.Start
		window = callstream.New[voicelink.Up]()
	}
	if start == nil {
		err = sendValues(s, &open)
	} else {
		err = sendValues(s, &open, start)
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	v := &VoiceStream{client: c, workspace: workspaceID, id: id, window: window, carrier: conn, s: s, reader: corewire.NewReader(s, corewire.MaxMessage)}
	v.stop = context.AfterFunc(c.lifetime, func() { _ = s.Close() })
	return v, nil
}

// CarrierLost distinguishes a dropped carrier from a normally ended call
// or a refusal of this stream. A provider failure is not a carrier loss.
func (v *VoiceStream) CarrierLost() bool {
	if v.window == nil {
		return false
	}
	select {
	case <-v.carrier.Done():
		return true
	default:
		return false
	}
}

// Stalled reports a microphone whose previous sound has not reached the
// core. A responsive carrier can clear the backlog without reconnecting.
func (v *VoiceStream) Stalled() bool {
	if v.window == nil {
		return false
	}
	v.sendMu.Lock()
	opened := v.opened
	v.sendMu.Unlock()
	return !opened.IsZero() && time.Since(opened) >= 3*time.Second && v.window.Stalled(3*time.Second)
}

// Reopen waits for the client's existing session resume. It never dials a
// different workspace. Only the original call ID and the last receipt cross
// the new stream; the core cannot create a provider from a return.
func (v *VoiceStream) Reopen(ctx context.Context) (voicelink.Link, error) {
	if !v.CarrierLost() {
		return nil, callstream.ErrOrder
	}
	v.detach()
	return v.client.openVoice(ctx, v.workspace, nil, v.id, v.window)
}

// Send sends one message to the activity.
func (v *VoiceStream) Send(m voicelink.Up) error {
	v.sendMu.Lock()
	defer v.sendMu.Unlock()
	if v.window != nil {
		return v.window.Queue(m, m.Msgsize(), len(m.Audio))
	}
	return sendValues(v.s, &m)
}

// The writer belongs to the carrier. A second Ready restarts delivery from
// the core's position, not from the last successful socket write.
func (v *VoiceStream) startWriter(through uint64) error {
	v.sendMu.Lock()
	defer v.sendMu.Unlock()
	if v.closed || v.writer != nil {
		return callstream.ErrOrder
	}
	ctx, cancel := context.WithCancel(v.client.lifetime)
	v.opened = time.Now()
	v.writer = cancel
	v.written = make(chan struct{})
	go func() {
		defer close(v.written)
		err := v.window.Write(ctx, through, func(m voicelink.Up, h voicelink.Delivery) error { m.Delivery = h; return sendValues(v.s, &m) })
		if err != nil && ctx.Err() == nil {
			_ = v.s.Close()
		}
	}()
	return nil
}

// Recv returns the activity's next message. It returns io.EOF when the core
// ended the activity without a fault.
func (v *VoiceStream) Recv() (voicelink.Down, error) {
	for {
		body, err := v.reader.Next()
		if err != nil {
			return voicelink.Down{}, err
		}
		var m voicelink.Down
		if err := coreprotocol.Decode(body, &m); err != nil {
			return voicelink.Down{}, err
		}
		if m.Fault != "" {
			return m, usertext.InputError(m.Fault)
		}
		if v.window == nil {
			return m, nil
		}
		if m.Ready != nil {
			return m, v.startWriter(m.Delivery.Through)
		}
		ok, err := v.window.Receive(m.Delivery, func(delay time.Duration) error {
			if m.Call != nil {
				m.Call.Ago += delay
			}
			if m.Aside != "" {
				m.AsideAgo += delay
			}
			return nil
		})
		if err != nil {
			return voicelink.Down{}, err
		}
		if !ok {
			continue
		}
		return m, nil
	}
}

// Close ends the activity. The reset of a stream does not tell the core if the
// person hung up or the network failed, so a conversation says it. On a dead
// carrier the hangup goes out on the return, never the microphone backlog or
// another Start.
func (v *VoiceStream) Close() error {
	v.detach()
	v.endOnce.Do(func() {
		if v.window == nil || v.client.admitStream() != nil {
			return
		}
		go v.client.endVoice(v.workspace, v.id)
	})
	return nil
}

func (c *Client) endVoice(workspace, id string) {
	defer c.wg.Done()
	ctx, cancel := context.WithTimeout(c.lifetime, callstream.Limit)
	defer cancel()
	open := coreprotocol.Open{Kind: coreprotocol.StreamLive, Topic: coreprotocol.TopicVoice, WorkspaceID: workspace, ID: id, Key: callstream.End}
	for ctx.Err() == nil {
		conn, err := c.current(ctx)
		if err != nil {
			return
		}
		s, err := conn.OpenStream(ctx, corewire.ClassInput)
		if err == nil {
			stop := context.AfterFunc(ctx, func() { _ = s.Close() })
			if sendValues(s, &open) == nil && s.CloseWrite() == nil {
				_, _ = corewire.NewReader(s, 1).Next()
			}
			stop()
			_ = s.Close()
		}
		select {
		case <-conn.Done():
		default:
			return
		}
	}
}

func (v *VoiceStream) detach() {
	v.once.Do(func() {
		v.stop()
		_ = v.s.Close() // interrupt pending writes before acquiring the writer lock
		v.sendMu.Lock()
		v.closed = true
		stop, done := v.writer, v.written
		v.sendMu.Unlock()
		if stop != nil {
			stop()
			<-done
		}
	})
}
