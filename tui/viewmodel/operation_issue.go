package viewmodel

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/screens/operationissue"
	settingsui "crude/tui/screens/settingspages"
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
	m.pendingOperationIssues = append(m.pendingOperationIssues, prompt)
	m.showNextOperationIssue()
}

func (m *App) showNextOperationIssue() {
	if m.width <= 0 || m.height <= 0 || m.overlayHost == nil || len(m.pendingOperationIssues) == 0 || len(m.overlayHost.All()) != 0 {
		return
	}
	prompt := m.pendingOperationIssues[0]
	m.pendingOperationIssues[0] = operationIssuePrompt{}
	m.pendingOperationIssues = m.pendingOperationIssues[1:]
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
	screen := operationissue.New(m.Theme, issue, label)
	owner := &operationIssueOwner{screen: screen, generation: m.workspaces.switchGen.Load(), action: prompt.action}
	m.operationIssue = owner
	w := min(78, max(1, m.width-4))
	h := min(max(1, m.height-4), min(18, max(8, screen.PreferredHeight(max(1, w-6)))))
	frame := ui.NewWindowFrameWidget(m.Theme, "operation-issue/frame", ui.FrameDialog, issue.Title, screen, nil, false, w, h)
	frame.Frame().SetIcon(ui.ConfirmPromptWarning.Icon())
	frame.Frame().SetBorderAccent(ui.ColorWarning)
	frame.Host().Focus(operationissue.ActionsID)
	window := wm.NewFloatingWindow(string(ui.OverlayOperationIssue), "", frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(window, m.width, m.height)
	policy := ui.ModalDialogPolicy()
	policy.Decorated, policy.Movable, policy.Resizable = true, true, true
	m.overlayHost.Open(ui.OverlayOperationIssue, window, policy, func() {
		if m.operationIssue == owner {
			m.operationIssue = nil
		}
	})
	m.forceFrame()
}

func (m *App) handleOperationIssueAction(msg operationissue.ActionMsg) tea.Cmd {
	owner := m.operationIssue
	if owner == nil || owner.screen != msg.Screen || owner.generation != m.workspaces.switchGen.Load() || !m.overlayHost.IsOpen(ui.OverlayOperationIssue) {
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
		m.openApplicationSettings()
		if fw := m.windowManager.Window(string(ui.OverlayWorkspaceSettings)); fw != nil {
			if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok {
				if body, ok := frame.Body().(*settingsui.WorkspaceSettingsSurface); ok {
					body.ShowNetworkConnection()
					frame.Host().MarkLayout()
					frame.Host().Layout()
				}
			}
		}
	case statuscenter.RepairConfigFile:
		if _, remote := m.ws.(shellport.ClientFiles); remote {
			cmd, err := m.openEditorTab(issue.Path)
			if err != nil {
				m.showOperationError("Config file could not be opened", err)
			}
			return cmd
		}
		if m.BufferMgr == nil {
			m.showOperationFailure("Could not open the config file", "The editor is not ready. Your config file did not change.")
			return nil
		}
		manager, generation, path := m.BufferMgr, m.workspaces.switchGen.Load(), issue.Path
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
	if msg.manager != m.BufferMgr || msg.generation != m.workspaces.switchGen.Load() {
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
