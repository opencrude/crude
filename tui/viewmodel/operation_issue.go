package viewmodel

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/screens/operationissue"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

type operationIssueOwner struct {
	screen     *operationissue.Screen
	generation uint64
	action     operationIssueAction
}

// An optional recovery action over data local to this window. It does not get
// published with the notice or accepted from a remote issue.
type operationIssueAction struct {
	label string
	run   func() tea.Cmd
}

type operationIssuePrompt struct {
	statuscenter.OperationIssue
	action operationIssueAction
}

type repairConfigLoadedMsg struct {
	manager    *editor.BufferManager
	generation uint64
	path       string
	err        error
}

// showOperationFailure reports a failed operation: the title says what failed
// and reason says why, in plain words. It adds no generic advice and no
// repair button. Use presentOperationIssue when there is a real next step.
func (m *App) showOperationFailure(title, reason string) {
	m.presentOperationIssue(statuscenter.OperationIssue{Title: title, Summary: usertext.Sentence(reason)})
}

// showOperationError reports a failed operation with its error. The summary
// is the plain reason when Crude knows it. Keep the raw error in Notices when
// the reason already tells the user what happened.
func (m *App) showOperationError(title string, err error) {
	reason, detail := usertext.Reason(err), usertext.Detail(err)
	issue := statuscenter.OperationIssue{Title: title, Summary: reason}
	if reason == "" {
		issue.Detail = detail
		detail = ""
	}
	m.presentOperationIssueWithEvidence(issue, detail)
}

func (m *App) presentOperationIssue(issue statuscenter.OperationIssue) {
	m.presentOperationIssueWithEvidence(issue, "")
}

func (m *App) presentOperationIssueWithEvidence(issue statuscenter.OperationIssue, evidence string) {
	m.presentOperationIssuePrompt(operationIssuePrompt{OperationIssue: issue}, evidence)
}

func (m *App) presentOperationIssuePrompt(prompt operationIssuePrompt, evidence string) {
	issue := prompt.OperationIssue
	var parts []string
	for _, part := range []string{issue.Summary, issue.Guidance, issue.Path, issue.Detail, evidence} {
		if strings.TrimSpace(part) != "" {
			parts = append(parts, part)
		}
	}
	m.notifyStatus(statuscenter.SeverityError, "operation", issue.Title, strings.Join(parts, "\n\n"), statuscenter.ResourceRef{Kind: statuscenter.ResourceWorkspace, ID: m.ws.RootPath()})
	m.issues.pending = append(m.issues.pending, prompt)
	m.showNextOperationIssue()
}

// dialogOpen reports a dialog, a menu or a field that a new dialog must not
// cover. A floating pane or terminal is a place to work, and a tooltip or a
// hover card goes away by itself: none of them holds a dialog back.
func (m *App) dialogOpen() bool {
	for _, entry := range m.overlayHost.All() {
		if _, pane := paneGroupFromOverlay(entry.ID); pane || ui.IsTerminalOverlay(entry.ID) {
			continue
		}
		switch entry.ID {
		case ui.OverlayTooltip, ui.OverlaySnackbar, ui.OverlayPickBar, ui.OverlayPlanHover, ui.OverlaySymbolHover, ui.OverlayDiagHover:
			continue
		}
		return true
	}
	return false
}

func (m *App) showNextOperationIssue() {
	if m.width <= 0 || m.height <= 0 || m.overlayHost == nil || len(m.issues.pending) == 0 || m.dialogOpen() {
		return
	}
	prompt := m.issues.pending[0]
	m.issues.pending[0] = operationIssuePrompt{}
	m.issues.pending = m.issues.pending[1:]
	issue := prompt.OperationIssue
	label := prompt.action.label
	switch issue.Target {
	case statuscenter.RepairSettings:
		label = "Open Settings"
	case statuscenter.RepairAccounts:
		label = "Review accounts"
		if len(m.ws.AllAccounts()) == 0 {
			label = "Add account"
		}
	case statuscenter.RepairMainAgent:
		label = "Open Main Agent"
	case statuscenter.RepairNetwork:
		label = "Network settings"
	case statuscenter.RepairConfigFile:
		label = "Edit config file"
	}
	screen := operationissue.New(m.Theme, issue, label, m.fileLabels().Paths)
	owner := &operationIssueOwner{screen: screen, generation: m.workspaces.switchGen.Load(), action: prompt.action}
	m.issues.owner = owner
	w := min(78, max(1, m.width-4))
	h := max(1, m.height-4)
	frame := ui.NewWindowFrameWidget(m.Theme, "operation-issue/frame", ui.FrameDialog, issue.Title, screen, nil, false, w, h)
	frame.Frame().SetTitleInBody()
	h = min(18, frame.Frame().Measure(ui.LayoutContext{}, ui.Loose(w, h)).H)
	frame.Frame().SetIcon(ui.ConfirmPromptWarning.Icon(m.rootHost.Tokens().NerdFont()))
	frame.Frame().SetBorderAccent(ui.ColorWarning)
	frame.Host().Focus(operationissue.ActionsID)
	window := wm.NewFloatingWindow(string(ui.OverlayOperationIssue), "", frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	m.placeWindow(window)
	policy := ui.ModalDialogPolicy()
	policy.Decorated, policy.Movable, policy.Resizable = true, true, true
	m.overlayHost.Open(ui.OverlayOperationIssue, window, policy, func() {
		if m.issues.owner == owner {
			m.issues.owner = nil
		}
	})
	m.forceFrame()
}

func (m *App) handleOperationIssueAction(msg operationissue.ActionMsg) tea.Cmd {
	owner := m.issues.owner
	if owner == nil || owner.screen != msg.Screen || owner.generation != m.workspaces.switchGen.Load() || !m.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		return nil
	}
	if msg.Action == "details" {
		m.presentPhoneSheet(m.overlayHost.Window(ui.OverlayOperationIssue)) // as tall as its new text
		return nil
	}
	issue := owner.screen.Issue()
	m.overlayHost.Close(ui.OverlayOperationIssue)
	if msg.Action != "repair" {
		return nil
	}
	if owner.action.run != nil {
		return owner.action.run()
	}
	switch issue.Target {
	case statuscenter.RepairAccounts:
		m.openApplicationAccounts()
	case statuscenter.RepairMainAgent:
		return m.openApplicationMainAgent()
	case statuscenter.RepairNetwork:
		m.openNetworkSettings()
	case statuscenter.RepairConfigFile:
		if _, remote := m.ws.(shellport.ClientFiles); remote {
			cmd, err := m.openEditorTab(issue.Path)
			if err != nil {
				m.showOperationError("Config file could not be opened", err)
			}
			return cmd
		}
		if m.editor.buffers == nil {
			m.showOperationFailure("Could not open the config file", "The editor is not ready. Your config file did not change.")
			return nil
		}
		manager, generation, path := m.editor.buffers, m.workspaces.switchGen.Load(), issue.Path
		return func() tea.Msg {
			_, err := manager.OpenFile(path)
			return repairConfigLoadedMsg{manager: manager, generation: generation, path: path, err: err}
		}
	case statuscenter.RepairSettings:
		m.openApplicationSettings()
	}
	return nil
}

func (m *App) applyRepairConfigLoaded(msg repairConfigLoadedMsg) tea.Cmd {
	if msg.manager != m.editor.buffers || msg.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	if msg.err != nil {
		m.showOperationError("Config file could not be opened", msg.err)
		return nil
	}
	cmd, err := m.openEditorTab(msg.path) // buffer was loaded by the command, not on Update
	if err != nil {
		m.showOperationError("Config file could not be opened", err)
	}
	return cmd
}
