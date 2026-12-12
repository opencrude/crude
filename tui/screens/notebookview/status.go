package notebookview

import (
	"strconv"
	"strings"

	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace/kernelruntime"
)

// toolButton is a toolbar button.
type toolButton = panelchrome.ViewerButton

// newButtons makes the toolbar: Run, Run all, Interrupt, Restart, Clear
// outputs and Kernel.
func (s *Screen) newButtons() {
	id := s.ID()
	for i, spec := range []struct{ segment, name, shortcut, glyph, action string }{
		{"run", "Run", ui.FormatShortcut(ui.RunCellChord), "▶", runAction},
		{"run-all", "Run all", "", "⏩", runAllAction},
		{"interrupt", "Interrupt", "I I", "■", interruptAction},
		{"restart", "Restart", "0 0", "⟲", restartAction},
		{"clear", "Clear outputs", "", "⌫", clearAction},
		{"kernel", "Kernel", "", "⚙", kernelAction},
	} {
		s.buttons[i] = panelchrome.NewViewerButton(ui.NewID(id, spec.segment), id, spec.action, spec.name,
			spec.shortcut, spec.glyph, spec.glyph)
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
		case 0, 1:
			disabled = s.nb == nil || s.kernels == nil
		case 2, 3:
			disabled = !hasKernel
		case 4:
			disabled = s.nb == nil
		case 5:
			disabled = s.kernels == nil
		}
		b.SetDisabled(disabled)
	}
	switch {
	case s.parseErr != nil:
		s.status = "The notebook is not valid"
		return
	case s.kernels == nil:
		s.status = "No kernel service"
		return
	}
	state := stateLabel(s.kernel.state)
	if s.kernel.id == "" && !s.k.starting {
		state = "No kernel"
	}
	if name := s.kernelName(); name != "" {
		s.status = name + " · " + state
		return
	}
	s.status = state
}
