package voice

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"crude/agent/prompt"
)

// The GPT-Live protocol of a ChatGPT sign-in, as the Codex client speaks it
// ("quicksilver=v2"). The call takes its session with the offer and runs from
// then on; the sideband only adds context and reports transcripts, turns and
// delegations.
const dialectLive = "live"

// The channels of added context.
const (
	channelSpeak = "speakable"  // the model says it
	channelNote  = "commentary" // the model only knows it
)

// contextLimit is the largest piece of context that the service takes at once.
const contextLimit = 500

// liveSession puts the instructions into the first messages. This service takes
// the "instructions" of a session without an error and ignores them: the model
// then says that its name is ChatGPT. It also ignores all first messages when
// they are over its limit, so startup keeps them below that.
func liveSession(config ConversationConfig) map[string]any {
	session := map[string]any{"delegation": map[string]any{"type": "client"}}
	if config.Voice != "" {
		session["audio"] = map[string]any{"output": map[string]any{"voice": config.Voice}}
	}
	items := make([]any, 0, len(config.Background)+1+len(config.History))
	add := func(role, kind, text string) {
		if text != "" {
			items = append(items, map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": kind, "text": text}}})
		}
	}
	for _, part := range config.Background {
		add("developer", "input_text", part)
	}
	add("developer", "input_text", config.Instructions)
	for _, line := range config.History {
		if line.Assistant {
			add("assistant", "output_text", line.Text)
		} else {
			add("user", "input_text", line.Text)
		}
	}
	if len(items) > 0 {
		session["initial_items"] = items
	}
	return session
}

// appendContext adds text for the model: to a delegation when id names one,
// otherwise to the session.
func (r *realtime) appendContext(ctx context.Context, id, channel, text string) error {
	for text != "" {
		n := len(text)
		if n > contextLimit {
			for n = contextLimit; !utf8.RuneStart(text[n]); n-- {
			}
		}
		event := map[string]any{
			"type": "session.context.append", "channel": channel,
			"content": []any{map[string]any{"type": "input_text", "text": text[:n]}},
		}
		if id != "" {
			event["type"], event["delegation_item_id"] = "delegation.context.append", id
		}
		if err := r.send(ctx, event); err != nil {
			return err
		}
		text = text[n:]
	}
	return nil
}

// The service writes notes about sounds between the words, for example
// "[laugh]". Nobody said them, so they are not part of a caption.
var (
	soundTag     = regexp.MustCompile(`\[[\pL ,'-]{1,40}\]`)
	openSoundTag = regexp.MustCompile(`\[[\pL ,'-]{0,40}$`)
)

// soundTags holds the start of a note whose end comes with a later piece.
type soundTags struct{ open string }

// strip returns text without notes. The last piece of a turn ends an open one.
func (s *soundTags) strip(text string, last bool) string {
	if !last {
		text = s.open + text
	}
	s.open = ""
	text = soundTag.ReplaceAllString(text, "")
	if at := openSoundTag.FindStringIndex(text); at != nil {
		if !last {
			s.open = text[at[0]:]
		}
		text = text[:at[0]]
	}
	return text
}

type liveEvent struct {
	StartMS int    `json:"start_ms"`
	EndMS   int    `json:"end_ms"`
	Type    string `json:"type"`
	Item    struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Target  string `json:"target"`
		Text    string `json:"text"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"item"`
	Turn struct {
		Role       string `json:"role"`
		Transcript string `json:"transcript"`
	} `json:"turn"`
	Usage struct {
		AudioMS int `json:"audio_duration_ms"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

func (r *realtime) handleLive(data []byte) {
	var e liveEvent
	if json.Unmarshal(data, &e) != nil {
		return
	}
	switch e.Type {
	case "input_transcript.added":
		r.emit(Event{Kind: EventHeard, Text: r.heardTags.strip(e.Item.Text, false), startMS: e.StartMS, endMS: e.EndMS})
	case "output_transcript.added":
		r.emit(Event{Kind: EventSaid, Text: r.saidTags.strip(e.Item.Text, false), startMS: e.StartMS, endMS: e.EndMS})
	case "session.usage.updated":
		r.emit(Event{Kind: EventClock, endMS: e.Usage.AudioMS})
	case "turn.done":
		if e.Turn.Role != "user" && e.Turn.Role != "assistant" {
			return
		}
		tags := &r.heardTags
		if e.Turn.Role == "assistant" {
			tags = &r.saidTags
		}
		done := Event{Kind: EventHeard, Text: strings.TrimSpace(tags.strip(e.Turn.Transcript, true)), Final: true, Replace: true}
		if e.Turn.Role == "assistant" {
			done.Kind = EventSaid
			r.emit(done)
			r.emit(Event{Kind: EventReplyDone})
			return
		}
		r.emit(done)
	case "delegation.created":
		if e.Item.Type != "delegation" || e.Item.Target != "client" {
			return
		}
		var request strings.Builder
		for _, part := range e.Item.Content {
			if part.Type == "input_text" {
				request.WriteString(part.Text)
			}
		}
		args, _ := json.Marshal(map[string]string{"request": request.String()})
		r.emit(Event{Kind: EventCall, CallID: e.Item.ID, Name: prompt.VoiceDelegateTool, Arguments: string(args), ItemID: e.Item.ID})
	case "error":
		_, msg := realtimeError(e.Error)
		r.emit(Event{Kind: EventError, Err: errors.New("the voice model reported: " + msg)})
	}
}
