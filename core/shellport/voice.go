package shellport

import (
	"context"

	"crude/types/voicelink"
)

// VoiceHost starts voice activities: read aloud, dictation and spoken
// conversations. The core owns the accounts and voice services; the shell
// owns the microphone and speakers and exchanges audio over the link.
type VoiceHost interface {
	OpenVoice(ctx context.Context, start voicelink.Start) (voicelink.Link, error)
	// ReadVoiceAnswer returns what the person's words mean for a request that
	// waits for them. It makes a model request and runs off the UI goroutine.
	ReadVoiceAnswer(ctx context.Context, q voicelink.Question) (voicelink.Answer, error)
	// VoiceModels asks an account for its models of one voice job. It makes a
	// network request and runs off the UI goroutine.
	VoiceModels(ctx context.Context, accountID, kind string) ([]voicelink.Model, error)
}
