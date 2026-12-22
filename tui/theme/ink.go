package theme

import (
	"fmt"
	"image/color"

	"crude/tui/cell"
)

// Ink is a color that a user or an agent draws and highlights with. It is
// made for white paper; a dark page changes it as it changes printed ink.
type Ink struct {
	Name  string
	Color color.RGBA
}

// Marks are the highlight colors of the inks. Paper takes a soft tint, so
// the words stay clear; black becomes gray, because it would hide them.
func Marks(darkPage bool) (out [InkCount]color.RGBA) {
	for i, ink := range Inks {
		c := ink.Color
		if i == 0 {
			c = color.RGBA{0x9a, 0xa0, 0xa8, 0xff}
		}
		if !darkPage {
			soft := func(v uint8) uint8 { return uint8((uint16(v) + 255) / 2) }
			c = color.RGBA{soft(c.R), soft(c.G), soft(c.B), 0xff}
		}
		out[i] = c
	}
	return out
}

// CellInk is an ink or a page color as a terminal cell color.
func CellInk(c color.RGBA) cell.Color { return cell.NewTrueColor(c.R, c.G, c.B) }

// Hex is the color as SVG writes it.
func (i Ink) Hex() string { return fmt.Sprintf("#%02x%02x%02x", i.Color.R, i.Color.G, i.Color.B) }

// InkCount is the number of inks.
const InkCount = 7

// Inks are the crayons of the drawing palette, in their order on screen.
// Saved drawings keep the number, so add new ones at the end.
var Inks = [InkCount]Ink{
	{"Black", color.RGBA{0x1f, 0x23, 0x28, 0xff}},
	{"Red", color.RGBA{0xd9, 0x2d, 0x3a, 0xff}},
	{"Orange", color.RGBA{0xf0, 0x7c, 0x1d, 0xff}},
	{"Yellow", color.RGBA{0xf4, 0xc4, 0x30, 0xff}},
	{"Green", color.RGBA{0x2b, 0xa8, 0x5a, 0xff}},
	{"Blue", color.RGBA{0x1f, 0x7a, 0xe0, 0xff}},
	{"Purple", color.RGBA{0x8e, 0x57, 0xd6, 0xff}},
}

// Ruler is the color of measuring lines over a page.
var Ruler = Ink{"Ruler", color.RGBA{0x1a, 0x73, 0xe8, 0xff}}

// Note and Pin are the papers of a text box and of a comment.
var (
	Note = Ink{"Note", color.RGBA{0xff, 0xf8, 0xc5, 0xff}}
	Pin  = Ink{"Pin", color.RGBA{0xff, 0xe8, 0xa3, 0xff}}
)
