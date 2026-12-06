package viewmodel

import (
	"crude/tui/screens/problems"
)

// problemsFeature holds the Problems pane and its diagnostic popovers.
type problemsFeature struct {
	detail *diagnosticPopover
	hover  *diagnosticPopover
	// screen is the Problems pane; syncWorkspacePanels feeds it.
	screen           *problems.Screen
	errors, warnings int
}
