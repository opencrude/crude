package findinfiles

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/editor"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/fileio"
	"crude/workspace/pathbrowse"
)

const (
	ScreenID         ui.ComponentID = "find-in-files"
	QueryID          ui.ComponentID = "find-in-files/query"
	ReplaceID        ui.ComponentID = "find-in-files/replace"
	CaseID           ui.ComponentID = "find-in-files/case-sensitive"
	WordID           ui.ComponentID = "find-in-files/whole-word"
	RegexID          ui.ComponentID = "find-in-files/regex"
	StatusID         ui.ComponentID = "find-in-files/status"
	ListID           ui.ComponentID = "find-in-files/list"
	ScrollbarID      ui.ComponentID = "find-in-files/scrollbar"
	PreviewID        ui.ComponentID = "find-in-files/preview"
	ActionsID        ui.ComponentID = "find-in-files/actions"
	ReplaceActionsID ui.ComponentID = "find-in-files/replace-actions"
	DividerID        ui.ComponentID = "find-in-files/divider"
	ScopeSplitID     ui.ComponentID = "find-in-files/scope-split"
	FolderID         ui.ComponentID = "find-in-files/folder"
	FilesID          ui.ComponentID = "find-in-files/files"
	ScopeID          ui.ComponentID = "find-in-files/scope"
)

// Mode selects Find in Files vs its Replace in Files sibling.
type Mode int

const (
	ModeFind Mode = iota
	ModeReplace
	// ModeFiles is Go to File: the same window fuzzy-finds file paths only.
	ModeFiles
)

func (m Mode) Title() string {
	switch m {
	case ModeReplace:
		return "Replace in Files"
	case ModeFiles:
		return "Go to File"
	}
	return "Find in Files"
}

type SearchRequestMsg struct {
	Screen     *Screen
	Generation int
	Query      string
	Options    fileio.ProjectSearchOptions
}

type SearchCancelMsg struct {
	Screen *Screen
}

type OpenMsg struct {
	Screen     *Screen
	Generation int
	Match      fileio.ProjectSearchMatch
	Position   *editor.Position // clicked source line and rune column, both zero-based
}

type CloseMsg struct {
	Screen *Screen
}

// MenuMsg captures a menu target without changing the open preview.
type MenuMsg struct{ OpenMsg }

type ReplaceMsg struct {
	Matches     []fileio.ProjectSearchMatch
	Screen      *Screen
	Generation  int
	Match       fileio.ProjectSearchMatch
	All         bool
	Query       string
	Replacement string
	Options     fileio.ProjectSearchOptions
}

type Screen struct {
	ui.Base
	th             *theme.Theme
	tokens         *ui.TokenSet
	root           string
	mode           Mode
	queryField     *findQuery
	replaceField   *replaceQuery
	folderField    *scopeField
	filesField     *scopeField
	scopeToggle    *ui.ToggleButton // the fields of a phone
	scopeShown     bool
	caseToggle     *ui.ToggleButton
	wordToggle     *ui.ToggleButton
	regexToggle    *ui.ToggleButton
	status         *ui.Label
	selectionRow   ui.Rect
	list           *findList
	scrollbar      *ui.ScrollbarControl
	preview        *previewPane
	actions        *ui.ActionBar
	replaceActions *ui.ActionBar
	marked         int // checks that the replace button counts
	divider        *ui.SplitDivider
	focus          func(ui.ComponentID)
	icons          *filetree.IconResolver

	results                []fileio.ProjectSearchMatch
	groups                 []resultGroup
	rows                   []displayRow
	collapsed              map[string]bool
	selected               int
	selRow                 int
	histIdx                int
	histDraft              string
	loading                bool
	errText                string
	notice                 string
	duration               time.Duration
	generation             int
	previewNotice          string
	previewHits            map[int]int
	citedLine, citedColumn int
	previewSrc             *editor.Editor
	previewTheme           *theme.Theme
	caseSensitive          bool
	wholeWord              bool
	regex                  bool
	replacing              bool
	resultH                int
	listY0                 int
	previewSurf            *surface.Surface
	rowsGeneration         uint64
	listGeneration         uint64
	phone                  bool                        // setPhone
	replaceBox             ui.Rect                     // the surface around the text of a phone
	rules                  []int                       // the hairlines of the desktop
	scopeSplit             *ui.SplitDivider            // the line between the folder and the names
	previewHead            ui.Rect                     // the name of the file above its preview
	emptyRect              ui.Rect                     // the place of emptyState, or empty
	recent                 []fileio.ProjectSearchMatch // SetRecent
	relayout               func()                      // SetLayoutHandler
	laidFor                arrangement
}

// arrangement is what the places of the controls depend on besides the size.
type arrangement struct {
	mode     Mode
	empty    bool
	messageW int // of a status that needs a row of its own
}

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{
		Base:      ui.NewBase(ScreenID),
		th:        th,
		tokens:    tokens,
		selected:  -1,
		selRow:    -1,
		histIdx:   -1,
		collapsed: make(map[string]bool),
		icons:     filetree.NewIconResolver(),
	}
	s.icons.ApplyTheme(th)

	field := ui.NewSearchField(QueryID, tokens)
	field.SetPrompt(ui.SearchGlyphEnd(tokens))
	field.SetPromptPlacement(ui.PromptEnd)
	field.SetPlaceholder("Search file names and contents")
	field.SetSubmitAction("")
	field.SetFlat()
	s.queryField = &findQuery{Base: ui.NewBase(QueryID), field: field, owner: s}

	replace := ui.NewTextField(ReplaceID, tokens)
	replace.SetPlaceholder("Replace with")
	replace.SetSubmitAction("find.replace.one")
	s.replaceField = &replaceQuery{Base: ui.NewBase(ReplaceID), field: replace, owner: s}

	s.folderField = s.newScopeField(FolderID, ui.FolderIcon, "In all folders")
	s.filesField = s.newScopeField(FilesID, filesIcon, "All files")
	s.scopeToggle = ui.NewToggleButton(ScopeID, "", "find.toggle-scope", tokens)
	s.scopeToggle.SetChip(true)
	s.scopeToggle.SetCancelAction("find.close")
	s.syncScope()

	s.caseToggle = ui.NewToggleButton(CaseID, "Aa", "find.toggle-case", tokens)
	s.wordToggle = ui.NewToggleButton(WordID, "ab", "find.toggle-word", tokens)
	s.regexToggle = ui.NewToggleButton(RegexID, ".*", "find.toggle-regex", tokens)
	for _, toggle := range s.toggles() {
		toggle.SetChip(true)
		toggle.SetCancelAction("find.close")
	}
	for _, toggle := range append(s.toggles(), s.scopeToggle) {
		toggle.SetSurfaceBackground(ui.ColorPopupBg)
	}
	s.fillReplace()

	s.status = ui.NewLabel(StatusID, "", th)
	s.status.SetColorRole(ui.ColorMuted)

	list := ui.NewVirtualList(ListID, tokens)
	list.SetActivateAction("find.open")
	list.SetRowActions("find.row-menu")
	list.SetRowPainter(s.paintResultRow)
	list.SetInset(ui.WindowInset)
	s.list = &findList{Base: ui.NewBase(ListID), list: list, owner: s, lastClick: -1}
	s.scrollbar = ui.NewScrollbarControl(ScrollbarID, list.Scroll(), tokens)
	s.scrollbar.SetSurfaceBackground(ui.ColorPopupBg)

	s.preview = &previewPane{Base: ui.NewBase(PreviewID), owner: s}
	split := ui.NewSplitModel(ui.Vertical)
	split.SetFraction(0.42)
	s.divider = ui.NewSplitDivider(DividerID, split)
	s.divider.SetTokens(tokens)
	s.divider.SetColorRole(ui.ColorPopupDivider)
	s.divider.SetSurfaceBackground(ui.ColorPopupBg)
	s.scopeSplit = ui.NewSplitDivider(ScopeSplitID, nil)
	s.scopeSplit.SetResizable(false)
	s.scopeSplit.SetTokens(tokens)
	s.scopeSplit.SetColorRole(ui.ColorPopupDivider)
	s.scopeSplit.SetSurfaceBackground(ui.ColorPopupBg)
	s.rebuildActions()
	s.rebuildReplaceActions()
	return s
}

func (s *Screen) Root() string          { return s.root }
func (s *Screen) Mode() Mode            { return s.mode }
func (s *Screen) Query() string         { return s.queryField.field.Value() }
func (s *Screen) SetQuery(value string) { s.queryField.field.SetValue(value) }
func (s *Screen) Replacement() string {
	if s.replaceField == nil {
		return ""
	}
	return s.replaceField.field.Value()
}
func (s *Screen) SetReplacement(value string) {
	if s.replaceField != nil {
		s.replaceField.field.SetValue(value)
	}
}
func (s *Screen) Results() []fileio.ProjectSearchMatch {
	return s.results
}

// ResultAt captures the exact search result under the pointer.
func (s *Screen) ResultAt(x, y int) (OpenMsg, bool) {
	bounds := s.list.Bounds()
	if s.loading || !bounds.Contains(x, y) {
		return OpenMsg{}, false
	}
	item, ok := s.list.list.ItemAtViewportRow(y - bounds.Y)
	if !ok {
		return OpenMsg{}, false
	}
	row, ok := item.Payload.(displayRow)
	if !ok || row.result < 0 || row.result >= len(s.results) {
		return OpenMsg{}, false
	}
	return OpenMsg{Screen: s, Generation: s.generation, Match: s.results[row.result]}, true
}

func (s *Screen) Selected() int { return s.selected }

func (s *Screen) SyntaxEditor() *editor.Editor         { return s.previewSrc }
func (s *Screen) Generation() int                      { return s.generation }
func (s *Screen) CaseSensitive() bool                  { return s.caseSensitive }
func (s *Screen) Regex() bool                          { return s.regex }
func (s *Screen) WholeWord() bool                      { return s.wholeWord }
func (s *Screen) Options() fileio.ProjectSearchOptions { return s.searchOptions() }
func (s *Screen) SelectQuery()                         { s.queryField.field.Edit().SelectAll(); s.FocusQuery() }
func (s *Screen) SetMode(mode Mode) {
	s.mode = mode
	placeholder := "Search file names and contents"
	if mode == ModeFiles {
		placeholder = "Search file names and paths"
	}
	s.queryField.field.SetPlaceholder(placeholder)
	s.rebuildReplaceActions()
	s.showRecent()
	s.sync()
}

func (s *Screen) toggles() []*ui.ToggleButton {
	return []*ui.ToggleButton{s.caseToggle, s.wordToggle, s.regexToggle}
}

// SetRecent gives Go to File the files to offer before the first word, the
// last one used first.
func (s *Screen) SetRecent(files []fileio.ProjectSearchMatch) {
	s.recent = files
	s.showRecent()
	s.sync()
}

// showRecent lists the recent files while there is nothing to search for.
func (s *Screen) showRecent() {
	if s.mode == ModeFiles && s.Query() == "" && len(s.recent) > 0 {
		s.setResults(s.recent)
	}
}

// Tokens are the theme tokens of the search.
func (s *Screen) Tokens() *ui.TokenSet { return s.tokens }

// rootName is the folder that the search covers.
func (s *Screen) rootName() string { return filepath.ToSlash(s.root) }

// SelectedFilePath identifies the file to load, not an excerpt for one match.
func (s *Screen) SelectedFilePath() string {
	if path := s.LiteralFilePath(); path != "" {
		return path
	}
	if s.selected >= 0 && s.selected < len(s.results) {
		return s.results[s.selected].Path
	}
	return ""
}

// ShowsPreview reports whether the layout has a place for the file preview.
func (s *Screen) ShowsPreview() bool { return !s.phone }

// LiteralFilePath is a user-entered absolute path in Go to File.
func (s *Screen) LiteralFilePath() string { return s.exactPath() }

// ClearFilePreview releases the old editor and its asynchronous syntax worker.
func (s *Screen) ClearFilePreview() {
	if s.previewSrc != nil {
		s.previewSrc.Close()
		s.previewSrc = nil
	}
	s.previewHits = nil
	s.previewNotice = ""
}

// SetFilePreview installs a complete worker-prepared file for this selection.
func (s *Screen) SetFilePreview(file *FilePreview, line, column int, notice string) {
	s.ClearFilePreview()
	s.previewNotice = notice
	if file == nil {
		return
	}
	s.citedLine, s.citedColumn = line, column
	s.previewSrc = file.document.Open(s.previewTheme, s.SelectedFilePath())
	s.previewHits = file.hits
	st := s.previewSrc.Search()
	st.PreviewMatches = file.matches
	st.Open = len(file.matches) > 0
	s.rebuildPreview()
}
func (s *Screen) SetReplacing(busy bool) { s.replacing = busy; s.sync() }
func (s *Screen) Replacing() bool        { return s.replacing }

// SetSearchDebounce configures the shared query-field debounce interval.
func (s *Screen) SetSearchDebounce(delay time.Duration) { s.queryField.field.SetDebounce(delay) }

func (s *Screen) AcceptsSearch(screen *Screen, generation int) bool {
	return screen == s && generation == s.generation && s.Query() != ""
}

func (s *Screen) SetOptions(caseSensitive, wholeWord, regex bool) {
	s.caseSensitive = caseSensitive
	s.wholeWord = wholeWord
	s.regex = regex
	s.caseToggle.SetChecked(caseSensitive)
	s.wordToggle.SetChecked(wholeWord)
	s.regexToggle.SetChecked(regex)
}

func (s *Screen) Open(root string) {
	s.open(root, ModeFind)
}

func (s *Screen) OpenReplace(root string) {
	s.open(root, ModeReplace)
}

func (s *Screen) open(root string, mode Mode) {
	s.root = root
	s.mode = mode
	s.queryField.field.Cancel()
	s.queryField.field.SetValue("")
	s.SetReplacement("")
	s.SetScope("", "")
	s.caseSensitive = false
	s.wholeWord = false
	s.regex = false
	s.caseToggle.SetChecked(false)
	s.wordToggle.SetChecked(false)
	s.regexToggle.SetChecked(false)
	s.setResults(nil)
	s.histIdx = -1
	s.histDraft = ""
	s.loading = false
	s.errText = ""
	s.notice = ""
	s.generation = 0
	s.duration = 0
	if mode == ModeReplace {
		s.queryField.field.SetPlaceholder("Find in files")
	} else {
		s.queryField.field.SetPlaceholder("Search file names and contents")
	}
	s.rebuildActions()
	s.rebuildReplaceActions()
	s.sync()
}

func (s *Screen) Close() {
	if s.previewSrc != nil {
		s.previewSrc.Close()
	}
	s.generation++
	s.loading = false
	s.queryField.field.Cancel()
	queryHistory.Add(s.Query())
}

func (s *Screen) SetFocusHandler(fn func(ui.ComponentID)) { s.focus = fn }
func (s *Screen) FocusQuery()                             { s.focusID(QueryID) }
func (s *Screen) FocusReplace()                           { s.focusID(ReplaceID) }
func (s *Screen) focusID(id ui.ComponentID) {
	if s.focus != nil {
		s.focus(id)
	}
}

func (s *Screen) ApplySearchResults(generation int, results []fileio.ProjectSearchMatch, err error, duration time.Duration) {
	if generation != s.generation {
		return
	}
	s.loading = false
	s.duration = duration
	if err != nil {
		s.errText = err.Error()
		s.setResults(nil)
		s.sync()
		return
	}
	s.errText = ""
	s.list.list.Marks().Clear()
	s.setResults(results)
	s.list.lastClick = -1
	s.list.lastClickTime = time.Time{}
	s.list.list.Scroll().ScrollTo(0)
	if len(s.results) == 0 {
		s.sync()
		return
	}
	s.sync()
	s.rebuildPreview()
}

// ScheduleSearch reschedules the current query after a non-text state change,
// such as a search-option toggle.
func (s *Screen) ScheduleSearch() tea.Cmd {
	if cancel := s.queryChanged(); cancel != nil {
		return cancel
	}
	return s.queryField.field.Schedule()
}

func (s *Screen) SetNotice(text string) {
	s.notice = text
	s.sync()
}

func (s *Screen) searchOptions() fileio.ProjectSearchOptions {
	folder, files := s.scope()
	// Go to File keeps the same filters; they apply to file paths only.
	return fileio.ProjectSearchOptions{
		Folder:        folder,
		Files:         files,
		CaseSensitive: s.caseSensitive,
		WholeWord:     s.wholeWord,
		Regex:         s.regex,
		NamesOnly:     s.mode == ModeFiles,
	}
}

func (s *Screen) queryChanged() tea.Cmd {
	s.generation++
	s.notice = ""
	s.loading = s.Query() != "" && s.exactPath() == ""
	s.errText = ""
	// Rows belong to the query that produced them. Never activate or replace
	// an old result while a new query is still being debounced/searched.
	s.setResults(nil)
	s.showRecent()
	s.sync()
	if !s.loading {
		return func() tea.Msg { return SearchCancelMsg{Screen: s} }
	}
	return nil
}

// HandleSearchDebounced converts an accepted shared SearchField notification
// into this screen's owner-tagged domain-search intent.
func (s *Screen) HandleSearchDebounced(msg ui.SearchDebouncedMsg) tea.Cmd {
	if !s.queryField.field.AcceptsDebounce(msg) || !s.AcceptsSearch(s, s.generation) || s.exactPath() != "" {
		return nil
	}
	request := SearchRequestMsg{
		Screen:     s,
		Generation: s.generation,
		Query:      s.Query(),
		Options:    s.searchOptions(),
	}
	return func() tea.Msg { return request }
}

// Navigating the same file changes only the caret and selected highlight.
func (s *Screen) rebuildPreview() {
	ed := s.previewSrc
	if ed == nil {
		return
	}
	if ed.FilePath() != s.SelectedFilePath() {
		s.ClearFilePreview()
		return
	}
	line, col := max(0, s.citedLine-1), max(0, s.citedColumn-1)
	end := col + 1
	st := ed.Search()
	st.CurrentIdx = -1
	if s.selected >= 0 && s.selected < len(s.results) {
		r := s.results[s.selected]
		if !r.NameOnly {
			line, col, end = max(0, r.Line-1), r.Column, r.EndColumn
			if r.EndLine > r.Line {
				end = utf8.RuneCountInString(r.LineText)
			}
		}
		if idx, ok := s.previewHits[s.selected]; ok {
			st.CurrentIdx = idx
			hit := st.PreviewMatches[idx]
			ed.SetCursorPosition(hit.Start.Line, hit.Start.Col)
			if hit.Start.Line == hit.End.Line {
				ed.SetLandingRange(hit.Start.Line, hit.Start.Col, hit.End.Col)
			}
			ed.ScrollToCursor()
			return
		}
	}
	line = min(line, ed.LineCount()-1)
	column := editor.RuneColumnMapper(ed.LineText(line), ed.TabWidth())
	col = column(col)
	end = column(end)
	ed.ClearSelection()
	ed.SetCursorPosition(line, col)
	ed.SetLandingRange(line, col, max(col+1, end))
	ed.ScrollToCursor()
}

// SetLayoutHandler lets the search ask for a new layout: its results arrive
// between two events, and an empty list has no preview.
func (s *Screen) SetLayoutHandler(fn func()) { s.relayout = fn }

func (s *Screen) sync() {
	s.syncList()
	s.syncStatus()
	s.syncActionEnabled()
	want := arrangement{mode: s.mode, empty: len(s.rows) == 0}
	if s.statusNeedsRow() {
		want.messageW = rendering.VisibleWidth(s.status.Text())
	}
	if want != s.laidFor {
		s.laidFor = want
		if s.relayout != nil {
			s.relayout()
		}
	}
}

func (s *Screen) syncList() {
	if s.listGeneration == s.rowsGeneration {
		return
	}
	s.listGeneration = s.rowsGeneration
	items := make([]ui.VirtItem, 0, len(s.rows))
	var previous, detail string
	var indent int
	for _, row := range s.rows {
		if row.kind == rowHeader {
			g := s.groups[row.group]
			items = append(items, ui.VirtItem{
				ID: fmt.Sprintf("hdr:%s", g.path), Command: true,
				Height:  s.rowHeight(),
				Label:   g.rel,
				Detail:  fmt.Sprintf("%d", len(g.rows)),
				Payload: row,
			})
			continue
		}
		result := s.results[row.result]
		label := result.RelativePath
		if !result.NameOnly {
			label += fmt.Sprintf(":%d", result.Line)
		}
		// Adjacent occurrences share one source line. Trim its ends once,
		// not on every paint or for every occurrence.
		if previous != result.LineText {
			previous = result.LineText
			detail = strings.TrimRight(previous, "\r\n")
			indent = len(detail) - len(strings.TrimLeft(detail, " \t"))
		}
		row.indent = indent
		items = append(items, ui.VirtItem{
			ID:      matchID(result),
			Height:  s.rowHeight(),
			Label:   label,
			Detail:  detail,
			Payload: row,
		})
	}
	s.list.list.SetItems(items)
	if s.selRow >= 0 && s.selRow < len(items) {
		s.list.list.SelectIndex(s.selRow)
	}
}

func (s *Screen) syncStatus() {
	if s.replacing {
		s.status.SetColorRole(ui.ColorAccent)
		s.status.SetText("Preparing replacement review…")
		return
	}
	if s.notice != "" {
		s.status.SetColorRole(ui.ColorAccent)
		s.status.SetText(s.notice)
		return
	}
	if s.loading {
		s.status.SetColorRole(ui.ColorAccent)
		s.status.SetText("Searching…")
		return
	}
	if s.errText != "" {
		s.status.SetColorRole(ui.ColorError)
		s.status.SetText(s.errText)
		return
	}
	s.status.SetColorRole(ui.ColorMuted)
	if s.Query() == "" {
		s.status.SetText("")
		if len(s.results) > 0 {
			s.status.SetText("Recent files")
		}
		return
	}
	if s.mode == ModeFiles {
		if s.exactPath() != "" {
			s.status.SetText("Press Enter to open this path.")
			return
		}
		switch n := len(s.results); {
		case n == 0:
			s.status.SetText("No files")
		case n == 1:
			s.status.SetText("1 file")
		case n >= fileio.MaxProjectSearchResults:
			s.status.SetText(fmt.Sprintf("First %d files", n))
		default:
			s.status.SetText(fmt.Sprintf("%d files", n))
		}
		return
	}
	files := make(map[string]struct{})
	replaceable := 0
	for _, r := range s.results {
		files[r.Path] = struct{}{}
		if fileio.ReplaceableMatch(r) {
			replaceable++
		}
	}
	s.status.SetText(countText(len(s.results), replaceable, len(files), s.mode == ModeReplace))
}

// countText is the count at the end of the search row. In Replace it says when
// some of the matches stay: a similar word is found but never replaced.
func countText(matches, replaceable, files int, replace bool) string {
	in := " in 1 file"
	if files != 1 {
		in = fmt.Sprintf(" in %d files", files)
	}
	switch {
	case matches == 0:
		return "No matches"
	case replace && replaceable < matches:
		return fmt.Sprintf("%d of %d%s", replaceable, matches, in)
	case matches >= fileio.MaxProjectSearchResults:
		return fmt.Sprintf("First %d%s", matches, in)
	}
	return itoa(matches) + in
}

func (s *Screen) rebuildActions() {
	s.actions = ui.NewActionBar(ActionsID, s.tokens,
		ui.ActionBarButton{ID: ui.NewID(ActionsID, "open"), Label: "Open", Action: "find.open", Variant: ui.VariantPrimary, Enabled: s.selected >= 0 || s.exactPath() != ""},
	)
	s.actions.SetCancelAction("find.close")
	s.actions.SetAlignEnd(true)
	s.actions.SetExitActions("actionbar.exit.forward", "actionbar.exit.backward")
}

// markedMatches lists the checked matches that Replace can take.
func (s *Screen) markedMatches() []fileio.ProjectSearchMatch {
	marks := s.list.list.Marks()
	if marks.Count() == 0 {
		return nil
	}
	var matches []fileio.ProjectSearchMatch
	for _, result := range s.results {
		if fileio.ReplaceableMatch(result) && marks.Has(matchID(result)) {
			matches = append(matches, result)
		}
	}
	return matches
}

// syncMarks names the checked matches on the replace button. With a check, no
// button takes the matches that the person did not check.
func (s *Screen) syncMarks() {
	if s.mode == ModeReplace && s.list.list.Marks().Count() != s.marked {
		s.rebuildReplaceActions()
		s.syncActionEnabled()
	}
}

// ChecksChanged lays the window out again after a menu changed the checks.
func (s *Screen) ChecksChanged() {
	if s.relayout != nil {
		s.relayout()
	}
}

func (s *Screen) rebuildReplaceActions() {
	s.marked = s.list.list.Marks().Count()
	buttons := []ui.ActionBarButton{
		{ID: ui.NewID(ReplaceActionsID, "one"), Label: "Replace", Action: "find.replace.one", Variant: ui.VariantPrimary, Enabled: s.canReplaceSelected()},
		{ID: ui.NewID(ReplaceActionsID, "all"), Label: "Replace all…", Action: "find.replace.all", Variant: ui.VariantSecondary, Enabled: s.replaceableCount() > 0},
	}
	if s.marked > 0 {
		n := len(s.markedMatches())
		buttons[1].Label, buttons[1].Enabled = fmt.Sprintf("Replace %d selected…", n), n > 0
	}
	if s.phone || s.marked > 0 {
		buttons = buttons[1:] // a finger has no selected result
		buttons[0].Variant = ui.VariantPrimary
	}
	s.replaceActions = ui.NewActionBar(ReplaceActionsID, s.tokens, buttons...)
	s.replaceActions.SetCancelAction("find.close")
	s.replaceActions.SetExitActions("find.focus.list", "find.focus.query")
}

func (s *Screen) syncActionEnabled() {
	if s.actions != nil {
		s.actions.SetEnabled("find.open", s.selected >= 0 || s.exactPath() != "")
	}
	if s.replaceActions != nil {
		s.replaceActions.SetEnabled("find.replace.one", s.canReplaceSelected())
		n := s.replaceableCount()
		if s.marked > 0 {
			n = len(s.markedMatches())
		}
		s.replaceActions.SetEnabled("find.replace.all", !s.replacing && !s.loading && n > 0)
	}
}

func (s *Screen) canReplaceSelected() bool {
	if s.replacing || s.loading || s.mode != ModeReplace || s.selected < 0 || s.selected >= len(s.results) {
		return false
	}
	return fileio.ReplaceableMatch(s.results[s.selected])
}

func (s *Screen) replaceableCount() int {
	n := 0
	for _, r := range s.results {
		if fileio.ReplaceableMatch(r) {
			n++
		}
	}
	return n
}

// exactPath recognizes rooted paths without using the shell's host OS or
// the search filters. The file opener validates the literal path on the
// core host when the user activates Open.
func (s *Screen) exactPath() string {
	if s.mode != ModeFiles {
		return ""
	}
	return pathbrowse.LiteralPath(s.Query())
}

func (s *Screen) openSelected() tea.Cmd {
	var match fileio.ProjectSearchMatch
	if path := s.exactPath(); path != "" {
		match = fileio.ProjectSearchMatch{Path: path, NameOnly: true}
	} else {
		if s.selected < 0 || s.selected >= len(s.results) {
			return nil
		}
		match = s.results[s.selected]
	}
	queryHistory.Add(s.Query())
	generation := s.generation
	return func() tea.Msg { return OpenMsg{Screen: s, Generation: generation, Match: match} }
}

func (s *Screen) replaceSelected() tea.Cmd {
	if !s.canReplaceSelected() {
		return nil
	}
	queryHistory.Add(s.Query())
	request := ReplaceMsg{Screen: s, Generation: s.generation, Match: s.results[s.selected], Query: s.Query(), Replacement: s.Replacement(), Options: s.searchOptions()}
	return func() tea.Msg {
		return request
	}
}

func (s *Screen) replaceAll() tea.Cmd {
	if s.replacing || s.loading || s.mode != ModeReplace || s.replaceableCount() == 0 {
		return nil
	}
	queryHistory.Add(s.Query())
	marked := s.markedMatches()
	if s.list.list.Marks().Count() > 0 && len(marked) == 0 {
		return nil
	}
	request := ReplaceMsg{Screen: s, Generation: s.generation, Matches: marked, All: len(marked) == 0, Query: s.Query(), Replacement: s.Replacement(), Options: s.searchOptions()}
	return func() tea.Msg {
		return request
	}
}

func (s *Screen) Children() []ui.Component {
	kids := []ui.Component{s.queryField, s.caseToggle, s.wordToggle, s.regexToggle, s.status, s.list, s.scrollbar, s.divider, s.preview, s.actions}
	if s.mode == ModeReplace {
		kids = append([]ui.Component{s.replaceField, s.replaceActions}, kids...)
	}
	if s.hasScope() && s.phone {
		kids = append(kids, s.scopeToggle)
	}
	if s.scopeOpen() {
		kids = append(kids, s.folderField, s.filesField, s.scopeSplit)
	}
	return kids
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	if th := tokens.Theme(); th != nil {
		if s.th != th || s.previewTheme == nil {
			// The code stands on the fill of the window, not on that of a page.
			s.previewTheme = ui.WindowTokens(tokens).Theme()
		}
		s.th = th
		s.icons.ApplyTheme(th)
		if s.previewSrc != nil && s.previewSrc.Theme() != s.previewTheme {
			s.previewSrc.SetTheme(s.previewTheme)
		}
	}
	s.queryField.SetTokens(tokens)
	if s.replaceField != nil {
		s.replaceField.SetTokens(tokens)
		s.fillReplace()
	}
	s.folderField.SetTokens(tokens)
	s.filesField.SetTokens(tokens)
	s.scopeToggle.SetTokens(tokens)
	s.syncScope()
	s.caseToggle.SetTokens(tokens)
	s.wordToggle.SetTokens(tokens)
	s.regexToggle.SetTokens(tokens)
	s.status.SetTokens(tokens)
	s.list.SetTokens(tokens)
	s.scrollbar.SetTokens(tokens)
	if s.actions != nil {
		s.actions.SetTokens(tokens)
	}
	if s.replaceActions != nil {
		s.replaceActions.SetTokens(tokens)
	}
	if s.divider != nil {
		s.divider.SetTokens(tokens)
		s.scopeSplit.SetTokens(tokens)
	}
	if s.queryField != nil && s.queryField.field != nil {
		s.queryField.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	}
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the search for a finger on a phone, or for a mouse.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.setPhone(ctx.Phone())
	s.syncMarks()
	if s.phone {
		s.layoutPhone(ctx, r)
		return
	}
	s.layoutDesktop(ctx, r)
}

// Paint fills the window and draws what is not a control.
func (s *Screen) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	r := s.Bounds()
	if s.tokens == nil {
		return
	}
	bg := s.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	ox, oy := originX+r.X, originY+r.Y
	if !s.phone {
		s.paintDesktop(buf, ox, oy)
	} else if !s.replaceBox.Empty() {
		ui.PaintRoundedRect(buf, ox, oy, s.replaceBox, ui.FilterSurface(s.tokens), bg, s.tokens)
	}
	if state, ok := s.emptyState(); ok && !s.emptyRect.Empty() {
		state.Paint(buf, ox, oy, s.emptyRect, s.tokens, bg, s.phone)
	}
}

// Handle lets the current result row's selection header handle input.
func (s *Screen) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	return s.list.list.SelectionHeader().Handle(ctx, event, s.selectionRow)
}

func (s *Screen) handleSearchKey(ctx ui.EventContext, key tea.KeyPressMsg) (ui.EventResult, bool) {
	if ui.IsReplaceAllChord(key) && s.mode == ModeReplace {
		return s.HandleAction(ctx, ui.Action{ID: "find.replace.all"}), true
	}
	var action string
	switch key.String() {
	case "alt+c":
		action = "find.toggle-case"
	case "alt+w":
		action = "find.toggle-word"
	case "alt+r", "ctrl+r":
		action = "find.toggle-regex"
	}
	if action != "" {
		return s.HandleAction(ctx, ui.Action{ID: action}), true
	}
	return ui.EventResult{}, false
}
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "find.open":
		return ui.EventResult{Handled: true, Cmd: s.openSelected()}
	case "find.close":
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CloseMsg{Screen: s} }}
	case "find.toggle-case":
		s.caseSensitive = !s.caseSensitive
		s.caseToggle.SetChecked(s.caseSensitive)
		return ui.EventResult{Handled: true, Cmd: s.ScheduleSearch(), Invalidate: ui.InvalidatePaint}
	case "find.toggle-regex":
		s.regex = !s.regex
		s.regexToggle.SetChecked(s.regex)
		return ui.EventResult{Handled: true, Cmd: s.ScheduleSearch(), Invalidate: ui.InvalidatePaint}
	case "find.toggle-word":
		s.wholeWord = !s.wholeWord
		s.wordToggle.SetChecked(s.wholeWord)
		return ui.EventResult{Handled: true, Cmd: s.ScheduleSearch(), Invalidate: ui.InvalidatePaint}
	case "find.toggle-scope":
		s.scopeShown = !s.scopeShown
		s.syncScope()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "find.replace.one":
		return ui.EventResult{Handled: true, Cmd: s.replaceSelected(), Invalidate: ui.InvalidatePaint}
	case "find.replace.all":
		return ui.EventResult{Handled: true, Cmd: s.replaceAll(), Invalidate: ui.InvalidatePaint}
	case "actionbar.exit.backward":
		if len(s.results) > 0 {
			s.focusID(ListID)
		} else if s.scopeOpen() {
			s.focusID(FilesID)
		} else if s.mode == ModeReplace {
			s.focusID(ReplaceID)
		} else {
			s.focusID(QueryID)
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "actionbar.exit.forward":
		s.focusID(QueryID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "find.focus.query":
		s.focusID(QueryID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "find.focus.list":
		if s.scopeOpen() {
			s.focusID(FolderID)
		} else if len(s.results) > 0 {
			s.focusID(ListID)
		} else {
			s.focusID(ActionsID)
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case ui.ActionSplitResize:
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	return ui.EventResult{Action: &action}
}
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: s.mode.Title(), Selected: len(s.results) > 0}
}

type findQuery struct {
	ui.Base
	field *ui.SearchField
	owner *Screen
}

// TextEditor is the text of the field: clipboard commands and the keyboard of a
// phone act on it.
func (q *findQuery) TextEditor() ui.TextClipboardTarget { return ui.TextClipboardTargetIn(q.field) }

func (q *findQuery) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return q.field.Measure(ctx, cs)
}
func (q *findQuery) Layout(ctx ui.LayoutContext, r ui.Rect) {
	q.SetBounds(r)
	q.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (q *findQuery) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	q.field.Paint(buf, ox+q.Bounds().X, oy+q.Bounds().Y, ctx)
}
func (q *findQuery) Semantics() ui.Semantics       { return q.field.Semantics() }
func (q *findQuery) SetTokens(tokens *ui.TokenSet) { q.field.SetTokens(tokens) }

func (s *Screen) focusFirstResult() ui.EventResult {
	if len(s.rows) > 0 {
		s.selectRow(s.firstMatchRow())
		s.list.list.EnsureSelectedVisible()
		s.focusID(ListID)
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

func (q *findQuery) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if q.owner == nil {
		return q.field.Handle(ctx, evt)
	}
	if evt.IsKey() {
		key := evt.Key
		if result, handled := q.owner.handleSearchKey(ctx, key); handled {
			return result
		}
		// Query history: Ctrl+P/Ctrl+N always browse; bare Up/Down join in
		// only when they cannot mean result navigation (empty field or an
		// active history browse).
		browsing := q.owner.HistoryBrowsing()
		switch {
		case key.String() == "ctrl+p":
			return q.owner.historyStep(1)
		case key.String() == "ctrl+n":
			return q.owner.historyStep(-1)
		case key.Code == tea.KeyUp && key.Mod == 0 && (browsing || strings.TrimSpace(q.field.Value()) == ""):
			return q.owner.historyStep(1)
		case key.Code == tea.KeyDown && key.Mod == 0 && browsing:
			return q.owner.historyStep(-1)
		case (key.Code == tea.KeyDown || key.Code == tea.KeyUp) && key.Mod == 0:
			return q.owner.focusFirstResult()
		}
		switch key.Code {
		case tea.KeyEsc:
			if q.owner.mode != ModeFiles && q.field.Edit().HasSelection() {
				return q.applyFilter(ctx, evt)
			}
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CloseMsg{Screen: q.owner} }}
		case tea.KeyEnter:
			return ui.EventResult{Handled: true, Cmd: q.owner.openSelected()}
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
			q.owner.focusID(ListID)
			result := q.owner.list.Handle(ui.EventContext{Focused: true}, evt)
			result.Invalidate |= ui.InvalidateFocus | ui.InvalidatePaint
			return result
		case tea.KeyTab:
			if key.Mod.Contains(tea.ModShift) {
				q.owner.focusID(ActionsID)
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
			}
			if q.owner.mode == ModeReplace {
				q.owner.focusID(ReplaceID)
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
			}
			if q.owner.scopeOpen() {
				q.owner.focusID(FolderID)
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
			}
			if len(q.owner.results) > 0 {
				return q.owner.focusFirstResult()
			}
			q.owner.focusID(ActionsID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	return q.applyFilter(ctx, evt)
}
func (q *findQuery) applyFilter(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	before := q.field.Value()
	result := q.field.Handle(ctx, evt)
	if q.field.Value() != before {
		q.owner.histIdx = -1
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
		result.Cmd = combineFindCmd(result.Cmd, q.owner.queryChanged())
	}
	return result
}

type replaceQuery struct {
	ui.Base
	field *ui.TextField
	owner *Screen
}

// TextEditor is the text of the field: clipboard commands and the keyboard of a
// phone act on it.
func (q *replaceQuery) TextEditor() ui.TextClipboardTarget { return ui.TextClipboardTargetIn(q.field) }

func (q *replaceQuery) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return q.field.Measure(ctx, cs)
}
func (q *replaceQuery) Layout(ctx ui.LayoutContext, r ui.Rect) {
	q.SetBounds(r)
	q.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (q *replaceQuery) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	q.field.Paint(buf, ox+q.Bounds().X, oy+q.Bounds().Y, ctx)
}
func (q *replaceQuery) Semantics() ui.Semantics       { return q.field.Semantics() }
func (q *replaceQuery) SetTokens(tokens *ui.TokenSet) { q.field.SetTokens(tokens) }
func (q *replaceQuery) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if q.owner == nil {
		return q.field.Handle(ctx, evt)
	}
	if evt.IsKey() {
		key := evt.Key
		if result, handled := q.owner.handleSearchKey(ctx, key); handled {
			return result
		}
		switch key.Code {
		case tea.KeyEsc:
			if q.field.Edit().HasSelection() {
				return q.field.Handle(ctx, evt)
			}
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CloseMsg{Screen: q.owner} }}
		case tea.KeyEnter:
			return q.owner.HandleAction(ctx, ui.Action{ID: "find.replace.one"})
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
			q.owner.focusID(ListID)
			result := q.owner.list.Handle(ui.EventContext{Focused: true}, evt)
			result.Invalidate |= ui.InvalidateFocus | ui.InvalidatePaint
			return result
		case tea.KeyTab:
			if key.Mod.Contains(tea.ModShift) {
				q.owner.focusID(QueryID)
			} else {
				q.owner.focusID(ReplaceActionsID)
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	return q.field.Handle(ctx, evt)
}

type findList struct {
	ui.Base
	list          *ui.VirtualList
	owner         *Screen
	lastClick     int
	lastClickTime time.Time
}

func (l *findList) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return l.list.Measure(ctx, cs)
}
func (l *findList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	l.SetBounds(r)
	l.list.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (l *findList) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	l.list.Paint(buf, ox+l.Bounds().X, oy+l.Bounds().Y, ctx)
}
func (l *findList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if l.owner == nil {
		return l.list.Handle(ctx, evt)
	}
	if result, ok := l.list.HandleGroup(ctx, evt); ok {
		if result.Action != nil {
			item := result.Action.Payload.(ui.VirtItem)
			row := item.Payload.(displayRow)
			msg := MenuMsg{OpenMsg{Screen: l.owner, Generation: l.owner.generation, Match: l.owner.results[row.result]}}
			result.Action = nil
			result.Cmd = func() tea.Msg { return msg }
		} else if evt.Kind == ui.EventMouseClick {
			l.owner.selectRow(l.list.SelectedIndex())
		}
		result.Invalidate |= ui.InvalidateLayout // the replace button counts the checks
		return result
	}
	if evt.IsKey() {
		key := evt.Key
		if result, handled := l.owner.handleSearchKey(ctx, key); handled {
			return result
		}
		switch key.Code {
		case tea.KeyEsc:
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CloseMsg{Screen: l.owner} }}
		case tea.KeyEnter:
			if row, ok := l.owner.rowAt(l.owner.selRow); ok && row.kind == rowHeader {
				l.owner.toggleGroup(row.group)
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
			}
			return ui.EventResult{Handled: true, Cmd: l.owner.openSelected()}
		case tea.KeyLeft:
			return l.owner.collapseAtSelection()
		case tea.KeyRight:
			return l.owner.expandAtSelection()
		case tea.KeyTab:
			if key.Mod.Contains(tea.ModShift) {
				if l.owner.scopeOpen() {
					l.owner.focusID(FilesID)
				} else if l.owner.mode == ModeReplace {
					l.owner.focusID(ReplaceID)
				} else {
					l.owner.focusID(QueryID)
				}
			} else {
				l.owner.focusID(PreviewID)
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd:
			if key.Code == tea.KeyUp && key.Mod == 0 && (l.owner.selRow == 0 || l.owner.selRow == l.owner.firstMatchRow()) {
				l.owner.FocusQuery()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
			}
			old := l.list.SelectedIndex()
			result := l.list.Handle(ctx, evt)
			if l.list.SelectedIndex() != old {
				l.owner.selectRow(l.list.SelectedIndex())
			}
			return result
		default:
			if key.Text != "" && !key.Mod.Contains(tea.ModCtrl) && !key.Mod.Contains(tea.ModAlt) {
				l.owner.focusID(QueryID)
				return l.owner.queryField.applyFilter(ui.EventContext{Focused: true}, evt)
			}
		}
	}
	if evt.Kind == ui.EventCustom {
		if _, ok := evt.Custom.(tea.PasteMsg); ok {
			l.owner.focusID(QueryID)
			return l.owner.queryField.applyFilter(ui.EventContext{Focused: true}, evt)
		}
	}
	result := l.list.Handle(ctx, evt)
	if row, ok := l.owner.rowAt(l.list.SelectedIndex()); l.owner.mode == ModeFiles || l.owner.phone && ok && row.kind == rowMatch {
		if evt.Kind == ui.EventMouseMotion && evt.MouseMotion.Button == tea.MouseNone {
			if item, ok := l.list.ItemAtViewportRow(ctx.LocalY); ok {
				if !l.owner.phone {
					l.owner.selectRow(item.Payload.(displayRow).result)
				}
			}
		}
		if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && result.Action != nil {
			l.owner.selectRow(l.list.SelectedIndex())
		}
		return result
	}
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && result.Action != nil {
		index := l.list.SelectedIndex()
		if row, ok := l.owner.rowAt(index); ok && row.kind == rowHeader {
			// A header click toggles the group immediately: no double-click
			// arming, no open action.
			l.owner.selectRow(index)
			l.owner.toggleGroup(row.group)
			l.lastClick, l.lastClickTime = -1, time.Time{}
			result.Action = nil
			result.Invalidate |= ui.InvalidatePaint
			return result
		}
		now := time.Now()
		if l.lastClick != index || now.Sub(l.lastClickTime) > 400*time.Millisecond {
			l.lastClick, l.lastClickTime = index, now
			result.Action = nil
			if index >= 0 && index < len(l.owner.rows) {
				l.owner.selectRow(index)
			}
		}
	}
	return result
}
func (l *findList) Semantics() ui.Semantics       { return l.list.Semantics() }
func (l *findList) SetTokens(tokens *ui.TokenSet) { l.list.SetTokens(tokens) }

func combineFindCmd(first, second tea.Cmd) tea.Cmd {
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return tea.Batch(first, second)
}

type previewPane struct {
	ui.Base
	owner *Screen
}

func (p *previewPane) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}
func (p *previewPane) Layout(_ ui.LayoutContext, r ui.Rect) {
	if p.Bounds() != r {
		p.CancelPointerCapture()
	}
	p.SetBounds(r)
}
func (p *previewPane) SetTokens(*ui.TokenSet) {}
func (p *previewPane) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	r := p.Bounds()
	if r.Empty() {
		return
	}
	ed := p.owner.previewSrc
	if ed == nil {
		writeClipped(buf, originX+r.X, originX+r.X+r.W, originY+r.Y, p.owner.previewNotice,
			p.owner.tokens.Color(ui.ColorMuted), p.owner.tokens.Color(ui.ColorPopupBg), 0)
		return
	}
	w, h := r.W, r.H
	if p.owner.previewSurf == nil || p.owner.previewSurf.Width() != w || p.owner.previewSurf.Height() != h {
		p.owner.previewSurf = surface.NewSurface("fif-preview", w, h, cell.TransparentBlank())
	}
	p.owner.previewSurf.Buffer().Clear()
	wctx := ui.PaintContext{Theme: p.owner.previewTheme}
	ed.Render(p.owner.previewSurf, wctx)
	surface.BlitOpaque(buf, originX+r.X, originY+r.Y, p.owner.previewSurf.Buffer())
}
func (p *previewPane) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	ed := p.owner.previewSrc
	if ed == nil {
		return ui.EventResult{}
	}
	var msg tea.Msg
	switch evt.Kind {
	case ui.EventCustom:
		if _, ok := evt.Custom.(editor.PointerScrollMsg); !ok {
			return ui.EventResult{}
		}
		msg = evt.Custom
	case ui.EventKey:
		if evt.Key.Code == tea.KeyTab {
			if evt.Key.Mod.Contains(tea.ModShift) {
				p.owner.focusID(ListID)
			} else {
				p.owner.focusID(ActionsID)
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if evt.Key.Code == tea.KeyEsc {
			if ed.HasSelection() {
				return ui.EventResult{Handled: true, Cmd: ed.HandleEvent(evt.Key), Invalidate: ui.InvalidatePaint}
			}
			return p.owner.HandleAction(ctx, ui.Action{ID: "find.close"})
		}
		if ui.IsCopyChord(evt.Key) && ed.HasSelection() {
			return ui.EventResult{Handled: true, Cmd: ctx.CopyText(ed.SelectedText())}
		}
		msg = evt.Key
	case ui.EventMouseClick:
		m := evt.MouseClick
		m.X, m.Y = ctx.LocalX, ctx.LocalY
		msg = m
	case ui.EventMouseMotion:
		m := evt.MouseMotion
		m.X, m.Y = ctx.LocalX, ctx.LocalY
		msg = m
	case ui.EventMouseRelease:
		m := evt.MouseRelease
		m.X, m.Y = ctx.LocalX, ctx.LocalY
		msg = m
	case ui.EventMouseWheel:
		m := evt.MouseWheel
		ed.SetWheelRows(evt.WheelRows())
		m.X, m.Y = ctx.LocalX, ctx.LocalY
		msg = m
	default:
		return ui.EventResult{}
	}
	cmd := ed.HandleEvent(msg)
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && evt.MouseClick.Mod == 0 {
		if pos, ok := ed.DoubleClickPosition(); ok {
			line := ed.LineText(pos.Line)
			pos.Col = utf8.RuneCountInString(line[:editor.VisualColToByteOffset(line, pos.Col, ed.TabWidth())])
			match := fileio.ProjectSearchMatch{Path: ed.FilePath(), NameOnly: true, LineText: line}
			open := OpenMsg{Screen: p.owner, Generation: p.owner.generation, Match: match, Position: &pos}
			cmd = func() tea.Msg { return open }
		}
	}
	return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidatePaint}
}

func (p *previewPane) CancelPointerCapture() {
	if p.owner.previewSrc != nil {
		p.owner.previewSrc.CancelPointerCapture()
	}
}

// HasActiveSelection reports whether the mounted source preview has a range.
func (p *previewPane) HasActiveSelection() bool {
	return p.owner.previewSrc != nil && p.owner.previewSrc.HasSelection()
}

// ClearCopySelection dismisses the source range without closing the preview.
func (p *previewPane) ClearCopySelection() {
	if ed := p.owner.previewSrc; ed != nil {
		ed.ClearSelection()
	}
}

// SelectionForCopy returns the exact source range from the preview editor.
func (p *previewPane) SelectionForCopy(_, _ int) string {
	if !p.HasActiveSelection() {
		return ""
	}
	return p.owner.previewSrc.SelectedText()
}

func (p *previewPane) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Preview"}
}

var _ ui.Component = (*Screen)(nil)
var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)

func matchID(r fileio.ProjectSearchMatch) string {
	return fmt.Sprintf("match:%s:%d:%d:%d:%d", r.Path, r.Line, r.Column, r.EndLine, r.EndColumn)
}

// MatchAtRow checks the exact result identity in viewport coordinates.
func (s *Screen) MatchAtRow(match fileio.ProjectSearchMatch, y int) bool {
	item, ok := s.list.list.ItemAtViewportRow(y)
	return ok && item.ID == matchID(match)
}

// ActionMatches returns exact targets within the displayed search generation.
func (s *Screen) ActionMatches(open OpenMsg) ([]fileio.ProjectSearchMatch, []ui.ContextMenuItem) {
	if !s.AcceptsSearch(open.Screen, open.Generation) || s.loading {
		return nil, nil
	}
	id := matchID(open.Match)
	var matches []fileio.ProjectSearchMatch
	for _, row := range s.list.list.ActionRows(id) {
		matches = append(matches, s.results[row.Payload.(displayRow).result])
	}
	return matches, s.list.list.SelectionItems(id)
}
