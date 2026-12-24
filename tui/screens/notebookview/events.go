package notebookview

import (
	"encoding/json"
	"time"

	"crude/text/nbformat"
	"crude/tui/ui"
	"crude/workspace/kernelruntime"
)

// flushDelay coalesces kernel output: the document text is written at most
// this often while output streams, and at once when a run ends.
const flushDelay = 250 * time.Millisecond

// flushMsg asks the screen to write coalesced kernel output.
type flushMsg struct {
	id  ui.ComponentID
	seq uint64
}

// applyEvent applies one kernel event. Events of unknown runs and of an older
// kernel generation change nothing. A run that this screen does not write
// (runRecord.writes) changes only the screen's run state, never the document.
func (s *Screen) applyEvent(ev kernelruntime.Event) {
	switch ev.MsgType {
	case kernelruntime.MsgKernelState:
		var content struct {
			State      string `json:"state"`
			Generation uint64 `json:"generation"`
		}
		_ = json.Unmarshal(ev.Content, &content)
		if content.Generation != 0 && content.Generation != s.kernel.generation {
			s.newGeneration(content.Generation)
		}
		if content.State != "" {
			s.kernel.state = content.State
		}
		s.refreshStatus()
		return
	case "status":
		if ev.State != "" {
			s.kernel.state = ev.State
			s.refreshStatus()
		}
	}
	if ev.RunID == "" {
		return
	}
	run, ok := s.runs[ev.RunID]
	if !ok {
		// The ExecuteCell answer may come after the run's first events.
		if s.inflight != nil && ev.CellID == s.inflight.cellKey && len(s.early[ev.RunID]) < earlyLimit {
			s.early[ev.RunID] = append(s.early[ev.RunID], ev)
		}
		return
	}
	if ev.Generation != 0 && ev.Generation != run.generation {
		return
	}
	if run.rebuilding {
		if len(run.held) < earlyLimit {
			run.held = append(run.held, ev)
		}
		return
	}
	if s.nb == nil {
		return
	}
	c, _ := s.cellByKey(run.cellKey)
	if c == nil {
		return
	}
	if !run.writes && writesDocument(ev.MsgType) {
		if ev.MsgType != "update_display_data" {
			s.startRun(run, c)
		}
		return
	}
	switch ev.MsgType {
	case "status":
		if ev.State == kernelruntime.KernelBusy {
			s.startRun(run, c)
		}
	case "execute_input":
		s.startRun(run, c)
		var content struct {
			Count *int `json:"execution_count"`
		}
		_ = json.Unmarshal(ev.Content, &content)
		s.setCount(c, content.Count, ev.ExecutionCount)
	case "stream", "display_data", "execute_result", "error":
		s.startRun(run, c)
		o, err := nbformat.OutputFromMessage(ev.MsgType, ev.Content)
		if err != nil {
			return
		}
		if !run.cleared {
			c.ClearOutputs()
			run.cleared = true
		}
		c.AppendOutput(o)
		// A single new output can replace the whole cell after a deferred
		// clear. Otherwise only the last (possibly merged) output changed.
		var changed *nbformat.Output
		if n := len(c.Outputs); n > 1 {
			changed = c.Outputs[n-1]
		}
		if o.Type == nbformat.OutputExecuteResult && o.ExecutionCount != nil {
			s.setCount(c, o.ExecutionCount, 0)
		}
		s.outputsChanged(c, changed)
	case "update_display_data":
		o, err := nbformat.OutputFromMessage(ev.MsgType, ev.Content)
		if err != nil || o.DisplayID() == "" {
			return
		}
		if s.nb.UpdateDisplay(o.DisplayID(), o) > 0 {
			for _, cell := range s.nb.Cells {
				for _, out := range cell.Outputs {
					if out.DisplayID() == o.DisplayID() {
						s.outputsChanged(cell, out)
					}
				}
			}
		}
	case "clear_output":
		var content struct {
			Wait bool `json:"wait"`
		}
		_ = json.Unmarshal(ev.Content, &content)
		s.startRun(run, c)
		run.cleared = true
		if content.Wait {
			c.ClearOutputsOnNext()
		} else {
			c.ClearOutputs()
			s.outputsChanged(c, nil)
		}
	case "execute_reply":
		var content struct {
			Count *int `json:"execution_count"`
		}
		_ = json.Unmarshal(ev.Content, &content)
		s.setCount(c, content.Count, ev.ExecutionCount)
	case "input_request":
		var content struct {
			Prompt   string `json:"prompt"`
			Password bool   `json:"password"`
		}
		_ = json.Unmarshal(ev.Content, &content)
		s.setPending(&kernelruntime.InputRequest{RunID: ev.RunID, Prompt: content.Prompt, Password: content.Password})
	case kernelruntime.MsgInputReply:
		if s.input != nil && s.input.runID == ev.RunID {
			s.setPending(nil)
		}
	case kernelruntime.MsgRunState:
		var content struct {
			State string `json:"state"`
		}
		_ = json.Unmarshal(ev.Content, &content)
		state := content.State
		if state == "" {
			state = ev.State
		}
		switch state {
		case kernelruntime.RunRunning:
			s.startRun(run, c)
		case kernelruntime.RunQueued:
			run.state = state
		case kernelruntime.RunDone, kernelruntime.RunFailed, kernelruntime.RunAborted:
			s.finishRun(ev.RunID, run, state)
		}
		s.dirty = true
	}
}

// startRun marks the run as running. The cell's old outputs go at its first
// output, so a rerun does not flicker; a run without output clears them when
// it ends.
func (s *Screen) startRun(run *runRecord, c *nbformat.Cell) {
	if run.started {
		run.state = kernelruntime.RunRunning
		return
	}
	run.started, run.state = true, kernelruntime.RunRunning
	if nbformat.SourceDigest(c.Source()) != run.digest {
		s.stale[run.cellKey] = true
	} else {
		delete(s.stale, run.cellKey)
	}
	s.dirty = true
}

// finishRun ends a run. A finished run that produced no output still removes
// the outputs of the previous run, as Jupyter does.
func (s *Screen) finishRun(id string, run *runRecord, state string) {
	delete(s.runs, id)
	if s.input != nil && s.input.runID == id {
		s.setPending(nil)
	}
	if s.nb != nil && run.writes && run.started && !run.cleared && state != kernelruntime.RunAborted {
		if c, _ := s.cellByKey(run.cellKey); c != nil {
			c.ClearOutputs()
			s.outputsChanged(c, nil)
		}
	}
	if s.nb != nil && run.started {
		// The source may change while the cell runs: Jupyter keeps the
		// outputs and the screen marks them as older than the source.
		if c, _ := s.cellByKey(run.cellKey); c != nil && nbformat.SourceDigest(c.Source()) != run.digest {
			s.stale[run.cellKey] = true
		}
	}
	s.dirty = true
	s.flushOutputs()
}

// writesDocument reports a kernel message type that changes cell outputs or
// execution counts in the document.
func writesDocument(msgType string) bool {
	switch msgType {
	case "execute_input", "stream", "display_data", "execute_result", "error",
		"update_display_data", "clear_output", "execute_reply":
		return true
	}
	return false
}

// setCount sets a cell's execution count from content, or from the event's
// count when content has none.
func (s *Screen) setCount(c *nbformat.Cell, count *int, fallback int) {
	if count == nil && fallback > 0 {
		count = &fallback
	}
	if count == nil {
		return
	}
	if c.ExecutionCount != nil && *c.ExecutionCount == *count {
		return
	}
	n := *count
	c.ExecutionCount = &n
	s.touched[c.Key()] = true
	s.markDocDirty()
}

// outputsChanged records a kernel change of a cell's outputs.
func (s *Screen) outputsChanged(c *nbformat.Cell, changed *nbformat.Output) {
	s.metaFor(c).invalidateOutput(changed)
	s.touched[c.Key()] = true
	s.dirty = true
	s.markDocDirty()
}

// markDocDirty schedules a coalesced write of the document.
func (s *Screen) markDocDirty() {
	s.docDirty = true
	if s.flushPending || s.closed {
		return
	}
	s.flushPending = true
	s.flushSeq++
	id, seq, post := s.ID(), s.flushSeq, s.post
	time.AfterFunc(flushDelay, func() { post(flushMsg{id: id, seq: seq}) })
}

func (s *Screen) applyFlush(msg flushMsg) {
	if msg.seq != s.flushSeq {
		return
	}
	s.flushOutputs()
}

// flushOutputs writes kernel output changes to the document now.
func (s *Screen) flushOutputs() {
	s.flushPending = false
	if !s.docDirty {
		return
	}
	s.docDirty = false
	clear(s.touched)
	s.emit()
}
