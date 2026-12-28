package markdownlive

import (
	"strings"

	"crude/text/mdsyntax"
	"crude/tui/cell"
	"crude/tui/ui"
)

// maxImageRows bounds the height of an image in rows.
const maxImageRows = 32

// placedPicture is a picture with the source offset of its image.
type placedPicture struct {
	pic        *ui.Picture
	link       string
	start, end int
	loading    bool
}

// paragraphPictures returns the pictures of a paragraph that holds only
// images, or nil when it holds text or an image cannot be shown yet.
func (c *layoutCtx) paragraphPictures(n *mdsyntax.Node, room int) []placedPicture {
	var images []*mdsyntax.Node
	for _, ch := range n.Children {
		switch ch.Kind {
		case mdsyntax.Image:
			images = append(images, ch)
		case mdsyntax.SoftBreak, mdsyntax.HardBreak:
		case mdsyntax.Text:
			if strings.TrimSpace(ch.Literal) != "" {
				return nil
			}
		default:
			return nil
		}
	}
	if len(images) == 0 {
		return nil
	}
	rows := min(maxImageRows, max(4, c.height*2/3))
	var out []placedPicture
	for _, img := range images {
		if img.Link == nil || img.Link.Destination == "" {
			return nil
		}
		got := c.picture(c.at(pictureRequest{kind: kindImage, source: img.Link.Destination, maxCols: max(4, room), maxRows: rows}, img))
		if got.waiting() {
			got.picture = waitingPicture(kindImage, img.Link.Destination, room, rows)
		}
		if got.picture == nil {
			return nil
		}
		out = append(out, placedPicture{pic: got.picture, link: img.Link.Destination, start: img.Start, end: img.End, loading: got.waiting()})
	}
	return out
}

// pictureLine lays out pictures side by side, on as many lines as the
// width needs. The first row of each picture is a caret stop at its image.
func (c *layoutCtx) pictureLine(pics []placedPicture, first, cont []vcell, out *[]row) {
	room := c.width - cellsWidth(cont)
	for len(pics) > 0 {
		n, w := 0, 0
		for n < len(pics) {
			add := pics[n].pic.Cols
			if n > 0 {
				add++
			}
			if n > 0 && w+add > room {
				break
			}
			w += add
			n++
		}
		group := pics[:n]
		pics = pics[n:]
		height := 0
		for _, p := range group {
			height = max(height, p.pic.Rows)
		}
		for k := range height {
			prefix := cont
			if k == 0 {
				prefix = first
			}
			r := row{cells: append([]vcell(nil), prefix...), end: -1}
			if k > 0 {
				r.cells = blankBullets(r.cells, cont)
			}
			for i, p := range group {
				if i > 0 {
					r.cells = pad(r.cells, 1, cell.NoColor)
				}
				if k >= p.pic.Rows {
					r.cells = pad(r.cells, p.pic.Cols, cell.NoColor)
					continue
				}
				pc := vcell{width: uint8(min(p.pic.Cols, 255)), pic: p.pic, picRow: int16(k), loading: p.loading, src: -1, end: -1}
				if !p.loading {
					pc.link, pc.image = p.link, true
				}
				if p.start >= 0 && c.reader == nil && !p.loading {
					// Hit the whole image on any row, but keep one caret stop.
					pc.src, pc.end = int32(c.rel(p.start)), int32(c.rel(p.end))
					pc.offBaseline = k != 0
				} else if k == 0 && p.start >= 0 {
					pc.src, pc.end = int32(c.rel(p.start)), int32(c.rel(p.start))
				}
				r.cells = append(r.cells, pc)
			}
			finishRow(&r)
			*out = append(*out, r)
			first = cont
		}
	}
}
