package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/core/shellport"
	"crude/tui/screens/findinfiles"
	"crude/tui/ui"
	"crude/workspace/fileio"

	tea "charm.land/bubbletea/v2"
)

func TestLiveUndoWaitsForPriorEditPublicationBeforeAdmission(t *testing.T) {
	for _, heldTopic := range []bool{false, true} {
		name := "topic-after-gesture-drain"
		if heldTopic {
			name = "topic-before-gesture-drain"
		}
		t.Run(name, func(t *testing.T) { testLiveUndoWaitsForPriorEditPublication(t, heldTopic) })
	}
}

func testLiveUndoWaitsForPriorEditPublication(t *testing.T, heldTopic bool) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	path := filepath.Join(root, "publication.txt")
	if err := os.WriteFile(path, []byte("alpha"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, runtime, root)
	ed := liveTestOpen(t, shell.app, path)
	// Deliberately hold the independent FIFO while delivering command results.
	// The ordinary journey helper also consumes publications and therefore cannot
	// guarantee this legal interleaving when both are ready at once.
	runWithoutTopics := func(command tea.Cmd) {
		queue := []tea.Cmd{command}
		for steps := 0; len(queue) > 0; steps++ {
			if steps >= 64 {
				t.Fatal("held-publication command journey did not settle")
			}
			cmd := queue[0]
			queue = queue[1:]
			if cmd == nil {
				continue
			}
			msg := cmd()
			if batch, ok := msg.(tea.BatchMsg); ok {
				queue = append(queue, batch...)
				continue
			}
			if msg != nil {
				_, follow := shell.app.Update(msg)
				queue = append(queue, follow)
			}
		}
	}
	ed.InsertRune('X')
	// Decode/apply the real command receipt without consuming the independently
	// queued topic. This ordering is legal even on a healthy local connection.
	runWithoutTopics(shell.app.drainLiveEditorCommands())
	state := shell.app.editor.live[ed]
	if !state.sync || state.pushedRevision != 1 || ed.DocumentState().Revision != 2 {
		t.Fatalf("fixture did not separate receipt/publication clocks: %+v %+v", state, ed.DocumentState())
	}
	ed.Undo()
	intent := state.undo
	if intent == nil || !ed.DocumentState().UndoPending {
		t.Fatal("gesture did not reach the editor history owner")
	}
	var queued []tea.Msg
	if heldTopic {
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for state.topic == nil {
			select {
			case msg := <-shell.fifo:
				if topic, ok := msg.(shellport.LiveDocumentsChangedMsg); ok {
					shell.app.applyDocumentTopic(topic)
				} else {
					queued = append(queued, msg)
				}
			case <-deadline.C:
				t.Fatal("prior edit topic did not arrive")
			}
		}
	}
	runWithoutTopics(shell.app.drainLiveEditorCommands())
	if !heldTopic && (state.busy || state.undo != nil || ed.DocumentState().UndoPending || !ed.DocumentState().HistoryQueued || !state.sync) {
		t.Fatalf("unsubmitted undo blocked the preceding publication: %+v %+v", state, ed.DocumentState())
	}
	for _, msg := range queued {
		_, follow := shell.app.Update(msg)
		runAppCommand(t, shell.app, follow)
	}
	// The prior topic can now ACK, then Undo is admitted at its resulting revision.
	liveTestSync(t, shell.app)
	if ed.Value() != "alpha" || ed.Modified() || ed.DocumentState().HistoryQueued || ed.DocumentState().UndoPending || state.sync || state.err != nil {
		t.Fatalf("undo did not settle through pushed history: %q %+v %+v", ed.Value(), ed.DocumentState(), state)
	}
	// A retired intent is not valid against the later history generation.
	if err := ed.DeferDocumentUndoUntilSync(*intent); err == nil {
		t.Fatal("stale undo intent re-entered the queue")
	}
	canonical, err := shell.app.ws.(shellport.LiveDocuments).SyncDocument(t.Context(), ed.DocumentState().DocumentID, 0)
	if err != nil || string(canonical.Snapshot.Text) != "alpha" || canonical.Snapshot.Revision != 3 {
		t.Fatalf("undo was replayed or not committed: %+v %v", canonical, err)
	}
}

func TestSearchCommandsSeedSelectedTextAndKeepModeDrafts(t *testing.T) {
	app := newTestAppForPopupMouse(t)
	app.EditorState.ActiveView = "/tmp/search.txt"
	ed := app.EditorState.Editor
	ed.ReplaceDocument("one alpha.* two alpha.*")
	ed.SetSelection(0, 4, 0, 11)
	app.dispatchKeyPress(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	if app.find.replace.Query() != "alpha.*" || ed.Search().Query != "alpha.*" || app.find.replace.MatchCount != 2 {
		t.Fatalf("selected query not installed: %+v", ed.Search())
	}
	if !app.find.replace.FindEdit().HasSelection() {
		t.Fatal("query not selected for immediate replacement")
	}
	app.dispatchKeyPress(tea.KeyPressMsg{Code: 'b', Text: "beta"})
	if app.find.replace.Query() != "beta" {
		t.Fatal("typing appended instead of replacing seeded query")
	}
	app.dispatchKeyPress(tea.KeyPressMsg{Code: 'h', Mod: tea.ModCtrl})
	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyTab})
	app.dispatchPasteMsg(tea.PasteMsg{Content: "replacement"})
	findEdit, replaceEdit := app.find.replace.FindEdit(), app.find.replace.ReplaceEdit()
	app.dispatchKeyPress(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	app.dispatchKeyPress(tea.KeyPressMsg{Code: 'h', Mod: tea.ModCtrl})
	if app.find.replace.Query() != "beta" || app.find.replace.Replace() != "replacement" || app.find.replace.FindEdit() != findEdit || app.find.replace.ReplaceEdit() != replaceEdit {
		t.Fatal("find/replace transition lost retained edit owners")
	}
}

func TestSearchSelectedMultilineRegexIsLiteralAndInvalidQueryPaintsError(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "search.txt")
	if err := os.WriteFile(path, []byte("a.*\n\tb\naZZ\n\tb"), 0600); err != nil {
		t.Fatal(err)
	}
	app := newEditorPaintApp(t, root)
	if _, err := app.openEditorTab(path); err != nil {
		t.Fatal(err)
	}
	ed := app.EditorState.Editor
	ed.SetSelection(0, 0, 1, 5)
	app.openFindReplace(false)
	if app.find.replace.MatchCount != 1 || !app.find.replace.Regex || !strings.Contains(app.find.replace.Query(), `\n\t`) {
		t.Fatalf("multiline selection=%q matches=%d", app.find.replace.Query(), app.find.replace.MatchCount)
	}
	app.find.replace.SetQuery("[")
	app.find.replace.OnChange()
	if app.find.replace.Error == "" || app.find.replace.MatchCount != 0 {
		t.Fatal("invalid regex not reported")
	}
	if painted := app.View().RenderContent(); !strings.Contains(painted, "Not a valid pattern") {
		t.Fatal("invalid regex absent from actual App paint")
	}
}

func TestProjectSearchModeTransitionsKeepDraftsResultsAndOptions(t *testing.T) {
	app := newTestAppForPopupMouse(t)
	app.toggleFindInFiles()
	s := app.find.inFiles
	s.SetQuery("needle")
	s.SetOptions(true, true, false)
	s.ScheduleSearch()
	s.ApplySearchResults(s.Generation(), []fileio.ProjectSearchMatch{{Path: "a", RelativePath: "a", Line: 1, EndColumn: 6, LineText: "needle"}}, nil, 0)
	_, cmd := app.toggleReplaceInFiles()
	if cmd != nil {
		t.Fatal("mode transform reran accepted search")
	}
	if app.find.inFiles != s || len(s.Results()) != 1 || !s.WholeWord() || !s.CaseSensitive() {
		t.Fatal("mode transform lost search owner/results/options")
	}
	s.SetReplacement("replacement")
	app.toggleFindInFiles()
	app.toggleReplaceInFiles()
	if s.Replacement() != "replacement" || s.Mode() != findinfiles.ModeReplace {
		t.Fatal("mode transform lost replacement")
	}
	app.closeFindInFiles()
	app.toggleReplaceInFiles()
	if app.find.inFiles.Query() != "needle" || app.find.inFiles.Replacement() != "replacement" || !app.find.inFiles.WholeWord() {
		t.Fatal("close/reopen lost retained workspace search draft")
	}
}

func TestRemoteProjectReplacementReviewAndPeerConflict(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	aPath, bPath := filepath.Join(root, "a.txt"), filepath.Join(root, "b.txt")
	for _, path := range []string{aPath, bPath} {
		if err := os.WriteFile(path, []byte("alpha alpha"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	a := liveTestOpen(t, one.app, aPath)
	b := liveTestOpen(t, two.app, bPath)
	one.app.toggleReplaceInFiles()
	s := one.app.find.inFiles
	s.SetQuery("alpha")
	s.SetReplacement("omega")
	s.ScheduleSearch()
	hits, err := fileio.SearchProject(t.Context(), root, "alpha", fileio.ProjectSearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.ApplySearchResults(s.Generation(), hits, nil, 0)
	request := findinfiles.ReplaceMsg{Screen: s, Generation: s.Generation(), All: true, Query: s.Query(), Replacement: s.Replacement(), Options: s.Options()}
	runAppCommand(t, one.app, one.app.applyProjectReplace(request))
	p := one.app.find.replaceReview
	if p == nil || !strings.Contains(p.review.Text().Value(), "4 replacements in 2 files") {
		t.Fatal("exact immutable review missing")
	}
	one.app.forceFrame()
	one.app.View()
	frame := one.app.overlayHost.Window(projectReplaceOverlay).Content.(*ui.WindowFrameWidget)
	if frame.Host().Focused() != p.bar.ID() {
		t.Fatalf("review focus after paint=%q", frame.Host().Focused())
	}
	if data, _ := os.ReadFile(aPath); string(data) != "alpha alpha" {
		t.Fatal("planning wrote disk")
	}
	frame.Focus(p.review.FocusID())
	_, escape := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, one.app, escape)
	if one.app.find.replaceReview != nil {
		t.Fatal("read-only review reader swallowed Escape")
	}
	runAppCommand(t, one.app, one.app.applyProjectReplace(request))
	p = one.app.find.replaceReview
	if p == nil {
		t.Fatal("review did not reopen after reader Escape")
	}
	// Enter lands on Cancel, including through the actual dispatch chain.
	_, cancel := one.app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cancel)
	if one.app.find.replaceReview != nil {
		t.Fatal("default Enter did not cancel")
	}
	runAppCommand(t, one.app, one.app.applyProjectReplace(request))
	p = one.app.find.replaceReview
	if p == nil {
		t.Fatal("review did not reopen")
	}
	// A peer changes a canonical target after preview. The transaction must
	// reject all files, including the still-clean first target.
	b.InsertRune('X')
	runAppCommand(t, two.app, two.app.drainLiveEditorCommands())
	runAppCommand(t, one.app, one.app.handleProjectReplaceAction(projectReplaceActionMsg{p, "apply"}))
	if one.app.find.replaceReview == nil || !strings.Contains(p.review.Text().Value(), "Crude could not finish replacing text") ||
		!strings.Contains(p.review.Text().Value(), "Check the files and Local History") {
		t.Fatal("peer conflict not shown")
	}
	for _, path := range []string{aPath, bPath} {
		if data, _ := os.ReadFile(path); string(data) != "alpha alpha" {
			t.Fatalf("partial commit to %s", path)
		}
	}
	if b.Value() != "Xalpha alpha" || a.Value() != "alpha alpha" {
		t.Fatal("peer draft overwritten")
	}
	runAppCommand(t, one.app, one.app.handleProjectReplaceAction(projectReplaceActionMsg{p, "cancel"}))
	b.Undo()
	runAppCommand(t, two.app, two.app.drainLiveEditorCommands())
	liveTestSync(t, one.app)
	runAppCommand(t, one.app, one.app.applyProjectReplace(request))
	p = one.app.find.replaceReview
	if p == nil {
		t.Fatal("clean review did not reopen")
	}
	cmd := one.app.handleProjectReplaceAction(projectReplaceActionMsg{p, "apply"})
	if cmd == nil {
		t.Fatal("apply command missing")
	}
	// Exact retained execution is idempotent even if shutdown joins it.
	result := cmd()
	duplicate := cmd()
	if result.(projectReplaceAppliedMsg).safety == "" || result.(projectReplaceAppliedMsg).safety != duplicate.(projectReplaceAppliedMsg).safety {
		t.Fatal("command replayed or missing safety history")
	}
	_, follow := one.app.Update(result)
	runAppCommand(t, one.app, follow)
	liveTestSync(t, one.app)
	liveTestSync(t, two.app)
	for _, path := range []string{aPath, bPath} {
		if data, _ := os.ReadFile(path); string(data) != "omega omega" {
			t.Fatalf("disk %s=%q", path, data)
		}
	}
	if a.Value() != "omega omega" || b.Value() != "omega omega" || a.Modified() || b.Modified() {
		t.Fatalf("canonical mirrors not reconciled: %q / %q", a.Value(), b.Value())
	}
	if one.app.overlayHost.IsOpen(projectReplaceOverlay) {
		t.Fatal("successful review not closed")
	}
	if one.app.windowManager.Window(string(ui.OverlayReplaceInFiles)) == nil {
		t.Fatal("search surface lost on apply")
	}
}

func TestProjectSearchSeedsSelectionAndReinvocationFocuses(t *testing.T) {
	app := newTestAppForPopupMouse(t)
	app.EditorState.ActiveView = "/tmp/search.txt"
	app.EditorState.Editor.ReplaceDocument("one selected two")
	app.EditorState.Editor.SetSelection(0, 4, 0, 12)
	_, cmd := app.toggleFindInFiles()
	runAppCommand(t, app, cmd)
	if app.find.inFiles.Query() != "selected" {
		t.Fatalf("project query=%q", app.find.inFiles.Query())
	}
	owner := app.find.inFiles
	app.toggleFindInFiles()
	if app.find.inFiles != owner {
		t.Fatal("search command unexpectedly closed the search surface")
	}
}

func TestGoToFileOpensLiteralAbsolutePathOutsideProject(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "guide # 25% [draft].md")
	if err := os.WriteFile(external, []byte("# Outside the project\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// A similarly named project file is not a substitute for an exact path.
	if err := os.WriteFile(filepath.Join(root, filepath.Base(external)), []byte("Wrong file"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, runtime, root)
	app := shell.app
	paneJourneySize(app, 120, 32)
	_, cmd := app.toggleGoToFile()
	runAppCommand(t, app, cmd)
	app.find.inFiles.SetOptions(true, true, true)
	_, paste := app.Update(tea.PasteMsg{Content: filepath.ToSlash(external)})
	runAppCommand(t, app, paste)
	_ = app.View()
	if !strings.Contains(frameText(app), "Press Enter to open this path.") || app.find.inFilesRequest != 0 {
		t.Fatal("absolute path was treated as a project search")
	}
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		ed := app.EditorState.Editor
		return ed != nil && filepath.Clean(ed.FilePath()) == filepath.Clean(external)
	})
	if got := app.EditorState.Editor.Value(); got != "# Outside the project\n" {
		t.Fatalf("loaded a different document: %q", got)
	}
}
