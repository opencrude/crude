package session

import (
	"fmt"
	"strings"
	"sync"

	"crude/agent/plan"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/types/activity"
)

// planDriftFloor is the fewest model steps an active plan may stand still
// before a reminder: several tool batches, enough for one plan step of
// ordinary work. Once the plan has completed steps, its own pace (twice the
// steps one plan step took) raises the bar; every unheeded reminder doubles it.
const planDriftFloor = 8

// planDiscipline keeps the plan banner honest without fixed counts of tool
// calls: it measures work against the plan's own pace. Its reminder rides a
// model request the run makes anyway; it never adds a request after a final
// answer, which would only make the agent answer twice.
type planDiscipline struct {
	mu sync.Mutex
	// Plan identity last observed and the work done since it changed.
	planID           string
	revision         uint64
	stepsSinceChange int
	limit            int
	// Pace: model steps spent while steps were completed.
	workSteps, completions, lastCompleted int
}

func (s *Session) planActivityFor(live *turnloop.Agent) *activity.Plan {
	if live.Depth > 0 {
		return s.ChildPlanActivity(string(live.AgentID))
	}
	return s.PlanActivity()
}

func openPlan(p *activity.Plan) bool {
	if p == nil || p.Status != string(plan.StatusActive) {
		return false
	}
	for _, step := range p.Steps {
		if step.Status == string(plan.StepPending) || step.Status == string(plan.StepInProgress) {
			return true
		}
	}
	return false
}

func (s *Session) bindPlanDiscipline(live *turnloop.Agent) {
	d := &planDiscipline{limit: planDriftFloor}
	previousPrepare := live.PrepareStep
	live.PrepareStep = func() ([]tools.ToolDef, []provider.ChatMessage) {
		var definitions []tools.ToolDef
		var notices []provider.ChatMessage
		if previousPrepare != nil {
			definitions, notices = previousPrepare()
		} else {
			definitions = append(definitions, live.FilteredTools...)
		}
		if notice := d.step(s.planActivityFor(live)); notice != "" {
			notices = append(notices, runtimeMessage(notice))
		}
		return definitions, notices
	}
}

// step runs before every model request and returns a drift reminder or "".
func (d *planDiscipline) step(p *activity.Plan) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !openPlan(p) {
		d.planID, d.revision, d.stepsSinceChange, d.limit = "", 0, 0, planDriftFloor
		return ""
	}
	if p.ID != d.planID || p.Revision != d.revision {
		if p.ID == d.planID && p.Completed > d.lastCompleted {
			d.completions += p.Completed - d.lastCompleted
		}
		d.planID, d.revision, d.lastCompleted = p.ID, p.Revision, p.Completed
		d.stepsSinceChange, d.limit = 0, planDriftFloor
		return ""
	}
	d.stepsSinceChange++
	d.workSteps++
	limit := d.limit
	if d.completions > 0 {
		limit = max(limit, 2*d.workSteps/d.completions)
	}
	if d.stepsSinceChange < limit {
		return ""
	}
	d.stepsSinceChange, d.limit = 0, 2*limit
	return rootprompt.RuntimePlanDrift(formatPlanBanner(p))
}

func formatPlanBanner(p *activity.Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Current plan: %s\n", p.Objective)
	for _, step := range p.Steps {
		fmt.Fprintf(&b, "%d. [%s] %s\n", step.Number, step.Status, step.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}
