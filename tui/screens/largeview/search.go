package largeview

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
	"crude/tui/largetext"
	"crude/tui/ui"
	"crude/types/usertext"
)

// A clean source can be searched on its owner. Dirty documents search
// their logical pieces so uncommitted changes remain visible to Find.
type searchRun struct {
	cancel    context.CancelFunc
	query     string
	matchCase bool
}

// largeFind is the search of the Find window. A file of this size is not
// searched as a whole: each step reads on to the next match and selects it, so
// the window says where in the file the match is, not how many there are.
type largeFind struct {
	query ui.FindQuery
	open  bool
	from  int64 // where typing searches from: the caret when Find opened
	// stepping reports a search of a changed document (largetext.Doc.FindStep).
	stepping bool
	found    bool
	note     string // what stands in place of the match
}

var _ ui.FindTarget = (*Screen)(nil)

// openFind asks the shell for the Find window.
func openFind() ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: ui.ActionOpenFind}}
}

// FindTitle names the file.
func (s *Screen) FindTitle() string { return filepath.Base(s.doc.Path()) }

// FindQuery is the last search in this file.
func (s *Screen) FindQuery() ui.FindQuery { return s.find.query }

// SelectedText starts a search with a selected word.
func (s *Screen) SelectedText() string {
	if sel, ok := s.doc.Selection(); ok && !strings.Contains(sel, "\n") && len(sel) < 200 {
		return sel
	}
	return ""
}

// SetFind goes to the first match from where Find opened.
func (s *Screen) SetFind(q ui.FindQuery) {
	f := &s.find
	if f.open && f.query.Text == q.Text && f.query.CaseSensitive == q.CaseSensitive {
		return
	}
	if !f.open {
		a, c := s.doc.Caret()
		f.open, f.from = true, min(a, c)
	}
	f.query = q
	s.findFrom(f.from, true)
}

// StepFind goes to the next or the previous match and wraps at the ends.
func (s *Screen) StepFind(forward bool) {
	a, c := s.doc.Caret()
	at := max(a, c)
	if !forward {
		at = min(a, c)
	}
	s.findFrom(at, forward)
}

// CloseFind stops the search. Its last match stays selected.
func (s *Screen) CloseFind() {
	s.stopFind()
	s.find.open = false
}

// FindState says where the match is, or how far the search is.
func (s *Screen) FindState() ui.FindState {
	state := ui.FindState{Current: -1, Plain: true, Status: s.find.note}
	if s.find.stepping {
		state.Status = "Searching…"
	}
	if s.find.found {
		a, c := s.doc.Caret()
		state.Count, state.Current = 1, 0
		state.Status = fmt.Sprintf("At %d%%", min(a, c)*100/max(1, s.doc.Len()))
	}
	return state
}

func (s *Screen) stopFind() {
	if s.search != nil {
		s.search.cancel()
		s.search = nil
	}
	s.doc.Find("", false, 0, true)
	s.find.note, s.find.found, s.find.stepping = "", false, false
}

func (s *Screen) findStatus(st largetext.FindStatus) {
	s.find.stepping, s.find.found = st == largetext.FindRunning, st == largetext.FindFound
}

func (s *Screen) findFrom(at int64, forward bool) {
	s.stopFind()
	s.live.CancelLanding()
	defer s.pump()
	d, query := s.doc, s.find.query
	if query.Text == "" {
		return
	}
	if d.Dirty() || len(query.Text) > 64<<10 {
		s.findStatus(d.Find(query.Text, query.CaseSensitive, at, forward))
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	run := &searchRun{cancel: cancel, query: query.Text, matchCase: query.CaseSensitive}
	s.search = run
	s.find.note = "Searching…"
	id, gen, length := s.ID(), s.gen, d.Len()
	req := coreprotocol.FileRangeRequest{Path: d.Path(), External: d.External(), Version: d.Version()}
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
				req.Search = &fileindex.Search{Query: run.query, Backward: !forward, MatchCase: run.matchCase, End: req.Offset + n + overlap}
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
	if msg.search != s.search {
		return false
	}
	if msg.percent < 100 {
		s.find.note = fmt.Sprintf("Searched %d%%", msg.percent)
		return true
	}
	s.stopFind()
	switch {
	case msg.err != nil:
		s.find.note = usertext.ReasonOr(msg.err, "Could not search this file")
	case msg.page < 0: // the window says that there is no result
	case !s.doc.Dirty():
		s.find.found = true
		s.doc.JumpSelect(msg.page, msg.page+int64(len(msg.search.query)))
		s.live.CenterLanding()
		s.pump()
	}
	return true
}
