package ui

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// TableMinGap is the minimum space between a label and the next item, and
// between a left cluster and a right-aligned trailer. Menus, lists, and
// compact docks share this so items never sit flush against each other.
const TableMinGap = 2

// TableSep is the compact-table column separator. It is never used as filler.
const TableSep = " · "

// FitTableWidths shrinks preferred widths to fit a row. It keeps short
// columns whole before cutting longer ones, and retains the floors if they
// fit. Use it after reserving gaps and controls. It never stretches a column.
// Each floor corresponds to the width at the same index.
func FitTableWidths(widths, floors []int, available int) {
	available = max(0, available)
	if sumInts(widths) <= available {
		return
	}
	useFloors := len(floors) == len(widths) && sumInts(floors) <= available
	size := func(i, cap int) int {
		if useFloors {
			cap = max(cap, floors[i])
		}
		return min(widths[i], cap)
	}
	lo, hi := 0, available
	for lo < hi {
		middle := lo + (hi-lo+1)/2
		used := 0
		for i := range widths {
			used += size(i, middle)
		}
		if used <= available {
			lo = middle
		} else {
			hi = middle - 1
		}
	}
	for i := range widths {
		available -= size(i, lo)
	}
	for i, preferred := range widths {
		widths[i] = size(i, lo)
		if available > 0 && widths[i] < preferred {
			widths[i]++
			available--
		}
	}
}

type compactTablePlan struct {
	labelW int
	gapL   int
	colW   []int
}

// planCompactTable keeps adjacent values together. The final control stays
// at the edge, but the space before it is not part of a data column.
func planCompactTable(totalW, labelW, chevronW int, colMins []int) compactTablePlan {
	labelW = max(1, labelW)
	gap := TableMinGap
	sep := rendering.VisibleWidth(TableSep) * max(0, len(colMins)-1)
	room := totalW - labelW - sep - max(0, chevronW)
	if room < sumInts(colMins)+gap {
		gap = 1
	}
	widths := append([]int(nil), colMins...)
	FitTableWidths(widths, nil, room-gap)
	return compactTablePlan{labelW: labelW, gapL: gap, colW: widths}
}

// TrailingGap is leftover columns between a left-hand cluster and a
// right-aligned trailer. The gap is never tighter than TableMinGap.
func TrailingGap(total, used, trailing int) int {
	gap := total - used - trailing
	if gap < TableMinGap {
		return TableMinGap
	}
	return gap
}

func paintMenuDetail(buf *surface.CellBuffer, x, y, width int, label, detail string, fg, muted, bg cell.Color, attr cell.Attrs) {
	if width < 1 {
		return
	}
	if detail == "" {
		buf.WriteString(x, y, rendering.TruncateVisual(label, width, "…"), fg, bg, attr)
		return
	}
	detailW := rendering.VisibleWidth(detail)
	labelMax := max(width-TableMinGap-1, 1)
	label = rendering.TruncateVisual(label, labelMax, "…")
	buf.WriteString(x, y, label, fg, bg, attr)
	used := rendering.VisibleWidth(label)
	remain := width - used
	if remain < TableMinGap+1 {
		return
	}
	gap := TrailingGap(width, used, detailW)
	if gap+detailW > remain {
		detail = rendering.TruncateVisual(detail, remain-TableMinGap, "…")
		gap = TableMinGap
	}
	buf.WriteString(x+used+gap, y, detail, muted, bg, 0)
}
