package coreclient

import (
	"context"
	"sync"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/types/usertext"
	"crude/types/voicelink"
)

// VoiceStream is one live voice activity on the core. It is not resumed: a
// lost carrier ends the activity, and the shell starts a new one.
type VoiceStream struct {
	s      corewire.Stream
	reader *corewire.Reader
	sendMu sync.Mutex
	stop   func() bool
	once   sync.Once
}

var _ voicelink.Link = (*VoiceStream)(nil)

// OpenVoice starts a voice activity in a workspace. Audio travels in the
// input class, ahead of bulk and interactive traffic and uncompressed.
func (c *Client) OpenVoice(ctx context.Context, workspaceID string, start voicelink.Start) (*VoiceStream, error) {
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
	if err := sendValues(s, &coreprotocol.Open{Kind: coreprotocol.StreamLive, ID: randomID(), WorkspaceID: workspaceID, Topic: coreprotocol.TopicVoice}, &start); err != nil {
		_ = s.Close()
		return nil, err
	}
	v := &VoiceStream{s: s, reader: corewire.NewReader(s, corewire.MaxMessage)}
	v.stop = context.AfterFunc(c.lifetime, func() { _ = s.Close() })
	return v, nil
}

// Send sends one message to the activity.
func (v *VoiceStream) Send(m voicelink.Up) error {
	v.sendMu.Lock()
	defer v.sendMu.Unlock()
	return sendValues(v.s, &m)
}

// Recv returns the activity's next message. It returns io.EOF when the core
// ended the activity without a fault.
func (v *VoiceStream) Recv() (voicelink.Down, error) {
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
	return m, nil
}

// Close ends the activity.
func (v *VoiceStream) Close() error {
	v.once.Do(func() {
		v.stop()
		// Abort pending writes before acquiring any writer lock. The server
		// treats a lost voice stream as cancellation, not a half close.
		_ = v.s.Close()
	})
	return nil
}
