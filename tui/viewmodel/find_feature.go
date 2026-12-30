package viewmodel

import (
	"crude/tui/screens/findinfiles"
	"crude/tui/ui"
	"crude/tui/ui/popup"
	"crude/tui/window"
)

// findFeature is the shell state of Find and Replace, find in a transcript and
// Find in Files.
type findFeature struct {
	replace        *popup.FindReplaceState
	target         ui.FindTarget  // the document that the Find strip searches
	group          window.GroupID // the pane of the document
	rect           ui.Rect        // the top of that pane: the place and width of the strip
	shown          ui.FindState   // what the strip says
	phone          bool           // the strip is the phone's find bar
	inFiles        *findinfiles.Screen
	inFilesRequest uint64
	inFilesGen     int
	searchDraft    projectSearchDraft
	preview        *fileSearchPreview
	fileLanding    goToFileLanding // cited position of a chat reference
	replaceReview  *projectReplaceReview
}
