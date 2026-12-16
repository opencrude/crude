package chatprojection

import (
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

// Existing focused row tests have no workspace; production always passes its
// renderer's prepared root to the same builders.
func buildToolTitleLine(msg conversation.ChatMessage, phase string, frame int) PaintLine {
	return buildProjectToolTitleLine(msg, phase, frame, ui.FileLabels{})
}

func buildToolTitleLines(msg conversation.ChatMessage, phase string, frame, width int, disclosure DisclosureState) []PaintLine {
	return buildProjectToolTitleLines(msg, phase, frame, width, disclosure, ui.FileLabels{})
}

func renderToolMessageLines(msg conversation.ChatMessage, th *theme.Theme, contentWidth, innerW, spinFrame, height int, phase string, disclosure DisclosureState) messageLines {
	return renderProjectToolMessageLines(msg, contentWidth, innerW, spinFrame, height, phase, disclosure, ui.FileLabels{Tokens: ui.NewTokenSet(th)})
}
