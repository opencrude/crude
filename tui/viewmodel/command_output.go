package viewmodel

import (
	"context"
	"strings"

	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/backgroundjobs"
	"crude/tui/screens/shellterm"
	"crude/tui/ui"
	"crude/types/command"
	"crude/workspace/commandrun"
)

// Only opening/closing is command-specific. Mounted output uses the same
// terminal screen, acknowledged stream, page reads and window as a PTY.
type commandOutputWindow struct {
	key        string
	ws         shellport.Workspace
	service    shellport.TerminalService
	generation uint64
	cancel     context.CancelFunc
	id         string
	command    string
}

const copyJobCommand = "command-output.copy-command"

// Keep the command visible and independently scrollable as output arrives.
// The shared reader owns wrapping, selection and its scrollbar.
type jobCommandReader struct{ *ui.TextReader }

func (r jobCommandReader) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	cs.MaxH = min(cs.MaxH, 3)
	return r.TextReader.Measure(ctx, cs)
}

func (m *App) commandOutputBody(view *commandOutputWindow, output *shellterm.Screen) ui.Component {
	id := ui.NewID(ui.RootID, "job-command-"+view.id)
	tokens := m.rootHost.Tokens()
	head := ui.NewNoticeBar(ui.NewID(id, "heading"), tokens)
	head.SetMark("$")
	head.Set("Command", ui.ColorAccent2, view.id, ui.ActionBarButton{Label: "Copy command", Action: copyJobCommand, Enabled: true})
	reader := ui.NewTextReader(ui.NewID(id, "reader"), tokens)
	// Keep literal control characters out of the paint path. The whole-command
	// copy action still uses the original bytes, not this display projection.
	text := strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (r < 0x20 || r >= 0x7f && r < 0xa0) {
			return '�'
		}
		return r
	}, strings.ReplaceAll(view.command, "\r\n", "\n"))
	reader.TextArea().SetValue(text)
	reader.TextArea().SetCursorFlat(0)
	reader.TextArea().SetClipboardCopy(m.clipboardCopyCommand)
	body := ui.NewStack(id, ui.Vertical, 0, head, jobCommandReader{reader}, output)
	body.SetExpandLast(true)
	return body
}

// Size the parser from the same layout that will paint it. If early output
// arrives in a taller grid, the first layout's shrink can send it all into
// scrollback before the shell presents a frame.
func (m *App) commandOutputGridSize(command string, w, h int) (int, int) {
	output := shellterm.New(m.Theme, "measure-job-output", "")
	frame := ui.NewWindowFrame(ui.NewID(ui.RootID, "measure-job-frame"), ui.FrameWindow, m.rootHost.Tokens())
	frame.SetContent(m.commandOutputBody(&commandOutputWindow{command: command}, output))
	frame.Layout(ui.LayoutContext{}, ui.Rect{W: w, H: h})
	r := output.Bounds()
	return terminalruntime.NormalizeSize(r.W, r.H)
}

func (m *App) commandOutputForTerminal(id string) *commandOutputWindow {
	for _, view := range m.commandOutputs {
		if view.id == id {
			return view
		}
	}
	return nil
}

type commandOutputOpenedMsg struct {
	view  *commandOutputWindow
	info  terminalruntime.Info
	lease terminalruntime.Lease
	err   error
}

func commandOutputKey(job backgroundjobs.Job) string {
	return job.OwnerID + "/" + command.JobID(job.TaskID, job.PID, job.StartedAt)
}

func (m *App) openCommandOutput(request backgroundjobs.OutputRequest) tea.Cmd {
	job := request.Job
	_, projection := m.sessionProjectionForAgent(job.OwnerID)
	if projection == nil || projection.backgroundJobs != request.Target || m.ws == nil || m.overlayHost == nil {
		return nil
	}
	key := commandOutputKey(job)
	if view := m.commandOutputs[key]; view != nil {
		if view.id != "" {
			m.windowManager.FocusWindow(string(ui.TerminalOverlayID(view.id)))
		}
		return nil
	}
	service := m.terminalService()
	if service == nil {
		return nil
	}
	controller := m.terminalController()
	w, h := m.floatingTerminalSize()
	cols, rows := m.commandOutputGridSize(job.Command, w, h)
	open, err := m.ws.PrepareOpenCommandView(job.OwnerID, commandrun.Ref{TaskID: job.TaskID, Handle: job.Handle, PID: job.PID, StartedAt: job.StartedAt}, controller, cols, rows)
	if err != nil {
		m.Feedback.NotifyError(err.Error())
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	view := &commandOutputWindow{key: key, ws: m.ws, service: service, generation: m.workspaceSwitchGen.Load(), cancel: cancel}
	if m.commandOutputs == nil {
		m.commandOutputs = make(map[string]*commandOutputWindow)
	}
	m.commandOutputs[key] = view
	m.Feedback.NotifyInfo("Opening output for " + job.Handle + "…")
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		info, err := open(ctx)
		var lease terminalruntime.Lease
		if err == nil {
			lease, err = service.Acquire(info.ID, controller)
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil && info.ID != "" {
			service.Close(info.ID)
		}
		return commandOutputOpenedMsg{view: view, info: info, lease: lease, err: err}
	})
}

func (m *App) applyCommandOutputOpened(msg commandOutputOpenedMsg) tea.Cmd {
	view := msg.view
	if view == nil {
		return nil
	}
	current := m.commandOutputs[view.key] == view && view.ws == m.ws && view.generation == m.workspaceSwitchGen.Load()
	if !current {
		if msg.err == nil && msg.info.ID != "" {
			m.runDetachedAsyncCmd(func() tea.Msg { view.service.Close(msg.info.ID); return nil })
		}
		return nil
	}
	if msg.err != nil {
		delete(m.commandOutputs, view.key)
		view.cancel()
		m.Feedback.NotifyError("Could not open command output: " + msg.err.Error())
		return nil
	}
	view.id, view.command = msg.info.ID, msg.info.Title
	if m.terminalLeases == nil {
		m.terminalLeases = make(map[string]terminalruntime.Lease)
	}
	m.terminalLeases[view.id] = msg.lease
	screen := m.ensureTermScreen(view.id, msg.info.DisplayName())
	screen.SetReadOnly(true)
	screen.SetFloating(true)
	screen.SetControlled(true) // this private lease permits only sizing
	m.openTerminalWindow(view.id, screen)
	return m.terminalRefresh(view.id)
}

func (m *App) forgetCommandOutput(id string) {
	for key, view := range m.commandOutputs {
		if view.id == id {
			view.cancel()
			delete(m.commandOutputs, key)
			return
		}
	}
}

func (m *App) cancelCommandOutputOpens() {
	for key, view := range m.commandOutputs {
		view.cancel()
		delete(m.commandOutputs, key)
	}
}
