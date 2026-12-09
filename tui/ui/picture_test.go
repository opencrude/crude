package ui

import (
	"image"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

// twoTone is cols × rows cells of pixels: red in the top half of each cell,
// blue in the bottom half.
func twoTone(cols, rows int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, cols*4, rows*8))
	for y := range rows * 8 {
		for x := range cols * 4 {
			c := color.NRGBA{R: 255, A: 255}
			if y%8 >= 4 {
				c = color.NRGBA{B: 255, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// Without terminal graphics a picture paints each cell as its top and bottom
// half colors.
func TestPicturePaintsHalfCellColors(t *testing.T) {
	picture := NewPicture(3, 2, twoTone(3, 2), nil)
	bg := cell.NewTrueColor(10, 10, 10)
	buf := surface.NewCellBuffer(5, 2)
	for row := range 2 {
		picture.PaintRow(buf, 1, row, row, 3, false, bg)
	}
	for y := range 2 {
		for x := 1; x <= 3; x++ {
			c := buf.Get(x, y)
			if c.Char != '▀' || !c.FG.Equal(cell.NewTrueColor(255, 0, 0)) || !c.BG.Equal(cell.NewTrueColor(0, 0, 255)) {
				t.Fatalf("cell %d,%d = %q fg=%v bg=%v, want red over blue", x, y, c.Char, c.FG, c.BG)
			}
		}
	}
	if c := buf.Get(0, 0); c.Char == '▀' {
		t.Fatal("the picture painted outside its columns")
	}
}

// When the terminal draws images, a picture paints the placeholders that the
// terminal replaces with it, and publishes one placement.
func TestNativePicturePaintsPlaceholdersAndPlacement(t *testing.T) {
	resource := tea.NewTerminalImage([]byte("png"), twoTone(2, 1))
	picture := NewPicture(2, 1, twoTone(2, 1), resource)
	graphics := ImageGraphics{Protocol: tea.ImageKitty, CellWidth: 9, CellHeight: 18}
	if !graphics.Native(picture) {
		t.Fatal("a Kitty terminal does not draw the picture")
	}
	buf := surface.NewCellBuffer(2, 1)
	picture.PaintRow(buf, 0, 0, 0, 2, true, cell.NoColor)
	for x := range 2 {
		c := buf.Get(x, 0)
		if !strings.ContainsRune(c.Content, kitty.Placeholder) || !c.FG.Equal(rendering.ImagePlaceholderColor(resource.ID())) {
			t.Fatalf("cell %d is %q, want a placeholder in the image's color", x, c.Content)
		}
	}
	placement := graphics.Placement(picture)
	if placement.Image != resource || placement.Columns != 2 || placement.Rows != 1 || placement.Protocol != tea.ImageKitty {
		t.Fatalf("placement = %+v", placement)
	}
	for _, other := range []ImageGraphics{{}, {Protocol: tea.ImageKitty}} {
		if other.Native(picture) {
			t.Fatalf("graphics %+v draw a picture without a protocol or a cell size", other)
		}
	}
	if (ImageGraphics{Protocol: tea.ImageKitty, CellWidth: 9, CellHeight: 18}).Native(NewPicture(2, 1, nil, nil)) {
		t.Fatal("a picture without a terminal image is drawn natively")
	}
}

type placerLeaf struct {
	Base
	placement tea.ImagePlacement
}

func (p *placerLeaf) Measure(_ LayoutContext, cs Constraints) Size      { return cs.ClampSize(Size{}) }
func (p *placerLeaf) Layout(_ LayoutContext, r Rect)                    { p.SetBounds(r) }
func (p *placerLeaf) Paint(*surface.CellBuffer, int, int, PaintContext) {}
func (p *placerLeaf) Handle(EventContext, Event) EventResult            { return EventResult{} }
func (p *placerLeaf) Semantics() Semantics                              { return Semantics{} }
func (p *placerLeaf) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	return append(out, p.placement)
}

// The shell collects placements from every mounted component that paints
// placeholders, however deep.
func TestAppendImagePlacementsWalksTheMountedTree(t *testing.T) {
	first := tea.NewTerminalImage([]byte("a"), twoTone(1, 1))
	second := tea.NewTerminalImage([]byte("b"), twoTone(1, 1))
	tree := &linkParent{Base: NewBase("outer"), child: &linkParent{Base: NewBase("inner"),
		child: &placerLeaf{Base: NewBase("leaf"), placement: tea.ImagePlacement{Image: second}}}}
	root := NewHost(theme.DefaultDark(), &placerLeaf{Base: NewBase("root"), placement: tea.ImagePlacement{Image: first}})
	nested := NewHost(theme.DefaultDark(), tree)
	for _, h := range []*Host{root, nested} {
		h.Resize(2, 2)
		h.Layout()
	}
	out := nested.AppendImagePlacements(root.AppendImagePlacements(nil))
	if len(out) != 2 || out[0].Image != first || out[1].Image != second {
		t.Fatalf("placements = %+v", out)
	}
}
