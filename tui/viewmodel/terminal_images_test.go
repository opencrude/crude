package viewmodel

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/agent/sessiondb"
	"crude/internal/logger"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/workspace/eventbus"
)

func TestEmptyPaneIllustrationOnlyUsesNativeGraphics(t *testing.T) {
	app, _ := newRealShellApp(t)
	sink := make(markdownSink, 64)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.resetPictures()
	paneJourneySize(app, 140, 40)
	app.AddOrchestrator("keep")
	paneJourneyKey(app, 'l', tea.ModCtrl|tea.ModAlt)
	g := app.panes.layout.groups[app.Win.ActiveGroup()]
	baseline := strings.Split(paneJourneyText(app, g.body), "\n")
	checkRows := func(text string) {
		t.Helper()
		rows := strings.Split(text, "\n")
		for _, label := range []string{"This pane is empty", "New agent", "Open file", "Restore agent", "Close pane"} {
			if y := panelRow(rows, label); y < 0 || y != panelRow(baseline, label) {
				t.Fatalf("illustration moved or hid %q:\n%s", label, text)
			}
		}
	}
	noImage := func() {
		t.Helper()
		view := app.View()
		if len(contentImages(view)) != 0 || strings.ContainsAny(paneJourneyText(app, g.body), "▀"+string(kitty.Placeholder)) {
			t.Fatal("unexpected picture or cell fallback")
		}
	}
	noImage()
	app.probeTerminalImages()
	id := app.terminals.images.probeID
	app.Update(uv.PrimaryDeviceAttributesEvent{62, 4})
	noImage()
	app.Update(uv.CellSizeEvent{Width: 9, Height: 20})
	await := func(protocol tea.ImageProtocol) *tea.TerminalImage {
		t.Helper()
		pumpMarkdown(t, app, sink, func() bool {
			images := contentImages(app.View())
			return len(images) == 1 && images[0].Protocol == protocol
		})
		p := contentImages(app.View())[0]
		text := paneJourneyText(app, g.body)
		checkRows(text)
		if p.Rows > 4 || p.Columns > 12 || !p.Image.Supports(protocol) || !strings.ContainsRune(text, kitty.Placeholder) ||
			strings.ContainsRune(text, '▀') {
			t.Fatalf("illustration missing or moved the actions: %+v\n%s", p, text)
		}
		return p.Image
	}
	dark := await(tea.ImageSixel)
	app.ApplyThemePreset("light")
	if await(tea.ImageSixel) == dark {
		t.Fatal("the illustration did not follow the theme")
	}
	app.Update(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id + 1), VirtualPlacement: true}, Payload: []byte("OK")})
	app.Update(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	await(tea.ImageKitty)
	paneJourneyKey(app, 'r', 0)
	noImage()
	paneJourneyKey(app, tea.KeyEsc, 0)
	await(tea.ImageKitty)
	paneJourneySize(app, 100, 19)
	noImage()
	paneJourneySize(app, 140, 40)
	await(tea.ImageKitty)
	app.probeTerminalImages()
	noImage()
	checkRows(paneJourneyText(app, g.body))
}

func TestTerminalImageAttachmentWindowSurvivesSwitchButPendingOpenDoesNot(t *testing.T) {
	for _, loading := range []bool{false, true} {
		app, first, second, left, right := paneOwnershipSessions(t)
		app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 24}
		app.focusMainGroup(left)
		ref, err := first.RefStore.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: attachmentImageBytes(t)})
		if err != nil {
			t.Fatal(err)
		}
		command := app.openAttachmentWindow(ref)
		if !loading {
			runAppCommand(t, app, command)
			if len(contentImages(app.View())) != 1 || currentAttachmentWindow(app) == nil {
				t.Fatal("attachment image missing in its regular window")
			}
		}
		app.focusMainGroup(right)
		if app.ActiveSession != second {
			t.Fatal("fixture did not change the active session")
		}
		if loading {
			runAppCommand(t, app, command)
			if app.Win.TabByTitle(imageTabTitle(attachmentWindowPath(ref))) != nil || len(contentImages(app.View())) != 0 {
				t.Fatal("late image open crossed session ownership")
			}
		} else if app.Win.TabByTitle(imageTabTitle(attachmentWindowPath(ref))) == nil {
			t.Fatal("switching agents closed a regular image window")
		}
	}
}

func TestTerminalImageGeometryLoggedOnChange(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	log, err := logger.OpenProcessLog(filepath.Join(t.TempDir(), "display.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	wsOf(app).Logger = log
	app.resetPictures()
	defer app.stopPictures()
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 20, Height: 40})
	app.handleTerminalImageMessage(uv.PixelSizeEvent{Width: 20 * app.width, Height: 40 * app.height})
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 10, Height: 20})
	if err := log.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log.Path())
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Count(text, "image_geometry") != 2 || !strings.Contains(text, "cell_width_px=20 cell_height_px=40") ||
		!strings.Contains(text, "cell_width_px=10 cell_height_px=20") || !strings.Contains(text, "protocol=") {
		t.Fatalf("missing or duplicate display evidence: %s", text)
	}
}

func TestTerminalImageProbeFencesSupportAndGeometry(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	if command := app.probeTerminalImages(); command == nil || app.terminals.images.probeID == 0 {
		t.Fatal("terminal probe did not establish a reply owner")
	}
	id := app.terminals.images.probeID
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id ^ 1)}, Payload: []byte("OK")})
	if app.terminals.images.supported || app.terminals.images.probeID != id {
		t.Fatal("foreign response enabled terminal graphics")
	}
	app.handleTerminalImageMessage(terminalImageProbeTimeoutMsg{id: id ^ 1})
	if app.terminals.images.probeID != id {
		t.Fatal("stale timer cancelled a different terminal probe")
	}
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	if !app.terminals.images.supported || app.terminals.images.probeID != 0 {
		t.Fatal("matching terminal response did not enable graphics")
	}
	app.handleTerminalImageMessage(terminalImageProbeTimeoutMsg{id: id})
	if !app.terminals.images.supported {
		t.Fatal("completed probe was disabled by its delayed timer")
	}
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 9, Height: 24})
	if app.terminals.images.cellWidth != 9 || app.terminals.images.cellHeight != 24 {
		t.Fatal("terminal font geometry was ignored")
	}
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: -1, Height: 0})
	if app.terminals.images.cellWidth != 9 || app.terminals.images.cellHeight != 24 {
		t.Fatal("invalid geometry replaced the known terminal aspect")
	}
	for _, response := range []string{"EINVAL: unsupported virtual placement", "timeout"} {
		app.probeTerminalImages()
		id := app.terminals.images.probeID
		if response == "timeout" {
			app.handleTerminalImageMessage(terminalImageProbeTimeoutMsg{id: id})
		} else {
			app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte(response)})
		}
		if app.terminals.images.supported {
			t.Fatal("rejected/unresponsive terminal kept graphics enabled")
		}
	}
}

func TestTerminalImageRenderedAttachmentJourney(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	original := attachmentImageBytes(t)
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: original})
	if err != nil {
		t.Fatal(err)
	}
	app.appendActiveMessage(conversation.ChatMessage{InternalID: "graphics-post", Role: conversation.RoleUser, Content: ref.Label,
		Attachments: []attachment.Target{{Start: 0, End: len([]rune(ref.Label)), ReferenceID: ref.ID, Label: ref.Label}}})
	clickTranscriptAttachment(t, app, ref.Label)
	view := app.View()
	if len(contentImages(view)) != 0 || !strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("unprobed terminal did not use the existing cell preview")
	}
	app.probeTerminalImages()
	id := app.terminals.images.probeID
	app.Update(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	if len(contentImages(app.View())) != 0 {
		t.Fatal("graphics used an invented font aspect before terminal measurement")
	}
	app.Update(uv.CellSizeEvent{Width: 9, Height: 24})
	view = app.View()
	if len(contentImages(view)) != 1 || contentImages(view)[0].Image == nil || !strings.ContainsRune(view.RenderContent(), kitty.Placeholder) || strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("real transcript attachment did not switch to original-pixel graphics")
	}
	resource := contentImages(view)[0].Image
	originalColumns := contentImages(view)[0].Columns
	app.frameGate.deferred, app.frameGate.due = true, false
	pixels := app.panes.layout.views[app.Win.ActiveTab().ID].imageState.decoded.Pixels
	app.activeImageView().SetImage(pixels, nil)
	if deferred := app.View(); len(contentImages(deferred)) != 1 || contentImages(deferred)[0].Image != resource || !strings.ContainsRune(deferred.RenderContent(), kitty.Placeholder) {
		t.Fatal("coalesced cells lost their paired terminal image resource")
	}
	app.activeImageView().SetImage(pixels, resource)
	app.presentImmediateFrame()
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.ANSI256})
	if len(contentImages(app.View())) != 0 || !strings.ContainsRune(app.View().RenderContent(), '▀') {
		t.Fatal("downsampled image identity did not fall back safely")
	}
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	if got := contentImages(app.View()); len(got) != 1 || got[0].Image != resource {
		t.Fatal("true-color negotiation lost the already prepared image")
	}
	window := currentAttachmentWindow(app)
	window.SetPosition(3, 2)
	window.MarkContentDirty()
	moved := app.View()
	if len(contentImages(moved)) != 1 || contentImages(moved)[0].Image != resource {
		t.Fatal("moving a window reconstructed its immutable image")
	}
	// Resizing the window must republish virtual geometry while retaining the
	// original PNG, not resample/encode it during the UI callback.
	w, h := window.Size()
	x, y := window.Position()
	app.Update(tea.MouseClickMsg{X: x + w - 1, Y: y + h - 1, Button: tea.MouseLeft})
	app.Update(tea.MouseMotionMsg{X: x + w - 25, Y: y + h - 7, Button: tea.MouseLeft})
	app.Update(tea.MouseReleaseMsg{X: x + w - 25, Y: y + h - 7, Button: tea.MouseLeft})
	resized := app.View()
	if len(contentImages(resized)) != 1 || contentImages(resized)[0].Image != resource || contentImages(resized)[0].Columns >= originalColumns {
		t.Fatalf("pointer resize did not refit the retained image: %+v", contentImages(resized))
	}
	// Shrinking the outer terminal clips the existing window through ordinary
	// composition, without replacing or encoding its image resource.
	app.Update(tea.WindowSizeMsg{Width: 54, Height: 20})
	clipped := app.View()
	if len(contentImages(clipped)) != 1 || contentImages(clipped)[0].Image != resource || clipped.Surface.Bounds().Dx() != 54 || clipped.Surface.Bounds().Dy() != 20 {
		t.Fatalf("narrow terminal did not clip the retained image: %+v", contentImages(clipped))
	}
	closeAttachmentWindowForTest(t, app)
	closed := app.View()
	if len(contentImages(closed)) != 0 || contentPlaceholders(app) || app.composer.input.Value() != "KEEP MY COMPOSER DRAFT" {
		t.Fatal("closing image left image cells/resources or consumed the composer")
	}
	command := app.openAttachmentWindow(ref)
	app.composer.cancelAttachmentOpen()
	runAppCommand(t, app, command)
	if len(contentImages(app.View())) != 0 || currentAttachmentWindow(app) != nil {
		t.Fatal("a cancelled open resurrected the attachment window")
	}
}

func TestTerminalImagePreparationNormalizesOtherFormatsOffUI(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, image.NewNRGBA(image.Rect(0, 0, 20, 10)), nil); err != nil {
		t.Fatal(err)
	}
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/jpeg", Data: jpegData.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, app, app.openAttachmentWindow(ref))
	view := app.panes.layout.views[app.Win.ActiveTab().ID]
	if view == nil || view.imageState.decoded.Pixels == nil || view.imageState.decoded.Pixels.Bounds().Dx() != 20 {
		t.Fatal("JPEG did not use the normal decoded image pane")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store, lane := app.images.residency.snapshotOwner()
	if snapshot, err := prepareAttachmentImage(ctx, &attachmentOpenState{ref: ref, store: app.RefStore()}, store, lane); err == nil || snapshot != nil {
		t.Fatal("cancelled owner prepared terminal image data")
	}
}

func TestSixelTerminalAttachmentUsesNativeImages(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{
		Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: attachmentImageBytes(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, app, app.openAttachmentWindow(ref))
	app.probeTerminalImages()
	app.Update(uv.PrimaryDeviceAttributesEvent{65, 4, 6, 18, 22})
	if len(contentImages(app.View())) != 0 {
		t.Fatal("Sixel used invented cell geometry")
	}
	app.Update(uv.CellSizeEvent{Width: 9, Height: 20})
	view := app.View()
	if len(contentImages(view)) != 1 || contentImages(view)[0].Protocol != tea.ImageSixel ||
		contentImages(view)[0].CellWidth != 9 || contentImages(view)[0].CellHeight != 20 || strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("Sixel-capable terminal still received a block-character attachment preview")
	}
	// A failed Kitty probe must not disable an independently confirmed Sixel path.
	app.Update(terminalImageProbeTimeoutMsg{id: app.terminals.images.probeID})
	if len(contentImages(app.View())) != 1 {
		t.Fatal("Kitty timeout disabled Sixel images")
	}
	if app.composer.input.Value() != "KEEP MY COMPOSER DRAFT" {
		t.Fatal("terminal capability responses changed the draft")
	}
}

func TestSixelTerminalFileUsesNativeImages(t *testing.T) {
	app, ws := newRealShellApp(t)
	path := writeImageFixture(t, ws.RootPath, "sixel.png")
	openImageFromTree(t, app, path)
	app.probeTerminalImages()
	app.Update(uv.PrimaryDeviceAttributesEvent{65, 4, 6, 18, 22})
	app.Update(uv.CellSizeEvent{Width: 9, Height: 20})
	view := app.View()
	if len(contentImages(view)) != 1 || contentImages(view)[0].Protocol != tea.ImageSixel || strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("Sixel-capable terminal still received a block-character file preview")
	}
}

func TestSixelRectangleCopyRequiresDirectWindowsTerminal(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	for _, name := range []string{"WT_SESSION", "STY", "TMUX", "SSH_CONNECTION"} {
		t.Setenv(name, "")
	}
	probe := func(want bool, attrs ...int) {
		t.Helper()
		app.probeTerminalImages()
		app.handleTerminalImageMessage(uv.PrimaryDeviceAttributesEvent(attrs))
		app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 10, Height: 20})
		if got := app.View().SixelCopy; got != want {
			t.Fatalf("attributes %v: rectangle copy = %v, want %v", attrs, got, want)
		}
	}
	probe(false, 61, 4, 28)
	t.Setenv("WT_SESSION", "test")
	probe(false, 61, 28)
	probe(false, 61, 4)
	probe(false, 65, 4, 28)
	probe(true, 61, 4, 6, 28)
	app.handleTerminalImageMessage(tea.ResumeMsg{})
	if app.View().SixelCopy {
		t.Fatal("resumed with a previous terminal's rectangle support")
	}
	t.Setenv("TMUX", "test")
	probe(false, 61, 4, 28)
}

// tmux 3.4 advertises Sixel for every terminal behind it. It then replaced the
// pictures of large headings with text and erased that at the next text on the
// row: a reply in tmux had gaps where its headings belong.
func TestTmuxAnswerDoesNotProveSixel(t *testing.T) {
	for _, tc := range []struct {
		name, tmux string
		attributes uv.PrimaryDeviceAttributesEvent
	}{
		{"inside tmux", "/tmp/tmux-1000/default,1,0", uv.PrimaryDeviceAttributesEvent{1, 2, 4}},
		{"over SSH from tmux", "", uv.PrimaryDeviceAttributesEvent{1, 2, 4}},
		{"another answer from tmux", "/tmp/tmux-1000/default,1,0", uv.PrimaryDeviceAttributesEvent{62, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TMUX", tc.tmux)
			app := newTranscriptAttachmentApp(t)
			app.probeTerminalImages()
			app.Update(tc.attributes)
			app.Update(uv.CellSizeEvent{Width: 3, Height: 9})
			if got := app.terminalGraphics().Protocol; got != tea.ImageNone {
				t.Fatalf("Crude draws pictures with protocol %d", got)
			}
			// A Kitty answer crossed tmux to the real terminal and back.
			id := app.terminals.images.probeID
			app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id + 1), VirtualPlacement: true}, Payload: []byte("OK")})
			app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
			if got := app.terminalGraphics().Protocol; got != tea.ImageKitty {
				t.Fatalf("the terminal's own answer gave protocol %d", got)
			}
		})
	}
}

func TestSixelNegotiationTimeoutRejectionAndKittyPreference(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	app.handleTerminalImageMessage(uv.PrimaryDeviceAttributesEvent{65, 4})
	if app.terminals.images.sixel {
		t.Fatal("unsolicited attributes enabled Sixel before a probe")
	}
	app.probeTerminalImages()
	old := app.terminals.images.probeID
	app.probeTerminalImages()
	id := app.terminals.images.probeID
	app.handleTerminalImageMessage(terminalImageProbeTimeoutMsg{id: old})
	if app.terminals.images.sixelProbeID != id {
		t.Fatal("old timeout retired the current Sixel probe")
	}
	app.handleTerminalImageMessage(uv.PrimaryDeviceAttributesEvent{65, 6, 18, 22})
	if app.terminals.images.sixel {
		t.Fatal("attributes without feature 4 enabled Sixel")
	}
	app.probeTerminalImages()
	id = app.terminals.images.probeID
	app.handleTerminalImageMessage(terminalImageProbeTimeoutMsg{id: id})
	app.handleTerminalImageMessage(uv.PrimaryDeviceAttributesEvent{65, 4})
	if app.terminals.images.sixel {
		t.Fatal("a response after the deadline enabled Sixel")
	}
	app.probeTerminalImages()
	id = app.terminals.images.probeID
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id + 1), VirtualPlacement: true}, Payload: []byte("OK")})
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	app.handleTerminalImageMessage(uv.PrimaryDeviceAttributesEvent{65, 4})
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 9, Height: 20})
	if app.terminals.images.protocol() != tea.ImageKitty {
		t.Fatal("Sixel displaced confirmed full-colour Kitty graphics")
	}
	app.handleTerminalImageMessage(tea.ColorProfileMsg{Profile: colorprofile.ANSI256})
	if app.terminals.images.protocol() != tea.ImageSixel {
		t.Fatal("palette output disabled Sixel, whose markers are consumed before terminal colour conversion")
	}
	app.handleTerminalImageMessage(tea.ResumeMsg{})
	if app.terminals.images.protocol() != tea.ImageNone {
		t.Fatal("resume reused stale terminal capabilities")
	}
}

func TestSixelBeatsUnconfirmedKittyPlaceholders(t *testing.T) {
	app, ws := newRealShellApp(t)
	openImageFromTree(t, app, writeImageFixture(t, ws.RootPath, "fallback.png"))
	for _, lateDA := range []bool{false, true} {
		app.probeTerminalImages()
		id := app.terminals.images.probeID
		// A terminal with upload support but no virtual placements replies
		// OK without U=1. It would print colored placeholder glyphs as text.
		attrs := uv.PrimaryDeviceAttributesEvent{62, 1, 4}
		if !lateDA {
			app.Update(attrs)
		}
		app.Update(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id + 1)}, Payload: []byte("OK")})
		app.Update(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
		if lateDA {
			app.Update(attrs)
		}
		app.Update(uv.CellSizeEvent{Width: 8, Height: 18})
		if images := contentImages(app.View()); len(images) != 1 || images[0].Protocol != tea.ImageSixel {
			t.Fatalf("late DA=%v: wanted Sixel, got %+v", lateDA, images)
		}
	}
}

// A phone that still starts Crude can take longer to answer than Crude waits.
// Its answer still counts, or every PDF would open as text until a restart.
func TestLateAnswerAboutPicturesCounts(t *testing.T) {
	app := newTestApp(t)
	app.probeTerminalImages()
	id := app.terminals.images.probeID
	app.terminals.images.cellWidth, app.terminals.images.cellHeight = 9, 20
	app.handleTerminalImageMessage(terminalImageProbeTimeoutMsg{id: id})
	if app.terminals.images.protocol() != tea.ImageNone {
		t.Fatal("a terminal without an answer shows pictures")
	}
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id ^ 1)}, Payload: []byte("OK")})
	if app.terminals.images.supported {
		t.Fatal("the answer to another question counted")
	}
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id + 1), VirtualPlacement: true}, Payload: []byte("OK")})
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	if app.terminals.images.protocol() != tea.ImageKitty || !app.terminals.images.placeholders {
		t.Fatalf("the late answer did not count: %+v", app.terminals.images)
	}
}
