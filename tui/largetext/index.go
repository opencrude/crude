package largetext

import (
	"bytes"
	"context"

	"crude/core/coreprotocol"
)

// Syntax is how the blocks of a file start, which decides where a part of
// it can start.
type Syntax uint8

const (
	// Markdown blocks start after a blank line outside fenced code and
	// math.
	Markdown Syntax = iota
	// Typst blocks start after a blank line outside raw text, comments and
	// brackets.
	Typst
	// Plain text and source code start a part at any line.
	Plain
)

// Checkpoint is the start of a block in the file, outside code and math,
// with the zero-based number of its line.
type Checkpoint struct {
	Offset, Line int64
}

// checkpointGap is the least distance between checkpoints.
const checkpointGap = partSize / 8

// Scanner finds checkpoints in a file that it reads from the start, one
// chunk after another.
type Scanner struct {
	syntax     Syntax
	off, lines int64
	last       int64 // the offset of the last checkpoint
	partial    []byte
	omitted    int64 // bytes after the bounded prefix of an unusually long line
	fence      byte  // '`', '~' or '$' inside code or math, else 0
	fenceLen   int
	blank      bool // the line before was blank
	// depth counts the open brackets of Typst code; comment marks a Typst
	// block comment that is open.
	depth   int
	comment bool
}

// NewScanner returns a scanner at the start of a file.
func NewScanner(syntax Syntax) *Scanner {
	return &Scanner{syntax: syntax, blank: true, last: -checkpointGap}
}

// Feed scans the next chunk and returns the checkpoints in it.
func (s *Scanner) Feed(chunk []byte, out []Checkpoint) []Checkpoint {
	for len(chunk) > 0 {
		i := bytes.IndexByte(chunk, '\n')
		line := chunk
		if i >= 0 {
			line = chunk[:i]
		}
		if i < 0 || len(s.partial) > 0 {
			// Keep the prefix that can start a fence, but count the entire
			// line. A file with no line feeds must not fill memory.
			n := min(len(line), checkpointGap-len(s.partial))
			s.partial = append(s.partial, line[:n]...)
			s.omitted += int64(len(line) - n)
			if i < 0 {
				return out
			}
			line = s.partial
		}
		out = s.scanLine(line, out)
		s.off += s.omitted
		s.omitted = 0
		chunk = chunk[i+1:]
		s.partial = s.partial[:0]
	}
	return out
}

// scanLine scans one line without its line feed.
func (s *Scanner) scanLine(line []byte, out []Checkpoint) []Checkpoint {
	switch s.syntax {
	case Plain:
		if s.off-s.last >= checkpointGap {
			out = append(out, Checkpoint{Offset: s.off, Line: s.lines})
			s.last = s.off
		}
		s.off += int64(len(line)) + 1
		s.lines++
		return out
	case Typst:
		return s.scanTypst(line, out)
	}
	start := s.off
	s.off += int64(len(line)) + 1
	trimmed := bytes.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	blank := len(bytes.TrimSpace(line)) == 0
	if s.fence == 0 && s.blank && !blank && indent < 4 && start-s.last >= checkpointGap {
		out = append(out, Checkpoint{Offset: start, Line: s.lines})
		s.last = start
	}
	if indent < 4 {
		switch s.fence {
		case 0:
			if c, k := fenceOf(trimmed); k > 0 {
				s.fence, s.fenceLen = c, k
			} else if bytes.Equal(bytes.TrimSpace(trimmed), []byte("$$")) {
				s.fence, s.fenceLen = '$', 2
			}
		case '$':
			if bytes.HasSuffix(bytes.TrimSpace(trimmed), []byte("$$")) {
				s.fence = 0
			}
		default:
			if c, k := fenceOf(trimmed); c == s.fence && k >= s.fenceLen && len(bytes.TrimSpace(trimmed[k:])) == 0 {
				s.fence = 0
			}
		}
	}
	s.blank = blank && s.fence == 0
	s.lines++
	return out
}

// scanTypst scans a line of Typst. A block starts after a blank line
// where no raw text, comment or bracket is open. Strings and equations are
// not followed, so a bracket inside one counts too: such a file only has
// fewer places to start a part.
func (s *Scanner) scanTypst(line []byte, out []Checkpoint) []Checkpoint {
	start := s.off
	s.off += int64(len(line)) + 1
	blank := len(bytes.TrimSpace(line)) == 0
	open := s.fence != 0 || s.comment || s.depth > 0
	if !open && s.blank && !blank && start-s.last >= checkpointGap {
		out = append(out, Checkpoint{Offset: start, Line: s.lines})
		s.last = start
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case s.comment:
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				s.comment = false
				i++
			}
		case s.fence != 0:
			if k := runOf(line[i:], '`'); k >= s.fenceLen {
				s.fence = 0
				i += k - 1
			}
		case c == '`':
			if k := runOf(line[i:], '`'); k >= 3 {
				s.fence, s.fenceLen = '`', k
				i += k - 1
			} else {
				i += k - 1
			}
		case c == '\\':
			i++
		case c == '/' && i+1 < len(line) && line[i+1] == '/':
			i = len(line)
		case c == '/' && i+1 < len(line) && line[i+1] == '*':
			s.comment = true
			i++
		case c == '(' || c == '[' || c == '{':
			s.depth++
		case c == ')' || c == ']' || c == '}':
			s.depth = max(0, s.depth-1)
		}
	}
	s.blank = blank && s.fence == 0 && !s.comment && s.depth == 0
	s.lines++
	return out
}

// runOf is how many times c repeats at the start of b.
func runOf(b []byte, c byte) int {
	k := 0
	for k < len(b) && b[k] == c {
		k++
	}
	return k
}

// fenceOf returns the fence character and length that a line opens with.
func fenceOf(line []byte) (byte, int) {
	if len(line) < 3 || line[0] != '`' && line[0] != '~' {
		return 0, 0
	}
	c := line[0]
	k := 0
	for k < len(line) && line[k] == c {
		k++
	}
	if k < 3 || c == '`' && bytes.IndexByte(line[k:], '`') >= 0 {
		return 0, 0
	}
	return c, k
}

// Reader reads a range of a file.
type Reader interface {
	ReadFileRange(ctx context.Context, in coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error)
}

// Progress is a report of an index that runs.
type Progress struct {
	Points  []Checkpoint // the new checkpoints since the last report
	Scanned int64
	Done    bool
	Err     error
}

// Index reads a file from the start and reports its checkpoints. It stops
// when ctx ends or the file changes.
func Index(ctx context.Context, r Reader, path string, external bool, version string, syntax Syntax, report func(Progress)) {
	s := NewScanner(syntax)
	var off int64
	var points []Checkpoint
	for {
		if err := ctx.Err(); err != nil {
			return
		}
		got, err := r.ReadFileRange(ctx, coreprotocol.FileRangeRequest{Path: path, External: external, Offset: off, Limit: PageSize, Version: version})
		if err != nil {
			report(Progress{Scanned: off, Err: err, Done: true})
			return
		}
		points = s.Feed(got.Data, points)
		off += int64(len(got.Data))
		done := len(got.Data) == 0 || off >= got.Total
		if done || len(points) >= 256 || off%(16*PageSize) == 0 {
			report(Progress{Points: points, Scanned: off, Done: done})
			points = nil
		}
		if done {
			return
		}
	}
}

// AddCheckpoints takes checkpoints that an index of this version found.
func (d *Doc) AddCheckpoints(version string, points []Checkpoint) {
	if version == d.version {
		d.index = append(d.index, points...)
		if !d.lineKnown {
			d.startLine, d.lineKnown = d.lineAt(d.start, d.text)
		}
	}
}
