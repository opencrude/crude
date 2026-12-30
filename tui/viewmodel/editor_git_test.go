package viewmodel

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/text/textdiff"
	"crude/tui/cell"
	"crude/tui/editor"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

func gitGutterChar(t *testing.T, ed *editor.Editor, line int) rune {
	t.Helper()
	surf := surface.NewSurface("ed", 50, 6, cell.TransparentBlank())
	ed.Render(surf, ui.PaintContext{Theme: ed.Theme(), Focused: true})
	return surf.Buffer().Get(ed.GutterWidth()-2, line).Char
}

func TestEditorGitAnnotationIgnoresStaleGeneration(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "main.go")
	path := paths[0]
	ws := app.workspaces.switchGen.Load()
	app.editor.gitGen.Store(2)

	app.applyEditorGitAnnotation(editorGitAnnotationMsg{
		generation: 1,
		workspace:  ws,
		path:       path,
		revision:   app.EditorState.Editor.Revision(),
		annotation: editorGitProjection{
			HeadContent: "before\n",
			Hunks:       textdiff.ContentHunks("before\n", "package main\n"),
		},
	})
	if got := gitGutterChar(t, app.EditorState.Editor, 0); got != ' ' {
		t.Fatalf("stale generation painted git gutter %q", got)
	}

	app.applyEditorGitAnnotation(editorGitAnnotationMsg{
		generation: 2,
		workspace:  ws,
		path:       path,
		revision:   app.EditorState.Editor.Revision(),
		annotation: editorGitProjection{
			HeadContent: "before\n",
			Hunks:       textdiff.ContentHunks("before\n", "package main\n"),
			Blame: []editor.GitBlameLine{{
				Line: 1, Hash: "abc123def456", ShortHash: "abc123d", Author: "Ada",
			}},
		},
	})
	if got := gitGutterChar(t, app.EditorState.Editor, 0); got != '▌' {
		t.Fatalf("current generation git gutter=%q want rail", got)
	}
	if got := app.EditorState.Editor.CursorBlameSummary(); got != "Not committed yet" {
		t.Fatalf("changed-line blame summary=%q", got)
	}
}

func TestEditorGitAnnotationIgnoresWorkspaceSwitch(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "switched.go")
	app.editor.gitGen.Store(1)
	app.applyEditorGitAnnotation(editorGitAnnotationMsg{
		generation: 1,
		workspace:  app.workspaces.switchGen.Load() + 1,
		path:       paths[0],
		revision:   app.EditorState.Editor.Revision(),
		annotation: editorGitProjection{
			Hunks: []textdiff.Hunk{{NewLines: []string{"added\n"}}},
		},
	})
	if got := gitGutterChar(t, app.EditorState.Editor, 0); got != ' ' {
		t.Fatalf("cross-workspace annotation painted git gutter %q", got)
	}
}

func TestEditorContextMenuCopyBlameCommit(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "blame.go")
	menu := app.buildEditorContextMenu(tea.Mouse{})
	item, ok := contextMenuItem(menu, "Copy blame commit")
	if ok {
		t.Fatal("Copy blame commit must stay absent until blame is loaded")
	}

	app.editor.gitGen.Store(1)
	app.applyEditorGitAnnotation(editorGitAnnotationMsg{
		generation: 1,
		workspace:  app.workspaces.switchGen.Load(),
		path:       paths[0],
		revision:   app.EditorState.Editor.Revision(),
		annotation: editorGitProjection{
			HeadContent: app.EditorState.Editor.Value(),
			Blame: []editor.GitBlameLine{{
				Line: 1, Hash: "deadbeefcafebabe", ShortHash: "deadbee", Author: "Ada",
			}},
		},
	})
	menu = app.buildEditorContextMenu(tea.Mouse{})
	item, ok = contextMenuItem(menuItem(t, menu, "Git").Submenu, "Copy blame commit")
	if !ok || item.Disabled {
		t.Fatal("Copy blame commit should enable once the cursor line has blame")
	}
}

func TestInspectEditorChangeStaysOpenAcrossEquivalentGitRefresh(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "inspect.go")
	ed := app.EditorState.Editor
	hunk := textdiff.Hunk{OldLines: []string{"old\n"}, NewLines: []string{"new\n"}}
	ed.SetGitAnnotation(ed.Revision(), "old\n", []textdiff.Hunk{hunk}, nil, false)
	app.inspectEditorChange(ed, 0)
	if app.overlayHost.Window(editorChangesOverlay) == nil {
		t.Fatal("change inspector did not open")
	}
	app.editor.gitGen.Store(1)
	app.applyEditorGitAnnotation(editorGitAnnotationMsg{
		generation: 1, workspace: app.workspaces.switchGen.Load(), path: paths[0],
		revision:   app.EditorState.Editor.Revision(),
		annotation: editorGitProjection{HeadContent: "old\n", Hunks: []textdiff.Hunk{{OldLines: []string{"old\n"}, NewLines: []string{"new\n"}}}},
	})
	if app.overlayHost.Window(editorChangesOverlay) == nil {
		t.Fatal("equivalent refresh closed immutable inspection")
	}
}

// Typing must not recompute the gutter Git projection: the burst coalesces into
// one refresh that runs only after the typing pause, so markers stop blinking
// per keystroke and the Git subprocess stops churning.
func TestGutterRefreshWaitsForTypingToPause(t *testing.T) {
	app := newFullTestApp(t)
	base := time.Now()

	app.editor.markGitDirty(base)
	app.editor.markGitDirty(base.Add(100 * time.Millisecond))
	app.editor.markGitDirty(base.Add(200 * time.Millisecond))

	if app.editor.gitDue(base.Add(300 * time.Millisecond)) {
		t.Fatal("gutter refreshed while the user was still typing")
	}
	if app.editor.gitDue(base.Add(500 * time.Millisecond)) {
		t.Fatal("gutter refreshed 300ms after the last keystroke, want the idle delay")
	}
	if !app.editor.gitDue(base.Add(700 * time.Millisecond)) {
		t.Fatal("gutter never refreshed after typing paused")
	}
}

// A continuous burst may not hold the projection stale forever, but it also must
// not refresh on every keystroke: the hold cap is the only mid-burst refresh.
func TestGutterRefreshHoldsBoundedDuringContinuousTyping(t *testing.T) {
	app := newFullTestApp(t)
	base := time.Now()
	for i := range 40 {
		app.editor.markGitDirty(base.Add(time.Duration(i) * 100 * time.Millisecond))
	}
	if app.editor.gitDue(base.Add(1 * time.Second)) {
		t.Fatal("hold cap fired earlier than the configured limit")
	}
	if !app.editor.gitDue(base.Add(3 * time.Second)) {
		t.Fatal("continuous typing held the gutter stale past the hold limit")
	}
}

// Non-typing facts (save, rename, source control, disk change, tab switch) must
// still refresh immediately instead of waiting for a typing pause.
func TestGutterRefreshForNonTypingFactsIsImmediate(t *testing.T) {
	app := newFullTestApp(t)
	app.editor.markGitStaleNow()
	if !app.editor.gitDue(time.Now()) {
		t.Fatal("forced gutter refresh waited for an idle typing period")
	}
}

// A refresh clears the pending burst so the next keystroke starts a new idle
// window instead of inheriting the previous one.
func TestGutterRefreshResetsTheTypingBurst(t *testing.T) {
	app, _ := newInputContractEditorApp(t, "burst.go")
	app.editor.markGitDirty(time.Now())
	if cmd := app.refreshEditorGitCmd(); cmd == nil {
		t.Fatal("refresh command missing")
	}
	app.editor.markGitDirty(time.Now().Add(10 * time.Millisecond))
	if app.editor.gitDue(time.Now().Add(100 * time.Millisecond)) {
		t.Fatal("stale burst timestamps survived a dispatched refresh")
	}
}

func TestBackgroundTabSyncDoesNotRestartEditorServices(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "stable.go")
	ed := app.EditorState.Editor
	_ = app.View()
	if cmd := app.refreshEditorGitCmd(); cmd == nil {
		t.Fatal("initial annotation request missing")
	}
	generation := app.editor.gitGen.Load()
	for range 64 {
		app.syncAgentWindowTabs()
		app.Update(TickMsg(time.Now()))
		if app.editor.gitGen.Load() != generation || app.editor.gitDue(time.Now()) {
			t.Fatal("unchanged editor selection restarted Git work during background synchronization")
		}
	}
	if app.EditorState.Editor != ed || app.EditorState.ActiveView != paths[0] {
		t.Fatal("background synchronization changed the selected editor lifetime")
	}
	ed.SetGitAnnotation(ed.Revision(), ed.Value(), nil, nil, false)
	ed.SetCursorPosition(0, 0)
	ed.ScrollToCursor()
	before := ed.Value()
	app.setFocusEditor()
	app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	for range 32 {
		app.syncAgentWindowTabs()
		if app.editor.gitDue(time.Now()) {
			t.Fatal("background synchronization bypassed the typing debounce")
		}
	}
	app.forceFrame()
	painted := rendering.StripAnsi(app.View().RenderContent())
	if ed.Value() != "x"+before || !strings.Contains(painted, "xpackage main") {
		t.Fatalf("typed content was not retained and painted: text=%q, frame=%s", ed.Value(), painted)
	}
	if !app.editor.gitDue(time.Now().Add(editorGitIdleDelay)) {
		t.Fatal("real edits no longer schedule a bounded annotation refresh")
	}
}

// A transient Git failure must not blank the projection the user is reading,
// while a deterministic failure still clears it.
func TestTransientGitFailureKeepsTheProjection(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "transient.go")
	ed := app.EditorState.Editor
	ed.SetGitAnnotation(ed.Revision(), "before\n", textdiff.ContentHunks("before\n", ed.Value()), nil, false)
	if got := gitGutterChar(t, ed, 0); got != '▌' {
		t.Fatalf("annotation did not paint: %q", got)
	}

	app.editor.gitGen.Store(3)
	app.applyEditorGitAnnotation(editorGitAnnotationMsg{
		generation: 3, workspace: app.workspaces.switchGen.Load(), path: paths[0],
		revision: ed.Revision(), err: context.Canceled,
	})
	if got := gitGutterChar(t, ed, 0); got != '▌' {
		t.Fatalf("canceled refresh blanked the gutter: %q", got)
	}

	app.applyEditorGitAnnotation(editorGitAnnotationMsg{
		generation: 3, workspace: app.workspaces.switchGen.Load(), path: paths[0],
		revision: ed.Revision(), err: errors.New("not a git repository"),
	})
	if got := gitGutterChar(t, ed, 0); got != ' ' {
		t.Fatalf("deterministic failure kept a stale projection: %q", got)
	}
}

// The first keystroke must show its marker without dispatching Git work: the
// editor answers the edit locally and the debounced refresh follows later.
func TestFirstKeystrokePaintsTheGutterWithoutDispatchingGit(t *testing.T) {
	app, _ := newInputContractEditorApp(t, "instant.go")
	ed := app.EditorState.Editor
	ed.SetGitAnnotation(ed.Revision(), ed.Value(), nil, nil, false)
	if got := gitGutterChar(t, ed, 0); got != ' ' {
		t.Fatalf("clean file already marked line 0: %q", got)
	}
	ed.SetCursorPosition(0, 0)
	app.editor.gitStale.Store(false)

	app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})

	if got := gitGutterChar(t, ed, 0); got != '▌' {
		t.Fatalf("first keystroke did not mark its line: %q", got)
	}
	if !app.editor.gitStale.Load() {
		t.Fatal("typing did not schedule the authoritative refresh")
	}
	if app.editor.gitDue(time.Now()) {
		t.Fatal("keystroke dispatched a Git refresh instead of answering locally")
	}
}

// The authoritative refresh takes over without blanking: the rail keeps its
// marker across the handover and the local claim is retired.
func TestAuthoritativeRefreshTakesOverTheGutterLocallyClaimedLine(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "handover.go")
	ed := app.EditorState.Editor
	ed.SetGitAnnotation(ed.Revision(), ed.Value(), nil, nil, false)
	// First paint establishes the viewport before the cursor moves.
	if got := gitGutterChar(t, ed, 0); got != ' ' {
		t.Fatalf("clean file already marked line 0: %q", got)
	}
	ed.SetCursorPosition(0, 0)
	app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if got := gitGutterChar(t, ed, 0); got != '▌' {
		t.Fatalf("local claim missing before the refresh: %q", got)
	}

	app.editor.gitGen.Store(5)
	app.applyEditorGitAnnotation(editorGitAnnotationMsg{
		generation: 5, workspace: app.workspaces.switchGen.Load(), path: paths[0],
		revision: ed.Revision(),
		annotation: editorGitProjection{HeadContent: "package main\n", Hunks: []textdiff.Hunk{{
			OldStart: 0, NewStart: 0, OldLines: []string{"package main\n"}, NewLines: []string{"xpackage main\n"},
		}}},
	})
	if got := gitGutterChar(t, ed, 0); got != '▌' {
		t.Fatalf("handover blanked the marker: %q", got)
	}
	if len(ed.GitHunks()) != 1 {
		t.Fatalf("authoritative hunks missing: %#v", ed.GitHunks())
	}
}

// Typing through the real key path must neither clear the painted marker nor
// dispatch a recompute: the burst stays on the last known projection until the
// tick decides the user has paused.
func TestTypingBurstKeepsThePaintedMarkerAndDefersTheRefresh(t *testing.T) {
	app, _ := newInputContractEditorApp(t, "burst.go")
	ed := app.EditorState.Editor
	ed.SetGitAnnotation(ed.Revision(), "package legacy\n", []textdiff.Hunk{
		{OldStart: 0, NewStart: 0, OldLines: []string{"package legacy\n"}, NewLines: []string{"package main\n"}},
	}, nil, false)
	if got := gitGutterChar(t, ed, 0); got != '▌' {
		t.Fatalf("annotation did not paint: %q", got)
	}

	app.editor.gitStale.Store(false)
	for i := range 6 {
		app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
		if got := gitGutterChar(t, ed, 0); got != '▌' {
			t.Fatalf("keystroke %d cleared the gutter marker: %q", i+1, got)
		}
	}
	if !app.editor.gitStale.Load() {
		t.Fatal("typing did not request a gutter refresh")
	}
	if app.editor.gitDue(time.Now()) {
		t.Fatal("keystroke dispatched an immediate refresh instead of coalescing")
	}
	if got := ed.Value(); !strings.HasPrefix(got, "xxxxxx") {
		t.Fatalf("keystrokes did not reach the buffer: %q", got)
	}
}

func TestEditorGitCleanFileMenu(t *testing.T) {
	app, _ := newInputContractEditorApp(t, "clean.go")
	ed := app.EditorState.Editor
	ed.SetGitAnnotation(ed.Revision(), ed.Value(), nil, []editor.GitBlameLine{{Line: 1, Hash: "a1234567", Author: "Kai", When: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}}, false)
	menu := app.buildEditorContextMenu(tea.Mouse{})
	git, ok := contextMenuItem(menu, "Git")
	if !ok || git.Submenu == nil {
		t.Fatal("clean tracked file has no Git submenu")
	}
	item, ok := contextMenuItem(git.Submenu, "Annotate with blame")
	if !ok || item.Disabled || item.Action == nil {
		t.Fatal("no blame toggle")
	}
	surf := surface.NewSurface("ed", 120, 8, cell.TransparentBlank())
	ed.Render(surf, ui.PaintContext{})
	width := ed.GutterWidth()
	item.Action()
	ed.Render(surf, ui.PaintContext{})
	if ed.GutterWidth() <= width || surf.Buffer().Get(1, 0).Char != 'K' {
		t.Fatal("blame date missing from gutter")
	}
	if !menuItem(t, menuItem(t, app.buildEditorContextMenu(tea.Mouse{}), "Git").Submenu, "Annotate with blame").Checked {
		t.Fatal("menu did not check the active annotation")
	}
	if !app.paletteCommandAvailable("edit.blame") {
		t.Fatal("palette missing editor blame")
	}
	app.executePaletteCommand("edit.blame")
	if ed.BlameShown() {
		t.Fatal("palette did not hide blame")
	}
	if _, ok := contextMenuItem(menu, "Local History"); !ok {
		t.Error("missing Local History")
	}
}

func TestConnectedEditorGitBlameOpensExactCommit(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "commit", "-am", "Keep track of this line")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	m := shell.app
	m.onboarding.trust.askedOwner = m.ws
	m.onboarding.trust.askedGen = m.workspaces.switchGen.Load()
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	m.Tree.Visible = false
	cmd, err := m.openEditorTab(filepath.Join(root, "tracked.txt"))
	if err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, m, cmd)
	runAppCommand(t, m, m.drainLiveEditorCommands())
	m.setFocusEditor()
	_ = m.View()
	ed := m.EditorState.Editor
	runAppCommand(t, m, m.refreshEditorGitCmd())
	b, ok := ed.BlameAtLine(0)
	if !ok || b.Email != "crude@example.test" || b.Subject != "Keep track of this line" {
		t.Fatalf("remote blame: %+v", b)
	}
	ed.SetSelection(0, 0, 0, 2)
	m.executePaletteCommand("edit.blame")
	_ = m.View()
	r, ok := m.screenRectOf(m.editor.screen.ID())
	if !ok {
		t.Fatal("editor not visible")
	}
	x, y := r.X+ed.PadL+2, r.Y
	m.Update(tea.MouseMotionMsg{X: x, Y: y})
	tip := m.tooltipTargetAt(x, y)
	if tip == nil || !strings.Contains(tip.text, b.ShortHash) || !strings.Contains(tip.text, b.Email) || !strings.Contains(tip.text, b.Subject) {
		t.Fatalf("missing shared tooltip at %d,%d: %+v", x, y, tip)
	}
	m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	menu, _, _ := m.contextMenuLevel(0)
	for _, label := range []string{"Open commit", "Copy commit hash", "File history", "Hide blame"} {
		if item := menuItem(t, menu, label); item.Disabled || item.Action == nil {
			t.Fatalf("disabled: %s", label)
		}
	}
	m.closeContextMenu()
	if !ed.HasSelection() {
		t.Fatal("right click cleared selection")
	}
	_, cmd = m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, m, cmd)
	view := m.activeGitReview()
	if view == nil || view.commit != b.Hash || view.root != root || !ed.HasSelection() {
		t.Fatalf("click did not open the exact commit or changed selection: %v", view != nil)
	}
}

func TestEditorGitMenuUsesMarksOnlyWithNerdFont(t *testing.T) {
	m := goToLineApp(t, 10)
	ed := m.EditorState.Editor
	ed.SetGitAnnotation(ed.Revision(), ed.Value(), nil, nil, false)
	for _, enabled := range []bool{false, true} {
		m.Theme.Tree.Config.UseNerdFont = &enabled
		menu := m.buildEditorContextMenu(tea.Mouse{X: -1, Y: -1})
		for _, label := range []string{"Copy selection", "Cut", "Paste", "Find", "Local History", "Git"} {
			item := menuItem(t, menu, label)
			if (item.Mark != "") != enabled {
				t.Errorf("%q mark %q; Nerd Font %v", label, item.Mark, enabled)
			}
		}
		for _, label := range []string{"Document", "Compare", "Crude"} {
			if item := menuItem(t, menu, label); item.Submenu == nil || item.Mark != "" {
				t.Errorf("unexpected decoration on %s", label)
			}
		}
	}
}

func TestEditorGitAgeScaleIgnoresUncommittedLines(t *testing.T) {
	a := prepareEditorGit(gitrepo.FileAnnotation{Blame: []gitrepo.BlameLine{
		{Line: 1, When: time.Unix(150, 0)}, {Line: 2, When: time.Unix(100, 0)}, {Line: 3, When: time.Unix(200, 0)}, {Line: 4, When: time.Unix(400, 0), Uncommitted: true},
	}})
	if a.Blame[0].Recency != 0.5 || a.Blame[1].Recency != 0 || a.Blame[2].Recency != 1 {
		t.Fatalf("age scale: %+v", a.Blame)
	}
}
