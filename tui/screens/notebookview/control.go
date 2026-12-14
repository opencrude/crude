package notebookview

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"crude/text/nbformat"
	"crude/workspace/kernelruntime"
)

// RunStatus is the observable state of a notebook view. Input drafts,
// credentials and the kernel writer's client token are never exported.
type RunStatus struct {
	Token      string   `json:"view_token"`
	Selected   string   `json:"selected"`
	Mode       string   `json:"mode"`
	Kernel     string   `json:"kernel"`
	KernelID   string   `json:"kernel_id,omitempty"`
	After      uint64   `json:"after"`
	Generation uint64   `json:"generation"`
	State      string   `json:"state"`
	Queued     int      `json:"queued"`
	Running    int      `json:"running"`
	Waiting    bool     `json:"waiting_for_input"`
	Prompt     string   `json:"prompt,omitempty"`
	Message    string   `json:"message,omitempty"`
	Pending    bool     `json:"pending_output"`
	Ready      bool     `json:"discovered"`
	InputCell  string   `json:"input_cell,omitempty"`
	Active     []string `json:"active_cells,omitempty"`
}

// RunStatus returns the exact editor, view, kernel and queue fence. A second
// caller cannot act on the same inspection after the first admits a request.
func (s *Screen) RunStatus(editorToken string) RunStatus {
	status := RunStatus{
		KernelID: s.kernel.id, After: s.k.after,
		Selected: s.selected, Mode: s.Mode(), Kernel: s.kernelName(), Generation: s.kernel.generation, State: s.kernel.state,
		Queued: len(s.queue), Waiting: s.input != nil, Pending: s.docDirty, Message: s.message, Ready: s.k.discovered,
	}
	if s.inflight != nil {
		status.Queued++
	}
	for _, run := range s.runs {
		switch run.state {
		case kernelruntime.RunQueued:
			status.Queued++
		case kernelruntime.RunRunning:
			status.Running++
			status.Active = append(status.Active, run.cellKey)
		}
	}
	slices.Sort(status.Active)
	if s.input != nil {
		status.InputCell = s.input.cellKey
		if !s.input.password {
			status.Prompt = s.input.prompt
		}
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s:%s:%d:%d:%d:%d:%d:%q:%q:%q:%q:%v:%v:%v", editorToken, s.owner, s.revision, s.k.epoch, s.k.after, s.localSeq, s.controlSeq,
		s.kernel.id, s.choice.Source.ID, s.choice.Name, s.selected, s.k.starting, s.k.synced, status))
	status.Token = fmt.Sprintf("%x", sum)
	return status
}

// Control executes a semantic request through the same cell and kernel
// owners as interactive input. The caller has checked the exact view token.
func (s *Screen) Control(action, key string, answer *string) error {
	if s.closed || s.nb == nil || s.confirm || s.chooserOpen || s.commandsOpen {
		return errors.New("close the notebook menu or confirmation first")
	}
	switch action {
	case "notebook.select":
		i := s.cellIndex(key)
		if i < 0 || s.mode == editMode || s.input != nil {
			return errors.New("select a valid cell in command mode")
		}
		s.selectIndex(i)
	case "notebook.run":
		c, _ := s.cellByKey(key)
		if c == nil || c.Type != nbformat.CellCode || s.kernels == nil || s.path == "" || s.input != nil || s.docDirty || s.cellRunState(key) != "" {
			return errors.New("choose an idle code cell in a saved notebook")
		}
		if !s.k.discovered || !s.canSendToKernel() || s.kernel.state == kernelruntime.KernelDead || s.kernel.state == kernelruntime.KernelRestarting {
			return errors.New("check the kernel in the notebook first")
		}
		if _, ok := s.chooseSpec(); s.kernel.id == "" && !ok {
			return errors.New("choose a kernel in the notebook first")
		}
		s.queueRun(c)
		s.pump()
	case "notebook.interrupt":
		if s.kernels == nil || s.kernel.id == "" || !s.canSendToKernel() {
			return errors.New("no selected kernel is running")
		}
		s.control(controlInterrupt)
	case "notebook.input":
		if s.input == nil || s.input.password || s.input.sending || s.field.Value() != "" || answer == nil || !s.canSendToKernel() || s.kernels == nil {
			return errors.New("only an unanswered, non-password prompt can take input")
		}
		s.answerInput(*answer)
	default:
		return errors.New("unknown notebook action")
	}
	s.controlSeq++
	return nil
}
