package workspace

import (
	"crude/types/control"
	"crude/types/conversation"
)

// ResolveQuestionControl runs under the workspace actor after caller admission.
// The exact retained prompt prevents question input from approving permissions.
func (w *Workspace) ResolveQuestionControl(caller control.Caller, sessionID, agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) bool {
	owner := w.SessionForAgent(agentID)
	if owner != nil && owner.SessionID == sessionID && w.questionIsOpen(agentID, blockID) {
		name := caller.ClientID
		if caller.Kind == control.AgentCaller {
			name = caller.AgentID
		}
		text := name + " closed your question without an answer from the user."
		if !cancelled {
			answer, ok := formatQuestionAnswers(answers, questions)
			if !ok {
				return false
			}
			text = "Answer from " + name + ", not from the user:\n" + answer
		}
		return w.relayQuestionAnswer(agentID, blockID, name, text)
	}
	prompt, ok := w.agentPrompts[agentID]
	if !ok || !prompt.IsQuestion || prompt.BlockID != blockID || owner == nil || owner.SessionID != sessionID {
		return false
	}
	kind, id := "external", caller.ClientID
	if caller.Kind == control.AgentCaller {
		kind, id = "agent", caller.AgentID
	}
	reply := conversation.BlockResponse{RequestID: blockID, Outcome: conversation.BlockAnswered, AttributionKind: kind, AttributionID: id}
	if cancelled {
		reply.Outcome = conversation.BlockUserCancelled
	} else {
		text, ok := formatQuestionAnswers(answers, questions)
		if !ok {
			return false
		}
		reply.Value = text
		reply.HumanReferences = answerReferences(references)
	}
	return w.resolveAgentBlock(agentID, reply)
}
