package viewmodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/hostterm"
)

// phoneFinger drives an app on a phone as the browser page does: gestures for
// what fingers do, and what the page was told about the screen.
type phoneFinger struct {
	t   *testing.T
	app *App
}

func newPhoneFinger(t *testing.T, files map[string]string) phoneFinger {
	t.Helper()
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		openEditorTabs(t, app, name)
	}
	return onPhone(t, app)
}

func onPhone(t *testing.T, app *App) phoneFinger {
	t.Helper()
	hostOnBrowser(t, app)
	app.viewer.hosted.TouchState = func(termstream.Touch) {}
	app.Update(tea.WindowSizeMsg{Width: phoneTestCols, Height: phoneTestRows})
	useFinger(t, app, true)
	return phoneFinger{t, app}
}

func (f phoneFinger) gesture(g termstream.Gesture) {
	f.t.Helper()
	_, cmd := f.app.Update(hostterm.GestureMsg(g))
	if g.Name != termstream.GesturePickMove && g.Name != termstream.GesturePanEnd {
		runAppCommand(f.t, f.app, cmd)
	}
	f.app.View()
}

func (f phoneFinger) tap(x, y int) {
	f.t.Helper()
	rowJourneyClick(f.t, f.app, x, y, tea.MouseLeft)
	f.app.View()
}

// at finds text on the screen: the cell of its first character.
func (f phoneFinger) at(text string) (x, y int) {
	f.t.Helper()
	if fw := f.app.focusedPopup(); fw != nil {
		x, y = windowTextCell(f.t, fw, text)
		dx, dy := fw.Position()
		return x + dx, y + dy
	}
	for y := range phoneTestRows {
		if before, _, ok := strings.Cut(rowText(f.app, y), text); ok {
			return len([]rune(before)), y
		}
	}
	f.t.Fatalf("%q is not on the screen:\n%s", text, shellText(f.app))
	return 0, 0
}

// press is a long press that lets go again.
func (f phoneFinger) press(text string) {
	f.t.Helper()
	x, y := f.at(text)
	f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: x + 1, Y: y})
	f.gesture(termstream.Gesture{Name: termstream.GesturePickEnd})
}

func (f phoneFinger) selected(want, when string) {
	f.t.Helper()
	got := ""
	if picker := f.app.viewer.pick.picker; picker != nil {
		got = picker.PickedText()
	}
	if got != want {
		f.t.Fatalf("%s selected %q, want %q", when, got, want)
	}
}

// command taps a command of the bar over the selection.
func (f phoneFinger) command(label string) {
	f.t.Helper()
	pick := f.app.viewer.pick
	if pick.bar == nil {
		f.t.Fatalf("no bar with %s:\n%s", label, shellText(f.app))
	}
	for x := range pick.barRect.W {
		if c, ok := pick.bar.CommandAt(x); ok && c.Label == label {
			f.tap(pick.barRect.X+x+1, pick.barRect.Y+1)
			return
		}
	}
	f.t.Fatalf("the bar has no %s", label)
}

// A long press takes a word. The finger that stays down takes more words, the
// handles move by characters, and the bar has the commands. Back ends it.
func TestPhoneLongPressSelectsInAnEditor(t *testing.T) {
	f := newPhoneFinger(t, map[string]string{"a.txt": "alpha beta gamma\ndelta epsilon\nzeta eta\n"})
	x, y := f.at("beta")
	f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: x + 1, Y: y})
	f.selected("beta", "a long press")
	if f.app.viewer.pick.bar != nil {
		t.Fatal("the bar came while the finger was down")
	}
	gx, _ := f.at("gamma")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickMove, X: gx + 2, Y: y})
	f.selected("beta gamma", "the finger on the next word")
	// It goes back over the word and takes the text before it.
	ax, _ := f.at("alpha")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickMove, X: ax + 1, Y: y})
	f.selected("alpha ", "the finger that came back past the start")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickEnd})

	// A handle moves its own end by characters, across lines too.
	f.press("epsilon")
	f.selected("epsilon", "the second long press")
	ex, ey := f.at("epsilon")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickGrab, Last: true})
	f.gesture(termstream.Gesture{Name: termstream.GesturePickMove, X: ex + 2, Y: ey})
	f.selected("eps", "the last handle")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickEnd})
	f.gesture(termstream.Gesture{Name: termstream.GesturePickGrab})
	f.gesture(termstream.Gesture{Name: termstream.GesturePickMove, X: gx + 3, Y: y})
	f.selected("ma\ndelta eps", "the first handle on the line above")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickEnd})

	f.gesture(termstream.Gesture{Name: termstream.GestureBack})
	if f.app.viewer.pick.picker != nil || f.app.EditorState.Editor.HasSelection() || len(f.app.EditorState.Tabs) == 0 {
		t.Fatal("Back did not end only the selection")
	}
}

// Two fingers hold one end each.
func TestPhoneTwoFingersSelect(t *testing.T) {
	f := newPhoneFinger(t, map[string]string{"a.txt": "one two three four five\n"})
	x, y := f.at("three")
	f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: x + 1, Y: y})
	fx, _ := f.at("four")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickMove, X: fx + 1, Y: y})
	tx, _ := f.at("two")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickMove, Finger: 1, X: tx + 1, Y: y})
	f.selected("two three four", "the second finger")
}

// The selection has one owner: a tap elsewhere ends it with its bar, and what
// the page draws goes with it.
func TestPhoneTapEndsTheSelection(t *testing.T) {
	f := newPhoneFinger(t, map[string]string{"a.txt": "one two three\nfour\n"})
	f.press("two")
	if f.app.viewer.pick.bar == nil || !strings.Contains(f.app.viewer.touchShown, "picked") {
		t.Fatalf("no bar or handles: %q", f.app.viewer.touchShown)
	}
	x, y := f.at("four")
	f.tap(x+1, y)
	if f.app.viewer.pick.picker != nil || f.app.viewer.pick.bar != nil || strings.Contains(f.app.viewer.touchShown, "picked") {
		t.Fatalf("the selection stayed: %q", f.app.viewer.touchShown)
	}
}

// Text in a field selects as well, and Cut takes it out of the field.
func TestPhoneLongPressInTheComposerCuts(t *testing.T) {
	app, _ := findChatApp(t)
	app.registerOverlayHandlers()
	f := onPhone(t, app)
	f.app.composer.input.SetInput("keep this draft")
	f.app.unfocus() // the draft gets the focus with the press
	f.app.View()
	f.press("this")
	f.selected("this", "a long press in the draft")
	if f.app.viewer.keyboard.Shown() {
		t.Fatal("a long press brought up the keyboard")
	}
	f.command("Cut")
	if got := f.app.composer.input.Value(); got != "keep  draft" {
		t.Fatalf("Cut left %q", got)
	}
}

// Text of a chat selects too, over the edge of the view: a finger that rests
// at the first row scrolls the chat and takes the text that comes.
func TestPhoneLongPressInAChatScrolls(t *testing.T) {
	app, _ := findChatApp(t)
	app.registerOverlayHandlers()
	f := onPhone(t, app)
	f.press("needle")
	f.selected("needle", "a long press in a chat")
	x, y := f.at("reply 29")
	f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: x + 1, Y: y})
	top, ok := app.touchedRect(app.viewer.pick.host, app.viewer.pick.picker.ID())
	if !ok {
		t.Fatal("the chat is not on the screen")
	}
	f.gesture(termstream.Gesture{Name: termstream.GesturePickMove, X: x + 1, Y: top.Y})
	before := app.viewer.pick.picker.PickedText()
	for range 12 {
		app.Update(pickScrollMsg{app.viewer.pick.picker})
		app.View()
	}
	after := app.viewer.pick.picker.PickedText()
	if len(after) <= len(before) || !strings.HasSuffix(after, "reply") {
		t.Fatalf("the edge did not take more text:\n%q\n%q", before, after)
	}
	f.gesture(termstream.Gesture{Name: termstream.GesturePickEnd})
	if ends, _ := app.viewer.pick.picker.PickedEnds(); ends.Last.Shown {
		t.Fatal("the end of the selection is still in view: the chat did not scroll")
	}
}

// The page slides a chat by pixels, so Crude names the exact rows that move:
// the text of the chat, not the app bar, the scrollbar or the composer.
func TestPhoneNamesTheRowsThatScroll(t *testing.T) {
	app, screen := findChatApp(t)
	app.registerOverlayHandlers()
	onPhone(t, app)
	app.View()
	areas := func() (found []termstream.TouchScroll) {
		var state termstream.Touch
		if err := json.Unmarshal([]byte(app.viewer.touchShown), &state); err != nil {
			t.Fatal(err)
		}
		return state.Scrolls
	}
	got := areas()
	if len(got) != 1 {
		t.Fatalf("scroll areas = %+v", got)
	}
	chat := got[0]
	r, ok := app.touchedRect(app.rootHost, screen.ID())
	if !ok || chat.Y != r.Y || chat.Y+chat.H > r.Y+r.H || chat.H != screen.ScrollModel().Viewport() {
		t.Fatalf("the chat is at %+v with %d rows, but the scroll area is %+v", r, screen.ScrollModel().Viewport(), chat)
	}
	if chat.X != r.X || chat.X+chat.W >= r.X+r.W {
		t.Fatalf("the area %+v covers the scrollbar of %+v", chat, r)
	}
	if chat.Below != 0 || chat.Above == 0 {
		t.Fatalf("at the end of the chat: %+v", chat)
	}
	for range 200 {
		app.Update(tea.MouseWheelMsg{X: chat.X + 5, Y: chat.Y + 5, Button: tea.MouseWheelUp})
	}
	app.View()
	if top := areas()[0]; top.Above != 0 || top.Below == 0 {
		t.Fatalf("at the start of the chat: %+v", top)
	}
}

// Text of a popup selects in its own window.
func TestPhoneLongPressInThePalette(t *testing.T) {
	f := newPhoneFinger(t, nil)
	f.app.toggleCommandPalette()
	for _, char := range "open settings" {
		_, cmd := f.app.Update(tea.KeyPressMsg{Code: char, Text: string(char)})
		runAppCommand(t, f.app, cmd)
	}
	f.app.View()
	f.press("settings")
	f.selected("settings", "a long press in the palette's search")
	f.command("Cut")
	if got := f.app.viewer.pick.picker; got != nil {
		t.Fatalf("Cut left the selection %q", got.PickedText())
	}
}

// Where there is no text, a long press is a right click.
func TestPhoneLongPressOffTextOpensTheMenu(t *testing.T) {
	f := newPhoneFinger(t, map[string]string{"a.txt": "one\n"})
	_, y := f.at("one")
	f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: phoneTestCols - 5, Y: y + 6})
	if st, _, _ := f.app.contextMenuLevel(0); st == nil {
		t.Fatalf("no menu:\n%s", shellText(f.app))
	}
	if f.app.viewer.pick.picker != nil {
		t.Fatal("empty space was selected")
	}
}

// A double tap selects a word with the same handles and bar.
func TestPhoneDoubleTapSelects(t *testing.T) {
	f := newPhoneFinger(t, map[string]string{"a.txt": "one two three\n"})
	x, y := f.at("two")
	f.tap(x+1, y)
	f.tap(x+1, y)
	f.selected("two", "a double tap")
	if f.app.viewer.pick.bar == nil {
		t.Fatal("the double tap has no bar")
	}
}
