package viewmodel

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

// squareBin is the buffer of squareGLTFText: four corners of a square of
// the given size in z = 0, then six uint16 indices.
func squareBin(size float32) []byte {
	out := make([]byte, 0, 60)
	for _, v := range []float32{0, 0, 0, size, 0, 0, size, size, 0, 0, size, 0} {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(v))
	}
	for _, i := range []uint16{0, 1, 2, 0, 2, 3} {
		out = binary.LittleEndian.AppendUint16(out, i)
	}
	return out
}

// squareGLTFText is a glTF square whose buffer is the file uri. With twice
// set, a second node draws the square again, for four triangles.
func squareGLTFText(uri string, twice bool) string {
	nodes, roots := `[{"mesh":0}]`, `[0]`
	if twice {
		nodes, roots = `[{"mesh":0},{"mesh":0,"translation":[0,0,1]}]`, `[0,1]`
	}
	return fmt.Sprintf(`{"asset":{"version":"2.0"},"scene":0,"scenes":[{"nodes":%s}],"nodes":%s,
"meshes":[{"primitives":[{"attributes":{"POSITION":0},"indices":1}]}],
"buffers":[{"uri":%q,"byteLength":60}],
"bufferViews":[{"buffer":0,"byteOffset":0,"byteLength":48},{"buffer":0,"byteOffset":48,"byteLength":12}],
"accessors":[{"bufferView":0,"componentType":5126,"type":"VEC3","count":4},
{"bufferView":1,"componentType":5123,"type":"SCALAR","count":6}]}`, roots, nodes, uri)
}

func writeModelBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A glTF model with an external buffer opens through the tree, and changes
// to its buffer or to the model file reload it in place: the view keeps its
// camera, a broken save keeps the last scene with a notice, and a change to
// an unrelated file reloads nothing.
func TestModelFileReloadsAfterAnExternalChangeAndKeepsItsView(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	model := filepath.Join(ws.RootPath, "square.gltf")
	buffer := filepath.Join(ws.RootPath, "parts", "square.bin")
	writeModelBytes(t, buffer, squareBin(1))
	writeModelBytes(t, model, []byte(squareGLTFText("parts/square.bin", false)))

	openModelFromTree(t, app, model)
	tab := app.Win.ActiveTab()
	scene := app.activeSceneView()
	if !isModelTab(tab) || scene == nil || scene.Scene().TriangleCount() != 2 {
		t.Fatalf("the glTF model did not open: %+v", tab)
	}
	if got := app.panes.layout.views[tab.ID].modelResources; len(got) != 1 || got[0] != buffer {
		t.Fatalf("buffer files = %q", got)
	}
	_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	runAppCommand(t, app, command)
	view := scene.Camera()
	first := scene.Scene()

	// The buffer changes: the core's report reloads the model.
	writeModelBytes(t, buffer, squareBin(3))
	_, command = app.Update(shellport.ClientFilesChangedMsg{Owner: app.ws, Changes: []coreprotocol.FileChange{{Path: buffer}}})
	runAppCommand(t, app, command)
	if scene.Scene() == first || app.activeSceneView() != scene {
		t.Fatal("a change to the buffer file did not reload the model in the same view")
	}
	if p := scene.Scene().Meshes[0].Positions[2]; p.X != 3 || p.Y != 3 {
		t.Fatalf("the reloaded model shows old data: %v", p)
	}
	if got := scene.Camera(); got.Back != view.Back || got.Top != view.Top || got.Target != view.Target {
		t.Fatalf("the reload changed the view: %+v -> %+v", view, got)
	}
	if status, _, _ := app.activeHeaderContext(); status != "2 triangles" || app.Win.ActiveTab().DisplayTitle != "square.gltf" {
		t.Fatalf("header = %q, scene = %q", status, scene.Status())
	}

	// A change to an unrelated file reloads nothing.
	if cmd := app.reloadCoreModelFiles([]coreprotocol.FileChange{{Path: filepath.Join(ws.RootPath, "other.bin")}}); cmd != nil {
		t.Fatal("an unrelated change scheduled a reload")
	}

	// A broken save, reported by the core's watcher, keeps the last scene.
	second := scene.Scene()
	writeModelBytes(t, model, []byte(`{"asset":{"version":"2.0"`))
	_, command = app.Update(shellport.ClientFilesChangedMsg{Owner: app.ws, Changes: []coreprotocol.FileChange{{Path: model}}})
	runAppCommand(t, app, command)
	if scene.Scene() != second {
		t.Fatal("a broken save replaced the shown model")
	}
	notices := notificationSummaries(app)
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "Could not reload the 3D model.") ||
		!strings.Contains(notices[0], "last version that opened") {
		t.Fatalf("notices = %q", notices)
	}

	// The next good save of the model file reloads it.
	writeModelBytes(t, model, []byte(squareGLTFText("parts/square.bin", true)))
	_, command = app.Update(shellport.ClientFilesChangedMsg{Owner: app.ws, Changes: []coreprotocol.FileChange{{Path: model}}})
	runAppCommand(t, app, command)
	if scene.Scene().TriangleCount() != 4 {
		t.Fatalf("the saved model shows %d triangles, want 4", scene.Scene().TriangleCount())
	}
}

// A reload result that arrives after a newer change, after the tab closed or
// after a workspace switch is dropped.
func TestModelFileReloadDropsStaleResults(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeModelFixture(t, ws.RootPath, "cube.obj", cubeOBJ)
	openModelFromTree(t, app, path)
	tab := app.Win.ActiveTab()
	view := app.panes.layout.views[tab.ID]
	scene := view.scene
	shown := scene.Scene()

	app.reloadCoreModelFiles([]coreprotocol.FileChange{{Path: path}})
	older := modelReloadDueMsg{tab: tab.ID, screen: scene, seq: view.modelReload, generation: app.workspaces.switchGen.Load()}
	app.reloadCoreModelFiles([]coreprotocol.FileChange{{Path: path}})
	if app.startModelReload(older) != nil {
		t.Fatal("a reload that a newer change replaced still read the file")
	}
	newer := older
	newer.seq = view.modelReload
	result := app.startModelReload(newer)().(modelReloadedMsg)
	if result.err != nil || result.scene == nil {
		t.Fatalf("reload failed: %v", result.err)
	}
	switched := result
	switched.generation++
	app.applyModelReloaded(switched)
	if scene.Scene() != shown {
		t.Fatal("a reload of another workspace was shown")
	}
	app.closeModelTab(tab.ID)
	app.applyModelReloaded(result)
	if scene.Scene() != shown {
		t.Fatal("a reload reached a closed tab")
	}
}
