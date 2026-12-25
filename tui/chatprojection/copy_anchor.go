package chatprojection

import (
	"strings"
	"unicode/utf8"

	"crude/tui/rendering"
)

// copy_anchor.go keeps an end of a text selection on its text while the chat
// changes. An anchor remembers the row it was placed on. A row that is still
// the same row answers at once; only a row that was drawn again compares its
// old text with its new text.

// CopyAnchor is a place in the text of a row: an offset in Markdown source, or
// a line and column of a row that shows text without a source, such as the
// output of a command. It is derived from rows and owns no text.
type CopyAnchor struct {
	MessageID string
	Source    *rendering.CopyText
	Offset    int
	Trailing  bool

	row       MessageRow // the row as it was; its slices are never changed
	index     int        // where the row was in the chat
	line, col int
	end       bool // the anchor is behind its character, not before it
}

// AnchorState tells what became of an anchor when the rows changed.
type AnchorState uint8

// The states of an anchor.
const (
	AnchorGone  AnchorState = iota // the chat does not show the text any more
	AnchorFound                    // the text is at the returned place
	AnchorLater                    // the row is not drawn yet; the place is an estimate
)

// PlaceAnchor anchors a column of a line of rows[index]. end is for the end of
// a selection, whose text is before the column. It refuses a line that has no
// selected text on that side, such as the space between two messages.
func PlaceAnchor(rows []MessageRow, index, line, col int, end, trailing bool) (CopyAnchor, bool) {
	if index < 0 || index >= len(rows) || line < 0 || line >= len(rows[index].Lines) {
		return CopyAnchor{}, false
	}
	row := rows[index]
	anchor, ok := sourceAnchor(&row, line, col, trailing)
	if !ok {
		if line < len(row.Native) && row.Native[line].SourceAware || !hasText(rowText(&row, line), col, end) {
			return CopyAnchor{}, false
		}
		anchor = CopyAnchor{MessageID: row.ID}
	}
	anchor.row, anchor.index, anchor.line, anchor.col, anchor.end = row, index, line, col, end
	return anchor, true
}

// Follow finds the anchor in the rows of a later frame. It returns the anchor
// for the next change, and its place: a row and a line and column in it.
func (a CopyAnchor) Follow(rows []MessageRow) (next CopyAnchor, line, col int, state AnchorState) {
	index := a.find(rows)
	if index < 0 {
		return a, 0, 0, AnchorGone
	}
	row := &rows[index]
	a.index = index
	switch {
	case sameLines(row.Lines, a.row.Lines):
		return a, a.line, a.col, AnchorFound
	case blankRow(row):
		return a, max(0, min(a.line, len(row.Lines)-1)), a.col, AnchorLater
	}
	key := a.leaf()
	from, to := leafLines(&a.row, key)
	newFrom, newTo := leafLines(row, key)
	if a.Source != nil {
		if now := rowSources(row, newFrom, newTo); len(now) > 0 {
			source, offset, ok := followSource(rowSources(&a.row, from, to), now, a.Source, a.Offset, a.end)
			if !ok {
				return a, 0, 0, AnchorGone
			}
			if line, col, ok = locateSource(row, newFrom, newTo, source, offset, a.Trailing); !ok {
				return a, 0, 0, AnchorGone
			}
			a.Source, a.Offset = source, offset
			a.MessageID, a.row, a.line, a.col = row.ID, *row, line, col
			return a, line, col, AnchorFound
		}
	}
	old, at := visibleText(&a.row, from, to, a.line, a.col)
	now, _ := visibleText(row, newFrom, newTo, 0, 0)
	at, ok := moveOffset(old, now, at, a.end)
	if !ok {
		return a, 0, 0, AnchorGone
	}
	line, col = visiblePlace(row, newFrom, newTo, at, a.end)
	if placed, ok := PlaceAnchor(rows, index, line, col, a.end, a.Trailing); ok {
		return placed, line, col, AnchorFound
	}
	return a, 0, 0, AnchorGone
}

// Row is the row of the anchor in the rows that were followed last.
func (a *CopyAnchor) Row() int { return a.index }

// find is the row that shows the anchor's message now, or -1. A call that
// joins a group, or leaves one, moves to a row with another name.
func (a *CopyAnchor) find(rows []MessageRow) int {
	leaf := a.leaf()
	named := -1
	if a.index < len(rows) && rows[a.index].ID == a.MessageID {
		named = a.index
	} else {
		for i := range rows {
			if rows[i].ID == a.MessageID {
				named = i
				break
			}
		}
	}
	if named >= 0 && (leaf == a.MessageID || showsLeaf(&rows[named], leaf) || blankRow(&rows[named])) {
		return named
	}
	for i := range rows {
		if rows[i].ID == leaf || showsLeaf(&rows[i], leaf) {
			return i
		}
	}
	return named
}

// leaf is the message that owns the anchor's line: in a group, one of its
// members.
func (a *CopyAnchor) leaf() string {
	return leafAt(&a.row, a.line)
}

func leafAt(row *MessageRow, line int) string {
	if len(row.LeafToggles) > 0 {
		for ; line >= 0; line-- {
			if id := row.LeafToggles[line]; id != "" {
				return id
			}
		}
	}
	return row.ID
}

func showsLeaf(row *MessageRow, leaf string) bool {
	for _, id := range row.LeafToggles {
		if id == leaf {
			return true
		}
	}
	return false
}

// leafLines are the lines of a row that belong to one member of its group, or
// all of them.
func leafLines(row *MessageRow, leaf string) (from, to int) {
	if !showsLeaf(row, leaf) {
		return 0, len(row.Lines)
	}
	from = -1
	for y := range row.Lines {
		switch id := row.LeafToggles[y]; {
		case id == leaf && from < 0:
			from = y
		case id != "" && id != leaf && from >= 0:
			return from, y
		}
	}
	return max(0, from), len(row.Lines)
}

func sameLines(a, b []string) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// blankRow reports a row that has only its height yet (Renderer.messageRow).
func blankRow(row *MessageRow) bool {
	if len(row.Native) > 0 {
		return false
	}
	for _, line := range row.Lines {
		if line != "" {
			return false
		}
	}
	return true
}

// rowSources are the source texts of a row in the order they appear.
func rowSources(row *MessageRow, from, to int) []*rendering.CopyText {
	var out []*rendering.CopyText
	for y := from; y < min(to, len(row.Native)); y++ {
	spans:
		for i := range row.Native[y].Spans {
			source := row.Native[y].Spans[i].Copy
			if !source.Valid() || len(out) > 0 && out[len(out)-1] == source.Text {
				continue
			}
			// Cells of a table and lists can alternate between a few texts.
			for back := len(out) - 2; back >= max(0, len(out)-8); back-- {
				if out[back] == source.Text {
					continue spans
				}
			}
			out = append(out, source.Text)
		}
	}
	return out
}

// followSource finds the text that continues source among the texts of the row
// now. While a reply arrives, its last paragraph grows and its Markdown is read
// again; when it ends, all its parts are rendered once more as one document.
func followSource(old, now []*rendering.CopyText, source *rendering.CopyText, offset int, end bool) (*rendering.CopyText, int, bool) {
	home := 0
	for i, text := range old {
		if text == source {
			home = i
		}
	}
	var best *rendering.CopyText
	bestKept, bestAway := 0, 0
	for i, text := range now {
		if text == source {
			return source, offset, true
		}
		away := max(i-home, home-i)
		if away > 0 && i < len(old) && old[i] != source && old[i].Value != "" && strings.HasPrefix(text.Value, old[i].Value) {
			continue // an earlier or later paragraph with the same words
		}
		kept := commonPrefix(source.Value, text.Value)
		kept += commonSuffix(source.Value[kept:], text.Value[kept:])
		if 2*kept < len(source.Value) || best != nil && (kept < bestKept || kept == bestKept && away >= bestAway) {
			continue
		}
		best, bestKept, bestAway = text, kept, away
	}
	if best != nil {
		at, ok := moveOffset(source.Value, best.Value, offset, end)
		return best, at, ok
	}
	// The paragraph changed a lot, such as a link that got its end. What it
	// kept from its start is still selected.
	if home < len(now) {
		if kept := commonPrefix(source.Value, now[home].Value); kept > 0 {
			return now[home], min(offset, kept), true
		}
	}
	return nil, 0, false
}

// moveOffset takes an offset of old to now. end is an offset behind the
// selected text, which must keep the text before it.
func moveOffset(old, now string, offset int, end bool) (int, bool) {
	if old == now {
		return offset, true
	}
	head := commonPrefix(old, now)
	if offset < head || offset == head && (end || head == len(old)) {
		return offset, true
	}
	tail := len(old) - offset
	if kept := commonSuffix(old[head:], now[head:]); kept > 0 && (tail < kept || tail == kept && !end) {
		return len(now) - tail, true
	}
	// The text changed on both sides. Look for the words beside the offset.
	for _, size := range []int{24, 8} {
		from, to := offset, runeStart(old, min(len(old), offset+size))
		if end {
			from, to = runeStart(old, max(0, offset-size)), offset
		}
		if to-from < 4 {
			break
		}
		if at := nearestIndex(now, old[from:to], from); at >= 0 {
			return at + offset - from, true
		}
	}
	if head == 0 {
		return 0, false
	}
	return head, true
}

// nearestIndex is the occurrence of part in text that is closest to near.
func nearestIndex(text, part string, near int) int {
	near = min(near, len(text))
	before := strings.LastIndex(text[:min(len(text), near+len(part))], part)
	after := strings.Index(text[near:], part)
	if after < 0 || before >= 0 && near-before <= after {
		return before
	}
	return near + after
}

func commonPrefix(a, b string) int {
	n := 0
	for n < min(len(a), len(b)) && a[n] == b[n] {
		n++
	}
	if n < len(a) {
		n = runeStart(a, n)
	}
	if n < len(b) {
		n = runeStart(b, n)
	}
	return n
}

func commonSuffix(a, b string) int {
	n := 0
	for n < min(len(a), len(b)) && a[len(a)-1-n] == b[len(b)-1-n] {
		n++
	}
	for n > 0 && !utf8.RuneStart(a[len(a)-n]) {
		n--
	}
	return n
}

func runeStart(text string, at int) int {
	for at > 0 && at < len(text) && !utf8.RuneStart(text[at]) {
		at--
	}
	return at
}

// locateSource finds the painted place of an offset of a source text. A space
// where a line wraps is not painted: the closest text stands for it.
func locateSource(row *MessageRow, from, to int, source *rendering.CopyText, offset int, trailing bool) (line, col int, ok bool) {
	closest := 0
	for y := from; y < min(to, len(row.Native)); y++ {
		x := 0
		for _, span := range row.Native[y].Spans {
			r := span.Copy
			width := rendering.VisibleWidth(span.Text)
			if r.Text != source || !r.Valid() {
				x += width
				continue
			}
			away, at := 0, x
			switch {
			case offset < r.Start:
				away = 2 + r.Start - offset
			case offset > r.End:
				away, at = 2+offset-r.End, x+width
			default:
				if trailing && offset == r.Start || !trailing && offset == r.End {
					away = 1
				}
				if r.End-r.Start == len(span.Text) {
					at = x + rendering.VisibleWidth(span.Text[:offset-r.Start])
				} else if offset == r.End {
					at = x + width
				}
			}
			if !ok || away < closest {
				line, col, ok, closest = y, at, true, away
			}
			if away == 0 {
				return line, col, true
			}
			x += width
		}
	}
	return line, col, ok
}

// rowText is a line of a row in the columns that a selection counts.
func rowText(row *MessageRow, line int) string {
	if line < len(row.Native) {
		return row.Native[line].PlainText()
	}
	return rendering.StripAnsi(row.Lines[line])
}

// eachVisible yields the characters of a line that a person reads, with their
// columns. A new width moves spaces, rules and the lines of a tree.
func eachVisible(text string, yield func(char string, x, width int) bool) {
	x := 0
	for text != "" {
		char, width := text[:1], 1
		if text[0] < ' ' || text[0] >= utf8.RuneSelf || len(text) > 1 && text[1] >= utf8.RuneSelf {
			if char, width = rendering.FirstGrapheme(text); char == "" {
				return
			}
		}
		r, _ := utf8.DecodeRuneInString(char)
		if r > ' ' && r != '\u00a0' && (r < '\u2500' || r > '\u257f') && !yield(char, x, width) {
			return
		}
		x += width
		text = text[len(char):]
	}
}

func hasText(text string, col int, end bool) (found bool) {
	eachVisible(text, func(_ string, x, width int) bool {
		found = end && x < col || !end && x+width > col
		return !found && (!end || x < col)
	})
	return found
}

// visibleText joins the visible characters of some lines, and counts those
// before a line and column.
func visibleText(row *MessageRow, from, to, line, col int) (string, int) {
	var out strings.Builder
	at := -1
	for y := from; y < min(to, len(row.Lines)); y++ {
		eachVisible(rowText(row, y), func(char string, x, _ int) bool {
			if at < 0 && (y > line || y == line && x >= col) {
				at = out.Len()
			}
			out.WriteString(char)
			return true
		})
	}
	if at < 0 {
		at = out.Len()
	}
	return out.String(), at
}

// visiblePlace is the opposite of visibleText.
func visiblePlace(row *MessageRow, from, to, at int, end bool) (line, col int) {
	for y := from; y < min(to, len(row.Lines)); y++ {
		done := false
		eachVisible(rowText(row, y), func(char string, x, width int) bool {
			if done = !end && at <= 0; done {
				line, col = y, x
				return false
			}
			at -= len(char)
			line, col = y, x+width
			done = end && at <= 0
			return !done
		})
		if done {
			break
		}
	}
	return line, col
}
