package largetext

import (
	"bytes"
	"context"

	"crude/core/coreprotocol"
)

// Checkpoint is the start of a block outside code and math in the file,
// with the zero-based number of its line.
type Checkpoint struct {
	Offset, Line int64
}

// checkpointGap is the least distance between checkpoints.
const checkpointGap = 64 << 10

// Scanner finds checkpoints in a file that it reads from the start, one
// chunk after another.
type Scanner struct {
	off, lines int64
	last       int64 // the offset of the last checkpoint
	partial    []byte
	fence      byte // '`', '~' or '$' inside code or math, else 0
	fenceLen   int
	blank      bool // the line before was blank
}

// NewScanner returns a scanner at the start of a file.
func NewScanner() *Scanner { return &Scanner{blank: true, last: -checkpointGap} }

// Feed scans the next chunk and returns the checkpoints in it.
func (s *Scanner) Feed(chunk []byte, out []Checkpoint) []Checkpoint {
	for len(chunk) > 0 {
		i := bytes.IndexByte(chunk, '\n')
		if i < 0 {
			s.partial = append(s.partial, chunk...)
			return out
		}
		line := chunk[:i]
		if len(s.partial) > 0 {
			s.partial = append(s.partial, line...)
			line = s.partial
		}
		out = s.scanLine(line, out)
		chunk = chunk[i+1:]
		s.partial = s.partial[:0]
	}
	return out
}

// scanLine scans one line without its line feed.
func (s *Scanner) scanLine(line []byte, out []Checkpoint) []Checkpoint {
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
func Index(ctx context.Context, r Reader, path string, external bool, version string, report func(Progress)) {
	s := NewScanner()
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
	}
}
