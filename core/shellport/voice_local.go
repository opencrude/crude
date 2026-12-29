package shellport

import (
	"context"
	"io"
	"sync"

	"crude/agent/voice"
	"crude/types/voicelink"
)

// OpenVoice runs a voice activity in process. The core side and tests use
// it; the caller owns the workspace's goroutine for the plan.
func (l *local) OpenVoice(ctx context.Context, start voicelink.Start) (voicelink.Link, error) {
	plan, err := l.ws.PlanVoice(start)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	activity, err := plan.Open(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	link := &localVoice{ctx: ctx, up: make(chan voicelink.Up, 100), down: make(chan voicelink.Down, 100), cancel: cancel}
	ready := activity.Ready
	link.down <- voicelink.Down{Ready: &ready}
	go func() {
		defer close(link.down)
		defer activity.Close()
		defer cancel() // a runner that ended reads no more: free Send
		err := activity.Run(ctx, link.up, func(m voicelink.Down) error {
			select {
			case link.down <- m:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err != nil && ctx.Err() == nil {
			select {
			case link.down <- voicelink.Down{Fault: voice.PublicError(err)}:
			case <-ctx.Done():
			}
		}
	}()
	return link, nil
}

// ReadVoiceAnswer reads a spoken answer in process.
func (l *local) ReadVoiceAnswer(ctx context.Context, q voicelink.Question) (voicelink.Answer, error) {
	reader, err := l.ws.PrepareVoiceAnswer()
	if err != nil {
		return voicelink.Answer{}, err
	}
	return reader.Read(ctx, q)
}

// VoiceModels lists the voice models of an account in process.
func (l *local) VoiceModels(ctx context.Context, accountID, kind string) ([]voicelink.Model, error) {
	list, err := l.ws.PrepareVoiceModels(accountID, kind)
	if err != nil {
		return nil, err
	}
	return list(ctx)
}

type localVoice struct {
	ctx    context.Context
	mu     sync.Mutex
	closed bool
	up     chan voicelink.Up
	down   chan voicelink.Down
	cancel context.CancelFunc
}

func (v *localVoice) Send(m voicelink.Up) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return io.ErrClosedPipe
	}
	select {
	case v.up <- m:
		return nil
	case <-v.ctx.Done():
		return io.ErrClosedPipe
	}
}

func (v *localVoice) Recv() (voicelink.Down, error) {
	m, ok := <-v.down
	if !ok {
		return voicelink.Down{}, io.EOF
	}
	if m.Fault != "" {
		return m, errorText(m.Fault)
	}
	return m, nil
}

func (v *localVoice) Close() error {
	v.cancel() // unblock a full Send before joining its mutex
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.closed {
		v.closed = true
		close(v.up)
	}
	return nil
}

type errorText string

func (e errorText) Error() string { return string(e) }
