package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/coder/acp-go-sdk"

	captypes "crude/types/capability"
)

// errFormUnsupported refuses a form whose fields Crude cannot show exactly.
var errFormUnsupported = errors.New("the agent's form has a field that Crude cannot show")

// agentForm is a form that an agent program asks the person to fill in.
type agentForm struct {
	form   captypes.Form
	toolID string
}

// newAgentForm reads an ACP form elicitation. Every field becomes one
// question; a field kind that Crude does not know refuses the whole form, so
// the agent never gets part of an answer.
func newAgentForm(request *acp.CreateElicitationForm) (agentForm, error) {
	if request == nil || strings.TrimSpace(request.Message) == "" {
		return agentForm{}, errFormUnsupported
	}
	out := agentForm{form: captypes.Form{Message: request.Message}}
	if request.Session != nil && request.Session.ToolCallId != nil {
		out.toolID = string(*request.Session.ToolCallId)
	}
	schema := request.RequestedSchema
	for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
		if name == "" {
			return agentForm{}, errFormUnsupported
		}
		field, err := formField(name, schema.Properties[name])
		if err != nil {
			return agentForm{}, err
		}
		field.Required = slices.Contains(schema.Required, name)
		out.form.Fields = append(out.form.Fields, field)
	}
	return out, nil
}

func formField(name string, property acp.ElicitationPropertySchema) (captypes.FormField, error) {
	text := func(value *string) string {
		if value == nil {
			return ""
		}
		return *value
	}
	field := captypes.FormField{Name: name}
	switch {
	case property.String != nil:
		p := property.String
		field.Type, field.Title, field.Description = "string", text(p.Title), text(p.Description)
		field.Choices = slices.Clone(p.Enum)
		field.Description += choiceLabels(p.OneOf)
		for _, option := range p.OneOf {
			field.Choices = append(field.Choices, option.Const)
		}
	case property.Number != nil:
		field.Type, field.Title, field.Description = "number", text(property.Number.Title), text(property.Number.Description)
	case property.Integer != nil:
		field.Type, field.Title, field.Description = "integer", text(property.Integer.Title), text(property.Integer.Description)
	case property.Boolean != nil:
		field.Type, field.Title, field.Description = "boolean", text(property.Boolean.Title), text(property.Boolean.Description)
		field.Choices = []string{"false", "true"}
	case property.Array != nil:
		p := property.Array
		field.Type, field.Title, field.Description = "array", text(p.Title), text(p.Description)
		switch {
		case p.Items.String != nil:
			field.Choices = slices.Clone(p.Items.String.Enum)
		case p.Items.Titled != nil:
			field.Description += choiceLabels(p.Items.Titled.AnyOf)
			for _, option := range p.Items.Titled.AnyOf {
				field.Choices = append(field.Choices, option.Const)
			}
		default:
			return field, errFormUnsupported
		}
		if len(field.Choices) == 0 {
			return field, errFormUnsupported
		}
	default:
		return field, errFormUnsupported
	}
	return field, nil
}

// choiceLabels shows the title of each titled choice next to the value that
// is sent, so the person sees what each answer means.
func choiceLabels(options []acp.EnumOption) string {
	var labels strings.Builder
	for _, option := range options {
		fmt.Fprintf(&labels, "\n%q: %q", option.Const, option.Title)
	}
	return labels.String()
}

// response turns the person's answers into the agent's form response. Only
// the values that the person gave go; a value that does not fit its field
// cancels the form.
func (f agentForm) response(reply captypes.FormReply) acp.CreateElicitationResponse {
	cancelled := acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{Action: "cancel"}}
	switch reply.Action {
	case "decline":
		return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{Action: "decline"}}
	case "accept":
	default:
		return cancelled
	}
	content := make(map[string]acp.ElicitationContentValue)
	for _, field := range f.form.Fields {
		raw, ok := reply.Values[field.Name]
		if !ok {
			continue
		}
		value, err := contentValue(field, raw)
		if err != nil {
			return cancelled
		}
		content[field.Name] = value
	}
	for _, field := range f.form.Fields {
		if _, ok := content[field.Name]; field.Required && !ok {
			return cancelled
		}
	}
	return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Action: "accept", Content: content}}
}

func contentValue(field captypes.FormField, raw string) (acp.ElicitationContentValue, error) {
	switch field.Type {
	case "string":
		text := raw
		if field.JSONChoiceInput() {
			var value *string
			if err := json.Unmarshal([]byte(raw), &value); err != nil || value == nil {
				return acp.ElicitationContentValue{}, errFormUnsupported
			}
			text = *value
		}
		if len(field.Choices) > 0 && !slices.Contains(field.Choices, text) {
			return acp.ElicitationContentValue{}, errFormUnsupported
		}
		value := acp.ElicitationContentValueString(text)
		return acp.ElicitationContentValue{String: &value}, nil
	case "number":
		number, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return acp.ElicitationContentValue{}, err
		}
		value := acp.ElicitationContentValueNumber(number)
		return acp.ElicitationContentValue{Number: &value}, nil
	case "integer":
		number, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			return acp.ElicitationContentValue{}, err
		}
		value := acp.ElicitationContentValueInteger(number)
		return acp.ElicitationContentValue{Integer: &value}, nil
	case "boolean":
		if raw != "true" && raw != "false" {
			return acp.ElicitationContentValue{}, errFormUnsupported
		}
		value := acp.ElicitationContentValueBoolean(raw == "true")
		return acp.ElicitationContentValue{Boolean: &value}, nil
	case "array":
		var items []string
		if field.JSONChoiceInput() {
			if err := json.Unmarshal([]byte(raw), &items); err != nil {
				return acp.ElicitationContentValue{}, errFormUnsupported
			}
		} else {
			for item := range strings.SplitSeq(raw, ", ") {
				if item != "" {
					items = append(items, item)
				}
			}
		}
		for _, item := range items {
			if !slices.Contains(field.Choices, item) {
				return acp.ElicitationContentValue{}, errFormUnsupported
			}
		}
		value := acp.ElicitationContentValueStringArray(items)
		return acp.ElicitationContentValue{StringArray: &value}, nil
	}
	return acp.ElicitationContentValue{}, errFormUnsupported
}

// form asks the person to fill in the agent's form during a turn.
func (s *turnSink) form(ctx context.Context, request *acp.CreateElicitationForm) acp.CreateElicitationResponse {
	f, err := newAgentForm(request)
	if err != nil {
		return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{Action: "decline"}}
	}
	// The question ends when the turn stops or the agent withdraws it.
	askCtx, stop := context.WithCancel(s.ctx)
	defer stop()
	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-askCtx.Done():
		}
	}()
	return f.response(s.turn.AskForm(askCtx, f.toolID, f.form))
}
