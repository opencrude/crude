package viewmodel

import (
	"context"
	"errors"
	"fmt"
	pathpkg "path"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/insight/catalog"
	"crude/tui/imagepreview"
	"crude/tui/scene3d"
	"crude/tui/screens/sceneview"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/usertext"
)

// A 3D model file (the catalog's model3d preview: OBJ, STL, PLY, OFF, glTF
// and GLB) opens in a read-only "model:" tab, the way a raster image opens in
// an "image:" tab: the same open routes, pane and window movement, close and
// remembered panes. The file, and any buffer file that a glTF model refers
// to, is read through the client file authority and parsed by scene3d off
// Update before the tab appears. A sceneview.Screen shows the scene; it draws
// frames on its own worker and posts each finished frame back through the
// event bus. A file change that the project watcher reports for the model or
// one of its buffer files reads and parses the model again, and the tab
// keeps its view (see model_reload.go).

const modelTabPrefix = "model:"

func modelTabTitle(path string) string { return modelTabPrefix + path }

func isModelTab(tab *window.Tab) bool {
	return tab != nil && tab.Resource.Kind == window.ResourceDocument &&
		strings.HasPrefix(tab.Title, modelTabPrefix)
}

// modelFilePath reports whether the catalog opens path as a 3D model.
func modelFilePath(path string) bool {
	return catalog.Current().PreviewForPath(path) == catalog.PreviewModel3D
}

// viewerFilePath reports a file that opens in a read-only viewer tab, never
// as a text document.
func viewerFilePath(path string) bool {
	return imagepreview.RasterPath(path) || modelFilePath(path) || pdfFilePath(path)
}

// isViewerTab reports a read-only image, model or PDF tab.
func isViewerTab(tab *window.Tab) bool { return isImageTab(tab) || isModelTab(tab) || isPDFTab(tab) }

// viewerTabTitle returns the title of tab's kind of viewer for path.
func viewerTabTitle(tab *window.Tab, path string) string {
	if isModelTab(tab) {
		return modelTabTitle(path)
	}
	if isPDFTab(tab) {
		return pdfTabTitle(path)
	}
	return imageTabTitle(path)
}

func (p *panesFeature) sceneView(id window.TabID) *sceneview.Screen {
	if p.layout == nil {
		return nil
	}
	if view := p.layout.views[id]; view != nil {
		return view.scene
	}
	return nil
}

// activeSceneView returns the scene of the focused model tab.
func (m *App) activeSceneView() *sceneview.Screen {
	if m.Win == nil || !isModelTab(m.Win.ActiveTab()) {
		return nil
	}
	return m.panes.sceneView(m.Win.ActiveTab().ID)
}

// preparePaneModel reads and parses a model file. It runs on a client I/O
// worker and holds the shared viewer lane while parsing its immutable snapshot.
// A file that the model refers to, such as a glTF buffer, is read with the
// same authority as the model; scene3d gives only paths inside the model's
// folder. It returns the paths of those files, so that a change to one of
// them reloads the model.
func preparePaneModel(ctx context.Context, files shellport.ClientFiles, path string, external bool, lane chan struct{}) (*scene3d.Scene, []string, error) {
	if err := claimPaneImageWork(ctx, lane); err != nil {
		return nil, nil, err
	}
	defer func() { <-lane }()
	opts := viewerInput{}
	if strings.EqualFold(filepath.Ext(path), ".stl") {
		opts.check = scene3d.CheckSTLHeader
	}
	input, err := readViewerFile(ctx, files, path, external, opts)
	if err != nil {
		return nil, nil, err
	}
	defer input.close()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var resources []string
	buffers := make(map[string]*viewerFile)
	var retained int
	defer func() {
		for _, b := range buffers {
			b.close()
		}
	}()
	read := func(rel string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resource := modelResourcePath(path, rel, files != nil)
		if b := buffers[resource]; b != nil {
			return b.data, nil
		}
		resources = append(resources, resource)
		b, err := readViewerFile(ctx, files, resource, external, viewerInput{mapAll: retained >= scene3d.MaxBytes})
		if err != nil {
			return nil, err
		}
		buffers[resource] = b
		if b.snapshot == nil {
			retained += len(b.data)
		}
		return b.data, nil
	}
	scene, err := scene3d.LoadFile(path, input.data, read)
	if err != nil {
		return nil, nil, err
	}
	return scene, resources, nil
}

// modelResourcePath joins rel, a clean slash-separated path inside the
// model's folder, to that folder. Core paths are slash-separated and keep
// any backslash as part of a name; local paths use this system's rules.
func modelResourcePath(model, rel string, core bool) string {
	if core {
		return pathpkg.Join(pathpkg.Dir(model), rel)
	}
	return filepath.Join(filepath.Dir(model), filepath.FromSlash(rel))
}

// modelOpenFailure is the notice for a model that did not open: what failed,
// the plain reason and what to do.
func modelOpenFailure(err error) string {
	return modelFailure("Could not open the 3D model", err)
}

// modelFailure writes what failed, the plain reason for a model read or
// parse error and what to do.
func modelFailure(what string, err error) string {
	switch {
	case errors.Is(err, scene3d.ErrTooLarge):
		return usertext.Join(what, "The model is larger than Crude can show", "Use a smaller or simplified model")
	case errors.Is(err, scene3d.ErrEmpty):
		return usertext.Join(what, "The file has no shapes to show")
	case errors.Is(err, scene3d.ErrUnsupported):
		return usertext.Join(what, "The model uses a feature that Crude cannot show, such as compressed meshes",
			"Export the model again without compression or extensions")
	case errors.Is(err, scene3d.ErrResource):
		return usertext.Join(what, "Could not read a file that the model uses",
			"Keep the buffer files of the model in its folder, then try again")
	case errors.Is(err, scene3d.ErrFormat):
		return usertext.Join(what, "The file is not a valid OBJ, STL, PLY, OFF or glTF model")
	}
	return usertext.Join(what, usertext.ReasonOr(err, "Check that the file is available and readable"))
}

// newSceneScreen makes the scene pane of a model tab. Its worker posts
// frames through the event bus; applySceneFrame installs them on Update.
func (m *App) newSceneScreen(id window.TabID) *sceneview.Screen {
	bus := m.eventBus
	return sceneview.New(m.Theme, ui.ComponentID(fmt.Sprintf("main-panes/model-%d", id)), func(msg tea.Msg) {
		if bus != nil {
			bus.Send(msg)
		}
	})
}

// showPaneModel selects the pane's tab for path, or adds one that shows
// scene. It reports whether a tab shows the model.
func (m *App) showPaneModel(path string, group window.GroupID, activate bool, scene *scene3d.Scene, resources []string) bool {
	if m.Win == nil || !m.Win.HasGroup(group) {
		return false
	}
	if tab := m.Win.GroupTabByTitle(group, modelTabTitle(path)); tab != nil {
		if activate {
			m.Win.SwitchTo(m.Win.IndexOf(tab.ID))
			m.unfocus()
			m.handleTabSwitch()
		}
		return true
	}
	if scene == nil {
		return false
	}
	tab := m.Win.AddTab(group, window.Resource{Kind: window.ResourceDocument, ID: path}, modelTabTitle(path), activate)
	if tab == nil {
		return false
	}
	tab.DisplayTitle = filepath.Base(path)
	p := m.ensureMainPanes()
	screen := m.newSceneScreen(tab.ID)
	m.configureSceneGraphics(screen)
	screen.SetScene(scene)
	p.views[tab.ID] = &mainPaneView{scene: screen, modelResources: resources}
	if activate {
		m.unfocus()
		m.handleTabSwitch()
	}
	return true
}

// releaseModelTab stops the tab's frame worker and forgets its view. Frames
// that arrive later find no screen and are dropped.
func (m *App) releaseModelTab(id window.TabID) {
	if m.panes.layout == nil {
		return
	}
	v := m.panes.layout.views[id]
	if v == nil || v.scene == nil {
		return
	}
	v.scene.Close()
	delete(m.panes.layout.views, id)
}

func (m *App) closeModelTab(id window.TabID) {
	m.releaseModelTab(id)
	m.closeDocumentTab(id)
	m.handleTabSwitch()
	if m.Win.TabCount() == 0 && m.AgentView.VisibleCount() == 0 {
		m.openLauncher()
	}
	m.forceFrame()
}

// closeViewerTab closes an image, model or PDF tab.
func (m *App) closeViewerTab(id window.TabID) {
	if isPDFTab(m.Win.TabByID(id)) {
		m.closePDFTab(id)
		return
	}
	if isModelTab(m.Win.TabByID(id)) {
		m.closeModelTab(id)
		return
	}
	m.closeImageTab(id)
}

// configureSceneGraphics gives the scene the terminal's image protocol and
// cell size, the same inputs image tabs use. It reports a change.
func (m *App) configureSceneGraphics(screen *sceneview.Screen) bool {
	graphics := m.terminalGraphics()
	return screen.SetImageGraphics(graphics.Protocol, graphics.CellWidth, graphics.CellHeight)
}

// applySceneFrame installs a finished frame on the screen that asked for it.
// A frame of a closed tab, an earlier workspace or an older view is dropped.
func (m *App) applySceneFrame(msg sceneview.FrameMsg) {
	if m.panes.layout == nil {
		return
	}
	for _, v := range m.panes.layout.views {
		if v.scene == nil || v.scene.ID() != msg.ID {
			continue
		}
		if !v.scene.Apply(msg) {
			return
		}
		m.markScenePaint(v.scene.ID())
		m.forceFrame()
		return
	}
}

// markScenePaint repaints a scene in the host that mounts it: the root host
// for docked panes, or its pane window.
func (m *App) markScenePaint(id ui.ComponentID) {
	if m.rootHost != nil && m.rootHost.Component(id) != nil {
		m.rootHost.MarkComponentPaint(id)
		return
	}
	for _, pane := range m.panes.layout.windows {
		if host := pane.frame.Host(); host != nil && host.Component(id) != nil {
			host.MarkComponentPaint(id)
			pane.fw.MarkContentDirty()
			return
		}
	}
}

// modelViewerHelpSegments are the footer hints of a focused model tab.
func modelViewerHelpSegments() []ui.HintSegment {
	return []ui.HintSegment{ui.ChordSeg("Drag/arrows", "turn"), ui.ChordSeg("Shift+drag", "move"),
		ui.ChordSeg("Wheel/+/-", "zoom"), ui.ChordSeg("0", "reset"), ui.ChordSeg("W", "style"), ui.ChordSeg("A", "axes")}
}

// dragTarget is the view that a right drag moves: a 3D model turns, a PDF
// pans. Other views open the context menu.
func (v *mainPaneView) dragTarget() ui.ComponentID {
	switch {
	case v == nil:
		return ""
	case v.scene != nil:
		return v.scene.ID()
	case v.pdf != nil && !v.pdf.HasActiveSelection():
		return v.pdf.ID()
	}
	return ""
}

func (p *panesFeature) dragView(id window.TabID) ui.ComponentID {
	if p.layout == nil {
		return ""
	}
	return p.layout.views[id].dragTarget()
}

// sceneRightPress gives a right press on a 3D or PDF view to the view: a
// right drag moves the model or the pages. A release where the press was opens
// the context menu instead (panesFeature.menuPress). A press on the view's
// toolbar, or on any other content, opens its menu at once. It reports whether
// the view took the press.
func (m *App) sceneRightPress(msg tea.MouseClickMsg) (tea.Cmd, bool) {
	if m.panes.layout == nil || m.Win == nil || m.rootHost == nil {
		return nil, false
	}
	mouse := msg.Mouse()
	if m.windowManager != nil {
		for _, fw := range m.windowManager.Windows() {
			if fw.Visible() && fw.Modal() {
				return nil, false
			}
		}
		if fw := m.windowManager.WindowAt(mouse.X, mouse.Y); fw != nil {
			group, ok := paneGroupFromOverlay(ui.OverlayID(fw.ID))
			pw := m.panes.layout.windows[group]
			tab := m.Win.GroupActiveTab(group)
			if !ok || pw == nil || pw.fw != fw || tab == nil {
				return nil, false
			}
			target, host := m.panes.dragView(tab.ID), pw.frame.Host()
			local, _ := m.translateToLocalMouse(msg, fw).(tea.MouseClickMsg)
			if target == "" || host == nil || host.HitTest(local.X, local.Y) != target {
				return nil, false
			}
			m.activatePaneWindow(group)
			return m.forwardNativeWindowContent(fw, pw.frame, local)
		}
	}
	g := m.panes.paneAt(mouse.X, mouse.Y)
	if g == nil || g.view == nil || g.view.dragTarget() == "" || m.rootHost.HitTest(mouse.X, mouse.Y) != g.view.dragTarget() {
		return nil, false
	}
	m.activatePaneAt(mouse.X, mouse.Y)
	res := m.rootHost.Handle(msg)
	return tea.Batch(res.Cmd, m.applyHostPointerActions(res)), res.Handled
}
