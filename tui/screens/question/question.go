// Package question provides the retained session question screen.
package question

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/input"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/voicelink"
)

const (
	ScreenID      ui.ComponentID = "session-question"
	ActionsID     ui.ComponentID = "session-question/actions"
	RailID        ui.ComponentID = "session-question/rail"
	RailScrollID  ui.ComponentID = "session-question/rail-scroll"
	RailDividerID ui.ComponentID = "session-question/rail-divider"
	// InspectAgentAction navigates to this request's agent without answering it.
	InspectAgentAction = "question.inspect-agent"

	customOptionID = "custom"
)

// Item is the presentation-neutral question payload supplied by the blocking
// tool event. Options are immutable screen input; answers remain retained UI
// state until the screen emits a result.
type Item struct {
	Question string   `json:"question"`
	Header   string   `json:"header,omitempty"`
	Options  []string `json:"options,omitempty"`
	Multiple bool     `json:"multiple,omitempty"`
}

type Result struct {
	Answers   map[string]string
	Questions map[string]string
	// References lists, by answer key, the attachments of each answer's
	// write-in, in draft order. Only a write-in that is part of the answer
	// carries them.
	References map[string][]string
}

type ResultMsg struct {
	Target *Screen
	Result Result
}

type CancelMsg struct{ Target *Screen }

// Screen composes a wrapped question/choice reader, bounded native write-in,
// optional question rail, explicit review, and pinned ActionBar. Answers have
// one retained owner until explicit Submit; neither choosing the last option
// nor committing a write-in resolves the request.
type Screen struct {
	ui.Base
	tokens     *ui.TokenSet
	items      []Item
	answers    []string
	choices    [][]string
	railLabels []string
	index      int
	// composers holds each question's write-in: the shared composer engine,
	// so drafts, attachments and undo stay with their own question.
	composers   []*input.Model
	newComposer ComposerFactory

	railRows    *ui.List
	options     *answerList
	input       *answerComposer
	actions     *ui.ActionBar
	railGate    *focusGate
	optionsGate *focusGate
	inputGate   *focusGate
	railScroll  *ui.ScrollbarControl
	divider     *ui.SplitDivider

	reviewing bool
	phone     bool    // the card of a phone (SetPhone)
	whole     bool    // the card shows all its choices without a scroll
	field     ui.Rect // the phone card's field around the write-in
	// floating marks the floating request window. Only there does Inspect
	// agent apply: in a deck the request already sits with its agent.
	floating bool
	// surface is the fill every part of the request paints on: the shell
	// background in a session deck, the popup fill in the floating window.
	surface       ui.SemanticColor
	reviewVisited bool
	paneX         int
	paneW         int
	inputH        int
	railVisible   bool
	// tallest keeps the deck height stable while one request is answered:
	// moving between questions never shrinks the deck under the transcript.
	tallest int
}

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	s := &Screen{
		Base:    ui.NewBase(ScreenID),
		tokens:  ui.NewTokenSet(th),
		surface: ui.ColorBg,
	}
	s.railRows = ui.NewList(ui.NewID(RailID, "rows"), s.tokens)
	s.railRows.SetActivateAction("question.rail.select")
	s.railRows.SetActivateOnClick(true)

	s.options = newAnswerList(ui.NewID(OptionsID, "rows"), s.tokens)
	s.options.SetActivateAction("question.option.activate")

	// The write-in is the chat composer in answer mode: Enter goes to the
	// next step, the newline chord breaks the line, and attachments, pastes
	// and chips behave as in the composer.
	s.input = newAnswerComposer(s)
	s.newComposer = func() input.Model { return input.NewModel(th).NewAnswerDraft() }

	// Focus cycle: rail ⇄ options ⇄ input ⇄ actions. Esc climbs one level at
	// a time: the write-in hands back to the rows, the rows hand back to the
	// rail, and only Esc on the rail cancels the deck.
	s.railGate = newFocusGate(RailID, s.railRows, OptionsID, ActionsID, "question.cancel", nil)
	s.optionsGate = newFocusGate(OptionsID, s.options, InputID, RailID, railFocusAction, RailID)
	s.inputGate = newFocusGate(InputID, s.input, ActionsID, OptionsID, focusBackwardAction, OptionsID)

	s.railScroll = ui.NewScrollbarControl(RailScrollID, s.railRows.Scroll(), s.tokens)
	split := ui.NewSplitModel(ui.Horizontal)
	split.SetDividerSize(2)
	split.SetMinSizes(8, 24)
	split.SetDefaultSize(s.railWidth)
	s.divider = ui.NewSplitDivider(RailDividerID, split)
	s.divider.SetTokens(s.tokens)
	s.divider.SetColorRole(ui.ColorPopupDivider)
	s.openCurrent()
	s.SetSurfaceBackground(s.surface)
	return s
}

// SetSurfaceBackground places the whole request on one fill: ui.ColorBg in
// a session deck, ui.ColorPopupBg in the floating window, so the body, rail,
// choices, write-in and actions match the frame around them. Parts rebuilt
// later (actions, write-ins) take the same fill.
func (s *Screen) SetSurfaceBackground(role ui.SemanticColor) {
	s.surface = role
	s.railRows.SetDefaultRowBackground(role)
	s.railScroll.SetSurfaceBackground(role)
	s.options.SetSurfaceBackground(role)
	s.divider.SetSurfaceBackground(role)
	if s.actions != nil {
		s.actions.SetSurfaceBackground(role)
	}
	s.paintInputs()
}

// SetComposerFactory binds new write-ins to the shell's composer
// configuration and to the asking session's attachments. Call it before
// Reset; nil keeps a standalone composer without attachments.
func (s *Screen) SetComposerFactory(factory ComposerFactory) {
	if factory != nil {
		s.newComposer = factory
	}
}

// OwnsComposer reports whether composer is one of this request's write-ins.
func (s *Screen) OwnsComposer(composer *input.Model) bool {
	return slices.Contains(s.composers, composer)
}

// ComposerChanged publishes an edit the shell made to a write-in, such as an
// attachment that finished storing, to that question's answer and rail mark.
func (s *Screen) ComposerChanged(composer *input.Model) bool {
	for index, owned := range s.composers {
		if owned != composer {
			continue
		}
		current := s.index
		s.index = index
		s.onInputChanged(owned.Value())
		s.index = current
		if index != current || s.reviewing {
			// The change rebuilt another question's rows; show the current
			// step again.
			if s.reviewing {
				s.openReview()
			} else {
				s.syncOptions()
			}
		}
		return true
	}
	return false
}

// Reset replaces the retained request data and returns the parsed question count.
func (s *Screen) Reset(questionsJSON string) int {
	count, _ := s.ResetWithError(questionsJSON)
	return count
}

// ResetWithError retains the parser failure so the caller can report an
// actionable validation outcome to the model instead of claiming user cancel.
func (s *Screen) ResetWithError(questionsJSON string) (int, error) {
	var items []Item
	if strings.TrimSpace(questionsJSON) == "" {
		s.Dismiss()
		return 0, fmt.Errorf("questions payload is empty")
	}
	if err := json.Unmarshal([]byte(questionsJSON), &items); err != nil {
		s.Dismiss()
		return 0, fmt.Errorf("questions payload is not valid JSON: %w", err)
	}
	if len(items) == 0 {
		s.Dismiss()
		return 0, fmt.Errorf("questions payload contains no questions")
	}
	s.items = items
	s.answers = make([]string, len(items))
	s.choices = make([][]string, len(items))
	s.composers = make([]*input.Model, len(items))
	for index, item := range items {
		composer := s.newComposer()
		composer.SetTokens(s.tokens)
		composer.SetSurfaceBackground(s.inputSurface(index))
		composer.SetPlaceholder("Type your answer")
		if len(item.Options) > 0 {
			composer.SetPlaceholder("Type your own answer")
		}
		s.composers[index] = &composer
	}
	s.index, s.tallest = 0, 0
	s.reviewing, s.reviewVisited = false, false
	s.railLabels = make([]string, len(items))
	for index, item := range items {
		label := item.Header
		if label == "" {
			label = item.Question
		}
		label = strings.ReplaceAll(rendering.SanitizeForTerminal(label), "\n", " ")
		s.railLabels[index] = fmt.Sprintf("%d. %s", index+1, rendering.TruncateVisual(label, 30, "…"))
	}
	s.syncRail()
	s.openCurrent()
	return len(items), nil
}

func (s *Screen) Dismiss() {
	s.items = nil
	s.answers = nil
	s.choices = nil
	s.composers = nil
	s.railLabels = nil
	s.index = 0
	s.reviewing, s.reviewVisited = false, false
	s.syncRail()
	s.openCurrent()
}

func (s *Screen) Count() int { return len(s.items) }

// Spoken returns the questions for a person who answers by voice.
func (s *Screen) Spoken() []voicelink.Item {
	items := make([]voicelink.Item, len(s.items))
	for i, item := range s.items {
		items[i] = voicelink.Item{Question: item.Question, Options: item.Options, Multiple: item.Multiple}
	}
	return items
}

// SpokenResult is the result of answers that the person spoke, in order.
func (s *Screen) SpokenResult(answers []string) Result {
	result := Result{Answers: make(map[string]string), Questions: make(map[string]string)}
	for i, item := range s.items {
		key := strconv.Itoa(i + 1)
		result.Questions[key], result.Answers[key] = item.Question, ""
		if i < len(answers) {
			result.Answers[key] = strings.TrimSpace(answers[i])
		}
	}
	return result
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	if s.actions != nil {
		s.actions.SetTokens(tokens)
	}
	s.railRows.SetTokens(tokens)
	s.options.SetTokens(tokens)
	// The composer re-asserts its flat shell chrome on a token swap.
	for _, composer := range s.composers {
		composer.SetTokens(tokens)
	}
	s.railScroll.SetTokens(tokens)
	s.divider.SetTokens(tokens)
	s.syncRail()
}

// syncRail rebuilds the question rail rows. Each question paints as
// a numbered title with an open or checked marker. Divider rules
// separate entries; the active question is indicated by background and text
// color only (the shared List selection row), never a marker glyph. The rail
// indexes questions only: review is a step of the pinned actions, so it never
// borrows the numbered-row style, and no rail row is highlighted while the
// review is open.
func (s *Screen) syncRail() {
	if s.railRows == nil {
		return
	}
	items := make([]ui.ListItem, 0, s.Count())
	for i := range s.items {
		icon := ui.ActionIcon{Text: "-", Nerd: "\uf10c"}.ForFont(s.tokens.NerdFont())
		if i < len(s.answers) && strings.TrimSpace(s.answers[i]) != "" {
			icon = ui.CheckIcon.ForFont(s.tokens.NerdFont())
		}
		items = append(items, ui.ListItem{
			ID:      fmt.Sprintf("rail/%d", i),
			Label:   s.railLabels[i],
			Icon:    icon,
			Payload: i,
		})
	}
	s.railRows.SetItems(items)
	selected := -1
	if !s.reviewing {
		for index, item := range items {
			if payload, ok := item.Payload.(int); ok && payload == s.index {
				selected = index
				break
			}
		}
	}
	if selected >= 0 {
		s.railRows.SelectIndex(selected)
		return
	}
	s.railRows.Selection().ClearSelection()
}

// railWidth gives the default width; the split model owns the user's size.
func (s *Screen) railWidth(total int) int {
	maxItemW := 0
	for _, title := range s.railLabels {
		w := rendering.VisibleWidth(title) + 4 // icon + indent spacing
		if w > maxItemW {
			maxItemW = w
		}
	}
	return min(maxItemW+1, 35, total/3)
}

const questionRailMinWidth = 64

func (s *Screen) Current() int { return s.index }

// Reviewing reports the explicit final pass; no answer is sent on entering it.
func (s *Screen) Reviewing() bool { return s.reviewing }

// InvalidateWidthProfile keeps cached line breaks in the terminal's calibrated
// column space even when the allocated number of columns did not change.
func (s *Screen) InvalidateWidthProfile() {
	if !s.options.dirty {
		s.options.offset = s.options.Scroll().Offset()
	}
	s.options.dirty = true
}

// InitialFocus names the actual mounted entry control, including text-only requests.
func (s *Screen) InitialFocus() ui.ComponentID { return s.entryFocusID() }

func (s *Screen) Answer(index int) string {
	if index < 0 || index >= len(s.answers) {
		return ""
	}
	return s.answers[index]
}

func (s *Screen) Children() []ui.Component {
	if s.Count() == 0 {
		return nil
	}
	children := []ui.Component{s.optionsGate, s.actions}
	if s.railVisible {
		children = append(children, s.railGate, s.divider)
	}
	if !s.reviewing {
		children = append(children, s.inputGate)
	}
	if s.railVisible && s.railScroll != nil && s.railScroll.Needed() {
		children = append(children, s.railScroll)
	}
	return children
}

// inputNaturalH reports the prompt-area's wrap-aware row count at the given
// width, clamped to at least one row and at most maxH (Constraints clamp
// against MaxH, so a zero bound would collapse the measure to zero).
func (s *Screen) inputNaturalH(w, maxH int) int {
	if s.input == nil || w < 1 {
		return 1
	}
	h := s.input.Measure(ui.LayoutContext{}, ui.Constraints{MaxW: w, MaxH: max(1, maxH)}).H
	return max(1, h)
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: s.PreferredHeight(cs.MaxW, cs.MaxH)})
}

var _ ui.PreferredHeightComponent = (*Screen)(nil)

// PreferredHeight wraps the choices and write-in at the pane width they are
// laid out in. A deck that changed height one frame after it appeared would
// move its choices under the pointer.
func (s *Screen) PreferredHeight(width, maxHeight int) int {
	if s.Count() == 0 {
		return 0
	}
	if width <= 0 {
		// No column yet: report without recording a one-column wrap as the
		// tallest height of this request.
		return min(maxHeight, max(8, s.tallest))
	}
	if s.phone {
		return s.phoneHeight(width, maxHeight)
	}
	chrome := 2
	if s.actions != nil {
		chrome = s.actions.PreferredHeightAtWidth(width)
	}
	paneW := width
	if width >= questionRailMinWidth {
		_, _, paneW = s.divider.Model().Resolve(width)
		paneW = max(1, paneW-1)
	}
	body := s.options.rowsAt(paneW) + 1
	if !s.reviewing {
		body += min(6, s.inputNaturalH(paneW, maxHeight))
	}
	// A request is a bounded dock, not the entire transcript. Both very long
	// questions and review answers scroll inside this budget.
	s.tallest = max(s.tallest, min(20, max(8, body+chrome)))
	return min(maxHeight, s.tallest)
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if s.phone {
		s.layoutPhone(ctx, r)
		return
	}
	chrome := 2
	if s.actions != nil {
		chrome = s.actions.PreferredHeightAtWidth(r.W)
	}
	chrome = min(chrome, max(0, r.H))
	bodyH := max(0, r.H-chrome)
	pane := ui.Rect{W: r.W, H: bodyH}
	var rail ui.Rect
	s.railVisible = r.W >= questionRailMinWidth && bodyH > 0 && s.Count() > 1 // one question needs no list
	if s.railVisible {
		rail, pane = s.divider.LayoutSplit(ctx, pane)
		// The text does not touch the divider.
		pane.X, pane.W = pane.X+1, max(1, pane.W-1)
	} else {
		s.divider.Layout(ctx, ui.Rect{})
	}
	railW := rail.W
	scroll := s.railScroll != nil && s.railScroll.NeededForViewport(bodyH)
	railContentW := railW
	if scroll && s.railVisible {
		railContentW = max(1, railW-1)
	}
	s.railGate.Layout(ctx, ui.Rect{X: 0, Y: 0, W: railContentW, H: bodyH})
	if scroll && s.railVisible {
		s.railScroll.Layout(ctx, ui.Rect{X: max(0, railW-1), Y: 0, W: 1, H: bodyH})
	} else if s.railScroll != nil {
		s.railScroll.Layout(ctx, ui.Rect{})
	}

	s.paneX, s.paneW = pane.X, pane.W
	// With choices the write-in reads as the last choice: it shows the same
	// mark, and typing chooses it. A pane too narrow for the mark omits it.
	prompt := ""
	if item, ok := s.currentItem(); ok && len(item.Options) > 0 && !s.reviewing && s.paneW >= 6 {
		prompt = ui.ChoiceMark(s.tokens, item.Multiple, containsCustom(s.choices[s.index]))
		if s.tokens.NerdFont() {
			prompt += " " // the gap after the icon of the choices above
		}
	}
	if composer := s.currentComposer(); composer != nil {
		composer.SetPrompt(prompt)
	}
	// Keep reading, editing and actions in disjoint rectangles even on tiny
	// grids. The write-in is capped independently; it never hides a long choice.
	s.inputH = 0
	if !s.reviewing {
		room := max(0, (bodyH-1)/3)
		if bodyH > 1 {
			room = max(1, room)
		}
		s.inputH = min(6, room, s.inputNaturalH(s.paneW, max(1, room)))
	}
	readerH := max(0, bodyH-s.inputH-1)
	if !s.reviewing {
		// The write-in is the row after the last choice, not a strip at the
		// bottom of the deck.
		readerH = min(readerH, s.options.rowsAt(s.paneW))
	}
	s.optionsGate.Layout(ctx, ui.Rect{X: s.paneX, W: s.paneW, H: readerH})
	// The write-in owns the free rows under it as well, so a click anywhere
	// in that space focuses it. inputH still bounds how much room the
	// write-in takes from the choices above.
	s.inputGate.Layout(ctx, ui.Rect{X: s.paneX, Y: readerH, W: s.paneW, H: max(s.inputH, bodyH-readerH)})
	s.actions.Layout(ctx, ui.Rect{Y: max(0, r.H-chrome), W: r.W, H: chrome})
}

func (s *Screen) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	bg := cell.NoColor
	if s.tokens != nil {
		bg = s.tokens.Color(s.surface)
	}
	ui.FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	if s.phone {
		s.paintPhoneField(buf, originX+r.X, originY+r.Y)
	}
}

func (s *Screen) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	// Keys reaching the screen directly (screen-focused or unhandled past the
	// gates): Tab enters the answer pane, Shift+Tab wraps to the actions,
	// Esc lands on the rail instead of cancelling.
	switch evt.Key.Code {
	case tea.KeyTab:
		if evt.Key.Mod.Contains(tea.ModShift) {
			return s.focusResult(ActionsID, false)
		}
		return s.focusResult(s.entryFocusID(), true)
	case tea.KeyEsc:
		if !s.railVisible {
			// Narrow forms replace the rail with the pinned actions. Once
			// focus has climbed there, Esc is the explicit cancel step.
			return s.cancel()
		}
		return s.focusResult(s.visibleTarget(RailID), false)
	}
	return ui.EventResult{}
}

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case ui.ActionSplitResize:
		return ui.EventResult{Handled: true}
	case focusForwardAction, focusBackwardAction:
		target, _ := action.Payload.(ui.ComponentID)
		return s.focusResult(s.visibleTarget(target), action.ID == focusForwardAction)
	case railFocusAction:
		return s.focusResult(s.visibleTarget(RailID), false)
	case "question.rail.select":
		item, ok := action.Payload.(ui.ListItem)
		if !ok {
			return ui.EventResult{}
		}
		index, ok := item.Payload.(int)
		if !ok || index < 0 || index >= len(s.items) {
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		s.reviewing = false
		s.index = index
		s.syncRail()
		s.openCurrent()
		result := s.focusResult(s.entryFocusID(), true)
		result.Invalidate |= ui.InvalidateLayout
		return result
	case "question.option.activate":
		return s.handleOptionActivate(action)
	case confirmAction:
		// Space marks choices of a multiple-choice question; Enter accepts
		// them and goes on, as Enter does everywhere in the form.
		if item, ok := s.currentItem(); ok && item.Multiple && !s.reviewing {
			return s.advance()
		}
		return s.handleOptionActivate(action)
	case writeAction:
		if s.reviewing {
			return ui.EventResult{Handled: true}
		}
		if text, _ := action.Payload.(string); text != "" {
			if composer := s.currentComposer(); composer != nil {
				composer.InsertText(text)
				s.onInputChanged(composer.Value())
			}
		}
		result := s.focusResult(InputID, true)
		result.Invalidate |= ui.InvalidateLayout
		return result
	case lastChoiceAction:
		if s.reviewing {
			return ui.EventResult{Handled: true}
		}
		s.options.selectLast()
		return s.focusResult(OptionsID, false)
	case "question.next":
		return s.advance()
	case "question.submit":
		// The human may leave any question unanswered: review submits exactly
		// what is there, and an empty answer is reported as such to the model.
		if s.reviewing || s.sendsDirectly() {
			result := s.Result()
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ResultMsg{Target: s, Result: result} }}
		}
		return ui.EventResult{Handled: true}
	case "question.previous":
		if s.reviewing {
			s.reviewing = false
			s.index = len(s.items) - 1
			s.syncRail()
			s.openCurrent()
		} else if s.index > 0 {
			s.index--
			s.syncRail()
			s.openCurrent()
		}
		result := s.focusResult(s.entryFocusID(), true)
		result.Invalidate |= ui.InvalidateLayout
		return result
	case "question.cancel":
		return s.cancel()
	case InspectAgentAction:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: InspectAgentAction, Payload: s}}
	case "actionbar.exit.backward":
		if !s.reviewing {
			return s.focusResult(InputID, false)
		}
		return s.focusResult(OptionsID, false)
	case "actionbar.exit.forward":
		return s.focusResult(s.entryFocusID(), true)
	}
	return ui.EventResult{Action: &action}
}

// handleOptionActivate applies a stacked-row activation shared by Enter/Space
// and mouse clicks. Single-choice rows record the answer and advance;
// multi-choice rows toggle in place.
func (s *Screen) handleOptionActivate(action ui.Action) ui.EventResult {
	if s.reviewing {
		row, ok := action.Payload.(ui.ListItem)
		index, valid := row.Payload.(int)
		if !ok || !valid || index < 0 || index >= s.Count() {
			return ui.EventResult{Handled: true}
		}
		s.reviewing = false
		s.index = index
		s.syncRail()
		s.openCurrent()
		result := s.focusResult(s.entryFocusID(), true)
		result.Invalidate |= ui.InvalidateLayout
		return result
	}
	item, ok := s.currentItem()
	row, rowOK := action.Payload.(ui.ListItem)
	if !ok || !rowOK {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	id, _ := row.Payload.(string)
	index := optionIndex(id)
	if index < 0 || index >= len(item.Options) {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	if item.Multiple {
		s.toggleChoice(id)
		s.syncAnswer()
		s.syncOptions()
		s.syncRail()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateLayout}
	}
	s.choices[s.index] = []string{id}
	s.syncAnswer()
	s.syncRail()
	if s.sendsDirectly() {
		s.syncOptions()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateLayout}
	}
	return s.advance()
}

// toggleChoice flips one option's membership in a multi-select question.
func (s *Screen) toggleChoice(id string) {
	values := s.choices[s.index]
	for i, value := range values {
		if value == id {
			s.choices[s.index] = append(values[:i:i], values[i+1:]...)
			return
		}
	}
	s.choices[s.index] = append(append([]string(nil), values...), id)
}

// onInputChanged runs on every keystroke/paste in the write-in line. Non-empty
// text claims the write-in answer (replacing a single-choice pick); clearing it
// releases that claim, so an accidental keystroke never keeps overriding the
// chosen option or leaves the question impossible to settle.
func (s *Screen) onInputChanged(value string) {
	item, ok := s.currentItem()
	if !ok {
		return
	}
	if len(item.Options) > 0 {
		claims := strings.TrimSpace(value) != ""
		if hadCustom := containsCustom(s.choices[s.index]); claims != hadCustom {
			switch {
			case claims && item.Multiple:
				s.choices[s.index] = append(s.choices[s.index], customOptionID)
			case claims:
				s.choices[s.index] = []string{customOptionID}
			default:
				s.choices[s.index] = withoutCustom(s.choices[s.index])
			}
			s.syncOptions()
		}
	}
	s.syncAnswer()
	s.syncRail()
}

func (s *Screen) openCurrent() {
	if _, ok := s.currentItem(); !ok {
		s.syncRail()
		s.options.SetItems(nil)
		s.input.bind(nil)
		s.actions = s.newActions()
		return
	}
	s.input.bind(s.currentComposer())
	s.options.SetItems(nil)
	s.inputGate.escAction = focusBackwardAction
	s.inputGate.escPayload = OptionsID
	if item, _ := s.currentItem(); len(item.Options) == 0 {
		s.inputGate.escAction = railFocusAction
		s.inputGate.escPayload = RailID
	}
	s.syncOptions()
	s.options.ResetViewport()

	s.actions = s.newActions(s.actionButtons()...)
}

// newActions builds the pinned actions row of the current step on the
// request's surface.
func (s *Screen) newActions(buttons ...ui.ActionBarButton) *ui.ActionBar {
	actions := ui.NewDockedActionBar(ActionsID, s.tokens, buttons...)
	actions.SetSurfaceBackground(s.surface)
	actions.SetAlignEnd(true)
	actions.SetWrap(true)
	actions.SetSpaced(true)
	actions.SetBoundedArrows(true)
	if s.phone {
		actions.SetShowRule(false) // blank rows part the card
	}
	return actions
}

// actionButtons lists the decisions of the current step or the review.
// Inspect agent is offered only in the floating request window.
func (s *Screen) actionButtons() []ui.ActionBarButton {
	buttons := make([]ui.ActionBarButton, 0, 4)
	if s.sendsDirectly() {
		// The person may leave the question unanswered, as in the review.
		send := ui.ActionBarButton{ID: ui.NewID(ActionsID, "submit"), Label: "Skip", Action: "question.submit", Variant: ui.VariantSecondary, Enabled: true}
		if strings.TrimSpace(s.answers[0]) != "" {
			send.Label, send.Variant = "Send", ui.VariantPrimary
		}
		buttons = append(buttons, send)
	} else if s.reviewing {
		submit := "Submit"
		if s.phone {
			submit = "Send" // as on the card of one question
		}
		buttons = append(buttons,
			ui.ActionBarButton{ID: ui.NewID(ActionsID, "back"), Label: "Back", Action: "question.previous", Variant: ui.VariantSecondary, Enabled: true},
			ui.ActionBarButton{ID: ui.NewID(ActionsID, "submit"), Label: submit, Action: "question.submit", Variant: ui.VariantPrimary, Enabled: true})
	} else {
		if s.index > 0 {
			buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "back"), Label: "Back", Action: "question.previous", Variant: ui.VariantSecondary, Enabled: true})
		}
		label := "Next"
		if s.index == len(s.items)-1 || s.reviewVisited {
			label = "Review answers"
			if s.phone {
				label = "Review" // beside Back and Cancel
			}
		}
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "next"), Label: label, Action: "question.next", Variant: ui.VariantPrimary, Enabled: true})
	}
	if s.floating {
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "inspect"), Label: "Inspect agent", Action: InspectAgentAction, Variant: ui.VariantSecondary, Enabled: true})
	}
	return append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "cancel"), Label: "Cancel", Action: "question.cancel", Variant: ui.VariantSecondary, Enabled: true})
}

// SetFloating tells the screen whether it is shown in the floating request
// window or in a session deck, so it offers Inspect agent only where it
// applies and paints on the fill of that place. The answers, focus and draft
// are kept.
func (s *Screen) SetFloating(floating bool) {
	if s.floating == floating {
		return
	}
	s.floating = floating
	if _, ok := s.currentItem(); ok && s.actions != nil {
		s.actions.SetButtons(s.actionButtons()...)
	}
	s.SetSurfaceBackground(ui.PlacementSurface(floating))
}

// KeyHints names the keys of the current step for the footer.
func (s *Screen) KeyHints() []ui.HintSegment {
	item, ok := s.currentItem()
	switch {
	case s.reviewing || !ok:
		return []ui.HintSegment{ui.ChordSeg("Tab", "answers and actions"), ui.ChordSeg("Enter", "choose")}
	case len(item.Options) == 0:
		return []ui.HintSegment{ui.ChordSeg("Enter", "next"), ui.ChordSeg(ui.FormatShortcut(ui.NewlineChord), "new line"), ui.ChordSeg("Ctrl+P", "attach")}
	case item.Multiple:
		return []ui.HintSegment{ui.ChordSeg("Space", "select"), ui.ChordSeg("Enter", "next")}
	}
	return []ui.HintSegment{ui.ChordSeg("↑/↓", "move"), ui.ChordSeg("Enter", "choose")}
}

// syncOptions rebuilds the reading rows, carrying the cursor across toggles.
// Opening a question clears that cursor first and restores its retained choice.
func (s *Screen) syncOptions() {
	item, ok := s.currentItem()
	if !ok || s.options == nil {
		return
	}
	carried := ""
	if selected, ok := s.options.Selected(); ok {
		carried = selected.ID
	}
	var items []ui.ListItem
	if s.phone {
		s.paintInputs()
		items = s.phoneItems(item)
	} else {
		title, detail := s.currentTitleDetail()
		items = []ui.ListItem{{ID: "title", Label: title, Header: true}}
		if detail != "" {
			items = append(items, ui.ListItem{ID: "question", Label: detail, Disabled: true})
		}
		items = append(items, ui.ListItem{ID: "question-space", Label: " ", Disabled: true})
		items = append(items, optionItems(s.tokens, item, s.choices[s.index])...)
	}
	s.options.SetItems(items)
	wants := make([]string, 0, 2)
	if carried != "" {
		wants = append(wants, carried)
	}
	if len(s.choices[s.index]) > 0 {
		wants = append(wants, s.choices[s.index][0])
	}
	for _, want := range wants {
		for index, it := range items {
			if it.ID == want {
				s.options.SelectIndex(index)
				return
			}
		}
	}
}

// syncAnswer projects choices + the write-in text onto the retained answers.
// The draft (s.custom) keeps exactly what was typed; the projected answer
// trims surrounding whitespace so a trailing newline from the prompt area
// never leaks into the resolved tool payload.
func (s *Screen) syncAnswer() {
	item, ok := s.currentItem()
	if !ok || s.index < 0 || s.index >= len(s.answers) {
		return
	}
	if s.sendsDirectly() {
		defer func() { s.actions.SetButtons(s.actionButtons()...) }() // Skip, or Send with an answer
	}
	draft := ""
	if composer := s.currentComposer(); composer != nil {
		draft = composer.Value()
	}
	if len(item.Options) == 0 {
		s.answers[s.index] = strings.TrimSpace(draft)
		return
	}
	custom := strings.TrimSpace(draft)
	values := make([]string, 0, len(s.choices[s.index]))
	for _, id := range s.choices[s.index] {
		if id == customOptionID {
			if strings.TrimSpace(custom) != "" {
				values = append(values, custom)
			}
			continue
		}
		if index := optionIndex(id); index >= 0 && index < len(item.Options) {
			values = append(values, item.Options[index])
		}
	}
	s.answers[s.index] = strings.Join(values, ", ")
}

// notAnswered stands for a question without an answer in the review.
const notAnswered = "Not answered"

func reviewRowID(index int) string { return fmt.Sprintf("review/%d", index) }

// advance moves to the next question, or opens the review on the last one.
// Nothing here gates on completeness: a human may leave any question
// unanswered, and review is the only place that decides what is sent.
func (s *Screen) advance() ui.EventResult {
	if s.Count() == 0 || s.reviewing {
		return ui.EventResult{Handled: true}
	}
	s.syncAnswer()
	if !s.reviewVisited && s.index < len(s.items)-1 {
		s.index++
		s.syncRail()
		s.openCurrent()
		result := s.focusResult(s.entryFocusID(), true)
		result.Invalidate |= ui.InvalidateLayout
		return result
	}
	return s.openReview()
}

func (s *Screen) openReview() ui.EventResult {
	s.reviewing, s.reviewVisited = true, true
	s.showReview()
	s.syncRail()
	result := s.focusResult(OptionsID, true)
	result.Invalidate |= ui.InvalidateLayout
	return result
}

// showReview fills the reader and the decisions with the review, from its top.
func (s *Screen) showReview() {
	rows := s.reviewItems()
	if s.phone {
		rows = s.phoneReviewItems()
	}
	// Review starts at the top, not at the previous choice's row number.
	s.options.Selection().ClearSelection()
	s.options.SetItems(rows)
	s.options.ResetViewport()
	s.actions = s.newActions(s.actionButtons()...)
}

func (s *Screen) reviewItems() []ui.ListItem {
	rows := []ui.ListItem{{ID: "review/title", Label: "Review answers", Header: true}}
	for index, item := range s.items {
		answer := s.answers[index]
		if strings.TrimSpace(answer) == "" {
			answer = notAnswered
		}
		title := fmt.Sprintf("%d. %s", index+1, item.Header)
		rows = append(rows, ui.ListItem{ID: reviewRowID(index), Label: strings.TrimSpace(title) + " · Edit", Detail: item.Question + "\n\nAnswer:\n" + answer, Payload: index})
		if index < len(s.items)-1 {
			rows = append(rows, ui.ListItem{ID: fmt.Sprintf("review/sep/%d", index), Separator: true})
		}
	}
	// A trailing gap row keeps the final answer off the viewport's bottom edge
	// when the review is scrolled to its end.
	return append(rows, ui.ListItem{ID: "review/trailer", Spacer: true})
}

func (s *Screen) cancel() ui.EventResult {
	return ui.EventResult{
		Handled:    true,
		Cmd:        func() tea.Msg { return CancelMsg{Target: s} },
		Invalidate: ui.InvalidateLayout | ui.InvalidatePaint,
	}
}

// focusResult seeds the target pane and asks the host to move deck focus.
// Entering the action bar picks its first (forward) or last (backward) button.
func (s *Screen) focusResult(target ui.ComponentID, forward bool) ui.EventResult {
	if target == ActionsID && s.actions != nil {
		if forward {
			s.actions.FocusFirst()
		} else {
			s.actions.FocusLast()
		}
	}
	return ui.EventResult{
		Handled:    true,
		Action:     &ui.Action{ID: "ui.focus", Payload: target},
		Invalidate: ui.InvalidateFocus | ui.InvalidatePaint,
	}
}

// visibleTarget redirects focus away from the hidden write-in during review
// and from the absent rail on narrow grids. The reader always remains reachable.
func (s *Screen) visibleTarget(target ui.ComponentID) ui.ComponentID {
	if s.reviewing && target == InputID {
		return ActionsID
	}
	if target == RailID && !s.railVisible {
		return ActionsID
	}
	return target
}

// entryFocusID is where keyboard traversal enters the current question: the
// stacked rows for option questions, the write-in line for free-text ones.
func (s *Screen) entryFocusID() ui.ComponentID {
	if s.reviewing {
		return OptionsID
	}
	if item, ok := s.currentItem(); ok && len(item.Options) == 0 {
		return InputID
	}
	return OptionsID
}

func (s *Screen) Result() Result {
	answers := make(map[string]string, len(s.items))
	questions := make(map[string]string, len(s.items))
	var references map[string][]string
	for index, item := range s.items {
		key := fmt.Sprintf("%d", index+1)
		answers[key] = s.answers[index]
		questions[key] = item.Question
		if ids := s.answerReferences(index); len(ids) > 0 {
			if references == nil {
				references = make(map[string][]string, len(s.items))
			}
			references[key] = ids
		}
	}
	return Result{Answers: answers, Questions: questions, References: references}
}

// answerReferences lists the attachments of a write-in that is part of its
// answer: always for a free-text question, and only while the write-in is
// chosen for a question with choices.
func (s *Screen) answerReferences(index int) []string {
	if index < 0 || index >= len(s.composers) || s.composers[index] == nil {
		return nil
	}
	if len(s.items[index].Options) > 0 && !containsCustom(s.choices[index]) {
		return nil
	}
	if strings.TrimSpace(s.answers[index]) == "" {
		return nil
	}
	return s.composers[index].ReferencedIDs()
}

// CurrentComposer is the write-in of the question on screen, or nil during
// review. Attach files from anywhere in the deck attaches to it.
func (s *Screen) CurrentComposer() *input.Model {
	if s.reviewing {
		return nil
	}
	return s.currentComposer()
}

func (s *Screen) currentComposer() *input.Model {
	if s.index < 0 || s.index >= len(s.composers) {
		return nil
	}
	return s.composers[s.index]
}

func (s *Screen) currentItem() (Item, bool) {
	if s.index < 0 || s.index >= len(s.items) {
		return Item{}, false
	}
	return s.items[s.index], true
}

// currentTitleDetail builds the pane header texts for painting.
func (s *Screen) currentTitleDetail() (string, string) {
	item, ok := s.currentItem()
	if !ok {
		return "", ""
	}
	return s.titleDetailFor(item)
}

// titleDetailFor makes the question the title. What it is about, and its place
// among the others, is the quiet line below.
func (s *Screen) titleDetailFor(item Item) (string, string) {
	if len(s.items) < 2 {
		return item.Question, ""
	}
	detail := fmt.Sprintf("%d of %d", s.index+1, len(s.items))
	if item.Header != "" {
		detail += " · " + item.Header
	}
	return item.Question, detail
}

func optionIndex(id string) int {
	var index int
	if _, err := fmt.Sscanf(id, "option:%d", &index); err != nil {
		return -1
	}
	return index
}

func containsCustom(values []string) bool {
	return slices.Contains(values, customOptionID)
}

// withoutCustom returns values with the write-in membership removed; the
// remaining option picks keep their order.
func withoutCustom(values []string) []string {
	out := values[:0:0]
	for _, value := range values {
		if value != customOptionID {
			out = append(out, value)
		}
	}
	return out
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: "Agent questions"}
}

var _ ui.Component = (*Screen)(nil)
var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)
