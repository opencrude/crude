package rendering

import (
	"fmt"
	"image"
	"image/color"

	"github.com/charmbracelet/x/ansi/kitty"

	"crude/tui/cell"
)

// ImagePixelToCell composites source image data over the semantic surface fill.
// Source pixels are content, not UI chrome: keep their RGB/alpha conversion in
// the rendering boundary rather than constructing raw colors in a component.
func ImagePixelToCell(pixel color.Color, background cell.Color) cell.Color {
	if pixel == nil {
		return background
	}
	c := color.NRGBAModel.Convert(pixel).(color.NRGBA)
	return background.Blend(cell.NewTrueColor(c.R, c.G, c.B), float32(c.A)/255)
}

// AverageImageCell composites the average of a source pixel region over a cell.
func AverageImageCell(src image.Image, region image.Rectangle, background cell.Color) cell.Color {
	var r, g, b, a, n uint64
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			pr, pg, pb, pa := src.At(x, y).RGBA()
			r, g, b, a, n = r+uint64(pr), g+uint64(pg), b+uint64(pb), a+uint64(pa), n+1
		}
	}
	if a == 0 {
		return background
	}
	// RGBA supplies premultiplied samples. Undo premultiplication after
	// averaging so source transparency contributes to the final coverage.
	alpha := float32(a) / float32(n) / 0xffff
	ink := cell.NewTrueColor(uint8(r*0xff/a), uint8(g*0xff/a), uint8(b*0xff/a))
	return background.Blend(ink, alpha)
}

// AverageRGBACell composites the average of a region of an RGBA image over
// a cell, reading the pixels directly: a view that paints thousands of cells
// a frame from drawn pixels allocates nothing. Pixels outside the image count
// as the background.
func AverageRGBACell(src *image.RGBA, region image.Rectangle, background cell.Color) cell.Color {
	area := region.Dx() * region.Dy()
	region = region.Intersect(src.Rect)
	if area <= 0 || region.Empty() {
		return background
	}
	var r, g, b, a uint64
	for y := region.Min.Y; y < region.Max.Y; y++ {
		row := src.Pix[src.PixOffset(region.Min.X, y):][:region.Dx()*4]
		for x := 0; x < len(row); x += 4 {
			// RGBA pixels are premultiplied.
			r, g, b, a = r+uint64(row[x]), g+uint64(row[x+1]), b+uint64(row[x+2]), a+uint64(row[x+3])
		}
	}
	if a == 0 {
		return background
	}
	ink := cell.NewTrueColor(uint8(r*0xff/a), uint8(g*0xff/a), uint8(b*0xff/a))
	return background.Blend(ink, float32(a)/float32(area)/0xff)
}

// ImagePlaceholderColor encodes protocol identity, not a theme color. It must remain
// exact RGB all the way to the output terminal's placeholder decoder.
func ImagePlaceholderColor(id uint32) cell.Color {
	return cell.NewTrueColor(uint8(id>>16), uint8(id>>8), uint8(id))
}

// ImagePlaceholder identifies one cell of a Kitty or Sixel placement.
func ImagePlaceholder(id uint32, row, col int) string {
	return string([]rune{kitty.Placeholder, kitty.Diacritic(row), kitty.Diacritic(col), kitty.Diacritic(int(id >> 24))})
}

// ThemeColorToHex returns "#rrggbb" for a theme color, or "" if nil/transparent.
func ThemeColorToHex(c color.Color) string {
	if c == nil {
		return ""
	}
	r, g, b, a := c.RGBA()
	if a == 0 {
		return ""
	}
	return fmt.Sprintf("#%02x%02x%02x",
		uint8(float32(r)/float32(a)*255),
		uint8(float32(g)/float32(a)*255),
		uint8(float32(b)/float32(a)*255),
	)
}

// ThemeColorToCell converts a theme color (color.Color) to cell.Color.
// This handles the color.Color interface used by the theme system's
// Colors struct fields (Bg, Fg, Accent, etc.).
//
// If the input is nil or fully transparent (alpha == 0), returns cell.NoColor.
// Otherwise, converts the pre-multiplied RGBA values to non-pre-multiplied
// uint8 RGB and returns a TrueColor cell.Color.
func ThemeColorToCell(c color.Color) cell.Color {
	if c == nil {
		return cell.NoColor
	}
	r, g, b, a := c.RGBA()
	if a == 0 {
		return cell.NoColor
	}
	return cell.NewTrueColor(
		uint8(float32(r)/float32(a)*255),
		uint8(float32(g)/float32(a)*255),
		uint8(float32(b)/float32(a)*255),
	)
}

// LipglossColorToCell converts a lipgloss color string to cell.Color.
// Lipgloss colors are strings in one of two formats:
//
// - Hex: "#RRGGBB" (7 characters) → TrueColor
// - Palette index: "0"-"255" → PaletteColor
//
// Returns cell.NoColor for empty or unrecognizable strings.
func LipglossColorToCell(s string) cell.Color {
	if s == "" {
		return cell.NoColor
	}
	if len(s) == 7 && s[0] == '#' {
		r := hexToUint8(s[1:3])
		g := hexToUint8(s[3:5])
		b := hexToUint8(s[5:7])
		return cell.NewTrueColor(r, g, b)
	}
	// Try as palette index
	n := 0
	valid := true
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			n = n*10 + int(s[i]-'0')
		} else {
			valid = false
			break
		}
	}
	if valid && n >= 0 && n <= 255 {
		return cell.NewPaletteColor(uint8(n))
	}
	return cell.NoColor
}

// hexToUint8 parses a two-character hexadecimal string as a uint8.
// Returns 0 for invalid input.
func hexToUint8(s string) uint8 {
	var result uint8
	for i := 0; i < len(s) && i < 2; i++ {
		result <<= 4
		switch {
		case s[i] >= '0' && s[i] <= '9':
			result |= uint8(s[i] - '0')
		case s[i] >= 'a' && s[i] <= 'f':
			result |= uint8(s[i]-'a') + 10
		case s[i] >= 'A' && s[i] <= 'F':
			result |= uint8(s[i]-'A') + 10
		}
	}
	return result
}

// CellPixelColor returns the opaque pixel value of a theme cell color, for
// screens that draw their own images. A palette color resolves to RGB; the
// terminal default color has no known RGB, so it takes a dark neutral.
func CellPixelColor(c cell.Color) color.RGBA {
	if c.Type != cell.ColorTrueColor {
		if c.IsDefault() {
			return color.RGBA{R: 24, G: 24, B: 28, A: 255}
		}
		// Blending a color with itself resolves a palette index to RGB.
		c = c.Blend(c, .5)
	}
	return color.RGBA{R: c.R, G: c.G, B: c.B, A: 255}
}
