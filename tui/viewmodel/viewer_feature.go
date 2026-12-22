package viewmodel

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/hostterm"
	"crude/tui/ui"
)

// viewerFeature is what the shell knows about the device that shows it. A
// browser terminal reports whether the person uses a finger or a mouse, and
// its page draws Nerd Font icons with the font it ships.
type viewerFeature struct {
	launch           func(context.Context, WindowTarget) error
	handoff          *windowHandoff
	incoming         WindowTarget
	ready            func() error
	arriveBy         time.Time
	outgoing         *outgoingDrag
	exportPress      *tea.MouseClickMsg
	kittyOffer       bool
	offerGhost       ui.DragGhost
	nativeDrops, ssh bool
	measureDropGrid  bool
	drop             *desktopDrop
	dropReply        string
	offerMIME        string
	hosted           *hostterm.Terminal // nil for a shell on a console
	touch            bool
	// keyboard is the last keyboard request sent to the viewer.
	keyboard bool
}
