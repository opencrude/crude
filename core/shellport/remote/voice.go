package remote

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/types/voicelink"
)

// ReadVoiceAnswer asks the core what a spoken answer means.
func (w *Workspace) ReadVoiceAnswer(ctx context.Context, q voicelink.Question) (voicelink.Answer, error) {
	var out coreprotocol.VoiceAnswerResult
	err := w.callCancellable(ctx, coreprotocol.VoiceAnswer, &coreprotocol.VoiceAnswerRequest{Question: q}, &out)
	return out.Answer, err
}

// OpenVoice starts a voice activity on the core.
func (w *Workspace) OpenVoice(ctx context.Context, start voicelink.Start) (voicelink.Link, error) {
	client, id := w.conn()
	if client == nil {
		return nil, errors.New("not connected to Crude's core")
	}
	return client.OpenVoice(ctx, id, start)
}
