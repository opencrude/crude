package viewmodel

import (
	"image"

	"crude/tui/screens/findinfiles"
	"crude/tui/ui"
	"crude/tui/ui/popup"
)

// findFeature is the shell state of Find and Replace, find in a transcript and
// Find in Files.
type findFeature struct {
	replace *popup.FindReplaceState
	target  ui.FindTarget // the document that the Find window searches
	rect    ui.Rect       // the place of the document
	// at is where placeFind put the window, corner where it belongs and
	// dragged how far from there the person moved it.
	at, corner, dragged image.Point
	placed              bool
	shown               ui.FindState // what the window says
	phone               bool         // the find window is the phone's find bar
	inFiles             *findinfiles.Screen
	inFilesRequest      uint64
	inFilesGen          int
	searchDraft         projectSearchDraft
	preview             *fileSearchPreview
	fileLanding         goToFileLanding // cited position of a chat reference
	replaceReview       *projectReplaceReview
}
