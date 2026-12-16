package largetext

import (
	"crude/core/coreprotocol"
)

// ErrChanged is the error of a document whose file changed on the disk.
var ErrChanged error = Message("The file changed on the disk. Close it and open it again.")

// ErrTooMuchNew is the error of a save with more new text than one save
// can send.
var ErrTooMuchNew error = Message("The changes are too large to save at one time. Save after fewer changes.")

// Save is a save that runs. The owner sends Request and gives the result
// back to Saved.
type Save struct {
	Request coreprotocol.FileSpliceRequest
	pieces  []piece
	edits   uint64
}

// StartSave makes the request that saves the text. Undo steps that need
// text of the old file keep a copy of that text when it is in memory;
// older steps are dropped.
func (d *Doc) StartSave() (*Save, error) {
	if d.saving || d.stale {
		return nil, ErrBusy
	}
	if d.err != nil {
		return nil, d.err
	}
	req := coreprotocol.FileSpliceRequest{Path: d.path, External: d.external, Version: d.version}
	data := 0
	for _, p := range d.pieces {
		if p.add {
			data += int(p.n)
		}
	}
	if data > coreprotocol.MaxSpliceData {
		return nil, ErrTooMuchNew
	}
	for _, p := range d.pieces {
		if p.add {
			chunk := d.add[p.off : p.off+p.n]
			if n := len(req.Pieces); n > 0 && req.Pieces[n-1].Length == 0 {
				req.Pieces[n-1].Data = append(req.Pieces[n-1].Data, chunk...)
				continue
			}
			req.Pieces = append(req.Pieces, coreprotocol.FileSplicePiece{Data: append([]byte(nil), chunk...)})
			continue
		}
		req.Pieces = append(req.Pieces, coreprotocol.FileSplicePiece{Offset: p.off, Length: p.n})
	}
	if len(req.Pieces) > coreprotocol.MaxSplicePieces {
		return nil, ErrTooMuchNew
	}
	d.keepHistory()
	d.saving = true
	return &Save{Request: req, pieces: d.pieces, edits: d.edits}, nil
}

// keepHistory copies the old-file text that undo steps need, and that the
// text no longer holds, into the added text.
func (d *Doc) keepHistory() {
	live := d.pieces
	keep := func(steps []state) []state {
		for i := len(steps) - 1; i >= 0; i-- {
			out, ok := d.detach(steps[i].pieces, live)
			if !ok {
				return steps[i+1:]
			}
			steps[i].pieces = out
		}
		return steps
	}
	d.undo = keep(d.undo)
	d.redo = keep(d.redo)
}

// detach rewrites the old-file runs of pieces that live does not hold as
// added text. It fails when that text is not in memory.
func (d *Doc) detach(pieces, live []piece) ([]piece, bool) {
	var out []piece
	for _, p := range pieces {
		if p.add {
			out = append(out, p)
			continue
		}
		for _, r := range splitHeld(p, live) {
			if r.held {
				out = append(out, r.piece)
				continue
			}
			data, ok := d.cached(r.off, r.off+r.n)
			if !ok {
				return nil, false
			}
			out = append(out, piece{add: true, off: int64(len(d.add)), n: r.n})
			d.add = append(d.add, data...)
		}
	}
	return mergePieces(out), true
}

// cached reads the file from s to e out of the pages in memory only.
func (d *Doc) cached(s, e int64) ([]byte, bool) {
	out := make([]byte, 0, e-s)
	for p := s - s%PageSize; p < e; p += PageSize {
		pg := d.pages[p]
		if pg == nil {
			return nil, false
		}
		lo, hi := max(s, p)-p, min(e, p+int64(len(pg.data)))-p
		if lo >= hi {
			return nil, false
		}
		out = append(out, pg.data[lo:hi]...)
	}
	return out, true
}

type heldRun struct {
	piece
	held bool
}

// splitHeld splits a piece into the runs that a run of the same kind in
// live also holds and the runs that it does not.
func splitHeld(p piece, live []piece) []heldRun {
	var out []heldRun
	at, end := p.off, p.off+p.n
	for at < end {
		next, held := end, false
		for _, l := range live {
			if l.add != p.add {
				continue
			}
			if at >= l.off && at < l.off+l.n {
				held, next = true, min(end, l.off+l.n)
				break
			}
			if l.off > at && l.off < next {
				next = l.off
			}
		}
		out = append(out, heldRun{piece{add: p.add, off: at, n: next - at}, held})
		at = next
	}
	return out
}

// Saved takes the result of a save. On success the saved text is the new
// file: every piece that the save wrote now points into it.
func (d *Doc) Saved(s *Save, res coreprotocol.FileSpliceResult, err error) error {
	d.saving = false
	if err != nil {
		return err
	}
	// Each saved piece is now at its text offset in the new file.
	type seg struct {
		piece
		at int64
	}
	var segs []seg
	pos := int64(0)
	for _, p := range s.pieces {
		segs = append(segs, seg{piece: p, at: pos})
		pos += p.n
	}
	remap := func(pieces []piece) []piece {
		var out []piece
		for _, p := range pieces {
			at, end := p.off, p.off+p.n
			for at < end {
				next, mapped := end, int64(-1)
				for _, g := range segs {
					if g.add != p.add {
						continue
					}
					if at >= g.off && at < g.off+g.n {
						next, mapped = min(end, g.off+g.n), g.at+at-g.off
						break
					}
					if g.off > at && g.off < next {
						next = g.off
					}
				}
				if mapped >= 0 {
					out = append(out, piece{off: mapped, n: next - at})
				} else {
					out = append(out, piece{add: p.add, off: at, n: next - at})
				}
				at = next
			}
		}
		return mergePieces(out)
	}
	for i := range d.undo {
		d.undo[i].pieces = remap(d.undo[i].pieces)
	}
	for i := range d.redo {
		d.redo[i].pieces = remap(d.redo[i].pieces)
	}
	d.pieces = remap(d.pieces)
	d.version, d.size = res.Version, res.Total
	clear(d.pages)
	clear(d.wanted)
	clear(d.inflight)
	d.index = nil
	if d.edits == s.edits {
		d.savedEdits = d.edits
	}
	return nil
}
