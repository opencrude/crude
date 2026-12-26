package voice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"crude/agent/prompt"
	"crude/internal/audio"
)

// Gemini speech and transcription through generateContent. Speech models
// answer with 24 kHz 16-bit PCM in inlineData; Gemini labels it
// "audio/L16;codec=pcm;rate=24000" but sends little-endian samples, as its
// own examples write them straight into a WAVE file.

func (c *Client) geminiURL(model string, stream bool) (*url.URL, error) {
	method := ":generateContent"
	if stream {
		method = ":streamGenerateContent"
	}
	u, err := c.endpoint(strings.TrimRight(c.service.Path, "/")+"/"+url.PathEscape(model)+method, false)
	if err != nil {
		return nil, err
	}
	if stream {
		q := u.Query()
		q.Set("alt", "sse")
		u.RawQuery = q.Encode()
	}
	return u, nil
}

type geminiAnswer struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text       string `json:"text"`
				InlineData *struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
				AudioTranscription *struct {
					Words []struct {
						Word string `json:"word"`
					} `json:"words"`
				} `json:"audioTranscription"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
}

func (c *Client) geminiSpeak(ctx context.Context, req SpeechRequest, sink Sink) error {
	text := req.Text
	if c.service.StyleFor(req.Model) == "prompt" {
		text = prompt.VoiceStyledText(req.Style, text)
	}
	body := map[string]any{
		"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": text}}}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig": map[string]any{
				"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": req.Voice}},
			},
		},
	}
	u, err := c.geminiURL(req.Model, true)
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
	spoke := false
	err = readSSE(resp.Body, func(e sseEvent) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var answer geminiAnswer
		if json.Unmarshal(e.Data, &answer) != nil {
			return nil
		}
		if answer.PromptFeedback != nil && answer.PromptFeedback.BlockReason != "" {
			return fmt.Errorf("the Gemini service declined to speak this text (%s)", answer.PromptFeedback.BlockReason)
		}
		for _, candidate := range answer.Candidates {
			for _, part := range candidate.Content.Parts {
				if part.InlineData == nil || part.InlineData.Data == "" {
					continue
				}
				data, err := base64.StdEncoding.DecodeString(part.InlineData.Data)
				if err != nil {
					return fmt.Errorf("the Gemini service sent audio that Crude cannot read: %w", err)
				}
				samples, rate, err := geminiPCM(data, part.InlineData.MimeType)
				if err != nil {
					return err
				}
				spoke = true
				if err := sink(samples, rate); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil && !spoke {
		return errors.New("the Gemini service sent no audio. Check that the speech model is a TTS model in Settings > Voice")
	}
	return err
}

func geminiPCM(data []byte, mime string) ([]int16, int, error) {
	if audio.IsWAV(data) {
		clip, err := audio.DecodeWAV(data)
		return clip.Samples, clip.Rate, err
	}
	rate := 24000
	if _, params, ok := strings.Cut(strings.ToLower(mime), ";"); ok {
		for p := range strings.SplitSeq(params, ";") {
			if key, value, ok := strings.Cut(strings.TrimSpace(p), "="); ok && key == "rate" {
				if _, err := fmt.Sscanf(value, "%d", &rate); err != nil || rate <= 0 || rate > 192000 {
					return nil, 0, fmt.Errorf("the Gemini service sent audio at an unknown rate %q", value)
				}
			}
		}
	}
	return audio.Samples(data), rate, nil
}

func (c *Client) geminiTranscribe(ctx context.Context, req TranscriptionRequest) (Transcript, error) {
	wav := audio.WAV(req.Audio.Samples, req.Audio.Rate)
	parts := []any{map[string]any{"inlineData": map[string]any{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(wav)}}}
	config := map[string]any{}
	if strings.Contains(req.Model, "transcribe") {
		// Transcription models take their options as configuration.
		options := map[string]any{}
		if req.Language != "" {
			options["languageCodes"] = []string{req.Language}
		}
		if words := vocabulary(req.Prompt); len(words) > 0 {
			options["customVocabulary"] = words
		}
		config["audioTranscriptionConfig"] = options
	} else {
		parts = append(parts, map[string]any{"text": prompt.VoiceTranscribe(req.Prompt)})
	}
	body := map[string]any{"contents": []any{map[string]any{"role": "user", "parts": parts}}}
	if len(config) > 0 {
		body["generationConfig"] = config
	}
	u, err := c.geminiURL(req.Model, false)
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
	var answer geminiAnswer
	if json.Unmarshal(raw, &answer) != nil {
		return Transcript{}, errors.New("the Gemini service sent an answer that Crude cannot read")
	}
	var b strings.Builder
	for _, candidate := range answer.Candidates {
		for _, part := range candidate.Content.Parts {
			b.WriteString(part.Text)
			if part.AudioTranscription != nil {
				for i, w := range part.AudioTranscription.Words {
					if i > 0 || b.Len() > 0 {
						b.WriteByte(' ')
					}
					b.WriteString(w.Word)
				}
			}
		}
	}
	return Transcript{Text: strings.TrimSpace(b.String())}, nil
}

// vocabulary splits a prompt of names and terms into words for services that
// take a word list, at most 1000.
func vocabulary(prompt string) []string {
	var words []string
	for _, field := range strings.FieldsFunc(prompt, func(r rune) bool { return r == ',' || r == '\n' || r == ';' }) {
		if field = strings.TrimSpace(field); field != "" && len(words) < 1000 {
			words = append(words, field)
		}
	}
	return words
}
