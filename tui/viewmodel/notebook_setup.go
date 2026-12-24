package viewmodel

import (
	"errors"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompt"
	"crude/tui/screens/notebookview"
	"crude/tui/ui"
)

const kernelSetupOverlay ui.OverlayID = "notebook-setup"

const kernelRestartOverlay ui.OverlayID = "notebook-restart"

// confirmKernelRestart asks before a restart takes the variables of a kernel.
func (m *App) confirmKernelRestart(nb *notebookview.Screen, runAll bool, restart func()) {
	question, detail := "Restart the kernel?", "The kernel forgets all variables. The cells and their outputs stay."
	if runAll {
		question, detail = "Restart the kernel and run all cells?", "The kernel forgets all variables. Then every cell runs again."
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Restart kernel", Question: question, Detail: detail,
		Severity: ui.ConfirmPromptWarning, Width: min(62, max(36, m.width-4)),
		Buttons: []ui.ConfirmButtonSpec{
			{Label: "Restart", ActionID: ui.ConfirmActionYes},
			{Label: "Cancel", ActionID: ui.ConfirmActionCancel},
		},
	})
	m.openOneShotConfirm(kernelRestartOverlay, frame, func(index int) tea.Cmd {
		if index == 0 && nb == m.activeNotebook() {
			restart()
			m.markNotebookChanged(nb)
		}
		return nil
	})
}

func (m *App) configureKernel(nb *notebookview.Screen, action notebookview.KernelAction) {
	ws, path := m.ws, nb.Path()
	current := func() bool {
		return ws == m.ws && nb == m.activeNotebook() && nb.Path() == path && ws.AnalysisSettings().Trusted()
	}
	if !current() {
		m.Feedback.NotifyInfo("Trust this folder before you set up a kernel.")
		return
	}
	if action.Setup {
		language := strings.TrimSpace(action.Language)
		if len(language) > 48 || strings.IndexFunc(language, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("+#._- ", r)
		}) >= 0 {
			language = ""
		}
		label := "a Jupyter kernel"
		if language != "" {
			label = "a kernel for " + language
		}
		frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
			Title:    "Set up kernel",
			Question: "Set up " + label + "?",
			Detail:   "Errand checks the project and installs a local kernel if needed. It does not run your cells.",
			Width:    min(62, max(36, m.width-4)), FocusedIndex: 1,
			Buttons: []ui.ConfirmButtonSpec{
				{Label: "Set up", ActionID: ui.ConfirmActionYes},
				{Label: "Cancel", ActionID: ui.ConfirmActionCancel},
			},
		})
		m.openOneShotConfirm(kernelSetupOverlay, frame, func(index int) tea.Cmd {
			if index != 0 || !current() {
				return nil
			}
			return m.taskWorkspaceErrand(prompt.KernelSetupMessage(ws.RootPath(), language), "Set up "+label+" for this project.")
		})
		return
	}
	kind, title, hint, submit := ui.TextPromptNewFolder, "Environment folder", "Enter the full environment path.", "Find kernels"
	if action.Server {
		kind, title, hint, submit = ui.TextPromptSecret, "Jupyter server", "Paste the URL, including the token.", "Connect"
	}
	st := ui.NewTextPromptState(kind, title, hint, "")
	st.SubmitLabel = submit
	st.HumanOnly = true
	st.OnSubmit = func(value string) error {
		if !current() {
			return errors.New("reopen the notebook and try again")
		}
		value = strings.TrimSpace(value)
		if value == "" || len(value) > 8192 || strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("enter one address or folder path")
		}
		action.Submit(value)
		m.markNotebookChanged(nb)
		return nil
	}
	m.mountTextPrompt(st)
}
