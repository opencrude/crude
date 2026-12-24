package capabilitypicker

import (
	"encoding/json"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/control"
)

// componentSegment keeps capability IDs (which may contain "/") a single
// ComponentID segment.
func componentSegment(id string) string { return strings.ReplaceAll(id, "/", "∕") }

// card is one self-contained capability: name, compact facts, switch and a
// three-line description. The mounted switch owns its own paint and input.
type card struct {
	ui.Base
	owner   *Screen
	item    item
	sw      *cardSwitch
	focused bool
}

func newCard(owner *Screen, id string) *card {
	c := &card{Base: ui.NewBase(ui.ComponentID("capability-picker/card/" + componentSegment(id))), owner: owner}
	toggle := ui.NewToggleButton(c.ID()+"/switch", "", "capability-picker.toggle", owner.tokens)
	toggle.SetTrackChrome()
	c.sw = &cardSwitch{ToggleButton: toggle, card: c}
	return c
}

func (c *card) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cardHeight})
}

func (c *card) Layout(ctx ui.LayoutContext, r ui.Rect) {
	c.SetBounds(r)
	if c.owner.phone {
		c.sw.sync()
		target := ui.Rect{X: r.W - ui.PhoneSwitchCols, W: ui.PhoneSwitchCols, H: ui.PhoneTargetRows}
		if r.H < ui.PhoneTargetRows || r.W < 4*ui.PhoneSwitchCols {
			target = ui.Rect{}
		}
		c.sw.Layout(ctx, target)
		return
	}
	if r.W < 12 || r.H < cardHeight {
		c.sw.Layout(ctx, ui.Rect{})
		return
	}
	c.sw.sync()
	w := c.sw.Measure(ctx, ui.Constraints{MaxW: r.W}).W
	c.sw.Layout(ctx, ui.Rect{X: r.W - w - 1, Y: 1, W: w, H: 1})
}

func (c *card) Children() []ui.Component { return []ui.Component{c.sw} }

func (c *card) expanded() bool { return c.owner.expanded[c.item.id] }

// height is the card's rows at width: collapsed cards keep a fixed summary;
// expanded ones fit the full description and every fact.
func (c *card) height(width int) int {
	if c.owner.phone {
		return c.phoneHeight(width)
	}
	if !c.expanded() {
		return cardHeight
	}
	return 2 + 1 + len(c.detailRows(max(0, width-4)))
}

// detailRow is one painted row of an expanded card.
type detailRow struct {
	text  string
	label string
	tone  ui.SemanticColor
}

// detailRows is the expanded body: full description, a blank row, then
// labelled facts with values wrapped under their own column.
func (c *card) detailRows(width int) []detailRow {
	description := c.item.description
	if description == "" {
		description = "No description"
	}
	var rows []detailRow
	for _, line := range rendering.WordWrap(description, width) {
		rows = append(rows, detailRow{text: line, tone: ui.ColorFg})
	}
	if len(c.item.facts) == 0 {
		return rows
	}
	rows = append(rows, detailRow{})
	labelWidth := 0
	for _, item := range c.item.facts {
		labelWidth = max(labelWidth, rendering.VisibleWidth(item.label))
	}
	valueWidth := max(1, width-labelWidth-2)
	for _, item := range c.item.facts {
		tone := item.tone
		if tone == 0 {
			tone = ui.ColorFg
		}
		for index, line := range rendering.WordWrap(item.value, valueWidth) {
			label := ""
			if index == 0 {
				label = item.label
			}
			rows = append(rows, detailRow{label: label + strings.Repeat(" ", labelWidth+2-rendering.VisibleWidth(label)), text: line, tone: tone})
		}
	}
	return rows
}

func (c *card) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	c.focused = ctx.Focused
	r := c.Bounds()
	if c.owner.phone {
		if !r.Empty() {
			c.paintPhone(buf, originX+r.X, originY+r.Y, r)
		}
		return
	}
	if r.Empty() || r.W < 12 || r.H < cardHeight {
		return
	}
	tokens := c.owner.tokens
	x, y := originX+r.X, originY+r.Y
	border := tokens.Color(ui.ColorBorder)
	switch {
	case ctx.Focused:
		border = tokens.Color(ui.ColorAccent)
	case ctx.Hovered:
		border = tokens.Color(ui.ColorMuted)
	}
	paintBox(buf, tokens, x, y, r.W, r.H, border)
	value := c.item
	sw := c.sw.Bounds()

	// Title row: bold name, then compact facts in the remaining room.
	nameColor := tokens.Color(ui.ColorFg)
	if !value.registered {
		nameColor = tokens.Color(ui.ColorMuted)
	}
	// A disclosure chevron says the card opens; the name follows it.
	glyphs := tokens.Glyphs()
	chevron := glyphs.TreeCollapsed
	if c.expanded() {
		chevron = glyphs.TreeExpanded
	}
	buf.WriteString(x+2, y+1, chevron, tokens.Color(ui.ColorMuted), cell.NoColor, 0)
	nameX := x + 4
	inner := max(0, x+sw.X-nameX)
	end := buf.WriteString(nameX, y+1, rendering.TruncateVisual(value.name, inner, "…"), nameColor, cell.NoColor, cell.AttrBold)
	if room := nameX + inner - (end + 2); room > 3 && value.meta != "" {
		buf.WriteString(end+2, y+1, rendering.TruncateVisual(value.meta, room, "…"), tokens.Color(value.tone), cell.NoColor, 0)
	}

	width := max(0, r.W-4)
	if !c.expanded() {
		description := value.description
		if description == "" {
			description = "No description"
		}
		for index, line := range descriptionRows(description, width) {
			buf.WriteString(x+2, y+2+index, line, tokens.Color(ui.ColorMuted), cell.NoColor, 0)
		}
		return
	}
	// Expanded: everything, clipped only if the card is taller than the list.
	rows := c.detailRows(width)
	room := r.H - 3
	for index, row := range rows {
		if index >= room {
			break
		}
		text := row.text
		if index == room-1 && len(rows) > room {
			text = rendering.TruncateVisual(text+" …", max(0, width-rendering.VisibleWidth(row.label)), "…")
		}
		end := x + 2
		if row.label != "" {
			end = buf.WriteString(end, y+2+index, row.label, tokens.Color(ui.ColorMuted), cell.NoColor, 0)
		}
		buf.WriteString(end, y+2+index, text, tokens.Color(row.tone), cell.NoColor, 0)
	}
}

// descriptionRows wraps a description to at most descriptionLines rows,
// ending a longer one with an ellipsis.
func descriptionRows(text string, width int) []string {
	lines := rendering.WordWrap(text, width)
	if len(lines) > descriptionLines {
		rest := strings.Join(lines[descriptionLines-1:], " ")
		lines = append(lines[:descriptionLines-1], rendering.TruncateVisual(rest, width, "…"))
	}
	return lines
}

func isPending(s *Screen, id string) bool {
	_, saving := s.pending[id]
	return saving
}

// paintBox draws a rounded border in color; the interior keeps the window fill.
func paintBox(buf *surface.CellBuffer, tokens *ui.TokenSet, x, y, w, h int, color cell.Color) {
	glyphs := tokens.Glyphs()
	horizontal := strings.Repeat(glyphs.BorderH, max(0, w-2))
	buf.WriteString(x, y, glyphs.CornerTL+horizontal+glyphs.CornerTR, color, cell.NoColor, 0)
	for row := 1; row < h-1; row++ {
		buf.WriteString(x, y+row, glyphs.BorderV, color, cell.NoColor, 0)
		buf.WriteString(x+w-1, y+row, glyphs.BorderV, color, cell.NoColor, 0)
	}
	buf.WriteString(x, y+h-1, glyphs.CornerBL+horizontal+glyphs.CornerBR, color, cell.NoColor, 0)
}

func (c *card) Semantics() ui.Semantics {
	state := "off"
	if c.owner.on(c.item) {
		state = "on"
	}
	return ui.Semantics{Role: ui.RoleListItem, Label: c.item.name, Description: c.item.description, Value: state, Selected: c.focused}
}

func (c *card) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	switch event.Kind {
	case ui.EventMouseClick:
		if event.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		return c.owner.expand(c.item.id, !c.expanded())
	case ui.EventMouseWheel:
		return c.owner.scrollBy(c.owner.wheel.Items(event, cardHeight))
	case ui.EventKey:
		if event.Key.Mod != 0 {
			return ui.EventResult{}
		}
		switch event.Key.Code {
		case tea.KeySpace:
			return c.sw.Handle(ctx, event)
		case tea.KeyEnter:
			return c.owner.expand(c.item.id, !c.expanded())
		case tea.KeyRight:
			return c.owner.expand(c.item.id, true)
		case tea.KeyLeft:
			return c.owner.expand(c.item.id, false)
		}
	}
	return ui.EventResult{}
}

func controlDescriptor(id string, available bool) control.Descriptor {
	availability := control.Availability{Available: available}
	if !available {
		availability.Reason, availability.Message = control.TargetUnavailable, "control is unavailable"
	}
	return control.Descriptor{ID: id, Scope: control.Shell, Input: control.Schema{ID: "ui.control.operation", Revision: 1, Document: json.RawMessage(`{"type":"object"}`)}, Output: control.Schema{ID: "ui.control.result", Revision: 1, Document: json.RawMessage(`{"type":"object"}`)}, Requires: control.Requirements{OpenEpoch: true, Revision: true}, Availability: availability}
}

// ControlActions: activate opens or closes the card's details in place.
func (c *card) ControlActions() []control.Descriptor {
	return []control.Descriptor{controlDescriptor("activate", true)}
}

func (c *card) HandleControl(_ ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	if op.Verb != "activate" {
		return ui.EventResult{}, &control.Fault{Code: control.Invalid, Message: "unsupported semantic operation"}
	}
	return c.owner.expand(c.item.id, !c.expanded()), nil
}

// cardSwitch binds a standard toggle to the capability's exact ID and keeps
// card focus and scrolling with the card when users operate the switch.
type cardSwitch struct {
	*ui.ToggleButton
	card *card
}

func (sw *cardSwitch) sync() {
	c := sw.card
	sw.SetTokens(c.owner.tokens)
	sw.SetLabel("Turn " + c.item.name + " on or off for this session")
	sw.SetChecked(c.owner.on(c.item))
	sw.SetDisabled(!c.owner.toggleable(c.item))
	sw.SetBusy(isPending(c.owner, c.item.id))
}

func (sw *cardSwitch) PointerFocusTarget() ui.ComponentID { return sw.card.ID() }
func (sw *cardSwitch) WheelTarget() ui.ComponentID        { return sw.card.ID() }
func (sw *cardSwitch) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	res := sw.ToggleButton.Handle(ctx, evt)
	if res.Action != nil {
		res.Action.Payload = sw.card.item.id
	}
	return res
}
func (sw *cardSwitch) ControlActions() []control.Descriptor {
	available := sw.card.owner.toggleable(sw.card.item)
	return []control.Descriptor{controlDescriptor("activate", available), controlDescriptor("set_checked", available)}
}
func (sw *cardSwitch) Semantics() ui.Semantics {
	out := sw.ToggleButton.Semantics()
	out.Value = "off"
	if sw.Checked() {
		out.Value = "on"
	}
	return out
}
func (sw *cardSwitch) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	sw.sync()
	res, err := sw.ToggleButton.HandleControl(ctx, op)
	if res.Action != nil {
		res.Action.Payload = sw.card.item.id
	}
	return res, err
}
