package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"crude/agent/harness"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/setting"
	"crude/types/usertext"
)

// Agents on an ACP account run their turns in an agent program. Installing
// the harness here makes every agent of every session able to, the main
// agent and its subagents alike.
func init() { harness.Install() }

// AgentDefaultModel names the model that an agent program uses when the
// person chose none: the agent keeps its own choice.
const AgentDefaultModel = harness.DefaultModel

// ImportAgentSession makes a saved Crude session from a session that an agent
// program keeps in its own history. cfg's main category names the agent's
// account and model. The new session holds the agent session's conversation,
// and its first turn continues the agent session in the agent program, so the
// person goes on where they stopped. It returns the new session's id.
func ImportAgentSession(ctx context.Context, cfg *Config, home, dir, workDir, agentSession string) (string, error) {
	if cfg == nil {
		return "", errors.New("session configuration is unavailable")
	}
	main := cfg.ActiveDefaultCategory()
	p, err := cfg.providerForCategory(main)
	if err != nil {
		return "", err
	}
	if !p.IsExternalAgent() {
		return "", errors.New("select an agent program account to import its sessions")
	}
	agents := harness.Default()
	if existing := heldBy(agents, p, dir, agentSession); existing != "" {
		return "", usertext.InputError("This session is already in Crude. Open it from the session list.")
	}
	messages, err := agents.History(ctx, p, main.Model, agentSession, workDir)
	if err != nil {
		return "", err
	}
	if len(messages) == 0 {
		return "", errors.New("the agent session has no messages")
	}
	s, err := NewWithSessionDir("", cfg, home, dir)
	if err != nil {
		return "", err
	}
	s.SetWorkDir(workDir)
	if err := s.appendImported(messages, p, main.Model); err != nil {
		s.Close()
		return "", err
	}
	settings := s.SettingsSnapshot()
	settings.SessionOverrides = map[string]setting.Category{CategoryDefault: {AccountID: main.AccountID, Model: main.Model}}
	if _, err := s.SaveSettingsSnapshot(settings); err != nil {
		s.Close()
		return "", err
	}
	id := s.SessionID()
	last := messages[len(messages)-1].InternalID
	s.Close()
	if err := agents.Adopt(id, p, agentSession, workDir, last); err != nil {
		return "", err
	}
	return id, nil
}

// appendImported records imported messages in a new session's transcript.
// Each human message starts a turn, as it did in the agent program.
func (s *Session) appendImported(messages []provider.ChatMessage, p *provider.Provider, model string) error {
	if !s.turnGate.TryLock() {
		return errors.New("stop the active turn before importing")
	}
	defer s.turnGate.Unlock()
	s.msgsMu.Lock()
	defer s.msgsMu.Unlock()
	if len(s.msgs) > 0 {
		return errors.New("only a new session can hold an imported conversation")
	}
	names := make(map[string]string)
	rawArgs := toolCallArgsIndex(messages)
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			names[call.ID] = call.Function.Name
		}
	}
	turn := max(s.turnNumber, 1)
	started := false
	now := time.Now()
	deltas := make([]sessiondb.ContextMessageDelta, 0, len(messages))
	metas := make([]sessiondb.DisplayMeta, 0, len(messages))
	turns := make([]int, 0, len(messages))
	for i := range messages {
		message := &messages[i]
		if message.InternalID == "" {
			message.InternalID = newMessageID()
		}
		var meta sessiondb.DisplayMeta
		switch message.Role {
		case "user":
			if started {
				turn++
			}
			meta.DisplayRole = "user"
			meta.DisplayContent = message.DisplayContent
		case "assistant":
			meta.DisplayRole = "assistant"
			if message.ReasoningContent != "" || message.Reasoning != "" {
				meta.DisplayRole = "thinking"
			}
		case "tool":
			meta.ToolName = names[message.ToolCallID]
			meta.ToolStatus = persistedToolStatus(*message, "")
		default:
			return errors.New("an imported message has an unknown role")
		}
		started = true
		if message.Role != "user" {
			meta.ProviderID, meta.AccountID, meta.ModelID = p.ID, p.AccountID, model
		}
		// Keep the order of the agent's history: each message is one
		// nanosecond after the one before it.
		createdAt := now.Add(time.Duration(i))
		meta = canonicalizeDisplayMeta(*message, meta, rawArgs[toolResultKey(*message)], i, createdAt)
		deltas = append(deltas, contextDelta(*message, meta, turn, createdAt, s.sessionID))
		metas = append(metas, meta)
		turns = append(turns, turn)
	}
	if _, err := s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{Append: deltas}}); err != nil {
		return err
	}
	for i, message := range messages {
		s.msgs = append(s.msgs, message)
		s.msgTurns = append(s.msgTurns, turns[i])
		s.displayMetas = append(s.displayMetas, metas[i])
		s.createdAts = append(s.createdAts, now.Add(time.Duration(i)).UnixNano())
	}
	s.turnNumber = turn
	return nil
}

// AgentSession is a session in an agent program's own history, as a shell
// shows it.
type AgentSession struct {
	ID        string
	Title     string
	Cwd       string
	UpdatedAt time.Time
	// CrudeSession is the Crude session that already holds this session, or
	// empty.
	CrudeSession string
}

// ForgetAgentSessions removes the links between a removed Crude session and
// the sessions of agent programs, so they can be imported again.
func ForgetAgentSessions(crudeSession string) error {
	return harness.Default().Bindings.DeleteSession(crudeSession)
}

// heldBy returns the saved Crude session in dir that already holds an agent
// session. A link to a Crude session that no longer exists is removed.
func heldBy(agents *harness.Harness, p *provider.Provider, dir, agentSession string) string {
	address, err := p.AgentAddress()
	if err != nil {
		return ""
	}
	existing, ok := agents.Bindings.FindSession(address.String(), agentSession)
	if !ok {
		return ""
	}
	if dir != "" {
		if _, err := os.Stat(filepath.Join(dir, existing+".db")); os.IsNotExist(err) {
			_ = agents.Bindings.DeleteSession(existing)
			return ""
		}
	}
	return existing
}

// ListAgentSessions lists the sessions that the agent program of an account
// keeps for a folder, newest first.
// dir is the folder of the saved Crude sessions; a session's CrudeSession is
// set only when that Crude session is still there.
func ListAgentSessions(ctx context.Context, p *provider.Provider, cwd, dir string) ([]AgentSession, error) {
	if !p.IsExternalAgent() {
		return nil, errors.New("only an agent program account has its own sessions")
	}
	listed, err := harness.Default().Sessions(ctx, p, cwd)
	if err != nil {
		return nil, err
	}
	sessions := make([]AgentSession, len(listed))
	for i, item := range listed {
		sessions[i] = AgentSession{ID: item.ID, Title: item.Title, Cwd: item.Cwd, UpdatedAt: item.UpdatedAt}
		if item.CrudeSession != "" {
			sessions[i].CrudeSession = heldBy(harness.Default(), p, dir, item.ID)
		}
	}
	return sessions, nil
}
