package largeview

import (
	"errors"
	"time"

	"crude/core/coreprotocol"
	"crude/tui/largetext"
	"crude/types/usertext"
	"crude/workspace/fileio"
)

func fileChanged(err error) bool {
	fault, ok := errors.AsType[*coreprotocol.Fault](err)
	return errors.Is(err, largetext.ErrChanged) || ok && fault.Code == coreprotocol.FaultFileChanged
}

// CheckDisk samples metadata for the active tab only. External paths and
// ignored logs need not be covered by the project watcher.
func (s *Screen) CheckDisk(now time.Time) {
	if !s.refreshing && !now.Before(s.nextCheck) {
		s.nextCheck = now.Add(2 * time.Second)
		s.Refresh()
	}
}

// Refresh coalesces a stream of watcher events without waiting for a quiet
// file. A write racing the read causes another sample, not a stale commit.
func (s *Screen) Refresh() {
	if s.refreshing {
		s.refreshAgain = true
		return
	}
	if s.ctx.Err() != nil || s.doc.Saving() {
		return
	}
	s.refreshing = true
	id, gen := s.ID(), s.gen
	go func() {
		select {
		case <-s.ctx.Done():
		case <-time.After(150 * time.Millisecond):
			s.send(Msg{ID: id, gen: gen, reloadDue: true})
		}
	}()
}

// Capture the latest published checkpoint after the coalescing interval.
// Capturing it on the first watcher event loses every batch that finishes
// while the timer runs, which can starve the index on a busy log.
func (s *Screen) probeDisk() {
	id, gen, ctx, version := s.ID(), s.gen, s.ctx, s.doc.Version()
	if s.Dirty() && s.conflict != "" {
		version = s.conflict
	}
	place, syntax, resume := s.Place(), s.doc.Syntax(), s.doc.Continuation()
	req := coreprotocol.FileRangeRequest{Path: s.doc.Path(), External: s.doc.External()}
	go func() {
		var staged *largetext.Doc
		first, err := s.files.ReadFileRange(ctx, req)
		if err == nil && !fileio.SameChangeVersion(first.Version, version) {
			req.Limit = largetext.PageSize
			first, err = s.files.ReadFileRange(ctx, req)
			if err == nil {
				err = largetext.CheckFirstPage(first)
			}
			if err == nil && place.Version != "" {
				// Stage the destination off the UI goroutine. Never flash the first
				// page of a growing log while waiting for the new tail.
				staged = largetext.Open(first, req.External, syntax)
				if place.Length < first.Total && staged.Prefix() == place.Prefix {
					staged.Continue(ctx, s.files, resume)
					at := place.Top
					if at == place.Length {
						at = first.Total
					}
					staged.Reach(at)
					req.Version = first.Version
					for staged.Loading() && err == nil {
						pages := staged.Requests()
						if len(pages) == 0 {
							err = largetext.ErrChanged
							break
						}
						for _, off := range pages {
							req.Offset = off
							part, readErr := s.files.ReadFileRange(ctx, req)
							staged.ApplyPage(off, part.Data, part.Version, readErr)
							if err = staged.Err(); err != nil {
								break
							}
						}
					}
				}
			}
		}
		s.send(Msg{ID: id, gen: gen, reload: &first, staged: staged, err: err})
	}()
}

func (s *Screen) applyReload(msg Msg) bool {
	again := s.refreshAgain
	s.refreshing, s.refreshAgain = false, false
	if again {
		defer s.Refresh()
	}
	if msg.gen != s.gen || s.doc.Saving() {
		return false
	}
	if msg.err != nil {
		if fileChanged(msg.err) {
			s.Refresh()
			return false
		}
		s.setNotice(usertext.ReasonOr(msg.err, "Could not refresh the file"), true)
		return true
	}
	if msg.reload.Version == s.doc.Version() || msg.reload.Total > 0 && len(msg.reload.Data) == 0 {
		return false
	}
	if s.doc.Dirty() {
		s.conflict = msg.reload.Version
		return true
	}
	s.conflict = ""
	place := s.Place()
	// A go to line that still looks for its line survives the reload, as
	// when the person jumps in a log that grows meanwhile.
	line, column, seeking := s.doc.PendingSeek()
	if msg.staged == nil {
		s.Refresh()
		return false
	}
	s.bind(msg.staged)
	// Plain logs continue from checked samples. Reparse markup after a
	// quiet interval: a changed rule can affect every following block.
	var delay time.Duration
	if s.doc.Syntax() != largetext.Plain {
		delay = 750 * time.Millisecond
	}
	s.startIndex(delay)
	s.setNotice("", false)
	s.Restore(place)
	if seeking && s.doc.SeekLine(line, column) == nil {
		s.live.CenterLanding()
		s.pump()
	}
	return true
}
