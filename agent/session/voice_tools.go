package session

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/agent/voice"
	"crude/internal/audio"
	"crude/types/setting"
	"crude/types/toolresult"
	"crude/types/voicelink"
	"crude/workspace/fileio"
)

// maxTranscribedFile bounds the audio file that an agent reads.
const maxTranscribedFile = 512 << 20

// voiceFormats are the file formats generate_speech writes, by extension.
var voiceFormats = map[string]string{".wav": "wav", ".mp3": "mp3", ".opus": "opus", ".ogg": "opus", ".flac": "flac", ".aac": "aac", ".m4a": "aac"}

// executeVoiceTool runs generate_speech and transcribe_audio with the
// person's voice choices and the session's own account owner.
func (s *Session) executeVoiceTool(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
	s.mu.Lock()
	settings := setting.CloneVoice(s.cfg.Voice)
	connections := &Config{AccountManager: s.cfg.AccountManager, Accounts: provider.CloneAccounts(s.cfg.Accounts)}
	preferred := s.cfg.ActiveDefaultCategory().AccountID
	s.mu.Unlock()
	accounts := connections.Accounts
	if connections.AccountManager != nil {
		accounts = connections.AccountManager.Snapshot()
	}
	kind, base := voice.Speech, settings.Speech
	if name == "transcribe_audio" {
		kind, base = voice.Transcription, settings.Transcription
	}
	request := setting.VoiceRoute{AccountID: getStrParam(params, "account_id"), Model: getStrParam(params, "model"), Voice: getStrParam(params, "voice"), Style: getStrParam(params, "style")}
	if speed, ok := params["speed"].(float64); ok {
		request.Speed = speed
	}
	choice, err := voice.Choose(kind, voice.Overlay(base, request), accounts, preferred, time.Now())
	if err != nil {
		return tools.ToolResult{Content: err.Error(), Outcome: toolresult.Outcome{State: toolresult.Failed, Code: "voice_unavailable"}}, nil
	}
	connection, err := connections.ConnectionProvider(choice.AccountID)
	if err != nil {
		return tools.ToolResult{}, errors.New(voice.PublicError(err))
	}
	client, err := voice.Open(connection, choice.Service)
	if err != nil {
		return tools.ToolResult{}, errors.New(voice.PublicError(err))
	}
	if name == "transcribe_audio" {
		return transcribeFile(ctx, client, choice, params, settings.Language)
	}
	return s.speakToFile(ctx, client, choice, params)
}

func (s *Session) speakToFile(ctx context.Context, client *voice.Client, choice voice.Choice, params map[string]any) (tools.ToolResult, error) {
	path := getStrParam(params, "path")
	lines, err := spokenLines(params)
	if err != nil {
		return tools.ToolResult{}, err
	}
	format, err := audioFormat(path)
	if err != nil {
		return tools.ToolResult{}, err
	}
	commit, err := s.editor.PrepareBinaryWrite(path)
	if err != nil {
		return tools.ToolResult{}, err
	}
	request := func(line spokenLine) voice.SpeechRequest {
		return voice.SpeechRequest{Text: line.Text, Model: choice.Model, Voice: cmp.Or(line.Voice, choice.Voice), Style: cmp.Or(line.Style, choice.Style), Speed: cmp.Or(line.Speed, choice.Speed)}
	}
	var saved voice.Saved
	if len(lines) == 1 {
		saved, err = client.Save(ctx, request(lines[0]), format)
	} else {
		var clip audio.Clip
		if clip, err = speakLines(ctx, client, lines, request); err == nil {
			saved.Format = format
			if saved.Data, err = voice.Encode(ctx, clip, format); err != nil {
				return tools.ToolResult{}, err // says what the computer lacks
			}
		}
	}
	if err != nil {
		return tools.ToolResult{}, errors.New(voice.PublicError(err))
	}
	if err := s.commitAudio(ctx, commit, saved.Data); err != nil {
		return tools.ToolResult{}, err
	}
	length := ""
	if clip, err := audio.Decode(ctx, saved.Data, "audio/"+saved.Format); err == nil {
		length = fmt.Sprintf(", %.1f s", clip.Duration())
	}
	voices := []string{}
	for _, line := range lines {
		if name := cmp.Or(line.Voice, choice.Voice); !slices.Contains(voices, name) {
			voices = append(voices, name)
		}
	}
	return tools.ToolResult{Content: fmt.Sprintf("Saved %s (%s, %d bytes%s). Spoken by %s, model %s, voice %s.",
		path, saved.Format, len(saved.Data), length, choice.Account, choice.Model, strings.Join(voices, ", "))}, nil
}

// spokenLine is one line of a dialogue. Empty fields follow the call.
type spokenLine struct {
	Text    string  `json:"text"`
	Voice   string  `json:"voice"`
	Style   string  `json:"style"`
	Speed   float64 `json:"speed"`
	PauseMS *int    `json:"pause_ms"` // silence before the line
}

const (
	maxSpokenLines = 200
	linePause      = 350 // milliseconds between two speakers
	maxLinePause   = 60_000
)

// spokenLines reads text, or the lines of a dialogue.
func spokenLines(params map[string]any) ([]spokenLine, error) {
	text := strings.TrimSpace(getStrParam(params, "text"))
	if params["lines"] == nil {
		if text == "" {
			return nil, errors.New("generate_speech needs text, or lines with text")
		}
		return []spokenLine{{Text: text}}, nil
	}
	if text != "" {
		return nil, errors.New("give text or lines, not both")
	}
	var lines []spokenLine
	raw, err := json.Marshal(params["lines"])
	if err == nil {
		err = json.Unmarshal(raw, &lines)
	}
	if err != nil || len(lines) == 0 || len(lines) > maxSpokenLines {
		return nil, fmt.Errorf("lines must be 1 to %d objects with text, and optional voice, style, speed and pause_ms", maxSpokenLines)
	}
	for i := range lines {
		if lines[i].Text = strings.TrimSpace(lines[i].Text); lines[i].Text == "" {
			return nil, fmt.Errorf("line %d has no text", i+1)
		}
		if p := lines[i].PauseMS; p != nil && (*p < 0 || *p > maxLinePause) {
			return nil, fmt.Errorf("line %d: pause_ms must be 0 to %d", i+1, maxLinePause)
		}
	}
	return lines, nil
}

// speakLines speaks each line with its own voice into one clip.
func speakLines(ctx context.Context, client *voice.Client, lines []spokenLine, request func(spokenLine) voice.SpeechRequest) (audio.Clip, error) {
	clip := audio.Clip{Rate: audio.LinkRate}
	for i, line := range lines {
		pause := linePause
		if i == 0 {
			pause = 0
		}
		if line.PauseMS != nil {
			pause = *line.PauseMS
		}
		clip.Samples = append(clip.Samples, make([]int16, audio.SamplesIn(time.Duration(pause)*time.Millisecond, clip.Rate))...)
		var resampler *audio.Resampler
		err := client.Speak(ctx, request(line), func(samples []int16, rate int) error {
			if rate != clip.Rate {
				if resampler == nil {
					resampler = audio.NewResampler(rate, clip.Rate)
				}
				samples = resampler.Process(samples)
			}
			clip.Samples = append(clip.Samples, samples...)
			return nil
		})
		if err != nil {
			return audio.Clip{}, fmt.Errorf("line %d: %w", i+1, err)
		}
		if resampler != nil {
			clip.Samples = append(clip.Samples, resampler.Flush()...)
		}
	}
	return clip, nil
}

func audioFormat(path string) (string, error) {
	if path == "" {
		return "", errors.New("give the path of the audio file")
	}
	format, ok := voiceFormats[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return "", fmt.Errorf("%s has no audio extension; use .wav, .mp3, .opus, .ogg, .flac or .aac", filepath.Base(path))
	}
	return format, nil
}

func (s *Session) commitAudio(ctx context.Context, commit func(context.Context, []byte, fileio.MutationPrepare) error, data []byte) error {
	return commit(ctx, data, func(receipt fileio.MutationReceipt) (fileio.MutationComplete, error) {
		targets := make([]string, 0, len(receipt.Paths))
		for _, image := range receipt.Paths {
			targets = append(targets, image.Path)
		}
		if err := s.validateNoInvestigationMutation(targets); err != nil {
			return nil, err
		}
		return s.prepareHistoryMutation(ctx, receipt)
	})
}

// PrepareRecording checks path before the microphone opens. The returned
// function writes the recording there. A recording never replaces a file.
func (s *Session) PrepareRecording(path string) (func(context.Context, audio.Clip) (voicelink.Saved, error), error) {
	format, err := audioFormat(path)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("give an absolute path")
	}
	if _, err := os.Lstat(path); err == nil {
		return nil, fmt.Errorf("%s exists. Choose a new name", filepath.Base(path))
	}
	if err := s.validateNoInvestigationMutation([]string{path}); err != nil {
		return nil, err
	}
	commit, err := s.editor.PrepareBinaryWrite(path)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, clip audio.Clip) (voicelink.Saved, error) {
		data, err := voice.Encode(ctx, clip, format)
		if err != nil {
			return voicelink.Saved{}, err
		}
		if err := s.commitAudio(ctx, commit, data); err != nil {
			return voicelink.Saved{}, err
		}
		peak := audio.Silence
		for part := range slices.Chunk(clip.Samples, audio.FrameSamples) {
			peak = max(peak, audio.Level(part))
		}
		return voicelink.Saved{Path: path, Seconds: math.Round(clip.Duration()*10) / 10, Bytes: len(data), Peak: math.Round(peak)}, nil
	}, nil
}

// ReadAudio reads the audio of a file.
func (s *Session) ReadAudio(ctx context.Context, path string) (audio.Clip, error) {
	return readAudio(ctx, path)
}

// voiceControlInput gives a voice command the absolute path of its file in the
// checkout of the calling agent, where a recording must stay.
func (s *Session) voiceControlInput(live *turnloop.Agent, command string, raw json.RawMessage) (json.RawMessage, error) {
	var input map[string]any
	if json.Unmarshal(raw, &input) != nil || getStrParam(input, "path") == "" {
		return raw, nil
	}
	root := s.WorkDir()
	if live.Depth > 0 && s.subAgentSup != nil {
		if handle, ok := s.subAgentSup.Manager().Active(live.AgentID); ok && handle.Spec.ExecutionRoot != "" {
			root = handle.Spec.ExecutionRoot
		}
	}
	path := getStrParam(input, "path")
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	if command != "voice.play" && root != s.WorkDir() {
		if err := validateExecutionWriteTargets(root, s.TempDir(), []string{path}); err != nil {
			return nil, err
		}
	}
	input["path"] = filepath.Clean(path)
	return json.Marshal(input)
}

func transcribeFile(ctx context.Context, client *voice.Client, choice voice.Choice, params map[string]any, language string) (tools.ToolResult, error) {
	path := getStrParam(params, "path")
	clip, err := readAudio(ctx, path)
	if err != nil {
		return tools.ToolResult{}, fmt.Errorf("transcribe_audio: %w", err)
	}
	transcript, err := client.Transcribe(ctx, voice.TranscriptionRequest{Audio: clip, Model: choice.Model,
		Language: cmp.Or(getStrParam(params, "language"), language), Prompt: getStrParam(params, "vocabulary")}, nil)
	if err != nil {
		return tools.ToolResult{}, errors.New(voice.PublicError(err))
	}
	if strings.TrimSpace(transcript.Text) == "" {
		return tools.ToolResult{Content: fmt.Sprintf("No speech found in %s (%.1f s).", path, clip.Duration())}, nil
	}
	return tools.ToolResult{Content: fmt.Sprintf("Transcript of %s (%.1f s, %s, model %s):\n\n%s", path, clip.Duration(), choice.Account, choice.Model, transcript.Text)}, nil
}

func readAudio(ctx context.Context, path string) (audio.Clip, error) {
	info, err := os.Stat(path)
	if err != nil {
		return audio.Clip{}, err
	}
	if !info.Mode().IsRegular() {
		return audio.Clip{}, errors.New("choose a regular audio or video file")
	}
	if info.Size() > maxTranscribedFile {
		return audio.Clip{}, fmt.Errorf("%s is larger than %d MB", filepath.Base(path), maxTranscribedFile>>20)
	}
	f, err := os.Open(path)
	if err != nil {
		return audio.Clip{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxTranscribedFile+1))
	if err != nil {
		return audio.Clip{}, err
	}
	if len(data) > maxTranscribedFile {
		return audio.Clip{}, errors.New("the recording grew during the read. Split it into shorter recordings")
	}
	clip, err := audio.Decode(ctx, data, "")
	if err != nil {
		return audio.Clip{}, fmt.Errorf("could not read the audio of %s: %w", filepath.Base(path), err)
	}
	return clip, nil
}

// VoiceLimit returns the largest recording the active agent can hear, or zero.
func (s *Session) VoiceLimit(agentID string) int64 {
	limit, _ := s.voiceInput(agentID)
	return limit
}

// voiceInput returns that limit, and if the agent's connection carries Ogg.
func (s *Session) voiceInput(agentID string) (limit int64, ogg bool) {
	s.mu.Lock()
	if s.incognito || s.cfg == nil || !s.cfg.Voice.SendsVoice() {
		s.mu.Unlock()
		return 0, false
	}
	cfg := copyConfig(s.cfg)
	s.mu.Unlock()
	if s.runtimeProfile != nil {
		cfg = s.runtimeProfile.EffectiveConfig(agentID)
	}
	if cfg == nil {
		return 0, false
	}
	category := cfg.ActiveDefaultCategory()
	connection, err := cfg.providerForCategory(category)
	if err != nil {
		return 0, false
	}
	policy := &tools.MediaReadPolicy{Model: category.Model, Standard: connection.ProtocolID(), Modalities: category.ModelModalities}
	if policy.Admits(provider.ModalityAudio, "audio/wav") != nil {
		return 0, false
	}
	return provider.MaxImageFileSizeFor(category.Model), policy.Admits(provider.ModalityAudio, "audio/ogg") == nil
}

// VoiceForAgent is a spoken turn as the agent's model takes it, with the
// extension of its file. It is empty when the model or its connection carries
// no recordings, or none of this length. A request can carry every recording
// of a call, and on a slow network the work waits for them, so each is small.
func (s *Session) VoiceForAgent(agentID string, clip audio.Clip) (data []byte, extension string) {
	const rate = 16000 // what speech models hear
	limit, ogg := s.voiceInput(agentID)
	if ogg {
		data, _ = audio.OggOpus(clip.At(rate))
		extension = ".ogg"
	}
	if len(data) == 0 {
		data, extension = audio.WAV(clip.At(rate).Samples, rate), ".wav"
	}
	if int64(len(data)) > limit {
		return nil, ""
	}
	return data, extension
}
