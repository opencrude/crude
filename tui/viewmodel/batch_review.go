package viewmodel

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/ui"
)

// reviewBatch keeps a single cancel-first decision open at a time. Decisions
// belong to these immutable targets, not the selection after a refresh.
func reviewBatch[T any](m *App, id ui.OverlayID, verb, noun, detail string, rows []T, describe func(T) string, apply func([]T) tea.Cmd) {
	if len(rows) == 0 {
		return
	}
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	review := ui.NewBatchReview(rows)
	var show func()
	show = func() {
		pos, n := review.Position()
		title, question, body := verb+" "+noun, verb+" this "+noun+"?", detail
		buttons := []ui.ConfirmButtonSpec{{Label: verb, ActionID: ui.ConfirmActionYes}}
		if pos == 0 && n > 1 {
			title += "s"
			question = fmt.Sprintf("%s %d selected %ss?", verb, n, noun)
			buttons[0].Label = fmt.Sprintf("%s %d", verb, n)
			buttons = append(buttons, ui.ConfirmButtonSpec{Label: "Review each", ActionID: ui.ConfirmActionCompare})
		} else {
			// A short name stands in the question. What else describes the row
			// comes before the rest.
			name, rest, _ := strings.Cut(describe(review.Current()), "\n")
			switch {
			case name == "":
			case rendering.VisibleWidth(name) <= 40:
				question = fmt.Sprintf("%s %q?", verb, name)
			default:
				body = name + "\n" + detail
			}
			if rest != "" {
				body = rest + "\n" + body
			}
			if n > 1 {
				title += fmt.Sprintf(" %d of %d", pos, n)
				buttons = append(buttons, ui.ConfirmButtonSpec{Label: "Skip", ActionID: ui.ConfirmActionCompare})
				body += fmt.Sprintf("\nItem %d of %d. Crude applies your choices after the last item.", pos, n)
			}
		}
		buttons = append(buttons, ui.ConfirmButtonSpec{Label: "Cancel", ActionID: ui.ConfirmActionCancel})
		frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: title, Question: question, Detail: body, Width: min(72, max(24, m.width-4)), Severity: ui.ConfirmPromptDanger, Buttons: buttons, FocusedIndex: len(buttons) - 1})
		m.openOneShotConfirm(id, frame, func(index int) tea.Cmd {
			if index < 0 || index >= len(buttons)-1 || owner != m.ws || gen != m.workspaces.switchGen.Load() {
				return nil
			}
			if pos == 0 && index == 1 {
				review.Start()
				show()
				return nil
			}
			if pos > 0 && !review.Decide(index == 0) {
				show()
				return nil
			}
			approved := review.Approved()
			if len(approved) == 0 {
				return nil
			}
			return apply(approved)
		})
	}
	show()
}
