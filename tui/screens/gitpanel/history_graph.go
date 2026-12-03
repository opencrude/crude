package gitpanel

import (
	"sort"
	"strings"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace"
)

type graphSpan struct{ start, end int }
type graphNode struct {
	row, lane, left, right int
	joins                  []int
}

// HistoryGraph contains the derived parent lanes for a commit projection.
type HistoryGraph struct {
	nodes map[string]graphNode
	lanes [][]graphSpan
}

// PrepareHistoryGraph keeps one interval for each occupied lane, not a
// row-by-column bitmap. Call it off the UI thread for paged history.
// Only connect actual parent IDs in the loaded log; a filtered-out commit
// is not evidence that two visible commits are immediate relatives.
func PrepareHistoryGraph(entries []workspace.GitLogEntry) HistoryGraph {
	g := HistoryGraph{nodes: make(map[string]graphNode, len(entries))}
	position := make(map[string]int, len(entries))
	for row, e := range entries {
		position[e.Hash] = row
	}
	active := make(map[string]int)
	var free []int
	take := func() int {
		if n := len(free); n != 0 {
			l := free[n-1]
			free = free[:n-1]
			return l
		}
		g.lanes = append(g.lanes, nil)
		return len(g.lanes) - 1
	}
	for row, e := range entries {
		lane, found := active[e.Hash]
		if !found {
			lane = take()
		}
		delete(active, e.Hash)
		n := graphNode{row: row, lane: lane, left: lane, right: lane}
		available := true
		for _, p := range e.Parents {
			end, visible := position[p]
			if !visible || end <= row {
				continue
			}
			to, ok := active[p]
			if !ok {
				if available {
					to = lane
					available = false
				} else {
					to = take()
				}
				active[p] = to
				g.lanes[to] = append(g.lanes[to], graphSpan{row, end})
			}
			if to != lane {
				n.left = min(n.left, to)
				n.right = max(n.right, to)
				n.joins = append(n.joins, to)
			}
		}
		if available {
			free = append(free, lane)
		}
		g.nodes[e.Hash] = n
	}
	return g
}

func (g *HistoryGraph) prefix(hash string, width int) string {
	n, ok := g.nodes[hash]
	if !ok || width <= 0 {
		return ""
	}
	count := min(len(g.lanes), max(1, width/2))
	first := max(0, n.lane-count+1)
	var out strings.Builder
	for lane := first; lane < first+count; lane++ {
		ch := byte(' ')
		spans := g.lanes[lane]
		i := sort.Search(len(spans), func(i int) bool { return spans[i].end >= n.row })
		if i < len(spans) && spans[i].start <= n.row {
			ch = '|'
		}
		if lane > n.left && lane < n.right {
			if ch == '|' {
				ch = '+'
			} else {
				ch = '-'
			}
		}
		for _, to := range n.joins {
			if lane == to {
				ch = '+'
				break
			}
		}
		if lane == n.lane {
			ch = 'o'
		}
		out.WriteByte(ch)
		switch {
		case lane+1 == first+count && lane < n.right:
			out.WriteByte('>')
		case lane >= n.left && lane < n.right:
			out.WriteByte('-')
		default:
			out.WriteByte(' ')
		}
	}
	return out.String()
}

func (panel *Panel) paintHistoryRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	// Reserve room for the subject even when many branches are open.
	item.Label = panel.graph.prefix(item.ID, width/3) + item.Label
	const subjectColumns = 22
	if commit, ok := item.Payload.(workspace.GitCommitSummary); ok && width-rendering.VisibleWidth(item.Detail)-repositoryColumnGap < subjectColumns {
		item.Detail = commit.ShortHash
	}
	paintLabelRow(buf, x, y, width, item, state, ctx, tokens)
}
