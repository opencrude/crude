package ui

import (
	"encoding/json"
	"math"
	"strings"

	"crude/types/control"
)

func (b *Button) ControlActions() []control.Descriptor {
	return controlActions(!b.disabled, b.actionID)
}
func (b *Button) controlButtonAction(verb string) string {
	if verb == "activate" {
		return b.actionID
	}
	return ""
}
func (b *Button) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	if op.Verb != "activate" {
		return unsupportedControl()
	}
	if b.disabled {
		return EventResult{}, controlError(control.Unavailable, "button disabled")
	}
	return b.activateControl(), nil
}
func (b *Button) activateControl() EventResult {
	return EventResult{Handled: true, Action: &Action{ID: b.actionID, Payload: b.label}, Invalidate: InvalidatePaint}
}
func (b *ToggleButton) ControlActions() []control.Descriptor {
	return controlActions(!b.disabled, b.actionID)
}
func (b *ToggleButton) controlButtonAction(verb string) string {
	if verb == "activate" || verb == "set_checked" {
		return b.actionID
	}
	return ""
}
func (b *ToggleButton) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	if b.disabled {
		return EventResult{}, controlError(control.Unavailable, "toggle disabled")
	}
	if op.Verb == "set_checked" {
		var value bool
		if err := json.Unmarshal(op.Value, &value); err != nil {
			return EventResult{}, err
		}
		if value == b.checked {
			return controlResult("", nil), nil
		}
	} else if op.Verb != "activate" {
		return unsupportedControl()
	}
	// The owning action handler, not this projected toggle, owns checked state.
	return controlResult(b.actionID, nil), nil
}

type controlItem struct {
	ID, Name                    string
	Enabled, Selected, Expanded bool
	Height                      int
}

// nativeControlCollection exposes the native source, not another selection or
// scroll model. Private methods are promoted through embedded standard controls,
// so thin interaction wrappers retain the same inventory and source fences.
type nativeControlCollection interface {
	controlItemCount() int
	controlItemAt(int) controlItem
	controlActivateAction() string
}

func (l *List) controlItemCount() int { return len(l.items) }
func (l *List) controlItemAt(i int) controlItem {
	it := l.items[i]
	return controlItem{ID: it.ID, Name: it.Label, Enabled: it.Selectable(), Selected: l.sel.Index() == i, Height: 1}
}
func (l *List) controlActivateAction() string { return l.activate }

// A wrapper opts in only when it exposes the native list's row identities,
// names and actions unchanged. Embedding a VirtualList alone is not consent
// to publish its rows (for example, private answer choices).
type virtualControlCollection interface{ ControlVirtualList() *VirtualList }

func controlItemCount(c Component) int {
	switch c := c.(type) {
	case nativeControlCollection:
		return c.controlItemCount()
	case *Menu:
		return len(c.items)
	case *Table:
		return len(c.rows)
	case *Tree:
		return c.count()
	case *Tabs:
		return len(c.items)
	case virtualControlCollection:
		return len(c.ControlVirtualList().items)
	case *VirtualList:
		return len(c.items)
	case *FormField:
		return len(c.field.Options)
	}
	return 0
}
func controlItemAt(c Component, i int) controlItem {
	out := controlItem{Enabled: true, Height: 1}
	switch c := c.(type) {
	case nativeControlCollection:
		return c.controlItemAt(i)
	case *Menu:
		it := c.items[i]
		out.ID = it.ID
		out.Name = it.Label
		out.Enabled = it.Selectable()
		out.Selected = c.sel.Index() == i
	case *Table:
		it := c.rows[i]
		out.ID = it.ID
		labels := make([]string, 0, len(it.Cells))
		for _, cell := range it.Cells {
			labels = append(labels, cell.Text)
		}
		out.Name = strings.Join(labels, " · ")
		out.Selected = c.sel.Index() == i
	case *Tree:
		out.Selected = c.sel.Index() == i
		if c.useRows {
			it := c.rows[i]
			out.ID = it.ID
			out.Name = it.Label
			out.Expanded = it.Expanded
		} else {
			it := c.items[i]
			out.ID = it.ID
			out.Name = it.Label
		}
	case *Tabs:
		it := c.items[i]
		out.ID = it.ID
		out.Name = it.Label
		out.Selected = c.active == i
	case virtualControlCollection:
		return controlItemAt(c.ControlVirtualList(), i)
	case *VirtualList:
		it := c.items[i]
		out.Enabled = !it.Disabled
		out.ID = it.ID
		out.Name = it.Label
		out.Height = max(1, it.Height)
		out.Selected = c.sel.Index() == i
	case *FormField:
		it := c.field.Options[i]
		out.ID = it.ID
		out.Name = it.Label
		out.Enabled = !it.Disabled
		out.Selected = c.field.Value.String() == it.ID
		for _, id := range c.field.Value.Strings() {
			out.Selected = out.Selected || id == it.ID
		}
	}
	return out
}
func controlItemNode(c Component, i int, parent control.Node) control.Node {
	it := controlItemAt(c, i)
	out := parent
	out.ParentID = parent.ID
	out.ID = parent.ID + "/item/" + it.ID
	out.Role = control.Item
	out.Name = it.Name
	out.Value = nil
	out.Actions = nil
	out.Bounds = nil
	out.State = control.NodeState{Enabled: parent.State.Enabled && it.Enabled, Selected: it.Selected, Expanded: it.Expanded}
	// Items carry exact IDs and collection fences. Mutations target the parent
	// control with ItemID; they are not separately mounted components.
	return out
}
func controlSource(c Component) any {
	if t, ok := c.(*TextField); ok {
		a, b := t.edit.SelectionRange()
		return []any{t.Value(), t.edit.Cursor(), a, b, t.readOnly, t.disabled}
	}
	if t, ok := c.(*TextArea); ok {
		return []any{t.EditState(), !t.TextEditable()}
	}
	if f, ok := c.(*FilterField); ok {
		return controlSource(f.field)
	}
	if f, ok := c.(*SearchField); ok {
		return controlSource(f.field)
	}
	if f, ok := c.(*FormField); ok {
		return struct {
			Value                    FieldValue
			Disabled, ReadOnly, Open bool
			Options                  []FormOption
			Text                     any
		}{f.field.Value, f.field.Disabled, f.field.ReadOnly, f.selectOpen, f.field.Options, func() any {
			if f.control != nil {
				return controlSource(f.control)
			}
			if f.area != nil {
				return controlSource(f.area)
			}
			return controlValue(f)
		}()}
	}
	n := controlItemCount(c)
	if n > 0 {
		items := make([]controlItem, n)
		for i := range items {
			items[i] = controlItemAt(c, i)
		}
		var offset int
		if s, ok := c.(interface{ Scroll() *ScrollModel }); ok {
			offset = s.Scroll().Offset()
		}
		if tabs, ok := c.(*Tabs); ok {
			offset = tabs.scroll
		}
		return struct {
			Items  []controlItem
			Value  any
			Offset int
		}{items, controlValue(c), offset}
	}
	return controlValue(c)
}
func controlValue(c Component) any {
	switch c := c.(type) {
	case *TextField:
		if c.TextSecret() {
			return nil
		}
		return c.Value()
	case *TextArea:
		return c.Value()
	case *FilterField:
		return controlValue(c.field)
	case *SearchField:
		return controlValue(c.field)
	case *FormField:
		if c.field.Type == FieldPassword {
			return nil
		}
		if c.field.Type == FieldToggle || c.field.Type == FieldCheckbox {
			return c.field.Value.Bool()
		}
		if c.field.Type == FieldMultiSelect {
			return c.field.Value.Strings()
		}
		return c.field.Value.String()
	case *KeyValueGrid:
		return c.Rows()
	case *ToggleButton:
		return c.checked
	case *ScrollbarControl:
		if c.scroll != nil {
			return c.scroll.Offset()
		}
	case *Viewport:
		return []int{c.scrollX, c.scrollY}
	case *SplitDivider:
		if c.resizable() {
			return []any{c.model.first, c.model.fraction}
		}
	}
	return nil
}
func collectionActions(activate string) []control.Descriptor {
	return controlActions(true, "select", "set_offset", "scroll", activate)
}

func controlItemIndex(c Component, id string) (int, error) {
	if strings.TrimSpace(id) == "" {
		return -1, controlError(control.Invalid, "item ID is required")
	}
	index := -1
	for i := 0; i < controlItemCount(c); i++ {
		if controlItemAt(c, i).ID == id {
			if index >= 0 {
				return -1, controlError(control.Invalid, "ambiguous item ID")
			}
			index = i
		}
	}
	if index < 0 {
		return -1, controlError(control.Unavailable, "item ID not found")
	}
	if !controlItemAt(c, index).Enabled {
		return -1, controlError(control.Unavailable, "item disabled")
	}
	return index, nil
}

func collectionControl(c Component, op ControlOperation, activate string) (EventResult, error) {
	if op.Verb == "set_offset" || op.Verb == "scroll" {
		if s, ok := c.(interface{ Scroll() *ScrollModel }); ok {
			m := s.Scroll()
			if op.Verb == "scroll" {
				m.ScrollBy(op.Offset)
			} else {
				m.ScrollTo(op.Offset)
			}
			return controlResult("", nil), nil
		}
		return unsupportedControl()
	}
	if op.Verb != "select" && op.Verb != "activate" && op.Verb != "expand" && op.Verb != "close" {
		return unsupportedControl()
	}
	index, err := controlItemIndex(c, op.ItemID)
	if err != nil {
		return EventResult{}, err
	}
	if op.Verb == "expand" {
		t, ok := c.(*Tree)
		if !ok || !t.useRows || !t.rows[index].IsDir {
			return unsupportedControl()
		}
		var expanded bool
		if err := json.Unmarshal(op.Value, &expanded); err != nil {
			return EventResult{}, err
		}
		if expanded == t.rows[index].Expanded {
			return controlResult("", nil), nil
		}
		return controlResult(t.toggle, op.ItemID), nil
	}
	if op.Verb == "close" {
		t, ok := c.(*Tabs)
		if !ok || !t.items[index].Closable {
			return unsupportedControl()
		}
		return controlResult("tabs.close", op.ItemID), nil
	}
	var payload any
	switch c := c.(type) {
	case *List:
		c.SelectIndex(index)
		payload = c.items[index]
	case *Menu:
		c.SelectIndex(index)
		payload = c.items[index]
	case *Table:
		c.SelectIndex(index)
		payload = c.rows[index]
	case *Tree:
		c.SelectIndex(index)
		payload = op.ItemID
	case *Tabs:
		c.active = index
		c.manualScroll = false
		c.pointerFocus = true
		c.ranges = c.computeRanges(c.Bounds().W)
		payload = op.ItemID
	case *VirtualList:
		c.SelectIndex(index)
		c.ensureSelectedVisible()
		payload = c.items[index]
	}
	if op.Verb == "activate" || isControlTabs(c) {
		return controlResult(activate, payload), nil
	}
	if _, ok := c.(*Tree); ok {
		return controlResult("tree.select", op.ItemID), nil
	}
	return controlResult("", nil), nil
}
func isControlTabs(c Component) bool { _, ok := c.(*Tabs); return ok }

// ControlActions lists the operations that a list offers to the control API.
func (l *List) ControlActions() []control.Descriptor { return collectionActions(l.activate) }

// HandleControl runs a select, activate or scroll operation on the list.
func (l *List) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	return collectionControl(l, op, l.activate)
}

// ControlActions lists the operations that a menu offers to the control API.
func (m *Menu) ControlActions() []control.Descriptor { return collectionActions(m.activate) }

// HandleControl runs a select or activate operation on the menu.
func (m *Menu) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	return collectionControl(m, op, m.activate)
}

// ControlActions lists the operations that a table offers to the control API.
func (t *Table) ControlActions() []control.Descriptor { return collectionActions(t.activate) }

// HandleControl runs a select, activate or scroll operation on the table.
func (t *Table) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	return collectionControl(t, op, t.activate)
}

// ControlActions lists the operations that a tree offers, expand and collapse included.
func (t *Tree) ControlActions() []control.Descriptor {
	return append(collectionActions(t.activate), controlActions(true, t.toggle)...)
}

// HandleControl runs a select, activate or toggle operation on the tree.
func (t *Tree) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	return collectionControl(t, op, t.activate)
}

// ControlActions lists the operations that a tab bar offers.
func (t *Tabs) ControlActions() []control.Descriptor {
	return controlActions(true, "tabs.activate", "tabs.close", "select", "set_offset", "scroll")
}

// HandleControl activates, closes, selects or scrolls the tab bar.
func (t *Tabs) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	if op.Verb == "scroll" {
		t.ScrollBy(op.Offset)
		return controlResult("", nil), nil
	}
	if op.Verb == "set_offset" {
		t.SetScroll(op.Offset)
		return controlResult("", nil), nil
	}
	return collectionControl(t, op, "tabs.activate")
}

// ControlActions lists virtual list operations, or nothing when it passes pointers through.
func (v *VirtualList) ControlActions() []control.Descriptor {
	if v.pointerPolicy == PointerPolicyPassthrough {
		return nil
	}
	return collectionActions(v.activate)
}

// HandleControl runs a list operation unless the list passes pointers through.
func (v *VirtualList) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	if v.pointerPolicy == PointerPolicyPassthrough {
		return unsupportedControl()
	}
	return collectionControl(v, op, v.activate)
}

// ControlActions lists the scroll operations when a scroll owner is bound.
func (s *ScrollbarControl) ControlActions() []control.Descriptor {
	return controlActions(s.scroll != nil, "set_offset", "scroll")
}

// HandleControl scrolls or sets the offset of the bound scroll owner.
func (s *ScrollbarControl) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	if s.scroll == nil {
		return unsupportedControl()
	}
	old := s.scroll.Offset()
	switch op.Verb {
	case "scroll":
		s.scroll.ScrollBy(op.Offset)
	case "set_offset":
		s.scroll.ScrollTo(op.Offset)
	default:
		return unsupportedControl()
	}
	return EventResult{Handled: true, Invalidate: s.scrollInvalidation(old)}, nil
}

// ControlActions lists the operations that a viewport offers.
func (v *Viewport) ControlActions() []control.Descriptor {
	return controlActions(true, "set_offset", "scroll")
}

// HandleControl scrolls or sets the two-axis offset of the viewport.
func (v *Viewport) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	x, y := op.SecondaryOffset, op.Offset
	if op.Verb == "scroll" {
		x += v.scrollX
		y += v.scrollY
	} else if op.Verb != "set_offset" {
		return unsupportedControl()
	}
	v.SetScrollOffset(min(max(0, x), max(0, v.resolvedW-v.Bounds().W)), min(max(0, y), max(0, v.resolvedH-v.Bounds().H)))
	return controlResult("", nil), nil
}

// ControlActions lists the resize operation for a resizable divider.
func (d *SplitDivider) ControlActions() []control.Descriptor {
	if !d.resizable() {
		return nil
	}
	return controlActions(true, ActionSplitResize)
}

// HandleControl resizes the split by a fraction or by a size.
func (d *SplitDivider) HandleControl(_ EventContext, op ControlOperation) (EventResult, error) {
	if !d.resizable() || op.Verb != "resize" {
		return unsupportedControl()
	}
	if op.Fraction != nil {
		if math.IsNaN(*op.Fraction) || math.IsInf(*op.Fraction, 0) || *op.Fraction < 0 || *op.Fraction > 1 {
			return EventResult{}, controlError(control.Invalid, "invalid split fraction")
		}
		d.model.SetFraction(*op.Fraction)
		total := op.SecondaryOffset
		if d.mainTotal > 0 {
			total = d.mainTotal
		}
		first, _, _ := d.model.Resolve(total)
		return d.resizeResult(first), nil
	}
	if op.Offset < 0 {
		return EventResult{}, controlError(control.Invalid, "negative split size")
	}
	d.model.SetFirstSize(op.Offset)
	first := op.Offset
	if d.mainTotal > 0 {
		first, _, _ = d.model.Resolve(d.mainTotal)
	}
	return d.resizeResult(first), nil
}
