package tea

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestSizingNeedsBothProbeResults(t *testing.T) {
	defer ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
	for _, reply := range [][]int{{0, 2, 4}, {0, 0, 0}, {0, 2, 2}, {0, 0, 2}, {0, 2}, {0, 2, 4, 4}} {
		p := &Program{renderer: nilRenderer{}, widthProbe: &terminalWidthProbe{row: 12, clusters: []string{"x"}, measurements: map[string]int{}}}
		for _, x := range reply {
			p.handleTerminalWidthProbeMessage(CursorPositionMsg{Y: 10, X: x})
		}
		p.handleTerminalWidthProbeMessage(CursorPositionMsg{Y: 11, X: 1})
		msg, _ := p.handleTerminalWidthProbeMessage(CursorPositionMsg{Y: 11, X: widthProbeFence})
		if got, want := msg.(TerminalWidthProfileMsg).TextSizing, len(reply) == 3 && reply[1] == 2 && reply[2] == 4; got != want {
			t.Errorf("%v: %v", reply, got)
		}
	}
}

func TestSizedTextSurvivesOnlyCompleteFootprints(t *testing.T) {
	var wire bytes.Buffer
	r := newCursedRenderer(&wire, []string{"TERM=xterm"}, 20, 6)
	r.setColorProfile(colorprofile.TrueColor)
	src := uv.NewScreenBuffer(20, 6)
	fill := uv.EmptyCell
	fill.Style.TextSize = 255
	for y := 1; y <= 2; y++ {
		for x := 3; x <= 4; x++ {
			src.SetCell(x, y, &fill)
		}
	}
	g := uv.Cell{Width: 1, Content: "H", Style: uv.Style{Bg: uv.RGBColor(40, 20, 10), TextSize: 13}}
	src.SetCell(3, 1, &g)
	v := NewViewFromSurface(src)
	v.AltScreen = true
	flush := func() string {
		wire.Reset()
		r.render(v)
		if err := r.flush(false); err != nil {
			t.Fatal(err)
		}
		return wire.String()
	}
	const osc = "\x1b]66;"
	if strings.Contains(flush(), osc) {
		t.Fatal("unconfirmed terminal received sizing")
	}
	v.TextSizing = true
	if out := flush(); !strings.Contains(out, osc+"s=2:w=1:v=2:h=2:d=15:n=13;H\a") {
		t.Fatalf("missing size: %q", out)
	}
	if out := flush(); strings.Contains(out, osc) {
		t.Fatalf("unchanged heading resubmitted: %q", out)
	}
	src.SetCell(4, 2, &uv.Cell{Width: 1, Content: "!"})
	if out := flush(); strings.Contains(out, osc) || !strings.Contains(out, "!") || !strings.Contains(out, ansi.EraseCharacter(2)) {
		t.Fatalf("overlay lost: %q", out)
	}
	src.SetCell(4, 2, &fill)
	if !strings.Contains(flush(), osc) {
		t.Fatal("uncovering the lower row did not restore the heading")
	}
	r.resize(20, 6)
	if !strings.Contains(flush(), osc) {
		t.Fatal("same-size repaint lost the heading")
	}
	v.TextSizing = false
	if out := flush(); strings.Contains(out, osc) || !strings.Contains(out, ansi.EraseCharacter(2)) {
		t.Fatalf("retiring OSC failed: %q", out)
	}
	if uv.ConvertStyle(fill.Style, colorprofile.TrueColor) != (uv.Style{}) {
		t.Fatal("sizing metadata leaked to the color pen")
	}
	for _, bad := range []string{"\a", "\x1b\\", "\xc2\x9c", strings.Repeat("x", 4097)} {
		g.Content = bad
		if completeScaledGlyph(src.Lines[1], src.Lines[2], 3, g) {
			t.Fatal("unsafe text accepted")
		}
	}
}
