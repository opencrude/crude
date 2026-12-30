package editor

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alecthomas/chroma/v2"

	"crude/text/textdiff"
	"crude/text/textencoding"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
)

type ActionType int

const (
	ActInsert ActionType = iota
	ActDelete
)

type Change struct {
	Type ActionType
	Text []byte
	// Group links changes that undo/redo as one step. Zero means the
	// change stands alone; equal non-zero values form one atomic group.
	Group int
	// Offsets retain exact source spans, including an inverse inside a newly
	// combined grapheme. Display positions cannot express such an inverse.
	Offset        int
	viewID        uint64
	Before, After editorViewState
}

type editorViewState struct {
	Secondary           *caretSet
	Cursor, Anchor, End int // UTF-8 offsets in the corresponding source snapshot
	Selecting           bool
	ScrollX, ScrollY    int
	WrapOffset          int
	WrapBefore          bool
}

type Editor struct {
	inline        bool
	excerpt       bool // a part that the parent scrolls (SetInlineSlice)
	wheelRows     int  // rows of one wheel event (SetWheelRows)
	th            *theme.Theme
	buf           *PieceTable
	filePath      string
	title         string
	detected      detectedLanguage
	editLanguage  editLanguage
	lineClipboard *LineClipboard
	clipboardCopy func(string) tea.Cmd

	// buffer is the shared Buffer from BufferManager. When set, the Editor
	// delegates all text access (Value, LineCount, LineText, Save, etc.)
	// to the buffer instead of the local PieceTable. This enables buffer
	// sharing across multiple editor views (split view, diff view).
	// nil when the Editor was opened via the legacy Open() path.
	buffer             *Buffer
	documentProjection *DocumentProjection

	secondary                    *caretSet
	multiPaint                   multiPaintCache
	caretScratch                 []caretCell // per-frame block caret cells (bidi.go)
	multiDispatch, multiApplying bool
	multiDirty                   bool
	sourceCaret                  sourceCaretCache
	cursor                       Position
	scrollX                      int
	scrollY                      int
	folds                        foldState
	wordWrap                     bool
	wordWrapColumn               int
	// wrapChosen and wrapColumnChosen are the setting; a phone wraps
	// without it (SetPhone).
	wrapChosen       bool
	wrapColumnChosen int
	phone            bool
	wrapMarksHidden  bool // SetWrapMarks
	wrapOffset       int
	wrapBefore       bool
	rows             editorRows
	rowJob           *rowJob
	rowGeneration    uint64
	rowsStopped      bool
	review           editorReview

	goalCol int
	goalSet bool

	viewW         int
	viewH         int
	pendingReveal bool
	place         ui.ReadingPlace // through changes of size (resize)
	landing       *SearchMatch
	// occurrences mark the symbol at the caret; see occurrences.go.
	occurrences        []occurrence
	occurrenceRevision uint64
	occurrenceTabWidth int
	link               *codeLink // Ctrl+hover underline (code_link.go)
	landingRevision    uint64
	// scrollModel + sbCtrl are the shared scrollbar chrome (paint + mouse drag).
	// Kept in sync with scrollY via syncScrollChrome.
	scrollModel       *ui.ScrollModel
	sbCtrl            *ui.ScrollbarControl
	hScrollModel      *ui.ScrollModel
	hSbCtrl           *ui.ScrollbarControl
	hScrollbarVisible bool
	vScrollbarHovered bool
	hScrollbarHovered bool
	hLineWidths       []int
	hDocumentWidth    int
	hWidthRevision    uint64
	hWidthDirty       map[int]bool
	hWidthAllDirty    bool
	hWidthMeasures    uint64
	tokens            *ui.TokenSet
	// statusChrome, when true, reserves the bottom row for a document footline.
	// The main shell keeps this false: status lives in the top header.
	statusChrome bool

	maxHistory int

	// undoGroupDepth/undoGroupID implement undo grouping: changes recorded
	// between beginUndoGroup and endUndoGroup share one group ID (numbered by
	// PieceTable.undoGroupSeq) and undo/redo together as a single step.
	undoGroupDepth  int
	undoGroupID     int
	undoGroupStart  int
	undoGroupBefore editorViewState
	historyID       uint64
	// cursorHistory is Cursor Undo/Redo (cursor_undo.go); it never edits.
	cursorHistory cursorUndoStack
	// openUndo and prevEditOp follow VS Code's undo stops (undo_stops.go).
	openUndo             openUndoStep
	prevEditOp           editOperation
	contentChangePending bool

	// Numeric completion interaction is private to this view. The PieceTable
	// and canonical document projection remain the text/history authorities.
	snippet         *snippetSession
	snippetSequence uint64
	snippetDirty    bool
	snippetApplying bool

	open bool

	cursorBlink ui.CursorBlinkState

	expansion *selectionExpansion
	selecting bool // keyboard or mouse selection anchor is active
	drag      pointerSelection
	dragEpoch uint64
	// Multi-click detection: a second press within multiClickWindow on the
	// same spot selects the word, a third the line.
	lastClickAt  time.Time
	lastClickPos Position
	clickCount   int
	selAnchor    Position
	selEnd       Position

	PadL int // left padding applied by the app layout

	// lineNumberOffset is added to rendered line numbers for read-only excerpt
	// editors such as Find in Files previews. Normal editors keep it at zero.
	lineNumberOffset int

	chromaStyle *chroma.Style
	// chromaInk caches each token type's colour string for chromaInkStyle,
	// so projecting a line does not format one string per cell.
	chromaInkStyle *chroma.Style
	chromaInk      map[chroma.TokenType]string
	chromaLexer    chroma.Lexer
	// Document-owned syntax is prepared off-UI; only visible cell maps are cached.
	chromaLineCache                  map[int]syntaxLine
	chromaLineScratch                map[int]syntaxLine
	roleSlab                         roleSlab
	syntaxDocument                   *syntaxDocument
	syntaxBuffer                     *PieceTable
	syntaxRevision, syntaxGeneration uint64
	syntaxJob                        *syntaxJob
	syntaxFailed                     bool
	// pendingComment is a comment toggle that waits for the first read of
	// the source at one revision.
	pendingComment         bool
	pendingCommentRevision uint64
	syntaxStopped          bool
	syntaxPlain            bool
	canonicalInsight       *insight.DocumentInsight
	canonicalInk           *insight.DocumentInsight
	semantic               semanticStore

	lineRunesCacheValid bool
	lineRunesCacheLine  int
	lineRunesCache      []rune
	lineRunesCacheWidth int
	lineGeomCache       map[int]*lineGeomCache
	inlays              *editorInlayProjection
	ghost               *editorGhost
	ghostEdit           *ghostEdit

	diskChanged bool // see SignalDiskChanged

	diagMu                sync.RWMutex
	diagnostics           []insight.LSPDiagnostic
	diagnosticsRevision   uint64
	diagnosticFacts       insight.Diagnostics
	diagnosticProjectedID string
	diagnosticsHidden     bool
	diagByLine            map[int][]diagSpan
	diagPaintBuffer       *PieceTable
	diagPaintRevision     uint64
	diagPaintScratch      map[int][]diagSpan

	// onContentChanged is called after every edit so the App can sync LSP.
	onContentChanged func(filePath, text string)
	// onTyping observes an actual native typing edit after its final
	// caret/history group is installed. It carries intent, not source authority.
	onTyping func(tea.KeyPressMsg)
	// onGhostOutcome observes acceptance of shown inline text by its owner.
	onGhostOutcome func(string, GhostOutcome)
	// ghostAccepting is set while an explicit accept inserts text.
	ghostAccepting bool

	// Git supplies an immutable HEAD baseline. The editor owns one exact live
	// projection for paint, navigation and inspection; there are no local claims.
	gitHunks              []textdiff.Hunk
	gitHead               string
	gitHeadLines          []string
	gitSnapshot           textSnapshot
	gitLineOffsets        []int
	gitBlameHunks         []textdiff.Hunk
	gitBlame              []GitBlameLine
	blameColumn           bool
	blameHoverRow         int // 1-based visible row; zero outside the lane
	gitLoaded             bool
	gitConflicted         bool
	gitRevision           uint64
	readOnly              bool
	hideLineNumbers       bool
	syntaxColors          string
	renderWhitespace      string
	directionByLine       bool // lines take their own direction (bidi.go)
	indentGuides, minimap bool
	language              *languageFacts // catalog facts for the document path
	mini                  minimapProjection

	// hover state for diagnostic tooltip popup.
	hoverMessages []string
	hoverSeverity int
	hoverLine     int
	hoverCol      int
	hoverScreenX  int
	hoverScreenY  int
	// Stable source interval with exactly the same diagnostic set.
	hoverRangeStart, hoverRangeEnd int
	hoverRangeValid                bool
	// pointer is the source text under the pointer after its last motion.
	pointer   PointerTarget
	pointerOK bool

	// search is the per-editor find/replace state. Owned by the
	// Editor (not the tab wrapper) so the renderer can read it
	// directly when drawing highlights. Each tab has its own Editor
	// so this is automatically per-tab.
	search         *SearchState
	searchRevision uint64

	// linkAnchors are this view's anchor offsets captured before another
	// linked view mutates the shared table (linked_view.go).
	linkAnchors [linkedAnchorCount]int
}

func (e *Editor) SetPadding(padL int) {
	e.PadL = padL
}

// HoverState is the current diagnostic hover state.
type HoverState struct {
	Messages []string
	Severity int
	Line     int
	Col      int
	ScreenX  int
	ScreenY  int
}

const (
	scrollMargin = 3
)

func New(th *theme.Theme) *Editor {
	buffer := newBuffer(NewPieceTable(), "", false)
	e := &Editor{
		th:          th,
		buf:         buffer.buf,
		buffer:      buffer,
		scrollModel: ui.NewScrollModel(),
		tokens:      ui.NewTokenSet(th),
		maxHistory:  500,
		historyID:   rand.Uint64(),
		diagnostics: make([]insight.LSPDiagnostic, 0),
		diagByLine:  make(map[int][]diagSpan),
		search:      NewSearchState(),
		// Lines take the direction of their prose by default, as the
		// editor.text_direction setting does (bidi.go).
		directionByLine: true,
	}
	e.sbCtrl = ui.NewScrollbarControl("editor/scrollbar", e.scrollModel, e.tokens)
	e.hScrollModel = ui.NewScrollModel()
	e.hSbCtrl = ui.NewScrollbarControl("editor/h-scrollbar", e.hScrollModel, e.tokens)
	e.hSbCtrl.SetDirection(ui.Horizontal)
	e.hSbCtrl.SetPointerTargetSize(1)
	e.ClearSelection()
	return e
}

// NewPreview creates a read-only, watcher-free editor over an in-memory
// excerpt. firstLine is the 1-based source line represented by text line 1.
func NewPreview(th *theme.Theme, path, text string, firstLine int) *Editor {
	e := New(th)
	e.readOnly = true
	e.filePath = path
	e.title = filepath.Base(path)
	e.buffer.ApplyDisk([]byte(text), textencoding.UTF8, sha256.Sum256([]byte(text)))
	e.open = true
	e.cursorBlink.MarkActivity()
	if firstLine > 1 {
		e.lineNumberOffset = firstLine - 1
	}
	e.initChroma()
	return e
}

func (e *Editor) ReadOnly() bool { return e.readOnly }

func (e *Editor) SetLineNumbers(visible bool) {
	if e.hideLineNumbers == !visible {
		return
	}
	e.stopPointerSelection()
	e.CancelPointerCapture()
	e.hideLineNumbers = !visible
	e.pendingReveal = true
}

func (e *Editor) Open(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	buffer, err := loadBuffer(abs, false)
	if err != nil {
		return err
	}
	e.OpenBuffer(buffer)
	return nil
}

// OpenBuffer opens the editor on a shared Buffer, bypassing direct file
// loading. The Editor delegates all text access to the buffer. Call this
// instead of Open() when using the BufferManager.
func (e *Editor) OpenBuffer(buf *Buffer) {
	e.mini = minimapProjection{}
	e.SetReviewComments(nil)
	e.cancelRows()
	e.folds = foldState{}
	e.rowsStopped = false
	e.detachDocument()
	e.buffer = buf
	e.filePath = buf.Path
	e.title = buf.Title
	e.buf = buf.buf
	e.ClearGitAnnotation()

	e.cursor = Position{Line: 0, Col: 0}
	e.scrollX = 0
	e.scrollY = 0
	e.wrapOffset, e.wrapBefore = 0, false
	if len(e.buf.views) == 0 {
		// A buffer no view shows starts a fresh history; one that is shown
		// keeps the document's history.
		e.buf.changes, e.buf.changeIndex = nil, 0
	}
	e.scrollModel = ui.NewScrollModel()
	e.sbCtrl = ui.NewScrollbarControl("editor/scrollbar", e.scrollModel, e.tokens)
	e.hScrollModel = ui.NewScrollModel()
	e.hSbCtrl = ui.NewScrollbarControl("editor/h-scrollbar", e.hScrollModel, e.tokens)
	e.hSbCtrl.SetDirection(ui.Horizontal)
	e.hSbCtrl.SetPointerTargetSize(1)
	e.hScrollbarVisible = false
	e.open = true
	e.cursorBlink.MarkActivity()
	e.ClearSelection()
	e.ClearHover()
	e.invalidateEditorCaches()
	e.markDocumentWidthAll()
	e.initChroma()
	e.diskChanged = false
}

// ReplaceDocument replaces the whole buffer text (shared Buffer or local
// PieceTable), invalidates caches, and notifies listeners. Cursor is clamped.
func (e *Editor) ReplaceDocument(text string) {
	if e.readOnly {
		// Preview refresh is an owner-installed replacement, not a user edit.
		e.buffer.ReplaceContents(text)
		e.invalidateEditorCaches()
		e.markDocumentWidthAll()
		e.clampCursorToLine()
		e.notifyContentChanged()
		return
	}
	e.ApplyFormatted(text)
}

func (e *Editor) ApplyFormatted(text string) {
	e.DismissGhostText()
	e.CancelSnippet()
	if e.readOnly || e.Value() == text {
		return
	}
	if e.DeferDocumentEdit(func() { e.ApplyFormatted(text) }) {
		return
	}
	e.stopPointerSelection()
	cursor, x, y := e.cursor, e.scrollX, e.scrollY
	last := e.LineCount() - 1
	e.beginUndoGroup()
	defer e.endUndoGroup()
	e.clearSecondary()
	e.deleteRecorded(Position{}, Position{Line: last, Col: e.lineVisualWidth(last)}, cursor)
	e.insertRecorded(Position{}, text, cursor)
	e.cursor = cursor
	e.invalidateEditorCaches()
	e.markDocumentWidthAll()
	e.clampCursorToLine()
	e.scrollX, e.scrollY = x, y
	e.notifyContentChanged()
}

func (e *Editor) Close() {
	e.blameColumn, e.blameHoverRow = false, 0
	e.mini = minimapProjection{}
	e.SetReviewComments(nil)
	e.rows.setReviewRows(nil)
	e.StopRows()
	e.DismissGhostText()
	e.ClearInlayHints()
	e.StopSyntax()
	e.detachDocument()
	e.diskChanged = false
	e.open = false
	e.filePath = ""
	e.title = ""
	e.buffer = nil
	e.ClearSelection()
	e.diagMu.Lock()
	e.diagnostics = nil
	e.diagByLine = nil
	e.diagMu.Unlock()
}

func (e *Editor) Retarget(path string) error {
	if e.documentProjection != nil {
		return fmt.Errorf("core document retarget requires a new canonical attachment")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if e.buffer != nil {
		e.buffer.Path, e.buffer.Title = abs, filepath.Base(abs)
		e.buffer.buf.filePath = abs
	}
	e.eachView(func(v *Editor) {
		v.DismissGhostText()
		v.CancelSnippet()
		v.filePath, v.title = abs, filepath.Base(abs)
		v.initChroma()
	})
	return nil
}

func (e *Editor) ApplyDisk(data []byte, encoding textencoding.Encoding, hash [sha256.Size]byte) {
	if e.buffer == nil {
		return
	}
	e.CancelSnippet()
	e.CancelPointerCapture()
	e.buffer.ApplyDisk(data, encoding, hash)
	e.buf.changes = nil
	e.buf.changeIndex = 0
	e.cursor.Line = min(e.cursor.Line, max(0, e.LineCount()-1))
	e.clampCursorToLine()
	e.invalidateEditorCaches()
	e.markDocumentWidthAll()
	e.ClearHover()
	e.emitContentChanged()
}

// AcceptDiskBaseline settles a disk conflict and keeps the text: the next save
// writes it over the changed file.
func (e *Editor) AcceptDiskBaseline(data []byte, hash [sha256.Size]byte, exists bool) {
	if e.buffer != nil {
		e.buffer.AcceptDiskBaseline(data, hash, exists)
	}
}

// DiskConflict reports that the shared document's file changed on disk while
// its text was unsaved. Save is refused until the user chooses a version.
func (e *Editor) DiskConflict() bool {
	p := e.Primary().documentProjection
	return p != nil && p.snapshot.Conflict
}

// DiskSeen identifies the file version the core observed last. It changes
// when the file changes again while the document is in conflict, when the save
// baseline (DiskGeneration) does not.
func (e *Editor) DiskSeen() [32]byte {
	if p := e.Primary().documentProjection; p != nil {
		return p.snapshot.DiskSeen
	}
	return [32]byte{}
}

// DiskRemoved reports a shared document whose file was deleted on disk while
// it was open. With DiskConflict, the text waits for Recreate or Close.
func (e *Editor) DiskRemoved() bool {
	p := e.Primary().documentProjection
	return p != nil && p.snapshot.Removed
}

// DiskMissing reports a shared document whose file is not on disk, though
// nothing deleted it while it was open: a path that was never saved.
func (e *Editor) DiskMissing() bool {
	p := e.Primary().documentProjection
	return p != nil && p.snapshot.Path != "" && !p.snapshot.DiskExists && !p.snapshot.Removed && !p.snapshot.Conflict
}

func (e *Editor) MatchesDisk(hash [32]byte) bool {
	return e.buffer != nil && e.buffer.MatchesDisk(hash)
}

func (e *Editor) DiskGeneration() uint64 {
	if e.buffer == nil {
		return 0
	}
	return e.buffer.diskGeneration
}

func (e *Editor) invalidateEditorCaches() {
	e.remapDiagnosticPaint()
	e.lineRunesCacheValid = false
	e.lineRunesCacheLine = -1
	e.lineRunesCache = nil
	e.lineRunesCacheWidth = 0
	// Geometry entries validate their exact line text on every lookup. Retain
	// unchanged lines across edits and navigation instead of rebuilding the
	// whole viewport. Width-profile changes have their own explicit fence.
	// Geometry-only invalidation (navigation and resize) preserves source syntax.
	currentSyntax := e.syntaxBuffer == e.buf && e.syntaxRevision == e.buf.Revision()
	if job := e.syntaxJob; job != nil && job.buffer == e.buf && job.revision == e.buf.Revision() && job.generation == e.syntaxGeneration {
		currentSyntax = true
	}
	if !currentSyntax {
		e.invalidateEditedSyntax()
	}
}

// InvalidateWidthProfile clears all geometry derived from terminal cell widths.
// Buffer contents, cursor position, undo state, and syntax data are preserved.
func (e *Editor) InvalidateWidthProfile() {
	e.mini = minimapProjection{}
	e.cancelRows()
	e.rows = editorRows{}
	e.review.layout = nil
	if e.review.resolved != nil {
		e.review.resolved.tabWidth = 0
	}
	e.DismissGhostText()
	e.ClearInlayHints()
	e.lineRunesCacheValid = false
	e.lineRunesCacheLine = -1
	e.lineRunesCache = nil
	e.lineRunesCacheWidth = 0
	e.lineGeomCache = nil
	e.chromaLineCache = nil
	e.markDocumentWidthAll()
}

func (e *Editor) IsOpen() bool     { return e.open }
func (e *Editor) FilePath() string { return e.filePath }

// ScrollY returns the first visible document line index.
func (e *Editor) ScrollY() int { return e.scrollY }

// Title returns the display label including the unsaved marker. The marker is a
// prefix so it can never collide with the filename or its extension, and it is
// the only place a dirty marker is composed: callers that must not carry it
// (dialogs, location strings, tab keys) use BaseTitle.
func (e *Editor) Title() string {
	if e.Modified() {
		return "● " + e.title
	}
	return e.title
}

// BaseTitle returns the title without the modified-file marker. Use for
// contexts where the dirty state is already communicated (confirm dialogs)
// or where the marker glyph would leak as stray punctuation.
func (e *Editor) BaseTitle() string { return e.title }

// SetDisplayTitle names a document's views without changing its file or buffer identity.
func (e *Editor) SetDisplayTitle(title string) {
	e.eachView(func(v *Editor) { v.title = title })
	if e.buffer != nil {
		e.buffer.Title = title
	}
}

func (e *Editor) Modified() bool {
	if e.buffer != nil {
		return e.buffer.IsDirty()
	}
	return false
}

func (e *Editor) BufferSnapshot() BufferSnapshot {
	if e == nil || e.buffer == nil {
		return BufferSnapshot{}
	}
	return e.buffer.Snapshot()
}

func (e *Editor) BufferID() string {
	if e == nil || e.buffer == nil {
		return ""
	}
	return e.buffer.ID
}

func (e *Editor) Revision() uint64 {
	if e == nil || e.buf == nil {
		return 0
	}
	return e.buf.Revision()
}

func (e *Editor) AcceptSave(revision uint64, diskHash [32]byte, data []byte) {
	if e == nil || e.buffer == nil {
		return
	}
	e.buffer.AcceptSave(revision, diskHash, data)
}
func (e *Editor) Value() string {
	if e.buffer != nil {
		return string(e.buffer.Bytes())
	}
	return string(e.buf.Bytes())
}
func (e *Editor) CursorLine() int { return e.cursor.Line }
func (e *Editor) CursorCol() int  { return e.cursor.Col }
func (e *Editor) LineCount() int {
	if e.buffer != nil {
		return e.buffer.LineCount()
	}
	return e.buf.LineCount()
}
func (e *Editor) LineText(line int) string {
	if e.buffer != nil {
		return e.buffer.Line(line)
	}
	b, err := e.buf.Line(line)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}
func (e *Editor) notifyContentChanged() {
	if e.buffer != nil {
		e.buffer.NoteEdit()
	}
	if e.undoGroupDepth > 0 {
		e.contentChangePending = true
		return
	}
	e.emitContentChanged()
}

func (e *Editor) emitContentChanged() {
	e.remapGitProjection()
	e.markDocumentWidthChanged()
	if e.documentProjection == nil && e.onContentChanged != nil {
		e.onContentChanged(e.filePath, string(e.buf.Bytes()))
	}
}

// SetOnContentChanged registers a callback for text edits.
func (e *Editor) SetOnContentChanged(fn func(filePath, text string)) {
	e.onContentChanged = fn
}

// SetDiagnostics retains a detached qualified publication. It never associates raw
// callbacks with whichever text happens to be current when they arrive.
// SetDiagnostics installs one observed batch in every view of the document.
func (e *Editor) SetDiagnostics(facts insight.Diagnostics) {
	e.eachView(func(v *Editor) { v.setDiagnostics(facts) })
}

func (e *Editor) setDiagnostics(facts insight.Diagnostics) {
	e.diagMu.Lock()
	previous := e.diagnosticFacts
	retainPaint := facts.ID == previous.ID || e.retainMappedDiagnosticPaint(previous, facts)
	e.diagnosticFacts = insight.CloneDiagnostics(facts)
	// New evidence cannot erase still-mapped ink merely by arriving after the
	// source has advanced. RefreshDiagnostics replaces it only at exact source.
	if facts.ID == "" || !retainPaint {
		e.diagnostics = nil
		e.diagByLine = nil
		e.diagnosticProjectedID = ""
	}
	e.ClearHover()
	e.diagMu.Unlock()
	if e.buffer != nil {
		e.buffer.SetDiagnostics(facts)
	}
	e.RefreshDiagnostics()
}

// MatchesDiagnosticSource uses the canonical document clock, never PieceTable's
// local mutation counter. Pending/history/conflict projections cannot authorize
// diagnostics, even if their visible bytes equal the canonical source.
func (e *Editor) MatchesDiagnosticSource(facts insight.Diagnostics) bool {
	return facts.HasExactSource() && e.MatchesInsightSource(facts.Boundary.Source)
}

// CurrentInsightSource is a small metadata read. Unacknowledged text, pending
// history and conflicts cannot authorize a semantic request for canonical text.
func (e *Editor) CurrentInsightSource() (insight.Source, bool) {
	p := e.documentProjection
	if p == nil {
		return insight.Source{}, false
	}
	s := insight.Source{WorkspaceGeneration: p.snapshot.AnalysisGeneration,
		DocumentID: p.snapshot.ID, Path: p.snapshot.Path, Lifetime: p.snapshot.AnalysisLifetime,
		Revision: p.snapshot.Revision, Kind: "canonical"}
	return s, e.MatchesInsightSource(s)
}

// MatchesInsightSource shares one exact canonical-source gate across diagnostic
// paint and explicit read-only semantic results. It does not attest a provider.
func (e *Editor) MatchesInsightSource(s insight.Source) bool {
	p := e.documentProjection
	return e.open && p != nil && s.Kind == "canonical" &&
		s.WorkspaceGeneration != "" && s.WorkspaceGeneration == p.snapshot.AnalysisGeneration &&
		s.Lifetime != "" && s.Lifetime == p.snapshot.AnalysisLifetime &&
		s.DocumentID != "" && s.DocumentID == p.snapshot.ID && s.Path == e.filePath &&
		s.Path == p.snapshot.Path && s.Revision == p.snapshot.Revision &&
		len(p.pending) == 0 && p.inflight == nil && p.conflict == nil && !p.snapshot.Conflict &&
		!p.undoPending && !p.historySync && (len(p.historyQueue) == 0 || p.hold != nil && !p.hold.applied)
}

func (e *Editor) diagnosticsCurrent() bool {
	return !e.diagnosticsHidden && e.diagnosticProjectedID != "" &&
		e.diagnosticProjectedID == e.diagnosticFacts.ID &&
		e.diagnosticsRevision == e.Revision() && e.MatchesDiagnosticSource(e.diagnosticFacts)
}

// RefreshDiagnostics projects a cached future publication only after its exact
// source is acknowledged. It is O(1) when no eligible publication changed.
func (e *Editor) RefreshDiagnostics() {
	e.diagMu.Lock()
	defer e.diagMu.Unlock()
	if !e.MatchesDiagnosticSource(e.diagnosticFacts) || e.diagnosticProjectedID == e.diagnosticFacts.ID {
		return
	}
	diags := e.diagnosticFacts.Diagnostics

	// Convert LSP column offsets (UTF-16 code units from line start) to
	// visual column offsets (tab-expanded, grapheme-aware). Must make a
	// copy so we don't mutate the caller's slice (e.g. LSPManager cache).
	converted := make([]insight.LSPDiagnostic, len(diags))
	copy(converted, diags)
	e.diagnostics = nil
	for i, d := range converted {
		valid := d.EndLine > d.Line || d.EndLine == d.Line && d.EndCol >= d.Col
		rawLine, err := e.buf.Line(d.Line)
		if err == nil {
			converted[i].Col = UTF16ColToVisualCol(string(rawLine), d.Col, e.TabWidth())
			if _, err := lspEditOffset(string(rawLine), 0, d.Col); err != nil {
				valid = false
			}
		} else {
			valid = false
		}
		rawLine, err = e.buf.Line(d.EndLine)
		if err == nil {
			converted[i].EndCol = UTF16ColToVisualCol(string(rawLine), d.EndCol, e.TabWidth())
			if _, err := lspEditOffset(string(rawLine), 0, d.EndCol); err != nil {
				valid = false
			}
		} else {
			valid = false
		}
		if valid {
			e.diagnostics = append(e.diagnostics, converted[i])
		}
	}
	e.diagnosticsRevision = e.Revision()
	e.diagPaintBuffer, e.diagPaintRevision = e.buf, e.Revision()
	e.ClearHover()

	byLine := make(map[int][]diagSpan, len(converted))
	// Presentation is deliberately bounded even if a server publishes a range
	// across millions of lines. Retain complete endpoints for navigation/hover;
	// paint at most 256 rows per multiline range and 4096 extra rows per batch.
	multilineBudget := 4096
	for _, d := range converted {
		if d.EndLine > d.Line {
			if d.Line < 0 || d.Line >= e.LineCount() {
				continue
			}
			last := min(d.EndLine, e.LineCount()-1, d.Line+min(255, multilineBudget))
			for line := d.Line; line <= last; line++ {
				start, end := 0, e.lineVisualWidth(line)
				if line == d.Line {
					start = d.Col
				}
				if line == d.EndLine {
					end = d.EndCol
				}
				if end > start {
					byLine[line] = append(byLine[line], diagSpan{startCol: start, endCol: end, severity: d.Severity})
				}
			}
			multilineBudget -= last - d.Line
			continue
		}
		startCol := d.Col
		endCol := d.EndCol
		if endCol <= startCol {
			// LSP sometimes sends EndCol=0 for whole-line diagnostics.
			// Fall back to the visual width of the line.
			lw := e.lineVisualWidth(d.Line)
			if lw > startCol {
				endCol = lw
			} else {
				endCol = startCol + 1
			}
		}
		byLine[d.Line] = append(byLine[d.Line], diagSpan{
			startCol: startCol,
			endCol:   endCol,
			severity: d.Severity,
		})
	}
	e.diagByLine = byLine
	e.diagnosticProjectedID = e.diagnosticFacts.ID
}

func (e *Editor) DiagnosticCounts() (errors, warnings, hints int) {
	e.diagMu.RLock()
	defer e.diagMu.RUnlock()
	if !e.diagnosticsCurrent() {
		return
	}
	for _, d := range e.diagnosticFacts.Diagnostics {
		switch d.Severity {
		case DiagError:
			errors++
		case DiagWarning:
			warnings++
		default:
			hints++
		}
	}
	return
}

func (e *Editor) lineDiagnostics(lineIdx int) []diagSpan {
	e.diagMu.RLock()
	defer e.diagMu.RUnlock()
	if e.diagnosticsHidden || e.diagByLine == nil || e.diagPaintBuffer != e.buf || e.diagPaintRevision != e.Revision() {
		return nil
	}
	return e.diagByLine[lineIdx]
}

// DiagnosticsAt returns all LSPDiagnostics covering the given
// position. Public version of diagnosticsAt for use by external
// callers (e.g. the right-click context menu).
func (e *Editor) DiagnosticsAt(line, col int) []insight.LSPDiagnostic {
	return e.diagnosticsAt(line, col)
}

// Diagnostics returns a snapshot of every LSP diagnostic for the
// current file, sorted by line then column. Used by navigation
// features (F8/Shift+F8, status-bar "Goto first error") that need
// to walk the diagnostic list in order. The returned slice is a
// copy in visual editor coordinates, not UTF-16; modifying it does not affect
// the editor. Never feed it back to SetDiagnostics or a wire-navigation API.
func (e *Editor) Diagnostics() []insight.LSPDiagnostic {
	e.diagMu.RLock()
	defer e.diagMu.RUnlock()
	if !e.diagnosticsCurrent() {
		return nil
	}
	out := make([]insight.LSPDiagnostic, len(e.diagnostics))
	copy(out, e.diagnostics)
	return out
}

// SetSelection programmatically creates a selection from
// (startLine, startCol) to (endLine, endCol). Use this to highlight
// a diagnostic range after navigating to it (e.g. "Goto first
// error"). Coordinates are clamped to non-negative values; a
// backwards single-line range is normalized. Setting a selection is
// purely visual: it does not move the cursor.
func (e *Editor) SetSelection(startLine, startCol, endLine, endCol int) {
	e.clearSecondary()
	e.expansion = nil
	e.DismissGhostText()
	e.stopPointerSelection()
	if startLine < 0 {
		startLine = 0
	}
	if startCol < 0 {
		startCol = 0
	}
	if endLine < startLine {
		endLine = startLine
	}
	if endCol < 0 {
		endCol = 0
	}
	start := Position{Line: startLine, Col: startCol}
	end := Position{Line: endLine, Col: endCol}
	if end.Col < start.Col && end.Line == start.Line {
		// Normalize a backwards single-line range.
		start, end = end, start
	}
	e.selAnchor = start
	e.selEnd = end
	e.selecting = true
}

// NextError returns the first diagnostic in the current file with
// line strictly greater than fromLine (or with line == fromLine and
// col > fromCol). Returns nil if there is no such error. The
// returned diagnostic uses visual editor coordinates and is a pointer into the editor's diagnostic
// slice; do not retain across edits.
func (e *Editor) NextError(fromLine, fromCol int) *insight.LSPDiagnostic {
	e.diagMu.RLock()
	defer e.diagMu.RUnlock()
	if !e.diagnosticsCurrent() {
		return nil
	}
	for i := range e.diagnostics {
		d := &e.diagnostics[i]
		if d.Severity != DiagError {
			continue
		}
		if d.Line > fromLine || (d.Line == fromLine && d.Col > fromCol) {
			return d
		}
	}
	return nil
}

// PrevError returns the last diagnostic in the current file with
// line strictly less than fromLine (or with line == fromLine and
// col < fromCol). Returns nil if there is no such error.
func (e *Editor) PrevError(fromLine, fromCol int) *insight.LSPDiagnostic {
	e.diagMu.RLock()
	defer e.diagMu.RUnlock()
	if !e.diagnosticsCurrent() {
		return nil
	}
	for i := len(e.diagnostics) - 1; i >= 0; i-- {
		d := &e.diagnostics[i]
		if d.Severity != DiagError {
			continue
		}
		if d.Line < fromLine || (d.Line == fromLine && d.Col < fromCol) {
			return d
		}
	}
	return nil
}

// FirstError returns the first error diagnostic in the current
// file (sorted by line/col), or nil if there are none. Used by
// project-wide "Goto first error" when the file is already open.
func (e *Editor) FirstError() *insight.LSPDiagnostic {
	e.diagMu.RLock()
	defer e.diagMu.RUnlock()
	if !e.diagnosticsCurrent() {
		return nil
	}
	for i := range e.diagnostics {
		d := &e.diagnostics[i]
		if d.Severity == DiagError {
			return d
		}
	}
	return nil
}

// DeleteSelection removes the current selection (if any) and
// returns true if anything was deleted. The deletion is recorded as
// a single undo step and the cursor moves to the selection start.
func (e *Editor) DeleteSelection() bool {
	if e.readOnly || !e.HasSelection() {
		return false
	}
	if e.HasMultipleCarets() {
		if e.DeferDocumentEvent(tea.KeyPressMsg{Code: tea.KeyDelete}) {
			return false
		}
		return e.multipleReplace("") == nil
	}
	if e.DeferDocumentEdit(func() { e.DeleteSelection() }) {
		return false
	}
	e.beginUndoGroup()
	defer e.endUndoGroup()
	sLine, sCol, eLine, eCol := e.SelectionRange()
	start := Position{Line: sLine, Col: sCol}
	end := Position{Line: eLine, Col: eCol}
	cursorBefore := e.cursor
	e.deleteRecorded(start, end, cursorBefore)
	e.cursor = e.buf.snapPosition(start)
	e.invalidateEditorCaches()
	e.ClearSelection()
	e.notifyContentChanged()
	return true
}

// diagnosticsAt returns all LSPDiagnostics covering the given position.
func (e *Editor) diagnosticsAt(line, col int) []insight.LSPDiagnostic {
	e.diagMu.RLock()
	defer e.diagMu.RUnlock()
	if !e.diagnosticsCurrent() {
		return nil
	}
	var result []insight.LSPDiagnostic
	lineEnd := -1
	for _, d := range e.diagnostics {
		start, end, ok := e.diagnosticRangeOnLine(d, line, &lineEnd)
		if ok && col >= start && col < end {
			result = append(result, d)
		}
	}
	return result
}

// diagnosticRangeOnLine is the common hit-test interval for mouse and cursor
// inspection. lineEnd is shared across a scan to avoid repeated width work.
func (e *Editor) diagnosticRangeOnLine(d insight.LSPDiagnostic, line int, lineEnd *int) (int, int, bool) {
	if line < d.Line || line > max(d.Line, d.EndLine) {
		return 0, 0, false
	}
	lo, hi := d.Col, d.EndCol
	if line > d.Line {
		lo = 0
	}
	if line < d.EndLine || d.EndLine <= d.Line && hi <= d.Col {
		if *lineEnd < 0 {
			*lineEnd = e.lineVisualWidth(line)
		}
		if line < d.EndLine {
			hi = *lineEnd
		} else {
			hi = max(*lineEnd, d.Col+1)
		}
	}
	return lo, hi, hi > lo
}

// SetHover sets the hover diagnostic state for a tooltip popup.
func (e *Editor) SetHover(screenX, screenY, line, col int, severity int, msgs []string) {
	e.hoverScreenX = screenX
	e.hoverScreenY = screenY
	e.hoverLine = line
	e.hoverCol = col
	e.hoverSeverity = severity
	e.hoverMessages = msgs
	e.hoverRangeValid = false
}

// ClearHover clears the hover diagnostic state.
func (e *Editor) ClearHover() {
	e.hoverMessages = nil
	e.hoverSeverity = 0
	e.hoverRangeValid = false
}

// HoverState returns the current hover diagnostics state.
func (e *Editor) HoverState() HoverState {
	return HoverState{
		Messages: e.hoverMessages,
		Severity: e.hoverSeverity,
		Line:     e.hoverLine,
		Col:      e.hoverCol,
		ScreenX:  e.hoverScreenX,
		ScreenY:  e.hoverScreenY,
	}
}

// refreshMouseHover records the source text under the pointer and updates
// hover diagnostics for it.
func (e *Editor) refreshMouseHover(screenX, screenY int) {
	e.blameHoverRow = 0
	if screenX >= 0 && screenX < e.blameWidth() {
		e.pointerOK = false
		e.ClearHover()
		if _, ok := e.BlameAtPoint(screenX, screenY); ok {
			e.blameHoverRow = screenY + 1
		}
		return
	}
	e.pointer, e.pointerOK = e.pointerTargetAt(screenX, screenY)
	if e.inlineInsertionAt(screenX, screenY) {
		e.ClearHover()
		return
	}
	pos, ok := e.mouseToPosition(screenX, screenY)
	if !ok {
		e.ClearHover()
		return
	}
	// A diagnostic set is constant between adjacent range endpoints. Keep the
	// reader and its source anchor while the pointer stays in that interval.
	e.diagMu.RLock()
	if e.hoverRangeValid && e.hoverLine == pos.Line && pos.Col >= e.hoverRangeStart && pos.Col < e.hoverRangeEnd && e.diagnosticsCurrent() {
		if _, _, visible := e.PositionScreenPosition(Position{Line: e.hoverLine, Col: e.hoverCol}, 0, 0); visible {
			e.diagMu.RUnlock()
			return
		}
	}
	if !e.diagnosticsCurrent() {
		e.diagMu.RUnlock()
		e.ClearHover()
		return
	}
	start, end := 0, int(^uint(0)>>1)
	var msgs []string
	highestSev := 0
	lineEnd := -1
	for _, d := range e.diagnostics {
		lo, hi, ok := e.diagnosticRangeOnLine(d, pos.Line, &lineEnd)
		if !ok {
			continue
		}
		for _, boundary := range [...]int{lo, hi} {
			if boundary <= pos.Col {
				start = max(start, boundary)
			} else {
				end = min(end, boundary)
			}
		}
		if pos.Col >= lo && pos.Col < hi {
			msgs = append(msgs, d.Message)
			if d.Severity > highestSev {
				highestSev = d.Severity
			}
		}
	}
	e.diagMu.RUnlock()
	if len(msgs) == 0 {
		e.ClearHover()
		return
	}
	anchor := start
	// A range can begin offscreen after horizontal scrolling. Never invent an
	// offscreen popover position: use the first visible pointer in that case.
	if _, _, visible := e.PositionScreenPosition(Position{Line: pos.Line, Col: anchor}, 0, 0); !visible {
		anchor = pos.Col
	}
	e.SetHover(screenX, screenY, pos.Line, anchor, highestSev, msgs)
	e.hoverRangeStart, e.hoverRangeEnd, e.hoverRangeValid = start, end, true
}

// refreshCursorHover updates hover diagnostics for the keyboard cursor.
func (e *Editor) RefreshCursorHover(sidebarW, chatAreaTop int) {
	diags := e.diagnosticsAt(e.cursor.Line, e.cursor.Col)
	if len(diags) == 0 {
		e.ClearHover()
		return
	}
	msgs := make([]string, 0, len(diags))
	highestSev := 0
	for _, d := range diags {
		msgs = append(msgs, d.Message)
		if d.Severity > highestSev {
			highestSev = d.Severity
		}
	}
	screenX, screenY := e.CursorScreenPosition(sidebarW, chatAreaTop)
	e.SetHover(screenX, screenY, e.cursor.Line, e.cursor.Col, highestSev, msgs)
}

// CursorScreenPosition returns the approximate absolute screen cell of the cursor.
func (e *Editor) CursorScreenPosition(sidebarW, chatAreaTop int) (int, int) {
	row, col := e.viewPosition(e.cursor)
	return sidebarW + e.PadL + e.gutterWidth() + max(0, col), chatAreaTop + min(max(0, row), max(0, e.bodyHeight()-1))
}

// SetCursorPosition jumps the cursor to (line, col) clamping to the buffer's
// valid range. Use this from LSP navigations ("go to definition", "go to
// reference", "find symbol") so the cursor lands precisely where the server
// pointed.
func (e *Editor) SetCursorPosition(line, col int) {
	if e.buf != nil {
		before, revision := e.captureViewState(), e.Revision()
		defer e.recordCursorChange(before, revision)
	}
	e.wrapBefore = false
	e.expansion = nil
	e.DismissGhostText()
	e.BreakUndoGroup()
	e.clearGoal()
	lc := e.buf.LineCount()
	if lc <= 0 {
		e.cursor.Line = 0
		e.cursor.Col = 0
		return
	}
	if line < 0 {
		line = 0
	}
	if line >= lc {
		line = lc - 1
	}
	e.cursor.Line = line
	lineBytes, _ := e.buf.Line(line)
	maxCol := LineVisualWidth(string(lineBytes), e.TabWidth())
	if col < 0 {
		col = 0
	}
	if col > maxCol {
		col = maxCol
	}
	e.cursor = e.buf.snapPosition(Position{Line: line, Col: col})
	e.unfoldSource(e.cursor.Line, false)
	e.ClearSelection()
	e.landing = &SearchMatch{Start: e.cursor, End: Position{Line: line, Col: col + 1}}
	e.landingRevision = e.Revision()
	e.invalidateEditorCaches()
}

// ScrollToCursor adjusts the scroll offsets so the cursor is visible. After
// a SetCursorPosition this brings the line into view.
func (e *Editor) ScrollToCursor() {
	e.pendingReveal = true
	if e.viewW > 0 && e.viewH > 0 {
		e.revealJump()
	}
	e.invalidateEditorCaches()
}

// SetLandingRange marks a navigation target without creating an editable
// selection. The cue disappears on the next explicit input or document edit.
func (e *Editor) SetLandingRange(line, startCol, endCol int) {
	e.landing = &SearchMatch{Start: Position{Line: line, Col: startCol}, End: Position{Line: line, Col: max(startCol+1, endCol)}}
	e.landingRevision = e.Revision()
}

func (e *Editor) revealJump() {
	e.unfoldSource(e.cursor.Line, false)
	e.pendingReveal = false
	h := e.bodyHeight()
	row, col := e.visualPosition(e.cursor, e.wrapBefore)
	top := e.scrollRow()
	if row < top || row >= top+h {
		top = max(0, row-h/3)
	}
	e.setScrollRow(min(top, max(0, e.visualRowCount()-h)))
	if !e.wrapsRows() {
		w := max(1, e.viewW-e.gutterWidth()-e.scrollbarColWidth())
		if col < e.scrollX || col >= e.scrollX+w {
			e.scrollX = max(0, col-w/3)
		}
	}
	e.syncScrollChrome(h)
}
