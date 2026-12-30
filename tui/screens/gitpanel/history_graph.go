package gitpanel

import (
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

type graphSpan struct{ start, end int }
type graphNode struct {
	row, lane, left, right int
	tracking, ref          string
	sharedBoundary         bool
}

// HistoryGraph keeps one interval per loaded parent edge, not a row-by-lane bitmap.
type HistoryGraph struct {
	nodes map[string]graphNode
	lanes [][]graphSpan
}

// PrepareHistoryGraph builds the immutable layout on the history worker.
// Keep every incoming track open until its actual parent, not just the first
// child to name it. Missing parents on filtered or partial pages stay absent.
func PrepareHistoryGraph(entries []gitrepo.LogEntry) HistoryGraph {
	g := HistoryGraph{nodes: make(map[string]graphNode, len(entries))}
	position := make(map[string]int, len(entries))
	for i, e := range entries {
		position[e.Hash] = i
	}
	active := make(map[string][]int)
	var free []int
	take := func() int {
		if n := len(free); n > 0 {
			l := free[n-1]
			free = free[:n-1]
			return l
		}
		g.lanes = append(g.lanes, nil)
		return len(g.lanes) - 1
	}
	sharedSeen := false
	for row, e := range entries {
		incoming := active[e.Hash]
		delete(active, e.Hash)
		if len(incoming) == 0 {
			incoming = []int{take()}
		}
		sort.Ints(incoming)
		lane := incoming[0]
		n := graphNode{row: row, lane: lane, left: lane, right: incoming[len(incoming)-1], tracking: e.Tracking}
		if e.Tracking == "shared" && !sharedSeen {
			n.sharedBoundary = true
			sharedSeen = true
		}
		for _, ref := range e.Refs {
			if label, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
				n.ref = repositoryLabel(label)
				break
			}
			if label, ok := strings.CutPrefix(ref, "refs/heads/"); ok && n.ref == "" {
				n.ref = repositoryLabel(label)
			}
		}
		continued := false
		for _, parent := range e.Parents {
			end, visible := position[parent]
			if !visible || end <= row {
				continue
			}
			to := lane
			if continued {
				to = take()
			} else {
				continued = true
			}
			n.left = min(n.left, to)
			n.right = max(n.right, to)
			active[parent] = append(active[parent], to)
			g.lanes[to] = append(g.lanes[to], graphSpan{row, end})
		}
		// Reuse a lane starting on the next row, never for two joins on this one.
		for i := len(incoming) - 1; i >= 1; i-- {
			free = append(free, incoming[i])
		}
		if !continued {
			free = append(free, lane)
		}
		g.nodes[e.Hash] = n
	}
	return g
}

const (
	graphUp byte = 1 << iota
	graphDown
	graphLeft
	graphRight
	graphDot
)

func (g HistoryGraph) paths(n graphNode, first, count int) string {
	var paths strings.Builder
	paths.Grow(count)
	for lane := first; lane < first+count; lane++ {
		var bits byte
		spans := g.lanes[lane]
		i := sort.Search(len(spans), func(i int) bool { return spans[i].end >= n.row })
		for ; i < len(spans) && spans[i].start <= n.row; i++ {
			if spans[i].start < n.row {
				bits |= graphUp
			}
			if spans[i].end > n.row {
				bits |= graphDown
			}
		}
		if lane == n.lane {
			bits |= graphDot
		}
		if lane > n.left && lane <= n.right {
			bits |= graphLeft
		}
		if lane >= n.left && lane < n.right {
			bits |= graphRight
		}
		paths.WriteByte(bits)
	}
	return paths.String()
}

// GraphPictures returns a prepared tile, or nil while the cell graph is in use.
type GraphPictures interface{ GraphPicture(GraphRow) *ui.Picture }

type graphPaint struct {
	pictures   GraphPictures
	placements []tea.ImagePlacement
	columns    int
}

// SetGraphPictures supplies the shell's shared picture worker and cache.
func (panel *Panel) SetGraphPictures(source GraphPictures) { panel.graphPaint.pictures = source }

// AppendImagePlacements publishes the same visible graph tiles as the list.
func (panel *Panel) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if !panel.HistoryVisible() || panel.historyBox.Bounds().Empty() {
		return out
	}
	return append(out, panel.graphPaint.placements...)
}

func (panel *Panel) beginGraphPaint() {
	paint := &panel.graphPaint
	paint.placements = paint.placements[:0]
	paint.columns = 0
	if !panel.HistoryVisible() {
		return
	}
	// Reserve only lanes in this viewport. A distant octopus merge must not
	// take subject space from every linear page in the repository.
	start := min(panel.history.Scroll().Offset(), len(panel.logEntries))
	end := min(len(panel.logEntries), start+panel.historyBox.Bounds().H)
	for _, e := range panel.logEntries[start:end] {
		paint.columns = max(paint.columns, panel.graph.nodes[e.Hash].right+1)
	}
	for l := paint.columns; l < min(len(panel.graph.lanes), graphMaxLanes); l++ {
		spans := panel.graph.lanes[l]
		i := sort.Search(len(spans), func(i int) bool { return spans[i].end >= start })
		if i < len(spans) && spans[i].start < end {
			paint.columns = l + 1
		}
	}
}

const (
	historyAgeWidth    = len("Jan 2006")
	historyAuthorWidth = 18
)

func (panel *Panel) paintHistoryRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, ctx ui.PaintContext, t *ui.TokenSet) {
	n, ok := panel.graph.nodes[item.ID]
	if !ok || width < 6 {
		paintLabelRow(buf, x, y, width, item, state, ctx, t)
		return
	}
	fill, ink, muted := paintRowFrame(buf, x, y, width, t, state)
	col, end := x+1, x+width-1
	if width < 36 {
		end++
	}
	count := min(max(1, panel.graphPaint.columns), len(panel.graph.lanes), graphMaxLanes, max(1, width/6))
	first := max(0, n.lane-count+1)
	tile := GraphRow{Graphics: ctx.Images, Paths: panel.graph.paths(n, first, count), First: first % len(graphPalette), Head: item.ID == panel.snapshot.Head}
	for i, role := range graphPalette {
		tile.Inks[i] = t.Color(role)
	}
	tile.Dot = tile.ink(n.lane - first)
	label, short := "", ""
	switch n.tracking {
	case "local":
		label, short, tile.Dot = "↑ Local", "↑", t.Color(ui.ColorSuccess)
	case "incoming":
		label, short, tile.Dot = "↓ Incoming", "↓", t.Color(ui.ColorWarning)
		tile.Hollow = true
	case "shared":
		if n.sharedBoundary || tile.Head || item.ID == panel.trackingTip {
			label, short = "Shared", ui.CheckIcon.ForFont(t.NerdFont())
		}
	}
	if tile.Head && label == "" {
		label, short = "HEAD", ui.ActionIcon{Nerd: "\ue725", Text: "@"}.ForFont(t.NerdFont())
	}
	var picture *ui.Picture
	if panel.graphPaint.pictures != nil && tile.Graphics.Protocol != tea.ImageNone && tile.Graphics.CellWidth > 0 && tile.Graphics.CellHeight > 0 {
		picture = panel.graphPaint.pictures.GraphPicture(tile)
	}
	if tile.Graphics.Native(picture) && picture.Cols == 2*count && picture.Rows == 1 {
		picture.PaintRow(buf, col, y, 0, picture.Cols, true, fill)
		panel.graphPaint.placements = append(panel.graphPaint.placements, tile.Graphics.Placement(picture))
	} else {
		tile.paintText(buf, col, y, fill)
	}
	col += 2*count + 1
	// Keep subjects on one baseline. Fold the age, then the tracking label,
	// before losing a readable subject. Only the graph uses the left gutter.
	detail, gap := item.Detail, repositoryColumnGap
	if commit, ok := item.Payload.(gitrepo.CommitSummary); ok && width >= minWideHistory {
		// Room for columns: the author, the hash and the age line up.
		age := strings.TrimSpace(strings.TrimPrefix(detail, commit.ShortHash))
		end -= historyAgeWidth
		buf.WriteString(end+historyAgeWidth-rendering.VisibleWidth(age), y, age, muted, fill, 0)
		end -= gap + rendering.VisibleWidth(commit.ShortHash)
		buf.WriteString(end, y, commit.ShortHash, muted, fill, 0)
		end -= gap + historyAuthorWidth
		buf.WriteString(end, y, rendering.TruncateVisual(repositoryLabel(commit.Author), historyAuthorWidth, "…"), muted, fill, 0)
		end -= gap
		detail = ""
	}
	if width < 36 {
		gap = 1
	}
	space := end - col
	if space-rendering.VisibleWidth(detail)-gap-rendering.VisibleWidth(label) < 22 {
		if commit, ok := item.Payload.(gitrepo.CommitSummary); ok {
			detail = commit.ShortHash
		}
	}
	if label != "" && space-rendering.VisibleWidth(detail)-gap-rendering.VisibleWidth(label) < 12 {
		label = short
	}
	suffix := func(text string, color cell.Color, attr cell.Attrs, keep int) {
		if w := rendering.VisibleWidth(text); w > 0 && w+gap+keep <= end-col {
			end -= w
			buf.WriteString(end, y, text, color, fill, attr)
			end -= gap
		}
	}
	suffix(detail, muted, 0, 8+rendering.VisibleWidth(label))
	suffix(label, tile.Dot, cell.AttrBold, 3)
	suffix(n.ref, t.Color(ui.ColorAccent2), cell.AttrBold, 22)
	if col < end {
		buf.WriteString(col, y, rendering.TruncateVisual(item.Label, end-col, "…"), ink, fill, 0)
	}
}
