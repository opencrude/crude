package viewmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompt"
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/toolsetup"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/insight"
	"crude/types/statuscenter"
)

const projectToolsOverlay ui.OverlayID = "project-tool-setup"

type projectToolsState struct {
	workspace  shellport.Workspace
	generation uint64
	checked    uint64
	request    *projectToolsRequest
	notified   string
}

type projectToolsRequest struct {
	workspace  shellport.Workspace
	generation uint64
	port       shellport.ProjectTools
	preview    insight.ProjectToolSetupReview
	screen     *toolsetup.Screen
	ctx        context.Context
	cancel     context.CancelFunc
	selection  insight.ProjectToolSetupRequest
	origin     *settingsui.OpenProjectToolsMsg
	submitted  bool
}

type projectToolsReviewedMsg struct {
	request *projectToolsRequest
	preview insight.ProjectToolSetupReview
	err     error
}

type projectToolsDecidedMsg struct {
	request *projectToolsRequest
	result  insight.ProjectToolSetupResult
	err     error
	// quiet means Errand took the work, so Crude's own record needs no notice.
	quiet bool
}

// projectToolSetupTask turns the user's switches into the work order for
// Errand: switched-on tools are set up, the others are left alone.
func projectToolSetupTask(project string, items []insight.ProjectToolCandidate, selected []string) prompt.ToolSetupTask {
	on := make(map[string]bool, len(selected))
	for _, id := range selected {
		on[id] = true
	}
	task := prompt.ToolSetupTask{Project: project}
	for _, item := range items {
		entry := prompt.ToolSetupItem{Languages: item.Languages, Package: item.Package, Version: item.Version,
			Source: item.Source, Command: item.Command, Status: item.Reason}
		if on[item.ID] {
			task.Setup = append(task.Setup, entry)
		} else {
			task.Skip = append(task.Skip, entry)
		}
	}
	return task
}

// projectToolSetupDisplay is what the chat shows for the work order: the
// request in plain words, not the structured order that Errand reads.
func projectToolSetupDisplay(task prompt.ToolSetupTask) string {
	names := make([]string, 0, len(task.Setup))
	for _, item := range task.Setup {
		names = append(names, item.Package)
	}
	noun := "tools"
	if len(names) == 1 {
		noun = "tool"
	}
	return fmt.Sprintf("Set up %d code intelligence %s: %s.", len(names), noun, strings.Join(names, ", "))
}

// noticeProjectTools keeps one Notices entry, with a Set up tools action, for
// each set of tools that this project can still get. The review token also
// changes with every project change, such as each file edit, so the notice
// is keyed by the tools themselves. A notice that the user read or
// dismissed is not raised again.
func (m *App) noticeProjectTools(review insight.ProjectToolReview) {
	if m.ws == nil || m.ws.Status() == nil || len(review.Items) == 0 {
		return
	}
	ids := make([]string, 0, len(review.Items))
	tools := make([]string, 0, len(review.Items))
	for _, item := range review.Items {
		ids = append(ids, item.ID)
		tool := item.Package
		if len(item.Languages) > 0 {
			tool += " (" + strings.Join(item.Languages, ", ") + ")"
		}
		tools = append(tools, tool)
	}
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	key := "project-tools:" + hex.EncodeToString(sum[:])
	if m.projectTools.notified == key {
		return
	}
	m.projectTools.notified = key
	for _, notice := range m.ws.Status().Notifications(true) {
		if notice.DedupKey == key {
			return
		}
	}
	m.ws.Status().Notify(statuscenter.NotificationRecord{
		DedupKey: key, Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceWorkspace, ID: m.ws.RootPath()},
		Severity: statuscenter.SeverityInfo, Source: "code-intelligence",
		Summary: "Code intelligence tools are available for this project.",
		Detail:  "Tools: " + strings.Join(tools, "; ") + ". Choose Set up tools to review them.",
		Actions: []statuscenter.Action{{ID: "lsp:setup", Label: "Set up tools", Enabled: true}},
	})
}

func (m *App) projectToolsCurrent(request *projectToolsRequest) bool {
	return request != nil && m.projectTools.request == request && request.workspace == m.ws &&
		request.generation == m.workspaces.switchGen.Load() && request.ctx.Err() == nil
}

func (m *App) closeProjectTools() {
	if request := m.projectTools.request; request != nil {
		m.projectTools.request = nil
		request.cancel()
	}
	if m.overlayHost != nil {
		m.overlayHost.Close(projectToolsOverlay)
	}
}

// requestProjectTools is a joined, cancellable read. A later language or catalog
// change gets a quiet notice; only the first project choice opens automatically.
func (m *App) requestProjectTools(selection insight.ProjectToolSetupRequest, origin *settingsui.OpenProjectToolsMsg) tea.Cmd {
	if m.ws == nil || m.projectTools.request != nil {
		return nil
	}
	if !m.ws.AnalysisSettings().Trusted() {
		if selection.Explicit && m.Feedback != nil {
			m.Feedback.NotifyInfo("Trust this folder before setting up project tools.")
		}
		return nil
	}
	port, ok := m.ws.(shellport.ProjectTools)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	request := &projectToolsRequest{workspace: m.ws, generation: m.workspaces.switchGen.Load(),
		port: port, ctx: ctx, cancel: cancel, selection: selection, origin: origin}
	m.projectTools.request = request
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		preview, err := port.ReviewProjectTools(ctx, request.selection)
		return projectToolsReviewedMsg{request: request, preview: preview, err: err}
	})
}

func (m *App) showProjectTools(request *projectToolsRequest) {
	request.screen = toolsetup.New(m.Theme, request.preview.Review)
	w, h := min(100, max(1, m.width-4)), min(30, max(1, m.height-4))
	frame := ui.NewWindowFrameWidget(m.Theme, "project-tools/frame", ui.FrameDialog,
		"Set up servers with Errand", request.screen, nil, true, w, h)
	frame.Focus(toolsetup.ActionsID)
	window := wm.NewFloatingWindow(string(projectToolsOverlay), "", frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true),
		wm.WithClosable(true), wm.WithFocusable(true), wm.WithModal(true),
		wm.WithClickOutside(wm.ClickOutsideIgnore))
	m.placeWindow(window)
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
	}
	m.overlayHost.Open(projectToolsOverlay, window, ui.ModalDialogPolicy(), func() {
		if !request.submitted && m.projectTools.request == request {
			m.projectTools.request = nil
			request.cancel()
		}
	})
	m.forceFrame()
}

func (m *App) handleProjectToolsMessage(msg tea.Msg) (bool, tea.Cmd) {
	switch msg := msg.(type) {
	case projectToolsReviewedMsg:
		request := msg.request
		if !m.projectToolsCurrent(request) {
			return true, nil
		}
		if request.origin != nil {
			body := m.settingsOwner(request.origin.Target)
			if body == nil || !body.ProjectToolsRequestRelevant(*request.origin) {
				m.closeProjectTools()
				return true, nil
			}
		}
		if msg.err != nil || !msg.preview.NeedsDecision || msg.preview.ID == "" {
			m.projectTools.request = nil
			request.cancel()
			if msg.err != nil && request.selection.Explicit && m.Feedback != nil {
				m.Feedback.NotifyFailure("Could not review the project tools", msg.err)
			} else if request.selection.Explicit && m.Feedback != nil {
				m.Feedback.NotifyInfo(msg.preview.Message)
			}
			return true, nil
		}
		request.preview = msg.preview
		if !request.selection.Explicit && (msg.preview.Quiet || !m.ws.ErrandPolicy().AllowsProjectOffer(request.selection.ErrandGeneration) || m.overlayHost == nil || len(m.overlayHost.All()) != 0) {
			m.projectTools.request = nil
			request.cancel()
			m.noticeProjectTools(msg.preview.Review)
			return true, nil
		}
		m.showProjectTools(request)
		return true, nil
	case toolsetup.CloseMsg:
		if request := m.projectTools.request; m.projectToolsCurrent(request) && request.screen == msg.Target && !request.submitted {
			m.closeProjectTools()
		}
		return true, nil
	case toolsetup.DecisionMsg:
		request := m.projectTools.request
		if !m.projectToolsCurrent(request) || request.screen != msg.Target || request.submitted {
			return true, nil
		}
		request.submitted = true
		m.overlayHost.Close(projectToolsOverlay)
		var task tea.Cmd
		if len(msg.Selected) > 0 {
			// Errand does the work. Crude only records that the user answered,
			// so the question is not asked again for this project.
			order := projectToolSetupTask(m.ws.RootPath(), msg.Target.Items(), msg.Selected)
			task = m.taskWorkspaceErrand(prompt.ToolSetupMessage(order), projectToolSetupDisplay(order))
			if m.Feedback != nil {
				m.Feedback.NotifyInfo("Tool setup was sent to Errand. It shows a prompt when it needs your answer.")
			}
		}
		decide := m.clientIOCommand(request.ctx, func(ctx context.Context) tea.Msg {
			result, err := request.port.DecideProjectTools(ctx, request.preview.ID, nil)
			return projectToolsDecidedMsg{request: request, result: result, err: err, quiet: len(msg.Selected) > 0}
		})
		return true, tea.Batch(task, decide)
	case projectToolsDecidedMsg:
		if !m.projectToolsCurrent(msg.request) {
			return true, nil
		}
		m.projectTools.request = nil
		msg.request.cancel()
		if m.Feedback != nil {
			if msg.err != nil {
				m.Feedback.NotifyFailure("Could not finish the code intelligence setup", msg.err)
			} else if msg.result.Message != "" && !msg.quiet {
				m.Feedback.NotifyInfo(msg.result.Message)
			}
		}
		return true, nil
	case TickMsg:
		state := &m.projectTools
		if state.workspace != m.ws || state.generation != m.workspaces.switchGen.Load() {
			m.closeProjectTools()
			*state = projectToolsState{workspace: m.ws, generation: m.workspaces.switchGen.Load()}
		}
		if state.request != nil || m.ws == nil || m.ws.LSPMgr() == nil || !m.ws.AnalysisSettings().Trusted() ||
			m.width == 0 || m.height == 0 || m.overlayHost == nil || len(m.overlayHost.All()) != 0 ||
			m.workspaces.attachPending || m.sessions.lifecyclePending {
			return false, nil
		}
		plan := m.ws.LSPMgr().Assembly()
		policy := m.ws.ErrandPolicy()
		if plan.State == insight.AssemblyReady && !plan.Limited && plan.Generation != state.checked && policy.AllowsProjectOffer(0) {
			state.checked = plan.Generation
			return false, m.requestProjectTools(insight.ProjectToolSetupRequest{ErrandGeneration: policy.Generation}, nil)
		}
	}
	return false, nil
}
