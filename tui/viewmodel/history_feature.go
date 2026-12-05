package viewmodel

import (
	historyscreen "crude/tui/screens/localhistory"
)

// historyFeature is the shell state of Local History: its screen and panel,
// the running restore and the safety review.
type historyFeature struct {
	screen          *historyscreen.Screen
	operation       *historyOperation
	panel           *historyscreen.Panel
	safety          *historySafetyView
	safetyOperation *historySafetyOperation
}
