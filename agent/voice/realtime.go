package voice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"crude/agent/prompt"
	"crude/internal/audio"

	"github.com/coder/websocket"
)

// The OpenAI Realtime protocol: JSON events over a WebSocket (or a WebRTC
// call's sideband). Dialects:
//   - "ga": the generally available schema (OpenAI, OpenRouter).
//   - "grok": the GA schema with voice and turn detection at the session's
//     top level, as xAI documents.
//   - "beta": the earlier schema (modalities, input_audio_format,
//     response.audio.delta), which Qwen Omni realtime speaks.
//   - "quicksilver": the voice-front protocol of a ChatGPT sign-in, whose
//     hand-off to the coding agent is part of the protocol.

// realtimeRate is the PCM rate of realtime audio output and of GA input.
const realtimeRate = 24000

type realtime struct {
	dialect string
	send    func(ctx context.Context, event map[string]any) error
	closer  func() error
	events  chan Event
	inRate  int
	inRes   *audio.Resampler
	outRes  *audio.Resampler
	outRate int

	mu        sync.Mutex
	active    bool // a response is being generated
	pending   bool // a response.create waits for the active one to end
	audioItem string
	// mediaAudio means reply audio arrives on a WebRTC track, so audio
	// events on the sideband are ignored.
	mediaAudio bool
	closed     bool
	done       chan struct{}
	closeOnce  sync.Once
	// emitMu orders event delivery from several goroutines (the socket
	// reader and a WebRTC media track) against closing the channel.
	emitMu sync.RWMutex
	sealed bool
}

func (c *Client) dialRealtime(ctx context.Context, config ConversationConfig) (Conversation, error) {
	conn, err := c.realtimeSocket(ctx, config.Model)
	if err != nil {
		return nil, err
	}
	r := c.newRealtime(conn)
	if err := r.send(ctx, map[string]any{"type": "session.update", "session": c.realtimeSession(config)}); err != nil {
		_ = r.Close()
		return nil, err
	}
	for _, line := range config.History {
		if err := r.sendItem(ctx, line.Text, line.Assistant); err != nil {
			_ = r.Close()
			return nil, err
		}
	}
	go r.read(conn)
	return r, nil
}

// realtimeSocket opens the protocol's WebSocket with the account's
// credentials and network settings.
func (c *Client) realtimeSocket(ctx context.Context, model string) (*websocket.Conn, error) {
	u, err := c.endpoint(c.service.Path, true)
	if err != nil {
		return nil, err
	}
	if model != "" {
		q := u.Query()
		q.Set("model", model)
		u.RawQuery = q.Encode()
	}
	return c.dial(ctx, u)
}

func (c *Client) dial(ctx context.Context, u *url.URL) (*websocket.Conn, error) {
	headers, err := c.headers(ctx)
	if err != nil {
		return nil, err
	}
	for key, value := range c.service.Headers {
		headers.Set(key, value)
	}
	dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, u.String(), &websocket.DialOptions{HTTPClient: c.http, HTTPHeader: headers})
	if err != nil {
		if resp != nil && resp.StatusCode/100 != 2 && resp.StatusCode != 101 {
			defer resp.Body.Close()
			return nil, readStatusError(resp)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("could not open the realtime voice connection: %w", err)
	}
	conn.SetReadLimit(32 << 20)
	return conn, nil
}

func (c *Client) newRealtime(conn *websocket.Conn) *realtime {
	inRate := realtimeRate
	if c.service.Upload > 0 {
		inRate = c.service.Upload
	}
	r := &realtime{
		dialect: c.service.Dialect,
		events:  make(chan Event, 512),
		inRate:  inRate,
		outRate: realtimeRate,
		done:    make(chan struct{}),
	}
	if inRate != audio.LinkRate {
		r.inRes = audio.NewResampler(audio.LinkRate, inRate)
	}
	var writeMu sync.Mutex
	r.send = func(ctx context.Context, event map[string]any) error {
		data, err := json.Marshal(event)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := conn.Write(wctx, websocket.MessageText, data); err != nil {
			return fmt.Errorf("the realtime voice connection closed: %w", err)
		}
		return nil
	}
	r.closer = func() error { return conn.Close(websocket.StatusNormalClosure, "") }
	return r
}

// realtimeSession is the session.update body for the service's dialect.
func (c *Client) realtimeSession(config ConversationConfig) map[string]any {
	tools := make([]any, 0, len(config.Tools))
	for _, t := range config.Tools {
		params := t.Parameters
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		tools = append(tools, map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": params})
	}
	var transcription map[string]any
	if c.service.Transcriber != "" {
		transcription = map[string]any{"model": c.service.Transcriber}
		if config.Language != "" {
			transcription["language"] = config.Language
		}
	}
	if c.service.Dialect == "quicksilver" {
		output := map[string]any{"voice": config.Voice}
		return map[string]any{
			"type":         "quicksilver",
			"instructions": config.Instructions,
			"audio": map[string]any{
				"input":  map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": realtimeRate}},
				"output": output,
			},
		}
	}
	if c.service.Dialect == "beta" {
		session := map[string]any{
			"modalities":          []string{"text", "audio"},
			"instructions":        config.Instructions,
			"voice":               config.Voice,
			"input_audio_format":  "pcm16",
			"output_audio_format": "pcm16",
			"turn_detection":      nil,
		}
		if c.service.Upload == 16000 {
			session["input_audio_format"], session["output_audio_format"] = "pcm", "pcm"
		}
		if transcription != nil {
			session["input_audio_transcription"] = transcription
		}
		if !config.Manual {
			session["turn_detection"] = map[string]any{"type": "server_vad", "silence_duration_ms": 800}
		}
		if len(tools) > 0 {
			session["tools"] = tools
		}
		return session
	}
	var turns any
	if !config.Manual {
		turns = map[string]any{"type": "semantic_vad", "eagerness": "auto", "create_response": true, "interrupt_response": true}
		if c.service.Dialect == "grok" {
			turns = map[string]any{"type": "server_vad"}
		}
	}
	input := map[string]any{
		"format":          map[string]any{"type": "audio/pcm", "rate": realtimeRate},
		"noise_reduction": map[string]any{"type": "near_field"},
		"turn_detection":  turns,
	}
	if transcription != nil {
		input["transcription"] = transcription
	}
	output := map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": realtimeRate}, "voice": config.Voice}
	if config.Speed != 0 {
		output["speed"] = config.Speed
	}
	session := map[string]any{
		"type":              "realtime",
		"model":             config.Model,
		"instructions":      config.Instructions,
		"output_modalities": []string{"audio"},
		"audio":             map[string]any{"input": input, "output": output},
	}
	if c.service.Dialect == "grok" {
		delete(session, "type")
		session["voice"] = config.Voice
		session["turn_detection"] = turns
	}
	if len(tools) > 0 {
		session["tools"] = tools
		session["tool_choice"] = "auto"
	}
	return session
}

func (r *realtime) Append(samples []int16) error {
	if r.inRes != nil {
		samples = r.inRes.Process(samples)
	}
	if len(samples) == 0 {
		return nil
	}
	return r.send(context.Background(), map[string]any{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(audio.Bytes(samples))})
}

func (r *realtime) Commit() error {
	if r.inRes != nil {
		if tail := r.inRes.Flush(); len(tail) > 0 {
			if err := r.send(context.Background(), map[string]any{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(audio.Bytes(tail))}); err != nil {
				return err
			}
		}
	}
	if err := r.send(context.Background(), map[string]any{"type": "input_audio_buffer.commit"}); err != nil {
		return err
	}
	return r.respond()
}

// respond asks for a reply now, or as soon as the active one ends: the
// protocol refuses a second response.create while one is in progress.
func (r *realtime) respond() error {
	if r.dialect == "quicksilver" {
		return nil // the service starts its own replies
	}
	r.mu.Lock()
	if r.active {
		r.pending = true
		r.mu.Unlock()
		return nil
	}
	r.active = true
	r.mu.Unlock()
	return r.send(context.Background(), map[string]any{"type": "response.create"})
}

func (r *realtime) Interrupt(played time.Duration) error {
	if r.dialect == "quicksilver" {
		return nil // the call's media path stops the reply itself
	}
	r.mu.Lock()
	active, item := r.active, r.audioItem
	r.pending = false
	r.mu.Unlock()
	if active {
		if err := r.send(context.Background(), map[string]any{"type": "response.cancel"}); err != nil {
			return err
		}
	}
	if item != "" && played >= 0 {
		return r.send(context.Background(), map[string]any{
			"type": "conversation.item.truncate", "item_id": item, "content_index": 0, "audio_end_ms": played.Milliseconds(),
		})
	}
	return nil
}

func (r *realtime) sendItem(ctx context.Context, text string, assistant bool) error {
	role, kind := "user", "input_text"
	if assistant {
		role, kind = "assistant", "output_text"
		if r.dialect == "beta" {
			kind = "text"
		}
	}
	return r.send(ctx, map[string]any{
		"type": "conversation.item.create",
		"item": map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": kind, "text": text}}},
	})
}

func (r *realtime) Tell(text string) error {
	if err := r.sendItem(context.Background(), text, false); err != nil {
		return err
	}
	return r.respond()
}

func (r *realtime) Note(text string) error {
	return r.sendItem(context.Background(), text, false)
}

func (r *realtime) Answer(callID, output string) error {
	if r.dialect == "quicksilver" {
		return r.send(context.Background(), map[string]any{"type": "conversation.handoff.append", "handoff_id": callID, "output_text": output})
	}
	if err := r.send(context.Background(), map[string]any{
		"type": "conversation.item.create",
		"item": map[string]any{"type": "function_call_output", "call_id": callID, "output": output},
	}); err != nil {
		return err
	}
	return r.respond()
}

func (r *realtime) Events() <-chan Event { return r.events }

func (r *realtime) Close() error {
	var err error
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		close(r.done)
		err = r.closer()
	})
	return err
}

func (r *realtime) emit(e Event) {
	r.emitMu.RLock()
	defer r.emitMu.RUnlock()
	if r.sealed {
		return
	}
	select {
	case r.events <- e:
	case <-r.done:
	}
}

// seal delivers the last event and closes the channel; later emits drop.
func (r *realtime) seal(last Event) {
	r.emit(last)
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	if !r.sealed {
		r.sealed = true
		close(r.events)
	}
}

// read turns server events into conversation events until the socket ends.
func (r *realtime) read(conn *websocket.Conn) {
	var reason error
	defer func() {
		r.mu.Lock()
		closed := r.closed
		r.mu.Unlock()
		if closed {
			reason = nil
		}
		r.seal(Event{Kind: EventClosed, Err: reason})
	}()
	for {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				reason = fmt.Errorf("the realtime voice connection closed: %w", err)
			}
			return
		}
		r.handle(data)
	}
}

type realtimeEvent struct {
	Type       string          `json:"type"`
	Delta      string          `json:"delta"`
	Transcript string          `json:"transcript"`
	Text       string          `json:"text"`
	ItemID     string          `json:"item_id"`
	CallID     string          `json:"call_id"`
	Name       string          `json:"name"`
	Arguments  string          `json:"arguments"`
	Error      json.RawMessage `json:"error"`
	// quicksilver
	HandoffID       string `json:"handoff_id"`
	InputTranscript string `json:"input_transcript"`
	Data            string `json:"data"`
	SampleRate      int    `json:"sample_rate"`
}

func (r *realtime) handle(data []byte) {
	var e realtimeEvent
	if json.Unmarshal(data, &e) != nil {
		return
	}
	switch e.Type {
	case "response.created":
		r.mu.Lock()
		r.active = true
		r.mu.Unlock()
	case "response.done":
		r.mu.Lock()
		r.active = false
		pending := r.pending
		r.pending = false
		r.mu.Unlock()
		r.emit(Event{Kind: EventReplyDone})
		if pending {
			_ = r.respond()
		}
	case "response.output_audio.delta", "response.audio.delta", "conversation.output_audio.delta":
		if r.mediaAudio {
			return
		}
		piece := e.Delta
		if piece == "" {
			piece = e.Data
		}
		raw, err := base64.StdEncoding.DecodeString(piece)
		if err != nil || len(raw) == 0 {
			return
		}
		rate := realtimeRate
		if e.SampleRate > 0 {
			rate = e.SampleRate
		}
		samples := audio.Samples(raw)
		if rate != audio.LinkRate {
			if r.outRes == nil || r.outRate != rate {
				r.outRes, r.outRate = audio.NewResampler(rate, audio.LinkRate), rate
			}
			samples = r.outRes.Process(samples)
		}
		if e.ItemID != "" {
			r.mu.Lock()
			r.audioItem = e.ItemID
			r.mu.Unlock()
		}
		r.emit(Event{Kind: EventAudio, Audio: samples, ItemID: e.ItemID})
	case "response.output_audio_transcript.delta", "response.audio_transcript.delta", "response.output_text.delta",
		"response.text.delta", "conversation.output_transcript.delta":
		r.emit(Event{Kind: EventSaid, Text: e.Delta, ItemID: e.ItemID})
	case "response.output_audio_transcript.done", "response.audio_transcript.done", "response.output_text.done", "response.text.done":
		text := e.Transcript
		if text == "" {
			text = e.Text
		}
		r.emit(Event{Kind: EventSaid, Text: text, Final: true, Replace: true, ItemID: e.ItemID})
	case "conversation.item.input_audio_transcription.delta", "conversation.input_transcript.delta":
		r.emit(Event{Kind: EventHeard, Text: e.Delta, ItemID: e.ItemID})
	case "conversation.item.input_audio_transcription.updated":
		r.emit(Event{Kind: EventHeard, Text: e.Transcript, Replace: true, ItemID: e.ItemID})
	case "conversation.item.input_audio_transcription.completed", "conversation.input_transcript.turn_marked":
		r.emit(Event{Kind: EventHeard, Text: e.Transcript, Final: true, Replace: true, ItemID: e.ItemID})
	case "input_audio_buffer.speech_started":
		r.emit(Event{Kind: EventSpeechStarted, ItemID: e.ItemID})
	case "input_audio_buffer.speech_stopped":
		r.emit(Event{Kind: EventSpeechStopped, ItemID: e.ItemID})
	case "response.function_call_arguments.done":
		r.emit(Event{Kind: EventCall, CallID: e.CallID, Name: e.Name, Arguments: e.Arguments, ItemID: e.ItemID})
	case "conversation.handoff.requested":
		// Quicksilver hands the request to the coding agent itself; it reads
		// like a delegation call whose answer is appended to the hand-off.
		args, _ := json.Marshal(map[string]string{"request": e.InputTranscript})
		r.emit(Event{Kind: EventCall, CallID: e.HandoffID, Name: prompt.VoiceDelegateTool, Arguments: string(args), ItemID: e.ItemID})
	case "error":
		if code, msg := realtimeError(e.Error); code != "response_cancel_not_active" {
			r.emit(Event{Kind: EventError, Err: errors.New("the voice model reported: " + msg)})
		}
	}
}

func realtimeError(raw json.RawMessage) (string, string) {
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return "", "an unknown error"
	}
	if e.Message == "" {
		e.Message = e.Code
	}
	return e.Code, shorten(e.Message, 240)
}

// --- speech over a realtime model ---

// realtimeUtterances reads text aloud with a realtime model. Each
// utterance is an out-of-band response, so earlier text does not grow the
// model's context.
type realtimeUtterances struct {
	conv *realtime
	req  SpeechRequest
	mu   sync.Mutex
}

func (c *Client) realtimeUtterances(ctx context.Context, req SpeechRequest) (Utterances, error) {
	conn, err := c.realtimeSocket(ctx, req.Model)
	if err != nil {
		return nil, err
	}
	r := c.newRealtime(conn)
	config := ConversationConfig{Model: req.Model, Voice: req.Voice, Speed: req.Speed, Instructions: prompt.VoiceReadAloud(req.Style), Manual: true}
	session := c.realtimeSession(config)
	if input, ok := session["audio"].(map[string]any)["input"].(map[string]any); ok {
		delete(input, "transcription")
		delete(input, "noise_reduction")
	}
	if err := r.send(ctx, map[string]any{"type": "session.update", "session": session}); err != nil {
		_ = r.Close()
		return nil, err
	}
	go r.read(conn)
	return &realtimeUtterances{conv: r, req: req}, nil
}

func (u *realtimeUtterances) Say(ctx context.Context, text string, sink Sink) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	err := u.conv.send(ctx, map[string]any{
		"type": "response.create",
		"response": map[string]any{
			"conversation":      "none",
			"output_modalities": []string{"audio"},
			"instructions":      prompt.VoiceReadAloud(u.req.Style),
			"input": []any{map[string]any{
				"type": "message", "role": "user",
				"content": []any{map[string]any{"type": "input_text", "text": text}},
			}},
		},
	})
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			_ = u.conv.send(context.Background(), map[string]any{"type": "response.cancel"})
			return ctx.Err()
		case e, ok := <-u.conv.events:
			if !ok {
				return errors.New("the realtime voice connection closed")
			}
			switch e.Kind {
			case EventAudio:
				if err := sink(e.Audio, audio.LinkRate); err != nil {
					_ = u.conv.send(context.Background(), map[string]any{"type": "response.cancel"})
					return err
				}
			case EventReplyDone:
				return nil
			case EventError:
				return e.Err
			case EventClosed:
				if e.Err != nil {
					return e.Err
				}
				return errors.New("the realtime voice connection closed")
			}
		}
	}
}

func (u *realtimeUtterances) Close() error { return u.conv.Close() }

func (c *Client) realtimeSpeak(ctx context.Context, req SpeechRequest, sink Sink) error {
	u, err := c.realtimeUtterances(ctx, req)
	if err != nil {
		return err
	}
	defer u.Close()
	for _, part := range SplitText(req.Text, 2000) {
		if err := u.Say(ctx, part, sink); err != nil {
			return err
		}
	}
	return nil
}
