package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/internal/clientstate"
	"crude/internal/testpdf"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/screens/pdfview"
	"crude/tui/ui"
)

func writePDFFixture(t *testing.T, root, name string, pages int) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, testpdf.Book(pages).Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// openPDFFromTree opens a PDF through the tree's selection message and
// routes the view's results through a test sink.
func openPDFFromTree(t *testing.T, app *App, path string) sceneSink {
	t.Helper()
	sink := make(sceneSink, 1024)
	app.eventBus.SetSink(sink)
	_, command := app.Update(filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, command)
	_ = app.View()
	return sink
}

// pumpPDF delivers the view's results through Update until done holds.
func pumpPDF(t *testing.T, app *App, sink sceneSink, done func() bool) {
	t.Helper()
	// The first open compiles the engine, which is slow under -race on a
	// shared runner.
	deadline := time.After(time.Minute)
	for !done() {
		select {
		case msg := <-sink:
			_, cmd := app.Update(msg)
			runAppCommand(t, app, cmd)
			_ = app.View()
		case <-deadline:
			t.Fatal("the PDF view did not settle")
		}
	}
}

func pdfKey(t *testing.T, app *App, msg tea.KeyPressMsg) {
	t.Helper()
	_, command := app.Update(msg)
	runAppCommand(t, app, command)
	_ = app.View()
}

func TestPDFFileTreeJourneyOpensReadOnlyPageTab(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	path := writePDFFixture(t, ws.RootPath, "book.pdf", 12)
	app.composer.input.SetInput("keep this draft")
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	app.refreshPaneImageGraphics()

	sink := openPDFFromTree(t, app, path)
	tab := app.Win.ActiveTab()
	view := app.activePDFView()
	if !isPDFTab(tab) || tab.Resource.ID != path || tab.DisplayTitle != "book.pdf" || view == nil {
		t.Fatalf("tree did not open a PDF tab: %+v", tab)
	}
	if app.EditorState.ActiveView != "" || app.editor.buffers.Get(path) != nil || app.EditorState.Tabs[path] != nil {
		t.Fatal("the PDF was opened as a text document")
	}
	// A prefetched tile next to the view can reach the terminal first; wait
	// for a tile the view paints.
	pumpPDF(t, app, sink, func() bool {
		v := app.View()
		return len(view.Info().Pages) == 12 && len(contentImages(v)) > 0 && strings.ContainsRune(v.RenderContent(), kitty.Placeholder)
	})
	if got := app.tabTooltip(tab.ID); strings.Contains(got, ws.RootPath) || !strings.HasSuffix(got, "book.pdf") {
		t.Fatalf("tooltip = %q", got)
	}
	status, _, target := app.activeHeaderContext()
	if !strings.HasPrefix(status, "Page 1 of 12 · ") || target != "viewer:"+tab.Title || strings.Count(rendering.StripAnsi(app.View().RenderContent()), "Page 1 of 12") != 1 {
		t.Fatalf("PDF header = %q %q", status, target)
	}
	hints := app.compactContextHelpSegments()
	if len(hints) == 0 || hints[0].Key != view.HelpSegments()[0].Key {
		t.Fatalf("PDF focus displayed unrelated hints: %+v", hints)
	}
	images := app.View()
	if contentImages(images)[0].Protocol != tea.ImageKitty || !strings.ContainsRune(images.RenderContent(), kitty.Placeholder) {
		t.Fatalf("the PDF pane did not paint Kitty graphics: %+v", contentImages(images)[0])
	}

	// Keys reach the view, not the composer.
	pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnd})
	pumpPDF(t, app, sink, func() bool { return strings.Contains(view.Status(), "Page 12 of 12") })
	pdfKey(t, app, tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	for _, r := range "Chapter 3" {
		pdfKey(t, app, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	pumpPDF(t, app, sink, func() bool { return strings.Contains(view.Status(), "Page 3 of 12") })
	if app.composer.input.Value() != "keep this draft" {
		t.Fatal("PDF keys changed the composer")
	}

	// Esc leaves find, a second Esc closes the tab and its graphics.
	pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
	pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
	app.presentImmediateFrame()
	if app.Win.TabByTitle(pdfTabTitle(path)) != nil || len(contentImages(app.View())) != 0 || app.composer.input.Value() != "keep this draft" {
		t.Fatal("closing the PDF left graphics or changed the composer")
	}
	if app.panes.layout.views[tab.ID] != nil {
		t.Fatal("the closed PDF tab kept its view")
	}
}

func TestPDFFileDamagedFileSaysSoInItsTab(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 100, 30)
	path := filepath.Join(ws.RootPath, "broken.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7 this is not a document"), 0o600); err != nil {
		t.Fatal(err)
	}
	sink := openPDFFromTree(t, app, path)
	view := app.activePDFView()
	if view == nil {
		t.Fatal("the damaged PDF opened no tab")
	}
	body, ok := app.screenRectOf(view.ID())
	if !ok {
		t.Fatal("PDF pane not mounted")
	}
	pumpPDF(t, app, sink, func() bool { return strings.Contains(paneJourneyText(app, body), "damaged") })
}

func TestPDFFileGraphicsFollowTheTerminal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		state    terminalImageState
		protocol tea.ImageProtocol
	}{
		{"kitty", terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}, tea.ImageKitty},
		{"sixel", terminalImageState{sixel: true, cellWidth: 9, cellHeight: 20}, tea.ImageSixel},
		{"none", terminalImageState{}, tea.ImageNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			paneJourneySize(app, 100, 30)
			app.terminals.images = tc.state
			app.refreshPaneImageGraphics()
			path := writePDFFixture(t, ws.RootPath, "book.pdf", 3)
			sink := openPDFFromTree(t, app, path)
			view := app.activePDFView()
			body, ok := app.screenRectOf(view.ID())
			if !ok {
				t.Fatal("PDF pane not mounted")
			}
			if tc.protocol == tea.ImageNone {
				pumpPDF(t, app, sink, func() bool { return strings.Contains(paneJourneyText(app, body), "the quick brown fox") })
				pdfKey(t, app, tea.KeyPressMsg{Code: 't', Text: "t"})
				pumpPDF(t, app, sink, func() bool {
					return len(view.Info().Pages) == 3 && strings.ContainsAny(paneJourneyText(app, body), "▀▄")
				})
				if got := contentImages(app.View()); len(got) != 0 {
					t.Fatalf("no-graphics terminal got placements: %+v", got)
				}
				return
			}
			pumpPDF(t, app, sink, func() bool { return len(contentImages(app.View())) > 0 })
			for _, got := range contentImages(app.View()) {
				if got.Protocol != tc.protocol || got.CellWidth != 9 || got.CellHeight != 20 {
					t.Fatalf("placement = %+v, want %v", got, tc.protocol)
				}
			}
			// Losing graphics returns the view to readable text.
			app.terminals.images = terminalImageState{}
			app.refreshPaneImageGraphics()
			pumpPDF(t, app, sink, func() bool {
				return len(contentImages(app.View())) == 0 && strings.Contains(paneJourneyText(app, body), "the quick brown fox")
			})
		})
	}
}

func TestPDFFileFollowsRenameAndDelete(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 100, 30)
	path := writePDFFixture(t, ws.RootPath, "before.pdf", 4)
	sink := openPDFFromTree(t, app, path)
	view := app.activePDFView()
	pumpPDF(t, app, sink, func() bool { return len(view.Info().Pages) == 4 })
	renamed := filepath.Join(ws.RootPath, "after.pdf")
	if err := relocateNow(t, app, path, renamed); err != nil {
		t.Fatal(err)
	}
	tab := app.Win.ActiveTab()
	if !isPDFTab(tab) || tab.Resource.ID != renamed || tab.DisplayTitle != "after.pdf" || tab.Title != pdfTabTitle(renamed) {
		t.Fatalf("rename did not retarget the PDF tab: %+v", tab)
	}
	if view.Name() != "after.pdf" {
		t.Fatalf("the view kept the old name %q", view.Name())
	}
	pumpPDF(t, app, sink, func() bool { return len(view.Info().Pages) == 4 && strings.Contains(view.Status(), "Page 1 of 4") })
	memory := app.captureViewMemory()
	if len(memory.Panes) != 1 || memory.Panes[0].Active != renamed {
		t.Fatalf("PDF missing from remembered panes: %+v", memory.Panes)
	}
	app.closeViewerTabsUnder(renamed)
	if app.Win.TabByTitle(pdfTabTitle(renamed)) != nil {
		t.Fatal("deleting the file left its PDF tab open")
	}
}

func TestPDFFileReloadsAfterTheFileChanges(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 100, 30)
	path := writePDFFixture(t, ws.RootPath, "draft.pdf", 3)
	sink := openPDFFromTree(t, app, path)
	view := app.activePDFView()
	pumpPDF(t, app, sink, func() bool { return len(view.Info().Pages) == 3 })
	if err := os.WriteFile(path, testpdf.Book(7).Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	tab := app.Win.ActiveTab()
	v := app.panes.layout.views[tab.ID]
	v.modelReload++
	app.startPDFReload(pdfReloadDueMsg{tab: tab.ID, screen: view, seq: v.modelReload, generation: app.workspaces.switchGen.Load()})
	pumpPDF(t, app, sink, func() bool { return len(view.Info().Pages) == 7 })
	// A late reload for an older change does nothing.
	app.startPDFReload(pdfReloadDueMsg{tab: tab.ID, screen: view, seq: v.modelReload - 1, generation: app.workspaces.switchGen.Load()})
	if app.closePDFTab(tab.ID); app.Win.TabByTitle(pdfTabTitle(path)) != nil {
		t.Fatal("the PDF tab did not close")
	}
	// A result for the closed tab is dropped.
	select {
	case msg := <-sink:
		app.Update(msg)
	default:
	}
}

func TestPDFFileConnectedRangeJump(t *testing.T) {
	root := t.TempDir()
	path := writePDFFixture(t, root, "archive.pdf", 2200)
	if st, err := os.Stat(path); err != nil || st.Size() <= 8<<20 {
		t.Fatal("fixture no longer exercises sparse reads")
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:9"), root)
	app := shell.app
	paneJourneySize(app, 100, 30)
	sink := openPDFFromTree(t, app, path)
	view := app.activePDFView()
	if view == nil || app.EditorState.Tabs[path] != nil {
		t.Fatal("connected open did not select the PDF reader")
	}
	body, ok := app.screenRectOf(view.ID())
	if !ok {
		t.Fatal("PDF not mounted")
	}
	pumpPDF(t, app, sink, func() bool { return strings.Contains(paneJourneyText(app, body), "Chapter 1") })
	for _, digit := range "2000" {
		pdfKey(t, app, tea.KeyPressMsg{Code: digit, Text: string(digit)})
	}
	pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	pumpPDF(t, app, sink, func() bool { return strings.Contains(paneJourneyText(app, body), "Line 1 of page 2000:") })
	if view.Info().Pages[800].W != 0 {
		t.Fatal("jump measured pages between the two views")
	}
}

// A PDF opens again at the page where it was, also when it changed in the
// meantime: a new build of a paper is still the same paper.
func TestPDFRestoresPageBeforeLayout(t *testing.T) {
	root := t.TempDir()
	path := writePDFFixture(t, root, "pinned.pdf", 2200)
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:9")
	shell := newRemoteJourneyShell(t, runtime, root)
	m := shell.app
	paneJourneySize(m, 100, 30)
	sink := openPDFFromTree(t, m, path)
	v := m.activePDFView()
	if v == nil {
		t.Fatal("PDF not open")
	}
	pumpPDF(t, m, sink, func() bool { return len(v.Info().Pages) > 0 })
	for _, r := range "2000" {
		pdfKey(t, m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	pdfKey(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	pumpPDF(t, m, sink, func() bool { return strings.Contains(v.Status(), "Page 2000 of 2200") })
	memory := m.captureViewMemory()
	if !memory.Panes[memory.ActivePane].PDF[m.Win.ActiveTab().Resource.ID].Valid() {
		t.Fatal("no saved PDF position")
	}
	for _, changed := range []bool{false, true} {
		if changed {
			if err := os.Chtimes(path, time.Now(), time.Now().Add(2*time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		app := newRemoteJourneyShell(t, runtime, root).app
		paneJourneySize(app, 55, 18)
		in := make(sceneSink, 512)
		app.eventBus.SetSink(in)
		app.restoreViewPanes(memory)
		runAppCommand(t, app, app.drainLiveEditorCommands())
		view := app.activePDFView()
		if view == nil {
			t.Fatal("PDF was not restored")
		}
		pumpPDF(t, app, in, func() bool { return len(view.Info().Pages) > 0 })
		if got := view.Place(); got.Page != 1999 {
			t.Fatalf("changed %t: %+v, want page index 1999", changed, got)
		}
	}
}

func TestShortPDFMenuUsesOriginalActions(t *testing.T) {
	app, ws := newRealShellApp(t)
	app.Tree.Visible = false
	paneJourneySize(app, 55, 18)
	sink := openPDFFromTree(t, app, writePDFFixture(t, ws.RootPath, "lake.pdf", 4))
	v := app.activePDFView()
	pumpPDF(t, app, sink, func() bool { return len(v.Info().Pages) == 4 })
	app.View()
	more, ok := app.screenRectOf(ui.NewID(v.ID(), "tools-more"))
	if !ok || more.Empty() {
		t.Fatal("no overflow control")
	}
	rowJourneyClick(t, app, more.X+1, more.Y, tea.MouseLeft)
	if app.LastContextMenu == nil {
		t.Fatal("More did not open a list of named actions")
	}
	next, ok := contextMenuItem(app.LastContextMenu, "Next page")
	if !ok || next.Disabled {
		t.Fatal("next page is missing")
	}
	copyItem, ok := contextMenuItem(app.LastContextMenu, "Copy selection")
	if !ok || !copyItem.Disabled {
		t.Fatal("Copy should be disabled without a selection")
	}
	app.closeContextMenu()
	next.Action()
	app.View()
	if !strings.Contains(v.Status(), "Page 2 of 4") {
		t.Fatal(v.Status())
	}
	closeViewer := app.Win.ActiveTab().ID
	app.closeViewerTab(closeViewer)
	next.Action()
	if app.activePDFView() != nil {
		t.Fatal("stale popup reopened a closed tab")
	}
}

func TestPDFAnnotationMenuAndTextBox(t *testing.T) {
	for _, width := range []int{120, 38} {
		app, ws := newRealShellApp(t)
		app.Tree.Visible = false
		paneJourneySize(app, width, 22)
		path := writePDFFixture(t, ws.RootPath, "reader.pdf", 3)
		sink := openPDFFromTree(t, app, path)
		s := app.activePDFView()
		pumpPDF(t, app, sink, func() bool { return len(s.Info().Pages) == 3 })
		pdfKey(t, app, tea.KeyPressMsg{Code: 'a', Text: "a"})
		if app.LastContextMenu == nil {
			t.Fatal("A did not open the annotation menu")
		}
		chooseMenuItem(t, app, "Add text box")
		pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
		if !s.AcceptsText() {
			t.Fatal("keyboard placement did not open a field")
		}
		for _, c := range "Caption" {
			pdfKey(t, app, tea.KeyPressMsg{Code: c, Text: string(c)})
		}
		pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
		if s.AcceptsText() || !strings.Contains(shellText(app), "Caption") {
			t.Fatal(shellText(app))
		}
		pdfKey(t, app, tea.KeyPressMsg{Code: 'a', Text: "a"})
		item, ok := contextMenuItem(app.LastContextMenu, "1 · Text box · Caption")
		if !ok || item.Submenu == nil {
			t.Fatal("box missing from list")
		}
		remove, ok := contextMenuItem(item.Submenu, "Delete")
		if !ok {
			t.Fatal("Delete missing")
		}
		app.closeContextMenu()
		remove.Action()
		app.View()
		if strings.Contains(shellText(app), "Caption") {
			t.Fatal("box still visible")
		}
		pdfKey(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
		if !strings.Contains(shellText(app), "Caption") {
			t.Fatal("Undo did not restore the box")
		}
		app.closeViewerTab(app.Win.ActiveTab().ID)
		remove.Action()
		if app.activePDFView() != nil {
			t.Fatal("stale action")
		}
	}
}

func usePDFProfile(t *testing.T, app *App) {
	t.Helper()
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "reader.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		app.StopAsyncIO()
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	a, err := store.Acquire(t.Context(), "reader", clientstate.AcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.ConfigureComposerDrafts(store, a, "documents"); err != nil {
		t.Fatal(err)
	}
}

func TestPDFAnnotationsReopenFromTreeWithoutRewritingSource(t *testing.T) {
	app, ws := newRealShellApp(t)
	app.Tree.Visible = false
	usePDFProfile(t, app)
	paneJourneySize(app, 92, 28)
	path := writePDFFixture(t, ws.RootPath, "reader.pdf", 4)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan pdfview.NoteResult, 8)
	restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) {
		if r, ok := msg.(pdfview.NoteResult); ok {
			results <- r
		}
	})
	defer restore()
	finish := func() {
		t.Helper()
		select {
		case r := <-results:
			app.Update(r)
			app.View()
		case <-time.After(5 * time.Second):
			t.Fatal("no profile response")
		}
	}
	open := func() {
		sink := openPDFFromTree(t, app, path)
		pumpPDF(t, app, sink, func() bool { return len(app.activePDFView().Info().Pages) == 4 })
		finish()
	}
	open()
	pdfKey(t, app, tea.KeyPressMsg{Code: 'b', Text: "b"})
	app.closeViewerTab(app.Win.ActiveTab().ID)
	finish()
	open()
	pdfKey(t, app, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if _, ok := contextMenuItem(app.LastContextMenu, "Remove bookmark"); !ok {
		t.Fatal("bookmark not restored from private profile")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatal("PDF bytes changed")
	}
}
