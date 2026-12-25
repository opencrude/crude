package session

import (
	"context"
	"errors"
	"sync"

	"crude/agent/provider"
	"crude/agent/turnloop"
)

// openSessions finds an open session by its ID, so that Crude's MCP server
// can start a turn of the session that an app drives.
var openSessions sync.Map // session ID -> *Session

func init() { turnloop.SetSessionWaker(wakeDrivenSession) }

func registerDriven(s *Session) {
	if s != nil && s.sessionID != "" {
		openSessions.Store(s.sessionID, s)
	}
}

func unregisterDriven(s *Session) {
	if s != nil && s.sessionID != "" {
		openSessions.CompareAndDelete(s.sessionID, s)
	}
}

func wakeDrivenSession(ctx context.Context, sessionID, account, model, text string) error {
	value, ok := openSessions.Load(sessionID)
	if !ok {
		return turnloop.ErrSessionClosed
	}
	s := value.(*Session)
	o := s.liveOrchestrator()
	if o == nil || s.closing.Load() != 0 {
		return turnloop.ErrSessionClosed
	}
	return s.drivenWake(ctx, o.ID, account, model, text)
}

// drivenWake starts a turn of the main agent for its MCP client. The input
// is admitted as any other input of the agent, so the turn, the queue and
// the transcript are the same as for a message that the person sends. It
// refuses when the agent no longer uses the same MCP client account and
// model, so that a client never gives work to a model that it does not
// drive.
func (s *Session) drivenWake(ctx context.Context, agentID, account, model, text string) error {
	cfg := s.runtimeProfile.EffectiveConfig(agentID)
	if cfg == nil {
		return errors.New("session configuration is unavailable")
	}
	current, err := cfg.providerForCategory(cfg.rootInferenceCategory())
	if err != nil {
		return err
	}
	if !current.IsDriven() || current.AccountID != account || current.Model != model {
		return turnloop.ErrNotDriven
	}
	intent, err := s.PrepareInputAdmission(agentID, provider.UserInput{Text: text, Origin: provider.OriginHuman, InternalID: provider.NewAppStartID()}, 0)
	if err != nil {
		return err
	}
	result := s.CommitInputAdmission(ctx, intent)
	switch result.Status {
	case InputAdmissionAccepted, InputAdmissionQueued, InputAdmissionSteered:
		return nil
	}
	if result.Err != nil {
		return result.Err
	}
	return errors.New("the agent did not take the input")
}
