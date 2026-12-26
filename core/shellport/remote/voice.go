package remote

import (
	"context"
	"errors"

	"crude/types/voicelink"
)

// OpenVoice starts a voice activity on the core.
func (w *Workspace) OpenVoice(ctx context.Context, start voicelink.Start) (voicelink.Link, error) {
	client, id := w.conn()
	if client == nil {
		return nil, errors.New("not connected to Crude's core")
	}
	return client.OpenVoice(ctx, id, start)
}
