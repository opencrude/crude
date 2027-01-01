package agentstate

import (
	"slices"

	"crude/types/conversation"
)

// Effects describes notifications produced by one event reduction. Changed
// flags distinguish an explicit reset from an event that leaves a value alone.
// The caller owns presentation and scheduling; these values contain no commands
// or callbacks.
type Effects struct {
	Status          string
	StatusChanged   bool
	ThinkingChanged bool
	Thinking        bool
	Streaming       bool
	Blocking        bool
	Prompt          *Prompt
	DismissBlockID  string
	DismissPrompt   bool
	Done            *DoneResult
	Error           *ErrorResult
}

// Prompt retains the exact pending block identity and prompt payload.
type Prompt struct {
	BlockID           string
	Question          string
	Operation         string
	Tool              string
	Target            string
	Risk              string
	Reason            string
	Suggestion        string
	InvestigationPath bool
	Directory         string
	// Choices limits a tool approval to these answers ("allow", "always",
	// "deny"), for example to what an agent program offers. Empty offers
	// all three.
	Choices []string
	// AutoReview tells the user why Auto Review left this request to them.
	AutoReview    string
	QuestionsJSON string
	IsQuestion    bool
	// Open marks a question that the agent does not wait for.
	Open bool
	// PersonDecides means that the person's settings keep this answer for
	// them in every permission mode.
	PersonDecides bool
}

// NeedsPerson reports a confirmation that neither Auto Review nor YOLO answers.
func (p Prompt) NeedsPerson() bool {
	return p.PersonDecides || conversation.RequiresHumanConsent(p.Operation)
}

// AcceptsConfirmation keeps plan-scoped host consent distinct from a normal
// tool approval, including one automatically granted by a shell.
func (p Prompt) AcceptsConfirmation(blockID, choice string) bool {
	if p.IsQuestion || p.BlockID != blockID || blockID == "" {
		return false
	}
	if p.Operation == conversation.ModelSwitchOperation {
		return conversation.ModelSwitchChoice(choice)
	}
	if p.Operation == conversation.PlanInvestigationHostOperation {
		return choice == conversation.PlanInvestigationHostAllow || choice == "deny"
	}
	return p.Offers(choice)
}

// Offers reports whether a tool approval offers the answer: allow, always or
// deny. A plan investigation path never offers always.
func (p Prompt) Offers(choice string) bool {
	switch choice {
	case "allow", "deny":
	case "always":
		if p.InvestigationPath {
			return false
		}
	default:
		return false
	}
	return len(p.Choices) == 0 || slices.Contains(p.Choices, choice)
}

// DoneResult describes terminal acknowledgement and its reason.
type DoneResult struct {
	AgentID string
	Reason  string
}

// ErrorResult carries the error text to present when a turn fails.
type ErrorResult struct {
	AgentID string
	Err     string
}

func (e *Effects) setStatus(status string) {
	e.Status, e.StatusChanged = status, true
}

func (e *Effects) setThinking(thinking, streaming, blocking bool) {
	e.ThinkingChanged = true
	e.Thinking, e.Streaming, e.Blocking = thinking, streaming, blocking
}
