// Package voicelink is the message contract of a voice stream between a shell,
// which owns the microphone and speakers, and its core, which owns the
// accounts and the voice services. Audio is mono 16-bit little-endian PCM at
// audio.LinkRate in both directions.
package voicelink

import (
	"time"

	"crude/types/setting"
)

// The activities a voice stream runs.
const (
	// ActivitySpeak reads text aloud. The shell sends text as it arrives
	// (Up.Text) and Up.Flush when no more follows.
	ActivitySpeak = "speak"
	// ActivityTranscribe turns the person's speech into text: dictation.
	ActivityTranscribe = "transcribe"
	// ActivityConverse holds a spoken conversation with an agent. The core
	// runs a live audio connection or separate listening and speech
	// services for the same agent. Ready says which.
	ActivityConverse = "converse"
	// ActivityListen hears the microphone for an agent: it writes down what
	// is said, saves the sound, or both. Up.Flush ends it.
	ActivityListen = "listen"
	// ActivityPlay plays an audio file of the project.
	ActivityPlay = "play"
)

// The engines of a conversation.
const (
	EngineRealtime = "realtime"
	EngineRelay    = "relay"
)

// The states a voice stream reports.
const (
	StateListening    = "listening"    // waiting for the person to speak
	StateHearing      = "hearing"      // the person is speaking
	StateTranscribing = "transcribing" // turning a finished turn into text
	StateThinking     = "thinking"     // the agent or model is working
	StateSpeaking     = "speaking"     // reply audio is arriving
	StateReconnecting = "reconnecting" // the connection broke and opens again
	StateLeaving      = "leaving"      // the person said goodbye, and the call ends
)

// Start is the first message a shell sends on a voice stream.
type Start struct {
	Activity string `json:"activity"`
	// Engine overrides the conversation engine only for this call.
	Engine string `json:"engine,omitempty"`
	// AgentID is the agent the person talks to. Automatic voice choices
	// prefer its account.
	AgentID string `json:"agent_id,omitempty"`
	// Route overrides Settings > Voice for this activity (for example, a
	// speech request that names a voice). Empty fields follow Settings.
	Route setting.VoiceRoute `json:"route,omitzero"`
	// PushToTalk means the shell ends each turn (Up.Commit or Up.Flush).
	// Otherwise the core detects turns and the person can interrupt.
	PushToTalk bool `json:"push_to_talk,omitempty"`
	// Path is the absolute path of the file that play reads and listen saves.
	Path string `json:"path,omitempty"`
	// Transcribe writes down what listen hears.
	Transcribe bool `json:"transcribe,omitempty"`
	// PauseMS is the silence that ends a turn; zero is the usual timing.
	PauseMS int `json:"pause_ms,omitempty"`
	// Prompt lists names and terms that may occur, for transcription.
	Prompt string `json:"prompt,omitempty"`
	// History is the recent text of the conversation, oldest first.
	History []Line `json:"history,omitempty"`
}

// Line is one earlier turn of the conversation.
type Line struct {
	Assistant bool   `json:"assistant,omitempty"`
	Text      string `json:"text"`
}

// Delivery labels an ordered message in a browser conversation. Sequence
// zero carries a cumulative acknowledgment or the initial Ready message.
type Delivery struct {
	Sequence uint64 `json:"sequence,omitempty"`
	Through  uint64 `json:"through,omitempty"`
	// Elapsed is measured on the sender's clock from the start of this call.
	Elapsed time.Duration `json:"elapsed,omitempty"`
}

// Up is a shell message after Start.
type Up struct {
	Delivery Delivery `json:"delivery,omitzero"`
	// Audio is microphone audio.
	Audio []byte `json:"audio,omitempty"`
	// Age is how long the first microphone sample waited for the browser
	// connection. Only restored audio has an age.
	Age time.Duration `json:"age,omitempty"`
	// WordsLost means the device lost part of a turn during a long gap.
	WordsLost bool `json:"words_lost,omitempty"`
	// Text is new speech, including a live opening or a question. Unlike
	// Output, it is not playback of an answer already in chat.
	Text string `json:"text,omitempty"`
	// Flush ends the text to speak, or ends the person's turn now
	// (transcribe).
	Flush bool `json:"flush,omitempty"`
	// Cancel stops speech now and drops text not yet spoken. In a
	// conversation it interrupts the reply; PlayedMS is how much of the
	// reply the person heard.
	Cancel   bool  `json:"cancel,omitempty"`
	PlayedMS int64 `json:"played_ms,omitempty"`
	// Hush comes with Cancel when the person asked for silence. What still
	// waits to be said then stays in the chat.
	Hush bool `json:"hush,omitempty"`
	// Commit ends the person's turn with push to talk.
	Commit bool `json:"commit,omitempty"`
	// CallID and Output answer a Down.Call with the agent's reply. Output
	// without CallID is the reply to a request from before this call.
	CallID string `json:"call_id,omitempty"`
	Output string `json:"output,omitempty"`
	// Interim is a whole message that the agent wrote while its work goes on.
	// It answers no Down.Call, so the return address stays open.
	Interim string `json:"interim,omitempty"`
	// Earlier marks an Interim from before the agent had the person's last
	// words. Its plans can be out of date.
	Earlier bool `json:"earlier,omitempty"`
	// Passing marks an Interim that means something only now. When the person
	// speaks on before they hear it, nobody says it.
	Passing bool `json:"passing,omitempty"`
	// Agent are words that the live model answers by itself, although they need
	// the agent. They become a Down.Call, as if the model had handed them over.
	// Interim then says that the agent looks into them.
	Agent string `json:"agent,omitempty"`
	// Typed is what the person wrote in the chat during the call. The live
	// speech model must know it, but the agent answers it.
	Typed string `json:"typed,omitempty"`
	// Admitted acknowledges the exact hand-off once its prompt has a receipt.
	Admitted string `json:"admitted,omitempty"`
	// Declined returns the exact hand-off: the agent has nothing to do with the
	// words, and the voice answers them itself.
	Declined string `json:"declined,omitempty"`
	// Tell gives the live speech model a message to speak about (agent
	// progress or a question the agent asks).
	Tell string `json:"tell,omitempty"`
}

// Down is a core message on a voice stream.
type Down struct {
	Delivery Delivery `json:"delivery,omitzero"`
	// Ready is the first message: what runs the activity.
	Ready *Ready `json:"ready,omitempty"`
	// Audio is speech to play.
	Audio []byte `json:"audio,omitempty"`
	State string `json:"state,omitempty"`
	// Heard is a transcript of the person; Said of the speech model.
	Heard *Text `json:"heard,omitempty"`
	Said  *Text `json:"said,omitempty"`
	// Call asks the shell to hand a request to the agent and answer with
	// Up.CallID and Up.Output.
	Call *Call `json:"call,omitempty"`
	// Aside is what the person said and the speech model starts to answer by
	// itself. It asks for no work, but it can stop work. A Call can follow.
	Aside string `json:"aside,omitempty"`
	// AsideAgo carries the same capture age as Call.Ago for a direct reply.
	AsideAgo time.Duration `json:"aside_ago,omitempty"`
	// Saved is the file that listen wrote.
	Saved *Saved `json:"saved,omitempty"`
	// Spoken means all text up to the last Flush was spoken.
	Spoken bool `json:"spoken,omitempty"`
	// Interrupted means the person started to speak: stop playback now.
	Interrupted bool `json:"interrupted,omitempty"`
	// Notice is a problem the activity survives, in words for the person.
	Notice string `json:"notice,omitempty"`
	// Fault ends the stream, in words for the person.
	Fault string `json:"fault,omitempty"`
}

// Model is a voice model that an account serves, with the voices it can use.
type Model struct {
	ID     string   `json:"id"`
	Name   string   `json:"name,omitempty"`
	Voices []string `json:"voices,omitempty"`
}

// Ready names the engine, account, model and voice of an activity.
type Ready struct {
	Engine  string `json:"engine,omitempty"`
	Account string `json:"account"`
	Model   string `json:"model,omitempty"`
	Voice   string `json:"voice,omitempty"`
	// Speaks is false when a relay conversation has no account that can
	// speak: replies are shown, not spoken.
	Speaks bool `json:"speaks,omitempty"`
	// Listener names the account that transcribes in a relay conversation.
	Listener string `json:"listener,omitempty"`
}

// Saved is a recording that was written to a file.
type Saved struct {
	Path    string  `json:"path"`
	Seconds float64 `json:"seconds"`
	Bytes   int     `json:"bytes"`
	// Peak is the level of the loudest part in dBFS. A silent microphone
	// stays below -70.
	Peak float64 `json:"peak_dbfs"`
}

// Text is a transcript piece. Final marks the last version of an item;
// Replace means Text replaces what came before for the same item.
type Text struct {
	Text    string `json:"text"`
	Final   bool   `json:"final,omitempty"`
	Replace bool   `json:"replace,omitempty"`
	ItemID  string `json:"item_id,omitempty"`
}

// Call is a completed spoken request. CallID correlates live replies; a
// relay streams reply text instead and leaves it empty.
type Call struct {
	// Ago is the age of speech restored after a connection loss. Live speech has zero age.
	Ago     time.Duration `json:"ago,omitempty"`
	CallID  string        `json:"call_id"`
	Request string        `json:"request"`
	// History contains the conversation before Request, not model instructions.
	History []Line `json:"history,omitempty"`
	// Voice is a session reference to the caller's audio, never the reply.
	Voice string `json:"voice,omitempty"`
	// Aside means that Down.Aside brought the words of Request before.
	Aside bool `json:"aside,omitempty"`
}

// Link is the shell's end of a voice stream. Send and Recv may run on
// different goroutines; Close ends the activity and unblocks Recv.
type Link interface {
	Send(Up) error
	Recv() (Down, error)
	Close() error
}
