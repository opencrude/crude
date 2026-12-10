package session

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/attachment"
	captypes "crude/types/capability"
)

type capabilityMentionReader interface {
	PrepareMention(context.Context, captypes.RuntimeActor, captypes.MentionTarget) (string, error)
}

func (s *Session) prepareMentionInput(ctx context.Context, agentID string, input provider.UserInput) (provider.UserInput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Like the rest of local admission, prepare and preserve the input even
	// if Stop cancels execution while the send is committing.
	parts, err := s.captureMentionContext(context.WithoutCancel(ctx), agentID, "", input)
	if err != nil {
		return input, err
	}
	if len(parts) != 0 {
		input.ContextParts = append(slices.Clone(input.ContextParts), parts...)
	}
	return input, nil
}

// Capture the explicitly selected context before the durable send or steer
// receipt. Accepted inputs read this snapshot, not a mutable registration.
func (s *Session) captureMentionContext(ctx context.Context, agentID, runID string, input provider.UserInput) ([]string, error) {
	if len(input.ReferenceIDs) == 0 || s.db == nil {
		return nil, nil
	}
	refs, err := sessiondb.LoadCapabilityMentions(ctx, s.db, input.ReferenceIDs)
	if err != nil || len(refs) == 0 {
		return nil, err
	}
	if origin := input.EffectiveOrigin(); origin != provider.OriginHuman && origin != provider.OriginHumanSteering {
		return nil, errors.New("only a human message can use a capability mention")
	}
	if !attachment.ValidSelection(input.Text, input.AttachmentSpans, input.ReferenceIDs) {
		return nil, errors.New("the capability mention has no selected chip; remove it and pick it again")
	}
	actor, ok := s.mentionActor(agentID, runID)
	s.mu.Lock()
	reader, ready := s.capabilities.(capabilityMentionReader)
	s.mu.Unlock()
	seen := make(map[captypes.MentionTarget]bool)
	parts := make([]string, 0, len(refs))
	for _, ref := range refs {
		target, err := ref.CapabilityMention()
		var text string
		switch {
		case err != nil || !ref.Active() || ref.SessionID != s.sessionID:
			err = errors.New("the chip is missing or belongs to another session")
		case !ok || !ready:
			err = errors.New("the agent's capability settings are unavailable")
		case seen[target]:
			continue
		default:
			text, err = reader.PrepareMention(ctx, actor, target)
		}
		if err != nil {
			return nil, fmt.Errorf("cannot use %s: %w. Remove the chip or pick it again", ref.Caption(), err)
		}
		seen[target] = true
		parts = append(parts, text)
	}
	return parts, nil
}

func (s *Session) mentionActor(agentID, runID string) (captypes.RuntimeActor, bool) {
	if runID != "" {
		if actor, ok := s.capabilitySharing.actorForRun(agentID, runID); ok {
			actor.SessionDisabled = s.DisabledCapabilities()
			return actor, true
		}
	}
	s.orchMu.Lock()
	root := s.orchestrators[agentID] != nil
	s.orchMu.Unlock()
	if !root || s.runtimeProfile == nil {
		return captypes.RuntimeActor{}, false
	}
	category := s.runtimeProfile.EffectiveConfig(agentID).ActiveDefaultCategory()
	allowed, denied := turnloop.ModelToolSelection(category.AllowedTools, category.DeniedTools, category.Model)
	return captypes.RuntimeActor{ID: agentID, SessionID: s.sessionID, Effects: []captypes.Effect{captypes.EffectRead, captypes.EffectCommunication},
		AllowedTools: allowed, DeniedTools: denied, SkillModes: category.SkillModes, SessionDisabled: s.DisabledCapabilities()}, true
}
