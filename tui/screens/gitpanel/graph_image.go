package gitpanel

import (
	"context"
	"errors"
	"image"
	"image/color"
	"math"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

const graphMaxLanes = 12

var graphPalette = [...]ui.SemanticColor{ui.ColorAccent2, ui.ColorAccent, ui.ColorSuccess, ui.ColorWarning, ui.ColorDiffHunk}

// GraphRow describes a transparent, one-row tile. Identical runs of history
// reuse the same resource across commits, scroll positions and hover states.
type GraphRow struct {
	Graphics     ui.ImageGraphics
	Paths        string
	First        int
	Inks         [len(graphPalette)]cell.Color
	Dot          cell.Color
	Head, Hollow bool
}

func (r GraphRow) ink(i int) cell.Color { return r.Inks[(i+r.First)%len(r.Inks)] }

// A horizontal run belongs to the branch that leaves or rejoins the node,
// not to the unrelated vertical lanes it crosses.
func (r GraphRow) branchInk(i int) cell.Color {
	step := 1
	if r.Paths[i]&graphRight == 0 {
		step = -1
	}
	for j := i; j >= 0 && j < len(r.Paths); j += step {
		b := r.Paths[j]
		if b&graphDot == 0 && (b&(graphUp|graphDown) == graphUp || b&(graphUp|graphDown) == graphDown) {
			return r.ink(j)
		}
	}
	return r.ink(i)
}

// A bit for each port: up, down, left, right. Both renderers use these
// exact edges, including through-lanes and octopus merges.
var graphGlyphs = [16]string{" ", "╵", "╷", "│", "╴", "╯", "╮", "┤", "╶", "╰", "╭", "├", "─", "┴", "┬", "┼"}

func (r GraphRow) paintText(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	put := func(x int, s, plain string, ink cell.Color) {
		if rendering.VisibleWidth(s) != 1 {
			s = plain
		}
		buf.WriteString(x, y, s, ink, bg, 0)
	}
	for i := range len(r.Paths) {
		bits := r.Paths[i]
		ink := r.ink(i)
		if bits&graphDot != 0 {
			dot := "●"
			if r.Hollow {
				dot = "○"
			} else if r.Head {
				dot = "◉"
			}
			if bits&(graphUp|graphDown) != 0 {
				// Keep the vertical lane continuous through the node.
				put(x+2*i, graphGlyphs[(bits&^graphDot)|graphRight], "|", ink)
				put(x+2*i+1, dot, "*", r.Dot)
				continue
			} else {
				put(x+2*i, dot, "*", r.Dot)
			}
		} else if bits != 0 {
			plain := "+"
			switch bits {
			case graphUp | graphDown:
				plain = "|"
			case graphLeft | graphRight:
				plain = "-"
				ink = r.branchInk(i)
			}
			put(x+2*i, graphGlyphs[bits], plain, ink)
		}
		if bits&graphRight != 0 {
			if i+1 == len(r.Paths) {
				put(x+2*i+1, "›", ">", ink)
			} else {
				put(x+2*i+1, "─", "-", r.branchInk(i))
			}
		}
	}
}

// Draw rasterizes the visible lanes off the UI goroutine. Curves meet the
// next tile on the lane center. A hollow node denotes incoming work and a
// double circle marks HEAD. A transparent gap separates nodes from edges.
func (r GraphRow) Draw(ctx context.Context) (*image.NRGBA, error) {
	cw, h := r.Graphics.CellWidth, r.Graphics.CellHeight
	if cw < 4 || h < 8 || cw > 128 || h > 128 || len(r.Paths) == 0 || len(r.Paths) > graphMaxLanes || r.First < 0 {
		return nil, errors.New("unsupported Git graph dimensions")
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, 2*cw*len(r.Paths), h))
	unit := min(float64(cw), float64(h)/2)
	stroke := max(.8, unit*.095)
	radius := unit * .39
	dot := rendering.CellPixelColor(r.Dot)
	for i := range len(r.Paths) {
		b := r.Paths[i]
		if b == 0 {
			continue
		}
		ink := rendering.CellPixelColor(r.ink(i))
		horizontalInk := ink
		if b&(graphLeft|graphRight) != 0 {
			horizontalInk = rendering.CellPixelColor(r.branchInk(i))
		}
		for y := range h {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			dy := float64(y) + .5 - float64(h)/2
			for x := range 2 * cw {
				dx := float64(x) + .5 - float64(cw)
				vertical := b&graphUp != 0 && dy < 0 || b&graphDown != 0 && dy >= 0
				horizontal := b&graphLeft != 0 && dx < 0 || b&graphRight != 0 && dx >= 0
				d := math.Inf(1)
				c := ink
				switch b {
				case graphLeft | graphUp, graphLeft | graphDown, graphRight | graphUp, graphRight | graphDown:
					// A quarter circle with tangent straight segments.
					u, v := dx, dy
					if b&graphLeft != 0 {
						u = -u
					}
					if b&graphUp != 0 {
						v = -v
					}
					bend := unit * .72
					if u >= bend {
						d = math.Abs(v)
					} else if v >= bend {
						d = math.Abs(u)
					} else {
						d = math.Abs(math.Hypot(u-bend, v-bend) - bend)
					}
				default:
					// A crossing without a node must not look like a join.
					crossing := b == graphLeft|graphRight|graphUp|graphDown
					if horizontal && (!crossing || math.Abs(dx) > 2.5*stroke) {
						d = math.Abs(dy)
						c = horizontalInk
					}
					if vertical && math.Abs(dx) < d {
						c = ink
						d = math.Abs(dx)
					}
				}
				d -= stroke
				if b&graphDot != 0 {
					dist := math.Hypot(dx, dy)
					if dist < radius*1.35+stroke+0.5 {
						c = dot
						d = dist - radius
						if r.Hollow {
							d = math.Abs(d+stroke) - stroke
						}
						if r.Head {
							d = min(dist-radius*.54, math.Abs(dist-radius*1.35)-stroke*.72)
						}
					}
				}
				if d < .5 {
					canvas.SetNRGBA(i*2*cw+x, y, color.NRGBA{R: c.R, G: c.G, B: c.B, A: uint8(255*min(1, .5-d) + .5)})
				}
			}
		}
	}
	return canvas, nil
}
