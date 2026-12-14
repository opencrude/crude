package viewmodel

import "crude/tui/hostterm"

// viewerFeature is what the shell knows about the device that shows it. A
// browser terminal reports whether the person uses a finger or a mouse, and
// its page draws Nerd Font icons with the font it ships.
type viewerFeature struct {
	hosted *hostterm.Terminal // nil for a shell on a console
	touch  bool
	// keyboard is the last keyboard request sent to the viewer.
	keyboard bool
}
