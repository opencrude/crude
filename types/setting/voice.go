package setting

// Voice is how Crude listens and speaks. It is application-owned: a voice,
// a microphone habit and a spoken language belong to the person, not to a
// project, so a workspace cannot override it. Every field is an explicit
// choice; an empty field is Automatic and follows the connected accounts
// live (see the voice reference).
type Voice struct {
	// Conversation is the live speech model of a spoken conversation.
	Conversation VoiceRoute `json:"conversation,omitzero"`
	// Speech reads replies aloud and makes audio files.
	Speech VoiceRoute `json:"speech,omitzero"`
	// Transcription turns the person's speech into prompts and dictation.
	Transcription VoiceRoute `json:"transcription,omitzero"`
	// Engine is how a conversation runs: VoiceEngineRealtime (a live speech
	// model that hands work to the agent), VoiceEngineRelay (transcription
	// and speech around the agent's own model), or empty for Automatic.
	Engine string `json:"engine,omitempty"`
	// Turns is how the person takes turns: VoiceTurnsHandsFree (Crude hears
	// when they start and stop, and they can interrupt), VoiceTurnsPushToTalk,
	// or empty for Automatic (hands-free).
	Turns string `json:"turns,omitempty"`
	// ReadReplies reads agent replies aloud when no conversation runs.
	// nil is off.
	ReadReplies *bool `json:"read_replies,omitempty"`
	// Language is the ISO 639-1 language the person speaks; empty detects it.
	Language string `json:"language,omitempty"`
}

// VoiceRoute is the account, model, voice and speaking style of one voice
// job. Empty fields are Automatic. The account ID names an account; voice
// settings never hold credentials or endpoints.
type VoiceRoute struct {
	AccountID string `json:"account_id,omitempty"`
	Model     string `json:"model,omitempty"`
	// Voice is the provider's voice ID.
	Voice string `json:"voice,omitempty"`
	// Style is a spoken-style direction ("calm and slow") or one of the
	// service's named styles.
	Style string `json:"style,omitempty"`
	// Speed is the speaking rate, 1 for normal; zero is the service default.
	Speed float64 `json:"speed,omitempty"`
}

// The explicit choices of Voice.Engine.
const (
	VoiceEngineRealtime = "realtime"
	VoiceEngineRelay    = "relay"
)

// The explicit choices of Voice.Turns.
const (
	VoiceTurnsHandsFree  = "hands-free"
	VoiceTurnsPushToTalk = "push-to-talk"
)

// ReadsReplies reports whether replies are read aloud outside a conversation.
func (v Voice) ReadsReplies() bool { return v.ReadReplies != nil && *v.ReadReplies }

// PushToTalk reports whether the person ends each turn themselves.
func (v Voice) PushToTalk() bool { return v.Turns == VoiceTurnsPushToTalk }

// CloneVoice detaches the pointer fields.
func CloneVoice(v Voice) Voice {
	if v.ReadReplies != nil {
		read := *v.ReadReplies
		v.ReadReplies = &read
	}
	return v
}
