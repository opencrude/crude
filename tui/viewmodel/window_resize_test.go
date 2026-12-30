package viewmodel

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/filetree"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/settingspages"
	"crude/types/conversation"
)

// resizeSizes is what a person does with the window in the middle of work: a
// tile beside another one, a strip, a corner, almost nothing, and in one jump.
var resizeSizes = [][][2]int{
	{{120, 40}, {90, 30}, {60, 24}, {44, 20}},
	{{44, 46}, {40, 12}},
	{{150, 10}, {150, 5}, {20, 5}, {8, 3}, {1, 1}},
}

var (
	pictureCells  = regexp.MustCompile(`\x{10EEEE}\pM*`)
	pictureColors = regexp.MustCompile(`\x1b\[[0-9;]*m▒`)
	sparkles      = strings.NewReplacer("🌟", "✨", "💫", "✨", "⭐", "✨")
)

// resizeJourney is an app that receives its own messages.
type resizeJourney struct {
	t    *testing.T
	app  *App
	sink sceneSink
}

func newResizeJourney(t *testing.T, app *App) resizeJourney {
	j := resizeJourney{t: t, app: app, sink: make(sceneSink, 4096)}
	if app.eventBus != nil {
		app.eventBus.SetSink(j.sink)
	}
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { j.sink <- msg }))
	// Like App.Init, request the catalog after attaching the message sink.
	// A load started during construction can finish before we can receive it.
	if app.launcher.screen != nil {
		app.refreshLauncherAsync(app.ws.RootPath())
	}
	return j
}

func (j resizeJourney) send(msg tea.Msg) {
	j.t.Helper()
	_, cmd := j.app.Update(msg)
	j.run(cmd)
	j.app.View()
}

// run runs a command beside the app, as the program does. The clock is the
// one of settle.
func (j resizeJourney) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		switch msg := cmd().(type) {
		case nil, TickMsg:
		case tea.BatchMsg:
			for _, next := range msg {
				j.run(next)
			}
		default:
			j.sink <- msg
		}
	}()
}

func (j resizeJourney) keys(text string) {
	j.t.Helper()
	for _, r := range text {
		j.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// settle runs the work that is on its way until the screen stands still.
func (j resizeJourney) settle() string {
	j.t.Helper()
	last, moved, still := "", "", 0
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		select {
		case msg := <-j.sink:
			j.send(msg)
			continue
		case <-time.After(15 * time.Millisecond):
		}
		j.send(TickMsg(time.Now()))
		if screen := j.app.launcher.screen; screen != nil && (screen.Loading() || screen.BrandShown() && j.app.brandRoom() > 0 && j.app.brandPicture() == nil) && j.app.launcherHostVisible() {
			still = 0
			continue
		}
		now := stillRows(j.app.View().RenderContent())
		if view := j.app.activePDFView(); view != nil {
			now += fmt.Sprintf("\nplace %+v", view.Place())
		}
		if now != last {
			last, moved, still = now, differentRows(last, now), 0
			continue
		}
		if still++; still > 4 {
			return last
		}
	}
	j.t.Fatalf("the screen never stood still%s", moved)
	return ""
}

// Only the new session icon and the picture IDs can vary after loading.
func stillRows(screen string) string {
	screen = sparkles.Replace(pictureCells.ReplaceAllString(screen, "▒"))
	return pictureColors.ReplaceAllString(screen, "▒")
}

func longText(line string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, line+"\n", i)
	}
	return b.String()
}

// A person makes the window small in the middle of work and large again. The
// same screen comes back: the scroll position, the caret, the selection, the
// text that they were writing, what was open and what had the focus.
func TestWindowResizeGivesTheScreenBack(t *testing.T) {
	files := map[string]string{
		"long.go":    "package main\n\n" + longText("func handler%03d(first, second int) int { return first*second + first // a rather long line of code that wraps when it is narrow", 200),
		"guide.md":   "# Guide\n\n" + longText("## Part %d\n\nA paragraph of prose that needs more than one row when the window is narrow, with **bold** words in it.\n", 60),
		"text.ipynb": notebookWithText,
	}
	type surface struct {
		name string
		open func(j resizeJourney)
	}
	openFile := func(name string) func(resizeJourney) {
		return func(j resizeJourney) {
			j.send(filetree.FileSelectedMsg{Path: filepath.Join(j.app.ws.RootPath(), name)})
			j.settle()
		}
	}
	key := func(code rune, mod tea.KeyMod) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code, Mod: mod} }
	surfaces := []surface{
		{"start", func(resizeJourney) {}},
		{"dialog", func(j resizeJourney) { j.app.maybeOpenWorkspaceTrustPrompt() }},
		{"editor", func(j resizeJourney) {
			openFile("long.go")(j)
			for range 90 {
				j.send(key(tea.KeyDown, 0))
			}
			for range 12 {
				j.send(key(tea.KeyRight, tea.ModShift))
			}
		}},
		{"editor scrolled away from its caret", func(j resizeJourney) {
			openFile("long.go")(j)
			for range 20 {
				j.send(tea.MouseWheelMsg{X: 90, Y: 20, Button: tea.MouseWheelDown})
			}
		}},
		{"find", func(j resizeJourney) {
			openFile("long.go")(j)
			j.send(key('f', tea.ModCtrl))
			j.keys("handler12")
		}},
		{"replace", func(j resizeJourney) {
			openFile("long.go")(j)
			j.send(key('h', tea.ModCtrl))
			j.keys("first")
			j.send(key(tea.KeyTab, 0))
			j.keys("one")
		}},
		{"markdown", func(j resizeJourney) {
			openFile("guide.md")(j)
			for range 15 {
				j.send(tea.MouseWheelMsg{X: 90, Y: 20, Button: tea.MouseWheelDown})
			}
		}},
		{"notebook", func(j resizeJourney) {
			openFile("text.ipynb")(j)
			j.send(key(tea.KeyDown, 0))
			j.send(key(tea.KeyEnter, 0))
			j.keys("new_text = 1 ")
		}},
		{"command palette", func(j resizeJourney) {
			j.app.toggleCommandPalette()
			j.keys("git")
			j.send(key(tea.KeyDown, 0))
		}},
		{"settings", func(j resizeJourney) {
			j.app.openSettingsPage(settingspages.PageGeneral, "")
			j.settle()
			for range 4 {
				j.send(key(tea.KeyTab, 0))
			}
		}},
		{"git", func(j resizeJourney) {
			j.run(j.app.openGitPanel(gitpanel.ModeChanges))
			j.settle()
		}},
		{"menu", func(j resizeJourney) {
			openFile("long.go")(j)
			j.send(tea.MouseClickMsg{X: 90, Y: 12, Button: tea.MouseRight})
			j.send(key(tea.KeyDown, 0))
			j.send(key(tea.KeyDown, 0))
		}},
		{"split panes", func(j resizeJourney) {
			openFile("long.go")(j)
			j.app.handleMainPaneCommand("pane.split-right")
			j.settle()
			openFile("guide.md")(j)
			if len(j.app.Win.GroupIDs()) < 2 {
				j.t.Fatal("no second pane")
			}
		}},
		{"comparison", func(j resizeJourney) {
			openFile("long.go")(j)
			j.keys("a new line of text")
			for range 30 {
				j.send(key(tea.KeyDown, 0))
			}
			j.keys("and another one")
			j.run(j.app.openLocalDiff(j.app.EditorState.Editor, localDiffSaved))
			// The comparison is computed off Update. Under the race detector
			// its placeholder can stay still long enough to look settled.
			for deadline := time.Now().Add(time.Minute); strings.Contains(j.settle(), "Updating the comparison"); {
				if time.Now().After(deadline) {
					j.t.Fatal("the comparison never finished")
				}
			}
			for range 6 {
				j.send(tea.MouseWheelMsg{X: 90, Y: 20, Button: tea.MouseWheelDown})
			}
		}},
		{"pdf", func(j resizeJourney) {
			openFile("book.pdf")(j)
			view := j.app.activePDFView()
			for deadline := time.Now().Add(time.Minute); view.State().State != "ready"; j.settle() {
				if time.Now().After(deadline) {
					j.t.Fatal("the PDF never opened")
				}
			}
			for range 12 {
				j.send(tea.MouseWheelMsg{X: 90, Y: 20, Button: tea.MouseWheelDown})
			}
		}},
		{"floating pane", func(j resizeJourney) {
			openFile("long.go")(j)
			openFile("guide.md")(j)
			j.app.openTabInWindow(j.app.Win.ActiveTab().ID)
			j.settle()
			if len(j.app.Win.FloatingGroupIDs()) == 0 {
				j.t.Fatal("no floating pane")
			}
		}},
	}
	for _, s := range surfaces {
		t.Run(s.name, func(t *testing.T) {
			app := askCrudeApp(t, 160, 45, files)
			app.registerOverlayHandlers()
			writePDFFixture(t, app.ws.RootPath(), "book.pdf", 8)
			app.terminals.images = terminalImageState{started: true, supported: true, cellWidth: 9, cellHeight: 20}
			app.refreshPaneImageGraphics()
			j := newResizeJourney(t, app)
			j.settle()
			if app.focusedPopup() != nil { // a new folder asks for trust
				j.send(key(tea.KeyEnter, 0))
				j.settle()
			}
			s.open(j)
			compareAfterResizes(j, 160, 45)
		})
	}
	t.Run("chat", func(t *testing.T) {
		app, _ := findChatApp(t)
		app.registerOverlayHandlers()
		for i := range 40 {
			app.appendActiveMessage(conversation.ChatMessage{Role: conversation.RoleAssistant, Time: time.Unix(200+int64(i), 0),
				Content: fmt.Sprintf("Answer %d has a sentence that is long enough to need more rows in a narrow window than in a wide one.", i)})
		}
		j := newResizeJourney(t, app)
		j.send(tea.WindowSizeMsg{Width: 160, Height: 45})
		app.composer.input.SetInput("a draft\nof three\nlines")
		j.settle()
		for range 8 {
			j.send(tea.MouseWheelMsg{X: 80, Y: 15, Button: tea.MouseWheelUp})
		}
		compareAfterResizes(j, 160, 45)
	})
}

func compareAfterResizes(j resizeJourney, width, height int) {
	j.t.Helper()
	before := j.settle()
	for _, sizes := range resizeSizes {
		for _, size := range sizes {
			j.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			if size[0]*size[1] > 200 {
				j.settle()
			}
		}
		j.send(tea.WindowSizeMsg{Width: width, Height: height})
		after := j.settle()
		// The caret blinks and an icon moves: wait for the same moment.
		for deadline := time.Now().Add(3 * time.Second); after != before && time.Now().Before(deadline); {
			after = j.settle()
		}
		if after != before {
			j.t.Errorf("after %v the screen is not the same%s", sizes, differentRows(before, after))
			before = after
		}
	}
}

// differentRows lists the rows that differ, as text and, when the text is the
// same, by their colors.
func differentRows(before, after string) string {
	var b strings.Builder
	old, now := strings.Split(before, "\n"), strings.Split(after, "\n")
	shown := 0
	for y := range max(len(old), len(now)) {
		row := func(rows []string) string {
			if y < len(rows) {
				return rows[y]
			}
			return ""
		}
		if row(old) == row(now) {
			continue
		}
		if shown++; shown > 8 {
			b.WriteString("\n  …")
			break
		}
		was, is := strings.TrimRight(ansi.Strip(row(old)), " "), strings.TrimRight(ansi.Strip(row(now)), " ")
		if was == is {
			from := 0
			for a, c := row(old), row(now); from < min(len(a), len(c)) && a[from] == c[from]; {
				from++
			}
			part := func(row string) string { return fmt.Sprintf("%q", row[max(0, from-40):min(len(row), from+80)]) }
			was, is = part(row(old)), part(row(now))
		}
		fmt.Fprintf(&b, "\n%3d - %s\n    + %s", y, was, is)
	}
	return b.String()
}
