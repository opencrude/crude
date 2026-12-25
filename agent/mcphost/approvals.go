package mcphost

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/core/coreprotocol"
	"crude/types/conversation"
	"crude/workspace/agentstate"
)

// An agent's decisions go to the person in Crude, as for any agent. When the
// app's MCP session takes forms (MCP elicitation), the host also asks the
// person in the app, on the tool call that waits, so the person can answer
// where they are. The first answer wins: an answer in Crude withdraws the
// form, and an answer in the app goes to Crude as the person's answer. The
// app's model never sees or answers a decision.

// ask is one decision that an agent of a driven session waits for.
type ask struct {
	root    string
	agentID string
	prompt  agentstate.Prompt
	ctx     context.Context
	cancel  context.CancelFunc
	// to is the call that shows the decision in the app.
	to *call
}

// Choice IDs of a confirmation; they are Crude's own choices.
const (
	choiceAllow  = "allow"
	choiceAlways = "always"
	choiceDeny   = "deny"
)

// workspaceChanged reads the decisions that each driven agent and its
// subagents wait for. It runs with the workspace's lock held.
func (h *Host) workspaceChanged(sp *space) {
	h.mu.Lock()
	accounts := make([]*account, 0, len(h.accounts))
	for _, a := range h.accounts {
		accounts = append(accounts, a)
	}
	h.mu.Unlock()
	for _, a := range accounts {
		a.mu.Lock()
		clients := make([]*client, 0, len(a.clients))
		for _, c := range a.clients {
			clients = append(clients, c)
		}
		a.mu.Unlock()
		for _, c := range clients {
			c.mu.Lock()
			agent := c.bound.agent
			c.mu.Unlock()
			if agent == "" || sp.view.AgentMgr == nil {
				continue
			}
			root := sp.view.AgentMgr.Node(agent)
			if root == nil {
				continue
			}
			pending := map[string]*ask{}
			var walk func(*agentstate.Node)
			walk = func(n *agentstate.Node) {
				if prompt, ok := sp.view.PromptFor(n.ID); ok && prompt.BlockID != "" {
					pending[prompt.BlockID] = &ask{root: sp.root, agentID: n.ID, prompt: prompt}
				}
				for _, child := range n.Children {
					walk(child)
				}
			}
			walk(root)
			c.syncAsks(pending)
		}
	}
}

// syncAsks keeps the client's decisions current: it offers each new one to
// a waiting call and withdraws each one that was answered.
func (c *client) syncAsks(pending map[string]*ask) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, next := range pending {
		if c.asks[id] == nil {
			next.ctx, next.cancel = context.WithCancel(c.acct.h.ctx)
			c.asks[id] = next
		}
	}
	for id, old := range c.asks {
		if pending[id] == nil {
			old.cancel()
			delete(c.asks, id)
		}
	}
	c.offerLocked()
}

// offerLocked gives each decision that no call took yet to a call that
// waits for its result: the call of the same tool first.
func (c *client) offerLocked() {
	ids := make([]string, 0, len(c.asks))
	for id := range c.asks {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		next := c.asks[id]
		if next.to != nil {
			continue
		}
		var target *call
		for waiting := range c.calls {
			if !waiting.waits || waiting.finished() {
				continue
			}
			if target == nil || waiting.name == next.prompt.Tool && target.name != next.prompt.Tool || waiting.name == target.name && waiting.seq < target.seq {
				target = waiting
			}
		}
		if target == nil {
			continue
		}
		select {
		case target.asks <- next:
			next.to = target
		default:
		}
	}
}

// releaseAsksLocked takes back the decisions of a call that no longer waits,
// so that another call can show them.
func (c *client) releaseAsksLocked(gone *call) {
	for _, pending := range c.asks {
		if pending.to == gone {
			pending.to = nil
		}
	}
	for {
		select {
		case <-gone.asks:
			continue
		default:
		}
		break
	}
	c.offerLocked()
}

// takesForms reports whether the app's MCP session takes form elicitation.
func takesForms(ss *mcp.ServerSession) bool {
	params := ss.InitializeParams()
	return params != nil && params.Capabilities != nil && params.Capabilities.Elicitation != nil
}

// elicit asks the person in the app about one decision and gives Crude
// their answer. A dismissed form leaves the decision to Crude.
func (a *account) elicit(callCtx context.Context, ss *mcp.ServerSession, shown *call, next *ask) {
	if ss == nil || !takesForms(ss) {
		return
	}
	c := a.clientFor(ss)
	count := func(change int) {
		c.mu.Lock()
		shown.forms += change
		c.mu.Unlock()
	}
	count(1)
	defer count(-1)
	ctx, cancel := context.WithCancel(next.ctx)
	defer cancel()
	stop := context.AfterFunc(callCtx, cancel)
	defer stop()
	params, decide, ok := elicitation(next)
	if !ok {
		return
	}
	result, err := ss.Elicit(ctx, params)
	if err != nil || ctx.Err() != nil {
		return
	}
	decision := decide(result)
	if decision == nil {
		return
	}
	decision.AgentID, decision.BlockID = next.agentID, next.prompt.BlockID
	if err := a.h.link.decide(a.h.ctx, next.root, decision); err != nil {
		a.h.warn("decision_failed", "account", a.id, "block", next.prompt.BlockID, "error", err.Error())
	}
}

// elicitation is the form of one decision, and how its answer becomes
// Crude's decision.
func elicitation(next *ask) (*mcp.ElicitParams, func(*mcp.ElicitResult) *coreprotocol.DecisionRequest, bool) {
	prompt := next.prompt
	if prompt.IsQuestion {
		return questionForm(prompt)
	}
	type option struct{ id, label string }
	var options []option
	deny := choiceDeny
	switch prompt.Operation {
	case conversation.ModelSwitchOperation:
		deny = conversation.ModelSwitchCancel
		options = []option{
			{conversation.ModelSwitchCompact, "Summarize the conversation for the new model"},
			{conversation.ModelSwitchKeep, "Send the full conversation"},
			{conversation.ModelSwitchCancel, "Keep the current model"},
		}
	case conversation.PlanInvestigationHostOperation:
		options = []option{{conversation.PlanInvestigationHostAllow, "Allow"}, {choiceDeny, "Deny"}}
	default:
		for _, candidate := range []option{{choiceAllow, "Allow once"}, {choiceAlways, "Always allow"}, {choiceDeny, "Deny"}} {
			if prompt.Offers(candidate.id) {
				options = append(options, candidate)
			}
		}
	}
	if len(options) == 0 {
		return nil, nil, false
	}
	labels := make([]string, len(options))
	for i, o := range options {
		labels[i] = o.label
	}
	message := "Crude asks you before the agent goes on: " + decisionTitle(prompt)
	if detail := strings.TrimSpace(prompt.Reason); detail != "" {
		message += "\n\n" + detail
	}
	params := &mcp.ElicitParams{Mode: "form", Message: message, RequestedSchema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"answer": map[string]any{"type": "string", "title": "Your answer", "enum": labels},
		},
		"required": []string{"answer"},
	}}
	decide := func(result *mcp.ElicitResult) *coreprotocol.DecisionRequest {
		switch result.Action {
		case "decline":
			return &coreprotocol.DecisionRequest{Choice: deny}
		case "accept":
			answer, _ := result.Content["answer"].(string)
			for _, o := range options {
				if o.label == answer {
					return &coreprotocol.DecisionRequest{Choice: o.id}
				}
			}
		}
		return nil
	}
	return params, decide, true
}

// decisionTitle says in one line what the person must decide.
func decisionTitle(prompt agentstate.Prompt) string {
	if prompt.IsQuestion {
		var items []question
		if err := json.Unmarshal([]byte(prompt.QuestionsJSON), &items); err == nil && len(items) > 0 {
			var out []string
			for _, item := range items {
				out = append(out, firstText(item.Question, item.Header))
			}
			return strings.Join(out, " ")
		}
	}
	return firstText(prompt.Question, strings.TrimSpace(prompt.Operation+" "+prompt.Target), prompt.Tool, "An action")
}

type question struct {
	Question string   `json:"question"`
	Header   string   `json:"header"`
	Options  []string `json:"options"`
	Multiple bool     `json:"multiple"`
}

// questionForm asks an agent's questions in one form.
func questionForm(prompt agentstate.Prompt) (*mcp.ElicitParams, func(*mcp.ElicitResult) *coreprotocol.DecisionRequest, bool) {
	var items []question
	if err := json.Unmarshal([]byte(prompt.QuestionsJSON), &items); err != nil || len(items) == 0 {
		return nil, nil, false
	}
	properties := map[string]any{}
	for i, item := range items {
		key := fmt.Sprintf("%d", i+1)
		field := map[string]any{"type": "string", "title": firstText(item.Header, item.Question), "description": item.Question}
		if len(item.Options) > 0 && !item.Multiple {
			field["enum"] = item.Options
		}
		properties[key] = field
	}
	message := "The agent has a question for you."
	if len(items) > 1 {
		message = fmt.Sprintf("The agent has %d questions for you.", len(items))
	}
	params := &mcp.ElicitParams{Mode: "form", Message: message, RequestedSchema: map[string]any{"type": "object", "properties": properties}}
	decide := func(result *mcp.ElicitResult) *coreprotocol.DecisionRequest {
		switch result.Action {
		case "decline":
			return &coreprotocol.DecisionRequest{Cancelled: true}
		case "accept":
			decision := &coreprotocol.DecisionRequest{Answers: map[string]string{}, Questions: map[string]string{}}
			for i, item := range items {
				key := fmt.Sprintf("%d", i+1)
				decision.Questions[key] = item.Question
				if value, ok := result.Content[key]; ok && value != nil {
					decision.Answers[key] = strings.TrimSpace(fmt.Sprint(value))
				} else {
					decision.Answers[key] = ""
				}
			}
			return decision
		}
		return nil
	}
	return params, decide, true
}

func firstText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
