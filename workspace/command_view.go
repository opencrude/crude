package workspace

import (
	"context"
	"errors"

	"crude/workspace/commandrun"
	"crude/workspace/terminalruntime"
)

// PrepareOpenCommandView captures the original session on the workspace owner.
// The returned body creates the engine off that owner and never starts a process.
func (w *Workspace) PrepareOpenCommandView(agentID string, ref commandrun.Ref, owner terminalruntime.Controller, cols, rows int) (func(context.Context) (terminalruntime.Info, error), error) {
	if w == nil || w.AgentMgr == nil || w.Terminals == nil {
		return nil, errors.New("command output is unavailable; open the session again")
	}
	root := w.AgentMgr.OrchestratorFor(agentID)
	session := w.SessionsByAgent[agentID]
	if root == nil || root.ID != agentID || session == nil || session.backend == nil {
		return nil, errors.New("the command session is closed; open it again")
	}
	source, service := session.backend, w.Terminals
	return func(ctx context.Context) (terminalruntime.Info, error) {
		return service.OpenCommandView(ctx, owner, source, ref, cols, rows)
	}, nil
}
