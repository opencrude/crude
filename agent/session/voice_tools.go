package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/voice"
	"crude/internal/audio"
	"crude/types/setting"
	"crude/types/toolresult"
	"crude/workspace/fileio"
)

// maxTranscribedFile bounds the recording transcribe_audio reads.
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
	request := setting.VoiceRoute{Model: getStrParam(params, "model"), Voice: getStrParam(params, "voice"), Style: getStrParam(params, "style")}
	if speed, ok := params["speed"].(float64); ok {
		request.Speed = speed
	}
	choice, err := voice.Choose(kind, voice.Overlay(base, request), accounts, preferred, time.Now())
	if err != nil {
		return tools.ToolResult{Content: err.Error(), Outcome: toolresult.Outcome{State: toolresult.Failed, Code: "voice_unavailable"}}, nil
	}
	connection, err := connections.ConnectionProvider(choice.AccountID)
	if err != nil {
		return tools.ToolResult{}, fmt.Errorf("the voice account is unavailable: %w", err)
	}
	client, err := voice.Open(connection, choice.Service)
	if err != nil {
		return tools.ToolResult{}, err
	}
	if name == "transcribe_audio" {
		return transcribeFile(ctx, client, choice, params)
	}
	return speakToFile(ctx, client, choice, params)
}

func speakToFile(ctx context.Context, client *voice.Client, choice voice.Choice, params map[string]any) (tools.ToolResult, error) {
	text, path := strings.TrimSpace(getStrParam(params, "text")), getStrParam(params, "path")
	if text == "" || path == "" {
		return tools.ToolResult{}, errors.New("generate_speech needs text and path")
	}
	format, ok := voiceFormats[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return tools.ToolResult{}, fmt.Errorf("generate_speech: %s has no audio extension; use .wav, .mp3, .opus, .ogg, .flac or .aac", filepath.Base(path))
	}
	saved, err := client.Save(ctx, voice.SpeechRequest{Text: text, Model: choice.Model, Voice: choice.Voice, Style: choice.Style, Speed: choice.Speed}, format)
	if err != nil {
		return tools.ToolResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return tools.ToolResult{}, err
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return tools.ToolResult{}, err
	}
	err = fileio.WriteAtomicChecked(path, saved.Data, 0o644, nil)
	unlock()
	if err != nil {
		return tools.ToolResult{}, err
	}
	length := ""
	if clip, err := audio.Decode(ctx, saved.Data, "audio/"+saved.Format); err == nil {
		length = fmt.Sprintf(", %.1f s", clip.Duration())
	}
	return tools.ToolResult{Content: fmt.Sprintf("Saved %s (%s, %d bytes%s). Spoken by %s, model %s, voice %s.",
		path, saved.Format, len(saved.Data), length, choice.Account, choice.Model, choice.Voice)}, nil
}

func transcribeFile(ctx context.Context, client *voice.Client, choice voice.Choice, params map[string]any) (tools.ToolResult, error) {
	path := getStrParam(params, "path")
	info, err := os.Stat(path)
	if err != nil {
		return tools.ToolResult{}, err
	}
	if info.Size() > maxTranscribedFile {
		return tools.ToolResult{}, fmt.Errorf("transcribe_audio: %s is larger than %d MB", filepath.Base(path), maxTranscribedFile>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return tools.ToolResult{}, err
	}
	clip, err := audio.Decode(ctx, data, "")
	if err != nil {
		return tools.ToolResult{}, fmt.Errorf("transcribe_audio: could not read the audio of %s: %w", filepath.Base(path), err)
	}
	transcript, err := client.Transcribe(ctx, voice.TranscriptionRequest{Audio: clip, Model: choice.Model,
		Language: getStrParam(params, "language"), Prompt: getStrParam(params, "vocabulary")}, nil)
	if err != nil {
		return tools.ToolResult{}, err
	}
	if strings.TrimSpace(transcript.Text) == "" {
		return tools.ToolResult{Content: fmt.Sprintf("No speech found in %s (%.1f s).", path, clip.Duration())}, nil
	}
	return tools.ToolResult{Content: fmt.Sprintf("Transcript of %s (%.1f s, %s, model %s):\n\n%s", path, clip.Duration(), choice.Account, choice.Model, transcript.Text)}, nil
}
