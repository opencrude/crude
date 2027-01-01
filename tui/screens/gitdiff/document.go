package gitdiff

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/diffview"
	"crude/tui/surface"
	"crude/tui/ui"
)

// ActionFile carries a FileIntent from a header action or document key.
const ActionFile = "gitdiff.file"

const (
	actionExpandAll   = "gitdiff.expand-all"
	actionCollapseAll = "gitdiff.collapse-all"
)

// Op is a per-file intent; the owner decides how (and whether) to run it.
type Op string

const (
	OpStage   Op = "stage"
	OpUnstage Op = "unstage"
	OpDiscard Op = "discard"
	OpOpen    Op = "open"

	// OpExtract asks which change to take out of a reviewed commit.
	OpExtract     Op = "extract"
	OpStageHunk   Op = "stage-hunk"
	OpUnstageHunk Op = "unstage-hunk"
	OpDiscardHunk Op = "discard-hunk"

	// OpSelectionHint asks the shell to explain the required selection.
	OpSelectionHint Op = "selection-hint"
	// opSelectedLines is resolved to the reviewed range before leaving the document.
	opSelectedLines Op = "selected-lines"
)

// FileIntent identifies the exact prepared comparison an intent targets, so
// the owner can fail closed when the file changed after it was painted.
type FileIntent struct {
	Op         Op
	Key        string
	Change     gitrepo.Change
	Comparison gitrepo.Comparison
	Historical bool
	Commit     gitrepo.CommitSummary
	Changes    []gitrepo.HunkRange
	Line       int // one-based new-side line for OpOpen; zero = first change
	// Hunk is the displayed hunk a *Hunk op targets, in comparison lines.
	Hunk          gitrepo.HunkRange
	SelectedLines bool
}

// Presentation selects one stream of lines or aligned old/new columns.
type Presentation string

const (
	Unified Presentation = "unified"
	Split   Presentation = "split"
)

// splitMinWidth is the narrowest document that still shows two columns.
const splitMinWidth = 88

type rowKind uint8

const (
	rowHeader rowKind = iota
	rowHunk
	rowLine
	rowGap
	rowNote
	rowSpacer
)

type row struct {
	kind     rowKind
	file     int
	block    int // hunk: block index; gap: block it precedes (len = trailing)
	old, new int
	lk       lineKind
	count    int
	inGap    bool // an expanded unchanged line between hunks
	lone     bool // a change with lines on one side only
	// sub is the screen row inside this row: the part of a wrapped line, or
	// the line of a touch target.
	sub int
	// from and to are the source columns that a part of a wrapped line
	// shows (columnsOf); both are 0 on a line of one row.
	from, to int
}

type headerAction struct {
	op    Op
	label string
	x, w  int
}

// Document is the scrollable multi-file comparison.
type Document struct {
	ui.Base
	tokens       *ui.TokenSet
	ink          diffview.SyntaxInk
	files        []File
	fileRevision uint64
	rows         rowIndex
	headerRows   []int // file index → row of its header
	hunkRows     []int // the first row of every hunk on show
	ownTitle     bool  // the owner shows the name and the actions of a lone file
	titleNote    string
	ownFolds     bool // the owner shows Expand all and Collapse all
	headerCols   headerColumns
	fileCursor   int // explicitly selected file while the viewport stays put
	cursorOffset int
	scroll       *ui.ScrollModel
	scrollbar    *ui.ScrollbarControl
	folds        *ui.ActionBar
	divider      *ui.SplitDivider
	oldPane      ui.Rect
	newPane      ui.Rect
	across       *ui.ScrollModel // columns that the shown lines are panned by
	acrossBar    *ui.ScrollbarControl
	maxWidth     int // the widest line on show (openWidth)
	preferred    Presentation
	presented    Presentation
	readOnly     bool
	reviewOnly   bool             // no file actions at all (SetReviewOnly)
	surface      ui.SemanticColor // what the document sits on
	fileFolds    map[string]bool  // explicit choices; absent uses the document default
	expanded     map[string]bool
	whole        bool // a lone file shows its unchanged lines too (SetWhole)
	atChange     bool // the next layout starts a whole file at its first change
	flowingRows  bool // rows built without separate hunk controls
	empty        string
	numberW      int
	touch        bool // laid out for a finger (Layout)
	// phone wraps long lines at wrapW columns and gives file, hunk and gap
	// rows the height of a touch target.
	phone         bool
	wrapW         int
	hoverRow      int
	hoverX        int
	hovered       bool
	lastClickRow  int
	lastClickAt   time.Time
	body          ui.Rect
	selection     selection
	search        diffview.SearchProjection
	geometryState string
	bands         bandPaint
}

// New creates an empty document.
func New(id ui.ComponentID, tokens *ui.TokenSet) *Document {
	document := &Document{
		Base: ui.NewBase(id), tokens: tokens, scroll: ui.NewScrollModel(),
		preferred: Unified, presented: Unified, surface: ui.ColorBg,
		fileFolds: make(map[string]bool), expanded: make(map[string]bool),
		empty: "No changes", hoverRow: -1, lastClickRow: -1, fileCursor: -1,
	}
	document.scrollbar = ui.NewScrollbarControl(ui.NewID(id, "scrollbar"), document.scroll, tokens)
	document.scrollbar.SetSurfaceBackground(ui.ColorBg)
	document.scrollbar.SetPointerTargetSize(ui.ScrollbarWidth) // the lines and buttons beside it take their own presses
	document.across = ui.NewScrollModel()
	document.acrossBar = ui.NewScrollbarControl(ui.NewID(id, "scrollbar-across"), document.across, tokens)
	document.acrossBar.SetDirection(ui.Horizontal)
	document.acrossBar.SetSurfaceBackground(ui.ColorBg)
	document.acrossBar.SetPointerTargetSize(ui.ScrollbarWidth)
	document.folds = ui.NewActionBar(ui.NewID(id, "folds"), tokens,
		ui.ActionBarButton{Label: "Expand all", Action: actionExpandAll, Variant: ui.VariantSecondary, Enabled: true},
		ui.ActionBarButton{Label: "Collapse all", Action: actionCollapseAll, Variant: ui.VariantSecondary, Enabled: true})
	document.folds.SetSurfaceBackground(ui.ColorBg)
	document.folds.SetBubbleTab(true)
	document.folds.SetWrap(true)
	split := ui.NewSplitModel(ui.Horizontal)
	split.SetDefaultSize(func(w int) int { return (w - 1) / 2 })
	document.divider = ui.NewSplitDivider(ui.NewID(id, "divider"), split)
	document.divider.SetTokens(tokens)
	document.divider.SetVisibleAt(document.splitLineAt)
	document.divider.SetPaintedAt(document.splitLinePaints)
	document.divider.SetWheelTarget(id)
	return document
}

func (document *Document) SetTokens(tokens *ui.TokenSet) {
	document.tokens = tokens
	document.scrollbar.SetTokens(tokens)
	document.acrossBar.SetTokens(tokens)
	document.folds.SetTokens(tokens)
	document.divider.SetTokens(tokens)
}

// SetReadOnly hides stage/unstage/discard (history and commit evidence).
func (document *Document) SetReadOnly(readOnly bool) { document.readOnly = readOnly }

// SetReviewOnly shows changes that a dialog asks about, on the surface of that
// dialog: they have no action of their own, not even Open.
func (document *Document) SetReviewOnly(surface ui.SemanticColor) {
	document.readOnly, document.reviewOnly, document.surface = true, true, surface
	document.scrollbar.SetSurfaceBackground(surface)
	document.acrossBar.SetSurfaceBackground(surface)
	document.folds.SetSurfaceBackground(surface)
	document.divider.SetSurfaceBackground(surface)
}

// SetOwnerChrome says that the owner paints what stands above the lines: the
// title and the actions of a lone file (PaintTitle, FileActions) and the fold
// actions of several. The document then shows changed lines only.
func (document *Document) SetOwnerChrome(title, folds bool) {
	if document.ownTitle != title {
		document.ownTitle = title
		document.rebuildInPlace()
	}
	document.ownFolds = folds
}

// untitled reports a lone file whose header the owner shows.
func (document *Document) untitled() bool {
	return document.ownTitle && !document.phone && len(document.files) == 1
}

// SetEmptyText is shown when there are no files.
func (document *Document) SetEmptyText(text string) { document.empty = text }

// Files returns the prepared files in display order.
func (document *Document) Files() []File { return document.files }

// FileRevision changes with the retained comparison set, not scrolling or folding.
func (document *Document) FileRevision() uint64 { return document.fileRevision }

// SetFiles installs a new prepared set. Collapse/expand state and the reading
// position survive when the same file is still present.
func (document *Document) SetFiles(files []File) {
	if sameFiles(document.files, files) {
		// A re-read that found identical comparisons keeps the reading
		// position, selection and find state untouched.
		document.files = files
		state, width := document.sourceGeometryStatus(), document.openWidth()
		if width != document.maxWidth || state != document.geometryState {
			document.geometryState, document.maxWidth = state, width
			document.rebuildMatches()
		}
		return
	}
	document.fileRevision++
	anchorKey, anchorDelta := "", 0
	if current := document.currentFileIndex(); current >= 0 {
		anchorKey = document.files[current].Key
		anchorDelta = document.scroll.Offset() - document.headerRows[current]
	}
	// Scope explicit choices to the retained files. Reusing the reader for a
	// different history point (SetFiles(nil)) must not reuse its old folds.
	if len(document.fileFolds) > 0 {
		folds := make(map[string]bool, min(len(files), len(document.fileFolds)))
		for _, file := range files {
			if collapsed, ok := document.fileFolds[file.Key]; ok {
				folds[file.Key] = collapsed
			}
		}
		document.fileFolds = folds
	}
	if anchorKey == "" || len(files) == 0 {
		clear(document.expanded)
	}
	document.files = files
	document.fileCursor = -1
	document.geometryState = document.sourceGeometryStatus()
	document.numberW = 3
	for index := range files {
		document.numberW = max(document.numberW, len(fmt.Sprint(files[index].lastNumber())))
	}
	document.rebuild()
	if anchorKey != "" {
		for index := range document.files {
			if document.files[index].Key == anchorKey {
				if document.fileCollapsed(index) {
					anchorDelta = 0
				}
				document.scroll.ScrollTo(document.headerRows[index] + anchorDelta)
				document.rememberFile(index)
				return
			}
		}
	}
	document.showFirstChange()
}

func (document *Document) SourceGeometry() []diffview.SourceLines {
	sources := make([]diffview.SourceLines, 0, 2*len(document.files))
	for _, file := range document.files {
		sources = append(sources, file.beforeSource, file.afterSource)
	}
	return sources
}

func (document *Document) InvalidateWidthProfile() {
	document.geometryState = document.sourceGeometryStatus()
	document.maxWidth = document.openWidth()
	document.rebuildMatches()
}

// openWidth is the width of the widest line on show. A long line inside a
// folded file or gap does not count: panning to it would show empty rows.
// It reads measured widths only, and skips a file that cannot widen the range.
func (document *Document) openWidth() int {
	width := 0
	for index := range document.files {
		file := &document.files[index]
		if file.Note != "" || document.fileCollapsed(index) || max(file.beforeSource.Width(), file.afterSource.Width()) <= width {
			continue
		}
		// The prepared geometry already knows the widest column. Only folded
		// views have to exclude hidden lines from the horizontal scroll range.
		if document.showsWhole() {
			return max(file.beforeSource.Width(), file.afterSource.Width())
		}
		widen := func(source diffview.SourceLines, from, to int) {
			for number := from + 1; number <= to; number++ {
				width = max(width, source.LineWidth(number))
			}
		}
		shown := 0 // the end of the block before the gap
		for gap := range len(file.blocks) + 1 {
			next := len(file.after)
			if gap < len(file.blocks) {
				b := &file.blocks[gap]
				next = b.newStart
				widen(file.beforeSource, b.oldStart, b.oldEnd)
				widen(file.afterSource, b.newStart, b.newEnd)
			}
			if document.gapOpen(index, gap) {
				widen(file.afterSource, shown, next)
			}
			if gap < len(file.blocks) {
				shown = file.blocks[gap].newEnd
			}
		}
	}
	return width
}

// OpenRows is the height of the document with every file open.
func (document *Document) OpenRows() int {
	rows := 0
	if len(document.files) > 1 {
		rows = 1 + len(document.files) - 1 // the fold buttons and the blank rows
	}
	for index := range document.files {
		file := &document.files[index]
		rows++
		if file.Note != "" {
			rows++
			continue
		}
		end := 0
		for _, b := range file.blocks {
			rows += 1 + len(b.lines) // the row above names the hidden lines
			end = b.oldEnd
		}
		if document.wholeText(index) {
			rows--
		}
		if len(file.before) > end {
			rows++
		}
	}
	return rows
}

func (document *Document) BeginGeometryReflow() {
	document.geometryState = "Calibrating comparison geometry…"
	document.clearSelection()
	document.search.Suspend()
}

func (document *Document) sourceGeometryStatus() string {
	for _, file := range document.files {
		if status := file.beforeSource.GeometryStatus(); status != "" {
			return status
		}
		if status := file.afterSource.GeometryStatus(); status != "" {
			return status
		}
	}
	return ""
}

// sameFiles compares identities, not bytes: a fingerprint binds a
// comparison's exact bytes, modes and objects, and a progressive load
// republishes thousands of files many times.
func sameFiles(a, b []File) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	for index := range a {
		x, y := &a[index], &b[index]
		if x.Reading != y.Reading || x.Key != y.Key || x.Note != y.Note || x.pending != y.pending || x.Change.Revision != y.Change.Revision ||
			x.Comparison.Fingerprint != y.Comparison.Fingerprint || len(x.blocks) != len(y.blocks) ||
			len(x.Comparison.Before) != len(y.Comparison.Before) || len(x.Comparison.After) != len(y.Comparison.After) ||
			x.Comparison.Fingerprint == "" && (!bytes.Equal(x.Comparison.Before, y.Comparison.Before) || !bytes.Equal(x.Comparison.After, y.Comparison.After)) {
			return false
		}
	}
	return true
}

// SyntaxJobs queues lexing for the files in view and one screen either side,
// at most limit files. Hidden or empty documents queue nothing.
func (document *Document) SyntaxJobs(limit int) []SyntaxJob {
	if document.Bounds().Empty() || len(document.files) == 0 || limit <= 0 {
		return nil
	}
	first, last := document.VisibleFileRange(document.scroll.Viewport())
	var jobs []SyntaxJob
	for index := first; index <= last && len(jobs) < limit; index++ {
		file := &document.files[index]
		if !file.needsSyntax() || document.fileCollapsed(index) {
			continue
		}
		file.syntax.queued = true
		jobs = append(jobs, SyntaxJob{slot: file.syntax, path: file.Comparison.Path, comparison: file.Comparison})
	}
	return jobs
}

// VisibleFileRange is the first and last file index whose rows intersect the
// viewport widened by margin rows on each side. An empty document reports
// first > last.
func (document *Document) VisibleFileRange(margin int) (first, last int) {
	if len(document.headerRows) == 0 {
		return 0, -1
	}
	top := max(0, document.scroll.Offset()-margin)
	bottom := document.scroll.Offset() + document.scroll.Viewport() + margin
	first = max(0, sort.SearchInts(document.headerRows, top+1)-1)
	last = max(first, sort.SearchInts(document.headerRows, bottom)-1)
	return first, min(last, len(document.files)-1)
}

// AppendVisibleKeys appends the keys of the files VisibleFileRange reports.
// A hidden document appends nothing.
func (document *Document) AppendVisibleKeys(keys []string, margin int) []string {
	if document.Bounds().Empty() {
		return keys
	}
	first, last := document.VisibleFileRange(margin)
	for index := first; index <= last; index++ {
		keys = append(keys, document.files[index].Key)
	}
	return keys
}

func (document *Document) SetPresentation(presentation Presentation) {
	if presentation == Unified || presentation == Split {
		document.preferred = presentation
		document.rebuild()
	}
}

// Presentation is the requested one; Presented is what fits the width.
func (document *Document) Presentation() Presentation { return document.preferred }
func (document *Document) Presented() Presentation    { return document.presented }

// Stats totals the prepared set.
func (document *Document) Stats() (files, added, removed int) {
	for index := range document.files {
		added += document.files[index].Added
		removed += document.files[index].Removed
	}
	return len(document.files), added, removed
}

// AllCollapsed reports whether every file shows only its header.
func (document *Document) AllCollapsed() bool {
	for index := range document.files {
		if !document.fileCollapsed(index) {
			return false
		}
	}
	return len(document.files) > 0
}

func (document *Document) fileCollapsed(index int) bool {
	if document.untitled() {
		return false
	}
	if collapsed, ok := document.fileFolds[document.files[index].Key]; ok {
		return collapsed
	}
	// A comparison requested for one file remains a direct preview.
	return len(document.files) > 1
}

// SetAllCollapsed folds or unfolds every file.
func (document *Document) SetAllCollapsed(collapsed bool) {
	current := document.currentFileIndex()
	changed := false
	for index := range document.files {
		changed = changed || document.fileCollapsed(index) != collapsed
		document.fileFolds[document.files[index].Key] = collapsed
	}
	if !changed {
		return
	}
	document.clearSelection()
	document.rebuild()
	if current >= 0 {
		document.scroll.ScrollTo(document.headerRows[current])
		document.rememberFile(current)
	}
}

// FoldBarID identifies the mounted group actions, or is empty when not shown.
func (document *Document) FoldBarID() ui.ComponentID {
	if document.folds.Bounds().Empty() {
		return ""
	}
	return document.folds.ID()
}

// HandleAction applies bulk folding inside the shared document.
func (document *Document) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case actionExpandAll, actionCollapseAll:
		document.SetAllCollapsed(action.ID == actionCollapseAll)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	default:
		return ui.EventResult{}
	}
}

// RevealFile scrolls the file's header to the top.
func (document *Document) RevealFile(key string) bool {
	for index := range document.files {
		if document.files[index].Key == key {
			if document.showsWhole() {
				document.showFirstChange()
				return true
			}
			document.scroll.ScrollTo(document.headerRows[index])
			document.rememberFile(index)
			return true
		}
	}
	return false
}

// OpenFile unfolds the file and scrolls to it.
func (document *Document) OpenFile(key string) bool {
	for index := range document.files {
		if document.files[index].Key == key && document.fileCollapsed(index) {
			document.toggleFile(index)
		}
	}
	return document.RevealFile(key)
}

// CurrentFile is the file owning the top visible row (the sticky header).
func (document *Document) CurrentFile() (File, bool) {
	index := document.currentFileIndex()
	if index < 0 {
		return File{}, false
	}
	return document.files[index], true
}

func (document *Document) currentFileIndex() int {
	if document.rows.Len() == 0 || len(document.files) == 0 {
		return -1
	}
	offset := min(document.scroll.Offset(), document.rows.Len()-1)
	if document.fileCursor >= 0 && document.cursorOffset == offset {
		return document.fileCursor
	}
	return document.rows.At(offset).file
}

func (document *Document) rememberFile(index int) {
	document.fileCursor, document.cursorOffset = index, document.scroll.Offset()
}

// NavigateFile moves the next/previous file header to the top.
func (document *Document) NavigateFile(direction int) bool {
	if len(document.files) == 0 {
		return false
	}
	current := max(0, document.currentFileIndex())
	offset := document.scroll.Offset()
	target := current + direction
	if direction < 0 && offset > document.headerRows[current] {
		target = current
	}
	target = max(0, min(len(document.files)-1, target))
	document.scroll.ScrollTo(document.headerRows[target])
	document.rememberFile(target)
	return true
}

// NavigateHunk moves the next/previous hunk just below the sticky header.
func (document *Document) NavigateHunk(direction int) bool {
	pinned := document.controlRows()
	if document.untitled() {
		pinned = document.anchorRow()
	}
	offset := document.scroll.Offset() + pinned
	next := sort.SearchInts(document.hunkRows, offset+1)
	if direction < 0 {
		next = sort.SearchInts(document.hunkRows, offset) - 1
	}
	if next < 0 || next >= len(document.hunkRows) {
		return false
	}
	document.scroll.ScrollTo(max(0, document.hunkRows[next]-pinned))
	return true
}

// Hunks is the number of changes in the open files.
func (document *Document) Hunks() int { return len(document.hunkRows) }

// expandGap shows the unchanged lines that a row hides.
func (document *Document) expandGap(r row) {
	document.expanded[document.gapKey(r.file, r.block)] = true
	document.rebuild()
}

// SetWhole shows a lone file with every line, as an editor does, or only the
// lines around its changes. Several files and a phone always have the changes.
func (document *Document) SetWhole(whole bool) {
	if document.whole == whole {
		return
	}
	document.whole = whole
	clear(document.expanded)
	document.maxWidth = document.openWidth()
	document.rebuild()
	document.showFirstChange()
}

// Whole reports the choice of SetWhole.
func (document *Document) Whole() bool { return document.whole }

func (document *Document) showsWhole() bool {
	return document.whole && !document.phone && len(document.files) == 1
}

// HasUnchanged reports a lone file with lines that only the whole file shows.
func (document *Document) HasUnchanged() bool {
	if document.phone || len(document.files) != 1 || len(document.files[0].blocks) == 0 {
		return false
	}
	file := &document.files[0]
	shown := 0
	for i := range file.blocks {
		shown += file.blocks[i].newEnd - file.blocks[i].newStart
	}
	return shown < len(file.after)
}

func (document *Document) gapOpen(file, gap int) bool {
	return document.showsWhole() || len(document.expanded) > 0 && document.expanded[document.gapKey(file, gap)]
}

// flowing reports a whole file without a row above each change. The check boxes
// and the menu of a change have the actions of that row. Plain text has no
// boxes, so a file that can still change keeps the rows there.
func (document *Document) flowing() bool {
	return document.showsWhole() && (document.readOnly || document.checks())
}

// showFirstChange starts a whole file at its first change. The place waits for
// the layout, which knows the height of the view.
func (document *Document) showFirstChange() {
	document.scroll.ScrollTo(0)
	document.atChange = document.whole
}

func (document *Document) gapKey(file, gap int) string {
	return fmt.Sprintf("%s#%d", document.files[file].Key, gap)
}

// rebuild derives the flat row index from files, fold state and presentation.
func (document *Document) rebuild() {
	document.wrapW = document.wrapWidth()
	document.flowingRows = document.flowing()
	document.rows.reset()
	document.headerRows, document.hunkRows = document.headerRows[:0], document.hunkRows[:0]
	document.maxWidth = document.openWidth()
	document.measureHeaders()
	split := document.presented == Split
	for fileIndex := range document.files {
		file := &document.files[fileIndex]
		if fileIndex > 0 && !document.fileCollapsed(fileIndex-1) {
			document.rows.single(row{kind: rowSpacer, file: fileIndex - 1})
		}
		document.headerRows = append(document.headerRows, document.rows.Len())
		if !document.untitled() {
			document.control(row{kind: rowHeader, file: fileIndex})
		}
		if document.fileCollapsed(fileIndex) {
			continue
		}
		if file.Note != "" {
			document.rows.single(row{kind: rowNote, file: fileIndex})
			continue
		}
		oldCursor, newCursor := 0, 0
		for blockIndex, b := range file.blocks {
			hidden := document.appendGap(fileIndex, blockIndex, oldCursor, newCursor, b.oldStart)
			document.hunkRows = append(document.hunkRows, document.rows.Len())
			if hidden > 0 || !document.wholeText(fileIndex) && !document.flowing() {
				document.control(row{kind: rowHunk, file: fileIndex, block: blockIndex, count: hidden})
			}
			if split {
				document.rows.add(rowSpan{count: len(b.pairs), oldFrom: b.oldStart, newFrom: b.newStart, base: row{kind: rowLine, file: fileIndex, block: blockIndex}, pairs: b.pairs})
			} else {
				span := rowSpan{count: len(b.lines), base: row{kind: rowLine, file: fileIndex, block: blockIndex}, lines: b.lines}
				document.rows.add(document.wrap(span, func(i int) (diffview.SourceLines, int) {
					if l := b.lines[i]; l.kind == lineDeleted {
						return file.beforeSource, l.old
					}
					return file.afterSource, b.lines[i].new
				}))
			}
			oldCursor, newCursor = b.oldEnd, b.newEnd
		}
		if len(file.blocks) > 0 {
			document.appendGap(fileIndex, len(file.blocks), oldCursor, newCursor, len(file.before))
		}
	}
	document.scroll.SetContent(document.rows.Len())
	document.scroll.Clamp()
	if !document.selection.dragging {
		document.clearSelection()
	}
	document.rebuildMatches()
}

// wholeText reports a file whose only hunk shows every line, such as a new
// file: a row that names the hunk would repeat the file.
func (document *Document) wholeText(fileIndex int) bool {
	file := &document.files[fileIndex]
	if document.phone || len(file.blocks) != 1 {
		return false
	}
	b := &file.blocks[0]
	return b.oldBase+b.newBase+b.oldStart+b.newStart == 0 && b.oldEnd == len(file.before) && b.newEnd == len(file.after)
}

// appendGap adds the unchanged lines before a hunk or after the last one. It
// returns the number of lines that the row of the hunk has to name: a phone
// and the end of a file have a row for the gap itself.
func (document *Document) appendGap(fileIndex, gap, oldFrom, newFrom, oldTo int) int {
	count := oldTo - oldFrom
	if count <= 0 {
		return 0
	}
	file := &document.files[fileIndex]
	if !document.gapOpen(fileIndex, gap) {
		if !document.phone && gap < len(file.blocks) {
			return count
		}
		document.control(row{kind: rowGap, file: fileIndex, block: gap, count: count})
		return 0
	}
	span := rowSpan{count: min(count, max(0, len(file.after)-newFrom)), base: row{kind: rowLine, file: fileIndex, block: gap, old: oldFrom + 1, new: newFrom + 1, lk: lineContext, inGap: true}, gap: true, oldFrom: oldFrom, newFrom: newFrom}
	document.rows.add(document.wrap(span, func(i int) (diffview.SourceLines, int) { return file.afterSource, newFrom + 1 + i }))
	return 0
}

// control adds a row that takes a press: one touch target tall on a phone.
func (document *Document) control(value row) {
	document.rows.add(rowSpan{count: document.controlRows(), base: value, tall: true})
}

// controlRows is the height of a file header, a hunk header and a gap.
func (document *Document) controlRows() int {
	if document.phone {
		return ui.PhoneTargetRows
	}
	return 1
}

// wrapWidth is the columns of one part of a wrapped line, or 0 when long
// lines pan instead. The text ends on the right phone margin.
func (document *Document) wrapWidth() int {
	if !document.phone || document.presented == Split || document.Bounds().W <= 0 {
		return 0
	}
	return max(8, document.Bounds().W-document.unifiedGutter()-ui.PhoneMargin)
}

// wrap breaks the long lines of a span into screen rows.
func (document *Document) wrap(span rowSpan, source func(int) (diffview.SourceLines, int)) rowSpan {
	if document.wrapW <= 0 || span.count == 0 {
		return span
	}
	ends, columns := make([]int32, span.count), make([]int32, 0, span.count)
	for i := range ends {
		lines, number := source(i)
		columns = lines.WrapColumns(columns, number, document.wrapW)
		ends[i] = int32(len(columns))
	}
	if len(columns) > span.count {
		span.count, span.ends, span.columns = len(columns), ends, columns
	}
	return span
}

// columnsOf is the source columns that the screen row r shows in width
// cells: from the first up to, but not with, the second.
func (document *Document) columnsOf(r row, width int) (from, to int) {
	if document.wrapW <= 0 {
		return document.across.Offset(), document.across.Offset() + width
	}
	if r.to > 0 {
		return r.from, min(r.to, r.from+width)
	}
	return 0, width
}

func (document *Document) Children() []ui.Component {
	var children []ui.Component
	if !document.folds.Bounds().Empty() {
		children = append(children, document.folds)
	}
	if !document.divider.Bounds().Empty() {
		children = append(children, document.divider)
	}
	if !document.scrollbar.Bounds().Empty() {
		children = append(children, document.scrollbar)
	}
	if !document.acrossBar.Bounds().Empty() {
		children = append(children, document.acrossBar)
	}
	return children
}

func (document *Document) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

func (document *Document) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	document.SetBounds(bounds)
	document.touch = ctx.Touch
	presented := Unified
	if document.preferred == Split && bounds.W >= splitMinWidth && !ctx.Phone() && !document.Reading() {
		presented = Split
	}
	if presented != document.presented || ctx.Phone() != document.phone {
		document.presented, document.phone = presented, ctx.Phone()
		document.rebuildInPlace()
	} else if document.wrapW != document.wrapWidth() || document.flowingRows != document.flowing() {
		document.rebuildInPlace() // wrapping or the available change controls changed
	}
	top := 0
	folds := ui.Rect{}
	if len(document.files) > 1 && !document.ownFolds && bounds.H >= 2 && bounds.W >= 12 && document.geometryState == "" && !document.phone {
		top = min(bounds.H-1, document.folds.PreferredHeightAtWidth(document.actionEnd()))
		folds = ui.Rect{W: document.actionEnd(), H: top}
	}
	document.folds.Layout(ctx, folds)
	height := bounds.H - top
	// Long lines pan under a bar on the last row, on the columns of the text.
	// The width leaves out the column of a vertical bar, needed or not, so
	// that one bar never brings and removes the other.
	if document.presented == Split {
		minimum := splitTextLead + document.splitGutter() + 16
		document.divider.Model().SetMinSizes(minimum, minimum)
		document.oldPane, _, document.newPane = document.divider.Model().ResolveRects(ui.Rect{W: max(0, bounds.W-ui.ScrollbarWidth), H: height})
		document.partSides()
	}
	acrossH, gutter := 0, document.textLead()
	if height >= minAcrossRows && document.wrapWidth() == 0 && document.maxWidth > document.textWidth(bounds.W-ui.ScrollbarWidth) {
		acrossH = 1
	}
	document.acrossBar.Layout(ctx, ui.Rect{X: gutter, Y: bounds.H - acrossH, W: max(0, bounds.W-ui.ScrollbarWidth-gutter), H: acrossH})
	height -= acrossH
	document.scroll.SetViewport(height)
	document.scroll.SetContent(document.rows.Len())
	barW := 0
	if document.scrollbar.NeededForViewport(height) {
		barW = min(ui.ScrollbarWidth, bounds.W)
	}
	document.body = ui.Rect{Y: top, W: max(0, bounds.W-barW), H: height}
	if document.phone {
		document.body.W = bounds.W // the thumb lies over the margin
	}
	document.scrollbar.Layout(ctx, ui.Rect{X: bounds.W - barW, Y: top, W: barW, H: height})
	if document.presented == Split {
		document.oldPane, document.newPane = document.divider.LayoutSplit(ctx, document.body)
	} else {
		document.divider.Layout(ctx, ui.Rect{})
	}
	document.partSides()
	if document.atChange && height > 0 {
		document.atChange = false
		if document.showsWhole() && len(document.hunkRows) > 0 {
			document.scroll.ScrollTo(max(0, document.hunkRows[0]-document.anchorRow()))
		}
	}
	document.syncAcross()
}

// minAcrossRows is the least height that still gives a row to the bar.
const minAcrossRows = 4

// textWidth is the room for the text of a line in a body of width columns: the
// narrower side of a split comparison.
func (document *Document) textWidth(width int) int {
	if document.presented == Split {
		return min(document.sourceRect(sideOld).W, document.sourceRect(sideNew).W)
	}
	return max(0, width-document.unifiedGutter())
}

// actionEnd is the column where the buttons of a row end. A blank column
// keeps them clear of the scrollbar, and they stay there without one.
func (document *Document) actionEnd() int {
	return max(0, document.Bounds().W-ui.ScrollbarWidth-1)
}

// rebuildInPlace rebuilds the rows for another shape of the document and keeps
// the line at the top of the view there.
func (document *Document) rebuildInPlace() {
	offset := document.scroll.Offset()
	if offset <= 0 || offset >= document.rows.Len() {
		document.rebuild()
		return
	}
	top := document.rows.At(offset)
	document.rebuild()
	if top.file >= len(document.headerRows) {
		return
	}
	document.scroll.ScrollTo(document.rows.locate(top, document.headerRows[top.file]))
}

// sourceRect is the painted and hit-tested text area, excluding line numbers.
func (document *Document) sourceRect(side int) ui.Rect {
	pane, gutter := document.body, document.unifiedGutter()
	switch side {
	case sideOld:
		pane = document.oldPane
		pane.X += splitTextLead
		pane.W = max(0, pane.W-splitTextLead-document.splitGutter())
		return pane
	case sideNew:
		pane, gutter = document.newPane, document.splitGutter()
	}
	pane.X += min(gutter, pane.W)
	pane.W = max(0, pane.W-gutter)
	return pane
}

func (document *Document) splitLineAt(y int) bool {
	if document.geometryState != "" {
		return false
	}
	if document.flowsSides() {
		return true // the check boxes stand beside this column
	}
	row, sticky := document.rowAt(document.body.Y + y)
	if sticky || row < 0 || document.rows.At(row).kind != rowLine {
		return false
	}
	_, box := document.changeBox(row)
	return !box // a press on a check box is for the document
}

// splitLinePaints leaves a changed row to the fill that runs through it.
func (document *Document) splitLinePaints(y int) bool {
	if document.flowsSides() {
		// Leave the full envelope of each crossing intact. In the clear
		// stretches the ordinary divider shows where to drag.
		paths := document.bands.visible
		i := sort.Search(len(paths), func(i int) bool { return max(paths[i].old1, paths[i].new1) > y })
		return i == len(paths) || y < min(paths[i].old0, paths[i].new0)
	}
	return document.splitLineAt(y) && document.rows.At(document.scroll.Offset()+y).lk == lineContext
}

// unifiedGutter is the line-number gutter of a unified diff: the old and new
// numbers and the mark. A finger's narrow screen gets one number, the line's
// own (old for a deleted line), so the text keeps the width.
func (document *Document) unifiedGutter() int {
	if document.Reading() {
		return document.numberW + 2
	}
	if document.touch {
		return document.numberW + 3
	}
	return 2*document.numberW + 5 + document.boxLead()
}

// Reading reports that the document shows one version of one file.
func (document *Document) Reading() bool {
	return len(document.files) == 1 && document.files[0].Reading
}

// boxLead is the room of the check boxes before the numbers of a unified diff.
func (document *Document) boxLead() int {
	if document.checks() {
		return ui.CheckboxWidth(document.tokens)
	}
	return 0
}

// splitGutter is a number and its mark, with a blank column around each.
// Sides that flow apart say with their color what a mark would repeat.
func (document *Document) splitGutter() int {
	if document.flowsSides() && document.tokens.Chips() {
		// The join already pads both numbers on the inside. Keep one
		// space between the numbers and the source on the outside.
		return document.numberW + 1
	}
	return document.numberW + 4
}

// stickyFile is the file whose header pins to the first row, or -1.
func (document *Document) stickyFile() int {
	offset := document.scroll.Offset()
	if offset >= document.rows.Len() || document.body.H < 3*document.controlRows() || document.untitled() {
		return -1
	}
	r := document.rows.At(offset)
	if r.kind == rowHeader && r.sub == 0 || r.kind == rowSpacer {
		return -1
	}
	return r.file
}

// rowAt maps a local y to a row index; sticky reports the pinned header.
func (document *Document) rowAt(localY int) (index int, sticky bool) {
	localY -= document.body.Y
	if localY < 0 || localY >= document.body.H {
		return -1, false
	}
	if localY < document.controlRows() {
		if file := document.stickyFile(); file >= 0 {
			return document.headerRows[file] + localY, true
		}
	}
	index = document.scroll.Offset() + localY
	if index >= document.rows.Len() {
		return -1, false
	}
	return index, false
}

func (file *File) canExtract() bool {
	return file.Historical && file.ExtractFrom.Hash != "" && !file.Comparison.IsGitlink() && file.Comparison.OriginalPath == "" && len(file.changes) > 0
}

func (document *Document) actionsFor(fileIndex int) []headerAction {
	file := &document.files[fileIndex]
	if document.reviewOnly {
		return nil
	}
	var actions []headerAction
	add := func(op Op, label string) {
		actions = append(actions, document.scopeAction(headerAction{op: op, label: label}, fileIndex, -1))
	}
	if !document.readOnly && !file.Historical {
		switch file.Change.Area {
		case gitrepo.AreaStaged:
			add(OpUnstage, "Unstage")
		case gitrepo.AreaConflict:
			add(OpStage, "Mark resolved")
		case gitrepo.AreaUntracked:
			add(OpStage, "Stage")
		default:
			add(OpStage, "Stage")
			if !file.Comparison.MetadataOnly && !file.Comparison.IsGitlink() {
				add(OpDiscard, "Discard")
			}
		}
	}
	if file.canExtract() {
		add(OpExtract, "Take out a change…")
	}
	if !file.Comparison.Deleted && !file.Comparison.IsGitlink() {
		add(OpOpen, "Open")
	}
	return actions
}

// headerColumns are the widest counts and status letters of all files, so the
// headers of a review are a table.
type headerColumns struct{ plus, minus, code int }

// leastTitle is the room of a name that matters more than the counts.
const leastTitle = 28

func (document *Document) measureHeaders() {
	cols := headerColumns{code: 1}
	for i := range document.files {
		file := &document.files[i]
		cols.code = max(cols.code, rendering.VisibleWidth(file.Code()))
		if document.statsText(file) == "" {
			continue
		}
		plus, minus := ChangedLines(file.Added, file.Removed)
		cols.plus = max(cols.plus, rendering.VisibleWidth(strings.TrimSpace(plus)))
		cols.minus = max(cols.minus, rendering.VisibleWidth(strings.TrimSpace(minus)))
	}
	document.headerCols = cols
}

// headerCounts returns the columns where the added and the removed lines of a
// row end, and where the counts start. Without room they have no columns.
func (document *Document) headerCounts(width int) (plus, minus, start int) {
	cols := document.headerCols
	start = width - cols.code
	total := cols.plus + cols.minus
	if cols.plus > 0 && cols.minus > 0 {
		total++
	}
	if total == 0 || start-2-total < leastTitle {
		return 0, 0, start
	}
	minus = start - 2
	plus = minus
	if cols.minus > 0 {
		plus = minus - cols.minus - 1
	}
	return plus, minus, minus - total
}

// headerLayout places the actions of one header row before its counts, and
// returns the column where the title has to end.
func (document *Document) headerLayout(fileIndex, width int) ([]headerAction, int) {
	_, _, end := document.headerCounts(width)
	end -= 2
	leading := min(20, width/2)
	actions, start := document.layoutTrailingActions(document.actionsFor(fileIndex), end, leading)
	if first, discard := document.actionColumns(end); first >= leading {
		// The files have different actions: a column for each keeps the
		// actions of all of them in line.
		for i := range actions {
			switch actions[i].op {
			case OpStage, OpUnstage:
				actions[i].x = first
			case OpDiscard:
				actions[i].x = discard
			}
		}
		start = first - 1
	} else if first >= 0 && len(actions) > 0 {
		// A narrow list keeps the first action, in one column.
		actions = actions[:1]
		actions[0].x = end - ui.BareButtonWidth("Unstage")
		start = actions[0].x - 1
	}
	return actions, start
}

// headerActionsShown reports whether a header paints its actions. The files of
// a commit have only Open, which comes with the pointer: the keys and a double
// click open a file too.
func (document *Document) headerActionsShown(fileIndex, rowIndex int) bool {
	return document.touch || !document.files[fileIndex].Historical || document.hovered && document.hoverRow == rowIndex
}

// actionColumns returns the columns of the first action and of Discard in a
// list of changed files, or -1 where every file has the same actions.
func (document *Document) actionColumns(width int) (first, discard int) {
	if len(document.files) < 2 || document.touch || document.readOnly || document.reviewOnly || document.files[0].Historical {
		return -1, -1
	}
	discard = width - ui.BareButtonWidth("Open") - ui.BareButtonWidth("Discard")
	return discard - ui.BareButtonWidth("Unstage"), discard
}

// Keep the first actions (stage or unstage before discard/open) when the
// preview is narrow. Layout, paint and hit testing use the same positions.
func (document *Document) layoutTrailingActions(actions []headerAction, width, leading int) ([]headerAction, int) {
	size, gap := ui.BareButtonWidth, 0 // the blanks of two buttons part them
	if document.touch {
		size, gap = ui.ButtonWidth, 1
	}
	total := 0
	for index := range actions {
		action := &actions[index]
		action.w = size(action.label)
		if total+action.w > width-leading {
			actions = actions[:index]
			break
		}
		total += action.w + gap
	}
	x := width
	for index := len(actions) - 1; index >= 0; index-- {
		x -= actions[index].w
		actions[index].x = x
		x -= gap
	}
	return actions, x - 1 + gap
}

func (document *Document) statsText(file *File) string {
	if file.Note != "" || file.pending {
		return ""
	}
	plus, minus := ChangedLines(file.Added, file.Removed)
	return plus + " " + minus
}

// ChangedLines formats the counts of added and removed lines, which a diff
// paints in their own colors. A count of zero is blank, and it keeps its columns.
func ChangedLines(added, removed int) (plus, minus string) {
	plus, minus = "  ", "  "
	if added > 0 {
		plus = fmt.Sprintf("+%d", added)
	}
	if removed > 0 {
		minus = fmt.Sprintf("−%d", removed)
	}
	return plus, minus
}

func (document *Document) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	bounds := document.Bounds()
	document.bands.placement = tea.ImagePlacement{}
	tokens := document.tokens
	bg := tokens.Color(document.surface)
	ui.FillRect(buf, originX, originY, bounds, cell.BlankCell(bg))
	x, y := originX+bounds.X, originY+bounds.Y
	if status := document.geometryState; status != "" {
		buf.WriteString(x+1, y, rendering.TruncateVisual(status, max(0, document.body.W-2), "…"), tokens.Color(ui.ColorMuted), bg, 0)
		return
	}
	document.hovered = ctx.Hovered
	if len(document.files) == 0 {
		if document.empty != "" {
			title, hint, _ := strings.Cut(document.empty, ". ")
			state := ui.EmptyState{Icon: ui.ActionIcon{Nerd: "\ueae1"}, Title: strings.TrimSuffix(title, "."), Hint: hint}
			state.Paint(buf, originX, originY, bounds, tokens, bg, false)
		}
		return
	}
	sticky := document.stickyFile()
	y += document.body.Y
	if document.flowsSides() {
		document.paintSides(buf, x, y, ctx.Images)
		return
	}
	for local := 0; local < document.body.H; local++ {
		index := document.scroll.Offset() + local
		if local < document.controlRows() && sticky >= 0 {
			if document.phone {
				document.paintPhoneRow(buf, x, y+local, document.headerRows[sticky]+local)
			} else {
				document.paintHeader(buf, x, y, sticky, document.headerRows[sticky])
			}
			continue
		}
		if index >= document.rows.Len() {
			break
		}
		document.paintRow(buf, x, y+local, index)
	}
}

func (document *Document) paintRow(buf *surface.CellBuffer, x, y, index int) {
	r := document.rows.At(index)
	tokens := document.tokens
	bg := tokens.Color(document.surface)
	width := document.body.W
	if document.phone && (r.kind == rowHeader || r.kind == rowHunk || r.kind == rowGap) {
		document.paintPhoneRow(buf, x, y, index)
		return
	}
	switch r.kind {
	case rowHeader:
		document.paintHeader(buf, x, y, r.file, index)
	case rowHunk:
		document.paintHunk(buf, x, y, index)
	case rowGap:
		document.paintBreak(buf, x, y, width, unchangedLines(r.count), true, document.hovered && document.hoverRow == index)
	case rowNote:
		buf.WriteString(x+3, y, rendering.TruncateVisual(document.files[r.file].Note, max(0, width-4), "…"), tokens.Color(ui.ColorMuted), bg, cell.AttrItalic)
	case rowLine:
		if document.presented == Split {
			document.paintSplitLine(buf, x, y, index)
		} else {
			document.paintUnifiedLine(buf, x, y, index)
		}
	}
}

// textLead is the column where the text of the first side starts.
func (document *Document) textLead() int {
	if document.presented == Split {
		return splitTextLead
	}
	return document.unifiedGutter()
}

func unchangedLines(count int) string {
	if count == 1 {
		return "1 unchanged line"
	}
	return fmt.Sprintf("%d unchanged lines", count)
}

// paintBreak paints the row where the shown lines are not continuous. Its words
// start on the column of the text. A press on a row that hides lines shows them.
func (document *Document) paintBreak(buf *surface.CellBuffer, x, y, width int, text string, hides, hovered bool) {
	tokens := document.tokens
	fill, ink := document.breakFill(), tokens.Color(ui.ColorMuted)
	if hides && hovered {
		fill, ink = tokens.Color(ui.ColorHover), tokens.Color(ui.ColorFg)
	}
	buf.FillRect(surface.Rect{X: x, Y: y, W: document.body.W, H: 1}, cell.BlankCell(fill))
	gutter := document.textLead()
	if hides {
		if gutter < 2 {
			gutter += 2
		}
		buf.WriteString(x+gutter-2, y, "⋯", ink, fill, 0)
	}
	buf.WriteString(x+gutter, y, rendering.TruncateVisual(text, max(0, width-gutter), "…"), ink, fill, 0)
}

// breakFill is weaker than the header of a file, which leads.
func (document *Document) breakFill() cell.Color {
	return document.tokens.Color(document.surface).Blend(document.tokens.Color(ui.ColorSubPaneBg), 0.55)
}

func (document *Document) paintHeader(buf *surface.CellBuffer, x, y, fileIndex, rowIndex int) {
	tokens := document.tokens
	file := &document.files[fileIndex]
	width, end := document.body.W, document.actionEnd()
	folded := document.fileCollapsed(fileIndex)
	// Closed files are a quiet list. The header of an open one leads its lines.
	fill, attr := tokens.Color(document.surface), cell.Attrs(0)
	if !folded {
		fill, attr = tokens.Color(ui.ColorSubPaneBg), cell.AttrBold
	}
	hovered := document.hovered && document.hoverRow == rowIndex
	switch {
	case hovered && document.actionAt(rowIndex, document.hoverX) == "":
		fill = tokens.Color(ui.ColorHover)
	case document.fileCursor == fileIndex && len(document.files) > 1 && document.currentFileIndex() == fileIndex:
		fill = tokens.Color(ui.ColorSelection) // the keys act on this file
	}
	buf.FillRect(surface.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(fill))
	mark := ui.DisclosureMark{X: 1, W: min(max(0, width-1), ui.DisclosureMarkWidth), H: 1, Expanded: !folded}
	mark.Paint(buf, x, y, tokens, tokens.Color(ui.ColorMuted), fill, ui.StateDefault)
	actions, limit := document.headerLayout(fileIndex, end)
	document.paintName(buf, x, y, 1+ui.DisclosureMarkWidth, limit, file, fill, attr)
	code := file.Code()
	buf.WriteString(x+end-document.headerCols.code, y, code, tokens.Color(CodeRole(code, file.Change.Area)), fill, 0)
	if plusEnd, minusEnd, _ := document.headerCounts(end); minusEnd > 0 && document.statsText(file) != "" {
		plus, minus := ChangedLines(file.Added, file.Removed)
		plus, minus = strings.TrimSpace(plus), strings.TrimSpace(minus)
		buf.WriteString(x+plusEnd-rendering.VisibleWidth(plus), y, plus, tokens.Color(ui.ColorDiffAddition), fill, 0)
		buf.WriteString(x+minusEnd-rendering.VisibleWidth(minus), y, minus, tokens.Color(ui.ColorDiffDeletion), fill, 0)
	}
	if document.headerActionsShown(fileIndex, rowIndex) {
		document.paintActions(buf, x, y, actions, fill, hovered, false)
	}
}

func (document *Document) paintStats(buf *surface.CellBuffer, x, y int, file *File, fill cell.Color) {
	plus, minus := ChangedLines(file.Added, file.Removed)
	buf.WriteString(x, y, plus, document.tokens.Color(ui.ColorDiffAddition), fill, 0)
	buf.WriteString(x+rendering.VisibleWidth(plus)+1, y, minus, document.tokens.Color(ui.ColorDiffDeletion), fill, 0)
}

// PaintTitle paints the status, name, folder and counts of a lone file in width
// columns, for an owner that shows the title (SetOwnerChrome).
func (document *Document) PaintTitle(buf *surface.CellBuffer, x, y, width int, fill cell.Color) {
	if len(document.files) != 1 {
		return
	}
	file := &document.files[0]
	stats := document.statsText(file)
	limit := width
	if w := rendering.VisibleWidth(stats) + 2; stats != "" && width >= w+16 {
		limit -= w
	} else {
		stats = ""
	}
	end := document.paintTitle(buf, x, y, 0, limit, file, fill)
	if stats != "" {
		document.paintStats(buf, x+min(end, limit+2), y, file, fill)
	}
}

// paintTitle paints the status letter, icon, name and folder of a file from
// column col up to limit, and returns the column two blanks after them.
func (document *Document) paintTitle(buf *surface.CellBuffer, x, y, col, limit int, file *File, fill cell.Color) int {
	if code := file.Code(); code != "" {
		buf.WriteString(x+col, y, code, document.tokens.Color(CodeRole(code, file.Change.Area)), fill, cell.AttrBold)
		col += rendering.VisibleWidth(code) + 1
		if icon := document.tokens.FileIconWidth(file.Path()); icon > 0 && limit-col > icon+1 {
			col++
		}
	}
	return document.paintName(buf, x, y, col, limit, file, fill, cell.AttrBold)
}

// paintName paints the icon, name and folder of a file from column col up to
// limit, and returns the column two blanks after them.
func (document *Document) paintName(buf *surface.CellBuffer, x, y, col, limit int, file *File, fill cell.Color, attr cell.Attrs) int {
	tokens := document.tokens
	name, dir := SplitPath(file.Path())
	col += tokens.PaintFileIcon(buf, x+col, y, limit-col, name, cell.NoColor, fill)
	nameText := rendering.TruncateVisual(name, max(0, limit-col), "…")
	buf.WriteString(x+col, y, nameText, tokens.Color(ui.ColorFg), fill, attr)
	col += rendering.VisibleWidth(nameText) + 2
	detail := dir
	if file.Comparison.OriginalPath != "" {
		detail = strings.TrimSpace(dir + "  ← " + file.Comparison.OriginalPath)
	}
	note := areaLabel(file)
	if file.Historical {
		note = document.titleNote
	}
	if room := limit - col; note != "" {
		// The state of the file says more than its folder. Letters of a cut
		// word say nothing.
		separator := " · "
		if file.Historical && tokens.NerdFont() {
			if label := ui.CommitIcon.Prefix(true, note); rendering.VisibleWidth(label) <= room {
				note, separator = label, "  "
			}
		}
		if both := detail + separator + note; detail != "" && rendering.VisibleWidth(both) <= room {
			detail = both
		} else if rendering.VisibleWidth(note) <= room {
			detail = note
		}
	}
	if room := limit - col; detail != "" && (room >= pathRoom || rendering.VisibleWidth(detail) <= room) {
		detail = rendering.TruncateMiddleVisual(detail, room, "…")
		buf.WriteString(x+col, y, detail, tokens.Color(ui.ColorMuted), fill, 0)
		col += rendering.VisibleWidth(detail) + 2
	}
	return col
}

// pathRoom is the least room in which a shortened path still says something.
const pathRoom = 12

// FileAction is one action of a lone file for the owner's own controls.
type FileAction struct {
	Op     Op
	Label  string
	Danger bool
}

// FileActions are the actions of a lone file, best first. While changed lines
// are selected, the first one takes only these lines.
func (document *Document) FileActions() []FileAction {
	if len(document.files) != 1 {
		return nil
	}
	var out []FileAction
	for _, action := range document.actionsFor(0) {
		out = append(out, FileAction{Op: action.op, Label: action.label, Danger: action.op == OpDiscard})
	}
	return out
}

// RunFileAction is what an action of FileActions asks the owner to do.
func (document *Document) RunFileAction(op Op) *ui.Action {
	if len(document.files) != 1 {
		return nil
	}
	return document.intent(op, 0, 0)
}

// SetTitleNote says which commit the title of a lone file is about.
func (document *Document) SetTitleNote(text string) { document.titleNote = text }

func areaLabel(file *File) string {
	if file.Historical {
		return ""
	}
	switch file.Change.Area {
	case gitrepo.AreaStaged:
		return "staged"
	case gitrepo.AreaUntracked:
		return "untracked"
	case gitrepo.AreaConflict:
		return "conflict"
	}
	return ""
}

// CodeRole colors a status letter consistently across the panel and review.
func CodeRole(code string, area gitrepo.ChangeArea) ui.SemanticColor {
	if area == gitrepo.AreaConflict {
		return ui.ColorError
	}
	switch code {
	case "A", "U", "?":
		return ui.ColorSuccess
	case "D":
		return ui.ColorError
	case "R", "C":
		return ui.ColorAccent
	}
	return ui.ColorWarning
}

func (document *Document) lineColors(kind lineKind) (cell.Color, ui.SemanticColor, string) {
	tokens := document.tokens
	switch kind {
	case lineAdded:
		return tokens.Color(ui.ColorDiffAdditionBg), ui.ColorDiffAddition, "+"
	case lineDeleted:
		return tokens.Color(ui.ColorDiffDeletionBg), ui.ColorDiffDeletion, "−"
	}
	return tokens.Color(document.surface), ui.ColorMuted, " "
}

func (document *Document) paintUnifiedLine(buf *surface.CellBuffer, x, y, index int) {
	r := document.rows.At(index)
	file := &document.files[r.file]
	fill, markRole, mark := document.lineColors(r.lk)
	buf.FillRect(surface.Rect{X: x, Y: y, W: document.body.W, H: 1}, cell.BlankCell(fill))
	old, next := "", ""
	oldNumber, newNumber := file.numbers(r)
	if r.old > 0 && r.lk != lineAdded && r.sub == 0 {
		old = fmt.Sprint(oldNumber)
	}
	if r.new > 0 && r.lk != lineDeleted && r.sub == 0 {
		next = fmt.Sprint(newNumber)
	}
	muted := document.numberInk(fill, markRole, r.lk)
	switch {
	case document.Reading():
		buf.WriteString(x, y, fmt.Sprintf("%*s ", document.numberW+1, next), muted, fill, 0)
	case document.touch:
		number := next
		if r.lk == lineDeleted {
			number = old
		}
		buf.WriteString(x, y, fmt.Sprintf("%*s ", document.numberW, number), muted, fill, 0)
	default:
		buf.WriteString(x+1+document.boxLead(), y, fmt.Sprintf("%*s %*s ", document.numberW, old, document.numberW, next), muted, fill, 0)
	}
	if !document.Reading() {
		buf.WriteString(x+document.unifiedGutter()-2, y, mark, document.tokens.Color(markRole), fill, cell.AttrBold)
	}
	text, spans, source := file.after, file.spans(false), file.afterSource
	number := r.new
	if r.lk == lineDeleted {
		text, spans, source, number = file.before, file.spans(true), file.beforeSource, r.old
	}
	body := document.sourceRect(sideUnified)
	from, to := document.columnsOf(r, body.W)
	document.paintSource(buf, x+body.X, y, text, source, spans, file.changedWords(r, r.lk == lineDeleted), number, fill, document.wordFill(fill, markRole), index-r.sub, sideUnified, from, to)
	if r.lk != lineContext {
		document.paintNoNewline(buf, x+body.X, y, text, source, number, fill, from, to)
	}
	if box, ok := document.changeBox(index); ok {
		document.paintChangeBox(buf, x, y, index, box)
	}
}

// paintNoNewline explains a changed line that looks like its partner: the text
// ends there without a newline.
func (document *Document) paintNoNewline(buf *surface.CellBuffer, x, y int, lines []string, source diffview.SourceLines, number int, fill cell.Color, from, to int) {
	const note = "no newline at the end"
	if number <= 0 || number != len(lines) || strings.HasSuffix(lines[number-1], "\n") {
		return
	}
	if at := source.LineWidth(number) + 2; at >= from && at+rendering.VisibleWidth(note) <= to {
		buf.WriteString(x+at-from, y, note, document.tokens.Color(ui.ColorMuted), fill, cell.AttrItalic)
	}
}

// numberInk ties the number of a changed line to its color.
func (document *Document) numberInk(fill cell.Color, role ui.SemanticColor, kind lineKind) cell.Color {
	if kind == lineContext {
		return document.tokens.Color(ui.ColorMuted)
	}
	return fill.Blend(document.tokens.Color(role), 0.6)
}

// wordFill is the fill of the changed words of an edited line.
func (document *Document) wordFill(fill cell.Color, role ui.SemanticColor) cell.Color {
	return fill.Blend(document.tokens.Color(role), 0.26)
}

// changedWords are the ranges that an edited line does not share with the line
// that it was, or became.
func (file *File) changedWords(r row, before bool) []span {
	if r.lk == lineContext || r.inGap || r.block >= len(file.blocks) {
		return nil
	}
	b := &file.blocks[r.block]
	if before {
		return b.oldWords[r.old]
	}
	return b.newWords[r.new]
}

func (document *Document) paintSource(buf *surface.CellBuffer, x, y int, lines []string, source diffview.SourceLines, syntax [][]diffview.SyntaxSpan, words []span, number int, fill, wordFill cell.Color, rowIndex, side, from, to int) {
	if number <= 0 || number > len(lines) || to <= from {
		return
	}
	var spans []diffview.SyntaxSpan
	if number <= len(syntax) {
		spans = syntax[number-1]
	}
	base := document.tokens.Color(ui.ColorFg)
	spanIndex := 0
	cursor := source.Iterator(number, from, to)
	for unit, ok := cursor.Next(); ok; unit, ok = cursor.Next() {
		left := unit.Column - from
		if left < 0 {
			continue
		}
		if left+unit.Width > to-from {
			break
		}
		fg := base
		for spanIndex < len(spans) && spans[spanIndex].End <= unit.Offset {
			spanIndex++
		}
		if spanIndex < len(spans) && spans[spanIndex].Start <= unit.Offset {
			if ink, ok := document.ink.Ink(document.tokens, spans[spanIndex].Kind); ok {
				fg = ink
			}
		}
		sourceFG := fg
		unitFill := fill
		for len(words) > 0 && words[0].end <= unit.Offset {
			words = words[1:]
		}
		if len(words) > 0 && words[0].start <= unit.Offset {
			unitFill = wordFill
		}
		if matchFill, active, ok := document.matchAt(rowIndex, side, unit.Column, unit.Column+unit.Width); ok {
			unitFill = matchFill
			fg = cell.ContrastInk(unitFill)
			_ = active
		}
		if document.selected(rowIndex, side, unit.Column, unit.Column+unit.Width) {
			fg, unitFill = document.tokens.TextSelectionColors(sourceFG)
		}
		buf.WriteLogical(x+left, y, unit.Display, fg, unitFill, 0)
	}
	// Selection and match fills were painted at source columns; arranging
	// right-to-left runs moves them with their characters.
	buf.ApplyLine(x, y, source.Window(number, from, to-from))
}

func (document *Document) actionAt(rowIndex, localX int) Op {
	if rowIndex < 0 || rowIndex >= document.rows.Len() {
		return ""
	}
	var actions []headerAction
	row := document.rows.At(rowIndex)
	switch row.kind {
	case rowHeader:
		if document.headerActionsShown(row.file, rowIndex) {
			actions, _ = document.headerLayout(row.file, document.actionEnd())
		}
	case rowHunk:
		actions = document.hunkLayout(row.file, row.block, document.actionEnd())
	default:
		return ""
	}
	for _, action := range actions {
		if op := action.button(document.touch).ActionAt(localX, 0); op != "" {
			return Op(op)
		}
	}
	return ""
}

// hunkIntent targets one displayed hunk of a file.
func (document *Document) hunkIntent(op Op, fileIndex, blockIndex int) *ui.Action {
	if op == opSelectedLines {
		return document.selectedHunkIntent()
	}
	action := document.intent(op, fileIndex, 0)
	if action == nil || blockIndex < 0 || blockIndex >= len(document.files[fileIndex].blocks) {
		return nil
	}
	b := document.files[fileIndex].blocks[blockIndex]
	intent := action.Payload.(FileIntent)
	intent.Hunk = gitrepo.HunkRange{OldStart: b.oldStart, OldEnd: b.oldEnd, NewStart: b.newStart, NewEnd: b.newEnd}
	action.Payload = intent
	return action
}

func (document *Document) intent(op Op, fileIndex, line int) *ui.Action {
	if op == opSelectedLines {
		return document.selectedHunkIntent()
	}
	file := &document.files[fileIndex]
	if document.reviewOnly || op == OpOpen && file.Comparison.Deleted {
		return nil
	}
	if op == OpExtract {
		if !file.canExtract() {
			return nil
		}
		return &ui.Action{ID: ActionFile, Payload: FileIntent{Op: op, Key: file.Key, Change: file.Change, Comparison: file.Comparison, Historical: true, Commit: file.ExtractFrom, Changes: file.changes}}
	}
	if op != OpOpen && (document.readOnly || file.Historical) {
		return nil
	}
	return &ui.Action{ID: ActionFile, Payload: FileIntent{
		Op: op, Key: file.Key, Change: file.Change, Comparison: file.Comparison,
		Historical: file.Historical, Line: line,
	}}
}

func (document *Document) toggleFile(fileIndex int) {
	key := document.files[fileIndex].Key
	document.fileFolds[key] = !document.fileCollapsed(fileIndex)
	document.rebuild()
	document.scroll.ScrollTo(min(document.scroll.Offset(), document.headerRows[fileIndex]))
	document.rememberFile(fileIndex)
}

// ChangeMenuAt targets the original change under the pointer on either side.
// A display block can contain several changes separated by unchanged lines.
func (document *Document) ChangeMenuAt(x, y int) *More {
	index, _ := document.rowOn(document.sideAt(x), y)
	if index < 0 || index >= document.rows.Len() {
		return nil
	}
	r := document.rows.At(index)
	if r.kind != rowLine || r.lk == lineContext {
		return nil
	}
	action := document.intent(OpExtract, r.file, 0)
	if action == nil {
		return nil
	}
	intent := action.Payload.(FileIntent)
	at := sort.Search(len(intent.Changes), func(i int) bool {
		h := intent.Changes[i]
		return r.old > 0 && h.OldEnd >= r.old || r.new > 0 && h.NewEnd >= r.new
	})
	if at == len(intent.Changes) {
		return nil
	}
	h := intent.Changes[at]
	if (r.old <= h.OldStart || r.old > h.OldEnd) && (r.new <= h.NewStart || r.new > h.NewEnd) {
		return nil
	}
	intent.Changes = intent.Changes[at : at+1]
	title := hunkLines(block{oldStart: h.OldStart, oldEnd: h.OldEnd, newStart: h.NewStart, newEnd: h.NewEnd})
	item := MoreItem{Label: "Take out of this commit…", Op: OpExtract, Intent: intent}
	return &More{Title: title, Items: []MoreItem{item}}
}

// Handle runs the keys and the pointer. A selection that starts or ends changes
// the actions that the owner shows, so it asks for a layout.
func (document *Document) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	selected := document.HasActiveSelection()
	result := document.handle(ctx, evt)
	if document.ownTitle && document.HasActiveSelection() != selected {
		result.Invalidate |= ui.InvalidateLayout
	}
	return result
}

func (document *Document) handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if document.geometryState != "" {
		// Rows wait for the width profile; focus keys still leave the
		// document, so a parent's Tab order and Esc keep working.
		if evt.IsKey() {
			switch evt.Key.String() {
			case "tab", "shift+tab", "esc":
				return ui.EventResult{}
			}
		}
		return ui.EventResult{Handled: true}
	}
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if evt.IsKey() {
		return document.handleKey(ctx, evt.Key)
	}
	switch evt.Kind {
	case ui.EventMouseMotion:
		if document.selection.dragging {
			document.dragTo(ctx)
			return paint
		}
		index, _ := document.rowOn(document.sideAt(ctx.LocalX), ctx.LocalY)
		if index != document.hoverRow || ctx.LocalX != document.hoverX {
			document.hoverRow, document.hoverX = index, ctx.LocalX
			return paint
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseWheel:
		document.fileCursor = -1
		if across := evt.WheelAcross(); across != 0 {
			document.across.ScrollBy(across)
		} else {
			document.scroll.ScrollBy(evt.WheelDelta())
		}
		return paint
	case ui.EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		index, _ := document.rowOn(document.sideAt(ctx.LocalX), ctx.LocalY)
		if index < 0 {
			return ui.EventResult{Handled: true}
		}
		now := time.Now()
		double := index == document.lastClickRow && now.Sub(document.lastClickAt) <= 400*time.Millisecond
		document.lastClickRow, document.lastClickAt = index, now
		r := document.rows.At(index)
		// Header hit testing and the phone menu need the same selection that
		// was painted. Keep it until the comparison changes or the user clears it.
		if r.kind != rowHeader && r.kind != rowHunk {
			document.clearSelection()
		}
		switch r.kind {
		case rowHunk:
			if document.phone {
				if more := document.hunkMore(r.file, r.block); more != nil {
					paint.Action = &ui.Action{ID: ActionMore, Payload: *more}
				}
				return paint
			}
			switch op := document.actionAt(index, ctx.LocalX); {
			case op != "":
				paint.Action = document.hunkIntent(op, r.file, r.block)
			case r.count > 0:
				document.expandGap(r)
				paint.Invalidate |= ui.InvalidateLayout
			}
			return paint
		case rowHeader:
			if document.phone && ctx.LocalX >= document.body.W-PhoneMoreCols {
				if more := document.fileMore(r.file); more != nil {
					paint.Action = &ui.Action{ID: ActionMore, Payload: *more}
				}
				return paint
			}
			if op := document.actionAt(index, ctx.LocalX); op != "" && !document.phone {
				paint.Action = document.intent(op, r.file, 0)
				return paint
			}
			document.toggleFile(r.file)
			paint.Invalidate |= ui.InvalidateLayout
		case rowGap:
			document.expandGap(r)
			paint.Invalidate |= ui.InvalidateLayout
		case rowLine:
			if document.boxAt(index, ctx.LocalX) {
				paint.Action = document.changeIntent(index)
				return paint
			}
			if !double {
				document.beginDrag(ctx, index)
			}
			if double {
				line := r.new
				if line == 0 || r.lk == lineDeleted && document.presented == Unified {
					line = max(1, min(r.old, len(document.files[r.file].after)))
				}
				paint.Action = document.intent(OpOpen, r.file, line)
			}
		}
		return paint
	case ui.EventMouseRelease:
		if !document.selection.dragging || evt.MouseRelease.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		document.dragTo(ctx)
		document.selection.dragging = false
		return paint
	}
	return ui.EventResult{}
}

// syncAcross fits the sideways scroll to the text and its room.
func (document *Document) syncAcross() {
	document.across.SetViewport(max(1, document.textWidth(document.body.W)))
	if document.wrapW > 0 {
		document.across.SetContent(0) // a wrapped line has nothing to the right
		return
	}
	document.across.SetContent(document.maxWidth)
}

func (document *Document) handleKey(ctx ui.EventContext, key tea.KeyPressMsg) ui.EventResult {
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	current := document.currentFileIndex()
	if ui.IsCopyChord(key) {
		if !document.selection.active {
			return ui.EventResult{}
		}
		paint.Cmd = ctx.CopyText(document.SelectedText())
		return paint
	}
	name := key.String()
	switch name {
	case "shift+up", "shift+down":
		document.extendSelection(map[bool]int{true: -1, false: 1}[name == "shift+up"])
		return paint
	case "ctrl+a":
		document.selectCurrentFile()
		return paint
	case "esc":
		if !document.selection.active {
			return ui.EventResult{}
		}
		document.clearSelection()
		return paint
	case "f3":
		document.NextMatch(false)
		return paint
	case "shift+f3":
		document.NextMatch(true)
		return paint
	case "+", "=", "s", "-", "u":
		unstage := name == "-" || name == "u"
		fileKey := name == "s" || name == "u"
		if document.HasActiveSelection() || (!fileKey && document.selection.active) {
			paint.Action = document.selectedHunkIntent()
			if unstage && paint.Action != nil && paint.Action.Payload.(FileIntent).Op == OpStageHunk {
				paint.Action = nil
			}
			return paint
		}
		if fileKey {
			if current >= 0 {
				op := OpStage
				if unstage || document.files[current].Change.Area == gitrepo.AreaStaged {
					op = OpUnstage
				}
				paint.Action = document.intent(op, current, 0)
			}
			return paint
		}
		if fileIndex, blockIndex, ok := document.currentHunk(); ok {
			op := OpStageHunk
			if unstage || document.files[fileIndex].Change.Area == gitrepo.AreaStaged {
				op = OpUnstageHunk
			}
			if document.hunkAllowed(fileIndex, op) {
				paint.Action = document.hunkIntent(op, fileIndex, blockIndex)
			}
		}
		return paint
	case "x":
		if current >= 0 && document.files[current].ExtractFrom.Hash != "" {
			paint.Action = document.intent(OpExtract, current, 0)
			return paint
		}
		if fileIndex, blockIndex, ok := document.currentHunk(); ok && document.hunkAllowed(fileIndex, OpDiscardHunk) {
			paint.Action = document.hunkIntent(OpDiscardHunk, fileIndex, blockIndex)
		}
		return paint
	case "up", "k":
		document.fileCursor = -1
		document.scroll.ScrollBy(-1)
	case "down", "j":
		document.fileCursor = -1
		document.scroll.ScrollBy(1)
	case "pgup":
		document.fileCursor = -1
		document.scroll.ScrollBy(-max(1, document.scroll.Viewport()-2))
	case "pgdown", "space":
		document.fileCursor = -1
		document.scroll.ScrollBy(max(1, document.scroll.Viewport()-2))
	case "home", "ctrl+home", "g":
		document.fileCursor = -1
		document.scroll.ScrollTo(0)
	case "end", "ctrl+end", "G":
		document.fileCursor = -1
		document.scroll.ScrollTo(document.scroll.MaxOffset())
	case "left", "h":
		document.across.ScrollBy(-ui.WheelColumns)
	case "right", "l":
		document.across.ScrollBy(ui.WheelColumns)
	case "n", "alt+down":
		document.NavigateHunk(1)
	case "p", "alt+up":
		document.NavigateHunk(-1)
	case "]", "alt+right":
		document.NavigateFile(1)
	case "[", "alt+left":
		document.NavigateFile(-1)
	case "z":
		if current >= 0 {
			document.toggleFile(current)
			paint.Invalidate |= ui.InvalidateLayout
		}
	case "Z":
		document.SetAllCollapsed(!document.AllCollapsed())
		paint.Invalidate |= ui.InvalidateLayout
	case "enter", "o":
		if current >= 0 {
			paint.Action = document.intent(OpOpen, current, document.files[current].FirstChangedLine())
		}
	case "d":
		if current >= 0 {
			paint.Action = document.intent(OpDiscard, current, 0)
		}
	default:
		return ui.EventResult{}
	}
	return paint
}

// ScrollOffset exposes the first painted row for tests and anchoring.
func (document *Document) ScrollOffset() int { return document.scroll.Offset() }

func (document *Document) Semantics() ui.Semantics {
	files, added, removed := document.Stats()
	value := ""
	if file, ok := document.CurrentFile(); ok {
		value = file.Path()
	}
	return ui.Semantics{Role: ui.RoleGroup, Label: "Changes", Value: value, Description: fmt.Sprintf("%d files, %d additions, %d deletions", files, added, removed)}
}

var _ ui.Component = (*Document)(nil)
var _ ui.Parent = (*Document)(nil)
