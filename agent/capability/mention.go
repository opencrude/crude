package capability

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"crude/agent/mcpclient"
	"crude/agent/prompt"
	"crude/agent/skills"
	captypes "crude/types/capability"
)

func mentionScope(scope captypes.Scope) captypes.Scope {
	if scope == "" {
		return captypes.ScopeApplication
	}
	return scope
}

func (s *Service) mentionRevision(scope captypes.Scope, revision string) string {
	root := ""
	if scope == captypes.ScopeWorkspace {
		root = s.root
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(root+"\x00"+revision)))
}

// SetAttentionSink routes actionable installed capability problems to the
// owning workspace. The sink receives no connection settings or credentials.
func (s *Service) SetAttentionSink(sink func(captypes.Entry)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attention = sink
	s.connectAttentionSink(s.clients, sink)
	for _, clients := range s.executionClients {
		s.connectAttentionSink(clients, sink)
	}
}

func (s *Service) connectAttentionSink(clients *mcpclient.Manager, sink func(captypes.Entry)) {
	if sink == nil {
		return
	}
	clients.SetAttentionSink(func(entry captypes.Entry) {
		entry.Origin = mentionScope(entry.Origin)
		entry.MentionRevision = s.mentionRevision(entry.Origin, entry.MentionRevision)
		sink(entry)
	})
}

// PrepareMention resolves an explicit human selection into message context.
// It never acquires, binds, starts, grants or calls a capability.
func (s *Service) PrepareMention(ctx context.Context, actor captypes.RuntimeActor, target captypes.MentionTarget) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	entry, skill, err := s.mentionEntry(actor, target)
	if err != nil {
		return "", err
	}
	if target.Kind == captypes.KindMCP {
		return prompt.MCPServerMention(target.ID), nil
	}
	loaded, err := readSkillForActivation(ctx, entry, skill)
	if err != nil {
		return "", err
	}
	// Reading a local skill can outlive a settings change. Do not prepare a
	// message from the old binding if that happened during the read.
	if _, _, err := s.mentionEntry(actor, target); err != nil {
		return "", err
	}
	return skillActivationText(entry, loaded), nil
}

func (s *Service) mentionEntry(actor captypes.RuntimeActor, target captypes.MentionTarget) (captypes.Entry, skills.Skill, error) {
	if actor.DisabledForSession(target.ID) {
		return captypes.Entry{}, skills.Skill{}, captypes.ErrSessionDisabled(target.ID)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry := s.entries[target.ID]
	if s.closed || !target.Valid() || !entry.Installed || entry.MentionTarget() != target {
		return captypes.Entry{}, skills.Skill{}, errors.New("the selected registration changed or no longer exists")
	}
	switch entry.State {
	case "disabled", "unavailable", "setup required":
		return captypes.Entry{}, skills.Skill{}, fmt.Errorf("the selected capability is %s", entry.State)
	}
	if target.Kind == captypes.KindSkill && (!actorAllows(actor, "capability_activate", captypes.EffectRead) ||
		!skillUseAllowed(actor, entry, s.settings.Skills[entry.ID], s.settings.Acquisition.AutomaticSelection, true)) {
		return captypes.Entry{}, skills.Skill{}, errors.New("this agent cannot use the selected skill")
	}
	return entry, s.skills[entry.ID], nil
}
