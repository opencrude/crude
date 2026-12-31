package remotes

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
	"crude/tui/ui"
)

// A person pastes a link over an old one of the same length, or types an address:
// only the paste of a whole link starts the pairing by itself.
func TestOnlyAPastedPairingLinkGoesOn(t *testing.T) {
	const first = "https://laptop.example.net:7440/#pair=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const second = "https://laptop.example.net:7440/#pair=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	a := NewAddConnection(nil, "add")
	enter := func(before, after string) bool {
		a.link = after
		return a.goOn(before)
	}
	if !enter("", first) {
		t.Fatal("a pasted link waits for Enter")
	}
	if !enter(first, second) {
		t.Fatal("a link pasted over another one of the same length waits for Enter")
	}
	for at := 1; at <= len(first); at++ {
		if enter(first[:at-1], first[:at]) {
			t.Fatalf("typing went on by itself at %q", first[:at])
		}
	}
	if enter("", "https://laptop.example.net") {
		t.Fatal("an address without a pairing part went on by itself")
	}
	a.SetPhase(AddConnecting, "", false)
	if enter("", first) {
		t.Fatal("a paste started a second pairing")
	}
}

// The steps say where the person is, also where their names do not fit.
func TestGuideNamesTheCurrentStepInANarrowWindow(t *testing.T) {
	a := NewAddConnection(nil, "add")
	names, at := a.Steps()
	if at != 0 || len(names) != 3 {
		t.Fatalf("steps %v at %d", names, at)
	}
	a.ShowDone("laptop")
	if _, at = a.Steps(); at != 2 {
		t.Fatalf("a paired computer is step %d", at)
	}
	if scene, ok := a.Scene(); !ok || scene.State != SceneJoined || scene.Name != "laptop" {
		t.Fatalf("the picture shows %+v", scene)
	}
	if a.EnterFocus(false) != a.actions.ID() {
		t.Fatal("the keyboard does not start at Open a folder")
	}
	var _ ui.Component = NewGuide("guide", a, a.tokens)
}

// The paste goes through the window as a person makes it, and starts one pairing.
func TestAPasteInTheWindowStartsThePairing(t *testing.T) {
	a := NewAddConnection(nil, "add")
	h := ui.NewHost(theme.DefaultDark(), NewGuide("guide", a, a.tokens))
	h.Resize(GuideWidth, GuideHeight)
	h.Layout()
	if !h.Focus(a.EnterFocus(false)) {
		t.Fatal("the field does not take the keyboard")
	}
	result := h.Handle(tea.PasteMsg{Content: "https://laptop.example.net:7440/#pair=" + strings.Repeat("a", 32)})
	if result.Cmd == nil {
		t.Fatalf("the paste of a whole link does nothing: link %q, result %+v", a.link, result)
	}
	if msg, ok := result.Cmd().(AddMsg); !ok || msg.Action != ActionPair || msg.Target != a {
		t.Fatalf("the paste sends %#v", msg)
	}
}
