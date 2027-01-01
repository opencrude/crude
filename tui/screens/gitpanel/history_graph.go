package gitpanel

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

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
	tracking               string
	refs                   []refChip
	// leads is the first commit of its state: the words are there, and the
	// commits under it have the sign alone.
	leads bool
}

// refChip is a name on a commit.
type refChip struct {
	name string
	kind refKind
	both bool // a branch that its server has at the same commit
}

type refKind uint8

const (
	refHead refKind = iota
	refRemote
	refTag
)

// refChips puts the branches first, then the branches of a server and the
// tags. A branch and its copy on a server share one chip.
func refChips(refs []string) []refChip {
	var chips [3][]refChip
	for _, ref := range refs {
		if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			chips[refHead] = append(chips[refHead], refChip{name: repositoryLabel(name), kind: refHead})
		} else if name, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
			chips[refTag] = append(chips[refTag], refChip{name: repositoryLabel(name), kind: refTag})
		}
	}
	for _, ref := range refs {
		name, ok := strings.CutPrefix(ref, "refs/remotes/")
		if !ok || strings.HasSuffix(name, "/HEAD") {
			continue
		}
		_, branch, _ := strings.Cut(name, "/")
		if i := slices.IndexFunc(chips[refHead], func(c refChip) bool { return c.name == repositoryLabel(branch) }); i >= 0 {
			chips[refHead][i].both = true
			continue
		}
		chips[refRemote] = append(chips[refRemote], refChip{name: repositoryLabel(name), kind: refRemote})
	}
	return slices.Concat(chips[refHead], chips[refRemote], chips[refTag])
}

// orderedRefs puts the open branch first and the branch that it follows next:
// they show how far the server is, and the others give way to them.
func (panel *Panel) orderedRefs(chips []refChip) []refChip {
	if len(chips) < 2 {
		return chips
	}
	rank := func(c refChip) int {
		switch {
		case c.kind == refHead && c.name == panel.snapshot.Branch:
			return 0
		case c.kind == refRemote && c.name == panel.snapshot.Upstream:
			return 1
		}
		return 2
	}
	out := slices.Clone(chips)
	slices.SortStableFunc(out, func(a, b refChip) int { return rank(a) - rank(b) })
	return out
}

// text is the chip with its icon. Plain text tells the kinds apart by color.
func (c refChip) text(nerd bool) string {
	text := c.icon().Prefix(nerd, c.name)
	if c.both && nerd {
		text += ui.IconSpace(ui.CloudIcon.Nerd) + ui.CloudIcon.Nerd
	}
	return text
}

func (c refChip) icon() ui.ActionIcon {
	return [...]ui.ActionIcon{refHead: ui.BranchIcon, refRemote: ui.CloudIcon, refTag: ui.TagIcon}[c.kind]
}

func (c refChip) role() ui.SemanticColor {
	return [...]ui.SemanticColor{refHead: ui.ColorAccent2, refRemote: ui.ColorMuted, refTag: ui.ColorWarning}[c.kind]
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
	seen := map[string]bool{}
	for row, e := range entries {
		incoming := active[e.Hash]
		delete(active, e.Hash)
		if len(incoming) == 0 {
			incoming = []int{take()}
		}
		sort.Ints(incoming)
		lane := incoming[0]
		n := graphNode{row: row, lane: lane, left: lane, right: incoming[len(incoming)-1], tracking: e.Tracking, refs: refChips(e.Refs), leads: !seen[e.Tracking]}
		seen[e.Tracking] = true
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

// NextStep is the time until the subject under the pointer moves, if one does.
func (panel *Panel) NextStep(frame int) (time.Duration, bool) {
	if !panel.HistoryVisible() || !panel.walk.Walking() {
		return 0, false
	}
	return panel.walk.NextStep(frame), true
}

func (panel *Panel) beginGraphPaint() {
	panel.walk.Begin()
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
	// minHistoryColumns is the least width with a column for the author.
	minHistoryColumns = 72
	// minSubjectCols is what the names on a commit leave to its subject.
	minSubjectCols = 24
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
		label, short, tile.Dot = "Local ↑", "↑", t.Color(ui.ColorSuccess)
	case "incoming":
		label, short, tile.Dot = "Incoming ↓", "↓", t.Color(ui.ColorWarning)
		tile.Hollow = true
	case "shared":
		// The name of the branch on the server says the same.
		served := slices.ContainsFunc(n.refs, func(c refChip) bool { return c.both || c.kind == refRemote })
		if !served && (n.leads || tile.Head || item.ID == panel.trackingTip) {
			label, short = "Shared", ui.CheckIcon.ForFont(t.NerdFont())
		}
	}
	if !n.leads && short != "" && !tile.Head {
		label = short
	}
	if tile.Head && label == "" && len(n.refs) == 0 {
		label, short = "HEAD", ui.ActionIcon{Nerd: ui.BranchIcon.Nerd, Text: "@"}.ForFont(t.NerdFont())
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
	columns := width >= minWideHistory || panel.details.shown && width >= minHistoryColumns
	if commit, ok := item.Payload.(gitrepo.CommitSummary); ok && columns {
		// Room for columns: the author and the age line up. The hash is with
		// the details of the selected commit, or here when there are none.
		age := ui.RelativeAge(commit.When, panel.historyRead)
		end -= historyAgeWidth
		buf.WriteString(end+historyAgeWidth-rendering.VisibleWidth(age), y, age, muted, fill, 0)
		if !panel.details.shown {
			end -= gap + rendering.VisibleWidth(commit.ShortHash)
			buf.WriteString(end, y, commit.ShortHash, muted, fill, 0)
		}
		end -= gap + historyAuthorWidth
		buf.WriteString(end, y, rendering.TruncateVisual(repositoryLabel(commit.Author), historyAuthorWidth, "…"), muted, fill, 0)
		end -= gap
		detail = ""
	}
	if width < 36 {
		gap = 1
	}
	space := end - col
	if commit, ok := item.Payload.(gitrepo.CommitSummary); ok {
		switch {
		case panel.details.shown && !columns:
			detail = ui.RelativeAge(commit.When, panel.historyRead) // the hash is beside the log
		case space-rendering.VisibleWidth(detail)-gap-rendering.VisibleWidth(label) < 22:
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
	refs := panel.orderedRefs(n.refs)
	for i, chip := range refs {
		text := chip.text(t.NerdFont())
		if room := end - col - minSubjectCols; rendering.VisibleWidth(text)+gap > room {
			// The icon of the first name says what is here. The commit names it.
			more, role := fmt.Sprintf("+%d", len(refs)-i), muted
			if i == 0 && t.NerdFont() {
				more, role = chip.icon().Nerd, t.Color(chip.role())
				if state == ui.StateFocused {
					role = ink
				}
			}
			suffix(more, role, 0, minSubjectCols)
			break
		}
		role := t.Color(chip.role())
		if state == ui.StateFocused {
			role = ink
		}
		suffix(text, role, 0, minSubjectCols)
	}
	if col >= end {
		return
	}
	if ctx.Hovered && panel.history.HoveredID() == item.ID {
		panel.walk.Write(buf, col, y, end-col, item.Label, ink, fill, 0, t, ctx.Frame)
		return
	}
	ui.WriteTitle(buf, col, y, end-col, item.Label, ink, fill, 0, t)
}
