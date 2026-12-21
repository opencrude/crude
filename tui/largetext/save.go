package largetext

import (
	"context"
	"slices"
	"sort"

	"crude/core/coreprotocol"
)

// ErrChanged is the error of a document whose file changed on the disk.
var ErrChanged error = Message("The file changed on disk. Keep this tab open and copy your edits.")

// ErrSaveFirst refuses an edit before it can exceed the atomic save budget.
var ErrSaveFirst error = Message("Save your changes first. Paste up to 48 MiB at a time.")

// Each edit can split one run and insert one more. Count live additions
// only when the append arena (which includes undo) reaches the limit.
func (d *Doc) fitsSave(inserted int64, edits int) bool {
	if len(d.pieces)+2*edits > coreprotocol.MaxSplicePieces {
		return false
	}
	if int64(len(d.add))+inserted <= coreprotocol.MaxSpliceData {
		return true
	}
	for _, p := range d.pieces {
		if p.add {
			inserted += p.n
		}
	}
	return inserted <= coreprotocol.MaxSpliceData
}

// ErrTooMuchNew is the error of a save with more new text than one save
// can send.
var ErrTooMuchNew error = Message("The changes are too large to save at one time. Save after fewer changes.")

// Writer commits a versioned splice on the core host.
type Writer interface {
	SpliceFile(context.Context, coreprotocol.FileSpliceRequest) (coreprotocol.FileSpliceResult, error)
}

// Save freezes a document for a single call to Write on a worker. The UI
// can still scroll and evict pages. No piece list or page data is mutable.
type Save struct {
	request    coreprotocol.FileSpliceRequest
	pieces     []piece
	pages      map[int64][]byte
	add        []byte
	undo, redo []state
}

// StartSave takes only references to immutable bytes. The worker replaces
// the piece lists on its own copies of the undo and redo stacks.
func (d *Doc) StartSave() (*Save, error) {
	if d.Saving() || d.stale || d.seek != nil {
		return nil, ErrBusy
	}
	if d.err != nil {
		return nil, d.err
	}
	s := &Save{
		request: coreprotocol.FileSpliceRequest{Path: d.path, External: d.external, Version: d.version},
		pieces:  d.pieces, add: d.add, pages: make(map[int64][]byte, len(d.pages)),
		undo: slices.Clone(d.undo), redo: slices.Clone(d.redo),
	}
	for off, pg := range d.pages {
		s.pages[off] = pg.data
	}
	d.saving = s
	d.joinable = false
	return s, nil
}

// savedSpan maps a range in one source (old file or inserted bytes) to
// its new file offset. Insertions need not be in the order they were made.
type savedSpan struct{ start, end, at int64 }

// Write prepares the splice and the replacement history off the UI thread.
// A cancelled or failed write never changes the document's history.
func (s *Save) Write(ctx context.Context, w Writer) (coreprotocol.FileSpliceResult, error) {
	var zero coreprotocol.FileSpliceResult
	var disk, added []savedSpan
	var data, pos int64
	req := s.request
	for _, p := range s.pieces {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		span := savedSpan{p.off, p.off + p.n, pos}
		pos += p.n
		if p.add {
			data += p.n
			if data > coreprotocol.MaxSpliceData {
				return zero, ErrTooMuchNew
			}
			added = append(added, span)
			if n := len(req.Pieces); n == 0 || req.Pieces[n-1].Length > 0 {
				req.Pieces = append(req.Pieces, coreprotocol.FileSplicePiece{})
			}
			last := &req.Pieces[len(req.Pieces)-1]
			last.Data = append(last.Data, s.add[span.start:span.end]...)
		} else {
			disk = append(disk, span)
			req.Pieces = append(req.Pieces, coreprotocol.FileSplicePiece{Offset: p.off, Length: p.n})
		}
		if len(req.Pieces) > coreprotocol.MaxSplicePieces {
			return zero, ErrTooMuchNew
		}
	}
	slices.SortFunc(added, func(a, b savedSpan) int { return cmp64(a.start, b.start) })
	missing := make(map[piece]int64)
	for _, stack := range []*[]state{&s.undo, &s.redo} {
		for i := len(*stack) - 1; i >= 0; i-- {
			if err := ctx.Err(); err != nil {
				return zero, err
			}
			step := &(*stack)[i]
			rebased, ok := s.remap(step.pieces, disk, added, missing)
			if !ok {
				// An uncached deletion is recoverable only before commit.
				clear((*stack)[:i+1])
				*stack = (*stack)[i+1:]
				break
			}
			step.pieces = rebased
		}
	}
	s.retain(missing)
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return w.SpliceFile(ctx, req)
}

// remap splits a history piece only at saved boundaries. A missing run gets
// a temporary ID until retain assigns its offset in the new add buffer.
func (s *Save) remap(pieces []piece, disk, added []savedSpan, missing map[piece]int64) ([]piece, bool) {
	out := make([]piece, 0, len(pieces))
	for _, p := range pieces {
		spans := disk
		if p.add {
			spans = added
		}
		at, end := p.off, p.off+p.n
		i := sort.Search(len(spans), func(i int) bool { return spans[i].end > at })
		for at < end {
			if i < len(spans) && spans[i].start <= at {
				g := spans[i]
				next := min(end, g.end)
				out = append(out, piece{off: g.at + at - g.start, n: next - at})
				at = next
				i++
				continue
			}
			next := end
			if i < len(spans) {
				next = min(next, spans[i].start)
			}
			run := piece{add: p.add, off: at, n: next - at}
			id, ok := missing[run]
			if !ok {
				if !p.add && !s.cached(at, next) {
					return nil, false
				}
				id = int64(len(missing))
				missing[run] = id
			}
			out = append(out, piece{add: true, off: id, n: run.n})
			at = next
		}
	}
	return out, true
}

func (s *Save) cached(start, end int64) bool {
	for start < end {
		base := start - start%PageSize
		next := base + int64(len(s.pages[base]))
		if next <= start {
			return false
		}
		start = next
	}
	return true
}

// retain copies the union of deleted ranges, not another copy of each
// overlapping deletion per edit. Bytes now on disk need no memory here.
func (s *Save) retain(missing map[piece]int64) {
	runs := make([]piece, 0, len(missing))
	for p := range missing {
		runs = append(runs, p)
	}
	slices.SortFunc(runs, func(a, b piece) int {
		if a.add != b.add {
			if a.add {
				return 1
			}
			return -1
		}
		return cmp64(a.off, b.off)
	})
	offsets := make([]int64, len(runs))
	var buf []byte
	var end int64
	for i, p := range runs {
		if i == 0 || p.add != runs[i-1].add || p.off > end {
			end = p.off
		}
		offsets[missing[p]] = int64(len(buf)) - (end - p.off)
		for end < p.off+p.n {
			base, src := int64(0), s.add
			if !p.add {
				base = end - end%PageSize
				src = s.pages[base]
			}
			next := min(p.off+p.n, base+int64(len(src)))
			buf = append(buf, src[end-base:next-base]...)
			end = next
		}
	}
	s.add = buf
	for _, stack := range [][]state{s.undo, s.redo} {
		for i := range stack {
			pieces := stack[i].pieces
			for j, p := range pieces {
				if p.add {
					pieces[j].off = offsets[p.off]
				}
			}
			stack[i].pieces = mergePieces(pieces)
		}
	}
}

// Saved publishes only the current worker's successful result. A failure
// leaves even uncached ranges available to Undo against the original file.
func (d *Doc) Saved(s *Save, res coreprotocol.FileSpliceResult, err error) error {
	if s == nil || d.saving != s {
		return ErrBusy
	}
	d.saving = nil
	if err != nil {
		return err
	}
	d.undo, d.redo, d.add = s.undo, s.redo, s.add
	d.pieces = nil
	if res.Total > 0 {
		d.pieces = []piece{{n: res.Total}}
	}
	d.err = nil // a read of the previous version can race the commit
	d.version, d.size = res.Version, res.Total
	clear(d.pages)
	clear(d.wanted)
	clear(d.inflight)
	d.index, d.ends = nil, nil
	d.resume = Continuation{}
	if len(d.definitions) > 0 {
		d.definitions = nil
		d.rev++
	}
	// Scrolling can request a new part during Save. Reissue those reads
	// against the new file; old worker results carry the prior generation.
	d.refresh()
	return nil
}
