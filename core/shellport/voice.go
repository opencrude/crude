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
}
