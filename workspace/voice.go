package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
	// ways to hold a conversation, the first choice first.
	ways []conversationWay
	// speech or transcription is set for the other activities.
	speech        *voice.Choice
	transcription *voice.Choice
	connector     voiceConnector
	files         *session.Session // reads and writes the files of listen and play
	// keep stores a spoken turn for an agent that can hear. It runs off the
	// owner goroutine.
	keep func(context.Context, audio.Clip) string
}

type conversationWay struct {
	voice.Plan
	// reread has the recording of a turn that the live service lost in part.
	reread *voice.Choice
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
		choice.Fit(session.NameSounds(w.AgentNameFor(start.AgentID)))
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
		choices, err := voice.ConversationPlans(settings, accounts, preferred, now)
		if err != nil {
			return VoicePlan{}, err
		}
		plan.agentName = w.AgentNameFor(start.AgentID)
		sounds := session.NameSounds(plan.agentName)
		for _, choice := range choices {
			choice.Realtime.Fit(sounds)
			choice.Speech.Fit(sounds)
			way := conversationWay{Plan: choice}
			if live := choice.Realtime; live != nil {
				// The speech goes to the service that has it already, or to the one
				// that the person chose.
				hearing, err := voice.Choose(voice.Transcription, settings.Transcription, accounts, live.AccountID, now)
				if err == nil && (hearing.AccountID == live.AccountID || settings.Transcription.AccountID != "") {
					way.reread = &hearing
				}
			}
			plan.ways = append(plan.ways, way)
		}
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
	case len(p.ways) > 0:
		return p.openConversation(ctx, transcription)
	case p.transcription != nil:
		client, err := p.connector.client(*p.transcription)
		if err != nil {
			return VoiceActivity{}, err
		}
		transcription.Request.Model = p.transcription.Model
		return VoiceActivity{
			Ready: readyFor(*p.transcription),
			Run: func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error {
				return voice.RunTranscription(ctx, client, transcription, up, down)
			},
		}, nil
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

// openConversation opens the first way that works. A service that refuses live
// audio must not end the call when another way is there.
func (p VoicePlan) openConversation(ctx context.Context, transcription voice.TranscriptionOptions) (VoiceActivity, error) {
	var refusal error
	for i, way := range p.ways {
		open := func() (VoiceActivity, error) { return p.openRelay(ctx, way, transcription) }
		if way.Realtime != nil {
			open = func() (VoiceActivity, error) { return p.openRealtime(ctx, way) }
		}
		activity, err := open()
		if err != nil {
			refusal = cmp.Or(refusal, err)
			if voice.Refused(err) {
				continue
			}
			return VoiceActivity{}, refusal
		}
		if i == 0 {
			return activity, nil
		}
		notice := fmt.Sprintf("%s refused live audio. Crude talks through %s.", p.ways[0].Realtime.Account, activity.Ready.Account)
		if way.Realtime == nil {
			notice = fmt.Sprintf("%s refused live audio. Crude listens first, then reads the reply.", p.ways[0].Realtime.Account)
		}
		run := activity.Run
		activity.Run = func(ctx context.Context, up <-chan voicelink.Up, down voice.Down) error {
			if err := down(voicelink.Down{Notice: notice}); err != nil {
				return err
			}
			return run(ctx, up, down)
		}
		return activity, nil
	}
	if status, ok := errors.AsType[*voice.StatusError](refusal); ok && p.ways[0].Realtime != nil && (status.Status == http.StatusForbidden || status.Status == http.StatusNotFound) {
		live := p.ways[0].Realtime
		return VoiceActivity{}, voice.PlainError(fmt.Sprintf("%s does not allow live audio with %s (HTTP %d). Choose Separate services in Settings › Voice.", live.Account, live.Service.ModelName(live.Model), status.Status))
	}
	return VoiceActivity{}, refusal
}

func (p VoicePlan) openRealtime(ctx context.Context, way conversationWay) (VoiceActivity, error) {
	choice := *way.Realtime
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
	if way.reread != nil {
		if hearing, err := p.connector.client(*way.reread); err == nil {
			options.Reread = func(ctx context.Context, clip audio.Clip) (string, error) {
				text, err := hearing.Transcribe(ctx, voice.TranscriptionRequest{Audio: clip, Model: way.reread.Model, Language: p.language}, nil)
				return text.Text, err
			}
		}
	}
	// Each connection starts from the conversation as it is then, so one that
	// replaces a lost connection knows everything that was said and done.
	connect := func(ctx context.Context) (voice.Conversation, error) {
		lines := p.start.History
		var background []string
		if p.dialogue != nil {
			known, dialogue, err := p.dialogue.VoiceContext(ctx, p.start.AgentID)
			if err != nil {
				return nil, voice.PlainError("Crude could not open this conversation. Check the chat and try again.")
			}
			lines, background = dialogue, known
		}
		history := make([]voice.Line, 0, len(lines))
		for _, line := range lines {
			history = append(history, voice.Line{Assistant: line.Assistant, Text: line.Text})
		}
		return client.Converse(ctx, voice.ConversationConfig{
			Model:        choice.Model,
			Voice:        choice.Voice,
			Speed:        choice.Speed,
			Instructions: prompt.VoiceConversation(p.agentName, choice.Style),
			Background:   background,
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

func (p VoicePlan) openRelay(ctx context.Context, way conversationWay, transcription voice.TranscriptionOptions) (VoiceActivity, error) {
	client, err := p.connector.client(*way.Transcription)
	if err != nil {
		return VoiceActivity{}, err
	}
	transcription.Request.Model, transcription.Keep = way.Transcription.Model, p.keep
	ready := voicelink.Ready{Engine: voicelink.EngineRelay, Listener: way.Transcription.Account}
	var utterances voice.Utterances
	if way.Speech != nil {
		if utterances, err = p.connector.utterances(ctx, *way.Speech); err != nil {
			return VoiceActivity{}, err
		}
		speech := readyFor(*way.Speech)
		ready.Account, ready.Model, ready.Voice, ready.Speaks = speech.Account, speech.Model, speech.Voice, true
	} else {
		ready.Account, ready.Model = way.Transcription.Account, way.Transcription.Model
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

// PrepareVoiceModels finds the service that kind uses on an account. The
// returned function asks the account for its models.
func (w *Workspace) PrepareVoiceModels(accountID, kind string) (func(context.Context) ([]voicelink.Model, error), error) {
	accounts := w.AllAccounts()
	offers := voice.Offering(voice.Kind(kind), accounts, time.Now())
	i := slices.IndexFunc(offers, func(c voice.Choice) bool { return c.AccountID == accountID })
	if i < 0 {
		return nil, voice.PlainError("This account has no " + voice.Kind(kind).Noun() + ".")
	}
	client, err := w.voiceConnector(accounts).client(offers[i])
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) ([]voicelink.Model, error) {
		listed, err := client.Models(ctx)
		if err != nil {
			return nil, voice.PlainError(voice.PublicError(err))
		}
		models := make([]voicelink.Model, len(listed))
		for i, m := range listed {
			models[i] = voicelink.Model{ID: m.ID, Name: m.Name, Voices: m.Voices}
		}
		return models, nil
	}, nil
}
