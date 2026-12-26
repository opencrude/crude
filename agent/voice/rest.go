package voice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

// sseEvent is one server-sent event: its event name (or the "type" field of
// its JSON data, which OpenAI-style streams use) and its data.
type sseEvent struct {
	Name string
	Data []byte
}

// readSSE calls fn for each event until the stream ends, fn returns an
// error, or the data is "[DONE]".
func readSSE(r io.Reader, fn func(sseEvent) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	var name string
	var data bytes.Buffer
	dispatch := func() error {
		defer func() { name = ""; data.Reset() }()
		if data.Len() == 0 {
			return nil
		}
		payload := bytes.TrimSpace(data.Bytes())
		if string(payload) == "[DONE]" {
			return io.EOF
		}
		event := sseEvent{Name: name, Data: append([]byte(nil), payload...)}
		if event.Name == "" || event.Name == "message" {
			var typed struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(payload, &typed) == nil {
				event.Name = typed.Type
			}
		}
		return fn(event)
	}
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if err := dispatch(); err != nil {
				return ignoreEOF(err)
			}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(line[len("data:"):], " "))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return ignoreEOF(dispatch())
}

func ignoreEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func isEventStream(resp *http.Response) bool {
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return media == "text/event-stream"
}

// speechValues are the template values of a speech request.
func (c *Client) speechValues(req SpeechRequest, format string) values {
	v := values{"model": req.Model, "text": req.Text, "voice": req.Voice, "format": format, "language": req.Language}
	switch c.service.StyleFor(req.Model) {
	case "instructions", "choice":
		v["style"] = req.Style
	}
	if req.Speed != 0 && (c.service.SpeedFor(req.Model) != nil || c.service.Probe) {
		v["speed"] = req.Speed
	}
	return v
}

func (c *Client) restSpeak(ctx context.Context, req SpeechRequest, sink Sink) error {
	format := "wav"
	if c.service.PCM != nil {
		format = c.service.PCM.Format
	}
	body := fill(c.service.Body, c.speechValues(req, format))
	var headers map[string]string
	if c.service.Stream != nil {
		body = merge(body, fill(c.service.Stream.Body, values{}))
		headers = c.service.Stream.Headers
	}
	u, err := c.endpoint(c.service.Path, false)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := c.post(ctx, u, "application/json", bytes.NewReader(encoded), headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if isEventStream(resp) && c.service.Stream != nil {
		return c.restSpeechEvents(ctx, resp.Body, sink)
	}
	data, contentType, err := c.restAudio(resp)
	if err != nil {
		return err
	}
	samples, rate, err := c.service.speechAudio(ctx, data, contentType)
	if err != nil {
		return err
	}
	return sink(samples, rate)
}

// restSpeechEvents plays each audio piece of an SSE speech stream as it
// arrives.
func (c *Client) restSpeechEvents(ctx context.Context, body io.Reader, sink Sink) error {
	shape := c.service.Stream
	return readSSE(body, func(e sseEvent) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if shape.DoneEvent != "" && e.Name == shape.DoneEvent {
			return io.EOF
		}
		if shape.DeltaEvent != "" && e.Name != shape.DeltaEvent {
			if e.Name == "error" {
				return fmt.Errorf("the speech service failed: %s", errorMessage(e.Data))
			}
			return nil
		}
		var doc any
		if json.Unmarshal(e.Data, &doc) != nil {
			return nil
		}
		piece := lookupString(doc, shape.Delta)
		if piece == "" {
			return nil
		}
		data, err := base64.StdEncoding.DecodeString(piece)
		if err != nil {
			return fmt.Errorf("the speech service sent audio Crude cannot read: %w", err)
		}
		samples, rate := c.service.pcm(data)
		return sink(samples, rate)
	})
}

func (c *Client) restSave(ctx context.Context, req SpeechRequest, format string) ([]byte, error) {
	body := fill(c.service.Body, c.speechValues(req, format))
	u, err := c.endpoint(c.service.Path, false)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	resp, err := c.post(ctx, u, "application/json", bytes.NewReader(encoded), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _, err := c.restAudio(resp)
	return data, err
}

// restAudio reads the audio of a non-streamed answer by the service's
// Response rule.
func (c *Client) restAudio(resp *http.Response) ([]byte, string, error) {
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if media := resp.Header.Get("X-Audio-Media-Type"); media != "" {
		contentType = strings.ToLower(media)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAudioResponse+1))
	if len(raw) > maxAudioResponse {
		return nil, "", errors.New("the audio response is too large. Split the text into shorter parts")
	}
	if err != nil {
		return nil, "", fmt.Errorf("the speech answer stopped: %w", err)
	}
	rule := c.service.Response
	if rule == "auto" || rule == "" {
		if strings.Contains(contentType, "json") {
			rule = "base64:"
		} else {
			rule = "binary"
		}
	}
	if rule == "binary" {
		return raw, contentType, nil
	}
	encoding, path, _ := strings.Cut(rule, ":")
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", errors.New("the speech service sent an answer Crude cannot read")
	}
	var piece string
	if path == "" {
		for _, candidate := range []string{"audio", "audio_data", "data", "data.audio", "audio.data"} {
			if piece = lookupString(doc, candidate); piece != "" {
				break
			}
		}
	} else {
		piece = lookupString(doc, path)
	}
	if piece == "" {
		if msg := errorMessage(raw); msg != "" {
			return nil, "", fmt.Errorf("the speech service failed: %s", msg)
		}
		return nil, "", errors.New("the speech service sent no audio")
	}
	var data []byte
	if encoding == "hex" {
		data, err = hex.DecodeString(piece)
	} else {
		data, err = base64.StdEncoding.DecodeString(piece)
	}
	if err != nil {
		return nil, "", fmt.Errorf("the speech service sent audio Crude cannot read: %w", err)
	}
	return data, "", nil
}
