package viewmodel

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/agent/sessiondb"
	"crude/tui/ui"
	"crude/types/attachment"
	"crude/types/conversation"
)

func TestTerminalImageOwnerSwitchRemovesResourcesAndRejectsDecode(t *testing.T) {
	for _, loading := range []bool{false, true} {
		app, first, second, left, right := paneOwnershipSessions(t)
		app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 24}
		app.focusMainGroup(left)
		ref, err := first.RefStore.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: attachmentImageBytes(t)})
		if err != nil {
			t.Fatal(err)
		}
		command := app.beginReferencePreview(ref)
		owner := app.composer.referenceOverlay
		if !loading {
			runAppCommand(t, app, command)
			if len(app.View().Images) != 1 {
				t.Fatal("owner's prepared image is missing")
			}
		}
		app.focusMainGroup(right)
		if app.ActiveSession != second || len(app.View().Images) != 0 || owner.screen.IsOpen() || app.composer.referenceOverlay != nil {
			t.Fatal("session/pane selection retained a foreign preview or image resource")
		}
		if loading {
			runAppCommand(t, app, command)
			if len(app.View().Images) != 0 || app.overlayHost.IsOpen(ui.OverlayTextOverlay) {
				t.Fatal("previous session's late decode reopened its preview")
			}
		}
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
	if len(view.Images) != 0 || !strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("unprobed terminal did not use the existing cell preview")
	}
	app.probeTerminalImages()
	id := app.terminals.images.probeID
	app.Update(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	if len(app.View().Images) != 0 {
		t.Fatal("graphics used an invented font aspect before terminal measurement")
	}
	app.Update(uv.CellSizeEvent{Width: 9, Height: 24})
	view = app.View()
	if len(view.Images) != 1 || view.Images[0].Image == nil || !strings.ContainsRune(view.RenderContent(), kitty.Placeholder) || strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("real transcript attachment did not switch to original-pixel graphics")
	}
	resource := view.Images[0].Image
	originalColumns := view.Images[0].Columns
	app.frameGate.deferred, app.frameGate.due = true, false
	app.sessionTextOverlay().SetImageResource(nil)
	if deferred := app.View(); len(deferred.Images) != 1 || deferred.Images[0].Image != resource || !strings.ContainsRune(deferred.RenderContent(), kitty.Placeholder) {
		t.Fatal("coalesced cells lost their paired terminal image resource")
	}
	app.sessionTextOverlay().SetImageResource(resource)
	app.presentImmediateFrame()
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.ANSI256})
	if len(app.View().Images) != 0 || !strings.ContainsRune(app.View().RenderContent(), '▀') {
		t.Fatal("downsampled image identity did not fall back safely")
	}
	app.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	if got := app.View().Images; len(got) != 1 || got[0].Image != resource {
		t.Fatal("true-color negotiation lost the already prepared image")
	}
	window := app.overlayHost.Window(ui.OverlayTextOverlay)
	window.SetPosition(3, 2)
	window.MarkContentDirty()
	moved := app.View()
	if len(moved.Images) != 1 || moved.Images[0].Image != resource {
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
	if len(resized.Images) != 1 || resized.Images[0].Image != resource || resized.Images[0].Columns >= originalColumns {
		t.Fatalf("pointer resize did not refit the retained image: %+v", resized.Images)
	}
	// Shrinking the outer terminal clips the existing window through ordinary
	// composition, without replacing or encoding its image resource.
	app.Update(tea.WindowSizeMsg{Width: 54, Height: 20})
	clipped := app.View()
	if len(clipped.Images) != 1 || clipped.Images[0].Image != resource || clipped.Surface.Bounds().Dx() != 54 || clipped.Surface.Bounds().Dy() != 20 {
		t.Fatalf("narrow terminal did not clip the retained image: %+v", clipped.Images)
	}
	_, closeCommand := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, closeCommand)
	closed := app.View()
	if len(closed.Images) != 0 || strings.ContainsRune(closed.RenderContent(), kitty.Placeholder) || app.composer.input.Value() != "KEEP MY COMPOSER DRAFT" {
		t.Fatal("closing image left image cells/resources or consumed the composer")
	}
	// A late async decode may not resurrect the preview after close.
	command := app.beginReferencePreview(ref)
	state := app.composer.referenceOverlay
	app.overlayHost.Close(ui.OverlayTextOverlay)
	runAppCommand(t, app, command)
	app.applyReferenceContent(referenceContentLoadedMsg{owner: state, image: image.NewNRGBA(image.Rect(0, 0, 1, 1)), resource: resource})
	if len(app.View().Images) != 0 || app.overlayHost.IsOpen(ui.OverlayTextOverlay) {
		t.Fatal("closed-owner image result reopened terminal graphics")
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
	state := &referenceOverlayState{ref: ref, store: app.RefStore(), ctx: context.Background()}
	result := loadReferencePreview(state)
	if result.err != nil || result.resource == nil || result.image == nil || result.image.Bounds().Dx() != 20 {
		t.Fatalf("JPEG was not decoded/prepared for native graphics: %v", result.err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	state.ctx = ctx
	result = loadReferencePreview(state)
	if result.err == nil || result.resource != nil || result.image != nil {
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
	runAppCommand(t, app, app.beginReferencePreview(ref))
	app.probeTerminalImages()
	app.Update(uv.PrimaryDeviceAttributesEvent{65, 4, 6, 18, 22})
	if len(app.View().Images) != 0 {
		t.Fatal("Sixel used invented cell geometry")
	}
	app.Update(uv.CellSizeEvent{Width: 9, Height: 20})
	view := app.View()
	if len(view.Images) != 1 || view.Images[0].Protocol != tea.ImageSixel ||
		view.Images[0].CellWidth != 9 || view.Images[0].CellHeight != 20 || strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("Sixel-capable terminal still received a block-character attachment preview")
	}
	// A failed Kitty probe must not disable an independently confirmed Sixel path.
	app.Update(terminalImageProbeTimeoutMsg{id: app.terminals.images.probeID})
	if len(app.View().Images) != 1 {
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
	if len(view.Images) != 1 || view.Images[0].Protocol != tea.ImageSixel || strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("Sixel-capable terminal still received a block-character file preview")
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
