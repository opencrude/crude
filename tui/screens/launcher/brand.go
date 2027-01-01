package launcher

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

const (
	brandWidth = ui.BannerWidth
	brandRows  = ui.BannerHeight
	brandGap   = 3 // between the picture and the name
)

// brand is the mark of Crude: its icon where the terminal shows pictures, and
// its name.
type brand struct {
	ui.Base
	owner     *Screen
	picture   *ui.Picture
	room      int // columns of a picture that a worker still draws
	placement tea.ImagePlacement
}

// SetBrand gives the page the icon in the size of the name. While a worker still
// draws it, the picture is nil and the page keeps room columns for it, so the
// name does not move when it comes. It reports a change.
func (s *Screen) SetBrand(picture *ui.Picture, room int) bool {
	b := s.home.brand
	changed := b.picture != picture || b.room != room
	b.picture, b.room = picture, room
	return changed
}

// BrandShown reports that the page has a place for the icon of BrandRows rows.
func (s *Screen) BrandShown() bool { return !s.phone && !s.home.brand.Bounds().Empty() }

// BrandRows is the height of the icon.
const BrandRows = brandRows

func (b *brand) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if b.placement.Image != nil {
		out = append(out, b.placement)
	}
	return out
}

func (b *brand) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b.placement = tea.ImagePlacement{}
	r, t := b.Bounds(), b.owner.tokens
	if r.H < brandRows {
		return
	}
	bg := t.Color(ui.ColorBg)
	width, icon := brandWidth, b.picture
	if ctx.Images.Native(icon) && icon.Rows <= r.H && width+icon.Cols+brandGap <= r.W {
		width += icon.Cols + brandGap
	} else {
		icon = nil
	}
	room := 0
	if b.picture == nil && b.room > 0 && width+b.room+brandGap <= r.W {
		room = b.room + brandGap
		width += room
	}
	x, y := ox+r.X+max(0, (r.W-width)/2), oy+r.Y
	if icon != nil {
		for row := range icon.Rows {
			icon.PaintRow(buf, x, y+row, row, icon.Cols, true, bg)
		}
		b.placement = ctx.Images.Placement(icon)
		x += icon.Cols + brandGap
	}
	x += room
	ui.PaintBanner(buf, x, y, brandWidth, t, bg)
}

func (b *brand) Semantics() ui.Semantics { return ui.Semantics{Role: ui.RoleLabel, Label: "Crude"} }
