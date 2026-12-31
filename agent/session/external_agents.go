package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"crude/agent/harness"
	"crude/agent/provider"
	"crude/types/conversation"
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

// AgentCommands returns the slash commands that the agent program of the main
// agent offers, or nothing when a model runs it.
func (s *Session) AgentCommands(agentID string) []conversation.AgentCommand {
	if s == nil || s.runtimeProfile == nil {
		return nil
	}
	cfg := s.runtimeProfile.EffectiveConfig(agentID)
	if cfg == nil {
		return nil
	}
	p, err := cfg.providerForCategory(cfg.rootInferenceCategory())
	if err != nil || !p.IsExternalAgent() {
		return nil
	}
	return harness.Default().Commands(p, s.WorkDir())
}

// ImportAgentSession continues a session from an agent program's own
// history in Crude. It asks the agent to load the session, so the agent can
// change its own files: this is the person's choice to go on in that agent,
// not a read-only import. cfg's main category names the agent's account and
// model. The new session holds all that the agent replayed, and its first turn
// continues the agent session in the agent program. It returns the new
// session's id.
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
	record, err := agents.History(ctx, p, agentSession, workDir)
	if err != nil {
		return "", err
	}
	if len(record.Messages) == 0 {
		return "", errors.New("the agent session has no messages")
	}
	id, err := ImportHistory(ctx, cfg, home, dir, workDir, record, HistoryDigest(record), true)
	if err != nil {
		return "", err
	}
	return id, ContinueInAgent(ctx, cfg, home, dir, id, main.AccountID, main.Model, agentSession, workDir)
}

// ContinueInAgent makes a saved imported Crude session that no window has
// open go on in the agent program of an account: the session uses that
// account, and its next turn resumes agentSession and sends only what
// follows the imported messages.
func ContinueInAgent(ctx context.Context, cfg *Config, home, dir, crudeSession, accountID, model, agentSession, workDir string) error {
	if cfg == nil {
		return errors.New("session configuration is unavailable")
	}
	p, err := cfg.providerForCategory(CategoryConfig{AccountID: accountID, Model: model})
	if err != nil {
		return err
	}
	if !p.IsExternalAgent() {
		return errors.New("select an agent program account to continue the session in")
	}
	last, err := importedLastMessage(ctx, dir, crudeSession)
	if err != nil {
		return err
	}
	s, err := ResumeSessionWithDir(filepath.Join(dir, crudeSession+".db"), cfg, home, dir)
	if err != nil {
		return err
	}
	settings := s.SettingsSnapshot()
	settings.SessionOverrides = map[string]setting.Category{CategoryDefault: {AccountID: accountID, Model: model}}
	_, err = s.SaveSettingsSnapshot(settings)
	s.Close()
	if err != nil {
		return err
	}
	return harness.Default().Adopt(crudeSession, p, agentSession, workDir, last)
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
	existing, ok := agents.Bindings.FindSession(address.ID(), agentSession)
	if !ok {
		return ""
	}
	if dir != "" {
		if _, err := os.Stat(filepath.Join(dir, existing+".db")); os.IsNotExist(err) {
			if agents.Bindings.OwnsOriginal(existing) {
				return existing
			}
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
