package voice

import (
	"context"
	"encoding/json"
	"time"
)

// ConversationConfig starts a live spoken conversation with a speech model.
type ConversationConfig struct {
	Model        string
	Voice        string
	Instructions string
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
	// Events delivers what happens in the conversation. It closes after
	// EventClosed.
	Events() <-chan Event
	// Close ends the conversation.
	Close() error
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
	// EventClosed is the last event; Err tells why when it was not Close.
	EventClosed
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
}

// Converse starts a live conversation on a realtime service.
func (c *Client) Converse(ctx context.Context, config ConversationConfig) (Conversation, error) {
	if c.service.Kind != Realtime && c.service.Kind != Speech {
		return nil, ErrUnsupported
	}
	config.Model = c.model(config.Model)
	config.Voice = c.voice(config.Voice, config.Model)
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
