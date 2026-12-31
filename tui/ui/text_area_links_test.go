package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

// linkParent is a container that consumes every action its children raise,
// as a screen with its own buttons does.
type linkParent struct {
	Base
	child Component
	seen  []string
}

func (p *linkParent) Children() []Component { return []Component{p.child} }
func (p *linkParent) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: cs.MaxH})
}
func (p *linkParent) Layout(ctx LayoutContext, r Rect) {
	p.SetBounds(r)
	p.child.Layout(ctx, Rect{W: r.W, H: r.H})
}
func (p *linkParent) Paint(*surface.CellBuffer, int, int, PaintContext) {}
func (p *linkParent) Handle(EventContext, Event) EventResult            { return EventResult{} }
func (p *linkParent) Semantics() Semantics                              { return Semantics{Role: RoleGroup} }
func (p *linkParent) HandleAction(_ EventContext, a Action) EventResult {
	p.seen = append(p.seen, a.ID)
	return EventResult{Handled: true}
}

func linkTextHost(text string, links bool) (*TextArea, *linkParent, *Host, *surface.CellBuffer) {
	tokens := NewTokenSet(theme.DefaultDark())
	area := NewTextArea("reader/text", tokens, true)
	area.SetReadOnly(true)
	area.SetLinks(links)
	area.SetValue(text)
	area.SetCursorFlat(0)
	parent := &linkParent{Base: NewBase("reader"), child: area}
	host := NewHost(theme.DefaultDark(), parent)
	host.Resize(60, 6)
	buf := surface.NewCellBuffer(60, 6)
	host.Paint(buf)
	return area, parent, host, buf
}

func paintedLink(buf *surface.CellBuffer, target string) (int, int, cell.Cell, bool) {
	for y := range buf.Height() {
		for x := range buf.Width() {
			if c := buf.Get(x, y); c.Link.Target() == target {
				return x, y, c, true
			}
		}
	}
	return 0, 0, cell.Cell{}, false
}

func clickAt(host *Host, x, y int) EventResult {
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	return host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
}

// A read-only prose reader shows web addresses and file references as links
// and opens them with the shell's link actions, through any container.
func TestReadOnlyProseLinksLookAndOpenLikeEveryOtherSurface(t *testing.T) {
	text := "Docs: https://example.test/guide.\nSee tui/ui/link.go:12 for details."
	_, parent, host, buf := linkTextHost(text, true)
	tokens := NewTokenSet(theme.DefaultDark())
	for _, link := range []struct{ target, id string }{
		{"https://example.test/guide", WebLinkActionID},
		{"tui/ui/link.go:12", FileLinkActionID},
	} {
		x, y, c, ok := paintedLink(buf, link.target)
		if !ok {
			t.Fatalf("%s is not painted as a link", link.target)
		}
		if !c.FG.Equal(tokens.Color(LinkRole)) || c.Attr&LinkAttr == 0 {
			t.Fatalf("%s does not look like a link: fg=%v attrs=%v", link.target, c.FG, c.Attr)
		}
		result := clickAt(host, x+1, y)
		if result.Action == nil || result.Action.ID != link.id || result.Action.Payload != link.target {
			t.Fatalf("click on %s ran %+v, want %s", link.target, result.Action, link.id)
		}
		buf = surface.NewCellBuffer(60, 6)
		host.Paint(buf)
	}
	if len(parent.seen) != 0 {
		t.Fatalf("a container consumed link actions: %v", parent.seen)
	}
	if c := buf.Get(0, 0); c.Link != nil {
		t.Fatal("prose before a link is linked")
	}
}

func TestProjectReaderKeepsFullTargetsAcrossShortenedLabels(t *testing.T) {
	const target = `C:\Work\src\file.go:4:2`
	const other = `C:\Work-old\file.go`
	area, _, host, _ := linkTextHost("", true)
	area.SetLinkedValue("See "+target+" and https://example.test/guide\n"+other, rendering.NewProjectPaths(`c:\work`))
	if strings.Contains(area.Value(), target) || !strings.Contains(area.Value(), `src\file.go:4:2`) || !strings.Contains(area.Value(), other) {
		t.Fatal(area.Value())
	}
	area.SetCursorFlat(0)
	host.MarkLayout()
	for _, want := range []string{target, "https://example.test/guide", other} {
		buf := surface.NewCellBuffer(60, 6)
		host.Paint(buf)
		x, y, _, ok := paintedLink(buf, want)
		if !ok {
			t.Fatalf("missing target %q", want)
		}
		if result := clickAt(host, x+1, y); result.Action == nil || result.Action.Payload != want {
			t.Fatalf("wrong target for %s: %+v", want, result.Action)
		}
	}
}

func TestProjectReaderWrapsIconWithClickablePath(t *testing.T) {
	const target = "/repo/src/long_filename.go"
	area, _, host, _ := linkTextHost("", true)
	th := theme.DefaultDark()
	th.Tree.Config.ShowIcons, th.Tree.Config.UseNerdFont = true, new(true)
	host.SetTheme(th)
	area.SetTokens(NewTokenSet(th))
	area.SetLinkedValue("Read this "+target, rendering.NewProjectPaths("/repo"))
	area.SetCursorFlat(0)
	host.Resize(12, 6)
	host.MarkLayout()
	buf := surface.NewCellBuffer(12, 6)
	host.Paint(buf)
	x, y, c, ok := paintedLink(buf, target)
	if !ok || y == 0 || c.Char != 's' || x < 2 || buf.Get(x-1-len(IconSpace("\ue627")), y).Char != '\ue627' {
		t.Fatalf("expected the icon and path together on a wrapped row, got %q at %d,%d", c.Char, x, y)
	}
	if result := clickAt(host, x, y); result.Action == nil || result.Action.Payload != target {
		t.Fatalf("wrapped path opened %+v", result.Action)
	}
}

// Dragging across a link selects its text; only a click opens it.
func TestDraggingOverALinkSelectsInsteadOfOpening(t *testing.T) {
	area, _, host, buf := linkTextHost("Docs: https://example.test/guide", true)
	x, y, _, ok := paintedLink(buf, "https://example.test/guide")
	if !ok {
		t.Fatal("no link painted")
	}
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: x + 6, Y: y, Button: tea.MouseLeft})
	result := host.Handle(tea.MouseReleaseMsg{X: x + 6, Y: y, Button: tea.MouseLeft})
	if result.Action != nil {
		t.Fatalf("a drag opened the link: %+v", result.Action)
	}
	if got, ok := area.TextSelection(); !ok || got != "https:" {
		t.Fatalf("selection = %q %t, want the dragged text", got, ok)
	}
}

// Code, paths and editable text are not prose: they show no links.
func TestTextWithoutLinksStaysPlain(t *testing.T) {
	for _, editable := range []bool{false, true} {
		t.Run(fmt.Sprint("editable=", editable), func(t *testing.T) {
			area, _, host, _ := linkTextHost("https://example.test/guide", !editable)
			if editable {
				area.SetReadOnly(false)
			} else {
				area.SetLinks(false)
			}
			buf := surface.NewCellBuffer(60, 6)
			host.MarkPaint()
			host.Paint(buf)
			if _, _, _, ok := paintedLink(buf, "https://example.test/guide"); ok {
				t.Fatal("text without links painted a link")
			}
			if result := clickAt(host, 3, 0); result.Action != nil {
				t.Fatalf("a click ran %+v", result.Action)
			}
		})
	}
}

// Links are found only for the lines that are painted or clicked, so a long
// output costs what is in view.
func TestLinkDetectionCoversOnlyLinesInView(t *testing.T) {
	text := strings.Repeat("build failed at tui/ui/link.go:12 see https://example.test\n", 5000)
	area, _, _, buf := linkTextHost(text, true)
	if _, _, _, ok := paintedLink(buf, "tui/ui/link.go:12"); !ok {
		t.Fatal("the first lines show no links")
	}
	if found := len(area.links.lines); found == 0 || found > 6 {
		t.Fatalf("found links for %d lines, want only the 6 in view", found)
	}
}
