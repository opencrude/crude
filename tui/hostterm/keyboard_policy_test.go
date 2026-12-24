package hostterm

import (
	"testing"

	"crude/internal/termstream"
)

// step is one message: the press before it (when press is set), the
// keyboard the focus needs after it, and whether it is a finger release or
// opened a popup for typing.
type step struct {
	press, inText bool
	mode          byte
	tapped        bool
	typing        bool
	want          byte
	send          bool
}

func runPolicy(t *testing.T, p *KeyboardPolicy, steps []step) {
	t.Helper()
	for i, s := range steps {
		if s.press {
			p.Press(s.inText)
		}
		got, send := p.Next(s.mode, s.tapped, s.typing)
		if send != s.send || send && got != s.want {
			t.Fatalf("step %d: request %d sent %v, want %d sent %v", i, got, send, s.want, s.send)
		}
	}
}

// A tap in text brings the keyboard up and a tap elsewhere puts it away.
// Navigation that focuses a field leaves it down.
func TestKeyboardPolicyFollowsTaps(t *testing.T) {
	var p KeyboardPolicy
	runPolicy(t, &p, []step{
		{press: true, inText: true, mode: termstream.KeyboardHidden},
		{mode: termstream.KeyboardText, tapped: true, want: termstream.KeyboardText, send: true},
		{press: true, mode: termstream.KeyboardText},
		{mode: termstream.KeyboardText, tapped: true, want: termstream.KeyboardHidden, send: true},
		// A tap on a list row that focuses a search field: no keyboard.
		{press: true, mode: termstream.KeyboardHidden},
		{mode: termstream.KeyboardText, tapped: true},
	})
}

// A menu row runs on the press. When it opens a popup for typing, such as
// Find, the keyboard comes up and the release of the same tap keeps it.
func TestKeyboardPolicyKeepsTypingPopupThroughItsRelease(t *testing.T) {
	var p KeyboardPolicy
	runPolicy(t, &p, []step{
		{press: true, mode: termstream.KeyboardText, typing: true, want: termstream.KeyboardText, send: true},
		{mode: termstream.KeyboardText, tapped: true, want: termstream.KeyboardText, send: true},
		// The next tap outside the field puts it away.
		{press: true, mode: termstream.KeyboardText},
		{mode: termstream.KeyboardText, tapped: true, want: termstream.KeyboardHidden, send: true},
	})
}
