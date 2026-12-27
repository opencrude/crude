package viewmodel

import (
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/viewstate"
)

// activityFeature holds the activity bar, its tool list and the tool layout.
type activityFeature struct {
	bar        *activitybar.Screen
	list       *activitylist.Screen
	view       activitybar.View
	toolLayout viewstate.ToolLayout
	// width is the sidebar width of Settings. A bar that the person dragged
	// keeps its own width in toolLayout.
	width int
}
