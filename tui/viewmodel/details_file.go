package viewmodel

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/screens/details"
	"crude/tui/screens/termdock"
	"crude/tui/window"
	"crude/workspace/gitrepo"
)

type detailsFileTarget struct {
	tab        window.TabID
	path, kind string
	ed         *editor.Editor
}

type detailsFile struct {
	target                    detailsFileTarget
	size                      int64
	changed                   time.Time
	commit                    gitrepo.CommitSummary
	revision, disk            uint64
	head                      string
	requested, git, connected bool
	symbols                   []outlineRow
}

func (t detailsFileTarget) valid() bool { return t.tab != 0 || t.path != "" }

func (m *App) currentDetailsFile() detailsFileTarget {
	if m.Win == nil {
		return detailsFileTarget{}
	}
	if p := m.details.pick; p != nil && p.file != "" {
		return detailsFileTarget{path: p.file, kind: "File"}
	}
	tab := m.detailsTab()
	if tab == nil {
		return detailsFileTarget{}
	}
	f := detailsFileTarget{tab: tab.ID, path: tab.Resource.ID}
	switch {
	case isImageTab(tab):
		f.kind = "Picture"
		if isAttachmentWindowPath(f.path) {
			f.path = ""
		}
	case isModelTab(tab):
		f.kind = "3D model"
	case isPDFTab(tab):
		f.kind = "PDF"
	case isLargeTab(tab):
		f.kind = "Text file"
	case m.isEditorTabTitle(tab.Title):
		f.ed = m.editorForTab(tab.ID)
		if f.ed == nil || !f.ed.IsOpen() {
			return detailsFileTarget{}
		}
		f.path = f.ed.FilePath()
		if m.panes.layout != nil {
			if v := m.panes.layout.views[tab.ID]; v != nil && v.notebook != nil && !v.notebookSource {
				f.kind = "Notebook"
			}
		}
	default:
		return detailsFileTarget{}
	}
	return f
}

func (m *App) detailsSubjectChanged() bool {
	return m.detailsPickExpired() || m.detailsChatChanged() || m.currentDetailsFile() != m.details.file.target || m.currentDetailsOther() != m.details.other
}

func (m *App) fileDetails(now time.Time) details.Data {
	f := &m.details.file
	t := f.target
	data := details.Data{Subject: fmt.Sprintf("file:%d:%s:%s", t.tab, t.kind, t.path), Subtitle: t.kind}
	if tab := m.detailsTab(); tab != nil {
		data.Title = tab.DisplayTitle
	}
	if t.tab == 0 {
		data.Subtitle = editor.DetectLanguageName(t.path)
	}
	var rows detailRows
	size, changed := f.size, f.changed
	var status filetree.GitStatus
	if t.path != "" {
		data.Title = filepath.Base(t.path)
		if m.details.nerd {
			data.Icon, _ = m.rootHost.Tokens().FileIcon(t.path)
		}
		folder := filepath.Dir(t.path)
		rows = append(rows, details.Row{ID: "folder", Label: "Folder", Value: folder, Path: true, Action: clientPathWithinRoot(m.ws.RootPath(), folder)})
		if m.Tree != nil && m.Tree.Model != nil {
			if n := m.Tree.Model.NodeByPath(t.path); n != nil {
				status = n.GitStatus
				if !n.ModTime.IsZero() && !n.ModTime.Before(changed) {
					size, changed = n.Size, n.ModTime
				}
			}
		}
	}
	var dimensions string
	if m.panes.imageView(t.tab) != nil {
		state := &m.panes.layout.views[t.tab].imageState
		if state.snapshot != nil {
			size = int64(state.snapshot.size)
		}
		if img := state.decoded.Pixels; img != nil {
			b := img.Bounds()
			dimensions = fmt.Sprintf("%d × %d", b.Dx(), b.Dy())
		}
	}
	if large := m.panes.largeView(t.tab); large != nil {
		size = large.Doc().Len()
	}
	if size > 0 {
		rows.add("size", "Size", rendering.FormatBytes(size), false)
	}
	rows.add("changed", "Changed", detailTime(changed, now), false)
	if pdf := m.panes.pdfView(t.tab); pdf != nil {
		if n := len(pdf.Info().Pages); n > 0 {
			rows.add("pages", "Pages", strconv.Itoa(n), false)
		}
	}
	rows.add("dimensions", "Dimensions", dimensions, false)
	if t.kind != "" {
		rows.group(&data, "")
		return data
	}
	ed := t.ed
	if t.path == "" {
		data.Title = ed.BaseTitle()
	}
	data.Subtitle = ed.LanguageName() + ", " + gitCountNoun(ed.LineCount(), "line")
	rows.add("encoding", "Encoding", ed.DocumentState().Encoding.Label(), !ed.ReadOnly() && (t.path == "" || m.editor.live[ed.Primary()] != nil))
	if ed.LineCount() > 1 {
		ending := "LF"
		if next := ed.LineOffset(1); next >= 2 && ed.SourceBytes()[next-2] == '\r' {
			ending = "CRLF"
		}
		rows.add("ends", "Line ends", ending, false)
	}
	rows.add("indentation", "Indentation", ed.Indentation().Label(), true)
	rows.group(&data, "")
	errors, warnings, info := ed.DiagnosticCounts()
	var counts []string
	for i, n := range []int{errors, warnings, info} {
		if n > 0 {
			counts = append(counts, gitCountNoun(n, []string{"error", "warning", "note"}[i]))
		}
	}
	if len(counts) > 0 {
		rows.add("problems", "Problems", strings.Join(counts, ", "), t.path != "" && clientPathWithinRoot(m.ws.RootPath(), t.path))
		rows.group(&data, "")
	}
	if m.editorHasGit(ed) {
		rows.add("status", "Status", detailGitStatus(status, f.commit.Hash != ""), false)
		if c := f.commit; c.Hash != "" {
			text := agentLine(c.Author)
			if age := usedAgo(c.When, now); age != "" {
				text += ", " + age
			}
			rows.add("commit", "Last change", strings.TrimSuffix(text+": "+agentLine(c.Subject), ": "), true)
		}
		rows = append(rows, details.Row{ID: "history", Label: "History of this file", Action: true}, details.Row{ID: "blame", Label: "Blame", Action: true})
		rows.group(&data, "Git")
	}
	if ed.Revision() == f.revision && len(f.symbols) > 0 {
		current := -1
		for i, item := range f.symbols {
			sym := item.Sym
			if ed.CursorLine() >= sym.Line && ed.CursorLine() <= max(sym.Line, sym.EndLine) {
				current = i
			}
		}
		for i, item := range f.symbols {
			name := agentLine(item.Sym.Name)
			if name == "" {
				continue
			}
			row := details.Row{ID: "symbol:" + strconv.Itoa(i), Label: name, Value: name,
				Depth: item.Depth, Current: i == current, Compact: true, Action: true}
			if m.details.nerd {
				row.Icon = editor.SymbolKindIcon(item.Sym.Kind)
			}
			rows = append(rows, row)
		}
		rows.group(&data, "Outline")
	}
	return data
}

func detailGitStatus(s filetree.GitStatus, tracked bool) string {
	switch s {
	case filetree.GitModified:
		return "Modified"
	case filetree.GitUntracked:
		return "Untracked"
	case filetree.GitStaged:
		return "Staged"
	case filetree.GitDeleted:
		return "Deleted"
	case filetree.GitConflicted:
		return "Conflict"
	case filetree.GitRenamed:
		return "Renamed"
	}
	if tracked {
		return "Unchanged"
	}
	return ""
}

func (m *App) detailsFolder(folder string) tea.Cmd {
	if !sameWorkspaceRoot(folder, m.ws.RootPath()) {
		return m.beginUserTreeReveal(folder, m.paneOwner(0, m.Win.ActiveGroup()))
	}
	m.setActivity(activityFiles, true)
	m.pauseTreePathSearch(m.tree.screen)
	m.tree.screen.ClearPathSearch()
	m.Tree.Model.GoToTop()
	m.setFocusTree()
	m.rootHost.MarkLayout()
	return nil
}

func (m *App) fileDetailAction(id string) tea.Cmd {
	f := m.details.file
	ed := f.target.ed
	if id == "folder" {
		m.detailsDestination()
		return m.detailsFolder(filepath.Dir(f.target.path))
	}
	if ed != nil && m.EditorState.Editor != ed && m.editorForTab(f.target.tab) == ed && m.Win.IndexOf(f.target.tab) >= 0 {
		m.Win.SwitchTo(m.Win.IndexOf(f.target.tab))
		m.handleTabSwitch()
	}
	if ed == nil || m.EditorState.Editor != ed {
		return nil
	}
	switch id {
	case "encoding":
		return m.openEncodingMenuAt(ed, m.detailAnchor(id))
	case "indentation":
		return m.openIndentationMenuAt(ed, m.detailAnchor(id))
	case "blame":
		m.detailsDestination()
		m.toggleEditorBlame(ed)
		m.unfocus()
	case "history":
		m.detailsDestination()
		return m.resolveEditorGit(ed, gitrepo.CommitSummary{}, m.editorFileHistory)
	case "commit":
		if f.commit.Hash != "" {
			m.detailsDestination()
			return m.resolveEditorGit(ed, f.commit, nil)
		}
	case "problems":
		m.detailsDestination()
		if !m.panelShown(termdock.PanelProblems) {
			m.toggleWorkspacePanel(termdock.PanelProblems)
		} else if !m.revealPlacedPanel(termdock.PanelProblems) {
			m.setTermDockFocused(true)
		}
		m.syncProblemsPanel()
		if screen := m.problems.screen; screen != nil {
			screen.RevealFile(ed.FilePath())
			m.rootHost.MarkLayout()
		}
	default:
		if suffix, ok := strings.CutPrefix(id, "symbol:"); ok && ed.Revision() == f.revision {
			if i, err := strconv.Atoi(suffix); err == nil && i >= 0 && i < len(f.symbols) {
				m.detailsDestination()
				m.unfocus()
				m.jumpToSymbol(f.symbols[i].Sym)
			}
		}
	}
	return nil
}
