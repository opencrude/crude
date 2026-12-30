package viewmodel

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/tui/filetree"
	"crude/tui/scene3d"
	"crude/tui/screens/sceneview"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

// cubeOBJ is a unit cube: 8 vertices and 6 quads, 12 triangles.
const cubeOBJ = `# cube
v 0 0 0
v 1 0 0
v 0 1 0
v 1 1 0
v 0 0 1
v 1 0 1
v 0 1 1
v 1 1 1
f 1 2 4 3
f 5 7 8 6
f 1 5 6 2
f 3 4 8 7
f 1 3 7 5
f 2 6 8 4
`

// tetraSTL is one ASCII STL facet set: a tetrahedron of 4 triangles.
const tetraSTL = `solid tetra
facet normal 0 0 -1
 outer loop
  vertex 0 0 0
  vertex 1 0 0
  vertex 0 1 0
 endloop
endfacet
facet normal 0 -1 0
 outer loop
  vertex 0 0 0
  vertex 0 0 1
  vertex 1 0 0
 endloop
endfacet
facet normal -1 0 0
 outer loop
  vertex 0 0 0
  vertex 0 1 0
  vertex 0 0 1
 endloop
endfacet
facet normal 1 1 1
 outer loop
  vertex 1 0 0
  vertex 0 0 1
  vertex 0 1 0
 endloop
endfacet
endsolid tetra
`

type sceneSink chan any

func (s sceneSink) Send(msg any) { s <- msg }

func writeModelFixture(t *testing.T, root, name, text string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// openModelFromTree opens a model file through the tree's selection message
// and routes the scene's frames through a test sink.
func openModelFromTree(t *testing.T, app *App, path string) sceneSink {
	t.Helper()
	sink := make(sceneSink, 256)
	app.eventBus.SetSink(sink)
	openModelInto(t, app, path)
	return sink
}

// openModelInto opens a model file and keeps the current frame sink.
func openModelInto(t *testing.T, app *App, path string) {
	t.Helper()
	_, command := app.Update(filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, command)
	_ = app.View()
}

// pumpScene delivers frames through Update until done holds.
func pumpScene(t *testing.T, app *App, sink sceneSink, done func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !done() {
		select {
		case msg := <-sink:
			_, cmd := app.Update(msg)
			runAppCommand(t, app, cmd)
			_ = app.View()
		case <-deadline:
			t.Fatal("the 3D frame did not arrive")
		}
	}
}

// nextSceneFrame returns the next frame the sink receives, skipping other
// bus messages.
func nextSceneFrame(t *testing.T, sink sceneSink) sceneview.FrameMsg {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case msg := <-sink:
			if frame, ok := msg.(sceneview.FrameMsg); ok {
				return frame
			}
		case <-deadline:
			t.Fatal("no 3D frame arrived")
		}
	}
}

// shownImage is the one terminal image the shell places, or nil. The view's
// placement slice is reused by the next frame, so callers keep the image.
func shownImage(app *App) *tea.TerminalImage {
	if images := contentImages(app.View()); len(images) == 1 {
		return images[0].Image
	}
	return nil
}

func notificationSummaries(app *App) []string {
	var out []string
	for _, notice := range app.ws.Status().Notifications(false) {
		if notice.Severity == statuscenter.SeverityError {
			out = append(out, notice.Summary)
		}
	}
	return out
}

func TestModelFileTreeJourneyOpensInteractiveSceneTab(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	path := writeModelFixture(t, ws.RootPath, "cube.obj", cubeOBJ)
	app.composer.input.SetInput("keep this draft")
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	app.refreshPaneImageGraphics()

	sink := openModelFromTree(t, app, path)
	tab := app.Win.ActiveTab()
	scene := app.activeSceneView()
	if !isModelTab(tab) || tab.Resource.ID != path || tab.DisplayTitle != "cube.obj" || scene == nil {
		t.Fatalf("tree did not open a model tab: %+v", tab)
	}
	if app.EditorState.ActiveView != "" || app.editor.buffers.Get(path) != nil || app.EditorState.Tabs[path] != nil {
		t.Fatal("the model was opened as a writable text document")
	}
	if scene.Scene() == nil || scene.Scene().TriangleCount() != 12 {
		t.Fatalf("scene was not parsed: %+v", scene.Scene())
	}
	if got := app.tabTooltip(tab.ID); strings.Contains(got, ws.RootPath) || !strings.HasSuffix(got, "cube.obj") {
		t.Fatalf("tooltip = %q", got)
	}
	hints := app.compactContextHelpSegments()
	if len(hints) == 0 || hints[0].Key != "Drag/arrows" || hints[0].Label != "turn" {
		t.Fatalf("model focus displayed unrelated hints: %+v", hints)
	}
	_, hints = app.contextualHelpSegments()
	if len(hints) == 0 || hints[0].Key != "Drag/arrows" {
		t.Fatalf("model focus displayed unrelated expanded hints: %+v", hints)
	}
	status, _, target := app.activeHeaderContext()
	if status != "12 triangles" || target != "viewer:"+tab.Title || strings.Count(app.View().RenderContent(), "12 triangles") != 1 || strings.Count(app.View().RenderContent(), "cube.obj") != 1 {
		t.Fatalf("model header = %q %q", status, target)
	}

	pumpScene(t, app, sink, func() bool { return len(contentImages(app.View())) == 1 })
	view := app.View()
	if contentImages(view)[0].Protocol != tea.ImageKitty || !strings.ContainsRune(view.RenderContent(), kitty.Placeholder) {
		t.Fatalf("the model pane did not paint Kitty graphics: %+v", contentImages(view)[0])
	}

	// Keys reach the scene, not the composer.
	before := scene.Camera()
	_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	runAppCommand(t, app, command)
	if after := scene.Camera(); after.Back == before.Back {
		t.Fatalf("Left did not turn the view: %+v -> %+v", before, after)
	}
	zoom := scene.Camera()
	_, command = app.Update(tea.KeyPressMsg{Code: '+', Text: "+"})
	runAppCommand(t, app, command)
	if scene.Camera().Distance >= zoom.Distance {
		t.Fatalf("+ did not zoom in: %v -> %v", zoom.Distance, scene.Camera().Distance)
	}
	_, command = app.Update(tea.KeyPressMsg{Code: '0', Text: "0"})
	runAppCommand(t, app, command)
	if app.composer.input.Value() != "keep this draft" {
		t.Fatal("model keys changed the composer")
	}

	// Esc closes the tab and its graphics.
	_, command = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, command)
	app.presentImmediateFrame()
	if app.Win.TabByTitle(modelTabTitle(path)) != nil || len(contentImages(app.View())) != 0 || app.composer.input.Value() != "keep this draft" {
		t.Fatal("closing the model left graphics or changed the composer")
	}
	if app.panes.layout.views[tab.ID] != nil {
		t.Fatal("the closed model tab kept its view")
	}
}

func TestModelFileGlobalChordsStillWork(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	first := writeModelFixture(t, ws.RootPath, "cube.obj", cubeOBJ)
	second := writeModelFixture(t, ws.RootPath, "tetra.stl", tetraSTL)
	openModelFromTree(t, app, first)
	openModelFromTree(t, app, second)
	if tab := app.Win.ActiveTab(); !isModelTab(tab) || tab.Resource.ID != second {
		t.Fatalf("STL did not open a model tab: %+v", tab)
	}
	if got := app.activeSceneView().Scene().TriangleCount(); got != 4 {
		t.Fatalf("STL triangles = %d", got)
	}
	// Ctrl+W closes the focused model tab like any file tab.
	_, command := app.Update(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	runAppCommand(t, app, command)
	if app.Win.TabByTitle(modelTabTitle(second)) != nil {
		t.Fatal("Ctrl+W did not close the model tab")
	}
	if tab := app.Win.ActiveTab(); !isModelTab(tab) || tab.Resource.ID != first {
		t.Fatalf("the remaining model tab is not selected: %+v", tab)
	}
}

func TestModelFileInvalidAndOversizedFilesShowTheErrorAndOpenNoTab(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		write      func(t *testing.T, path string)
	}{
		{"broken.ply", "damaged or not a 3D model", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("ply\nformat nonsense 9\nend_header\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"escape.gltf", "Could not read a file that the model uses", func(t *testing.T, path string) {
			// The buffer exists, but outside the model's folder: it is never read.
			writeModelBytes(t, filepath.Join(filepath.Dir(filepath.Dir(path)), "secret.bin"), squareBin(1))
			writeModelBytes(t, path, []byte(squareGLTFText("../secret.bin", false)))
		}},
		{"draco.glb", "feature that Crude cannot show", func(t *testing.T, path string) {
			writeModelBytes(t, path, []byte(`{"asset":{"version":"2.0"},"extensionsRequired":["KHR_draco_mesh_compression"]}`))
		}},
		{"empty.obj", "no shapes to show", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("# nothing here\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"huge.stl", "no shapes to show", func(t *testing.T, path string) {
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			// A sparse STL with zero declared triangles is empty, not oversized.
			if err := f.Truncate(scene3d.MaxBytes + 1); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			path := filepath.Join(ws.RootPath, tc.name)
			tc.write(t, path)
			app.composer.input.SetInput("keep this draft")
			openModelFromTree(t, app, path)
			if app.Win.TabByTitle(modelTabTitle(path)) != nil || app.EditorState.Tabs[path] != nil ||
				app.editor.buffers.Get(path) != nil || app.composer.input.Value() != "keep this draft" {
				t.Fatal("an invalid model opened a tab or changed the composer")
			}
			notices := notificationSummaries(app)
			if len(notices) != 1 || !strings.HasPrefix(notices[0], "Could not open the 3D model.") || !strings.Contains(notices[0], tc.want) {
				t.Fatalf("notices = %q, want one that says %q", notices, tc.want)
			}
		})
	}
}

func TestModelFileFramesReachOnlyTheirOwnOpenTab(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	app.refreshPaneImageGraphics()
	first := writeModelFixture(t, ws.RootPath, "cube.obj", cubeOBJ)
	sink := openModelFromTree(t, app, first)
	firstTab := app.Win.ActiveTab().ID
	firstScene := app.activeSceneView()
	pumpScene(t, app, sink, func() bool { return len(contentImages(app.View())) == 1 })
	shown := shownImage(app)

	// An older frame after a newer one is dropped.
	_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	runAppCommand(t, app, command)
	older := nextSceneFrame(t, sink)
	_, command = app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	runAppCommand(t, app, command)
	newer := nextSceneFrame(t, sink)
	if newer.Generation <= older.Generation {
		t.Fatalf("frames out of order: %d then %d", older.Generation, newer.Generation)
	}
	app.Update(newer)
	current := shownImage(app)
	if current == nil || current == shown {
		t.Fatal("the newer frame was not shown")
	}
	app.Update(older)
	if shownImage(app) != current {
		t.Fatal("an older frame replaced the newer one")
	}

	// A frame for another screen changes nothing.
	foreign := newer
	foreign.ID = "main-panes/model-0"
	app.Update(foreign)
	if shownImage(app) != current {
		t.Fatal("a frame of another screen was shown")
	}

	// A second tab gets its own frames; a frame of the closed first tab is
	// dropped and its worker stops.
	second := writeModelFixture(t, ws.RootPath, "tetra.stl", tetraSTL)
	openModelInto(t, app, second)
	secondScene := app.activeSceneView()
	if secondScene == nil || secondScene == firstScene {
		t.Fatal("the second model did not get its own scene")
	}
	pumpScene(t, app, sink, func() bool { return shownImage(app) != nil && shownImage(app) != current })
	secondImage := shownImage(app)
	app.closeModelTab(firstTab)
	app.Update(newer)
	if shownImage(app) != secondImage {
		t.Fatal("a frame of a closed tab reached the screen")
	}
	if firstScene.Apply(newer) {
		t.Fatal("the closed scene still accepts frames")
	}
}

func TestModelFileGraphicsFollowTheTerminal(t *testing.T) {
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
			path := writeModelFixture(t, ws.RootPath, "cube.obj", cubeOBJ)
			sink := openModelFromTree(t, app, path)
			scene := app.activeSceneView()
			body, ok := app.screenRectOf(scene.ID())
			if !ok {
				t.Fatal("scene pane not mounted")
			}
			if tc.protocol == tea.ImageNone {
				// The cell preview paints the model in text cells.
				pumpScene(t, app, sink, func() bool { return !strings.Contains(paneJourneyText(app, body), "Drawing the scene") })
				if got := contentImages(app.View()); len(got) != 0 {
					t.Fatalf("no-graphics terminal got placements: %+v", got)
				}
				if text := paneJourneyText(app, body); !strings.ContainsAny(text, "▀▄█") {
					t.Fatalf("the cell preview painted no model: %q", text)
				}
				return
			}
			pumpScene(t, app, sink, func() bool { return len(contentImages(app.View())) == 1 })
			if got := contentImages(app.View())[0]; got.Protocol != tc.protocol || got.CellWidth != 9 || got.CellHeight != 20 {
				t.Fatalf("placement = %+v, want %v", got, tc.protocol)
			}
			// Losing graphics returns the scene to its cell preview.
			app.terminals.images = terminalImageState{}
			app.refreshPaneImageGraphics()
			pumpScene(t, app, sink, func() bool {
				return len(contentImages(app.View())) == 0 && strings.ContainsAny(paneJourneyText(app, body), "▀▄█")
			})
		})
	}
}

func TestModelFileRestoresPaneAndFollowsRename(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeModelFixture(t, ws.RootPath, "before.obj", cubeOBJ)
	openModelFromTree(t, app, path)
	renamed := filepath.Join(ws.RootPath, "after.obj")
	if err := relocateNow(t, app, path, renamed); err != nil {
		t.Fatal(err)
	}
	if tab := app.Win.ActiveTab(); !isModelTab(tab) || tab.Resource.ID != renamed || tab.DisplayTitle != "after.obj" ||
		tab.Title != modelTabTitle(renamed) {
		t.Fatalf("rename did not retarget the model tab: %+v", tab)
	}
	memory := app.captureViewMemory()
	if len(memory.Panes) != 1 || memory.Panes[0].Active != renamed {
		t.Fatalf("model missing from remembered panes: %+v", memory.Panes)
	}
	restored := newTestApp(t)
	restored.ws = &diagnosticFixtureWorkspace{Workspace: restored.ws, service: restored.ws.LSPMgr(), root: ws.RootPath}
	restored.restoreViewPanes(memory)
	commands := restored.editor.commands
	restored.editor.commands = nil
	for _, command := range commands {
		restored.applyPaneFilesOpened(command().(paneFilesOpenedMsg))
	}
	tab := restored.Win.ActiveTab()
	if !isModelTab(tab) || tab.Resource.ID != renamed || restored.panes.sceneView(tab.ID) == nil {
		t.Fatalf("model tab was not restored: %+v", tab)
	}
	t.Cleanup(func() { restored.panes.closeRenderingViews() })

	// Deleting the file through the tree closes its model tab.
	app.closeViewerTabsUnder(renamed)
	if app.Win.TabByTitle(modelTabTitle(renamed)) != nil {
		t.Fatal("deleting the file left its model tab open")
	}
}

func TestModelFileOpenFencesCloseAndWorkspaceChange(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeModelFixture(t, ws.RootPath, "fence.off", "OFF\n4 4 0\n0 0 0\n1 0 0\n0 1 0\n0 0 1\n3 0 1 2\n3 0 1 3\n3 0 2 3\n3 1 2 3\n")
	group := app.Win.ActiveGroup()
	prepared := app.openPaneFiles([]string{path}, group)().(paneFilesOpenedMsg)
	app.workspaces.switchGen.Add(1)
	app.applyPaneFilesOpened(prepared)
	if app.Win.TabByTitle(modelTabTitle(path)) != nil {
		t.Fatal("an old workspace's model appeared after switching")
	}
	openModelFromTree(t, app, path)
	tab := app.Win.TabByTitle(modelTabTitle(path))
	if tab == nil || app.panes.sceneView(tab.ID).Scene().TriangleCount() != 4 {
		t.Fatal("the OFF model was not opened")
	}
	prepared = app.openPaneFiles([]string{path}, group)().(paneFilesOpenedMsg)
	app.closeModelTab(tab.ID)
	app.applyPaneFilesOpened(prepared)
	if app.Win.TabByTitle(modelTabTitle(path)) != nil {
		t.Fatal("a late open resurrected a closed model")
	}
}

// A drag in the pane turns the model, and a right drag moves it instead of
// opening a context menu. Release outside the pane ends either drag.
func TestModelFilePointerDragsReachTheScene(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	path := writeModelFixture(t, ws.RootPath, "cube.obj", cubeOBJ)
	sink := openModelFromTree(t, app, path)
	scene := app.activeSceneView()
	pumpScene(t, app, sink, func() bool { return !strings.Contains(app.View().RenderContent(), "Drawing the scene") })
	body, ok := app.screenRectOf(scene.ID())
	if !ok {
		t.Fatal("scene pane not mounted")
	}
	x, y := body.X+body.W/2, body.Y+body.H/2

	before := scene.Camera()
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	app.Update(tea.MouseMotionMsg{X: x + 4, Y: y + 2, Button: tea.MouseLeft})
	app.Update(tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	if after := scene.Camera(); after.Back == before.Back || after.Target != before.Target {
		t.Fatalf("left drag did not turn the model: %+v -> %+v", before, after)
	}
	if app.rootHost.HasPointerCapture() {
		t.Fatal("the release outside the pane did not end the left drag")
	}

	before = scene.Camera()
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	if app.windowManager.Window(string(ui.OverlayContextMenu)) != nil {
		t.Fatal("a right press on the model opened a context menu")
	}
	app.Update(tea.MouseMotionMsg{X: x + 5, Y: y, Button: tea.MouseRight})
	app.Update(tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseRight})
	if after := scene.Camera(); after.Target == before.Target || after.Back != before.Back {
		t.Fatalf("right drag did not move the model: %+v -> %+v", before, after)
	}
	if app.rootHost.HasPointerCapture() {
		t.Fatal("the release outside the pane did not end the right drag")
	}
	moved := scene.Camera()
	app.Update(tea.MouseMotionMsg{X: x + 9, Y: y + 3})
	if scene.Camera() != moved {
		t.Fatal("pointer motion after the release still moved the model")
	}
}

// A model in its own window paints its frames there, a right drag in the
// window moves it, and closing the window releases the scene.
func TestModelFileWindowPaintsFramesAndReleasesTheScene(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 160, 44)
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	app.refreshPaneImageGraphics()
	path := writeModelFixture(t, ws.RootPath, "window.stl", tetraSTL)
	sink := make(sceneSink, 256)
	app.eventBus.SetSink(sink)
	runAppCommand(t, app, app.openFileInWindow(path))
	app.presentImmediateFrame()
	tab := app.Win.ActiveTab()
	if !isModelTab(tab) || !app.Win.IsFloating(tab.Group) {
		t.Fatalf("model did not open in its own window: %+v", tab)
	}
	scene := app.panes.sceneView(tab.ID)
	pumpScene(t, app, sink, func() bool { return shownImage(app) != nil })

	body, ok := app.screenRectOf(scene.ID())
	if !ok {
		t.Fatal("scene not mounted in its window")
	}
	x, y := body.X+body.W/2, body.Y+body.H/2
	before := scene.Camera()
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	if app.windowManager.Window(string(ui.OverlayContextMenu)) != nil {
		t.Fatal("a right press on the model window opened a context menu")
	}
	app.Update(tea.MouseMotionMsg{X: x + 5, Y: y, Button: tea.MouseRight})
	app.Update(tea.MouseReleaseMsg{X: x + 5, Y: y, Button: tea.MouseRight})
	if after := scene.Camera(); after.Target == before.Target {
		t.Fatal("right drag in the window did not move the model")
	}

	// The release asked for a full-detail frame; it arrives after the close.
	late := nextSceneFrame(t, sink)
	id, group := tab.ID, tab.Group
	runAppCommand(t, app, app.closePopupWindowByID(string(paneWindowID(group))))
	app.presentImmediateFrame()
	if app.Win.TabByID(id) != nil || shownImage(app) != nil || app.panes.sceneView(id) != nil {
		t.Fatal("closing the model window retained its tab, view or placement")
	}
	app.Update(late)
	if shownImage(app) != nil || scene.Apply(late) {
		t.Fatal("the closed window's scene still accepts frames")
	}
}

// Opt-in real terminal journey for scripts/tuishot.sh: F2 opens a model
// through the tree's normal selection message; the arrow keys, +, - and W go
// to the real scene; F9 checks the mounted scene and its graphics, then
// exits. With CRUDE_VISUAL_EXPECT_GRAPHICS=1 a native placement must exist;
// CRUDE_VISUAL_EXPECT_SIXEL=1 requires Sixel.
func TestModelFileVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_MODEL_FILE") != "1" {
		t.Skip("requires the repository terminal capture workflow")
	}
	app, ws := newRealShellApp(t)
	path := writeModelFixture(t, ws.RootPath, "cube.obj", cubeOBJ)
	if os.Getenv("CRUDE_VISUAL_NOTEBOOK_MEDIA") == "1" {
		path = filepath.Join(ws.RootPath, "figures.ipynb")
		body := strings.Replace(plotlyNotebook, `"output_type": "display_data"`, `"output_type": "display_data"}, {"output_type":"display_data","metadata":{},"data":{"image/png":"`+base64.StdEncoding.EncodeToString(richTestPNG(t, 480, 640))+`"}`, 1)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	model := &modelFileVisualModel{App: app, path: path, t: t}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if evidence := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); evidence != "" {
		proof := "PASS model native"
		if len(model.errors) > 0 {
			proof = strings.Join(model.errors, "; ")
		}
		if err := os.WriteFile(evidence, []byte(proof+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if len(model.errors) > 0 {
		t.Fatal(strings.Join(model.errors, "; "))
	}
}

type modelFileVisualModel struct {
	captureShell
	t        *testing.T
	ready    bool
	path     string
	errors   []string
	sawSixel bool
}

func (m *modelFileVisualModel) Init() tea.Cmd {
	// newRealShellApp's synthetic size event starts a probe before a terminal
	// writer exists. Probe again through this real Program's writer.
	return tea.Batch(tickCmd(), m.App.probeTerminalImages())
}

func (m *modelFileVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	for _, placement := range contentPlacements(m.App.images.placements) {
		m.sawSixel = m.sawSixel || placement.Protocol == tea.ImageSixel
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			_, cmd := m.App.Update(filetree.FileSelectedMsg{Path: m.path})
			return m, cmd
		case tea.KeyF9:
			if os.Getenv("CRUDE_VISUAL_NOTEBOOK_MEDIA") == "1" {
				if m.App.activeNotebook() == nil {
					m.errors = append(m.errors, "notebook is not mounted")
				}
			} else if !isModelTab(m.App.Win.ActiveTab()) || m.App.activeSceneView() == nil {
				m.errors = append(m.errors, "the 3D model view was not mounted")
			}
			if m.App.focusedPopup() != nil {
				m.errors = append(m.errors, "a modal still covers the 3D model view")
			}
			if os.Getenv("CRUDE_VISUAL_EXPECT_GRAPHICS") == "1" && len(contentPlacements(m.App.images.placements)) == 0 {
				m.errors = append(m.errors, "native image graphics were not negotiated")
			}
			if os.Getenv("CRUDE_VISUAL_EXPECT_SIXEL") == "1" && !m.sawSixel {
				m.errors = append(m.errors, "Sixel graphics were not negotiated")
			}
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	markCaptureReady(m.t, m.App, &m.ready)
	return m, cmd
}

func TestLargeModelOpensPastBulkBoundary(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "survey.obj")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	block := []byte(strings.Repeat("# survey metadata and labels   \n", 32768))
	for range 68 {
		if _, err := f.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.WriteString("v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root)
	m := shell.app
	sink := openModelFromTree(t, m, path)
	view := m.activeSceneView()
	if view == nil || view.Scene().TriangleCount() != 1 {
		t.Fatalf("missing geometry from the end of the model: %v", notificationSummaries(m))
	}
	pumpScene(t, m, sink, func() bool { return !strings.Contains(m.View().RenderContent(), "Drawing the scene") })
}
