package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/filepicker"
	"crude/workspace/document"
)

func TestExternalFileShortcutOpensAndSavesWithoutChangingWorkspace(t *testing.T) {
	parent := t.TempDir()
	project, path := filepath.Join(parent, "project"), filepath.Join(parent, "outside.txt")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), project)
	m := shell.app
	owner, pane := m.ws, m.Win.ActiveGroup()
	key := func(code rune, mod tea.KeyMod) {
		_, cmd := m.Update(tea.KeyPressMsg{Code: code, Mod: mod})
		runAppCommand(t, m, cmd)
		m.View()
	}
	key('o', tea.ModCtrl)
	if m.FilePicker == nil || !m.FilePicker.IsOpen() || m.FilePicker.Mode() != filepicker.ModeOpenFile {
		t.Fatal("Ctrl+O did not open the document picker")
	}
	wait := func(ready func() bool) { remoteJourneyUntil(t, []remoteJourneyShell{shell}, ready) }
	wait(func() bool { return !m.FilePicker.AsyncDirectoryLoading() })
	m.FilePicker.FocusTree()
	key(tea.KeyBackspace, 0)
	wait(func() bool { return !m.FilePicker.AsyncDirectoryLoading() && m.FilePicker.Current() == parent })
	m.FilePicker.FocusFilter()
	_, cmd := m.Update(tea.PasteMsg{Content: "outside.txt"})
	runAppCommand(t, m, cmd)
	wait(func() bool { return m.FilePicker.FocusedPath() == path })
	key(tea.KeyEnter, 0)
	wait(func() bool { return m.EditorState.ActiveView == path })
	ed := m.EditorState.Editor
	if m.ws != owner || m.Win.ActiveGroup() != pane || ed.Value() != "before" {
		t.Fatal("the file did not open in the original workspace and pane")
	}
	ed.InsertRune('!')
	key('s', tea.ModCtrl)
	wait(func() bool { return !ed.Modified() })
	if data, err := os.ReadFile(path); err != nil || string(data) != "!before" {
		t.Fatalf("external file = %q, %v", data, err)
	}
	other := filepath.Join(t.TempDir(), "report 2026.md")
	if err := os.WriteFile(other, []byte("# Notes"), 0600); err != nil {
		t.Fatal(err)
	}
	key('o', tea.ModCtrl)
	wait(func() bool { return !m.FilePicker.AsyncDirectoryLoading() })
	_, cmd = m.Update(tea.PasteMsg{Content: other})
	runAppCommand(t, m, cmd)
	key(tea.KeyEnter, 0)
	wait(func() bool { return m.EditorState.ActiveView == other })
	if m.EditorState.Tabs[path] == nil || m.ws != owner {
		t.Fatal("opening an absolute path replaced the first document or workspace")
	}
}

func TestLargeFileOffersRevealWithoutLaunchingFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "app release.exe")
	if err := os.WriteFile(path, []byte("MZ\x90\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, document.MaxBytes+1); err != nil {
		t.Fatal(err)
	}
	m := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root).app
	calls := recordDesktopLauncher(t, m)
	for _, width := range []int{120, 50} {
		paneJourneySize(m, width, 22)
		runAppCommand(t, m, m.openPaneFilesChecked(t.Context(), []string{filepath.Base(path)}, m.Win.ActiveGroup(), true))
		paint := paintedOperationIssue(t, m)
		if !strings.Contains(paint, "does not support") || strings.Contains(paint, "16 MiB") || !strings.Contains(paint, treeRevealLabel()) || m.activeLargeView() != nil {
			t.Fatalf("wrong binary explanation or missing reveal:\n%s", paint)
		}
		requireNoDesktopLaunch(t, calls)
		if width == 120 {
			rowJourneyKey(t, m, tea.KeyEnter)
			requireNoDesktopLaunch(t, calls)
			continue
		}
		rowJourneyKey(t, m, tea.KeyLeft)
		rowJourneyKey(t, m, tea.KeyEnter)
		if got := requireDesktopLaunch(t, calls, true); filepath.Clean(got) != path {
			t.Fatalf("revealed %q instead of %q", got, path)
		}
	}
}

func TestExternalMixedSelectionReportsEachFailure(t *testing.T) {
	dir := t.TempDir()
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), t.TempDir())
	m := shell.app
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	png := writeSizedImageFixture(t, dir, "photo.png", 12, 8)
	md := write("notes.md", "# Notes")
	svg := write("art.svg", svgDiagram)
	model := write("shape.obj", "v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n")
	notebook := writeNotebookFixture(t, t.TempDir(), "analysis.ipynb")
	paths := []string{write("bad.bin", "\x00binary\x00"), png, filepath.Join(dir, "gone.txt"), md, write("broken.png", "not an image"), model, svg, notebook}
	group := m.Win.ActiveGroup()
	runAppCommand(t, m, m.openPaneFilesChecked(t.Context(), paths, group, true))
	for _, name := range []string{imageTabTitle(filepath.ToSlash(png)), m.editorTabTitle(md), modelTabTitle(filepath.ToSlash(model)), m.editorTabTitle(svg)} {
		if m.Win.GroupTabByTitle(group, name) == nil {
			t.Fatalf("missing supported tab: %s", name)
		}
	}
	m.View()
	if nb := m.activeNotebook(); nb == nil || nb.Path() != notebook || nb.SelectedCell() == "" {
		t.Fatal("the notebook in a second folder did not open as cells")
	}
	if m.EditorState.Tabs[paths[0]] != nil || m.EditorState.Tabs[paths[2]] != nil {
		t.Fatal("invalid selection opened as editable text")
	}
	if m.issues.owner == nil {
		t.Fatal("the failed items were not shown together")
	}
	summary := m.issues.owner.screen.Issue().Summary
	if m.issues.owner.action.run != nil {
		t.Fatal("a batch failure chose a file to reveal without a selection")
	}
	for _, part := range []string{"bad.bin", "binary", "gone.txt", "cannot find", "broken.png", "image"} {
		if !strings.Contains(summary, part) {
			t.Fatalf("missing %q in %s", part, summary)
		}
	}
}

func TestExternalFileShortcutRailAndPalette(t *testing.T) {
	for _, route := range []string{"tab", "rail", "palette"} {
		t.Run(route, func(t *testing.T) {
			sh := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), t.TempDir())
			m, folder := sh.app, t.TempDir()
			path := filepath.Join(folder, "note.txt")
			if err := os.WriteFile(path, []byte("notes"), 0600); err != nil {
				t.Fatal(err)
			}
			liveTestOpen(t, m, path)
			paneJourneySize(m, 132, 34)
			m.View()
			group := m.Win.ActiveGroup()
			switch route {
			case "tab":
				paneOpenTabMenu(t, m, m.Win.ActiveTab().ID)
				paneChooseMenuPath(t, m, true, "Open file")
			case "rail":
				r, ok := m.screenRectOf(m.panes.layout.groups[group].tabs.ID())
				if !ok || r.Empty() {
					t.Fatal("missing tab strip")
				}
				_, cmd := m.Update(tea.MouseClickMsg{X: r.X + m.panes.layout.groups[group].tabs.NewButtonBounds().X - 2, Y: r.Y, Button: tea.MouseRight})
				runAppCommand(t, m, cmd)
				m.View()
				paneChooseMenuPath(t, m, true, "Open file")
			case "palette":
				paneJourneyKey(m, 'p', tea.ModCtrl|tea.ModAlt)
				for _, key := range "open file" {
					paneJourneyKey(m, key, 0)
				}
				paneJourneyKey(m, tea.KeyEnter, 0)
			}
			if !m.FilePicker.IsOpen() || m.FilePicker.Mode() != filepicker.ModeOpenFile || m.FilePicker.Current() != folder || m.panes.filePicker == nil || m.panes.filePicker.group != group {
				t.Fatalf("Open File: open=%v mode=%d folder=%q want %q pane=%+v want %v", m.FilePicker.IsOpen(), m.FilePicker.Mode(), m.FilePicker.Current(), folder, m.panes.filePicker, group)
			}
			remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool { return !m.FilePicker.AsyncDirectoryLoading() })
			if m.FilePicker.FocusedPath() != path {
				t.Fatal("the current file's folder did not load")
			}
		})
	}
}
