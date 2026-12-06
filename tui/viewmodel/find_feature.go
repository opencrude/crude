package viewmodel

import (
	"crude/tui/screens/findinfiles"
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	"crude/tui/ui/popup"
)

// findFeature is the shell state of Find and Replace, find in a transcript and
// Find in Files.
type findFeature struct {
	replace *popup.FindReplaceState
	domain  findDomain
	chat    *shellchat.Screen
	// findChatRect and findChatTitle place and name the open transcript find.
	chatRect       ui.Rect
	chatTitle      string
	inFiles        *findinfiles.Screen
	inFilesRequest uint64
	inFilesGen     int
	searchDraft    projectSearchDraft
	preview        *fileSearchPreview
	fileLanding    goToFileLanding // cited position of a chat reference
	replaceReview  *projectReplaceReview
}
