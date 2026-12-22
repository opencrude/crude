package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/ui"
)

func reversedCells(app *App, r ui.Rect) int {
	count := 0
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			if app.mainSurf.Buffer().Get(x, y).Attr.Has(cell.AttrReverse) {
				count++
			}
		}
	}
	return count
}

func TestComposerAndQuestionCaretFollowInputOwnerAndTerminalFocus(t *testing.T) {
	app, prompt := questionDockJourneyApp(t)
	draft := app.composer.input.Value()
	questionDockClickInput(t, app, prompt)
	app.SpinFrame = 0
	app.composer.input.SetSpinFrame(0)
	questionDockPaint(app)
	if reversedCells(app, app.composer.rect) != 0 || reversedCells(app, app.sessions.deckRect) == 0 {
		t.Fatal("question owns input but composer also paints a caret, or question has none")
	}
	questionDockClickText(t, app, app.composer.rect, "private composer draft")
	questionDockPaint(app)
	if reversedCells(app, app.composer.rect) == 0 || reversedCells(app, app.sessions.deckRect) != 0 {
		t.Fatal("composer focus did not remove the retained question caret")
	}
	_, _ = app.Update(tea.BlurMsg{})
	questionDockPaint(app)
	if reversedCells(app, app.composer.rect) != 0 || reversedCells(app, app.sessions.deckRect) != 0 {
		t.Fatal("terminal blur left a caret visible")
	}
	_, _ = app.Update(tea.FocusMsg{})
	questionDockPaint(app)
	if reversedCells(app, app.composer.rect) == 0 || reversedCells(app, app.sessions.deckRect) != 0 || app.composer.input.Value() != draft {
		t.Fatal("terminal focus did not restore the composer and its unchanged draft")
	}
}

func TestMainComposerHintFollowsFocusAndRecipient(t *testing.T) {
	app, _ := newRealShellApp(t)
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 26})
	app.AddOrchestrator("hint-agent")
	node := app.AgentView.ActiveNode()
	node.Label = "Tomasz"
	node.State.Running = false
	check := func(want, absent string) {
		t.Helper()
		app.forceFrame()
		app.View()
		if app.composer.rect.Empty() {
			t.Fatal("composer is not mounted")
		}
		got := paneJourneyText(app, app.composer.rect)
		if want != "" && !strings.Contains(got, want) || absent != "" && strings.Contains(got, absent) {
			t.Fatalf("composer text %q, want %q and no %q", got, want, absent)
		}
	}
	app.setFocusTabBar()
	// The hint names both ways to attach when the composer has room, and
	// drops words, never cuts one, when it has less.
	app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	check("To Tomasz · Ctrl+P to attach", "…")
	// At 100 columns the composer also keeps a column for its Send button,
	// so the short hint is still the one that fits whole.
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 26})
	check("To Tomasz · Ctrl+P to attach", "…")
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 26})
	check("Write a message to Tomasz. Enter to send. Ctrl+P or right-click to attach files.", "a note")
	node.State.Running = true
	check("Write a note for Tomasz. Ctrl+P or right-click to attach files.", "Enter to send")
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 26})
	app.setFocusInput()
	check("", "Write a note")
	app.setFocusTabBar()
	app.OverlayState.SetBlocking(true)
	check("Draft your next message.", "Write a note")
	app.OverlayState.SetBlocking(false)
	node.State.Running = false
	node.Label = "Malia"
	check("To Malia · Ctrl+P to attach", "Tomasz")
	app.composer.input.SetInput("my actual draft")
	check("my actual draft", "Write a message")
}

func TestEditorCaretFollowsPopupAndTerminalFocus(t *testing.T) {
	app, _ := newRealShellApp(t)
	openEditorTabs(t, app, "main.go")
	app.SpinFrame = 0
	app.forceFrame()
	app.View()
	r := app.panes.layout.groups[app.Win.ActiveGroup()].editor
	if reversedCells(app, r) == 0 {
		t.Fatal("focused editor has no caret")
	}
	app.toggleCommandPalette()
	app.forceFrame()
	app.View()
	if reversedCells(app, r) != 0 {
		t.Fatal("editor kept a caret while the palette owned input")
	}
	app.overlayHost.Close(ui.OverlayCommandPalette)
	app.forceFrame()
	app.View()
	if reversedCells(app, r) == 0 {
		t.Fatal("editor caret did not return after closing the palette")
	}
	_, _ = app.Update(tea.BlurMsg{})
	app.forceFrame()
	app.View()
	if reversedCells(app, r) != 0 {
		t.Fatal("editor caret survived terminal blur")
	}
	_, _ = app.Update(tea.FocusMsg{})
	app.forceFrame()
	app.View()
	if reversedCells(app, r) == 0 {
		t.Fatal("editor caret did not return after terminal focus")
	}
}

func TestHeaderShowsLiveFocusedFileLineCount(t *testing.T) {
	for _, width := range []int{160, 80} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app, _ := newRealShellApp(t)
			_, _ = app.Update(tea.WindowSizeMsg{Width: width, Height: 30})
			openEditorTabs(t, app, "main.go")
			check := func(want string) {
				t.Helper()
				app.forceFrame()
				app.View()
				r, ok := app.rootHost.ScreenRect(app.headerScreen.ID())
				if !ok || !strings.Contains(paneJourneyText(app, r), want) {
					t.Fatalf("header does not show %q: %q", want, paneJourneyText(app, r))
				}
			}
			check("1:1 · 2 lines")
			_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
			_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			check("3:1 · 3 lines")

			empty := filepath.Join(app.ws.RootPath(), "empty.txt")
			if err := os.WriteFile(empty, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			openEditorTabs(t, app, "empty.txt")
			check("1:1 · 1 line")
			app.AddOrchestrator("header-agent")
			app.forceFrame()
			app.View()
			r, _ := app.rootHost.ScreenRect(app.headerScreen.ID())
			if strings.Contains(paneJourneyText(app, r), "1 line") {
				t.Fatal("the prior editor's count leaked into the agent header")
			}
		})
	}
}

// Kitty keyboard protocol terminals report numpad keys as separate keys. The
// real shell entry point must treat numpad Enter as Enter and the Num Lock-off
// keypad arrows as arrows.
func TestNumpadEnterAndArrowsActLikeMainKeys(t *testing.T) {
	app, _ := newRealShellApp(t)
	_, _ = app.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	openEditorTabs(t, app, "main.go")
	check := func(want string) {
		t.Helper()
		app.forceFrame()
		app.View()
		r, ok := app.rootHost.ScreenRect(app.headerScreen.ID())
		if !ok || !strings.Contains(paneJourneyText(app, r), want) {
			t.Fatalf("header does not show %q: %q", want, paneJourneyText(app, r))
		}
	}
	check("1:1 · 2 lines")
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyKpEnter, Mod: tea.ModNumLock})
	check("3:1 · 3 lines")
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyKpUp})
	check("2:1 · 3 lines")
}
