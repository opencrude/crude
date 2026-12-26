package chatprojection

import (
	"sort"
	"time"

	"crude/tui/perf"

	"github.com/charmbracelet/x/ansi"
)

type renderItem struct {
	ID          string
	Height      int
	waitingRows int // part of Height reserved for block drawings that are not measured yet
	Dirty       bool
	// Version is the Renderer.renderSeq of the render that produced Rendered
	// and Native; zero until the item is first rendered.
	Version   uint64
	Rendered  []string
	Native    []PaintLine
	PaneLines []PaneLineInfo // exact per-row scroll metadata, parallel to Rendered
	Data      any
	// ToggleRow is the row index within Rendered (including any leading
	// spacer) that owns the disclosure affordance; -1 means none.
	ToggleRow int
}

type heightIndex struct {
	prefixSums  []int
	total       int
	waitingRows int
}

func (hi *heightIndex) Rebuild(items []renderItem) {
	n := len(items)
	hi.waitingRows = 0
	if cap(hi.prefixSums) < n+1 {
		hi.prefixSums = make([]int, n+1)
	} else {
		hi.prefixSums = hi.prefixSums[:n+1]
	}
	for i, item := range items {
		h := max(item.Height, 1)
		hi.prefixSums[i+1] = hi.prefixSums[i] + h
		hi.waitingRows += item.waitingRows
	}
	hi.total = hi.prefixSums[n]
}

func (hi *heightIndex) ItemAtLine(globalLine int) (itemIdx, localLine int) {
	if len(hi.prefixSums) == 0 {
		return 0, 0
	}
	n := len(hi.prefixSums) - 1
	if n == 0 {
		return 0, 0
	}
	total := hi.total
	if total <= 0 {
		return 0, 0
	}
	if globalLine < 0 {
		return 0, 0
	}
	if globalLine >= total {
		return n - 1, hi.prefixSums[n] - hi.prefixSums[n-1] - 1
	}
	idx := sort.Search(n, func(i int) bool {
		return hi.prefixSums[i+1] > globalLine
	})
	localLine = globalLine - hi.prefixSums[idx]
	return idx, localLine
}

func (hi *heightIndex) LineOfItem(itemIdx int) int {
	n := len(hi.prefixSums) - 1
	if n <= 0 {
		return 0
	}
	itemIdx = clamp(itemIdx, 0, n-1)
	return hi.prefixSums[itemIdx]
}

func (hi *heightIndex) TotalHeight() int {
	return hi.total
}

func (hi *heightIndex) Len() int {
	return len(hi.prefixSums) - 1
}

type itemList struct {
	items         []renderItem
	index         heightIndex
	scrollY       int
	viewportH     int
	overscan      int
	indexDirty    bool
	bottomPadding int
	lastRenderFn  func(idx int, item *renderItem, width int) []string
	lastRenderW   int
	revision      uint64
	byID          map[string]int
}

func newItemList() *itemList {
	return &itemList{
		overscan:      4,
		scrollY:       0,
		bottomPadding: 0,
		byID:          make(map[string]int),
	}
}

func (vl *itemList) SetItems(items []renderItem) {
	vl.items = items
	vl.byID = make(map[string]int, len(items))
	for index := range items {
		vl.byID[items[index].ID] = index
	}
	vl.indexDirty = true
	vl.revision++
}

// ReplaceFrom keeps items[:keep] and replaces the rest. Identity bookkeeping
// touches only the replaced tail.
func (vl *itemList) ReplaceFrom(keep int, tail []renderItem) {
	keep = clamp(keep, 0, len(vl.items))
	for _, item := range vl.items[keep:] {
		if index, ok := vl.byID[item.ID]; ok && index >= keep {
			delete(vl.byID, item.ID)
		}
	}
	vl.items = append(vl.items[:keep:keep], tail...)
	for index := keep; index < len(vl.items); index++ {
		vl.byID[vl.items[index].ID] = index
	}
	vl.indexDirty = true
	vl.revision++
}

func (vl *itemList) Items() []renderItem {
	return vl.items
}

func (vl *itemList) Item(idx int) *renderItem {
	if idx < 0 || idx >= len(vl.items) {
		return nil
	}
	return &vl.items[idx]
}

func (vl *itemList) ItemCount() int {
	return len(vl.items)
}

func (vl *itemList) AppendItem(item renderItem) {
	vl.items = append(vl.items, item)
	vl.byID[item.ID] = len(vl.items) - 1
	vl.indexDirty = true
	vl.revision++
}

func (vl *itemList) UpdateItemAt(idx int, item renderItem) {
	if idx < 0 || idx >= len(vl.items) {
		return
	}
	oldID := vl.items[idx].ID
	vl.items[idx] = item
	if oldID != item.ID {
		delete(vl.byID, oldID)
		vl.byID[item.ID] = idx
	}
	vl.indexDirty = true
	vl.revision++
}

func (vl *itemList) InvalidateItem(id string) {
	perf.MarkItemInvalidation()
	if i, ok := vl.byID[id]; ok {
		vl.items[i].Dirty = true
		vl.indexDirty = true
		vl.revision++
		return
	}
}

func (vl *itemList) RenameItemID(oldID, newID string) {
	if i, ok := vl.byID[oldID]; ok {
		vl.items[i].ID = newID
		delete(vl.byID, oldID)
		vl.byID[newID] = i
		vl.items[i].Dirty = true
		vl.indexDirty = true
		vl.revision++
		return
	}
}

func (vl *itemList) ItemHeight(id string) (int, bool) {
	for i := range vl.items {
		if vl.items[i].ID == id {
			if vl.items[i].Height > 0 {
				return vl.items[i].Height, true
			}
			return 0, false
		}
	}
	return 0, false
}

func (vl *itemList) InvalidateAll() {
	perf.MarkCacheInvalidation()
	for i := range vl.items {
		vl.items[i].Dirty = true
	}
	vl.indexDirty = true
	vl.revision++
}

func (vl *itemList) InvalidateHeights() {
	for i := range vl.items {
		vl.items[i].Dirty = true
	}
	vl.indexDirty = true
	vl.revision++
}

// EnsureHeights renders all items that need it and updates their heights so
// the height index is fully correct. Unlike RenderVisible which only processes
// visible-range items, this covers the entire list. Called before operations
// that depend on accurate global line indices (e.g. selection).
// Items are rendered if Dirty OR if Rendered is nil (e.g. items created from
// cache that had CachedLines but no Rendered data).
func (vl *itemList) EnsureHeights(renderFn func(idx int, item *renderItem, width int) []string, width int) {
	changed := false
	for i := range vl.items {
		item := &vl.items[i]
		if item.Dirty || item.Rendered == nil {
			rendered := renderFn(i, item, width)
			item.Rendered = rendered
			item.Height = len(rendered)
			item.Dirty = false
			changed = true
		}
	}
	if changed {
		vl.indexDirty = true
		vl.revision++
	}
}

// MaterializeNear renders dirty items nearest to center first until now
// reaches the deadline, so offscreen history settles over a few frames instead
// of blocking one. Unrendered items keep their estimated heights meanwhile. It
// reports whether dirty items remain.
func (vl *itemList) MaterializeNear(renderFn func(idx int, item *renderItem, width int) []string, width, center int, now func() time.Time, deadline time.Time) bool {
	n := len(vl.items)
	if n == 0 {
		return false
	}
	center = clamp(center, 0, n-1)
	changed, remaining := false, false
	render := func(i int) bool {
		item := &vl.items[i]
		if !item.Dirty && item.Rendered != nil {
			return true
		}
		if !now().Before(deadline) {
			remaining = true
			return false
		}
		rendered := renderFn(i, item, width)
		item.Rendered = rendered
		item.Height = len(rendered)
		item.Dirty = false
		changed = true
		return true
	}
	for k := 0; center+k < n || center-k-1 >= 0; k++ {
		if center+k < n && !render(center+k) {
			break
		}
		if center-k-1 >= 0 && !render(center-k-1) {
			break
		}
	}
	if changed {
		vl.indexDirty = true
		vl.revision++
	}
	return remaining
}

func (vl *itemList) Revision() uint64 { return vl.revision }

func (vl *itemList) BuildIndex() {
	if vl.indexDirty {
		vl.index.Rebuild(vl.items)
		vl.indexDirty = false
	}
}

func (vl *itemList) ItemAtLine(globalLine int) (itemIdx, localLine int) {
	vl.BuildIndex()
	return vl.index.ItemAtLine(globalLine)
}

func (vl *itemList) LineOfItem(itemIdx int) int {
	vl.BuildIndex()
	return vl.index.LineOfItem(itemIdx)
}

func (vl *itemList) TotalHeight() int {
	vl.BuildIndex()
	return vl.index.TotalHeight()
}

func (vl *itemList) VisibleRange() (firstItem, lastItem, skipLines int) {
	vl.BuildIndex()
	if len(vl.items) == 0 || vl.viewportH <= 0 {
		return 0, -1, 0
	}
	firstItem, localLine := vl.index.ItemAtLine(vl.scrollY)
	skipLines = localLine
	accum := 0
	lastItem = firstItem
	for i := firstItem; i < len(vl.items); i++ {
		h := max(vl.items[i].Height, 1)
		accum += h
		if accum-localLine > vl.viewportH {
			lastItem = i
			break
		}
		lastItem = i
	}
	return firstItem, lastItem, skipLines
}

func (vl *itemList) ScrollBy(lines int) {
	vl.scrollY += lines
	vl.ClampScroll()
}

func (vl *itemList) ScrollTo(y int) {
	vl.scrollY = y
	vl.ClampScroll()
}

func (vl *itemList) ScrollToBottom() {
	vl.scrollY = vl.MaxScroll()
}

func (vl *itemList) ScrollToItem(idx int) {
	vl.scrollY = vl.LineOfItem(idx)
	vl.ClampScroll()
}

func (vl *itemList) ScrollToGlobalLine(line int) {
	vl.scrollY = line
	vl.ClampScroll()
}

func (vl *itemList) ClampScroll() {
	if vl.viewportH <= 0 {
		vl.scrollY = 0
		return
	}
	vl.scrollY = clamp(vl.scrollY, 0, vl.MaxScroll())
}

func (vl *itemList) MaxScroll() int {
	vl.BuildIndex()
	return max(0, vl.index.TotalHeight()+vl.bottomPadding-vl.viewportH)
}

func (vl *itemList) ScrollY() int {
	return vl.scrollY
}

func (vl *itemList) SetViewport(h int) {
	vl.viewportH = h
	vl.ClampScroll()
}

func (vl *itemList) ViewportHeight() int {
	return vl.viewportH
}

func (vl *itemList) IsAtBottom() bool {
	return vl.scrollY >= vl.MaxScroll()
}

func (vl *itemList) IsAtTop() bool {
	return vl.scrollY == 0
}

func (vl *itemList) BottomPadding() int {
	return vl.bottomPadding
}

func (vl *itemList) SetBottomPadding(n int) {
	vl.bottomPadding = n
}

// RenderVisible measures from the anchored edge until the viewport is full.
// A newly loaded item is estimated at two lines but can fill the whole pane.
// Return the height correction above the first visible item. Overscan above
// it must neither consume the viewport nor move the line the reader chose.
func (vl *itemList) RenderVisible(renderFn func(idx int, item *renderItem, width int) []string, width int, follow bool) int {
	vl.lastRenderFn = renderFn
	vl.lastRenderW = width
	vl.BuildIndex()
	if len(vl.items) == 0 || vl.viewportH <= 0 {
		return 0
	}

	start, step, remaining := len(vl.items)-1, -1, max(1, vl.viewportH-vl.bottomPadding)
	first, shift := 0, 0
	if !follow {
		first, _ = vl.index.ItemAtLine(vl.scrollY)
		start, step = max(0, first-vl.overscan), 1
		remaining = vl.scrollY - vl.index.LineOfItem(first) + vl.viewportH
	}
	extra := vl.overscan
	changed := false
	for i := start; i >= 0 && i < len(vl.items); i += step {
		if remaining <= 0 {
			if extra == 0 {
				break
			}
			extra--
		}
		item := &vl.items[i]
		if item.Dirty {
			previous, waiting := item.Native, item.waitingRows
			item.Rendered = renderFn(i, item, width)
			item.Height = len(item.Rendered)
			item.Dirty = false
			changed = changed || waiting != item.waitingRows
			if !follow && i == first {
				// A reply is one item even when it fills hundreds of screens.
				// Corrections inside it count just like whole items above it.
				moved := readingShift(previous, item.Native, vl.scrollY-vl.index.LineOfItem(i))
				shift += moved
				remaining += moved
			}
		}
		height := max(item.Height, 1)
		delta := height - (vl.index.prefixSums[i+1] - vl.index.prefixSums[i])
		if i < first {
			shift += delta
		} else {
			remaining -= height
		}
		changed = changed || delta != 0
	}
	if changed {
		vl.indexDirty = true
		vl.BuildIndex()
	}
	return shift
}

// ExtractVisible re-extracts visible lines from already-rendered items
// at the current scrollY without re-rendering. Used after adjusting
// scroll position when heights are already accurate.
func (vl *itemList) ExtractVisible() []string {
	vl.BuildIndex()

	if len(vl.items) == 0 || vl.viewportH <= 0 {
		return make([]string, vl.viewportH)
	}

	firstItem, lastItem, skipLines := vl.VisibleRange()
	return vl.assembleOutput(firstItem, lastItem, skipLines)
}

// ExtractVisibleNative returns PaintLines parallel to ExtractVisible(), using
// the same skip/pad/scroll arithmetic. A missing native row paints its plain
// text until the owning renderer repairs it.
func (vl *itemList) ExtractVisibleNative() []PaintLine {
	vl.BuildIndex()

	if len(vl.items) == 0 || vl.viewportH <= 0 {
		out := make([]PaintLine, vl.viewportH)
		for i := range out {
			out[i] = buildPlainBodyLine("")
		}
		return out
	}

	firstItem, lastItem, skipLines := vl.VisibleRange()
	vl.repairNativeRows(firstItem, lastItem)
	return vl.assembleNativeOutput(firstItem, lastItem, skipLines)
}

func (vl *itemList) repairNativeRows(firstItem, lastItem int) {
	if vl.lastRenderFn == nil {
		return
	}
	for i := firstItem; i <= lastItem && i < len(vl.items); i++ {
		if i < 0 {
			continue
		}
		item := &vl.items[i]
		if len(item.Native) == len(item.Rendered) {
			continue
		}
		rendered := vl.lastRenderFn(i, item, vl.lastRenderW)
		item.Rendered = rendered
		item.Height = len(rendered)
		item.Dirty = false
		vl.indexDirty = true
	}
}

func (vl *itemList) assembleOutput(firstItem, lastItem, skipLines int) []string {
	totalContent := vl.index.TotalHeight()

	var output []string
	accumulated := 0
	for i := firstItem; i <= lastItem; i++ {
		lines := vl.items[i].Rendered
		skip := 0
		if i == firstItem {
			skip = skipLines
		}
		if skip < 0 {
			skip = 0
		}
		if skip > len(lines) {
			skip = len(lines)
		}
		for j := skip; j < len(lines); j++ {
			output = append(output, lines[j])
			accumulated++
			if accumulated >= vl.viewportH {
				goto done
			}
		}
	}
done:
	if accumulated < vl.viewportH {
		needed := vl.viewportH - accumulated
		if totalContent > vl.viewportH {
			// Overscroll: scrolled past content end (bottom padding area).
			// Append empty lines at the bottom.
			for range needed {
				output = append(output, "")
			}
		} else {
			// Gravity: content shorter than viewport.
			// Prepend empty lines so content sits at the bottom.
			padding := make([]string, needed)
			output = append(padding, output...)
		}
	}
	return output
}

func (vl *itemList) assembleNativeOutput(firstItem, lastItem, skipLines int) []PaintLine {
	totalContent := vl.index.TotalHeight()

	var output []PaintLine
	accumulated := 0
	for i := firstItem; i <= lastItem; i++ {
		item := &vl.items[i]
		lines := item.Rendered
		skip := 0
		if i == firstItem {
			skip = skipLines
		}
		if skip < 0 {
			skip = 0
		}
		if skip > len(lines) {
			skip = len(lines)
		}
		for j := skip; j < len(lines); j++ {
			if j < len(item.Native) {
				output = append(output, item.Native[j])
			} else {
				// The owning Renderer repairs this invariant on the next render;
				// this frame paints the row's plain text.
				item.Dirty = true
				output = append(output, buildPlainBodyLine(ansi.Strip(lines[j])))
			}
			accumulated++
			if accumulated >= vl.viewportH {
				goto done
			}
		}
	}
done:
	if accumulated < vl.viewportH {
		needed := vl.viewportH - accumulated
		blank := buildPlainBodyLine("")
		if totalContent > vl.viewportH {
			for range needed {
				output = append(output, blank)
			}
		} else {
			padding := make([]PaintLine, needed)
			for i := range padding {
				padding[i] = blank
			}
			output = append(padding, output...)
		}
	}
	return output
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
