package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"

	rootprompt "crude/agent/prompt"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/insight"
)

// SetWorkingSet binds the document owner before the session accepts inputs.
// An unavailable or different checkout does not block a provider request.
func (s *Session) SetWorkingSet(read func(string) *insight.WorkingSetEvidence) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workingSet = read
}

// SetOpenDocuments binds the workspace's documents: an external agent then
// reads the editor's unsaved text of an open file, not the file on disk.
func (s *Session) SetOpenDocuments(read func(path string) (string, bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openDocument = read
}

func (s *Session) readOpenDocument(path string) (string, bool) {
	s.mu.Lock()
	read := s.openDocument
	s.mu.Unlock()
	if read == nil {
		return "", false
	}
	return read(path)
}

// SetWorkingTree binds the repository owner. Only a checkpoint reads it, once
// when it is written; an ordinary turn never waits for a repository read.
func (s *Session) SetWorkingTree(read func(context.Context, string) *insight.WorkingTreeEvidence) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workingTree = read
}

func (s *Session) bindContinuity(live *turnloop.Agent, db *sql.DB, sessionID string) {
	live.WorkingTree = func(ctx context.Context) *insight.WorkingTreeEvidence {
		s.mu.Lock()
		read := s.workingTree
		s.mu.Unlock()
		if read == nil {
			return nil
		}
		return read(ctx, live.WorkDir)
	}
	live.LatestHumanTurnState = func(ctx context.Context) (string, bool, error) {
		_, human, err := sessiondb.LatestTurnStates(ctx, db, sessionID)
		if err != nil || human == nil {
			return "", false, err
		}
		return human.State, true, nil
	}
	live.ContinuationContext = func(ctx context.Context) (rootprompt.SessionContinuityData, error) {
		latest, human, err := sessiondb.LatestTurnStates(ctx, db, sessionID)
		if err != nil {
			return rootprompt.SessionContinuityData{}, err
		}
		// Settings publication owns cfg and the runtime profile under s.mu.
		// Detach the effective config before projecting it outside that lock.
		s.mu.Lock()
		var current *Config
		if s.runtimeProfile != nil {
			current = s.runtimeProfile.EffectiveConfig(string(live.AgentID))
		} else if s.cfg != nil {
			current = copyConfig(s.cfg)
		}
		readWorkingSet := s.workingSet
		s.mu.Unlock()
		state := struct {
			SessionID       string                      `json:"session_id"`
			LatestTurn      *sessiondb.TurnState        `json:"latest_turn"`
			LatestHumanTurn *sessiondb.TurnState        `json:"latest_human_turn"`
			Model           string                      `json:"model,omitempty"`
			AccountID       string                      `json:"account_id,omitempty"`
			MultiAgent      bool                        `json:"multi_agent_enabled"`
			AllowedTools    []string                    `json:"allowed_tools,omitempty"`
			DeniedTools     []string                    `json:"denied_tools,omitempty"`
			SkillModes      map[string]string           `json:"skill_modes,omitempty"`
			WorkspaceID     string                      `json:"workspace_id,omitempty"`
			WorkingSet      *insight.WorkingSetEvidence `json:"working_set,omitempty"`
		}{SessionID: sessionID, LatestTurn: latest, LatestHumanTurn: human}
		if current != nil {
			category := current.ActiveDefaultCategory()
			state.Model, state.MultiAgent = live.Model, current.IsMultiAgentEnabled()
			state.AllowedTools = append([]string(nil), category.AllowedTools...)
			state.DeniedTools = append([]string(nil), category.DeniedTools...)
			state.SkillModes = maps.Clone(category.SkillModes)
		}
		if live.Provider != nil {
			state.AccountID = live.Provider.AccountID
		}
		if store := s.CollaborationStore(); store != nil {
			state.WorkspaceID = store.WorkspaceID()
		}
		if readWorkingSet != nil {
			state.WorkingSet = readWorkingSet(live.WorkDir)
		}
		data, err := json.Marshal(state)
		if err != nil {
			return rootprompt.SessionContinuityData{}, err
		}
		result := rootprompt.SessionContinuityData{StateJSON: string(data), LatestHumanCompleted: human != nil && human.State == sessiondb.TurnCompleted, IncludePlan: live.Depth == 0}
		if live.Depth == 0 {
			plan, err := s.activePlanTurnContext(ctx)
			if err != nil {
				return rootprompt.SessionContinuityData{}, err
			}
			result.PlanContext = plan
		}
		return result, ctx.Err()
	}
}
