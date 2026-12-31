package notebookview

import (
	"fmt"
	"strconv"
	"strings"

	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace/kernelruntime"
)

// toolButton is a toolbar button.
type toolButton = panelchrome.ViewerButton

// Toolbar buttons, in their order from top to bottom.
const (
	runButton = iota
	runAllButton
	interruptButton
	restartButton
	clearButton
	commandsButton
	kernelButton
	buttonCount
)

const (
	interruptHint = "Press I twice"
	restartHint   = "Press 0 twice"
)

// newButtons makes the toolbar: Run, Run all, Interrupt, Restart, Clear
// outputs, Commands and Kernel.
func (s *Screen) newButtons() {
	id := s.ID()
	for i, spec := range [buttonCount]struct{ segment, name, shortcut, nerd, plain, action string }{
		runButton:       {"run", "Run", ui.FormatShortcut(ui.RunCellChord), "\uf04b", "Run", runAction},
		runAllButton:    {"run-all", "Run all cells", "", "\ueb9e", "All", runAllAction},
		interruptButton: {"interrupt", "Interrupt kernel", interruptHint, "\uf04d", "Stop", interruptAction},
		restartButton:   {"restart", "Restart kernel", restartHint, "\U000f0709", "Rst", restartAction},
		clearButton:     {"clear", "Clear outputs", "", "\uf12d", "Clr", clearAction},
		commandsButton:  {"commands", "Commands", "P", "\uf141", "...", commandsAction},
		kernelButton:    {"kernel", "Choose kernel", "", ui.ConnectIcon.Nerd, "K", kernelAction},
	} {
		s.buttons[i] = panelchrome.NewViewerButton(ui.NewID(id, spec.segment), id, spec.action, spec.name,
			spec.shortcut, spec.nerd, spec.plain)
	}
}

// setMessage shows a line under the toolbar. A warning shows in the warning
// color.
func (s *Screen) setMessage(text string, warning bool) {
	if s.message == text && s.warning == warning && s.detail == "" {
		return
	}
	s.message, s.warning, s.detail = text, warning, ""
	s.dirty = true
}

// setFailure shows what failed and the reason when Crude knows one. Other
// error text shows as a muted detail after it.
func (s *Screen) setFailure(what string, err error) {
	s.setMessage(usertext.Failure(what, err), true)
	if usertext.Reason(err) == "" {
		s.detail = usertext.Detail(err)
	}
}

// clearMessage removes the line under the toolbar.
func (s *Screen) clearMessage() { s.setMessage("", false) }

func itoa(n int) string { return strconv.Itoa(n) }

// stateLabel names a kernel state for the toolbar.
func stateLabel(state string) string {
	switch state {
	case kernelruntime.KernelStarting:
		return "Starting"
	case kernelruntime.KernelIdle:
		return "Idle"
	case kernelruntime.KernelBusy:
		return "Busy"
	case kernelruntime.KernelRestarting:
		return "Restarting"
	case kernelruntime.KernelDead:
		return "Stopped"
	case "":
		return "No kernel"
	}
	return strings.ToUpper(state[:1]) + state[1:]
}

// kernelName is the name of the kernel the notebook uses or will start.
func (s *Screen) kernelName() string {
	if s.kernel.displayName != "" {
		return s.kernel.displayName
	}
	if s.kernel.spec != "" {
		return s.kernel.spec
	}
	if spec, ok := s.chooseSpec(); ok {
		if spec.DisplayName != "" {
			return spec.DisplayName
		}
		return spec.Name
	}
	if s.nb != nil {
		if ks, ok := s.nb.Kernelspec(); ok {
			if ks.DisplayName != "" {
				return ks.DisplayName
			}
			return ks.Name
		}
	}
	return ""
}

// Place tells which cell is selected, for the header of the app.
func (s *Screen) Place() string {
	if s.nb == nil || len(s.nb.Cells) == 0 {
		return ""
	}
	return fmt.Sprintf("Cell %d of %d", max(0, s.cellIndex(s.selected))+1, len(s.nb.Cells))
}

// refreshStatus updates the kernel status and the toolbar buttons.
func (s *Screen) refreshStatus() {
	defer func() { s.dirty = true }()
	hasKernel := s.kernels != nil && s.kernel.id != ""
	for i, b := range s.buttons {
		if b == nil {
			continue
		}
		disabled := false
		switch i {
		case runButton, runAllButton:
			disabled = s.nb == nil || s.kernels == nil
		case interruptButton, restartButton:
			disabled = !hasKernel
		case clearButton, commandsButton:
			disabled = s.nb == nil
		case kernelButton:
			disabled = s.kernels == nil
		}
		b.SetDisabled(disabled)
	}
	switch {
	case s.parseErr != nil:
		s.status = "The notebook is not valid"
		return
	case s.hasDoc && s.path == "":
		s.status = "Save to run cells"
		return
	case s.kernels == nil:
		s.status = "No kernel service"
		return
	}
	state := stateLabel(s.kernel.state)
	switch {
	case s.kernel.id != "" && s.kernel.state == "":
		state = "Connected"
	case s.kernel.id == "" && s.k.discovering:
		state = "Checking kernels…"
	case s.kernel.id == "" && !s.k.starting:
		if _, matched := s.chooseSpec(); matched {
			state = "Not started"
		} else {
			state = "Choose kernel"
		}
	}
	if name := s.kernelName(); name != "" {
		source := s.kernel.source
		if s.kernel.spec == "" {
			source = s.choice.Source
		}
		if source.ID != "" {
			name = source.Label + " · " + name
		}
		s.status = name + " · " + state
		return
	}
	s.status = state
}
