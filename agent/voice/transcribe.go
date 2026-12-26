package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
	"strings"
	"time"

	"crude/internal/audio"
)

// Transcribe turns speech into text. partial, when not nil, receives the
// text so far while a streaming service works. A recording longer than one
// request allows is split at its quietest moments and transcribed in order.
func (c *Client) Transcribe(ctx context.Context, req TranscriptionRequest, partial func(string)) (Transcript, error) {
	if c.service.Kind != Transcription {
		return Transcript{}, ErrUnsupported
	}
	req.Model = c.model(req.Model)
	if req.Model == "" && c.service.Wire != WireMultipart {
		return Transcript{}, fmt.Errorf("choose a transcription model for %s in Settings > Voice", c.account.Name)
	}
	if len(req.Audio.Samples) == 0 {
		return Transcript{}, nil
	}
	rate := c.service.Upload
	if rate <= 0 {
		rate = 16000
	}
	clip := req.Audio.At(rate)
	var joined []string
	var language string
	for _, part := range splitAudio(clip, c.service.MaxSeconds) {
		one := req
		one.Audio = part
		var progress func(string)
		if partial != nil {
			done := strings.Join(joined, " ")
			progress = func(text string) { partial(strings.TrimSpace(done + " " + text)) }
		}
		var t Transcript
		var err error
		switch c.service.Wire {
		case WireMultipart:
			t, err = c.multipartTranscribe(ctx, one, progress)
		case WireChatAudio:
			t, err = c.chatTranscribe(ctx, one)
		case WireGemini:
			t, err = c.geminiTranscribe(ctx, one)
		default:
			err = ErrUnsupported
		}
		if err != nil {
			return Transcript{}, err
		}
		if text := strings.TrimSpace(t.Text); text != "" {
			joined = append(joined, text)
		}
		if language == "" {
			language = t.Language
		}
	}
	return Transcript{Text: strings.Join(joined, " "), Language: language}, nil
}

// splitAudio cuts a clip into parts of at most maxSeconds, each cut at the
// quietest 20 ms in the last fifth of its part, so words are not split.
func splitAudio(clip audio.Clip, maxSeconds int) []audio.Clip {
	limit := audio.SamplesIn(time.Duration(maxSeconds)*time.Second, clip.Rate)
	if maxSeconds <= 0 || len(clip.Samples) <= limit {
		return []audio.Clip{clip}
	}
	frame := audio.SamplesIn(20*time.Millisecond, clip.Rate)
	var parts []audio.Clip
	samples := clip.Samples
	for len(samples) > limit {
		cut := limit
		quietest := 0.0
		for start := limit * 4 / 5; start+frame <= limit; start += frame {
			if level := audio.Level(samples[start : start+frame]); quietest == 0 || level < quietest {
				quietest, cut = level, start+frame/2
			}
		}
		parts = append(parts, audio.Clip{Samples: samples[:cut], Rate: clip.Rate})
		samples = samples[cut:]
	}
	return append(parts, audio.Clip{Samples: samples, Rate: clip.Rate})
}

func (c *Client) transcriptionValues(req TranscriptionRequest) values {
	return values{"model": req.Model, "language": req.Language, "prompt": req.Prompt, "rate": req.Audio.Rate}
}

func (c *Client) multipartTranscribe(ctx context.Context, req TranscriptionRequest, partial func(string)) (Transcript, error) {
	fields := fillFields(c.service.Fields, c.transcriptionValues(req))
	var headers map[string]string
	stream := c.service.Stream != nil && partial != nil
	if stream {
		fields = merge(fields, fillFields(c.service.Stream.Fields, values{}))
		headers = c.service.Stream.Headers
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for _, key := range sortedKeys(fields) {
		if err := w.WriteField(key, fields[key]); err != nil {
			return Transcript{}, err
		}
	}
	// Some services require the file to be the last part.
	name := c.service.FileField
	if name == "" {
		name = "file"
	}
	part, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {fmt.Sprintf(`form-data; name=%q; filename="speech.wav"`, name)},
		"Content-Type":        {"audio/wav"},
	})
	if err != nil {
		return Transcript{}, err
	}
	if _, err := part.Write(audio.WAV(req.Audio.Samples, req.Audio.Rate)); err != nil {
		return Transcript{}, err
	}
	if err := w.Close(); err != nil {
		return Transcript{}, err
	}
	u, err := c.endpoint(c.service.Path, false)
	if err != nil {
		return Transcript{}, err
	}
	resp, err := c.post(ctx, u, w.FormDataContentType(), &body, headers)
	if err != nil {
		return Transcript{}, err
	}
	defer resp.Body.Close()
	if stream && isEventStream(resp) {
		return c.transcriptEvents(ctx, resp.Body, partial)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponse+1))
	if len(raw) > maxJSONResponse {
		return Transcript{}, errors.New("the transcript is too large. Split the recording into shorter parts")
	}
	if err != nil {
		return Transcript{}, fmt.Errorf("the transcription answer stopped: %w", err)
	}
	return c.transcriptAnswer(raw)
}

func (c *Client) transcriptAnswer(raw []byte) (Transcript, error) {
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		// A plain-text answer is the transcript itself.
		return Transcript{Text: strings.TrimSpace(string(raw))}, nil
	}
	path := "text"
	if rule, ok := strings.CutPrefix(c.service.Response, "text:"); ok && rule != "" {
		path = rule
	}
	value, ok := lookup(doc, path)
	if !ok {
		if msg := errorMessage(raw); msg != "" {
			return Transcript{}, fmt.Errorf("the transcription service failed: %s", msg)
		}
		return Transcript{}, errors.New("the transcription service sent no text")
	}
	text, _ := value.(string)
	return Transcript{Text: strings.TrimSpace(text), Language: lookupString(doc, "language")}, nil
}

func (c *Client) transcriptEvents(ctx context.Context, body io.Reader, partial func(string)) (Transcript, error) {
	shape := c.service.Stream
	var text strings.Builder
	var final string
	err := readSSE(body, func(e sseEvent) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var doc any
		if json.Unmarshal(e.Data, &doc) != nil {
			return nil
		}
		switch {
		case shape.DoneEvent != "" && e.Name == shape.DoneEvent:
			if shape.Done != "" {
				final = lookupString(doc, shape.Done)
			}
			return io.EOF
		case shape.DeltaEvent == "" || e.Name == shape.DeltaEvent:
			if piece := lookupString(doc, shape.Delta); piece != "" {
				text.WriteString(piece)
				partial(text.String())
			}
		case e.Name == "error":
			return fmt.Errorf("the transcription service failed: %s", errorMessage(e.Data))
		}
		return nil
	})
	if err != nil {
		return Transcript{}, err
	}
	if final == "" {
		final = text.String()
	}
	return Transcript{Text: strings.TrimSpace(final)}, nil
}
