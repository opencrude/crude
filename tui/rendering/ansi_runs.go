package rendering

import (
	"strings"

	"crude/tui/cell"
)

// AnsiRun is one styled text run produced by parsing an ANSI string: the
// plain text plus the active SGR foreground, background, and attributes at
// the point the run was emitted. Used by the chatprojection ANSI->PaintLine
// bridge so it can reuse the canonical SGR parser instead of duplicating it.
type AnsiRun struct {
	Text string
	Link *cell.Link
	Copy CopyRange
	FG   cell.Color
	BG   cell.Color
	Attr cell.Attrs
}

// ParseAnsiRuns parses an independent styled line. Use AnsiRunParser for a
// block whose SGR state can span line breaks.
func ParseAnsiRuns(line string) []AnsiRun {
	var parser AnsiRunParser
	return parser.ParseLine(line)
}

// AnsiRunParser retains terminal style and escape-sequence state across lines.
// The zero value starts with default colours and attributes. OSC/DCS/APC data
// is metadata, never text. Tokenization uses the calibrated shared width path.
type AnsiRunParser struct {
	fg, bg   cell.Color
	attr     cell.Attrs
	state    byte
	link     *cell.Link
	copy     *copyParser
	geometry geometryParser
}

func (p *AnsiRunParser) ParseLine(line string) []AnsiRun {
	var runs []AnsiRun
	var b strings.Builder
	var sourceRun CopyRange
	col := 0
	if p.copy != nil {
		p.geometry.row = nil
	}
	flush := func() {
		if b.Len() == 0 {
			return
		}
		runs = append(runs, AnsiRun{Text: b.String(), Link: p.link, Copy: sourceRun, FG: p.fg, BG: p.bg, Attr: p.attr})
		b.Reset()
		sourceRun = CopyRange{}
	}

	for len(line) > 0 {
		sequence, width, n, state := WidthMethod.DecodeSequenceInString(line, p.state, nil)
		if n == 0 {
			break
		}
		line, p.state = line[n:], state
		if p.copy != nil {
			if mark, ok := geometryControl(sequence); ok {
				flush()
				p.layoutControl(mark, col)
				continue
			}
			if p.copy.control(sequence) {
				flush()
				continue
			}
		}
		if width == 0 {
			if link, ok := oscHyperlink(sequence); ok {
				flush()
				p.link = link
				continue
			}
			if params, ok := sgrParameters(sequence); ok {
				flush()
				parseSGR(params, &p.fg, &p.bg, &p.attr)
			} else if sequence == "\n" || sequence == "\r" {
				flush()
			}
			continue
		}
		if p.copy != nil {
			source := p.copy.active
			if !p.copy.atomic && source.Text != nil {
				source.End = source.Start + len(sequence)
				if source.End > p.copy.active.End || source.String() != sequence {
					// Never attribute a glyph to a different source unit if
					// layout dropped or rewrote part of an annotated run.
					flush()
					source = CopyRange{}
					p.copy.active = CopyRange{}
				} else {
					p.copy.active.Start = source.End
				}
			}
			if b.Len() == 0 {
				sourceRun = source
			} else {
				sourceRun.End = source.End
			}
		}
		b.WriteString(sequence)
		col += width
	}
	flush()
	return runs
}
