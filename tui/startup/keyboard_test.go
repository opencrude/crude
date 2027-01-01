package startup

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/screens/filepicker"
	"crude/tui/ui"
)

func keyboardChooser(t *testing.T, count int) *Model {
	t.Helper()
	root := t.TempDir()
	initial := coreprotocol.StartupSnapshot{Root: root, FolderKind: "home"}
	for i := range count {
		name := string(rune('A' + i))
		initial.Workspaces = append(initial.Workspaces, projectstore.Info{ProjectName: name, ProjectDir: filepath.Join(root, name)})
	}
	m := NewModel(context.Background(), &fakeStartup{}, initial)
	t.Cleanup(m.Close)
	return m
}

func assertStartupFocus(t *testing.T, m *Model, want ui.ComponentID) {
	t.Helper()
	if got := m.host.Focused(); got != want {
		t.Fatalf("keyboard focus=%q, want %q\n%s", got, want, paintText(m))
	}
}

func TestChooserArrowKeysVisitActionsAndPreviousWorkspaces(t *testing.T) {
	m := keyboardChooser(t, 3)
	assertStartupFocus(t, m, continueID)
	send(t, m, key(tea.KeyDown))
	assertStartupFocus(t, m, openID)
	send(t, m, key(tea.KeyTab))
	assertStartupFocus(t, m, quitID)
	send(t, m, key(tea.KeyDown))
	assertStartupFocus(t, m, previousID)
	if selected, _ := m.root.previous.Selected(); selected.Label != "B" {
		t.Fatalf("Down from the actions must land on the next workspace: %+v", selected)
	}
	send(t, m, key(tea.KeyDown))
	if selected, _ := m.root.previous.Selected(); selected.Label != "C" {
		t.Fatalf("Down did not move to C: %+v", selected)
	}
	send(t, m, key(tea.KeyUp))
	send(t, m, key(tea.KeyUp))
	assertStartupFocus(t, m, openID) // Quit stands beside it, not above the list
	send(t, m, key(tea.KeyUp))
	assertStartupFocus(t, m, continueID)
	send(t, m, key(tea.KeyUp))
	assertStartupFocus(t, m, previousID)
	if selected, _ := m.root.previous.Selected(); selected.Label != "C" {
		t.Fatalf("Up from the card must land on the last row: %+v", selected)
	}
	send(t, m, key(tea.KeyUp))
	send(t, m, key(tea.KeyEnter))
	if m.Result() != m.initial.Workspaces[1].ProjectDir {
		t.Fatalf("Enter did not open keyboard-selected B: %q", m.Result())
	}
}

// People open Crude to go on with their work: one Enter, or one press on the
// card, opens the workspace they used last. A new workspace does not compete.
func TestStartContinuesTheLastWorkspace(t *testing.T) {
	m := keyboardChooser(t, 3)
	text := paintText(m)
	order := []string{"Continue", "A ", "New workspace", "Other workspaces", "B ", "C "}
	for i, at := 0, 0; i < len(order); i++ {
		next := strings.Index(text[at:], order[i])
		if next < 0 {
			t.Fatalf("%q does not follow %v:\n%s", order[i], order[:i], text)
		}
		at += next
	}
	send(t, m, key(tea.KeyEnter))
	if m.Result() != m.initial.Workspaces[0].ProjectDir {
		t.Fatalf("Enter opened %q, want the last workspace", m.Result())
	}
	m = keyboardChooser(t, 3)
	click(t, m, continueID)
	if m.Result() != m.initial.Workspaces[0].ProjectDir {
		t.Fatalf("a press on the card opened %q, want the last workspace", m.Result())
	}
}

// A long list has a search. It starts with any letter, finds the last
// workspace too, and Enter opens the first match.
func TestStartSearchFindsAWorkspace(t *testing.T) {
	m := keyboardChooser(t, 3)
	if m.root.hasSearch() {
		t.Fatal("a short list has a search")
	}
	m = keyboardChooser(t, 12)
	letter := func(r rune) { send(t, m, tea.KeyPressMsg{Code: r, Text: string(r)}) }
	letter('k')
	assertStartupFocus(t, m, searchID)
	if items := m.root.previous.Items(); items[0].Label != "K" {
		t.Fatalf("typing k shows %+v", items)
	}
	send(t, m, key(tea.KeyEsc))
	if items := m.root.previous.Items(); m.closed || len(items) != 11 {
		t.Fatalf("Esc left %d rows, closed %v; want the whole list back", len(items), m.closed)
	}
	send(t, m, key(tea.KeyEsc))
	assertStartupFocus(t, m, continueID)
	letter('a')
	send(t, m, key(tea.KeyEnter))
	if m.Result() != m.initial.Workspaces[0].ProjectDir {
		t.Fatalf("Enter opened %q, want the first match", m.Result())
	}
	m = keyboardChooser(t, 12)
	for range 4 {
		letter('q')
	}
	if text := paintText(m); !strings.Contains(text, "No workspace matches.") {
		t.Fatalf("a search without a match says nothing:\n%s", text)
	}
}

func TestEmptyChooserSkipsNoninteractiveWorkspaceList(t *testing.T) {
	for _, nav := range []rune{tea.KeyDown, tea.KeyTab} {
		m := keyboardChooser(t, 0)
		send(t, m, key(nav))
		assertStartupFocus(t, m, quitID)
		send(t, m, key(tea.KeyEnter))
		if !m.closed {
			t.Fatal("Enter on Quit did not close")
		}
	}
}

func TestPickerKeyboardCycleSkipsDisabledMoreAndReachesCancel(t *testing.T) {
	m := keyboardChooser(t, 0)
	send(t, m, key(tea.KeyEnter))
	assertStartupFocus(t, m, filepicker.FilterID)
	send(t, m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	assertStartupFocus(t, m, filepicker.DrivesID)
	send(t, m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	assertStartupFocus(t, m, pathGoID)
	for _, id := range []ui.ComponentID{filepicker.DrivesID, filepicker.FilterID, filepicker.NewFolderID, filepicker.ListID, filepicker.ActionsID, filepicker.ActionsID} {
		send(t, m, key(tea.KeyTab))
		assertStartupFocus(t, m, id)
	}
	send(t, m, key(tea.KeyEnter))
	if m.root.mode != selection || m.closed {
		t.Fatal("keyboard Cancel did not return to the chooser")
	}
	if !strings.Contains(paintText(m), emptyWorkspaces) {
		t.Fatal("Cancel did not repaint the chooser")
	}
}

func TestStartupIntroductionKeyboardAndPickerRoundTrip(t *testing.T) {
	for _, activate := range []rune{tea.KeyEnter, tea.KeySpace} {
		m := NewModel(context.Background(), &fakeStartup{}, coreprotocol.StartupSnapshot{Root: t.TempDir(), ShowIntroduction: true})
		t.Cleanup(m.Close)
		send(t, m, key(tea.KeyTab))
		assertStartupFocus(t, m, goID)
		send(t, m, key(activate))
		if m.root.mode != picking || !m.picker.IsOpen() {
			t.Fatal("keyboard activation of Let's go did not open folder picker")
		}
		send(t, m, key(tea.KeyEsc))
		assertStartupFocus(t, m, openID)
		send(t, m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
		assertStartupFocus(t, m, quitID)
		send(t, m, key(tea.KeyEsc))
		if !m.closed {
			t.Fatal("Esc did not quit chooser")
		}
	}
}

func TestPickerReverseTabVisitsBothActionButtons(t *testing.T) {
	m := keyboardChooser(t, 0)
	send(t, m, key(tea.KeyEnter))
	send(t, m, ctrl('l'))
	assertStartupFocus(t, m, pathID)
	back := tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	send(t, m, back)
	assertStartupFocus(t, m, filepicker.ActionsID)
	// Entering backwards lands on Cancel, then Open, the tree and New Folder.
	send(t, m, back)
	assertStartupFocus(t, m, filepicker.ActionsID)
	send(t, m, back)
	assertStartupFocus(t, m, filepicker.ListID)
	send(t, m, back)
	assertStartupFocus(t, m, filepicker.NewFolderID)
}
