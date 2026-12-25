package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/screens/shelltabs"
	"crude/tui/window"
)

// panesFeature holds the main pane layout, tab closes and pane placements.
type panesFeature struct {
	// tabClose owns the remaining closes while a file awaits a
	// Save/Discard/Cancel decision or its writer.
	tabClose *paneTabClose
	// lastAgent and lastEditorPath remember the agent and the
	// file the user focused most recently, for Split with Agent / with File.
	lastAgent      string
	lastEditorPath string
	layout         *mainPaneLayout
	pdfs           pdfResidency
	filePicker     *paneFilePickerOwner
	// menuPress is a right press that a view took for a drag. It opens the
	// context menu when it lets go without one.
	menuPress *tea.MouseClickMsg
	// filePickerSort is this client's order in file windows; nil is the
	// default, folders first by name.
	filePickerSort *filetree.SortOrder
	fileOpenSeq    uint64
	// closedFiles fences older reads, including other panes of the same
	// restoration. The next open starts with a fresh set.
	closedFiles map[string]bool
	// restoreCeiling accepts the pane opens queued by one layout
	// restoration. A later deliberate open raises fileOpenSeq above it
	// and cancels the rest.
	restoreCeiling uint64
	// restoring counts the panes whose files are still on their way.
	restoring int
	tabs      *shelltabs.Screen
	// placements records surfaces shown as a tab or window instead of
	// in the dock (panel_placement.go).
	placements map[string]panelPlacement
	// focusSeen is Window's focused group at the last window-focus sync.
	focusSeen window.GroupID
	// largeCloseAfterSave holds the large tabs that close when their
	// save ends.
	largeCloseAfterSave map[window.TabID]bool
	// guests are the agents that work in documents now (reader_guest.go).
	guests map[window.TabID]*readerGuest
}
