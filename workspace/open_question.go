package workspace

import (
	"context"
	"strconv"
	"strings"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/conversation"
	"crude/workspace/agentstate"
)

// open_question.go answers a question that an agent asked without waiting. The
// session owns the question. The answer is a message of the person: it steers
// the turn that runs, or starts the next one.

func (w *Workspace) openQuestions(agentID string) (*session.Session, []session.OpenQuestion) {
	if w == nil || w.AgentMgr == nil {
		return nil, nil
	}
	node, owner := w.AgentMgr.Node(agentID), w.SessionsByAgent[agentID]
	if node == nil || node.Parent != nil || owner == nil || owner.backend == nil {
		return nil, nil
	}
	return owner.backend, owner.backend.OpenQuestions()
}

// OpenQuestion returns the oldest question of a main agent that waits for the
// person, and how many wait.
func (w *Workspace) OpenQuestion(agentID string) (*agentstate.Prompt, int) {
	_, questions := w.openQuestions(agentID)
	if len(questions) == 0 {
		return nil, 0
	}
	return &agentstate.Prompt{BlockID: questions[0].ID, QuestionsJSON: questions[0].Questions, IsQuestion: true, Open: true}, len(questions)
}

func (w *Workspace) questionIsOpen(agentID, blockID string) bool {
	question, _ := w.OpenQuestion(agentID)
	return question != nil && question.BlockID == blockID
}

// OwnsDecision reports whether the agent waits for this decision, or asked it and
// goes on.
func (w *Workspace) OwnsDecision(agentID, blockID string) bool {
	node := w.AgentMgr.Node(agentID)
	return blockID != "" && node != nil && node.State != nil && (node.State.PendingBlockID == blockID || w.questionIsOpen(agentID, blockID))
}

// OpenQuestionAnswer is the person's answer to an open question as their message.
// It reports false when the agent waits for the answer itself, or when the
// question is closed.
func (w *Workspace) OpenQuestionAnswer(agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) (provider.UserInput, bool) {
	if !w.questionIsOpen(agentID, blockID) {
		return provider.UserInput{}, false
	}
	input := provider.UserInput{InternalID: "answer-" + blockID, Origin: provider.OriginHuman, QuestionID: blockID}
	if cancelled {
		input.Text = "I closed your question without an answer."
	} else {
		input.Text = questionAnswerMessage(answers, questions)
		for i := 1; i <= len(answers); i++ {
			input.ReferenceIDs = append(input.ReferenceIDs, references[strconv.Itoa(i)]...)
		}
	}
	return input, true
}

// questionAnswerMessage writes each question as a quote above its answer, which
// reads well in the chat and names the question for the agent.
func questionAnswerMessage(answers, questions map[string]string) string {
	var text strings.Builder
	for i := 1; i <= len(answers); i++ {
		key := strconv.Itoa(i)
		if i > 1 {
			text.WriteString("\n\n")
		}
		if question := strings.TrimSpace(questions[key]); question != "" {
			text.WriteString("> " + strings.ReplaceAll(question, "\n", "\n> ") + "\n\n")
		}
		answer := strings.TrimSpace(answers[key])
		if answer == "" {
			answer = "(no answer)"
		}
		text.WriteString(answer)
	}
	return text.String()
}

// CloseQuestion removes a question whose answer the agent accepted.
func (w *Workspace) CloseQuestion(agentID, blockID string) bool {
	backend, _ := w.openQuestions(agentID)
	return backend != nil && backend.CloseQuestion(blockID)
}

// deliverQuestionAnswer is for a shell in the same process. The core admits the
// message as it admits every other one.
func (w *Workspace) deliverQuestionAnswer(agentID string, input provider.UserInput) bool {
	if !w.SteerAgent(agentID, input) {
		if !w.SubmitAgentInput(agentID, input) {
			return false
		}
		state := w.AgentMgr.Node(agentID).State
		state.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: input.InternalID, Role: conversation.RoleUser, Origin: input.Origin, Content: input.Text, Time: time.Now()})
		state.SubmitInput(input.Text)
		w.agentRevision++
	}
	return w.CloseQuestion(agentID, input.QuestionID)
}

// relayQuestionAnswer delivers what somebody other than the person says about an
// open question. It never counts as the person's word.
func (w *Workspace) relayQuestionAnswer(agentID, blockID, sender, text string) bool {
	if w.Collaboration == nil {
		return false
	}
	_, err := w.Collaboration.Publish(context.Background(), collaboration.PublishRequest{
		SenderID: agentID, SenderName: sender, IdempotencyKey: "question-answer:" + agentID + ":" + blockID,
		RecipientIDs: []string{agentID}, Origin: collaboration.OriginRuntime, Kind: collaboration.EventPeerNote, Body: text,
	})
	if err != nil {
		if w.Logger != nil {
			w.Logger.Warn("WORKSPACE", "relay_answer_failed", "agent_id", agentID, "error", err.Error())
		}
		return false
	}
	return w.CloseQuestion(agentID, blockID)
}
