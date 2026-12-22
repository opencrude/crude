// Package fileindex finds safe text window boundaries and counts lines on the file host.
package fileindex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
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
const checkpointGap = 16 << 10

// Scanner finds checkpoints in a file that it reads from the start, one
// chunk after another.
type Scanner struct {
	SetupBytes int    // total cost of emitted rule and reference definitions
	Rule       []byte // unfinished multi-line rule
	RuleStart  int64
	Syntax     Syntax
	Off, Lines int64
	Last       int64 // the offset of the last checkpoint
	Partial    []byte
	Omitted    int64 // bytes after the bounded prefix of an unusually long line
	Fence      byte  // '`', '~' or '$' inside code or math, else 0
	FenceLen   int
	Blank      bool // after a blank line, or at a line start in plain text
	// Depth counts the open brackets of Typst code; Comment marks a Typst
	// block comment that is open.
	Depth   int
	Comment bool
}

// NewScanner returns a scanner at the start of a file.
func NewScanner(syntax Syntax) *Scanner {
	return &Scanner{Syntax: syntax, Blank: true, Last: -checkpointGap}
}

// Feed scans the next chunk and returns the checkpoints in it.
func (s *Scanner) Feed(chunk []byte, out []Checkpoint) []Checkpoint {
	return s.feed(chunk, out, nil)
}

func (s *Scanner) feed(chunk []byte, out []Checkpoint, b *Batch) []Checkpoint {
	if s.Syntax == Plain {
		return s.plain(chunk, out)
	}
	for len(chunk) > 0 {
		i := bytes.IndexByte(chunk, '\n')
		line := chunk
		if i >= 0 {
			line = chunk[:i]
		}
		if i < 0 || len(s.Partial) > 0 {
			// Keep the prefix that can start a fence, but count the entire
			// line. A file with no line feeds must not fill memory.
			n := min(len(line), checkpointGap-len(s.Partial))
			s.Partial = append(s.Partial, line[:n]...)
			s.Omitted += int64(len(line) - n)
			if i < 0 {
				return out
			}
			line = s.Partial
		}
		if b != nil && s.SetupBytes < setupLimit && s.Omitted == 0 {
			s.collect(line, b)
		}
		out = s.scanLine(line, out)
		if b != nil && len(s.Rule) > 0 && s.Depth == 0 && s.Fence == 0 && !s.Comment {
			s.finishRule(b)
		}
		s.Off += s.Omitted
		s.Omitted = 0
		chunk = chunk[i+1:]
		s.Partial = s.Partial[:0]
	}
	return out
}

// plain needs no markup state. Count whole spans between eligible line
// starts, not one call per record (especially costly for short log lines).
func (s *Scanner) plain(chunk []byte, out []Checkpoint) []Checkpoint {
	for len(chunk) > 0 {
		if s.Blank && s.Off-s.Last >= checkpointGap {
			out = append(out, Checkpoint{Offset: s.Off, Line: s.Lines})
			s.Last = s.Off
		}
		n := len(chunk)
		skip := max(0, checkpointGap-1-(s.Off-s.Last))
		if skip < int64(n) {
			if i := bytes.IndexByte(chunk[skip:], '\n'); i >= 0 {
				n = int(skip) + i + 1
			}
		}
		s.Lines += int64(bytes.Count(chunk[:n], []byte{'\n'}))
		s.Off += int64(n)
		s.Blank = chunk[n-1] == '\n'
		chunk = chunk[n:]
	}
	return out
}

// scanLine scans one line without its line feed.
func (s *Scanner) scanLine(line []byte, out []Checkpoint) []Checkpoint {
	if s.Syntax == Typst {
		return s.scanTypst(line, out)
	}
	start := s.Off
	s.Off += int64(len(line)) + 1
	trimmed := bytes.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	blank := len(bytes.TrimSpace(line)) == 0
	if s.Fence == 0 && s.Blank && !blank && indent < 4 && start-s.Last >= checkpointGap {
		out = append(out, Checkpoint{Offset: start, Line: s.Lines})
		s.Last = start
	}
	if indent < 4 {
		switch s.Fence {
		case 0:
			if c, k := fenceOf(trimmed); k > 0 {
				s.Fence, s.FenceLen = c, k
			} else if bytes.Equal(bytes.TrimSpace(trimmed), []byte("$$")) {
				s.Fence, s.FenceLen = '$', 2
			}
		case '$':
			if bytes.HasSuffix(bytes.TrimSpace(trimmed), []byte("$$")) {
				s.Fence = 0
			}
		default:
			if c, k := fenceOf(trimmed); c == s.Fence && k >= s.FenceLen && len(bytes.TrimSpace(trimmed[k:])) == 0 {
				s.Fence = 0
			}
		}
	}
	s.Blank = blank && s.Fence == 0
	s.Lines++
	return out
}

// scanTypst scans a line of Typst. A block starts after a blank line
// where no raw text, comment or bracket is open. Strings and equations are
// not followed, so a bracket inside one counts too: such a file only has
// fewer places to start a part.
func (s *Scanner) scanTypst(line []byte, out []Checkpoint) []Checkpoint {
	start := s.Off
	s.Off += int64(len(line)) + 1
	blank := len(bytes.TrimSpace(line)) == 0
	open := s.Fence != 0 || s.Comment || s.Depth > 0
	if !open && s.Blank && !blank && start-s.Last >= checkpointGap {
		out = append(out, Checkpoint{Offset: start, Line: s.Lines})
		s.Last = start
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case s.Comment:
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				s.Comment = false
				i++
			}
		case s.Fence != 0:
			if k := runOf(line[i:], '`'); k >= s.FenceLen {
				s.Fence = 0
				i += k - 1
			}
		case c == '`':
			if k := runOf(line[i:], '`'); k >= 3 {
				s.Fence, s.FenceLen = '`', k
				i += k - 1
			} else {
				i += k - 1
			}
		case c == '\\':
			i++
		case c == '/' && i+1 < len(line) && line[i+1] == '/':
			i = len(line)
		case c == '/' && i+1 < len(line) && line[i+1] == '*':
			s.Comment = true
			i++
		case c == '(' || c == '[' || c == '{':
			s.Depth++
		case c == ')' || c == ']' || c == '}':
			s.Depth = max(0, s.Depth-1)
		}
	}
	s.Blank = blank && s.Fence == 0 && !s.Comment && s.Depth == 0
	s.Lines++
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

// PageSize is the unit of line counts, independent of the visible text window.
const PageSize = 1 << 20

// Batch contains only sparse geometry and bounded parser state, never file pages.
type Batch struct {
	Tail        []byte // digest of the final sample for growing plain text
	Definitions []Definition
	Next        Scanner
	Points      []Checkpoint
	Ends        []int64 // cumulative newline count after each page
}

// Scan advances a continuation by at most 16 pages. The caller verifies the
// file version around the entire batch. No open file or session is retained.
func Scan(ctx context.Context, r io.ReaderAt, off, size int64, state Scanner) (*Batch, error) {
	if off < 0 || off > size || off%PageSize != 0 && state.Syntax != Plain || state.Syntax > Plain ||
		state.SetupBytes < 0 || state.SetupBytes > setupLimit || len(state.Rule) > setupLimit || state.RuleStart < 0 || state.RuleStart > off ||
		len(state.Partial) > checkpointGap || state.Off < 0 || state.Off > off ||
		state.Omitted < 0 || state.Omitted != off-state.Off-int64(len(state.Partial)) ||
		state.Lines < 0 || state.Lines > state.Off || state.Last < -checkpointGap || state.Last > state.Off ||
		state.FenceLen < 0 || state.FenceLen > PageSize || state.Depth < 0 || int64(state.Depth) > off {
		return nil, errors.New("invalid file index position")
	}
	b := &Batch{Next: state}
	buf := make([]byte, min(int64(PageSize), size-off))
	for off < size && len(b.Ends) < 16 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data := buf[:min(int64(len(buf)), size-off, PageSize-off%PageSize)]
		if _, err := r.ReadAt(data, off); err != nil {
			return nil, err
		}
		b.Points = b.Next.feed(data, b.Points, b)
		b.Ends = append(b.Ends, b.Next.Lines)
		off += int64(len(data))
	}
	if state.Syntax == Plain && off > 0 {
		var tail [4096]byte
		sample := tail[:min(int64(len(tail)), off)]
		if _, err := r.ReadAt(sample, off-int64(len(sample))); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(sample)
		b.Tail = sum[:]
	}
	if off == size && len(b.Next.Partial) > 0 && b.Next.Omitted == 0 && b.Next.SetupBytes < setupLimit {
		b.Next.collect(b.Next.Partial, b)
		if len(b.Next.Rule) > 0 {
			b.Next.finishRule(b)
		}
	}
	return b, nil
}
