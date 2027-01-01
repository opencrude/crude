package core

import (
	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace"
)

// openAnswer is the person's answer to a question that the agent left open.
type openAnswer struct {
	agentID string
	input   provider.UserInput
}

// questionAnswer reads a decision about an open question. Every other decision
// resolves the block that an agent waits at.
func (a *actor) questionAnswer(request coreprotocol.Request) (openAnswer, bool) {
	if request.Method != coreprotocol.Decide {
		return openAnswer{}, false
	}
	var decision coreprotocol.DecisionRequest
	if err := rpccall.DecodeRequest(request, &decision); err != nil || decision.Choice != "" || decision.Reject != "" {
		return openAnswer{}, false
	}
	input, open := a.ws.OpenQuestionAnswer(decision.AgentID, decision.BlockID, decision.Answers, decision.Questions, decision.References, decision.Cancelled)
	return openAnswer{agentID: decision.AgentID, input: input}, open
}

// questionAnswered closes the question when the agent has the answer, or keeps it
// for another try.
func (a *actor) questionAnswered(request coreprotocol.Request, answer openAnswer, result coreprotocol.InputResult) coreprotocol.Response {
	accepted := false
	switch result.Status {
	case workspace.InputAdmissionSteered, workspace.InputAdmissionAccepted, workspace.InputAdmissionQueued, workspace.InputAdmissionPreservationPending:
		accepted = a.ws.CloseQuestion(answer.agentID, answer.input.QuestionID)
		a.changed([]string{answer.agentID})
	}
	return rpccall.Respond(request, coreprotocol.DecisionResult{Accepted: accepted})
}
