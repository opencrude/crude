package largetext

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"slices"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
)

// Supported window syntaxes.
const (
	Markdown = fileindex.Markdown
	Typst    = fileindex.Typst
	Plain    = fileindex.Plain
)

// Reader reads a range of a file.
type Reader interface {
	ReadFileRange(ctx context.Context, in coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error)
}

// Progress is a report of an index that runs.
type Progress struct {
	resume      Continuation
	Definitions []fileindex.Definition
	Ends        []int64
	Points      []fileindex.Checkpoint // the new checkpoints since the last report
	Scanned     int64
	Done        bool
	Err         error
}

// Index reads a file from the start and reports its checkpoints. It stops
// when ctx ends or the file changes.
func Index(ctx context.Context, r Reader, path string, external bool, version string, syntax fileindex.Syntax, report func(Progress)) {
	Continuation{}.Index(ctx, r, path, external, version, syntax, report)
}

// Continuation contains navigation metadata only. Never reuse old cached
// pages, selections or edit history when a file grows.
type Continuation struct {
	next   *fileindex.Scanner
	tail   []byte
	points []fileindex.Checkpoint
	ends   []int64
}

// Continuation snapshots just the last published prefix of an appendable log.
func (d *Doc) Continuation() Continuation {
	if d.syntax != Plain || d.resume.next == nil || d.Dirty() {
		return Continuation{}
	}
	c := d.resume
	c.points = d.index
	c.ends = d.ends
	return c
}

// Continue checks the prior scan boundary on the new revision. A changed
// sample restarts from zero. The first page is checked by the reload owner.
func (d *Doc) Continue(ctx context.Context, r Reader, c Continuation) {
	if c.next == nil || c.next.Off <= 0 || c.next.Off >= d.size || len(c.tail) != sha256.Size {
		return
	}
	n := min(int64(4096), c.next.Off)
	got, err := r.ReadFileRange(ctx, coreprotocol.FileRangeRequest{Path: d.path, External: d.external, Version: d.version, Offset: c.next.Off - n, Limit: int(n)})
	if err != nil || got.Version != d.version || got.Total != d.size {
		return
	}
	sum := sha256.Sum256(got.Data)
	if !bytes.Equal(sum[:], c.tail) {
		return
	}
	d.index = slices.Clip(c.points)
	pages := c.next.Off / PageSize
	d.ends = c.ends[:pages:pages]
	d.resume = Continuation{next: c.next, tail: c.tail}
}

// Index advances from the retained host cursor, or starts a fresh scan.
func (c Continuation) Index(ctx context.Context, r Reader, path string, external bool, version string, syntax fileindex.Syntax, report func(Progress)) {
	state := c.next
	var off int64
	if state == nil {
		state = fileindex.NewScanner(syntax)
	} else {
		off = state.Off
	}
	for ctx.Err() == nil {
		got, err := r.ReadFileRange(ctx, coreprotocol.FileRangeRequest{Path: path, External: external, Offset: off, Version: version, Index: state})
		b := got.Index
		if err == nil && (b == nil || got.Version != version || got.Offset != off || got.Total < off || len(b.Ends) > 16 || len(b.Ends) == 0 && got.Total != off) {
			err = errors.New("missing file index data")
		}
		if err != nil {
			report(Progress{Scanned: off, Err: err, Done: true})
			return
		}
		off = min(got.Total, off-off%PageSize+int64(len(b.Ends))*PageSize)
		report(Progress{resume: Continuation{next: &b.Next, tail: b.Tail}, Definitions: b.Definitions, Points: b.Points, Ends: b.Ends, Scanned: off, Done: off == got.Total})
		if off == got.Total {
			return
		}
		state = &b.Next
	}
}

// AddCheckpoints takes checkpoints that an index of this version found.
func (d *Doc) AddCheckpoints(version string, points []fileindex.Checkpoint) {
	if version == d.version {
		d.index = append(d.index, points...)
		if !d.lineKnown {
			d.startLine, d.lineKnown = d.lineAt(d.start, d.text)
		}
	}
}

// Definitions returns the immutable setup discovered in this disk revision.
func (d *Doc) Definitions() []fileindex.Definition { return d.definitions }
