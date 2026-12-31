package core

import (
	"crude/core/coreprotocol"
	"crude/workspace"
)

// recordProgramTitle binds the program's event to a live root, never a
// selected tab. The actor joins the write before closing workspace storage.
func (a *actor) recordProgramTitle(agentID, title string) {
	owner, db := a.ws.SessionsByAgent[agentID], a.ws.WorkspaceDB
	if title == "" || db == nil || owner == nil || owner.AgentID != agentID || owner.Incognito || workspace.SessionIsErrand(owner) || a.clearingSession {
		return
	}
	id := owner.SessionID
	a.inFlight++
	go func() {
		changed, err := db.RecordProgramTitle(a.ctx, id, title)
		a.jobs <- actorJobResult{admitted: true, command: actorCommand{result: make(chan coreprotocol.Response, 1)}, apply: func() coreprotocol.Response {
			if err != nil {
				a.ws.Logger.Warn("SESSION", "program_title_failed", "error", err.Error())
			} else if changed {
				a.queueState(coreprotocol.TopicRegistry)
			}
			return coreprotocol.Response{}
		}}
	}()
}
