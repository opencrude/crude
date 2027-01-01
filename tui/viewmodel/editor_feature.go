package viewmodel

import (
	"context"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/screens/shelleditor"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace/gitrepo"
)

// editorFeature is the shell plumbing around open editors: the editor screen,
// saves, configuration reads, Git gutter refresh, snippets and suggestions.
// EditorState keeps the open editors themselves.
type editorFeature struct {
	clipboard         editor.LineClipboard
	settings          setting.Editor
	fileLanguages     *fileLanguageSave
	saves             map[string]*editorSaveState
	changes           *editorChangesView
	reload            *editorReloadPrompt
	commands          []tea.Cmd
	syntaxJobs        map[<-chan struct{}]*editor.Editor
	configRequests    map[*editor.Editor]*editorConfigRequest
	configGeneration  uint64
	rect              ui.Rect
	screen            *shelleditor.Screen
	gitGen            atomic.Uint64
	blameOptions      gitrepo.BlameOptions
	blameSkipped      string // active path whose ignore list Git could not use
	gitStale          atomic.Bool
	gitEditAt         time.Time // most recent text change awaiting projection refresh
	gitSince          time.Time // start of the current unrefreshed burst (hold cap)
	gitCancel         context.CancelFunc
	snippet           *editorSnippetState
	abbreviation      abbreviationState
	textPromptAnchor  *editorPopoverAnchor
	tagKey            *tagKeyWork
	ghost             *editorGhostView
	buffers           *editor.BufferManager
	dirtyPromptPath   string
	dirtyPromptChoice int
	untitledSave      *untitledSaveOwner
	diskConflict      *diskConflictPrompt
	// diskNotices is the policy state of disk-change notices.
	diskNotices  diskNotices
	liveConflict *liveConflictPrompt
	live         map[*editor.Editor]*liveEditorState
	openRefs     *liveDocumentRefs
	// attachmentCopies maps a captured attachment to the unnamed document
	// that shows its editable copy, so opening it again focuses that copy.
	attachmentCopies  map[string]string
	selectionFormat   *selectionFormatState
	pendingTopics     map[string]shellport.LiveDocumentsChangedMsg
	projectFormatting *formatJob
}
