package ui

import "strconv"

// Selection actions are distinct from activation of the browsing cursor.
const (
	SelectionCopy  = "selection.copy"
	SelectionClear = "selection.clear"
	SelectionMore  = "selection.more"
)

// NewSelectionBar builds a contextual action bar for a marked collection.
func NewSelectionBar(id ComponentID, tokens *TokenSet) *ActionBar {
	bar := NewActionBar(id, tokens)
	bar.SetSurfaceBackground(ColorBg)
	bar.SetBubbleTab(true)
	bar.SetCancelAction(SelectionClear)
	return bar
}

// SelectionButton keeps the control identity stable as its count changes.
func SelectionButton(action, label string) ActionBarButton {
	return ActionBarButton{ID: ComponentID(action), Label: label, Action: action, Variant: VariantSecondary, Enabled: true}
}

// LayoutSelection puts whole actions at the end of row and returns the space
// left for the filter. With no marks the filter gets its full width back.
// A page with additional operations handles SelectionMore at the bar's edge.
func (ab *ActionBar) LayoutSelection(ctx LayoutContext, row Rect, keep, count int, actions ...ActionBarButton) int {
	if count == 0 || row.Empty() {
		ab.Layout(ctx, Rect{})
		return row.W
	}
	n := strconv.Itoa(count)
	clear := SelectionButton(SelectionClear, "Clear")
	if len(actions) == 0 {
		actions = []ActionBarButton{SelectionButton(SelectionCopy, "Copy "+n), clear}
	} else if ab.selectionWidth(actions)+keep+ab.gap > row.W {
		// Keep the main operation directly available until the filter or
		// deselection would be crowded out.
		actions = []ActionBarButton{actions[0], SelectionButton(SelectionMore, "More"), actions[len(actions)-1]}
		if ab.selectionWidth(actions)+keep+ab.gap > row.W {
			actions = []ActionBarButton{SelectionButton(SelectionMore, "Actions "+n), clear}
			if ab.selectionWidth(actions)+keep+ab.gap > row.W {
				actions = actions[:1]
			}
		}
	}
	if !ab.sameSelectionButtons(actions) {
		ab.SetButtons(actions...)
	}
	w := min(row.W, ab.selectionWidth(actions))
	ab.Layout(ctx, Rect{X: row.X + row.W - w, Y: row.Y, W: w, H: 1})
	return max(0, row.W-w-ab.gap)
}

func (ab *ActionBar) selectionWidth(actions []ActionBarButton) int {
	width := (len(actions) - 1) * ab.gap
	for _, action := range actions {
		width += ButtonWidth(action.Label)
	}
	return width
}

func (ab *ActionBar) sameSelectionButtons(actions []ActionBarButton) bool {
	if len(ab.buttons) != len(actions) {
		return false
	}
	for i, action := range actions {
		if b := ab.buttons[i]; b.action != action.Action || b.title != action.Label || b.enabled != action.Enabled || b.variant != action.Variant {
			return false
		}
	}
	return true
}

// ClearSelection releases the group and restores keyboard focus to its rows.
func (m *RowMarks) ClearSelection(rows ComponentID) EventResult {
	m.Clear()
	return EventResult{Handled: true, Action: &Action{ID: "ui.focus", Payload: rows}, Invalidate: InvalidateLayout | InvalidatePaint | InvalidateFocus}
}
