package voice

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/internal/audio"
	"crude/internal/mediapipe"
	"crude/text/mdsyntax"
)

// Speak streams the speech of req to sink as it arrives. Text longer than
// one request allows is spoken in order, split at sentence ends.
func (c *Client) Speak(ctx context.Context, req SpeechRequest, sink Sink) error {
	if c.service.Kind != Speech {
		return ErrUnsupported
	}
	req.Model = c.model(req.Model)
	if req.Model == "" {
		return fmt.Errorf("choose a speech model for %s in Settings > Voice", c.account.Name)
	}
	req.Voice = c.voice(req.Voice, req.Model)
	if strings.TrimSpace(req.Text) == "" {
		return nil
	}
	if c.service.Wire == WireRealtime || c.service.Wire == WireWebRTC {
		return c.sessionSpeak(ctx, req, sink)
	}
	for _, part := range SplitText(req.Text, c.service.MaxText) {
		one := req
		one.Text = part
		var err error
		switch c.service.Wire {
		case WireREST:
			err = c.restSpeak(ctx, one, sink)
		case WireChatAudio:
			err = c.chatSpeak(ctx, one, sink)
		case WireGemini:
			err = c.geminiSpeak(ctx, one, sink)
		default:
			err = ErrUnsupported
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Save returns req as an encoded file in format ("mp3", "wav", "opus",
// "flac", "aac"). The service encodes it when it can do so in one request;
// otherwise Crude encodes the streamed speech (WAVE in process, other
// formats with FFmpeg).
func (c *Client) Save(ctx context.Context, req SpeechRequest, format string) (Saved, error) {
	format = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(format), "."))
	if format == "" {
		format = "wav"
	}
	req.Model = c.model(req.Model)
	req.Voice = c.voice(req.Voice, req.Model)
	if c.service.Wire == WireREST && slices.Contains(c.service.Files, format) &&
		len(SplitText(req.Text, c.service.MaxText)) == 1 {
		data, err := c.restSave(ctx, req, format)
		// A failed response can follow a billable request. Do not silently
		// synthesize the same text twice. Unsupported formats are handled below.
		if err != nil {
			return Saved{}, err
		}
		return Saved{Data: data, Format: format}, nil
	}
	clip := audio.Clip{Rate: audio.LinkRate}
	err := c.Speak(ctx, req, func(samples []int16, rate int) error {
		if rate != clip.Rate {
			if len(clip.Samples) == 0 {
				clip.Rate = rate
			} else {
				samples = audio.Resample(samples, rate, clip.Rate)
			}
		}
		clip.Samples = append(clip.Samples, samples...)
		return nil
	})
	if err != nil {
		return Saved{}, err
	}
	data, err := Encode(ctx, clip, format)
	if err != nil {
		return Saved{}, err
	}
	return Saved{Data: data, Format: format}, nil
}

// Encode writes a clip as a file in format: WAVE in process, other formats
// with FFmpeg on this computer.
func Encode(ctx context.Context, clip audio.Clip, format string) ([]byte, error) {
	wav := audio.WAV(clip.Samples, clip.Rate)
	var args []string
	switch format {
	case "wav":
		return wav, nil
	case "mp3":
		args = []string{"-c:a", "libmp3lame", "-q:a", "3", "-f", "mp3"}
	case "opus", "ogg":
		args = []string{"-c:a", "libopus", "-b:a", "48k", "-f", "ogg"}
	case "flac":
		args = []string{"-c:a", "flac", "-f", "flac"}
	case "aac", "m4a":
		args = []string{"-c:a", "aac", "-b:a", "96k", "-f", "adts"}
	default:
		return nil, fmt.Errorf("cannot save speech as %q. Use wav, mp3, opus, flac or aac", format)
	}
	out, err := mediapipe.Run(ctx, false, "wav", wav, audio.MaxDecoded, append([]string{"-vn"}, append(args, "pipe:1")...)...)
	if err != nil {
		return nil, fmt.Errorf("could not encode %s (%v). Save as wav, or install FFmpeg on the core's computer", format, err)
	}
	return out, nil
}

// pcm decodes raw service audio in the service's PCM shape.
func (s Service) pcm(data []byte) ([]int16, int) {
	shape := s.PCM
	if shape == nil {
		shape = &PCMShape{Rate: audio.LinkRate}
	}
	if shape.Encoding == "f32le" {
		return audio.Float32LE(data), shape.Rate
	}
	return audio.Samples(data), shape.Rate
}

// speechAudio turns one answer's audio bytes into samples: a WAVE file, any
// container Crude decodes, or the service's raw PCM.
func (s Service) speechAudio(ctx context.Context, data []byte, mime string) ([]int16, int, error) {
	if audio.IsWAV(data) {
		clip, err := audio.DecodeWAV(data)
		return clip.Samples, clip.Rate, err
	}
	if s.PCM == nil || (mime != "" && !strings.Contains(mime, "pcm") && !strings.Contains(mime, "octet-stream") && strings.HasPrefix(mime, "audio/")) {
		clip, err := audio.Decode(ctx, data, mime)
		return clip.Samples, clip.Rate, err
	}
	samples, rate := s.pcm(data)
	return samples, rate, nil
}

// SplitText cuts text into parts of at most limit characters, at sentence
// ends where it can, then at clause ends, then at spaces. A limit of zero
// or less returns the text as one part.
func SplitText(text string, limit int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}
	var parts []string
	for text != "" {
		if utf8.RuneCountInString(text) <= limit {
			parts = append(parts, text)
			break
		}
		cut := cutPoint(text, limit)
		parts = append(parts, strings.TrimSpace(text[:cut]))
		text = strings.TrimSpace(text[cut:])
	}
	return parts
}

func cutPoint(text string, limit int) int {
	end, n := len(text), 0
	for i := range text {
		if n == limit {
			end = i
			break
		}
		n++
	}
	window := text[:end]
	for _, marks := range []string{".!?。！？\n", ";:,，、", " \t"} {
		best := -1
		for i, r := range window {
			if strings.ContainsRune(marks, r) && i > len(window)/3 {
				best = i + utf8.RuneLen(r)
			}
		}
		if best > 0 {
			return best
		}
	}
	return end
}

// Sentences collects streamed text and releases each complete sentence, so
// speech can start before a long reply is finished. Text inside a code fence
// never ends a sentence; Speakable then leaves the code out.
type Sentences struct {
	pending string
	scanned int // bytes of pending already examined
	fence   bool
}

// Add appends streamed text and returns the sentences it completed.
func (s *Sentences) Add(text string) []string {
	s.pending += text
	var out []string
	start := 0
	i := s.scanned
	for i < len(s.pending) {
		rest := s.pending[i:]
		if strings.HasPrefix(rest, "```") {
			s.fence = !s.fence
			i += 3
			continue
		}
		if rest == "`" || rest == "``" {
			break // a fence may be arriving
		}
		r, size := utf8.DecodeRuneInString(rest)
		next := i + size
		if !s.fence {
			end := false
			switch {
			case r == '\n' || strings.ContainsRune("。！？", r):
				end = true
			case strings.ContainsRune(".!?", r):
				if next == len(s.pending) {
					// "3." may continue as "3.5"; wait for the next piece.
					i = next - size
					goto done
				}
				end = unicode.IsSpace(rune(s.pending[next]))
			}
			if end {
				if sentence := Speakable(s.pending[start:next]); sentence != "" {
					out = append(out, sentence)
				}
				start = next
			}
		}
		i = next
	}
done:
	s.pending = s.pending[start:]
	s.scanned = i - start
	return out
}

// Flush returns the text left at the end of the stream.
func (s *Sentences) Flush() []string {
	rest := Speakable(s.pending)
	*s = Sentences{}
	if rest == "" {
		return nil
	}
	return []string{rest}
}

// SpokenFrom is where the sentence in said starts in text, or -1. said is what
// a speaker reported (one sentence, or several that it said at once), so a new
// call can go on with the words that the person did not hear.
func SpokenFrom(text, said string) int {
	if said == "" {
		return -1
	}
	var sentences Sentences
	start, found := 0, -1
	check := func(done []string, next int) {
		for _, sentence := range done {
			if strings.HasPrefix(said, sentence) {
				found = start
			}
			start = next
		}
	}
	for i, r := range text {
		check(sentences.Add(string(r)), i)
	}
	check(sentences.Flush(), len(text))
	return found
}

// speechMarkup is the Markdown that speech reads. Dollar signs stay: they are
// prices more often than TeX.
var speechMarkup = mdsyntax.Options{TaskLists: true, Strikethrough: true, Autolinks: true, SpacedPaths: true}

// speechMarks removes markup whose other half is in another sentence.
var speechMarks = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "")

// Speakable turns Markdown into the words a listener should hear: code
// blocks, tables and images are left out, links read as their text, and list
// marks, headings and emphasis are removed. A reply arrives in sentences, so
// each line is read by itself.
func Speakable(markdown string) string {
	var b strings.Builder
	fence := false
	for line := range strings.SplitSeq(markdown, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = !fence
			continue
		}
		if fence || strings.HasPrefix(line, "|") {
			continue
		}
		b.WriteByte(' ')
		mdsyntax.Parse(line, speechMarkup).Walk(func(n *mdsyntax.Node) bool {
			switch n.Kind {
			case mdsyntax.Image:
				return false
			case mdsyntax.List:
				if n.Ordered {
					b.WriteString(line[n.Children[0].Marker.Start:n.Children[0].Marker.End])
					b.WriteByte(' ')
				}
			case mdsyntax.HTMLBlock:
				b.WriteString(line[n.Start:n.End])
			case mdsyntax.Text:
				b.WriteString(speechMarks.Replace(n.Literal))
			case mdsyntax.CodeSpan, mdsyntax.Autolink, mdsyntax.RawHTML:
				b.WriteString(n.Literal)
			}
			return true
		})
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
