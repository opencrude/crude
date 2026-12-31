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
	gutter           int // blank columns that the terminal keeps at its right side
	drop             *desktopDrop
	dropReply        string
	offerMIME        string
	hosted           *hostterm.Terminal // nil for a shell on a console
	computer         string             // the name of the computer that hosts this shell
	// picked is when the person last asked the viewer for files
	// (pickDeviceFiles): the files they choose attach without a review.
	picked time.Time
	touch  bool
	// screen tells a phone on its side from a larger touch screen.
	screen ui.PhoneScreen
	// keyboard decides when the viewer's on-screen keyboard comes up.
	keyboard hostterm.KeyboardPolicy
	// side is the finger that moves sideways now.
	side sideDrag
	// move is the page, picture or scene that fingers move, and pick the text
	// that they select.
	move touchMove
	pick touchPick
	draw touchStroke
	// onBar reports that the last press was on a bar (barAt).
	onBar bool
	// touchShown is what publishTouch told the viewer last.
	touchShown string
	// touchOut is what waits for the output of its frame.
	touchOut touchQueue
	// planeSerial is the last move of a viewer that moves content itself.
	planeSerial uint64
	// ahead is the content around the view that the viewer has.
	ahead aheadFeature
	// popup is the focused popup at the last keyboard check.
	popup string
	// editing is whether a notebook had an open cell at the last keyboard
	// check. A tap that opens a cell to write in it brings up the keyboard.
	editing bool
}
