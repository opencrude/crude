package launcher

import (
	"fmt"
	"testing"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
	"crude/tui/ui"
)

func launcherContractHost(t *testing.T, width, height int, workspaces []projectstore.Info) (*Screen, *ui.Host) {
	t.Helper()
	s := New(theme.DefaultDark())
	s.SetData("/projects/current", workspaces)
	h := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(h.Focus)
	h.Resize(width, height)
	h.Layout()
	s.SyncFocus()
	return s, h
}

func manyWorkspaces(n int) []projectstore.Info {
	out := make([]projectstore.Info, n)
	for i := range out {
		out[i] = projectstore.Info{
			ProjectName: fmt.Sprintf("ws-%02d", i),
			ProjectDir:  fmt.Sprintf("/projects/ws-%02d", i),
		}
	}
	return out
}

func TestLauncherAnimationPublishesOnlyChangedInk(t *testing.T) {
	s, _ := launcherContractHost(t, 100, 24, nil)
	if s.SetAnimation(16, 0) || s.SetAnimation(500, 0) || s.SetAnimation(9999, 0) {
		t.Fatal("settled action ink requested a repaint without a glyph change")
	}
	if !s.SetAnimation(10000, 0) || s.SetAnimation(10016, 0) {
		t.Fatal("settled action did not publish exactly its changed glyph")
	}
	s.BeginLoad("/projects/current")
	if !s.SetAnimation(10032, 0) || s.SetAnimation(10032, 0) {
		t.Fatal("loading rule lost its clock or invalidated the same frame twice")
	}
	s.FinishLoad("/projects/current", nil, nil)
	if s.SetAnimation(10048, 0) {
		t.Fatal("settled loading rule retained continuous clock damage")
	}
}

// TestLauncherHostKeyboardContractTable documents Screen/Host keyboard behavior
// for fixed action rows, workspace list navigation, filter mode, and bounds.
func TestLauncherHostKeyboardContractTable(t *testing.T) {
	t.Run("filter_slash_activates_once", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, []projectstore.Info{
			{ProjectName: "alpha", ProjectDir: "/projects/alpha"},
		})
		res := h.Handle(tea.KeyPressMsg{Code: '/', Text: "/"})
		if !res.Handled || !s.FilterActive() || h.Focused() != SearchID {
			t.Fatalf("slash should activate filter: handled=%v active=%v focus=%q", res.Handled, s.FilterActive(), h.Focused())
		}
		h.Handle(tea.KeyPressMsg{Code: 'a', Text: "a"})
		if got := s.Query(); got != "a" {
			t.Fatalf("typed query=%q want a", got)
		}
		// Second slash is typed into the field, not a second activation.
		h.Handle(tea.KeyPressMsg{Code: '/', Text: "/"})
		if got := s.Query(); got != "a/" {
			t.Fatalf("second slash should append to query, got %q", got)
		}
	})

	t.Run("backspace_on_empty_filter_closes", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, nil)
		h.Handle(tea.KeyPressMsg{Code: '/', Text: "/"})
		res := h.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
		if !res.Handled || s.FilterActive() {
			t.Fatal("backspace on empty filter should deactivate")
		}
	})

	t.Run("navigation_bounds_fixed_and_workspace_rows", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, []projectstore.Info{
			{ProjectName: "alpha", ProjectDir: "/projects/alpha"},
			{ProjectName: "beta", ProjectDir: "/projects/beta"},
		})
		if got := s.SelectedItem(); got == nil || got.Kind != ItemNewSession {
			t.Fatalf("initial=%#v want NewSession", got)
		}
		h.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
		if got := s.SelectedItem(); got == nil || got.Kind != ItemNewSession {
			t.Fatalf("up at top stays on hero: %#v", got)
		}
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		if got := s.SelectedItem(); got == nil || got.Kind != ItemOpenFolder {
			t.Fatalf("down to open folder: %#v", got)
		}
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		if got := s.SelectedItem(); got == nil || got.Workspace == nil || got.Workspace.Name != "alpha" {
			t.Fatalf("down to first workspace: %#v", got)
		}
		h.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
		if got := s.SelectedItem(); got == nil || got.Workspace == nil || got.Workspace.Name != "beta" {
			t.Fatalf("end to last workspace: %#v", got)
		}
		h.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
		if got := s.SelectedItem(); got == nil || got.Kind != ItemNewSession {
			t.Fatalf("home to first selectable: %#v", got)
		}
	})

	t.Run("pgup_pgdown_clamped", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, []projectstore.Info{
			{ProjectName: "only", ProjectDir: "/projects/only"},
		})
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		if got := s.SelectedItem(); got == nil || got.Workspace == nil {
			t.Fatal("setup: workspace should be selected")
		}
		h.Handle(tea.KeyPressMsg{Code: tea.KeyPgUp})
		if got := s.SelectedItem(); got == nil || got.Kind != ItemNewSession {
			t.Fatalf("pgup jumps toward top: %#v", got)
		}
		h.Handle(tea.KeyPressMsg{Code: tea.KeyPgDown})
		if got := s.SelectedItem(); got == nil || got.Workspace == nil {
			t.Fatalf("pgdown toward workspace: %#v", got)
		}
	})

	t.Run("workspace_list_scroll_offset", func(t *testing.T) {
		s, h := launcherContractHost(t, 110, 16, manyWorkspaces(30))
		h.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
		if s.ListScrollOffset() == 0 {
			t.Fatal("end on long list should scroll workspace viewport")
		}
		before := s.ListScrollOffset()
		h.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
		if s.ListScrollOffset() >= before {
			t.Fatalf("home should reduce scroll offset: before=%d after=%d", before, s.ListScrollOffset())
		}
	})

	t.Run("enter_activates_exactly_once", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, nil)
		activations := 0
		for range 2 {
			res := h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			if res.Cmd == nil {
				t.Fatal("Enter should emit ActivateMsg cmd")
			}
			msg, ok := res.Cmd().(ActivateMsg)
			if !ok || msg.Screen != s || msg.Kind != ItemNewSession {
				t.Fatalf("activation=%#v", res.Cmd())
			}
			activations++
		}
		if activations != 2 {
			t.Fatalf("activation count=%d", activations)
		}
	})

	t.Run("esc_clears_filter_then_noop", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, []projectstore.Info{
			{ProjectName: "alpha", ProjectDir: "/projects/alpha"},
		})
		h.Handle(tea.KeyPressMsg{Code: '/', Text: "/"})
		h.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
		if s.FilterActive() {
			t.Fatal("first Esc should clear filter")
		}
		if got := s.SelectedItem(); got == nil || got.Workspace == nil || got.Workspace.Name != "alpha" {
			t.Fatalf("Esc after filter clear keeps prior workspace selection: %#v", got)
		}
		res := h.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
		if !res.Handled || s.FilterActive() {
			t.Fatal("second Esc is consumed noop; launcher stays open")
		}
	})

	t.Run("ctrl_c_never_navigates", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, []projectstore.Info{
			{ProjectName: "alpha", ProjectDir: "/projects/alpha"},
		})
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		before := s.SelectedItem()
		res := h.Handle(tea.KeyPressMsg{Text: "ctrl+c", Mod: tea.ModCtrl, Code: 'c'})
		if !res.Handled {
			t.Fatal("Ctrl+C should be consumed by launcher screen")
		}
		if got := s.SelectedItem(); got == nil || before == nil || got.Kind != before.Kind {
			t.Fatalf("Ctrl+C must not change selection: before=%#v after=%#v", before, got)
		}
	})

	t.Run("filter_keeps_fixed_action_rows", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, []projectstore.Info{
			{ProjectName: "alpha", ProjectDir: "/projects/alpha"},
			{ProjectName: "beta", ProjectDir: "/projects/beta"},
		})
		h.Handle(tea.KeyPressMsg{Code: '/', Text: "/"})
		h.Handle(tea.KeyPressMsg{Code: 'b', Text: "b"})
		if s.TotalItems() != 4 {
			t.Fatalf("filter must not remove fixed rows, items=%d", s.TotalItems())
		}
		if got := s.SelectedItem(); got == nil || got.Workspace == nil || got.Workspace.Name != "beta" {
			t.Fatalf("filtered selection=%#v", got)
		}
	})

	t.Run("d_is_not_a_destructive_shortcut", func(t *testing.T) {
		s, h := launcherContractHost(t, 100, 24, manyWorkspaces(2))
		h.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
		before := s.TotalItems()
		result := h.Handle(tea.KeyPressMsg{Code: 'd', Text: "d"})
		if result.Cmd != nil || s.TotalItems() != before {
			t.Fatal("launcher must never delete workspace history with D")
		}
	})
}

// A finger on a phone gets the cards edge to edge and no spacing rows: the
// list starts right under them and reaches the bottom. A mouse at the same
// width keeps the insets, gaps and key hints.
func TestLauncherPhoneTouchSpendsNoCellOnSpacing(t *testing.T) {
	for _, touch := range []bool{false, true} {
		s, h := launcherContractHost(t, 44, 40, manyWorkspaces(30))
		h.SetCoarsePointer(touch)
		h.Layout()
		card, _ := h.ScreenRect(NewSessionID)
		next, _ := h.ScreenRect(NewWorkspaceID)
		header, _ := h.ScreenRect(WorkspacesHeaderID)
		list, _ := h.ScreenRect(WorkspaceListID)
		hints, _ := h.ScreenRect(HintsID)
		if !touch {
			if card.X == 0 || next.Y == card.Y+card.H || hints.Empty() {
				t.Fatalf("mouse layout lost its spacing: card %+v next %+v hints %+v", card, next, hints)
			}
			continue
		}
		if card.X != 0 || card.W != 44 || next.X != 0 || next.W != 44 {
			t.Fatalf("phone cards do not span the screen: %+v %+v", card, next)
		}
		if next.Y != card.Y+card.H || header.Y != next.Y+next.H {
			t.Fatalf("blank rows between the phone cards: %+v %+v header %+v", card, next, header)
		}
		if !hints.Empty() || list.Y+list.H != 40 || list.X != 0 {
			t.Fatalf("phone list does not take the rest of the screen: list %+v hints %+v", list, hints)
		}
		if s.list.list.Scroll().Viewport() != list.H {
			t.Fatalf("list viewport %d, want %d", s.list.list.Scroll().Viewport(), list.H)
		}
	}
}
