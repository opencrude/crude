package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/hostterm"
)

// A person typing on a phone sees where the text goes.
func TestPhoneComposerShowsItsCaretWhileThePersonCanType(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	requests := hostOnBrowser(t, app)
	app.AddOrchestrator("phone-caret")
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 28})
	useFinger(t, app, true)
	composer, ok := app.screenRectOf(app.composer.screen.ID())
	if !ok || composer.Empty() {
		t.Fatal("no composer on the phone")
	}
	caret := func() bool {
		app.View()
		composer, _ := app.screenRectOf(app.composer.screen.ID())
		for y := composer.Y; y < composer.Y+composer.H; y++ {
			for x := composer.X; x < composer.X+composer.W; x++ {
				if app.mainSurf.Buffer().Get(x, y).Attr&cell.AttrReverse != 0 {
					return true
				}
			}
		}
		return false
	}
	if caret() {
		t.Fatal("a caret shows before the person can type")
	}
	// A floating or short keyboard can go unreported, as on some phones.
	rowJourneyClick(t, app, composer.X+composer.W/2, composer.Y+composer.H/2, tea.MouseLeft)
	awaitKeyboard(t, requests, true, "a tap in the composer")
	app.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	if !caret() {
		t.Fatal("no caret after a tap in the composer")
	}
	app.Update(hostterm.KeyboardMsg{Shown: true})
	if !caret() {
		t.Fatal("no caret with the keyboard up")
	}
	app.Update(hostterm.KeyboardMsg{Shown: false})
	if caret() {
		t.Fatal("a caret stays after the person put the keyboard away")
	}
}
