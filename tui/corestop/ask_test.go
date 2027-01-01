package corestop

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
)

// Only a choice of the person gives yes: Enter alone, Esc and Ctrl+C do not.
// The word yes still works.
func TestAskNeedsAChoice(t *testing.T) {
	letter := func(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Text: string(r)} }
	enter, esc := tea.KeyPressMsg{Code: tea.KeyEnter}, tea.KeyPressMsg{Code: tea.KeyEsc}
	right := tea.KeyPressMsg{Code: tea.KeyRight}
	for name, c := range map[string]struct {
		keys []tea.KeyPressMsg
		yes  bool
	}{
		"Enter alone":      {[]tea.KeyPressMsg{enter}, false},
		"the other choice": {[]tea.KeyPressMsg{right, enter}, true},
		"back again":       {[]tea.KeyPressMsg{right, right, enter}, false},
		"the word yes":     {[]tea.KeyPressMsg{letter('y'), letter('e'), letter('s'), enter}, true},
		"the word no":      {[]tea.KeyPressMsg{letter('y'), letter('n'), letter('o'), enter}, false},
		"Esc":              {[]tea.KeyPressMsg{right, esc}, false},
		"Ctrl+C":           {[]tea.KeyPressMsg{right, {Code: 'c', Mod: tea.ModCtrl}}, false},
		"no answer":        {[]tea.KeyPressMsg{right}, false},
	} {
		m := newAsking(nil, Question{Title: "Start with all rights?", Why: "This is dangerous.", No: "Cancel", Yes: "Start anyway"})
		for _, key := range c.keys {
			m.Update(key)
		}
		if got := m.yes && m.ended; got != c.yes {
			t.Errorf("%s gives %v", name, got)
		}
	}
}

func TestAskShowsTheWholeQuestion(t *testing.T) {
	for _, width := range []int{30, 120} {
		m := newAsking(nil, Question{Title: "Crude will run with administrator or root rights", Why: "All agents and terminals can change system files.", No: "Cancel", Yes: "Start anyway"})
		m.Update(tea.WindowSizeMsg{Width: width, Height: 20})
		text := strings.Join(strings.Fields(rendering.StripAnsi(m.render())), " ")
		for _, want := range []string{"administrator or root rights", "change system files.", "Cancel Start"} {
			if !strings.Contains(text, want) {
				t.Errorf("%d columns: no %q in %q", width, want, text)
			}
		}
	}
}
