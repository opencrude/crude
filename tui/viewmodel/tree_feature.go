package viewmodel

import (
	"time"

	"crude/tui/screens/shelltree"
)

// treeFeature is the shell state of the project tree's operations: reveal,
// delete, move, clipboard, hidden files and the file watcher. Tree keeps the
// tree model itself.
type treeFeature struct {
	reveal        *treeRevealIntent
	reads         *treeReads // reads folders again when they change
	deletePending string
	deletes       []*treeDeleteOperation
	movePending   *treeMove
	moving        *treeMove
	clip          *treeClipboard
	lastMove      *treeMove
	deleteChoice  int
	hiddenSetting bool
	hiddenChoice  *bool // this client's tree toggle; nil follows the setting
	gitRefreshAt  time.Time
	screen        *shelltree.Screen
}
