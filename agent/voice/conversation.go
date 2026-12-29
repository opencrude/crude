package voice

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"crude/agent/prompt"
)

// ConversationConfig starts a live spoken conversation with a speech model.
type ConversationConfig struct {
	Model        string
	Voice        string
	Instructions string
	// Background is what the agent knows apart from the conversation: its
	// system prompt and then the project guidance.
	Background []string
	// Speed is the speaking rate, 1 for normal; zero leaves it to the model.
	Speed float64
	// Language is an ISO 639-1 hint for transcribing the person.
	Language string
	// Tools are functions the speech model may call. Crude gives it one: the
	// hand-off to the agent that does the work.
	Tools []Tool
	// Manual means the client ends each of the person's turns (push to
	// talk). Otherwise the service detects turns and the person can
	// interrupt the model by speaking.
	Manual bool
	// History is earlier conversation text that the model should know.
	History []Line
}

// Line is one earlier turn of text conversation.
type Line struct {
	Assistant bool
	Text      string
}

// Tool is a function a speech model may call.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// Conversation is a live spoken conversation. Audio is mono PCM at
// audio.LinkRate in both directions. Methods may be called from any
// goroutine; Events delivers in order until it closes.
type Conversation interface {
	// Append sends the person's audio.
	Append(samples []int16) error
	// Commit ends the person's turn and asks for a reply (manual turns).
	Commit() error
	// Interrupt stops the current reply. played is how much of the reply's
	// audio the person heard, so the model forgets the rest.
	Interrupt(played time.Duration) error
	// Tell adds a message for the model and asks it to reply (an agent
	// report). Note adds one without asking for a reply.
	Tell(text string) error
	Note(text string) error
	// Answer returns a function call's result and asks the model to go on.
	Answer(callID, output string) error
	// Settle closes a call that needs no spoken result. The model only knows
	// note. Spoken, it would answer the note and make the same call again.
	Settle(callID, note string) error
	// Events delivers what happens in the conversation. It closes after
	// EventClosed.
	Events() <-chan Event
	// Close ends the conversation.
	Close() error
}

// hearsNotes reports that the model of c takes a note while it speaks, and can
// end its sentence accordingly.
func hearsNotes(c Conversation) bool {
	s, ok := c.(interface{ hearsNotes() bool })
	return ok && s.hearsNotes()
}

// answersOnly reports that Tell does nothing in c, so what must be said waits
// for the next Answer.
func answersOnly(c Conversation) bool {
	s, ok := c.(interface{ answersOnly() bool })
	return ok && s.answersOnly()
}

// EventKind is what a conversation event reports.
type EventKind int

// Conversation event kinds.
const (
	// EventAudio carries reply audio.
	EventAudio EventKind = iota + 1
	// EventSpeechStarted means the service heard the person start speaking;
	// the client stops playing the reply.
	EventSpeechStarted
	// EventSpeechStopped means the person paused.
	EventSpeechStopped
	// EventHeard is a transcript of the person's speech. Final marks the
	// last version of an item; Replace marks text that replaces, not extends,
	// what came before for the same item.
	EventHeard
	// EventSaid is a transcript of the model's reply, with the same marks.
	EventSaid
	// EventCall is a function call: CallID, Name and Arguments.
	EventCall
	// EventReplyDone means the model finished one reply.
	EventReplyDone
	// EventError is a problem the conversation survives.
	EventError
	// EventClock tells only the clock of the service.
	EventClock
	// EventClosed is the last event; Err tells why when it was not Close.
	EventClosed
	// EventLost means that the connection of a Durable conversation broke.
	// Nothing more comes for the items before it.
	EventLost
	// EventBack means that the next connection is open. The microphone can now
	// send the unconfirmed speech in order.
	EventBack
	// EventGap means that the sound of the service stood still for Gap and
	// goes on now. What the person said in that time can be lost too.
	EventGap
)

// Event is one conversation event.
type Event struct {
	Kind      EventKind
	Audio     []int16
	Text      string
	Final     bool
	Replace   bool
	ItemID    string
	CallID    string
	Name      string
	Arguments string
	Err       error
	Gap       time.Duration
	// Saved comes with EventLost. Close it when the words before the loss are
	// in the conversation: the next connection starts from there.
	Saved chan struct{}

	startMS, endMS int // place of a caption or clock event on the clock of the service
}

// startup fits what the model knows from the start into the service. The
// ChatGPT service has one limit for instructions and chat. There the role and
// the chat go first, and then each part of Background that still fits as a
// whole. The agent behind the voice always has all of it.
func (s Service) startup(config ConversationConfig) ConversationConfig {
	if s.dialectFor(config.Model) != dialectLive {
		config.Instructions = strings.Join(append(slices.Clone(config.Background), config.Instructions), "\n\n")
		config.Background = nil
		return s.startupHistory(config)
	}
	background := config.Background
	config.Background = nil
	if s.HistoryBytes == 0 {
		return s.startupHistory(config)
	}
	s.HistoryItems -= 1 + len(background)
	s.HistoryBytes -= len(config.Instructions) + len(prompt.VoiceEarlierHistory)
	config = s.startupHistory(config)
	for _, line := range config.History {
		s.HistoryBytes -= len(line.Text)
	}
	for _, part := range background {
		if part = prompt.VoiceBackground(part); len(part) <= s.HistoryBytes {
			s.HistoryBytes -= len(part)
			config.Background = append(config.Background, part)
		}
	}
	return config
}

// startupHistory limits only the voice service's view. The complete chat
// stays with the session. A message-count limit is not a reason to drop
// history: group older dialogue by speaker in one quoted history item.
// Never put the person's words into the system instructions.
func (s Service) startupHistory(config ConversationConfig) ConversationConfig {
	lines := config.History
	if len(lines) == 0 || s.HistoryItems == 0 && s.HistoryBytes == 0 {
		return config
	}
	items := s.HistoryItems
	if items == 0 {
		items = len(lines)
	}
	size := 0
	for _, line := range lines {
		size += len(line.Text)
	}
	if s.HistoryBytes == 0 || size <= s.HistoryBytes {
		if len(lines) <= items {
			return config
		}
		if items > 1 {
			split := len(lines) - items + 1
			var earlier prompt.VoiceDialogue
			for _, line := range lines[:split] {
				earlier.Add(line.Assistant, line.Text)
				size -= len(line.Text)
			}
			quote := earlier.String()
			if s.HistoryBytes == 0 || size+len(quote) <= s.HistoryBytes {
				config.History = append([]Line{{Assistant: true, Text: quote}}, lines[split:]...)
				return config
			}
		}
	}
	// Oversized chat: keep the latest exchange first. Reserve up to a
	// quarter for the opening context, then fill unused space from the
	// recent end. Select whole messages, not fragments of a correction.
	remaining := s.HistoryBytes
	if remaining == 0 {
		remaining = size
	}
	start, end := 0, len(lines)
	takeRecent := func(limit, bytes int) {
		for end > start && start+len(lines)-end < limit {
			n := len(lines[end-1].Text)
			if n > bytes {
				break
			}
			remaining -= n
			bytes -= n
			end--
		}
	}
	takeRecent(items-items/4, remaining-remaining/4)
	if end == len(lines) {
		takeRecent(1, remaining)
	}
	if end < len(lines) {
		for start < end && start+len(lines)-end < items && len(lines[start].Text) <= remaining {
			remaining -= len(lines[start].Text)
			start++
		}
		takeRecent(items, remaining)
	}
	config.History = append(lines[:start:start], lines[end:]...)
	if end > start {
		for _, tool := range config.Tools {
			if tool.Name == prompt.VoiceDelegateTool {
				config.Instructions += "\n\n" + prompt.VoiceEarlierHistory
				break
			}
		}
	}
	return config
}

// Converse starts a live conversation on a realtime service.
func (c *Client) Converse(ctx context.Context, config ConversationConfig) (Conversation, error) {
	if c.service.Kind != Realtime && c.service.Kind != Speech {
		return nil, ErrUnsupported
	}
	config.Model = c.model(config.Model)
	config.Voice = c.voice(config.Voice, config.Model)
	config = c.service.startup(config)
	switch c.service.Wire {
	case WireRealtime:
		return c.dialRealtime(ctx, config)
	case WireGeminiLive:
		return c.dialLive(ctx, config)
	case WireWebRTC:
		return c.dialWebRTC(ctx, config)
	}
	return nil, ErrUnsupported
}

// Utterances is a speech session that keeps its connection between
// utterances, so the first sound of each sentence comes quickly.
type Utterances interface {
	// Say speaks text and streams it to sink before it returns.
	Say(ctx context.Context, text string, sink Sink) error
	Close() error
}

// Utterances opens a speech session with req's model, voice and style.
func (c *Client) Utterances(ctx context.Context, req SpeechRequest) (Utterances, error) {
	if c.service.Kind != Speech {
		return nil, ErrUnsupported
	}
	req.Model = c.model(req.Model)
	req.Voice = c.voice(req.Voice, req.Model)
	if c.service.Wire == WireRealtime {
		return c.realtimeUtterances(ctx, req)
	}
	if c.service.Wire == WireWebRTC {
		return c.liveUtterances(ctx, req)
	}
	return &requestUtterances{client: c, req: req}, nil
}

// requestUtterances speaks each utterance with its own request.
type requestUtterances struct {
	client *Client
	req    SpeechRequest
}

func (u *requestUtterances) Say(ctx context.Context, text string, sink Sink) error {
	req := u.req
	req.Text = text
	return u.client.Speak(ctx, req, sink)
}

func (u *requestUtterances) Close() error { return nil }
