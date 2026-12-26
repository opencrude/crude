package largetext

import (
	"bytes"
	"fmt"
	"slices"
	"unicode/utf8"

	"crude/text/fileindex"
)

// lineSeek walks the logical pieces, not the unedited disk file. Whole
// pages are skipped with the host's cumulative counts. Only edit boundaries,
// the destination page and inserted text need to be inspected here.
type lineSeek struct {
	line, column         int64
	at, seen, pieceStart int64
	piece                int
}

// AddIndex publishes a batch in source order. The scanner can finish while
// edits are being made: page counts always refer to the unchanged disk runs.
func (d *Doc) AddIndex(version string, p Progress) {
	if version != d.version {
		return
	}
	if len(p.Definitions) > 0 {
		d.definitions = append(d.definitions, p.Definitions...)
		d.rev++
	}
	if p.Err == nil && d.syntax == Plain {
		d.resume = p.resume
	}
	d.ends = append(d.ends, p.Ends...)
	d.AddCheckpoints(version, p.Points)
	if p.Err != nil {
		d.seek = nil
	}
}

// Lines reports the exact line count when the disk index covers the text.
func (d *Doc) Lines() (int64, bool) {
	if d.Dirty() || int64(len(d.ends))*PageSize < d.size {
		return 0, false
	}
	if len(d.ends) == 0 {
		return 1, true
	}
	return d.ends[len(d.ends)-1] + 1, true
}

// SeekLine starts a zero-based line and character jump, without moving the
// caret until the target is known. A subsequent navigation supersedes it.
func (d *Doc) SeekLine(line, column int64) error {
	if line < 0 || column < 0 || d.stale || d.Saving() {
		return ErrBusy
	}
	if d.err != nil {
		return d.err
	}
	d.CancelReach()
	d.seek = &lineSeek{line: line, column: column}
	return d.AdvanceSeek()
}

// AdvanceSeek takes a bounded step after a page, scan or continuation.
func (d *Doc) AdvanceSeek() error {
	q := d.seek
	if q == nil {
		return nil
	}
	if d.err != nil {
		d.seek = nil
		return d.err
	}
	budget := int64(128 << 10)
	for steps := 0; steps < 128 && budget > 0; steps++ {
		if q.at >= d.length || q.seen == q.line && q.column == 0 {
			d.seek = nil
			if q.seen != q.line {
				return Message(fmt.Sprintf("This file has %d lines.", q.seen+1))
			}
			d.pivot = &fileindex.Checkpoint{Offset: q.at, Line: q.line}
			d.Jump(q.at)
			return nil
		}
		p := d.pieces[q.piece]
		end := q.pieceStart + p.n
		if q.at == end {
			q.piece++
			q.pieceStart = end
			continue
		}
		file := p.off + q.at - q.pieceStart
		n := min(budget, end-q.at)
		if !p.add {
			n = min(n, PageSize-file%PageSize)
			if q.seen < q.line && file%PageSize == 0 && end-q.at >= PageSize {
				page := file / PageSize
				if page >= int64(len(d.ends)) {
					// The index will wake this seek. A near jump can already
					// use the first page without a remote round trip.
					if d.pages[file] == nil {
						return nil
					}
				} else {
					var before int64
					if page > 0 {
						before = d.ends[page-1]
					}
					upper := min(int64(len(d.ends)), page+(end-q.at)/PageSize)
					goal := q.line - q.seen
					if d.ends[upper-1]-before >= goal {
						i, _ := slices.BinarySearch(d.ends[page:upper], before+goal)
						upper = page + int64(i)
					}
					if upper > page {
						q.at += (upper - page) * PageSize
						q.seen += d.ends[upper-1] - before
						continue
					}
				}
			}
		}
		var part []byte
		if p.add {
			part = d.add[file : file+n]
		} else if pg := d.pages[file-file%PageSize]; pg != nil {
			part = pg.data[file%PageSize : file%PageSize+n]
		} else {
			d.fileBytes(nil, file, file+1)
			return nil
		}
		budget -= n
		if q.seen < q.line {
			if count := int64(bytes.Count(part, newline)); count < q.line-q.seen {
				q.seen += count
				q.at += n
				continue
			}
			for q.seen < q.line {
				k := bytes.IndexByte(part, '\n') + 1
				part = part[k:]
				q.at += int64(k)
				q.seen++
			}
		}
		for _, c := range part {
			if c == '\n' || c == '\r' {
				q.column = 0
				break
			}
			if utf8.RuneStart(c) {
				if q.column == 0 {
					break
				}
				q.column--
			}
			q.at++
		}
		// A column at a page edge may end inside a multi-byte character.
		if q.column == 0 && q.at < d.length {
			for q.at < d.length {
				b, ok := d.Read(q.at, q.at+1)
				if !ok {
					return nil
				}
				if utf8.RuneStart(b[0]) {
					break
				}
				q.at++
			}
		}
	}
	if d.notify != nil {
		d.notify()
	}
	return nil
}

// SeekingLine reports whether a source line jump needs more index or page data.
func (d *Doc) SeekingLine() bool { return d.seek != nil }

// PendingSeek returns the line and column of a jump that still looks for its
// line, so that a reload of the file can start it again.
func (d *Doc) PendingSeek() (line, column int64, ok bool) {
	if d.seek == nil {
		return 0, 0, false
	}
	return d.seek.line, d.seek.column, true
}
