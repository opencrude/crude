package viewmodel

import (
	"crude/tui/screens/shelltree"
	"sync"
	"time"
)

// treeFeature is the shell state of the project tree's operations: reveal,
// delete, move, clipboard, hidden files and the file watcher. Tree keeps the
// tree model itself.
type treeFeature struct {
	reveal        *treeRevealIntent
	deletePending string
	deletes       []*treeDeleteOperation
	movePending   *treeMoveRequest
	clip          *treeClipboard
	lastMove      *treeMove
	deleteChoice  int
	hiddenSetting bool
	hiddenChoice  *bool      // this client's tree toggle; nil follows the setting
	watcherLifeMu sync.Mutex // fences startup admission against UI shutdown
	watcherStarts sync.WaitGroup
	gitRefreshAt  time.Time
	screen        *shelltree.Screen
}
