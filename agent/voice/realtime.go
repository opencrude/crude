package voice

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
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
//   - "live": the GPT-Live protocol of a ChatGPT sign-in. The model listens
//     and speaks at the same time, starts its own replies, and hands work to
//     the client with delegations.

// dialectDuplex takes only audio and function results after the first
// update. The service owns both turn detection and reply cancellation.
const dialectDuplex = "duplex"

// realtimeRate is the PCM rate of realtime audio output and of GA input.
const realtimeRate = 24000

type realtime struct {
	dialect string
	send    func(ctx context.Context, event map[string]any) error
	closer  func() error
	events  chan Event
	inRate  int
	inRes   *audio.Resampler

	mu        sync.Mutex
	active    bool // a response is being generated
	pending   bool // a response.create waits for the active one to end
	audioItem string
	// mediaAudio means reply audio arrives on a WebRTC track, so audio
	// events on the sideband are ignored.
	mediaAudio bool
	// abort drops the connection without a farewell, and reason is why.
	abort     func() error
	reason    error
	closed    bool
	done      chan struct{}
	closeOnce sync.Once
	// socket and media tell when a message and a WebRTC packet arrived.
	socket, media life
	// emitMu orders event delivery from several goroutines (the socket
	// reader and a WebRTC media track) against closing the channel.
	emitMu     sync.RWMutex
	sealed     bool
	settled    chan error // the answer to the settings of a new call
	settleOnce sync.Once
	// heardTags and saidTags keep notes about sounds out of the captions.
	heardTags, saidTags soundTags
}

func (c Client) dialRealtime(ctx context.Context, config ConversationConfig) (Conversation, error) {
	// Override only this call. A gateway can also serve ordinary GA models.
	c.service.Dialect = c.service.dialectFor(config.Model)
	if c.service.Dialect == dialectDuplex && config.Manual {
		return nil, PlainError("This model needs hands-free voice. Choose hands-free or another model in Settings > Voice.")
	}
	if c.service.Dialect == dialectDuplex || c.service.QuotesHistory {
		// The duplex dialect has no conversation.item.create for prior
		// messages. Quote both roles in the setup instead of dropping the chat.
		var history prompt.VoiceDialogue
		for _, line := range config.History {
			history.Add(line.Assistant, line.Text)
		}
		if text := history.String(); text != "" {
			config.Instructions += "\n\n" + text
		}
		config.History = nil
	}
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
	r.settled = make(chan error, 1)
	go r.read(conn)
	if err := r.accepted(ctx); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

// settleLimit is how long the settings of a call can take. Real services answer
// in less than half a second, and some gateways never do. It must be shorter
// than secondCall.
const settleLimit = 2 * time.Second

// accepted waits until the service took the settings of the call. OpenRouter
// opens a call, refuses the settings for one part of them, and then goes on
// without instructions and tools.
func (r *realtime) accepted(ctx context.Context) error {
	select {
	case err := <-r.settled:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(settleLimit):
		r.settle(nil)
		return nil
	}
}

// settle keeps the first answer to the settings and is false for later ones.
func (r *realtime) settle(err error) bool {
	if r.settled == nil {
		return false
	}
	first := false
	r.settleOnce.Do(func() {
		first = true
		r.settled <- err
	})
	return first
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

func (c *Client) newRealtime(conn *websocket.Conn) *realtime {
	inRate := realtimeRate
	if c.service.Upload > 0 {
		inRate = c.service.Upload
	}
	r := &realtime{
		dialect: c.service.Dialect,
		events:  make(chan Event, 512),
		inRate:  inRate,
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
	// Hangup joins this call before shell detach. Do not wait for a peer
	// that may no longer be able to acknowledge a WebSocket close.
	r.closer = conn.CloseNow
	r.abort = conn.CloseNow
	go beat(conn, r.done, &r.socket, &r.media)
	return r
}

// The heartbeat of a live connection. A network that breaks without a word
// otherwise shows only when a write blocks, while the person speaks to nobody.
// A slow network answers a ping after 20 seconds and more, while the sound of
// the call goes on, so a late answer alone is no loss.
const (
	beatEvery = 4 * time.Second
	beatLimit = 6 * time.Second  // nothing arrives at all
	beatLast  = 30 * time.Second // only the socket is silent
)

// life is the last moment at which something arrived.
type life struct{ at atomic.Int64 }

func (l *life) sign() { l.at.Store(time.Now().UnixNano()) }

func (l *life) silent() time.Duration { return time.Since(time.Unix(0, l.at.Load())) }

// beat drops a connection that stops answering. It trusts only a service that
// answered before: some gateways ignore pings.
func beat(conn interface {
	Ping(context.Context) error
	CloseNow() error
}, done <-chan struct{}, socket, media *life) {
	next, check := time.NewTicker(beatEvery), time.NewTicker(time.Second)
	defer next.Stop()
	defer check.Stop()
	for answered := false; ; answered = true {
		select {
		case <-done:
			return
		case <-next.C:
		}
		if !ping(conn, done, check.C, socket, media) {
			if answered {
				_ = conn.CloseNow()
			}
			return
		}
	}
}

// ping reports whether the connection lives.
func ping(conn interface{ Ping(context.Context) error }, done <-chan struct{}, check <-chan time.Time, socket, media *life) bool {
	ctx, cancel := context.WithTimeout(context.Background(), beatLast)
	defer cancel()
	sent, pong := time.Now(), make(chan error, 1)
	go func() { pong <- conn.Ping(ctx) }()
	for {
		select {
		case <-done:
			return true
		case err := <-pong:
			return err == nil || socket.silent() < beatLast
		case <-check:
			if time.Since(sent) >= beatLimit && min(socket.silent(), media.silent()) >= beatLimit {
				return false
			}
		}
	}
}

// lose ends a conversation whose connection failed. The reader reports err.
func (r *realtime) lose(err error) {
	r.mu.Lock()
	r.reason = err
	r.mu.Unlock()
	_ = r.abort()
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
	if c.service.Dialect == dialectLive {
		return liveSession(config)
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
	output := map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": realtimeRate}}
	if config.Voice != "" {
		output["voice"] = config.Voice
	}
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
	if c.service.Dialect == dialectDuplex {
		session["audio"] = map[string]any{
			"input":  map[string]any{"format": input["format"]},
			"output": map[string]any{"voice": config.Voice},
		}
		session["reasoning"] = map[string]any{"effort": "low"}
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
	if r.dialect == dialectDuplex {
		return nil // completion is inferred from the audio stream
	}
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
	if r.dialect == dialectLive || r.dialect == dialectDuplex {
		return nil // the model starts its own replies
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
	if r.dialect == dialectLive || r.dialect == dialectDuplex {
		return nil // the model hears the person and stops by itself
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
	if r.dialect == dialectDuplex {
		return nil // no unsolicited text, only Answer can send a tool result
	}
	if r.dialect == dialectLive {
		return r.appendContext(context.Background(), "", channelSpeak, text)
	}
	if err := r.sendItem(context.Background(), text, false); err != nil {
		return err
	}
	return r.respond()
}

// answersOnly means that the service takes no message by itself.
func (r *realtime) answersOnly() bool { return r.dialect == dialectDuplex }

// hearsNotes means that the model listens while it speaks.
func (r *realtime) hearsNotes() bool { return r.dialect == dialectLive }

func (r *realtime) Note(text string) error {
	if r.dialect == dialectDuplex {
		return nil
	}
	if r.dialect == dialectLive {
		return r.appendContext(context.Background(), "", channelNote, text)
	}
	return r.sendItem(context.Background(), text, false)
}

func (r *realtime) Answer(callID, output string) error {
	if r.dialect == dialectLive {
		return r.appendContext(context.Background(), callID, channelSpeak, output)
	}
	if err := r.sendOutput(callID, output); err != nil {
		return err
	}
	return r.respond()
}

func (r *realtime) sendOutput(callID, output string) error {
	return r.send(context.Background(), map[string]any{
		"type": "conversation.item.create",
		"item": map[string]any{"type": "function_call_output", "call_id": callID, "output": output},
	})
}

func (r *realtime) Settle(callID, note string) error {
	if r.dialect == dialectLive {
		return r.appendContext(context.Background(), callID, channelNote, note)
	}
	return r.sendOutput(callID, note)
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
		if r.reason != nil {
			reason = r.reason
		}
		r.mu.Unlock()
		if closed {
			reason = nil
		}
		r.settle(cmp.Or(reason, io.ErrUnexpectedEOF))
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
		r.socket.sign()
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
}

func (r *realtime) handle(data []byte) {
	if r.dialect == dialectLive {
		r.handleLive(data)
		return
	}
	var e realtimeEvent
	if json.Unmarshal(data, &e) != nil {
		return
	}
	switch e.Type {
	case "session.updated":
		r.settle(nil)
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
	case "response.output_audio.delta", "response.audio.delta":
		if r.mediaAudio {
			return
		}
		raw, err := base64.StdEncoding.DecodeString(e.Delta)
		if err != nil || len(raw) == 0 {
			return
		}
		samples := audio.Samples(raw)
		if e.ItemID != "" {
			r.mu.Lock()
			r.audioItem = e.ItemID
			r.mu.Unlock()
		}
		r.emit(Event{Kind: EventAudio, Audio: samples, ItemID: e.ItemID})
	case "response.output_audio_transcript.delta", "response.audio_transcript.delta", "response.output_text.delta",
		"response.text.delta":
		r.emit(Event{Kind: EventSaid, Text: e.Delta, ItemID: e.ItemID})
	case "response.output_audio_transcript.done", "response.audio_transcript.done", "response.output_text.done", "response.text.done":
		text := e.Transcript
		if text == "" {
			text = e.Text
		}
		r.emit(Event{Kind: EventSaid, Text: text, Final: true, Replace: true, ItemID: e.ItemID})
	case "conversation.item.input_audio_transcription.delta":
		r.emit(Event{Kind: EventHeard, Text: e.Delta, ItemID: e.ItemID})
	case "conversation.item.input_audio_transcription.updated":
		r.emit(Event{Kind: EventHeard, Text: e.Transcript, Replace: true, ItemID: e.ItemID})
	case "conversation.item.input_audio_transcription.completed":
		r.emit(Event{Kind: EventHeard, Text: e.Transcript, Final: true, Replace: true, ItemID: e.ItemID})
	case "input_audio_buffer.committed":
		// Manual turns get no speech_started. Reserve this position before
		// asynchronous captions for adjacent items finish out of order.
		if e.ItemID != "" {
			r.emit(Event{Kind: EventHeard, ItemID: e.ItemID})
		}
	case "input_audio_buffer.speech_started":
		r.emit(Event{Kind: EventSpeechStarted, ItemID: e.ItemID})
	case "input_audio_buffer.speech_stopped":
		r.emit(Event{Kind: EventSpeechStopped, ItemID: e.ItemID})
	case "response.function_call_arguments.done":
		r.emit(Event{Kind: EventCall, CallID: e.CallID, Name: e.Name, Arguments: e.Arguments, ItemID: e.ItemID})
	case "error":
		if code, msg := realtimeError(e.Error); code != "response_cancel_not_active" && !r.settle(&RefusedError{Message: msg}) {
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

// sessionSpeak speaks one text with a service that needs a session.
func (c *Client) sessionSpeak(ctx context.Context, req SpeechRequest, sink Sink) error {
	u, err := c.Utterances(ctx, req)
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
