package viewmodel

import (
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
)

// chatFeature holds the chat view's screen, geometry and file reference requests.
type chatFeature struct {
	speechAvailable       bool
	talkAvailable         bool // an account can hold a spoken conversation
	commandExampleContext string
	areaHeight            int
	reflowContentW        int
	reflowInnerW          int
	rect                  ui.Rect
	screen                *shellchat.Screen
	fileSeq               uint64 // latest chat file reference request
	view                  string // the saved chat view (chatBrief resolves it)
}
