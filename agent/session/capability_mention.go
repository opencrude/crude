package session

import (
	"context"
	"errors"
	"fmt"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/attachment"
	captypes "crude/types/capability"
)

type capabilityMentionReader interface {
	PrepareMention(context.Context, captypes.RuntimeActor, captypes.MentionTarget) (string, error)
}

// referenceStorageRepair is the next step when the saved chips cannot be read.
const referenceStorageRepair = "Crude could not read the saved attachments. Check workspace storage before you continue."

// checkMentions rechecks the selected targets before a human message is
// accepted, so a changed or turned-off target keeps the draft. A storage
// failure is not a problem with the selection: the message is accepted and
// preparation stops before the model with the storage repair.
func (s *Session) checkMentions(ctx context.Context, agentID string, input provider.UserInput) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Like the rest of local admission, Stop during the commit must not turn
	// into a selection error.
	_, err := s.captureMentionContext(context.WithoutCancel(ctx), agentID, "", input)
	if _, storage := errors.AsType[inputPreparationError](err); storage {
		return nil
	}
	return err
}

// captureMentionContext reads the explicitly selected targets of one human
// input. A send captures them when preparation builds its turn context, so
// Continue reuses that snapshot; steering captures them before its receipt.
func (s *Session) captureMentionContext(ctx context.Context, agentID, runID string, input provider.UserInput) ([]string, error) {
	if len(input.ReferenceIDs) == 0 || s.db == nil {
		return nil, nil
	}
	refs, err := sessiondb.LoadCapabilityMentions(ctx, s.db, input.ReferenceIDs)
	if err != nil {
		return nil, inputPreparationError{fmt.Errorf("load capability mentions: %w", err), referenceStorageRepair}
	}
	if len(refs) == 0 {
		return nil, nil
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
	cfg := s.runtimeProfile.EffectiveConfig(agentID)
	category := cfg.ActiveDefaultCategory()
	model := category.Model
	if p, err := cfg.providerForCategory(category); err == nil {
		model = p.ToolModel(model)
	}
	allowed, denied := turnloop.ModelToolSelection(category.AllowedTools, category.DeniedTools, model)
	return captypes.RuntimeActor{ID: agentID, SessionID: s.sessionID, Effects: []captypes.Effect{captypes.EffectRead, captypes.EffectCommunication},
		AllowedTools: allowed, DeniedTools: denied, SkillModes: category.SkillModes, SessionDisabled: s.DisabledCapabilities()}, true
}
