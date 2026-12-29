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

// VoiceModels asks the core for the voice models of an account.
func (w *Workspace) VoiceModels(ctx context.Context, accountID, kind string) ([]voicelink.Model, error) {
	var out coreprotocol.VoiceModelsResult
	err := w.callCancellable(ctx, coreprotocol.VoiceModels, &coreprotocol.VoiceModelsRequest{AccountID: accountID, Kind: kind}, &out)
	return out.Models, err
}

// OpenVoice starts a voice activity on the core.
func (w *Workspace) OpenVoice(ctx context.Context, start voicelink.Start) (voicelink.Link, error) {
	client, id := w.conn()
	if client == nil {
		return nil, errors.New("not connected to Crude's core")
	}
	return client.OpenVoice(ctx, id, start)
}
