package voice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"crude/internal/audio"

	"github.com/coder/websocket"
)

// The Gemini Live protocol: one setup message, then realtime input, client
// content and tool responses one way; server content, tool calls and
// transcriptions the other. The service detects the person's turns and
// interrupts its own reply when the person speaks, unless turns are manual.

type live struct {
	explicitFinal bool // input transcription carries its own completion marker
	send          func(ctx context.Context, message map[string]any) error
	closer        func() error
	events        chan Event
	manual        bool
	inTurn        bool
	mu            sync.Mutex
	names         map[string]string // function call ID → name
	heard         strings.Builder
	said          strings.Builder
	outRes        *audio.Resampler
	outRate       int
	socket        life
	done          chan struct{}
	closeOnce     sync.Once
	closed        bool
}

func (c *Client) dialLive(ctx context.Context, config ConversationConfig) (Conversation, error) {
	u, err := c.endpoint(c.service.Path, true)
	if err != nil {
		return nil, err
	}
	conn, err := c.dial(ctx, u)
	if err != nil {
		return nil, err
	}
	l := &live{events: make(chan Event, 512), manual: config.Manual, names: map[string]string{}, done: make(chan struct{})}
	var writeMu sync.Mutex
	l.send = func(ctx context.Context, message map[string]any) error {
		data, err := json.Marshal(message)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := conn.Write(wctx, websocket.MessageText, data); err != nil {
			return fmt.Errorf("the Gemini Live connection closed: %w", err)
		}
		return nil
	}
	l.closer = conn.CloseNow
	if err := l.send(ctx, map[string]any{"setup": liveSetup(config)}); err != nil {
		_ = l.closer()
		return nil, err
	}
	// Audio sent before setupComplete is refused, so wait for it.
	setupCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		_, data, err := conn.Read(setupCtx)
		if err != nil {
			_ = l.closer()
			if reason, ok := errors.AsType[websocket.CloseError](err); ok && reason.Reason != "" {
				return nil, fmt.Errorf("the Gemini Live service refused the session: %s", shorten(reason.Reason, 240))
			}
			return nil, fmt.Errorf("the Gemini Live session did not start: %w", err)
		}
		var message map[string]json.RawMessage
		if json.Unmarshal(data, &message) == nil {
			if _, ok := message["setupComplete"]; ok {
				break
			}
		}
	}
	for _, line := range config.History {
		role := "user"
		if line.Assistant {
			role = "model"
		}
		if err := l.send(ctx, map[string]any{"clientContent": map[string]any{
			"turns": []any{map[string]any{"role": role, "parts": []any{map[string]any{"text": line.Text}}}}, "turnComplete": false,
		}}); err != nil {
			_ = l.closer()
			return nil, err
		}
	}
	go l.read(conn)
	go beat(conn, l.done, &l.socket, &l.socket)
	return l, nil
}

func liveSetup(config ConversationConfig) map[string]any {
	setup := map[string]any{
		"model": "models/" + config.Model,
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig": map[string]any{
				"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": config.Voice}},
			},
		},
		"inputAudioTranscription":  map[string]any{},
		"outputAudioTranscription": map[string]any{},
		"realtimeInputConfig": map[string]any{
			"automaticActivityDetection": map[string]any{"disabled": config.Manual},
		},
	}
	if config.Instructions != "" {
		setup["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": config.Instructions}}}
	}
	if len(config.Tools) > 0 {
		declarations := make([]any, 0, len(config.Tools))
		for _, t := range config.Tools {
			d := map[string]any{"name": t.Name, "description": t.Description}
			if len(t.Parameters) > 0 {
				d["parameters"] = t.Parameters
			}
			declarations = append(declarations, d)
		}
		setup["tools"] = []any{map[string]any{"functionDeclarations": declarations}}
	}
	return setup
}

func (l *live) Append(samples []int16) error {
	l.mu.Lock()
	start := l.manual && !l.inTurn
	l.inTurn = true
	l.mu.Unlock()
	if start {
		if err := l.send(context.Background(), map[string]any{"realtimeInput": map[string]any{"activityStart": map[string]any{}}}); err != nil {
			return err
		}
	}
	return l.send(context.Background(), map[string]any{"realtimeInput": map[string]any{"audio": map[string]any{
		"data": base64.StdEncoding.EncodeToString(audio.Bytes(samples)), "mimeType": fmt.Sprintf("audio/pcm;rate=%d", audio.LinkRate),
	}}})
}

func (l *live) Commit() error {
	l.mu.Lock()
	inTurn := l.inTurn
	l.inTurn = false
	l.mu.Unlock()
	if !l.manual {
		return l.send(context.Background(), map[string]any{"realtimeInput": map[string]any{"audioStreamEnd": true}})
	}
	if !inTurn {
		return nil
	}
	return l.send(context.Background(), map[string]any{"realtimeInput": map[string]any{"activityEnd": map[string]any{}}})
}

// Interrupt has nothing to send: Gemini stops its reply when it hears the
// person, and the client stops playback itself.
func (l *live) Interrupt(time.Duration) error { return nil }

func (l *live) content(text string, complete bool) error {
	return l.send(context.Background(), map[string]any{"clientContent": map[string]any{
		"turns": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": text}}}}, "turnComplete": complete,
	}})
}

func (l *live) Tell(text string) error { return l.content(text, true) }

func (l *live) Note(text string) error { return l.content(text, false) }

// Settle answers the call too: this service waits for each function result.
func (l *live) Settle(callID, note string) error { return l.Answer(callID, note) }

func (l *live) Answer(callID, output string) error {
	l.mu.Lock()
	name := l.names[callID]
	delete(l.names, callID)
	l.mu.Unlock()
	return l.send(context.Background(), map[string]any{"toolResponse": map[string]any{
		"functionResponses": []any{map[string]any{"id": callID, "name": name, "response": map[string]any{"output": output}}},
	}})
}

func (l *live) Events() <-chan Event { return l.events }

func (l *live) Close() error {
	var err error
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		l.mu.Unlock()
		close(l.done)
		err = l.closer()
	})
	return err
}

func (l *live) emit(e Event) {
	select {
	case l.events <- e:
	case <-l.done:
	}
}

type liveMessage struct {
	ServerContent *struct {
		ModelTurn *struct {
			Parts []struct {
				Text       string `json:"text"`
				InlineData *struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
			} `json:"parts"`
		} `json:"modelTurn"`
		TurnComplete       bool `json:"turnComplete"`
		Interrupted        bool `json:"interrupted"`
		InputTranscription *struct {
			Text     string
			Finished *bool
		} `json:"inputTranscription"`
		OutputTranscription *struct{ Text string } `json:"outputTranscription"`
	} `json:"serverContent"`
	ToolCall *struct {
		FunctionCalls []struct {
			ID   string          `json:"id"`
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		} `json:"functionCalls"`
	} `json:"toolCall"`
	GoAway *struct {
		TimeLeft string `json:"timeLeft"`
	} `json:"goAway"`
}

func (l *live) read(conn *websocket.Conn) {
	var reason error
	defer func() {
		l.mu.Lock()
		closed := l.closed
		l.mu.Unlock()
		if closed {
			reason = nil
		}
		l.emit(Event{Kind: EventClosed, Err: reason})
		close(l.events)
	}()
	for {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				reason = fmt.Errorf("the Gemini Live connection closed: %w", err)
				if ce, ok := errors.AsType[websocket.CloseError](err); ok && ce.Reason != "" {
					reason = fmt.Errorf("the Gemini Live service ended the session: %s", shorten(ce.Reason, 240))
				}
			}
			return
		}
		l.socket.sign()
		var m liveMessage
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		l.handle(m)
	}
}

func (l *live) finishHeard() {
	if l.heard.Len() == 0 {
		return
	}
	l.emit(Event{Kind: EventHeard, Text: strings.TrimSpace(l.heard.String()), Final: true, Replace: true})
	l.heard.Reset()
}

func (l *live) handle(m liveMessage) {
	if m.GoAway != nil {
		l.emit(Event{Kind: EventError, Err: fmt.Errorf("the Gemini Live service ends this session in %s", m.GoAway.TimeLeft)})
	}
	sc := m.ServerContent
	if sc != nil && sc.Interrupted {
		l.said.Reset()
		l.emit(Event{Kind: EventSpeechStarted})
	}
	if sc != nil && sc.InputTranscription != nil && sc.InputTranscription.Text != "" {
		l.heard.WriteString(sc.InputTranscription.Text)
		l.emit(Event{Kind: EventHeard, Text: sc.InputTranscription.Text})
	}
	if sc != nil && sc.InputTranscription != nil && sc.InputTranscription.Finished != nil {
		l.explicitFinal = true
		if *sc.InputTranscription.Finished {
			l.finishHeard()
		}
	}
	if !l.explicitFinal && (m.ToolCall != nil || sc != nil && (sc.ModelTurn != nil || sc.TurnComplete)) {
		l.finishHeard()
	}
	if m.ToolCall != nil {
		for _, call := range m.ToolCall.FunctionCalls {
			l.mu.Lock()
			l.names[call.ID] = call.Name
			l.mu.Unlock()
			l.emit(Event{Kind: EventCall, CallID: call.ID, Name: call.Name, Arguments: string(call.Args)})
		}
	}
	if sc == nil {
		return
	}
	if sc.ModelTurn != nil {
		for _, part := range sc.ModelTurn.Parts {
			if part.InlineData == nil || part.InlineData.Data == "" {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(part.InlineData.Data)
			if err != nil {
				continue
			}
			samples, rate, err := geminiPCM(raw, part.InlineData.MimeType)
			if err != nil {
				continue
			}
			if rate != audio.LinkRate {
				if l.outRes == nil || l.outRate != rate {
					l.outRes, l.outRate = audio.NewResampler(rate, audio.LinkRate), rate
				}
				samples = l.outRes.Process(samples)
			}
			l.emit(Event{Kind: EventAudio, Audio: samples})
		}
	}
	if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
		l.said.WriteString(sc.OutputTranscription.Text)
		l.emit(Event{Kind: EventSaid, Text: sc.OutputTranscription.Text})
	}
	if sc.TurnComplete {
		if l.said.Len() > 0 {
			l.emit(Event{Kind: EventSaid, Text: strings.TrimSpace(l.said.String()), Final: true, Replace: true})
			l.said.Reset()
		}
		l.emit(Event{Kind: EventReplyDone})
	}
}
