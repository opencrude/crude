package coreprotocol

// TopicVoice names a live voice stream (StreamLive). The first message is
// Open followed by a voicelink.Start; the core then sends voicelink.Down
// values and the shell sends voicelink.Up values until either side closes.
// See docs/reference/voice.md.
const TopicVoice = "voice"
