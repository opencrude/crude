package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/agent/voice"
	"crude/internal/audio"
	"crude/types/setting"
	"crude/types/voicelink"
	"crude/workspace/promptrefs"
)

// VoicePlan is a voice activity resolved against Settings > Voice and the
// live accounts. PlanVoice reads workspace state and runs on the workspace's
// owner goroutine; Open does the network work and runs on any goroutine.
type VoicePlan struct {
	start     voicelink.Start
	language  string
	agentName string
	dialogue  *session.Session
	// Exactly one of realtime, speech (alone) and transcription (alone or
	// with speech, for a relay conversation) is set.
	realtime *voice.Choice
	// reread has the recording of a turn that the live service lost in part.
	reread        *voice.Choice
	speech        *voice.Choice
	transcription *voice.Choice
	connector     voiceConnector
	files         *session.Session // reads and writes the files of listen and play
	// keep stores a spoken turn for an agent that can hear. It runs off the
	// owner goroutine.
	keep func(context.Context, audio.Clip) string
}

// VoiceActivity is an opened voice activity: what the device is told runs
// it, and the runner that holds it until the device leaves.
type VoiceActivity struct {
	Ready voicelink.Ready
	Run   func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error
	close func() error
}

// Close releases the provider even when the shell leaves before Ready.
func (a VoiceActivity) Close() {
	if a.close != nil {
		_ = a.close()
	}
}

// PlanVoice resolves a voice activity. It reads settings and accounts at the
// moment of the request; nothing is cached between activities.
func (w *Workspace) PlanVoice(start voicelink.Start) (VoicePlan, error) {
	settings := w.EffectiveAppSettings().Voice
	accounts := w.AllAccounts()
	preferred := ""
	if start.AgentID != "" {
		preferred = w.AgentModelIdentity(start.AgentID).AccountID
	}
	plan := VoicePlan{start: start, language: settings.Language, connector: w.voiceConnector(accounts)}
	now := time.Now()
	switch start.Activity {
	case voicelink.ActivitySpeak:
		choice, err := voice.Choose(voice.Speech, voice.Overlay(settings.Speech, start.Route), accounts, preferred, now)
		if err != nil {
			return VoicePlan{}, err
		}
		plan.speech = &choice
	case voicelink.ActivityTranscribe:
		choice, err := voice.Choose(voice.Transcription, voice.Overlay(settings.Transcription, start.Route), accounts, preferred, now)
		if err != nil {
			return VoicePlan{}, err
		}
		plan.transcription = &choice
	case voicelink.ActivityConverse:
		if start.Engine != "" {
			if start.Engine != setting.VoiceEngineRealtime && start.Engine != setting.VoiceEngineRelay {
				return VoicePlan{}, errors.New("choose live audio or separate services")
			}
			settings.Engine = start.Engine
		}
		settings.Turns = setting.VoiceTurnsHandsFree
		if start.PushToTalk {
			settings.Turns = setting.VoiceTurnsPushToTalk
		}
		settings.Conversation = voice.Overlay(settings.Conversation, start.Route)
		choices, err := voice.ChooseConversation(settings, accounts, preferred, now)
		if err != nil {
			return VoicePlan{}, err
		}
		plan.realtime, plan.transcription, plan.speech = choices.Realtime, choices.Transcription, choices.Speech
		if live := plan.realtime; live != nil {
			// The speech goes to the service that has it already, or to the one
			// that the person chose.
			choice, err := voice.Choose(voice.Transcription, settings.Transcription, accounts, live.AccountID, now)
			if err == nil && (choice.AccountID == live.AccountID || settings.Transcription.AccountID != "") {
				plan.reread = &choice
			}
		}
		plan.agentName = w.AgentNameFor(start.AgentID)
		if owner := w.SessionForAgent(start.AgentID); owner != nil {
			backend := w.BackendSession(owner.SessionID)
			if owner.AgentID == start.AgentID {
				plan.dialogue = backend
			}
			if !owner.Incognito && settings.SendsVoice() {
				plan.keep = keepVoice(backend, owner.RefStore, start.AgentID)
			}
		}
	case voicelink.ActivityListen, voicelink.ActivityPlay:
		if start.Transcribe {
			choice, err := voice.Choose(voice.Transcription, voice.Overlay(settings.Transcription, start.Route), accounts, preferred, now)
			if err != nil {
				return VoicePlan{}, err
			}
			plan.transcription = &choice
		}
		if start.Path != "" {
			if owner := w.SessionForAgent(start.AgentID); owner != nil {
				plan.files = w.BackendSession(owner.SessionID)
			}
			if plan.files == nil {
				return VoicePlan{}, errors.New("the agent's session is not open")
			}
		}
		if plan.files == nil && (plan.transcription == nil || start.Activity == voicelink.ActivityPlay) {
			return VoicePlan{}, errors.New("nothing to do with the sound. Give a path, or ask for a transcript")
		}
	default:
		return VoicePlan{}, errors.New("unknown voice activity")
	}
	return plan, nil
}

// Open connects the plan's services.
func (p VoicePlan) Open(ctx context.Context) (VoiceActivity, error) {
	activity, err := p.open(ctx)
	if err != nil {
		return VoiceActivity{}, errors.New(voice.PublicError(err))
	}
	return activity, nil
}

func (p VoicePlan) open(ctx context.Context) (VoiceActivity, error) {
	transcription := voice.TranscriptionOptions{
		Request:    voice.TranscriptionRequest{Language: p.language, Prompt: p.start.Prompt},
		PushToTalk: p.start.PushToTalk,
		Turns:      audio.Turns{Silence: time.Duration(p.start.PauseMS) * time.Millisecond},
	}
	switch p.start.Activity {
	case voicelink.ActivityListen:
		return p.openListen(transcription)
	case voicelink.ActivityPlay:
		clip, err := p.files.ReadAudio(ctx, p.start.Path)
		if err != nil {
			return VoiceActivity{}, voice.PlainError(err.Error())
		}
		return VoiceActivity{
			Ready: voicelink.Ready{Account: "Crude", Speaks: true},
			Run: func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error {
				return voice.RunPlay(ctx, clip, up, down)
			},
		}, nil
	}
	switch {
	case p.realtime != nil:
		return p.openRealtime(ctx)
	case p.transcription != nil:
		client, err := p.connector.client(*p.transcription)
		if err != nil {
			return VoiceActivity{}, err
		}
		transcription.Request.Model = p.transcription.Model
		if p.start.Activity == voicelink.ActivityTranscribe {
			return VoiceActivity{
				Ready: readyFor(*p.transcription),
				Run: func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error {
					return voice.RunTranscription(ctx, client, transcription, up, down)
				},
			}, nil
		}
		transcription.Keep = p.keep
		return p.openRelay(ctx, client, transcription)
	case p.speech != nil:
		utterances, err := p.connector.utterances(ctx, *p.speech)
		if err != nil {
			return VoiceActivity{}, err
		}
		return VoiceActivity{
			Ready: readyFor(*p.speech), close: utterances.Close,
			Run: func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error {
				return voice.RunSpeech(ctx, utterances, up, down)
			},
		}, nil
	}
	return VoiceActivity{}, errors.New("unknown voice activity")
}

// keepVoice saves each turn beside the session and names it as a reference, so
// the agent's prompt carries it as any attached recording. A problem costs only
// the recording: the transcript still goes.
func keepVoice(backend *session.Session, references promptrefs.SessionStore, agentID string) func(context.Context, audio.Clip) string {
	if backend == nil || references == nil || backend.VoiceLimit(agentID) == 0 {
		return nil
	}
	return func(ctx context.Context, clip audio.Clip) string {
		data, extension := backend.VoiceForAgent(agentID, clip)
		if len(data) == 0 {
			return ""
		}
		folder := filepath.Join(backend.SessionDir(), "voice")
		if os.MkdirAll(folder, 0o700) != nil {
			return ""
		}
		// Two devices can finish a turn in the same millisecond.
		file, err := os.CreateTemp(folder, "speech-*"+extension)
		if err != nil {
			return ""
		}
		path := file.Name()
		_, writeErr := file.Write(data)
		if err := file.Close(); err != nil || writeErr != nil || ctx.Err() != nil {
			_ = os.Remove(path)
			return ""
		}
		reference, err := references.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindSelectedFile, Label: "[Voice]", FilePath: path})
		if err != nil {
			_ = os.Remove(path)
			return ""
		}
		return reference.ID
	}
}

// openListen opens the ear of an agent. A recording needs no account.
func (p VoicePlan) openListen(options voice.TranscriptionOptions) (VoiceActivity, error) {
	ready := voicelink.Ready{Account: "Crude"}
	var client *voice.Client
	if p.transcription != nil {
		var err error
		if client, err = p.connector.client(*p.transcription); err != nil {
			return VoiceActivity{}, err
		}
		options.Request.Model = p.transcription.Model
		ready = readyFor(*p.transcription)
	}
	var save func(context.Context, audio.Clip) (voicelink.Saved, error)
	if p.files != nil {
		var err error
		if save, err = p.files.PrepareRecording(p.start.Path); err != nil {
			return VoiceActivity{}, voice.PlainError(err.Error())
		}
	}
	return VoiceActivity{Ready: ready, Run: func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error {
		return voice.RunListen(ctx, client, options, save, up, down)
	}}, nil
}

func (p VoicePlan) openRealtime(ctx context.Context) (VoiceActivity, error) {
	choice := *p.realtime
	client, err := p.connector.client(choice)
	if err != nil {
		return VoiceActivity{}, err
	}
	options := voice.TranscriptionOptions{Keep: p.keep, PushToTalk: p.start.PushToTalk}
	if p.dialogue != nil {
		options.Record = func(ctx context.Context, lines []voicelink.Line, ref string) error {
			return p.dialogue.RecordVoiceDialogue(ctx, p.start.AgentID, lines, ref)
		}
	}
	if p.reread != nil {
		if hearing, err := p.connector.client(*p.reread); err == nil {
			options.Reread = func(ctx context.Context, clip audio.Clip) (string, error) {
				text, err := hearing.Transcribe(ctx, voice.TranscriptionRequest{Audio: clip, Model: p.reread.Model, Language: p.language}, nil)
				return text.Text, err
			}
		}
	}
	// Each connection starts from the conversation as it is then, so one that
	// replaces a lost connection knows everything that was said and done.
	connect := func(ctx context.Context) (voice.Conversation, error) {
		lines := p.start.History
		instructions := prompt.VoiceConversation(p.agentName, choice.Style)
		if p.dialogue != nil {
			system, dialogue, err := p.dialogue.VoiceContext(ctx, p.start.AgentID)
			if err != nil {
				return nil, voice.PlainError("Crude could not open this conversation. Check the chat and try again.")
			}
			lines = dialogue
			instructions = system + "\n\n" + instructions
		}
		history := make([]voice.Line, 0, len(lines))
		for _, line := range lines {
			history = append(history, voice.Line{Assistant: line.Assistant, Text: line.Text})
		}
		return client.Converse(ctx, voice.ConversationConfig{
			Model:        choice.Model,
			Voice:        choice.Voice,
			Speed:        choice.Speed,
			Instructions: instructions,
			Language:     p.language,
			Tools:        []voice.Tool{voice.DelegateTool()},
			Manual:       p.start.PushToTalk,
			History:      history,
		})
	}
	conv, err := voice.OpenDurable(ctx, connect)
	if err != nil {
		return VoiceActivity{}, err
	}
	ready := readyFor(choice)
	ready.Engine, ready.Speaks = voicelink.EngineRealtime, true
	return VoiceActivity{
		Ready: ready, close: conv.Close,
		Run: func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error {
			return voice.RunRealtime(ctx, conv, up, down, options)
		},
	}, nil
}

func (p VoicePlan) openRelay(ctx context.Context, client *voice.Client, transcription voice.TranscriptionOptions) (VoiceActivity, error) {
	ready := voicelink.Ready{Engine: voicelink.EngineRelay, Listener: p.transcription.Account}
	var utterances voice.Utterances
	if p.speech != nil {
		var err error
		if utterances, err = p.connector.utterances(ctx, *p.speech); err != nil {
			return VoiceActivity{}, err
		}
		speech := readyFor(*p.speech)
		ready.Account, ready.Model, ready.Voice, ready.Speaks = speech.Account, speech.Model, speech.Voice, true
	} else {
		ready.Account, ready.Model = p.transcription.Account, p.transcription.Model
	}
	return VoiceActivity{
		Ready: ready, close: func() error {
			if utterances != nil {
				return utterances.Close()
			}
			return nil
		},
		Run: func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error {
			return voice.RunRelay(ctx, client, utterances, transcription, up, down)
		},
	}, nil
}

// voiceConnector binds voice clients through the same credential owner the
// agents use; it holds no copy of credentials.
type voiceConnector struct {
	manager  *provider.AccountManager
	accounts map[string]provider.Account
}

// voiceConnector captures the account manager and a detached snapshot of
// the accounts, so Open never reads workspace maps off the owner goroutine.
func (w *Workspace) voiceConnector(accounts map[string]provider.Account) voiceConnector {
	if w.sessionCfg == nil {
		return voiceConnector{}
	}
	return voiceConnector{manager: w.sessionCfg.AccountManager, accounts: accounts}
}

func (c voiceConnector) client(choice voice.Choice) (*voice.Client, error) {
	if c.manager == nil && c.accounts == nil {
		return nil, errors.New("the accounts are not ready yet. Try again in a moment")
	}
	connection, err := (&session.Config{AccountManager: c.manager, Accounts: c.accounts}).ConnectionProvider(choice.AccountID)
	if err != nil {
		return nil, fmt.Errorf("the account for voice is unavailable: %w. Choose another account in Settings > Voice", err)
	}
	return voice.Open(connection, choice.Service)
}

func (c voiceConnector) utterances(ctx context.Context, choice voice.Choice) (voice.Utterances, error) {
	client, err := c.client(choice)
	if err != nil {
		return nil, err
	}
	return client.Utterances(ctx, voice.SpeechRequest{Model: choice.Model, Voice: choice.Voice, Style: choice.Style, Speed: choice.Speed})
}

func readyFor(choice voice.Choice) voicelink.Ready {
	return voicelink.Ready{Account: choice.Account, Model: choice.Model, Voice: choice.Voice}
}
