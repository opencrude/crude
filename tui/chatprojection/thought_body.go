package chatprojection

import (
	"strings"
	"time"
	"unicode"

	"crude/tui/rendering"
	"crude/tui/ui"
)

// thoughtBody renders the body rows of one reasoning message and keeps them
// between frames. A renderer keeps one for its active thought, and a thinking
// pane keeps one for the thought it shows (Renderer.thought). A frame that
// changes no source (a tick, the caret blink, a pane scroll) renders nothing,
// and a growing thought renders only what is new:
//
//   - Markdown (summary and provisional kinds) renders block by block, with
//     the same rule as the Markdown preview (MarkdownBlockRows). A reasoning
//     stream only appends, so a block followed by two newer blocks is final:
//     its source is never parsed again. The open blocks render on every
//     change. A final block that waits for a rendering (many blocks arrived at
//     once, the width or theme changed, a long thought opened in a pane)
//     renders within the frame budget where the reader looks first: newest
//     first while the view follows the stream, otherwise from the first
//     visible row down (thoughtView). Until then it shows its previous rows,
//     or its source as plain text.
//   - A raw trace wraps line by line; a complete line keeps its rows.
//
// A thought that arrives at once (a finished thought opened in a pane, a
// session the shell returns to) parses thoughtParseChunk bytes per frame, as
// if it streamed: the text after the cut is the next delta.
//
// The rendering cost of a frame is therefore bounded by the new text and the
// budget, never by the length of the thought, which can reach hundreds of
// thousands of tokens.
type thoughtBody struct {
	id       string
	markdown bool
	md       *rendering.MarkdownRenderer
	width    int
	source   string
	body     messageLines // the assembled rows of source
	valid    bool
	assembly time.Duration // how long the last assembly took

	// Markdown: the final blocks, then the open blocks after finalEnd, up to
	// parsedEnd; the source after parsedEnd waits for the next frame.
	blocks    []thoughtBlock
	final     int
	finalEnd  int
	parsedEnd int
	waiting   int // final blocks whose rows are not this width's rendering

	// Raw: the wrapped rows of the complete lines before lineEnd, and the end
	// of the last complete line with text (textEnd, valid when hasText).
	lineEnd  int
	lineRows messageLines
	textEnd  int
	hasText  bool
}

// thoughtBlock is one top-level block at source[start:end].
type thoughtBlock struct {
	start, end int
	key        string
	doc        rendering.MarkdownDocument // retained until the block renders
	parsed     bool
	rows       messageLines // this width's rendering when done, else a stand-in
	done       bool
}

// thoughtView is where the reader looks: the newest text (the zero value), or
// the body row a pane that does not follow the stream shows first.
type thoughtView struct {
	fromRow bool
	row     int
}

// Parsing and building stand-in rows both precede the next publication.
// Keep that first window small; an unfinished block still grows past it.
const thoughtParseChunk = 8 << 10

// pending reports source or final blocks that still wait for this width's
// rendering.
func (b *thoughtBody) pending() bool {
	return b.markdown && (b.waiting > 0 || b.parsedEnd < len(b.source))
}

// markdownBody returns the rows of source rendered with md and wrapped at
// width. A negative budget renders every block now.
func (b *thoughtBody) markdownBody(id, source string, md *rendering.MarkdownRenderer, tokens *ui.TokenSet, width int, budget time.Duration, now func() time.Time, view thoughtView) messageLines {
	if !b.markdown || b.id != id || !strings.HasPrefix(source, b.source[:b.finalEnd]) {
		*b = thoughtBody{id: id, markdown: true, md: md, width: width}
	}
	if b.md != md || b.width != width {
		// The bounds of a block do not depend on geometry or theme. Each final
		// block keeps its rows as a stand-in until it renders again; the open
		// blocks render again in this call.
		for i := range b.blocks {
			if b.blocks[i].done {
				b.blocks[i].done = false
				if i < b.final {
					b.waiting++
				}
			}
		}
		b.md, b.width, b.valid = md, width, false
	}
	if b.valid && source == b.source && !b.pending() {
		return b.body
	}
	if !b.valid || source != b.source || b.parsedEnd < len(source) {
		// A large open Markdown block can span the initial parse window. Grow
		// that window until a block boundary frees its prefix; retrying the
		// same cut would otherwise never expose the rest of the thought.
		chunk := max(thoughtParseChunk, 2*(b.parsedEnd-b.finalEnd))
		if budget < 0 {
			chunk = len(source)
		}
		b.parse(source, md, chunk)
	}
	for i := b.final; i < len(b.blocks); i++ {
		b.blocks[i].render(source, md, tokens, width)
	}
	if b.waiting > 0 {
		deadline := now().Add(budget)
		b.eachWaiting(view, func(i int) bool {
			if budget >= 0 && !now().Before(deadline) {
				return false
			}
			b.blocks[i].render(source, md, tokens, width)
			b.waiting--
			return b.waiting > 0
		})
	}
	began := now()
	b.assemble(source, width)
	b.assembly = now().Sub(began)
	b.source, b.valid = source, true
	return b.body
}

// eachWaiting visits the final blocks that wait for a rendering, where the
// reader looks first, until visit returns false. Following the stream, that
// is newest first. From a row, it is the block that holds the row and the
// ones after it (the visible rows), then the earlier ones nearest first.
func (b *thoughtBody) eachWaiting(view thoughtView, visit func(int) bool) {
	first := b.final - 1
	if view.fromRow {
		// Rows of the blocks as they are now: their renderings or stand-ins.
		row := 0
		first = 0
		for i := 0; i < b.final; i++ {
			height := max(1, len(b.blocks[i].rows.native)) + 1
			if row+height > view.row {
				first = i
				break
			}
			row += height
			first = i
		}
		for i := first; i < b.final; i++ {
			if !b.blocks[i].done && !visit(i) {
				return
			}
		}
		first--
	}
	for i := first; i >= 0; i-- {
		if !b.blocks[i].done && !visit(i) {
			return
		}
	}
}

// parse reads up to chunk bytes of the source after the final blocks. Blocks
// before the last two become final; the last two stay open, because the next
// text can still change them (a lone "2" becomes the second item of the list
// above it). A cut is safe for the same reason a stream delta is.
func (b *thoughtBody) parse(source string, md *rendering.MarkdownRenderer, chunk int) {
	tail := source[b.finalEnd:]
	if len(tail) > chunk {
		cut := chunk
		if line := strings.LastIndexByte(tail[:cut], '\n'); line > 0 {
			cut = line + 1
		}
		tail = tail[:cut]
	}
	b.parsedEnd = b.finalEnd + len(tail)
	parsed := md.ParseBlocks(tail, rendering.MarkdownLinks{})
	starts := []int{0}
	for i := 0; i < len(tail); i++ {
		if tail[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	base := b.finalEnd
	offset := func(line int) int { return base + starts[min(max(0, line), len(starts)-1)] }
	previous := append([]thoughtBlock(nil), b.blocks[b.final:]...)
	b.blocks = b.blocks[:b.final]
	n := len(parsed.Blocks)
	for i, block := range parsed.Blocks {
		entry := thoughtBlock{start: offset(block.Line), end: b.parsedEnd, key: block.Key, doc: block.Document, parsed: true}
		if i+1 < n {
			entry.end = offset(parsed.Blocks[i+1].Line)
		}
		for _, old := range previous {
			if old.done && old.key == entry.key && old.start == entry.start {
				entry.rows, entry.done, entry.doc, entry.parsed = old.rows, true, rendering.MarkdownDocument{}, false
				break
			}
		}
		b.blocks = append(b.blocks, entry)
		if i < n-2 {
			if !entry.done {
				b.waiting++
			}
			b.final++
			b.finalEnd = entry.end
		}
	}
}

// render renders the block at width once. A block whose parse was released
// (a width or theme change) parses its own source again: it opens at a line
// start at the top level, so it parses as it did in the whole thought.
func (blk *thoughtBlock) render(source string, md *rendering.MarkdownRenderer, tokens *ui.TokenSet, width int) {
	if blk.done {
		return
	}
	docs := []rendering.MarkdownDocument{blk.doc}
	if !blk.parsed {
		docs = docs[:0]
		for _, block := range md.ParseBlocks(source[blk.start:blk.end], rendering.MarkdownLinks{}).Blocks {
			docs = append(docs, block.Document)
		}
	}
	var rows messageLines
	for _, doc := range docs {
		if len(rows.native) > 0 {
			separator := MarkdownBlockSeparator(width)
			rows.native = append(rows.native, separator)
			rows.lines = append(rows.lines, separator.PlainText())
		}
		for _, row := range MarkdownBlockRows(md, tokens, doc, "", false) {
			// Every independently parsed block starts its local copy numbering
			// at zero. Keep repeated paragraphs distinct through stream/reflow.
			for _, span := range row.Spans {
				if span.Copy.Valid() {
					span.Copy.Text.Fragment = blk.start
				}
			}
			for _, wrapped := range wrapPaintLine(row, width) {
				rows.native = append(rows.native, wrapped)
				rows.lines = append(rows.lines, wrapped.PlainText())
			}
		}
	}
	blk.rows, blk.done, blk.doc, blk.parsed = rows, true, rendering.MarkdownDocument{}, false
}

// assemble joins the blocks in source order with one separator between them.
// A waiting block without earlier rows shows its source as plain text.
func (b *thoughtBody) assemble(source string, width int) {
	rows := 0
	for i := range b.blocks {
		blk := &b.blocks[i]
		if !blk.done && blk.rows.native == nil {
			// Copy the text: a slice of source would keep this whole revision
			// of the thought alive for as long as the stand-in stays.
			text := strings.Clone(strings.TrimRight(source[blk.start:blk.end], "\r\n"))
			blk.rows = bodyProjection(plainSourceLines(rendering.SanitizeForTerminal(text), width))
		}
		rows += len(blk.rows.native) + 1
	}
	out := messageLines{native: make([]PaintLine, 0, rows), lines: make([]string, 0, rows)}
	separator := MarkdownBlockSeparator(width)
	separatorText := separator.PlainText()
	for _, blk := range b.blocks {
		if len(blk.rows.native) == 0 {
			continue
		}
		if len(out.native) > 0 {
			out.native = append(out.native, separator)
			out.lines = append(out.lines, separatorText)
		}
		out.native = append(out.native, blk.rows.native...)
		out.lines = append(out.lines, blk.rows.lines...)
	}
	b.body = out
}

// rawBody returns the wrapped rows of a raw trace. Lines are independent
// (rendering.WrapText splits at each line break), so complete lines keep
// their rows and only the line that is still streaming wraps again.
func (b *thoughtBody) rawBody(id, body string, width int, active, interrupted bool) messageLines {
	if width <= 0 {
		// WrapText keeps the whole text as one row at no width.
		pl := buildThinkingBodyLine(body, false, 0, active, interrupted)
		return messageLines{lines: []string{pl.PlainText()}, native: []PaintLine{pl}}
	}
	if b.markdown || b.id != id || b.width != width || !strings.HasPrefix(body, b.source[:b.lineEnd]) {
		*b = thoughtBody{id: id, width: width}
	}
	if b.valid && body == b.source {
		return b.body
	}
	if end := strings.LastIndexByte(body, '\n') + 1; end > b.lineEnd {
		// Kept rows copy their text: a slice of body would keep this whole
		// revision of the trace alive for as long as the thought streams.
		b.textEnd, b.hasText = appendRawThoughtRows(&b.lineRows, strings.Clone(body[b.lineEnd:end-1]), b.lineEnd, body, b.textEnd, b.hasText, width)
		b.lineEnd = end
	}
	var tail messageLines
	appendRawThoughtRows(&tail, body[b.lineEnd:], b.lineEnd, body, b.textEnd, b.hasText, width)
	out := messageLines{native: make([]PaintLine, 0, len(b.lineRows.native)+len(tail.native)), lines: make([]string, 0, len(b.lineRows.lines)+len(tail.lines))}
	out.native = append(append(out.native, b.lineRows.native...), tail.native...)
	out.lines = append(append(out.lines, b.lineRows.lines...), tail.lines...)
	b.body, b.source, b.valid = out, body, true
	return out
}

// appendRawThoughtRows wraps the lines of text, which starts at byte base of
// trace, exactly as rendering.WrapText does, and maps every row back to its
// bytes in the trace. Copy then reads the trace itself, never the rail, and
// keeps the blank lines between two selected lines. Each line with text is
// one copy source; its separator is the exact trace text since the previous
// line with text (textEnd, when hasText). It returns the new textEnd.
func appendRawThoughtRows(ml *messageLines, text string, base int, trace string, textEnd int, hasText bool, width int) (int, bool) {
	at := base
	for line := range strings.SplitSeq(text, "\n") {
		start := at
		at += len(line) + 1
		if strings.TrimSpace(line) == "" {
			blank := ""
			if rendering.VisibleWidth(line) <= width {
				blank = line
			}
			ml.appendRawThoughtRow([]RowSpan{{Text: blank}})
			continue
		}
		source := &rendering.CopyText{Value: line, Fragment: start}
		if hasText {
			source.Separator = rawSeparator(trace[textEnd:start])
		}
		textEnd, hasText = start+len(line), true
		if rendering.VisibleWidth(line) <= width {
			ml.appendRawThoughtRow([]RowSpan{{Text: line, Copy: rendering.CopyRange{Text: source, End: len(line)}}})
			continue
		}
		// WrapText joins the words of a long line with single spaces.
		words := rawWords(line)
		first, rowWidth := 0, rendering.VisibleWidth(line[words[0][0]:words[0][1]])
		flush := func(last int) {
			from, to := words[first][0], words[last][1]
			single := true
			for i := first; i < last && single; i++ {
				single = words[i+1][0] == words[i][1]+1 && line[words[i][1]] == ' '
			}
			if single {
				ml.appendRawThoughtRow([]RowSpan{{Text: line[from:to], Copy: rendering.CopyRange{Text: source, Start: from, End: to}}})
				return
			}
			// Collapsed spacing is painted, not copied: the words keep their
			// sources and copy restores the spacing between them.
			spans := make([]RowSpan, 0, 2*(last-first)+1)
			for i := first; i <= last; i++ {
				if i > first {
					spans = append(spans, RowSpan{Text: " "})
				}
				spans = append(spans, RowSpan{Text: line[words[i][0]:words[i][1]], Copy: rendering.CopyRange{Text: source, Start: words[i][0], End: words[i][1]}})
			}
			ml.appendRawThoughtRow(spans)
		}
		for i := 1; i < len(words); i++ {
			wordWidth := rendering.VisibleWidth(line[words[i][0]:words[i][1]])
			if rowWidth+1+wordWidth <= width {
				rowWidth += 1 + wordWidth
				continue
			}
			flush(i - 1)
			first, rowWidth = i, wordWidth
		}
		flush(len(words) - 1)
	}
	return textEnd, hasText
}

// rawWords returns the byte bounds of the words strings.Fields finds in line.
func rawWords(line string) [][2]int {
	var words [][2]int
	start := -1
	for i, r := range line {
		if unicode.IsSpace(r) {
			if start >= 0 {
				words = append(words, [2]int{start, i})
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		words = append(words, [2]int{start, len(line)})
	}
	return words
}

// rawSeparator returns the trace text between two lines with text without
// keeping the trace alive; it is nearly always one or two line breaks.
func rawSeparator(between string) string {
	switch between {
	case "\n":
		return "\n"
	case "\n\n":
		return "\n\n"
	}
	return strings.Clone(between)
}

// appendRawThoughtRow adds one row of a raw trace behind the thinking rail.
// Only the spans with a source are copied.
func (ml *messageLines) appendRawThoughtRow(text []RowSpan) {
	row := thinkingBodyRow(text, false, 0, false, false)
	row.SourceAware = true
	ml.native = append(ml.native, row)
	ml.lines = append(ml.lines, row.PlainText())
}
