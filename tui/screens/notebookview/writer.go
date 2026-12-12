package notebookview

import (
	"crypto/rand"
	"encoding/hex"

	"crude/tui/ui"
	"crude/workspace/kernelruntime"
)

// rebuildPageLimit is the page size of a rebuild read.
const (
	rebuildPageLimit = 4096
	// maxRebuilt bounds Screen.rebuilt.
	maxRebuilt = 1024
)

// rebuildMsg carries the retained events of one run, read again after the
// screen became the run's writer.
type rebuildMsg struct {
	id        ui.ComponentID
	epoch     uint64
	runID     string
	target    uint64
	events    []kernelruntime.Event
	truncated bool
	err       error
}

// newOwnerToken returns a random client token for one screen.
func newOwnerToken() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "nb-" + hex.EncodeToString(b[:])
}

// syncWriters applies the writer of each run in info. Two screens can show one
// notebook on one kernel, for example a terminal shell and a remote shell of
// the same project. They share one document, so exactly one of them writes
// each run's outputs: the kernel service names it in RunInfo.Writer. A screen
// that becomes the writer while a run is under way, or after it ended, reads
// the run's retained events again and writes the outputs from the start.
func (s *Screen) syncWriters(info kernelruntime.Info) {
	if s.nb == nil {
		return
	}
	for _, ri := range info.Runs {
		if ri.Generation != info.Generation || s.cellIndex(ri.CellID) < 0 {
			continue
		}
		rec := s.runs[ri.RunID]
		active := ri.State == kernelruntime.RunQueued || ri.State == kernelruntime.RunRunning
		if rec == nil {
			switch {
			case active && ri.Writer != "":
				// A run that another screen started while this one was
				// attached: show it, and write it when this screen is named.
				rec = &runRecord{cellKey: ri.CellID, digest: ri.SourceDigest, generation: ri.Generation,
					state: ri.State, started: ri.State == kernelruntime.RunRunning, cleared: true, firstSeq: ri.FirstSeq}
				s.runs[ri.RunID] = rec
			case !active && ri.Writer == s.owner && ri.Owner != s.owner && !s.rebuilt[ri.RunID]:
				// The run ended when its owner had stopped and this screen
				// was named: write its outputs once.
				rec = &runRecord{cellKey: ri.CellID, digest: ri.SourceDigest, generation: ri.Generation,
					state: ri.State, cleared: true, firstSeq: ri.FirstSeq}
				s.runs[ri.RunID] = rec
			default:
				continue
			}
		}
		want := ri.Writer == s.owner || (ri.Writer == "" && rec.own)
		switch {
		case want && !rec.writes:
			rec.writes = true
			s.rebuild(ri.RunID, rec)
		case !want && rec.writes:
			rec.writes = false
		}
	}
}

// rebuild reads the run's retained events from its first event up to the
// poller's position on a worker. Newer events wait in runRecord.held.
func (s *Screen) rebuild(runID string, rec *runRecord) {
	if rec.rebuilding || s.kernels == nil || s.kernel.id == "" {
		return
	}
	rec.rebuilding, rec.held = true, nil
	k := s.k
	service, kernel, id, post, owner := s.kernels, s.kernel.id, s.ID(), s.post, s.owner
	target := k.after
	after := rec.firstSeq
	if after > 0 {
		after--
	}
	go func() {
		msg := rebuildMsg{id: id, epoch: k.epoch, runID: runID, target: target}
		for after < target {
			page, err := service.KernelEvents(k.ctx, kernelruntime.EventsRequest{Kernel: kernel, After: after,
				Limit: rebuildPageLimit, Owner: owner})
			if k.ctx.Err() != nil {
				return
			}
			if err != nil {
				msg.err = err
				break
			}
			msg.truncated = msg.truncated || page.Truncated
			for _, ev := range page.Events {
				if ev.Seq <= target && ev.RunID == runID {
					msg.events = append(msg.events, ev)
				}
			}
			if len(page.Events) == 0 || page.Next <= after {
				break
			}
			after = page.Next
		}
		post(msg)
	}()
}

// applyRebuild writes a run's outputs again from its events, then applies the
// events that came during the read. When the kernel no longer has all of the
// run's events, the cell keeps its outputs and new outputs are added to them.
func (s *Screen) applyRebuild(msg rebuildMsg) {
	rec := s.runs[msg.runID]
	if rec == nil || !rec.rebuilding {
		return
	}
	rec.rebuilding = false
	held := rec.held
	rec.held = nil
	if msg.err == nil && !msg.truncated {
		rec.started, rec.cleared = false, false
		s.rebuilt[msg.runID] = true
		for _, ev := range msg.events {
			s.applyEvent(ev)
		}
	}
	for _, ev := range held {
		if ev.Seq > msg.target {
			s.applyEvent(ev)
		}
	}
	if cur := s.runs[msg.runID]; cur == rec && finalRunState(rec.state) {
		// The read failed for a run that already ended: forget it.
		delete(s.runs, msg.runID)
	}
	if len(s.rebuilt) > maxRebuilt {
		clear(s.rebuilt)
	}
	s.dirty = true
}

// finalRunState reports a run state that does not change again.
func finalRunState(state string) bool {
	switch state {
	case kernelruntime.RunDone, kernelruntime.RunFailed, kernelruntime.RunAborted:
		return true
	}
	return false
}
