package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shelltree"
)

// TestTreeFilterTypingContractViewmodel verifies each key reaches the
// focused control once, including the handoff between search and results.
func TestTreeFilterTypingContractViewmodel(t *testing.T) {
	app, model, _ := setupTreeRoutingApp(t)
	app.FocusStack.Clear()
	app.FocusStack.Push(FocusTree)

	type step struct {
		key    tea.KeyPressMsg
		want   string
		active bool
	}
	steps := []step{
		{key: tea.KeyPressMsg{Code: '/', Text: "/"}, active: true},
		{key: tea.KeyPressMsg{Code: 'm', Text: "m"}, want: "m", active: true},
		{key: tea.KeyPressMsg{Code: 'a', Text: "a"}, want: "ma", active: true},
		{key: tea.KeyPressMsg{Code: 'i', Text: "i"}, want: "mai", active: true},
		{key: tea.KeyPressMsg{Code: tea.KeyBackspace}, want: "ma", active: true},
	}

	for i, st := range steps {
		app.dispatchKeyPress(st.key)
		if model.FilterActive() != st.active {
			t.Fatalf("step %d FilterActive=%v want %v", i, model.FilterActive(), st.active)
		}
		if got := model.Filter(); got != st.want {
			t.Fatalf("step %d filter=%q want %q", i, got, st.want)
		}
	}

	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyDown})
	if app.rootHost.Focused() != shelltree.TreeID || model.SelectedNode().Name != "main.go" {
		t.Fatal("Down did not focus the first match")
	}
	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyUp})
	if app.rootHost.Focused() != shelltree.FilterID || model.Filter() != "ma" {
		t.Fatal("Up did not return to the search field with its query")
	}

	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if model.Filter() != "" || model.FilterActive() {
		t.Fatal("first Esc should clear filter")
	}
	if app.FocusStack.Top() != FocusTree {
		t.Fatal("first Esc should keep tree focus")
	}

	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.FocusStack.Top() == FocusTree {
		t.Fatal("second Esc should defocus tree")
	}
}
