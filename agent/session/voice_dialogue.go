package session

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"crude/agent/collaboration"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/conversation"
	"crude/types/voicelink"
)

// VoiceContext builds a detached projection for the selected root, off the
// workspace actor: the agent's system prompt, then the project guidance, and
// the conversation. It never exports tool results, private reasoning, account
// configuration or attachment bodies. Take the conversation from its owner,
// not the subset of history a particular shell has loaded.
func (s *Session) VoiceContext(ctx context.Context, agentID string) ([]string, []voicelink.Line, error) {
	release, ok := s.beginIdleWork()
	if !ok {
		return nil, nil, errors.New("session is closing")
	}
	defer release()
	owner := s.liveOrchestrator()
	if owner == nil || owner.ID != agentID {
		return nil, nil, errors.New("the conversation is no longer open")
	}
	s.mu.Lock()
	cfg := copyConfig(s.cfg)
	s.mu.Unlock()
	if s.runtimeProfile != nil {
		cfg = s.runtimeProfile.EffectiveConfig(agentID)
	}
	if cfg == nil {
		return nil, nil, errors.New("the agent has no configuration")
	}
	main := cfg.ActiveDefaultCategory()
	conn, err := cfg.providerForCategory(main)
	if err != nil {
		return nil, nil, err
	}
	root := s.WorkDir()
	background := []string{prompt.BuildRoot(s.rootOptions(cfg, cfg.IsMultiAgentEnabled(), s.PlanMode(), conn, main.Model, root))}
	s.msgsMu.Lock()
	generation := max(1, s.contextGeneration)
	s.msgsMu.Unlock()
	prefix, err := loadRequestPrefix(ctx, s.db, generation)
	if err != nil {
		return nil, nil, err
	}
	var scopes []string
	if prefix.Guidance != nil && prefix.Guidance.Root == root {
		scopes = prefix.Guidance.Scopes
	}
	set, err := prompt.ReadGuidanceScopes(ctx, root, s.TempDir(), nil, scopes)
	if err != nil {
		return nil, nil, err
	}
	if set.TotalBytes() != 0 {
		guidance := set.Verbatim()
		if g := prefix.Guidance; g != nil && g.Root == root && g.Digest == set.Digest() && g.Rendered != "" {
			guidance = g.Rendered
		}
		background = append(background, guidance)
	}
	messages, err := s.messagesWithMeta()
	if err != nil {
		return nil, nil, err
	}
	var history []voicelink.Line
	for _, item := range messages {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		// Use provider provenance as well as display roles. A rendered
		// machine event must not become the person on another account.
		if item.Meta.ContextOnly || item.Msg.EffectiveVisibility() != provider.VisibilityConversation {
			continue
		}
		for _, row := range item.Meta.Snapshots {
			if row.PendingSteering || row.LifecyclePhase == conversation.InputCancelled || row.ToolName != "" || strings.TrimSpace(row.Content) == "" {
				continue
			}
			switch row.Role {
			case conversation.RoleUser:
				if !item.Msg.IsGenuineUserInput() {
					continue
				}
				history = append(history, voicelink.Line{Text: row.Content})
			case conversation.RoleAssistant:
				history = append(history, voicelink.Line{Assistant: true, Text: row.Content})
			}
		}
	}
	s.heldSpeechMu.Lock()
	for _, h := range s.heldSpeech {
		history = append(history, h.lines...)
	}
	s.heldSpeechMu.Unlock()
	return background, history, nil
}

// A spoken exchange has its own durable publication, independent of any
// in-flight execution snapshot. Never identify one by what the person said.
const voiceMessagePrefix = "voice-dialogue-"

func voiceMessage(m provider.ChatMessage) bool {
	return strings.HasPrefix(m.InternalID, voiceMessagePrefix) && m.EffectiveVisibility() == provider.VisibilityConversation && (m.EffectiveOrigin() == provider.OriginHuman || m.EffectiveOrigin() == provider.OriginAssistant)
}

// RecordVoiceDialogue commits a completed exchange without starting a run.
// A real request instead goes through normal admission. Commit the chat rows
// and provider history together; publish only the committed snapshots.
func (s *Session) RecordVoiceDialogue(ctx context.Context, agentID string, lines []voicelink.Line, recording string) error {
	if len(lines) == 0 {
		return nil
	}
	release, ok := s.beginIdleWork()
	if !ok {
		return errors.New("session is closing")
	}
	defer release()
	s.admissionMu.Lock()
	defer s.admissionMu.Unlock()
	owner := s.liveOrchestrator()
	if owner == nil || owner.ID != agentID || s.closing.Load() != 0 {
		return errors.New("the conversation is no longer open")
	}
	if err := s.ValidateHistoryAdmission(); err != nil {
		return err
	}
	if s.holdSpeech(ctx, agentID, lines, recording) {
		return nil
	}
	// Share the gate with running work. A compaction or restore still has
	// exclusive ownership. A receipt is not a request to interrupt the run.
	if err := s.turnGate.weighted().Acquire(ctx, 1); err != nil {
		return err
	}
	defer s.turnGate.RUnlock()
	return s.publishSpeech(ctx, agentID, lines, recording)
}

// heldSpeech is what the voice said about words that the run did not take
// yet. The run takes them after its current step, which can last minutes. The
// chat shows the request first and then this answer.
type heldSpeech struct {
	input, agentID string // input is the event of the words before it
	lines          []voicelink.Line
	recording      string
}

// holdSpeech keeps an answer until its request is in the chat. An exchange
// that starts with the person does not belong to that request.
func (s *Session) holdSpeech(ctx context.Context, agentID string, lines []voicelink.Line, recording string) bool {
	store := s.CollaborationStore()
	if store == nil {
		return false
	}
	// The run admits the words first and releases the answer then. The lock
	// covers the look at the inbox, so the answer cannot miss that moment.
	s.heldSpeechMu.Lock()
	page, err := store.Page(ctx, collaboration.PageQuery{RecipientID: agentID, Unadmitted: true, Kind: collaboration.EventHumanSteering, Limit: 100})
	hold := err == nil && len(page.Events) != 0 && lines[0].Assistant
	if hold {
		s.heldSpeech = append(s.heldSpeech, heldSpeech{input: page.Events[len(page.Events)-1].ID, agentID: agentID, lines: lines, recording: recording})
	}
	s.heldSpeechMu.Unlock()
	if err == nil {
		// Words that the person took back never reach the run.
		s.releaseSpeech(ctx, func(h heldSpeech) bool {
			return h.agentID == agentID && !slices.ContainsFunc(page.Events, func(e collaboration.Event) bool { return e.ID == h.input })
		})
	}
	return hold
}

// releaseSpeech writes the held answers up to the last one that is ready.
func (s *Session) releaseSpeech(ctx context.Context, ready func(heldSpeech) bool) {
	s.heldSpeechMu.Lock()
	defer s.heldSpeechMu.Unlock()
	n := 0
	for i, h := range s.heldSpeech {
		if ready(h) {
			n = i + 1
		}
	}
	for _, h := range s.heldSpeech[:n] {
		if err := s.publishSpeech(ctx, h.agentID, h.lines, h.recording); err != nil && s.logger != nil {
			s.logger.Error("SESSION", "voice_answer_lost", "agent_id", h.agentID, "error", err.Error())
		}
	}
	s.heldSpeech = slices.Delete(s.heldSpeech, 0, n)
}

func (s *Session) publishSpeech(ctx context.Context, agentID string, lines []voicelink.Line, recording string) error {
	var deltas []sessiondb.ContextMessageDelta
	var rows []conversation.Message
	model := s.ModelName()
	for _, line := range lines {
		if strings.TrimSpace(line.Text) == "" {
			continue
		}
		when := time.Now()
		message := provider.NewTextMessage("assistant", line.Text)
		meta := sessiondb.DisplayMeta{}
		if !line.Assistant {
			message = provider.NewTextMessage("user", line.Text)
			if recording != "" && s.VoiceLimit(agentID) > 0 {
				withAudio, labels, issues, err := s.buildUserMessageWithDisplay(provider.InputWithRefs(line.Text, []string{recording}), model)
				if err == nil && len(issues) == 0 {
					message = withAudio
					meta.DisplayContent = line.Text
					meta.ReferenceLabels = labels
				}
				recording = ""
			}
		}
		message.InternalID = voiceMessagePrefix + newMessageID()
		meta = canonicalizeDisplayMeta(message, meta, "", len(deltas), when)
		for i := range meta.Snapshots {
			meta.Snapshots[i].TextComplete = true
		}
		rows = append(rows, meta.Snapshots...)
		deltas = append(deltas, contextDelta(message, meta, 0, when, agentID))
	}
	if len(deltas) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.msgsMu.Lock()
	for i := range deltas {
		deltas[i].Turn = s.turnNumber
	}
	_, err := s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{Append: deltas}})
	if err == nil {
		s.dialogueRevision = s.contextRevision
		for _, d := range deltas {
			s.msgs = append(s.msgs, d.Message)
			s.msgTurns = append(s.msgTurns, d.Turn)
			s.displayMetas = append(s.displayMetas, d.Meta)
			s.createdAts = append(s.createdAts, d.CreatedAt)
		}
	}
	s.msgsMu.Unlock()
	if sender := s.orchestratorSender(agentID); err == nil && sender != nil {
		sender.SendAgentEventWithID("voice_dialogue", rows, agentID)
	}
	return err
}

// A steering reservation can precede a spoken exchange yet commit after
// it. Read between requests, not when reserving steering. The committed
// context determines where each exchange belongs relative to new tools and
// steering. The recovery publisher independently owns archive chronology.
func (s *Session) conversationReader() func([]provider.ChatMessage) ([]provider.ChatMessage, error) {
	var seen uint64
	return func(current []provider.ChatMessage) ([]provider.ChatMessage, error) {
		s.msgsMu.Lock()
		defer s.msgsMu.Unlock()
		if seen == s.dialogueRevision {
			return current, nil
		}
		// Do not import stale history from behind a compaction, or pick up
		// other independently delivered input outside its own admission.
		present := make(map[string]bool, len(current))
		for _, m := range current {
			if m.InternalID != "" {
				present[m.InternalID] = true
			}
		}
		var source []provider.ChatMessage
		missing := false
		for _, m := range s.activeContext {
			if present[m.InternalID] {
				source = append(source, canonicalContextMessage(m))
			} else if voiceMessage(m) {
				missing = true
				source = append(source, canonicalContextMessage(m))
			}
		}
		if missing {
			merged, err := mergeCommittedContextMessages(current, source)
			if err != nil {
				return nil, err
			}
			current = merged
		}
		seen = s.dialogueRevision
		return current, nil
	}
}
