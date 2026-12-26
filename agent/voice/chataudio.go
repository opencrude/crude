package voice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"crude/agent/prompt"
	"crude/internal/audio"
)

// Chat completions with audio: models that speak (modalities text and audio)
// and models that hear (input_audio parts). Several services serve their
// speech and transcription models only this way.

func (c *Client) chatSpeak(ctx context.Context, req SpeechRequest, sink Sink) error {
	format := "pcm16"
	if c.service.PCM != nil {
		format = c.service.PCM.Format
	}
	var messages []map[string]any
	if c.service.TextRole == "assistant" {
		// These speech models read the assistant turn aloud; a user turn may
		// describe the delivery.
		messages = []map[string]any{
			{"role": "user", "content": strings.TrimSpace(req.Style)},
			{"role": "assistant", "content": req.Text},
		}
	} else {
		messages = []map[string]any{
			{"role": "system", "content": prompt.VoiceReadAloud(req.Style)},
			{"role": "user", "content": req.Text},
		}
	}
	body := map[string]any{
		"model":      req.Model,
		"modalities": []string{"text", "audio"},
		"audio":      map[string]any{"voice": req.Voice, "format": format},
		"messages":   messages,
		"stream":     true,
	}
	u, err := c.endpoint(c.service.Path, false)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := c.post(ctx, u, "application/json", bytes.NewReader(encoded), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var chunk struct {
		Choices []struct {
			Delta struct {
				Audio *struct {
					Data string `json:"data"`
				} `json:"audio"`
			} `json:"delta"`
		} `json:"choices"`
	}
	return readSSE(resp.Body, func(e sseEvent) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		chunk.Choices = nil
		if json.Unmarshal(e.Data, &chunk) != nil {
			return nil
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Audio == nil || choice.Delta.Audio.Data == "" {
				continue
			}
			data, err := base64.StdEncoding.DecodeString(choice.Delta.Audio.Data)
			if err != nil {
				return fmt.Errorf("the speech model sent audio Crude cannot read: %w", err)
			}
			samples, rate := c.service.pcm(data)
			if err := sink(samples, rate); err != nil {
				return err
			}
		}
		return nil
	})
}

func (c *Client) chatTranscribe(ctx context.Context, req TranscriptionRequest) (Transcript, error) {
	wav := audio.WAV(req.Audio.Samples, req.Audio.Rate)
	content := []map[string]any{{
		"type":        "input_audio",
		"input_audio": map[string]any{"data": "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav), "format": "wav"},
	}}
	messages := []map[string]any{}
	if strings.TrimSpace(req.Prompt) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": prompt.VoiceTranscribe(req.Prompt)})
	}
	messages = append(messages, map[string]any{"role": "user", "content": content})
	body := map[string]any{"model": req.Model, "messages": messages, "stream": false}
	if req.Language != "" {
		body["asr_options"] = map[string]any{"language": req.Language}
	}
	u, err := c.endpoint(c.service.Path, false)
	if err != nil {
		return Transcript{}, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return Transcript{}, err
	}
	resp, err := c.post(ctx, u, "application/json", bytes.NewReader(encoded), nil)
	if err != nil {
		return Transcript{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponse))
	if err != nil {
		return Transcript{}, err
	}
	var answer struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &answer) != nil || len(answer.Choices) == 0 {
		return Transcript{}, fmt.Errorf("the transcription model sent an answer Crude cannot read")
	}
	return Transcript{Text: strings.TrimSpace(chatText(answer.Choices[0].Message.Content))}, nil
}

// chatText reads message content that is a string or a list of text parts.
func chatText(content any) string {
	switch t := content.(type) {
	case string:
		return t
	case []any:
		var b strings.Builder
		for _, part := range t {
			if m, ok := part.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					b.WriteString(s)
				}
			}
		}
		return b.String()
	}
	return ""
}
