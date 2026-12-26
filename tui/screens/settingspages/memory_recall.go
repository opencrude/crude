package settingspages

import (
	"math"
	"strconv"
	"strings"

	"crude/tui/ui"
	"crude/types/setting"
)

// The Memory Agent page sets how memories are chosen: how often while an agent
// works, and, under Advanced, a model of its own for the choice.

const (
	fieldRecallWork      = "recall-during_work"
	fieldRecallEvery     = "recall-every_rounds"
	fieldRecallAccount   = "recall-account_id"
	fieldRecallModel     = "recall-model"
	fieldRecallModelType = "recall-model_type"
)

func (m *Model) recallFields() []*ui.FieldState {
	r := m.memoryRecall
	every := ui.NumberFieldState(fieldRecallEvery, "Choose again after", r.RecallEveryRoundsOrDefault(setting.DefaultMemoryRecallEveryRounds),
		"tool rounds", "A round is one set of tool calls. A smaller number asks the model more often.")
	every.Validator = numberRange(1, math.MaxInt)
	account := ui.SelectFieldState(fieldRecallAccount, "Recall account", r.RecallAccountID, m.accountOptions(r.RecallAccountID),
		"Empty uses the Memory Agent's account. The choice sends saved memories, your request and recent actions.")
	model := ui.ModelFieldState(fieldRecallModel, "Recall model", r.RecallModel, nil,
		"Empty uses the Memory Agent's model. A fast decision model also works.")
	return []*ui.FieldState{ui.SeparatorFieldState("recall", "Memory recall"),
		ui.BoolFieldState(fieldRecallWork, "Follow the agent's work", r.RecallDuringWorkEnabled(),
			"Choose memories again while an agent works, from what it does."),
		every, account, model, modelTypeField(fieldRecallModelType, r.RecallModelType)}
}

// recallParent is the Memory Agent as its open editor would run; recall uses
// its account and model while its own are empty.
func (m *Model) recallParent() *agentParent {
	conn := resolveAgentConnection(m.value(catAgents, fieldConnection), m.value(catAgents, fieldModel), m.parentFor(parentErrand, ""))
	return &agentParent{name: setting.AgentRoleName("memory"), account: conn.account, model: conn.model, sameAccount: true}
}

func (m *Model) recallAccountID() string {
	if id := m.value(catAgents, fieldRecallAccount); id != "" {
		return id
	}
	return m.recallParent().account
}

// syncRecallConnection shows what empty recall choices use.
func (m *Model) syncRecallConnection() {
	form := m.categories[catAgents].Form
	if form == nil || form.Field(fieldRecallAccount) == nil {
		return
	}
	m.syncConnection(form, fieldRecallAccount, fieldRecallModel, m.recallParent())
}

// recallFromForm keeps unset values unless the user changed them.
func recallFromForm(form *ui.FormModel, r setting.Memory) setting.Memory {
	for _, f := range form.Fields() {
		if f.Value.Equal(f.Initial) {
			continue
		}
		v := strings.TrimSpace(f.Value.String())
		switch f.ID {
		case fieldRecallWork:
			r.RecallDuringWork = onOff(ui.BoolFieldValue(f))
		case fieldRecallEvery:
			r.RecallEveryRounds, _ = strconv.Atoi(v)
		case fieldRecallAccount:
			r.RecallAccountID = v
		case fieldRecallModel:
			r.RecallModel = v
		case fieldRecallModelType:
			r.RecallModelType = v
		}
	}
	return r
}

// validateRecall reports the first recall choice that the user must fix.
func (m *Model) validateRecall(form *ui.FormModel) (string, string) {
	r := recallFromForm(form, m.memoryRecall)
	if f := form.Field(fieldRecallEvery); f != nil {
		if f.Validate(); len(f.Errors) > 0 {
			return fieldRecallEvery, f.Errors[0]
		}
	}
	parent := m.recallParent()
	if _, model := setting.InheritAgentModel(r.RecallAccountID, r.RecallModel, parent.account, parent.model); r.RecallAccountID != "" && model == "" {
		return fieldRecallModel, "Choose a model for this account."
	}
	return "", ""
}
