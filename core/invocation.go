package core

import (
	"errors"

	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace"
)

// prepareInvocation is called on the actor before dispatching the lifecycle
// worker. Receipts retain only a payload digest, never the write-only selection.
// It also reports whether a new session starts Incognito.
func (a *actor) prepareInvocation(request coreprotocol.Request) (*workspace.InvocationLifecycleOperation, bool, error) {
	var input coreprotocol.InvocationSessionRequest
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		return nil, false, errors.New("invalid invocation request")
	}
	if input.Incognito && request.Method != coreprotocol.NewSession {
		return nil, false, errors.New("only a new session can start Incognito")
	}
	op, err := a.prepareInvocationInput(request, input)
	return op, input.Incognito, err
}

func (a *actor) prepareInvocationInput(request coreprotocol.Request, input coreprotocol.InvocationSessionRequest) (*workspace.InvocationLifecycleOperation, error) {
	if request.Method == coreprotocol.EnsureSession {
		if input.SessionID != "" || !input.Selection.SelectsOnlyMainAgent(session.CategoryErrand) {
			return nil, errors.New("the workspace agent request names only the Errand role")
		}
		if input.AutomaticErrand != 0 {
			return a.ws.PrepareAutomaticErrandSession(input.AutomaticErrand)
		}
		return a.ws.PrepareErrandSession()
	}
	if input.AutomaticErrand != 0 {
		return nil, errors.New("preload generation outside session.ensure")
	}
	if (request.Method == coreprotocol.OpenSession || request.Method == coreprotocol.ForkSession) && input.SessionID == "" {
		return nil, errors.New("session identity is required")
	}
	if request.Method == coreprotocol.ForkSession {
		if !input.Selection.Empty() {
			return nil, errors.New("a fork keeps its source's connection; open it without selectors")
		}
		return a.ws.PrepareInvocationFork(input.SessionID)
	}
	if request.Method == coreprotocol.NewSession && input.SessionID != "" {
		return nil, errors.New("new session must not name an existing session")
	}
	if input.History != nil {
		if request.Method != coreprotocol.NewSession || input.Incognito || input.AgentSession != "" || !input.Selection.Empty() {
			return nil, errors.New("only a new saved session can import a session of another agent")
		}
		return a.ws.PrepareHistoryImport(*input.History)
	}
	if input.AgentSession != "" {
		if request.Method != coreprotocol.NewSession || input.Incognito {
			return nil, errors.New("only a new saved session can import an agent session")
		}
		return a.ws.PrepareInvocationImport(input.Selection, input.AgentSession)
	}
	if request.Method == coreprotocol.NewSession {
		return a.ws.PrepareSelectedSession(input.Selection, input.Incognito)
	}
	return a.ws.PrepareInvocationSession(input.SessionID, input.Selection)
}
