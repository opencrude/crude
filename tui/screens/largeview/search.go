package largeview

import (
	"context"
	"fmt"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
	"crude/types/usertext"
)

// A clean source can be searched on its owner. Dirty documents search
// their logical pieces so uncommitted changes remain visible to Find.
type searchRun struct {
	cancel context.CancelFunc
	query  string
}

func (s *Screen) stopFind() {
	if s.search != nil {
		s.search.cancel()
		s.search = nil
	}
	s.doc.Find("", true)
	s.findNote = ""
}

func (s *Screen) find(forward bool) {
	s.stopFind()
	s.live.CancelLanding()
	d := s.doc
	if s.query == "" {
		return
	}
	if d.Dirty() || len(s.query) > 64<<10 {
		s.findStatus(d.Find(s.query, forward))
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	run := &searchRun{cancel: cancel, query: s.query}
	s.search = run
	s.findNote = "Searching 0%"
	id, gen, length := s.ID(), s.gen, d.Len()
	req := coreprotocol.FileRangeRequest{Path: d.Path(), External: d.External(), Version: d.Version()}
	a, c := d.Caret()
	at := max(a, c)
	if !forward {
		at = min(a, c)
	}
	go func() {
		defer cancel()
		found := int64(-1)
		var err error
		// Partition candidate match starts, not bytes, so wrap and both
		// directions cover each possible start once, including a split match.
		overlap := int64(len(run.query) - 1)
		count := max(0, length-overlap)
		split := min(at, count)
		if !forward {
			split = max(0, at-overlap)
		}
		spans := [2][2]int64{{split, count}, {0, split}}
		if !forward {
			spans[0], spans[1] = spans[1], spans[0]
		}
		var done int64
		for _, span := range spans {
			for lo, hi := span[0], span[1]; lo < hi && ctx.Err() == nil; {
				n := min(int64(fileindex.SearchBytes), hi-lo)
				req.Offset = lo
				if !forward {
					req.Offset = hi - n
					hi -= n
				} else {
					lo += n
				}
				req.Search = &fileindex.Search{Query: run.query, Backward: !forward, End: req.Offset + n + overlap}
				var result coreprotocol.FileRange
				result, err = s.files.ReadFileRange(ctx, req)
				if err == nil && (result.Version != req.Version || result.Total != length || result.Match != -1 && (result.Match < req.Offset || result.Match >= req.Offset+n)) {
					err = fmt.Errorf("invalid file search result")
				}
				if err != nil {
					break
				}
				found = result.Match
				if found >= 0 {
					break
				}
				done += n
				if done < count {
					s.send(Msg{ID: id, gen: gen, search: run, percent: int(float64(done) * 100 / float64(count))})
				}
			}
			if err != nil || found >= 0 {
				break
			}
		}
		if ctx.Err() == nil {
			s.send(Msg{ID: id, gen: gen, search: run, percent: 100, page: found, err: err})
		}
	}()
}

func (s *Screen) applyFind(msg Msg) bool {
	if msg.search != s.search || !s.finding {
		return false
	}
	if msg.percent < 100 {
		s.findNote = fmt.Sprintf("Searching %d%%", msg.percent)
		return true
	}
	s.stopFind()
	switch {
	case msg.err != nil:
		s.findNote = usertext.ReasonOr(msg.err, "Could not search this file")
	case msg.page < 0:
		s.findNote = "No match"
	case !s.doc.Dirty():
		s.doc.JumpSelect(msg.page, msg.page+int64(len(msg.search.query)))
		s.live.CenterLanding()
		s.pump()
	}
	return true
}
