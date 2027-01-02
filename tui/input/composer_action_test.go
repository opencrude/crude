package input

import (
	"testing"

	"crude/tui/rendering"
	"crude/tui/theme"
)

func TestComposerActionFitsItsLabelWithEvenPadding(t *testing.T) {
	for _, icons := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &icons
		m := NewModel(th)
		m.SetInlineSend(true)
		for _, width := range []int{24, 80, 150} {
			m.LayoutShell(width, 2)
			label, _ := SendControl(m.tokens, "")
			b := m.ComposerActionBounds(width, 2)
			if b.W != rendering.VisibleWidth(label)+2 || b.X+b.W != width-1 || m.TextBounds().X+m.TextBounds().W > b.X {
				t.Fatalf("%q action %v alongside %v at %d", label, b, m.TextBounds(), width)
			}
		}
	}
}
