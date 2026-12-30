package viewmodel

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"crude/agent/sessiondb"
	"crude/tui/filetree"
	"crude/tui/screens/markdownview"
	"crude/tui/ui"
)

func writeImageFixture(t *testing.T, root, name string) string {
	t.Helper()
	return writeSizedImageFixture(t, root, name, 80, 40)
}

// writeSizedImageFixture writes a gradient PNG. Zoom journeys need an image
// larger than the pane: Fit already magnifies a small one to the zoom limit.
func writeSizedImageFixture(t *testing.T, root, name string, width, height int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 3), G: uint8(y * 6), B: 80, A: 255})
		}
	}
	path := filepath.Join(root, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func openImageFromTree(t *testing.T, app *App, path string) {
	t.Helper()
	_, command := app.Update(filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, command)
}

func TestImageFileTreeJourneyUsesReadOnlyPaneAndZoom(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeImageFixture(t, ws.RootPath, "picture.png")
	app.composer.input.SetInput("keep this draft")
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}

	openImageFromTree(t, app, path)
	tab := app.Win.ActiveTab()
	if !isImageTab(tab) || tab.Resource.ID != path || app.activeImageView() == nil {
		t.Fatalf("tree did not open a real image tab: %+v", tab)
	}
	if app.EditorState.ActiveView != "" || app.editor.buffers.Get(path) != nil || app.EditorState.Tabs[path] != nil {
		t.Fatal("image was opened as a writable text document")
	}
	hints := app.compactContextHelpSegments()
	if len(hints) == 0 || hints[0].Key != "+/-" || hints[0].Label != "zoom" {
		t.Fatalf("image focus displayed unrelated chat hints: %+v", hints)
	}
	_, hints = app.contextualHelpSegments()
	if len(hints) == 0 || hints[0].Key != "+/-" || hints[0].Label != "zoom" {
		t.Fatalf("image focus displayed unrelated expanded hints: %+v", hints)
	}
	view := app.View()
	if len(contentImages(view)) != 1 || !strings.ContainsRune(view.RenderContent(), kitty.Placeholder) {
		t.Fatalf("the image pane did not paint Kitty graphics: placements=%d", len(contentImages(view)))
	}
	status, _, target := app.activeHeaderContext()
	if !strings.Contains(status, "80 × 40") || target != "viewer:"+tab.Title {
		t.Fatalf("image header = %q %q", status, target)
	}
	body, ok := app.screenRectOf(app.activeImageView().ID())
	if !ok {
		t.Fatal("image pane not mounted")
	}
	if text := paneJourneyText(app, body); strings.Contains(text, "80 × 40") || strings.Contains(text, "Wheel") || strings.Contains(text, "pan") {
		t.Fatal("image pane duplicated shell status or hints")
	}
	before := contentImages(view)[0]
	_, command := app.Update(tea.KeyPressMsg{Code: '+', Text: "+"})
	runAppCommand(t, app, command)
	app.presentImmediateFrame()
	zoomed := app.View()
	if len(contentImages(zoomed)) != 1 || contentImages(zoomed)[0].Image != before.Image || contentImages(zoomed)[0].Columns <= before.Columns {
		t.Fatalf("zoom did not enlarge the original image: before=%+v after=%+v", before, contentImages(zoomed))
	}
	_, command = app.Update(tea.KeyPressMsg{Code: '0', Text: "0"})
	runAppCommand(t, app, command)
	app.presentImmediateFrame()
	if got := contentImages(app.View()); len(got) != 1 || got[0].Columns != before.Columns {
		t.Fatalf("fit did not restore the image geometry: %+v", got)
	}
	_, command = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, command)
	app.presentImmediateFrame()
	if app.Win.TabByTitle(imageTabTitle(path)) != nil || len(contentImages(app.View())) != 0 || app.composer.input.Value() != "keep this draft" {
		t.Fatal("closing the image left graphics or changed the composer")
	}
}

func TestImageFileControlTooltipInDockedAndFloatingPanes(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 160, 44)
	path := writeImageFixture(t, ws.RootPath, "hover.png")
	openImageFromTree(t, app, path)
	tab := app.Win.ActiveTab().ID

	for _, floating := range []bool{false, true} {
		if floating {
			app.openTabInWindow(tab)
		}
		app.paintShellFrame()
		screen := app.panes.imageView(tab)
		if screen == nil {
			t.Fatal("image pane was not mounted")
		}
		id := ui.NewID(screen.ID(), "zoom-in")
		rect, ok := app.screenRectOf(id)
		if !ok || rect.Empty() {
			t.Fatalf("floating=%v: zoom control is not mounted", floating)
		}
		_, wait := app.Update(tea.MouseMotionMsg{X: rect.X, Y: rect.Y})
		runAppCommand(t, app, wait)
		if !app.overlayHost.IsOpen(ui.OverlayTooltip) || !strings.Contains(tooltipText(app), "Zoom in (+)") {
			t.Fatalf("floating=%v: zoom tooltip missing: %q", floating, tooltipText(app))
		}
		app.Update(tea.MouseMotionMsg{X: 0, Y: 0})
	}
}

func TestImageFileDesktopRevealRejectsRetargetedTab(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 30)
	path := writeImageFixture(t, ws.RootPath, "before.png")
	openImageFromTree(t, app, path)
	tab := app.Win.ActiveTab().ID
	calls := recordDesktopLauncher(t, app)
	paneOpenTabMenu(t, app, tab)
	action := menuItem(t, app.LastContextMenu, desktopRevealLabel()).Action
	app.retargetViewerTabs(path, filepath.Join(ws.RootPath, "after.png"), false)
	action()
	asyncIOStateFor(app).detachedCommands.Wait()
	requireNoDesktopLaunch(t, calls)
}

func TestImageFileSplitHasIndependentPlacementsAndFallback(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeImageFixture(t, ws.RootPath, "two.png")
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	openImageFromTree(t, app, path)
	app.presentImmediateFrame()
	app.View()
	first := app.Win.ActiveTab().ID
	app.splitEditor(ui.Horizontal, false)
	runAppCommand(t, app, app.drainLiveEditorCommands())
	app.presentImmediateFrame()
	view := app.View()
	if len(contentImages(view)) != 2 || contentImages(view)[0].Image == contentImages(view)[1].Image {
		t.Fatalf("split images need independent virtual placements: %+v", contentImages(view))
	}
	if app.panes.imageView(first) == nil || app.activeImageView() == nil {
		t.Fatal("split lost a pane's image view")
	}
	if app.panes.layout.views[first].imageState.decoded.Pixels != app.panes.layout.views[app.Win.ActiveTab().ID].imageState.decoded.Pixels {
		t.Fatal("split decoded identical image bytes twice")
	}
	app.terminals.images.supported = false
	app.refreshPaneImageGraphics()
	app.presentImmediateFrame()
	view = app.View()
	if len(contentImages(view)) != 0 || !strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("unsupported terminal did not render the image fallback")
	}
}

func TestImageFileWindowPublishesAndReleasesItsPlacement(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 160, 44)
	path := writeImageFixture(t, ws.RootPath, "window.png")
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	runAppCommand(t, app, app.openFileInWindow(path))
	app.presentImmediateFrame()
	view := app.View()
	tab := app.Win.ActiveTab()
	if !isImageTab(tab) || !app.Win.IsFloating(tab.Group) || len(contentImages(view)) != 1 {
		t.Fatal("image did not open with a placement in its own window")
	}
	id, group := tab.ID, tab.Group
	runAppCommand(t, app, app.closePopupWindowByID(string(paneWindowID(group))))
	app.presentImmediateFrame()
	if app.Win.TabByID(id) != nil || len(contentImages(app.View())) != 0 {
		t.Fatal("closing the image window retained its tab or terminal placement")
	}
}

func TestImageFileWheelZoomThroughShell(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 160, 40)
	path := writeImageFixture(t, ws.RootPath, "wheel.png")
	app.terminals.images = terminalImageState{supported: true, cellWidth: 8, cellHeight: 20}
	openImageFromTree(t, app, path)
	tab := app.Win.ActiveTab().ID
	for _, floating := range []bool{false, true} {
		if floating {
			app.openTabInWindow(tab)
		}
		app.presentImmediateFrame()
		before := contentImages(app.View())[0]
		screen := app.panes.imageView(tab)
		bounds, ok := app.screenRectOf(screen.ID())
		if !ok {
			t.Fatal("image screen is not mounted")
		}
		x, y := bounds.X+bounds.W/2, bounds.Y+bounds.H/2
		_, cmd := app.Update(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelUp})
		runAppCommand(t, app, cmd)
		app.presentImmediateFrame()
		after := contentImages(app.View())
		if len(after) != 1 || after[0].Columns <= before.Columns {
			t.Fatalf("floating=%v: wheel did not zoom at %d,%d (hit=%q, before=%+v after=%+v)", floating, x, y, app.mainHost().HitTest(x, y), before, after)
		}
		_, cmd = app.Update(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown})
		runAppCommand(t, app, cmd)
		app.presentImmediateFrame()
		if after := contentImages(app.View()); len(after) != 1 || after[0].Columns != before.Columns {
			t.Fatalf("floating=%v: wheel down did not restore the scale", floating)
		}
	}
}

func TestImagePlacementPublicationIsStableAndAllocationFree(t *testing.T) {
	app, ws := newRealShellApp(t)
	app.captureTerminalImages()
	if got := testing.AllocsPerRun(100, app.captureTerminalImages); got != 0 {
		t.Fatalf("publishing a frame without images allocated %.1f times", got)
	}

	path := writeImageFixture(t, ws.RootPath, "placements.png")
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	openImageFromTree(t, app, path)
	app.splitEditor(ui.Horizontal, false)
	runAppCommand(t, app, app.drainLiveEditorCommands())
	app.presentImmediateFrame()
	app.View()
	app.captureTerminalImages()
	if len(contentPlacements(app.images.placements)) != 2 {
		t.Fatalf("split published %d images, want 2", len(contentPlacements(app.images.placements)))
	}
	first, second := contentPlacements(app.images.placements)[0], contentPlacements(app.images.placements)[1]
	for range 100 {
		app.captureTerminalImages()
		if len(contentPlacements(app.images.placements)) != 2 || contentPlacements(app.images.placements)[0] != first || contentPlacements(app.images.placements)[1] != second {
			t.Fatal("unchanged split images changed publication order")
		}
	}
	if got := testing.AllocsPerRun(100, app.captureTerminalImages); got != 0 {
		t.Fatalf("publishing unchanged split images allocated %.1f times", got)
	}
}

func TestImageFileOpenFencesCloseAndWorkspaceChange(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeImageFixture(t, ws.RootPath, "fence.png")
	group := app.Win.ActiveGroup()
	prepared := app.openPaneFiles([]string{path}, group)().(paneFilesOpenedMsg)
	app.workspaces.switchGen.Add(1)
	app.applyPaneFilesOpened(prepared)
	if app.Win.TabByTitle(imageTabTitle(path)) != nil {
		t.Fatal("an old workspace's image appeared after switching")
	}
	openImageFromTree(t, app, path)
	tab := app.Win.TabByTitle(imageTabTitle(path))
	if tab == nil {
		t.Fatal("image was not opened")
	}
	prepared = app.openPaneFiles([]string{path}, group)().(paneFilesOpenedMsg)
	app.closeImageTab(tab.ID)
	app.applyPaneFilesOpened(prepared)
	if app.Win.TabByTitle(imageTabTitle(path)) != nil {
		t.Fatal("a late open resurrected a closed image")
	}
}

func TestImageFileRelativeReopenDoesNotRestoreAClosedTab(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeImageFixture(t, ws.RootPath, "relative.png")
	openImageFromTree(t, app, path)
	tab := app.Win.ActiveTab()
	group := app.Win.ActiveGroup()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, path)
	if err != nil {
		t.Skipf("cannot form a relative path on this filesystem: %v", err)
	}
	prepared := app.openPaneFiles([]string{relative}, group)().(paneFilesOpenedMsg)
	if len(prepared.files) != 1 || prepared.files[0].imageTab != tab.ID {
		t.Fatal("relative reopen did not retain the existing image tab")
	}
	app.closeImageTab(tab.ID)
	app.applyPaneFilesOpened(prepared)
	if app.Win.TabByTitle(imageTabTitle(path)) != nil {
		t.Fatal("a late relative reopen resurrected the closed image")
	}
}

func TestImageFileConnectedCoreReadsProjectBytes(t *testing.T) {
	root := t.TempDir()
	path := writeImageFixture(t, root, "remote.png")
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:9")
	shell := newRemoteJourneyShell(t, runtime, root)
	app := shell.app
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	openImageFromTree(t, app, path)
	app.presentImmediateFrame()
	view := app.View()
	if !isImageTab(app.Win.ActiveTab()) || len(contentImages(view)) != 1 || !strings.ContainsRune(view.RenderContent(), kitty.Placeholder) {
		t.Fatal("connected file tree did not render the image")
	}
	if app.EditorState.Tabs[path] != nil || app.editor.buffers.Get(path) != nil {
		t.Fatal("connected image was sent through the text document service")
	}
}

func TestImageFileConnectedExternalAndDeniedProjectLink(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input func(string) string
	}{
		{"native", func(path string) string { return path }},
		{"slash", func(path string) string { return strings.ReplaceAll(path, "\\", "/") }},
		{"backslash", func(path string) string { return strings.ReplaceAll(path, "/", "\\") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "backslash" && filepath.Separator == '/' {
				// A POSIX core keeps a backslash as part of a file name
				// (CanonicalClientPath); only a Windows path uses it to separate.
				t.Skip("a POSIX path has no backslash separator")
			}
			root := t.TempDir()
			external := writeImageFixture(t, t.TempDir(), "external.png")
			link := filepath.Join(root, "linked.png")
			if err := os.Symlink(external, link); err != nil {
				t.Skipf("cannot create symlink on this host: %v", err)
			}
			runtime := remoteJourneyRuntime(t, "http://127.0.0.1:9")
			shell := newRemoteJourneyShell(t, runtime, root)
			app := shell.app
			before := app.Win.TabCount()
			openImageFromTree(t, app, tc.input(link))
			if app.Win.TabCount() != before || app.Win.TabByTitle(imageTabTitle(filepath.ToSlash(link))) != nil {
				t.Fatal("a rejected project link was retried as an external read")
			}
			openImageFromTree(t, app, tc.input(external))
			want := filepath.ToSlash(external)
			if tab := app.Win.ActiveTab(); !isImageTab(tab) || tab.Resource.ID != want ||
				tab.Title != imageTabTitle(want) || tab.DisplayTitle != "external.png" {
				t.Fatalf("explicit external image did not open through the connected core: %+v", tab)
			}
		})
	}
}

func TestImageClientPathContainmentUsesCorePathSyntax(t *testing.T) {
	for _, tc := range []struct {
		root, candidate string
		within          bool
	}{
		{"/project", "/project/images/a.png", true},
		{"/project", "/project-other/a.png", false},
		{"/", "/other/a.png", true},
		{`C:\Work\Project`, `c:\work\project\image.png`, true},
		{"C:/Work/Project", "D:/Work/Project/image.png", false},
	} {
		if got := clientPathWithinRoot(tc.root, tc.candidate); got != tc.within {
			t.Errorf("clientPathWithinRoot(%q, %q) = %t", tc.root, tc.candidate, got)
		}
	}
}

func TestImageFileRestoresPaneAndFollowsRename(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeImageFixture(t, ws.RootPath, "before.png")
	openImageFromTree(t, app, path)
	renamed := filepath.Join(ws.RootPath, "after.png")
	if err := relocateNow(t, app, path, renamed); err != nil {
		t.Fatal(err)
	}
	if tab := app.Win.ActiveTab(); !isImageTab(tab) || tab.Resource.ID != renamed || tab.DisplayTitle != "after.png" {
		t.Fatalf("rename did not retarget image tab: %+v", tab)
	}
	memory := app.captureViewMemory()
	if len(memory.Panes) != 1 || memory.Panes[0].Active != renamed {
		t.Fatalf("image missing from remembered panes: %+v", memory.Panes)
	}
	restored := newTestApp(t)
	restored.ws = &diagnosticFixtureWorkspace{Workspace: restored.ws, service: restored.ws.LSPMgr(), root: ws.RootPath}
	restored.restoreViewPanes(memory)
	commands := restored.editor.commands
	restored.editor.commands = nil
	for _, command := range commands {
		restored.applyPaneFilesOpened(command().(paneFilesOpenedMsg))
	}
	if tab := restored.Win.ActiveTab(); !isImageTab(tab) || tab.Resource.ID != renamed || restored.panes.imageView(tab.ID) == nil {
		t.Fatalf("image tab was not restored: %+v", tab)
	}
}

func TestImageFileCorruptDataNeverOpensAnEditor(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := filepath.Join(ws.RootPath, "broken.png")
	if err := os.WriteFile(path, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.composer.input.SetInput("keep this draft")
	openImageFromTree(t, app, path)
	if app.Win.TabByTitle(imageTabTitle(path)) != nil || app.EditorState.Tabs[path] != nil ||
		app.editor.buffers.Get(path) != nil || app.composer.input.Value() != "keep this draft" {
		t.Fatal("invalid image opened as a tab or changed the composer")
	}
}

// Opt-in real terminal journey for scripts/tuishot.sh: F2 opens the file through
// the tree's normal selection message; F9 verifies the mounted viewer and exits.
func TestImageFileVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_IMAGE_FILE") != "1" {
		t.Skip("requires the repository terminal capture workflow")
	}
	app, ws := newRealShellApp(t)
	if os.Getenv("CRUDE_VISUAL_NERD") == "1" {
		app.Theme.Tree.Config.UseNerdFont = new(true)
		app.rootHost.SetTheme(app.Theme)
	}
	var path string
	if pdf := os.Getenv("CRUDE_VISUAL_PDF"); pdf != "" {
		usePDFProfile(t, app)
		data, err := os.ReadFile(pdf)
		if err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(ws.RootPath, "figures.pdf")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		app.Tree.Visible = false
	} else if os.Getenv("CRUDE_VISUAL_SVG") == "1" {
		path = filepath.Join(ws.RootPath, "diagram.svg")
		if err := os.WriteFile(path, []byte(svgDiagram), 0o600); err != nil {
			t.Fatal(err)
		}
	} else if photo := os.Getenv("CRUDE_VISUAL_SIXEL_PHOTO"); photo != "" {
		data, err := os.ReadFile(photo)
		if err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(ws.RootPath, "photo"+filepath.Ext(photo))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		path = writeImageDetailFixture(t, ws.RootPath)
		if os.Getenv("CRUDE_VISUAL_MARKDOWN_IMAGE") == "1" {
			path = writePaneFile(t, ws.RootPath, "guide.md", "Click the image to inspect the detail.\n\n![Resolution chart](image-detail.png)\n\nEnd of guide.")
			app.Tree.Visible = false
		}
	}
	model := &imageFileVisualModel{App: app, path: path}
	runImageVisualAcceptance(t, model)
}

func TestSixelAttachmentVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_SIXEL_ATTACHMENT") != "1" {
		t.Skip("requires the repository terminal capture workflow")
	}
	app := newTranscriptAttachmentApp(t)
	path, mime := os.Getenv("CRUDE_VISUAL_SIXEL_PHOTO"), "image/jpeg"
	if path == "" {
		path, mime = writeImageDetailFixture(t, t.TempDir()), "image/png"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Title: "Clipboard photo", Mime: mime, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	draft := app.composer.input.Value()
	if os.Getenv("CRUDE_VISUAL_ATTACHMENT_CHIP") == "1" {
		setAttachmentDestination(t, app, "crude")
		draft = ref.Label + " " + draft
		app.composer.input.SetInput(draft)
	}
	runImageVisualAcceptance(t, &imageFileVisualModel{App: app, reference: &ref, draft: draft})
}

func runImageVisualAcceptance(t *testing.T, model *imageFileVisualModel) {
	t.Helper()
	app := model.App
	model.t = t
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if evidence := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); evidence != "" {
		proof := "PASS image native"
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

func writeImageDetailFixture(t *testing.T, root string) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 960, 480))
	for y := range 480 {
		for x := range 960 {
			c := color.NRGBA{R: uint8(x * 255 / 960), G: uint8(y * 255 / 480), B: 180, A: 255}
			if y >= 260 {
				step := 1 + x/160
				c = color.NRGBA{R: 245, G: 245, B: 245, A: 255}
				if (x/step+y/step)%2 == 0 {
					c = color.NRGBA{R: 20, G: 20, B: 20, A: 255}
				}
			}
			if y < 50 {
				c = color.NRGBA{R: 245, G: 245, B: 245, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	d := font.Drawer{Dst: img, Src: image.NewUniform(color.Black), Face: basicfont.Face7x13, Dot: fixed.P(18, 28)}
	d.DrawString("SIXEL: native pixels | 1-6 pixel detail | smooth colour | small image text")
	path := filepath.Join(root, "image-detail.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(f, img)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

type imageFileVisualModel struct {
	captureShell
	t                                           *testing.T
	ready                                       bool
	path                                        string
	reference                                   *sessiondb.Reference
	draft                                       string
	chipCaption                                 string
	errors                                      []string
	sawSixel, sawMotion, sawSettled, sawCaption bool
}

func (m *imageFileVisualModel) Init() tea.Cmd {
	// newRealShellApp's synthetic size event starts a probe before a terminal
	// writer exists. Probe again through this real Program's writer.
	return tea.Batch(tickCmd(), m.App.probeTerminalImages())
}

func (m *imageFileVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	for _, placement := range contentPlacements(m.App.images.placements) {
		if placement.Protocol == tea.ImageSixel {
			m.sawSixel = true
			m.sawSettled = m.sawSettled || m.sawMotion && len(m.App.images.motion.active) == 0
		}
	}
	if m.reference != nil && !m.sawCaption {
		if w := currentAttachmentWindow(m.App); w != nil {
			frame := w.Content.(*ui.WindowFrameWidget).Frame()
			m.sawCaption = m.chipCaption != "" && m.chipCaption == frame.Title()
		} else {
			for _, chip := range m.App.composer.input.ReferenceChips(m.App.composer.rect.W) {
				if chip.ID == m.reference.ID {
					m.chipCaption = chip.Label
					break
				}
			}
		}
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			if m.reference != nil {
				return m, m.App.openAttachmentWindow(*m.reference)
			}
			_, cmd := m.App.Update(filetree.FileSelectedMsg{Path: m.path})
			return m, cmd
		case tea.KeyF9:
			if filepath.Ext(m.path) == ".pdf" {
				if pdf := m.App.activePDFView(); pdf == nil || len(pdf.Info().Pages) == 0 || m.App.rootHost.HasPointerCapture() {
					m.errors = append(m.errors, "the PDF did not open or a drag did not end")
				}
			} else if filepath.Ext(m.path) == ".svg" {
				if md := m.App.activeMarkdown(); md == nil || md.Kind() != markdownview.SVG || md.Viewer() == nil || md.Viewer().Bounds().Empty() {
					m.errors = append(m.errors, "the SVG preview has no drawing")
				}
			} else if m.reference == nil && (!isImageTab(m.App.Win.ActiveTab()) || m.App.activeImageView() == nil) {
				m.errors = append(m.errors, "the file image viewer was not mounted")
			}
			if m.reference == nil && m.App.focusedPopup() != nil {
				m.errors = append(m.errors, "a modal still covers the image viewer")
			}
			if m.reference != nil {
				wantOpen := os.Getenv("CRUDE_VISUAL_SIXEL_CLOSE") != "1"
				if (currentAttachmentWindow(m.App) != nil) != wantOpen || m.App.composer.input.Value() != m.draft {
					m.errors = append(m.errors, "the attachment has the wrong frame state or lost the composer draft")
				}
			}
			if os.Getenv("CRUDE_VISUAL_EXPECT_GRAPHICS") == "1" && len(contentPlacements(m.App.images.placements)) == 0 {
				m.errors = append(m.errors, "native image graphics were not negotiated")
			}
			if os.Getenv("CRUDE_VISUAL_EXPECT_SIXEL") == "1" && !m.sawSixel {
				m.errors = append(m.errors, "Sixel graphics were not negotiated")
			}
			if os.Getenv("CRUDE_VISUAL_SIXEL_MOTION") == "1" && (!m.sawMotion || !m.sawSettled) {
				m.errors = append(m.errors, "native input did not move the preview and settle back to Sixel")
			}
			if os.Getenv("CRUDE_VISUAL_ATTACHMENT_CHIP") == "1" && !m.sawCaption {
				m.errors = append(m.errors, "attachment chip and frame did not show the same caption")
			}
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	markCaptureReady(m.t, m.App, &m.ready)
	m.sawMotion = m.sawMotion || len(m.App.images.motion.active) > 0
	return m, cmd
}

func TestLargeRasterOpensPastBulkBoundary(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "photo.bmp")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	// A 24-bit bitmap with real row data, not a small PNG plus trailing bytes.
	const width, height = 5120, 4608
	header := make([]byte, 54)
	copy(header, "BM")
	for off, v := range map[int]uint32{2: 54 + width*height*3, 10: 54, 14: 40, 18: width, 22: height, 26: 1 + 24<<16} {
		binary.LittleEndian.PutUint32(header[off:], v)
	}
	if _, err = f.Write(header); err != nil {
		t.Fatal(err)
	}
	row := make([]byte, 3*width)
	for y := range height {
		row[0] = byte(y)
		if _, err = f.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root)
	m := shell.app
	openImageFromTree(t, m, path)
	_ = m.View()
	status, _, _ := m.activeHeaderContext()
	if m.activeImageView() == nil || !strings.Contains(status, "5120 × 4608") {
		t.Fatalf("large bitmap missing: %s %v", status, notificationSummaries(m))
	}
}
