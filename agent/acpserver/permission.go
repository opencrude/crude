package acpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"crude/core/coreprotocol"
	"crude/types/conversation"
	"crude/workspace/agentstate"
)

// question is one item of an agent's question block.
type question struct {
	Question string   `json:"question"`
	Header   string   `json:"header"`
	Options  []string `json:"options"`
	Multiple bool     `json:"multiple"`
}

// Option IDs of a confirmation. They are Crude's own choices.
const (
	choiceAllow  = "allow"
	choiceAlways = "always"
	choiceDeny   = "deny"
)

// ask puts one pending decision to the client and sends the answer to
// Crude. Crude can answer the decision itself, for example when the user
// answers it in another Crude window; then ctx ends and the request is
// abandoned.
func (l *live) ask(ctx context.Context, agentID string, prompt agentstate.Prompt, toolID string) {
	decision := coreprotocol.DecisionRequest{AgentID: agentID, BlockID: prompt.BlockID}
	var ok bool
	if prompt.IsQuestion {
		ok = l.askQuestions(ctx, prompt, &decision)
	} else {
		ok = l.askConfirmation(ctx, prompt, toolID, &decision)
	}
	if !ok {
		if ctx.Err() != nil {
			return
		}
		decision = coreprotocol.DecisionRequest{AgentID: agentID, BlockID: prompt.BlockID, Cancelled: true}
		if !prompt.IsQuestion {
			decision.Cancelled, decision.Choice = false, denyChoice(prompt)
		}
	}
	var result coreprotocol.DecisionResult
	_ = l.sp.call(l.srv.ctx, coreprotocol.Decide, &decision, &result)
}

func denyChoice(prompt agentstate.Prompt) string {
	if prompt.Operation == conversation.ModelSwitchOperation {
		return conversation.ModelSwitchCancel
	}
	return choiceDeny
}

// request sends one permission request. It returns the selected option ID,
// or false when the client cancelled the request.
func (l *live) request(ctx context.Context, call acp.ToolCallUpdate, options []acp.PermissionOption) (string, bool) {
	response, err := l.srv.peer().RequestPermission(ctx, acp.RequestPermissionRequest{SessionId: acp.SessionId(l.id), ToolCall: call, Options: options})
	if err != nil || response.Outcome.Selected == nil {
		return "", false
	}
	return string(response.Outcome.Selected.OptionId), true
}

// toolCall names the tool call that a request is about. A decision that
// belongs to no announced tool call gets its own call ID.
func (l *live) toolCall(prompt agentstate.Prompt, toolID, title string, kind acp.ToolKind) acp.ToolCallUpdate {
	id := toolID
	if id == "" {
		id = "decision-" + prompt.BlockID
	}
	return acp.ToolCallUpdate{ToolCallId: acp.ToolCallId(id), Title: acp.PatchSet(title), Kind: acp.PatchSet(kind), Status: acp.PatchSet(acp.ToolCallStatusPending)}
}

func (l *live) askConfirmation(ctx context.Context, prompt agentstate.Prompt, toolID string, decision *coreprotocol.DecisionRequest) bool {
	title, kind := confirmationTitle(prompt), toolKind(prompt.Tool)
	var options []acp.PermissionOption
	switch prompt.Operation {
	case conversation.ModelSwitchOperation:
		kind = acp.ToolKindOther
		options = []acp.PermissionOption{
			{OptionId: conversation.ModelSwitchCompact, Name: "Summarize the conversation for the new model", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: conversation.ModelSwitchKeep, Name: "Send the full conversation", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: conversation.ModelSwitchCancel, Name: "Keep the current model", Kind: acp.PermissionOptionKindRejectOnce},
		}
	case conversation.PlanInvestigationHostOperation:
		kind = acp.ToolKindExecute
		options = []acp.PermissionOption{
			{OptionId: conversation.PlanInvestigationHostAllow, Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: choiceDeny, Name: "Deny", Kind: acp.PermissionOptionKindRejectOnce},
		}
	default:
		options = []acp.PermissionOption{{OptionId: choiceAllow, Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce}}
		if !prompt.InvestigationPath {
			options = append(options, acp.PermissionOption{OptionId: choiceAlways, Name: "Always allow", Kind: acp.PermissionOptionKindAllowAlways})
		}
		options = append(options, acp.PermissionOption{OptionId: choiceDeny, Name: "Deny", Kind: acp.PermissionOptionKindRejectOnce})
	}
	call := l.toolCall(prompt, toolID, title, kind)
	if detail := confirmationDetail(prompt); detail != "" {
		call.Content = acp.PatchSet([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(detail))})
	}
	choice, ok := l.request(ctx, call, options)
	if !ok {
		return false
	}
	decision.Choice = choice
	return true
}

func confirmationTitle(prompt agentstate.Prompt) string {
	for _, title := range []string{prompt.Question, strings.TrimSpace(prompt.Operation + " " + prompt.Target), prompt.Tool} {
		if title = strings.TrimSpace(title); title != "" {
			return title
		}
	}
	return "Crude asks for permission"
}

func confirmationDetail(prompt agentstate.Prompt) string {
	var lines []string
	if prompt.Target != "" && !strings.Contains(prompt.Question, prompt.Target) {
		lines = append(lines, "Target: "+prompt.Target)
	}
	if prompt.Risk != "" {
		lines = append(lines, "Risk: "+prompt.Risk)
	}
	if prompt.Reason != "" {
		lines = append(lines, prompt.Reason)
	}
	return strings.Join(lines, "\n")
}

// askQuestions asks an agent's questions one at a time. Each question is a
// permission request whose options are the question's answers.
func (l *live) askQuestions(ctx context.Context, prompt agentstate.Prompt, decision *coreprotocol.DecisionRequest) bool {
	var items []question
	if err := json.Unmarshal([]byte(prompt.QuestionsJSON), &items); err != nil || len(items) == 0 {
		return false
	}
	l.srv.mu.Lock()
	forms := l.srv.forms
	l.srv.mu.Unlock()
	if forms {
		return l.askForm(ctx, items, decision)
	}
	decision.Answers = make(map[string]string, len(items))
	decision.Questions = make(map[string]string, len(items))
	for i, item := range items {
		key := fmt.Sprintf("%d", i+1)
		decision.Questions[key] = item.Question
		if len(item.Options) == 0 {
			// ACP has no free-text answer in a permission request. Crude
			// treats an empty answer as "no preference".
			decision.Answers[key] = ""
			continue
		}
		options := make([]acp.PermissionOption, 0, len(item.Options)+1)
		for j, option := range item.Options {
			options = append(options, acp.PermissionOption{OptionId: acp.PermissionOptionId(fmt.Sprintf("%d", j)), Name: option, Kind: acp.PermissionOptionKindAllowOnce})
		}
		options = append(options, acp.PermissionOption{OptionId: "skip", Name: "Skip the questions", Kind: acp.PermissionOptionKindRejectOnce})
		title := item.Question
		if len(items) > 1 {
			title = fmt.Sprintf("Question %d of %d: %s", i+1, len(items), item.Question)
		}
		call := l.toolCall(prompt, "", title, acp.ToolKindThink)
		call.ToolCallId = acp.ToolCallId(fmt.Sprintf("question-%s-%d", prompt.BlockID, i+1))
		if item.Header != "" {
			call.Content = acp.PatchSet([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(item.Header))})
		}
		choice, ok := l.request(ctx, call, options)
		if !ok || choice == "skip" {
			return false
		}
		var index int
		if _, err := fmt.Sscanf(choice, "%d", &index); err != nil || index < 0 || index >= len(item.Options) {
			return false
		}
		decision.Answers[key] = item.Options[index]
	}
	return true
}

// askForm asks all questions in one form elicitation. Each question is a
// field: a choice list, a multiple-choice list, or free text.
func (l *live) askForm(ctx context.Context, items []question, decision *coreprotocol.DecisionRequest) bool {
	schema := acp.ElicitationSchema{Properties: make(map[string]acp.ElicitationPropertySchema, len(items))}
	for i, item := range items {
		key := fmt.Sprintf("%d", i+1)
		title, description := nonEmpty(item.Header, item.Question), item.Question
		switch {
		case len(item.Options) > 0 && item.Multiple:
			schema.Properties[key] = acp.ElicitationPropertySchema{Array: &acp.ElicitationPropertySchemaArray{
				Type: "array", Title: &title, Description: &description,
				Items: acp.MultiSelectItems{String: &acp.MultiSelectItemsString{Type: "string", Enum: item.Options}},
			}}
		case len(item.Options) > 0:
			schema.Properties[key] = acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{Type: "string", Title: &title, Description: &description, Enum: item.Options}}
		default:
			schema.Properties[key] = acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{Type: "string", Title: &title, Description: &description}}
		}
	}
	message := "Crude has a question."
	if len(items) > 1 {
		message = fmt.Sprintf("Crude has %d questions.", len(items))
	}
	response, err := l.srv.peer().CreateElicitation(ctx, acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		Mode: "form", Message: message, RequestedSchema: schema, Session: &acp.ElicitationSessionScope{SessionId: acp.SessionId(l.id)},
	}})
	if err != nil || response.Accept == nil {
		return false
	}
	decision.Answers = make(map[string]string, len(items))
	decision.Questions = make(map[string]string, len(items))
	for i, item := range items {
		key := fmt.Sprintf("%d", i+1)
		decision.Questions[key] = item.Question
		value := response.Accept.Content[key]
		switch {
		case value.String != nil:
			decision.Answers[key] = strings.TrimSpace(string(*value.String))
		case value.StringArray != nil:
			decision.Answers[key] = strings.Join(*value.StringArray, ", ")
		case value.Boolean != nil:
			decision.Answers[key] = fmt.Sprint(bool(*value.Boolean))
		case value.Integer != nil:
			decision.Answers[key] = fmt.Sprint(int64(*value.Integer))
		case value.Number != nil:
			decision.Answers[key] = fmt.Sprint(float64(*value.Number))
		default:
			decision.Answers[key] = ""
		}
	}
	return true
}
