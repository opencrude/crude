// Package confirmation provides the retained tool-confirmation screen.
package confirmation

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/conversation"
)

// choiceActionPrefix names a Choice as an action-bar action.
const choiceActionPrefix = "confirmation."

const (
	ScreenID  ui.ComponentID = "session-confirmation"
	FormID    ui.ComponentID = "session-confirmation/form"
	ActionsID ui.ComponentID = "session-confirmation/actions"
	// RememberID is the model switch checkbox in both placements.
	RememberID ui.ComponentID = "session-confirmation/remember"
	// InspectAgentAction navigates without deciding a permission request.
	InspectAgentAction = "confirmation.inspect-agent"
)

type Details struct {
	Question, Operation, Tool, Target, Risk, Reason, Suggestion string
	// AutoReview tells the user why Auto Review left this request to them.
	AutoReview string
	// OfferAutoReview adds the choice that opens the Auto Review Agent. The
	// owner sets it while Auto Review is off and the request can be reviewed.
	OfferAutoReview   bool
	InvestigationPath bool
	Directory         string
	// Offered limits the answers to these choice IDs, for example to what an
	// agent program offers. Empty offers all of them.
	Offered []string
	// ReviewFirst requires focus on the actions before a key can choose one.
	ReviewFirst bool
	// ShellAccess keeps scope and duration visible before a human grants access.
	ShellAccess bool
}

// Choice is one answer a tool confirmation offers. The docked screen and the
// modal frame both build their buttons from Choices, so they cannot drift.
type Choice struct {
	ID, Label, Shortcut string
	Variant             ui.ButtonVariant
}

const (
	ChoiceAllow  = "allow"
	ChoiceAlways = "always"
	ChoiceDeny   = "deny"
	// ChoiceAutoReview does not answer the request. It opens the Auto Review
	// Agent, which checks later requests for the user. It is not YOLO: the
	// reviewer still asks or denies when it is not sure.
	ChoiceAutoReview = "auto-review"
)

// Choices lists the answers in display order. Auto Review comes last so the
// three answers keep their positions.
func Choices(offerAutoReview bool) []Choice {
	choices := []Choice{
		{ID: ChoiceAllow, Label: "Allow", Shortcut: "y", Variant: ui.VariantPrimary},
		{ID: ChoiceAlways, Label: "Always allow", Shortcut: "a", Variant: ui.VariantSecondary},
		{ID: ChoiceDeny, Label: "Deny", Shortcut: "n", Variant: ui.VariantDanger},
	}
	if offerAutoReview {
		choices = append(choices, Choice{ID: ChoiceAutoReview, Label: "Auto Review…", Shortcut: "r", Variant: ui.VariantSecondary})
	}
	return choices
}

// OffersAutoReview reports whether a request can use the Auto Review choice:
// Auto Review is off and the request is not hard-blocked, which no reviewer
// may approve.
func OffersAutoReview(autoReviewOn bool, risk string) bool {
	return !autoReviewOn && risk != "blocked"
}

// Choices for host execution do not offer durable workspace permission or auto review.
func (d Details) Choices() []Choice {
	if d.Operation == conversation.ModelSwitchOperation {
		return []Choice{
			{ID: conversation.ModelSwitchCompact, Label: "Send a summary", Shortcut: "s", Variant: ui.VariantPrimary},
			{ID: conversation.ModelSwitchKeep, Label: "Send the whole chat", Shortcut: "w", Variant: ui.VariantSecondary},
			{ID: conversation.ModelSwitchCancel, Label: "Cancel", Variant: ui.VariantSecondary},
		}
	}
	if d.Operation == conversation.PlanInvestigationHostOperation {
		return []Choice{{ID: conversation.PlanInvestigationHostAllow, Label: "Allow for this plan", Shortcut: "y", Variant: ui.VariantPrimary}, {ID: ChoiceDeny, Label: "Do not run", Shortcut: "n", Variant: ui.VariantSecondary}}
	}
	choices := Choices(d.OfferAutoReview)
	// Crude asks about each investigation, self-control and capability call,
	// so it offers no lasting answer for them. An external agent offers its
	// own choices; show only those.
	noLasting := d.InvestigationPath || d.Tool == "crude_control" || d.Tool == "capability_activate"
	return slices.DeleteFunc(choices, func(c Choice) bool {
		if c.ID == ChoiceAlways && noLasting {
			return true
		}
		return c.ID != ChoiceAutoReview && len(d.Offered) > 0 && !slices.Contains(d.Offered, c.ID)
	})
}

// questionSays reports a fact that the question about a file has already.
func (d Details) questionSays(fact string) bool {
	if d.Target == "" || !strings.HasPrefix(d.Question, "Let ") || !strings.HasSuffix(d.Question, d.Target+"?") {
		return false
	}
	switch fact {
	case "risk":
		return riskLabel(d.Risk) == riskLabel("write")
	case "operation", "target":
		return true
	case "reason":
		return strings.HasSuffix(d.Reason, " files on disk")
	}
	return false
}

func (d Details) operationLabel() string {
	switch d.Operation {
	case conversation.PlanInvestigationHostOperation, operationCommit, operationPush:
		return "" // the question says it
	}
	return d.Operation
}

// The operations of the Git commands for agents (core/control_git.go).
const (
	operationCommit = "Commit"
	operationPush   = "Push"
)

// toolLabel names the tool only when the request does not say what it does.
func (d Details) toolLabel() string {
	if d.Operation != "" || d.Tool == "crude_control" {
		return ""
	}
	return d.Tool
}

func (d Details) targetLabel() string {
	switch {
	case d.Operation == operationCommit:
		return "Message"
	case d.Operation == operationPush:
		return "Commits"
	case d.Operation == "Run command", d.Tool == "crude_control":
		return "Command"
	}
	return "Target"
}

func (d Details) reasonLabel() string {
	if d.Operation == operationCommit {
		return "Files"
	}
	return "Reason"
}

// HostDetails puts the permission warning before the command and folder. The
// modal and dock show the same scope and decision-critical details.
func (d Details) HostDetails() string {
	var lines []string
	for _, field := range []struct{ label, value string }{
		{"", d.Reason}, {"Command: ", d.Target}, {"Folder: ", d.Directory}, {"", d.Suggestion},
	} {
		if field.value != "" {
			lines = append(lines, field.label+field.value)
		}
	}
	return strings.Join(lines, "\n")
}

type ResultMsg struct {
	Target   *Screen
	Choice   string
	Remember bool
}

// CancelMsg asks the shell to confirm Stop. Keep the permission pending
// until the user actually chooses to stop.
type CancelMsg struct{ Target *Screen }

type Screen struct {
	ui.Base
	tokens          *ui.TokenSet
	details         Details
	form            *ui.Form
	actions         *ui.ActionBar
	remember        *ui.ToggleButton
	decisionPending bool
	// floating marks the floating request window. Only there does Inspect
	// agent apply: in a deck the request already sits with its agent.
	floating bool
	// surface is the fill of the form and actions: the shell background in
	// a session deck, the popup fill in the floating window.
	surface ui.SemanticColor
	phone   phoneCard
}

// modelSwitchNote explains the choices of a model switch.
const modelSwitchNote = "What must it read? A summary uses fewer tokens. The whole chat keeps every detail, but the work pauses if it does not fit. You can change your choice in Settings > General."

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	s := &Screen{Base: ui.NewBase(ScreenID), tokens: ui.NewTokenSet(th), surface: ui.ColorBg}
	s.Reset(Details{})
	return s
}

func (s *Screen) Reset(details Details) {
	s.details = details
	hostConsent := details.Operation == conversation.PlanInvestigationHostOperation
	modelSwitch := details.Operation == conversation.ModelSwitchOperation
	// The question is the title. How to answer it is a hint below.
	title := details.Question
	if modelSwitch {
		title = "Switch to " + details.Target + "?"
	}
	if title == "" {
		title = "Confirmation required"
	}
	s.remember, s.decisionPending = nil, false
	if modelSwitch {
		s.form = ui.NewDockedReadingForm(FormID, title, modelSwitchNote, s.tokens)
		s.remember = ui.NewRememberChoiceToggle(RememberID, "confirmation.remember", s.tokens)
		s.remember.SetCancelAction("confirmation.cancel")
	} else if details.ShellAccess {
		s.form = ui.NewDockedReadingForm(FormID, title, details.Reason+"\n"+details.Target+"\n"+details.Suggestion, s.tokens)
	} else if hostConsent {
		s.form = ui.NewDockedReadingForm(FormID, title, details.HostDetails(), s.tokens)
	} else {
		model := ui.NewFormModel()
		for _, field := range []struct{ id, label, value string }{
			{"risk", "Risk", details.riskLabel()}, {"operation", "Operation", details.operationLabel()},
			{"tool", "Tool", details.toolLabel()}, {"target", details.targetLabel(), details.Target},
			{"folder", "Folder", details.Directory}, {"reason", details.reasonLabel(), details.Reason}, {"suggestion", "Suggestion", details.Suggestion},
			{"auto-review", "Auto Review", details.AutoReview},
		} {
			if field.value == "" || details.questionSays(field.id) {
				continue
			}
			// The person decides about these values, so they wrap and are
			// never cut.
			model.AddField(ui.ReadOnlyFieldState(field.id, field.label, field.value, ""))
		}
		s.form = ui.NewDockedForm(FormID, model, title, "", s.tokens)
	}
	if hostConsent && !details.ReviewFirst {
		for _, choice := range details.Choices() {
			s.form.SetChordAction(choice.Shortcut, choiceActionPrefix+choice.ID)
		}
	}
	s.actions = ui.NewDockedActionBar(ActionsID, s.tokens, s.actionButtons()...)
	s.actions.SetAlignEnd(true)
	s.actions.SetCancelAction("confirmation.cancel")
	s.actions.SetWrap(true)
	s.actions.SetSpaced(true)
	s.form.SetSpaced(true)
	s.SetSurfaceBackground(s.surface)
	for index, choice := range details.Choices() {
		if choice.ID == ChoiceDeny || choice.ID == conversation.ModelSwitchCancel {
			s.actions.FocusButton(index)
			break
		}
	}
	s.buildPhone()
}

// KeyHints names the keys of the answers for the footer.
func (s *Screen) KeyHints() []ui.HintSegment { return s.actions.KeyHints(s.details.ReviewFirst) }

// InitialFocus keeps keys on the request details until the user moves to the
// actions. Clicking a button is deliberate and needs no extra keyboard step.
func (s *Screen) InitialFocus() ui.ComponentID {
	if s.details.ReviewFirst {
		return ScreenID
	}
	return ActionsID
}

// actionButtons lists the request's choices. Inspect agent is offered only in
// the floating request window.
func (s *Screen) actionButtons() []ui.ActionBarButton {
	choices := s.details.Choices()
	buttons := make([]ui.ActionBarButton, 0, len(choices)+1)
	for _, choice := range choices {
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, choice.ID), Label: choice.Label,
			Action: choiceActionPrefix + choice.ID, Shortcut: choice.Shortcut, Variant: choice.Variant, Enabled: !s.decisionPending})
	}
	if s.floating {
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "inspect"), Label: "Inspect agent",
			Action: InspectAgentAction, Variant: ui.VariantSecondary, Enabled: true})
	}
	return buttons
}

// SetFloating tells the screen whether it is shown in the floating request
// window or in a session deck, so it offers Inspect agent only where it
// applies and paints on the fill of that place. The focused choice is kept.
func (s *Screen) SetFloating(floating bool) {
	if s.floating == floating {
		return
	}
	s.floating = floating
	s.actions.SetButtons(s.actionButtons()...)
	s.SetSurfaceBackground(ui.PlacementSurface(floating))
}

// Dismiss clears the current request and its unsaved choices.
func (s *Screen) Dismiss() { s.Reset(Details{}) }

// Details identifies the request shown by this screen.
func (s *Screen) Details() Details { return s.details }

// Children returns the controls in focus order for this request.
func (s *Screen) Children() []ui.Component {
	if s.phone.on {
		return s.phoneChildren()
	}
	if s.remember != nil {
		return []ui.Component{s.form, s.remember, s.actions}
	}
	return []ui.Component{s.form, s.actions}
}

// SetDecisionPending prevents another decision while its preference is saving.
func (s *Screen) SetDecisionPending(pending bool) {
	s.decisionPending = pending
	if s.remember != nil {
		s.remember.SetDisabled(pending)
	}
	s.actions.SetButtons(s.actionButtons()...)
}

// DecisionPending reports whether the current choice is still saving.
func (s *Screen) DecisionPending() bool { return s.decisionPending }

// ClearRememberChoice leaves the request ready for a one-time answer after a save failure.
func (s *Screen) ClearRememberChoice() {
	if s.remember != nil {
		s.remember.SetChecked(false)
	}
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.form.SetTokens(tokens)
	if s.remember != nil {
		s.remember.SetTokens(tokens)
	}
	s.actions.SetTokens(tokens)
	s.paintPhoneSurfaces()
}

// SetSurfaceBackground places the form and actions on one fill; a rebuilt
// request keeps it.
func (s *Screen) SetSurfaceBackground(role ui.SemanticColor) {
	s.surface = role
	if s.form != nil {
		s.form.SetSurfaceBackground(role)
	}
	if s.actions != nil {
		s.actions.SetSurfaceBackground(role)
	}
	if s.remember != nil {
		s.remember.SetSurfaceBackground(role)
	}
	s.paintPhoneSurfaces()
}
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: s.PreferredHeight(cs.MaxW, cs.MaxH)})
}

var _ ui.PreferredHeightComponent = (*Screen)(nil)

func (s *Screen) PreferredHeight(width, maxHeight int) int {
	if s.phone.on {
		return s.phoneHeight(width, maxHeight)
	}
	chrome := s.actions.PreferredHeightAtWidth(width)
	if s.remember != nil {
		chrome++
	}
	return min(maxHeight, s.form.PreferredHeightAtWidth(width, max(0, maxHeight-chrome))+chrome)
}
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if s.phone.on {
		s.layoutPhone(ctx, r)
		return
	}
	chrome := min(r.H, s.actions.PreferredHeightAtWidth(r.W))
	body := r.H - chrome
	if s.remember != nil {
		h := min(1, body)
		body -= h
		size := s.remember.Measure(ctx, ui.Constraints{MaxW: r.W, MaxH: h})
		s.remember.Layout(ctx, ui.Rect{Y: body, W: size.W, H: h})
	}
	s.form.Layout(ctx, ui.Rect{W: r.W, H: body})
	s.actions.Layout(ctx, ui.Rect{Y: r.H - chrome, W: r.W, H: chrome})
}

// Paint draws the phone card's title and box; every other part paints itself.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	if s.phone.on {
		s.paintPhone(buf, ox, oy)
	}
}

// Handle routes reader navigation without activating an unfocused choice.
func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	key := evt.Key
	if s.decisionPending {
		return ui.EventResult{Handled: true}
	}
	if page := s.form.ReadPage(key); page.Handled {
		return page
	}
	switch key.Code {
	case tea.KeyEsc:
		return s.cancel()
	case tea.KeyTab:
		target := ActionsID
		if ctx.Focused && s.details.ReviewFirst && s.remember != nil && !key.Mod.Contains(tea.ModShift) {
			target = RememberID
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: target}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	if s.details.ReviewFirst {
		return ui.EventResult{Handled: true}
	}
	switch key.Code {
	case tea.KeyLeft, tea.KeyRight:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: ActionsID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case tea.KeyEnter:
		if s.details.Operation == conversation.ModelSwitchOperation {
			return s.result(conversation.ModelSwitchCancel)
		}
		if s.details.Operation == conversation.PlanInvestigationHostOperation {
			return s.result(ChoiceDeny)
		}
		return s.result(ChoiceAllow)
	}
	for _, choice := range s.details.Choices() {
		if key.String() == choice.Shortcut {
			return s.result(choice.ID)
		}
	}
	return ui.EventResult{}
}
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if action.ID == InspectAgentAction {
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: InspectAgentAction, Payload: s}}
	}
	if action.ID == "confirmation.remember" && s.remember != nil {
		if !s.decisionPending {
			s.remember.SetChecked(!s.remember.Checked())
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	if action.ID == "confirmation.cancel" || action.ID == "form.cancel" {
		return s.cancel()
	}
	if choice, ok := strings.CutPrefix(action.ID, choiceActionPrefix); ok {
		for _, offered := range s.details.Choices() {
			if offered.ID == choice {
				return s.result(choice)
			}
		}
	}
	if action.ID == "form.exit.forward" || action.ID == "form.exit.backward" {
		if action.ID == "form.exit.backward" || s.details.Operation == conversation.PlanInvestigationHostOperation {
			s.actions.FocusLast()
		} else {
			s.actions.FocusFirst()
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: ActionsID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	if action.ID == "actionbar.exit.forward" || action.ID == "actionbar.exit.backward" {
		if s.remember != nil {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: RememberID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if action.ID == "actionbar.exit.backward" {
			s.form.FocusLast()
		} else {
			s.form.FocusFirst()
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: FormID}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{Action: &action}
}
func (s *Screen) result(choice string) ui.EventResult {
	if s.decisionPending {
		return ui.EventResult{Handled: true}
	}
	remember := s.remember != nil && s.remember.Checked()
	result := ui.EventResult{Handled: true, Cmd: func() tea.Msg {
		return ResultMsg{Target: s, Choice: choice, Remember: remember}
	}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	if choice != ChoiceAutoReview && s.remember == nil {
		// Auto Review answers nothing, so the request stays on screen.
		result.Action = &ui.Action{ID: "panel.close"}
	}
	return result
}
func (s *Screen) cancel() ui.EventResult {
	if s.remember != nil {
		return s.result(conversation.ModelSwitchCancel)
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg {
		return CancelMsg{Target: s}
	}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}
func (s *Screen) Semantics() ui.Semantics {
	if s.remember != nil {
		return ui.Semantics{Role: ui.RoleDialog, Label: "Change of model"}
	}
	return ui.Semantics{Role: ui.RoleDialog, Label: "Tool confirmation"}
}

// ControlMetadata keeps permission decisions human-owned. Inspect is local
// navigation only and cannot acquire the authority of the decision beside it.
func (s *Screen) ControlMetadata(_ ui.ComponentID, action string) (control.Effect, bool, error) {
	if action == InspectAgentAction {
		return control.Write, false, nil
	}
	return control.Authority, true, nil
}

// riskLabel says in plain words what a request can do.
func (d Details) riskLabel() string {
	if d.Operation == operationCommit || d.Operation == operationPush {
		return "" // the question says what it changes
	}
	return riskLabel(d.Risk)
}

func riskLabel(risk string) string {
	switch risk {
	case "blocked":
		return "Blocked"
	case "destructive":
		return "Can destroy data"
	case "project-write", "write":
		return "Changes files"
	case "network":
		return "Uses the network"
	case "unknown":
		return "Not checked"
	case "safe":
		return "Read only"
	}
	return risk
}

var _ ui.Component = (*Screen)(nil)
var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)
