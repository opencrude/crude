package viewmodel

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/screens/findinfiles"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/tui/wm"
	"crude/workspace/fileio"
	"crude/workspace/pathbrowse"
)

const findInFilesWindowID = "find-in-files"
const replaceInFilesWindowID = "replace-in-files"

func (m *App) searchRowMenuAt(window *wm.FloatingWindow, mouse tea.Mouse) *ui.ContextMenuState {
	search := m.find.inFiles
	if search == nil || window != m.overlayHost.Window(overlayForProjectSearch(search.Mode())) {
		return nil
	}
	frame, ok := window.Content.(*ui.WindowFrameWidget)
	if !ok || frame.Body() != search {
		return nil
	}
	rect, mounted := frame.Host().ScreenRect(search.ID())
	x, y := window.Position()
	if !mounted {
		return nil
	}
	open, ok := search.ResultAt(mouse.X-x-rect.X, mouse.Y-y-rect.Y)
	if !ok {
		return nil
	}
	return m.searchResultMenu(open)
}
func (m *App) openSearchRowMenu(open findinfiles.OpenMsg, menu *ui.ContextMenuState) tea.Cmd {
	s := m.find.inFiles
	if s == nil || open.Screen != s {
		return nil
	}
	window := m.overlayHost.Window(overlayForProjectSearch(s.Mode()))
	if window == nil {
		return nil
	}
	frame, ok := window.Content.(*ui.WindowFrameWidget)
	if !ok || frame.Body() != s {
		return nil
	}
	rect, ok := frame.Host().ScreenRect(findinfiles.ListID)
	if !ok {
		return nil
	}
	x, y := window.Position()
	rect.X += x
	rect.Y += y
	return m.openRowMenu(rect, func(y int) bool { return s.MatchAtRow(open.Match, y) }, menu)
}

func (m *App) searchResultMenu(open findinfiles.OpenMsg) *ui.ContextMenuState {
	search := m.find.inFiles
	if search == nil {
		return nil
	}
	matches, selection := search.ActionMatches(open)
	if len(matches) == 0 {
		return nil
	}
	current := func() bool {
		return m.find.inFiles == search && search.AcceptsSearch(open.Screen, open.Generation)
	}
	items := []ui.ContextMenuItem{
		{Label: "Open", Mark: m.menuMark(ui.OpenFileIcon), Action: func() {
			if current() {
				m.runDetachedAsyncCmd(m.openSearchLocation(open.Match, nil))
			}
		}},
		{Label: "Copy path", Mark: m.menuMark(ui.CopyIcon), Action: func() {
			if current() {
				m.copyToClipboard(open.Match.Path)
			}
		}},
		m.desktopRevealItem(open.Match.Path, false),
		m.openInTerminalItem(open.Match.Path, false),
	}
	if len(matches) > 1 {
		type location struct {
			path string
			line int
		}
		var paths, lines []string
		seenPaths := map[string]bool{}
		seenLines := map[location]bool{}
		replaceable := false
		for _, match := range matches {
			if !seenPaths[match.Path] {
				paths = append(paths, match.Path)
				seenPaths[match.Path] = true
			}
			// Copy source lines, not one copy of the line per occurrence.
			// Replacement still uses all selected spans.
			at := location{match.Path, match.Line}
			if match.LineText != "" && !seenLines[at] {
				lines = append(lines, strings.TrimRight(match.LineText, "\r\n"))
				seenLines[at] = true
			}
			replaceable = replaceable || fileio.ReplaceableMatch(match)
		}
		items = []ui.ContextMenuItem{{Label: "Open files", Mark: m.menuMark(ui.OpenFileIcon), Action: func() {
			if current() {
				m.runDetachedAsyncCmd(m.openPaneFiles(paths, m.Win.ActiveGroup()))
			}
		}}, {Label: "Copy paths", Mark: m.menuMark(ui.CopyIcon), Action: func() {
			if current() {
				m.copyToClipboard(strings.Join(paths, "\n"))
			}
		}}}
		if len(lines) > 0 {
			items = append(items, ui.ContextMenuItem{Label: "Copy matching lines", Mark: m.menuMark(ui.CopyIcon), Action: func() {
				if current() {
					m.copyToClipboard(strings.Join(lines, "\n"))
				}
			}})
		}
		if search.Mode() == findinfiles.ModeReplace && replaceable {
			req := findinfiles.ReplaceMsg{Screen: search, Generation: open.Generation, Matches: matches, Query: search.Query(), Replacement: search.Replacement(), Options: search.Options()}
			items = append(items, ui.ContextMenuItem{Label: "Replace selected…", Mark: m.menuMark(ui.ReplaceIcon), Action: func() {
				if current() {
					m.runDetachedAsyncCmd(m.applyProjectReplace(req))
				}
			}})
		}
	}
	for i := range selection {
		act := selection[i].Action
		selection[i].Action = func() {
			if current() {
				act()
				search.ChecksChanged()
				m.markProjectSearchDirty()
			}
		}
	}
	return &ui.ContextMenuState{Title: "Search result", Sections: []ui.ContextMenuSection{{Items: items}, m.selectionSection(selection)}}
}

func overlayForProjectSearch(mode findinfiles.Mode) ui.OverlayID {
	if mode == findinfiles.ModeReplace {
		return ui.OverlayReplaceInFiles
	}
	return ui.OverlayFindInFiles
}

// toggleGoToFile is the Go to File command.
func (m *App) toggleGoToFile() (tea.Model, tea.Cmd) {
	model, cmd := m.toggleProjectSearch(findinfiles.ModeFiles)
	m.find.fileLanding = goToFileLanding{}
	return model, cmd
}

// goToFileNamed opens Go to File with the words of another search.
func (m *App) goToFileNamed(name string) tea.Cmd {
	_, cmd := m.toggleGoToFile()
	search := m.find.inFiles
	if search == nil {
		return cmd
	}
	search.SetQuery(name)
	return tea.Batch(cmd, search.ScheduleSearch())
}

func (m *App) toggleFindInFiles() (tea.Model, tea.Cmd) {
	return m.toggleProjectSearch(findinfiles.ModeFind)
}

// findInFolder opens Find in Files for one folder of the tree.
func (m *App) findInFolder(path string) tea.Cmd {
	_, cmd := m.toggleProjectSearch(findinfiles.ModeFind)
	search := m.find.inFiles
	if search == nil {
		return cmd
	}
	folder := ""
	if path != m.ws.RootPath() {
		folder = m.treeRel(path)
	}
	search.SetScope(folder, search.Options().Files)
	search.SelectQuery()
	return tea.Batch(cmd, search.ScheduleSearch())
}

func (m *App) toggleReplaceInFiles() (tea.Model, tea.Cmd) {
	return m.toggleProjectSearch(findinfiles.ModeReplace)
}

// openGoToFile opens Go to File seeded with query. A landing line (one-based,
// zero for none) places every opened result at the cited line and column.
func (m *App) openGoToFile(query string, line, column int) tea.Cmd {
	_, cmd := m.toggleProjectSearch(findinfiles.ModeFiles)
	m.find.fileLanding = goToFileLanding{line: line, column: column, group: m.Win.ActiveGroup()}
	if m.find.inFiles == nil {
		return cmd
	}
	m.find.inFiles.SetOptions(false, false, false)
	m.find.inFiles.SetQuery(query)
	m.find.inFiles.SelectQuery()
	return tea.Batch(cmd, m.find.inFiles.ScheduleSearch())
}

// goToFileLanding is the cited position Go to File results open at.
type goToFileLanding struct {
	catalog      *pathbrowse.Catalog
	external     bool
	line, column int
	group        window.GroupID
}

func (m *App) toggleProjectSearch(mode findinfiles.Mode) (tea.Model, tea.Cmd) {
	if m.overlayHost == nil {
		return m, nil
	}
	overlay := overlayForProjectSearch(mode)
	root := m.ws.RootPath()
	if root == "" {
		root = "."
	}
	search := m.find.inFiles
	inside := false
	if fw := m.focusedPopup(); fw != nil {
		inside = fw.ID == findInFilesWindowID || fw.ID == replaceInFilesWindowID
	}
	if search != nil && (search.Mode() == findinfiles.ModeFiles) != (mode == findinfiles.ModeFiles) {
		// Go to File and Find in Files keep separate queries: close the other
		// one through its normal lifecycle, which keeps the Find draft.
		m.closeFindInFiles()
		search = m.find.inFiles
	}
	if search == nil {
		search = findinfiles.New(m.Theme)
		search.Open(root)
		search.SetQuery(m.find.searchDraft.query)
		if mode == findinfiles.ModeFiles {
			search.SetQuery("")
		}
		search.SetReplacement(m.find.searchDraft.replacement)
		opts := m.find.searchDraft.options
		search.SetOptions(opts.CaseSensitive, opts.WholeWord, opts.Regex)
		search.SetScope(opts.Folder, opts.Files)
	}
	seeded := false
	if mode != findinfiles.ModeFiles && !inside && m.EditorState != nil && m.EditorState.Editor != nil && m.EditorState.Editor.HasSelection() {
		query, regex := selectedSearchQuery(m.EditorState.Editor.SelectedText(), search.Regex())
		search.SetQuery(query)
		search.SetOptions(search.CaseSensitive(), search.WholeWord(), regex)
		seeded = true
	}
	if mode == findinfiles.ModeFiles {
		search.SetRecent(m.recentFiles())
	}
	search.SelectQuery()
	if m.overlayHost.IsOpen(overlay) {
		m.windowManager.FocusWindow(string(overlay))
		m.markProjectSearchDirty()
		if seeded {
			return m, search.ScheduleSearch()
		}
		return m, nil
	}
	// A mode transition remounts the same state/edit owners, without running
	// their close lifecycle or cancelling an otherwise valid search.
	m.find.inFiles = nil
	m.closeFindInFiles()
	search.SetMode(mode)

	w := max(68, min(m.width*84/100, 150))
	h := max(20, min(m.height*78/100, 46))
	if w > m.width-4 {
		w = max(30, m.width-4)
	}
	if h > m.height-4 {
		h = max(12, m.height-4)
	}
	title := mode.Title()
	frame := ui.NewWindowFrameWidget(
		m.Theme,
		ui.NewID(ui.RootID, string(overlay)+"-frame"),
		m.windowRole(),
		title,
		search,
		nil,
		true,
		w,
		h,
	)
	fw := wm.NewFloatingWindow(string(overlay), title, frame, w, h,
		wm.WithDecoration(true),
		wm.WithMovable(true),
		wm.WithResizable(true),
		wm.WithClosable(true),
		wm.WithFocusable(true),
		wm.WithMinSize(min(60, w), min(16, h)),
		wm.WithClickOutside(wm.ClickOutsideKeepRoute),
	)
	m.placeWindow(fw)
	search.SetFocusHandler(frame.Focus)
	search.SetLayoutHandler(frame.Host().MarkLayout)
	search.FocusQuery()
	searchCopy := search
	m.overlayHost.Open(overlay, fw, ui.DefaultOverlayPolicy(), func() {
		if m.find.inFiles != searchCopy {
			return
		}
		if searchCopy.Mode() != findinfiles.ModeFiles {
			m.find.searchDraft = projectSearchDraft{query: searchCopy.Query(), replacement: searchCopy.Replacement(), options: searchCopy.Options()}
		}
		m.find.fileLanding = goToFileLanding{}
		m.find.retireFileSearchPreview()
		m.ws.CancelProjectSearch()
		m.find.inFilesRequest = 0
		m.find.inFilesGen = 0
		if searchCopy != nil {
			searchCopy.Close()
		}
		m.find.inFiles = nil
	})
	m.find.inFiles = search
	var cmd tea.Cmd
	if search.Query() != "" && (seeded || search.Generation() == 0) {
		cmd = search.ScheduleSearch()
	}
	return m, cmd
}

// recentFiles are the files that Go to File offers before the first word: the
// visited ones, the last one first, then the other open ones. The file on the
// screen is not one of them.
func (m *App) recentFiles() []fileio.ProjectSearchMatch {
	paths := m.places.history.RecentPaths()
	current, _ := m.currentNavLocation()
	if m.Win != nil {
		for _, tab := range m.Win.Tabs() {
			if v := m.editorView(tab.ID); v != nil {
				paths = append(paths, v.Path)
			} else if isLargeTab(&tab) || isViewerTab(&tab) {
				paths = append(paths, tab.Resource.ID)
			}
		}
	}
	names := m.fileLabels().Paths
	seen := map[string]bool{"": true, current.Path: true}
	var files []fileio.ProjectSearchMatch
	for _, path := range paths {
		if !seen[path] {
			seen[path] = true
			files = append(files, fileio.ProjectSearchMatch{Path: path, RelativePath: names.Relative(path), NameOnly: true})
		}
	}
	return files
}

type projectSearchDraft struct {
	query, replacement string
	options            fileio.ProjectSearchOptions
}

func (m *App) closeFindInFiles() {
	if m.overlayHost == nil {
		return
	}
	m.overlayHost.Close(ui.OverlayFindInFiles)
	m.overlayHost.Close(ui.OverlayReplaceInFiles)
}

func (m *App) markProjectSearchDirty() {
	if m.windowManager == nil {
		return
	}
	for _, id := range []string{findInFilesWindowID, replaceInFilesWindowID} {
		if fw := m.windowManager.Window(id); fw != nil {
			fw.MarkContentDirty()
		}
	}
}

func (m *App) openSearchLocation(match fileio.ProjectSearchMatch, position *editor.Position) tea.Cmd {
	// Closing the window ends its landing; a chat reference's cited place
	// applies to the file name results it offered.
	landing := m.find.fileLanding
	m.closeFindInFiles()
	match.Path = m.chatFilePath(match.Path)
	group := m.Win.ActiveGroup()
	if landing.group != 0 {
		group = landing.group
	}
	if !m.Win.HasGroup(group) {
		return nil
	}
	m.unfocus()
	cmd := m.openPaneFilesChecked(context.Background(), []string{match.Path}, group, true)
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		message := cmd().(paneFilesOpenedMsg)
		// The worker resolves the core host's actual document identity. On a
		// Windows core it can have backslashes even if search returned slashes.
		if len(message.files) == 1 && message.files[0].err == nil {
			match.Path = message.files[0].path
		}
		message.landing = &match
		if position != nil {
			message.clickedSource = true
			message.filePosition = position
		} else if match.NameOnly && landing.line > 0 {
			message.filePosition = &editor.Position{Line: landing.line - 1, Col: max(0, landing.column-1)}
		}
		return message
	}
}

type catalogSearchRows struct {
	request findinfiles.SearchRequestMsg
	rows    []fileio.ProjectSearchMatch
	err     error
}

func (m *App) rankGoToFiles(request findinfiles.SearchRequestMsg, catalog *pathbrowse.Catalog) tea.Cmd {
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		files := make([]fileio.ProjectFile, 0, len(catalog.Entries))
		for _, entry := range catalog.Entries {
			if !entry.IsDir {
				files = append(files, fileio.ProjectFile{Path: entry.Path, Rel: entry.Relative})
			}
		}
		rows, err := fileio.SearchProjectFiles(ctx, files, request.Query, request.Options)
		return catalogSearchRows{request, rows, err}
	})
}
