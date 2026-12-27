package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"crude/workspace/projectstore"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/launcher"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace/fileio"

	tea "charm.land/bubbletea/v2"
)

type workspaceDeletePrompt struct {
	ui.Base
	screen         *launcher.Screen
	generation     uint64
	plan           projectstore.Deletion
	deleted        projectstore.Deleted
	busy           bool
	entries        []launcher.WorkspaceEntry
	review         *ui.BatchReview[workspaceReviewItem]
	pending        []workspaceReviewItem
	completed      []projectstore.Deleted
	undoAll        bool
	cancel         context.CancelFunc
	deleteReady    bool
	receiptID      string
	receiptRestore bool
	title          *ui.Label
	detail         *ui.TextArea
	actions        *ui.ActionBar
}
type workspaceDeleteIntent struct {
	target *workspaceDeletePrompt
	action string
}
type workspaceReviewItem struct {
	plan projectstore.Deletion
	err  error
}
type workspaceDeletePreviewMsg struct {
	rows   []workspaceReviewItem
	target *workspaceDeletePrompt
}
type workspaceDeleteResultMsg struct {
	target   *workspaceDeletePrompt
	deleted  projectstore.Deleted
	restored bool
	err      error
}

func newWorkspaceDeletePrompt(th *theme.Theme, screen *launcher.Screen, generation uint64) *workspaceDeletePrompt {
	p := &workspaceDeletePrompt{Base: ui.NewBase("workspace-delete/body"), screen: screen, generation: generation}
	p.title = ui.NewLabel("workspace-delete/title", "", th)
	p.actions = ui.NewActionBar("workspace-delete/actions", ui.NewTokenSet(th))
	p.actions.SetAlignEnd(false)
	p.actions.SetWrap(true)
	p.detail = ui.NewTextArea("workspace-delete/detail", ui.NewTokenSet(th), true)
	p.detail.SetReadOnly(true)
	p.actions.SetCancelAction("cancel")
	p.set("Checking workspace use…", "Preparing a preview.", "Your project files will not be deleted.")
	p.buttons(ui.ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
	return p
}
func (p *workspaceDeletePrompt) set(lines ...string) {
	if len(lines) > 0 {
		p.title.SetText(lines[0])
	}
	if len(lines) > 1 {
		p.detail.SetValue(strings.Join(lines[1:], "\n"))
	} else {
		p.detail.SetValue("")
	}
}
func (p *workspaceDeletePrompt) buttons(buttons ...ui.ActionBarButton) {
	p.deleteReady = false
	for _, button := range buttons {
		if button.Action == "delete" {
			p.deleteReady = button.Enabled
		}
	}
	p.actions.SetButtons(buttons...)
	p.actions.FocusLast()
}
func (p *workspaceDeletePrompt) Children() []ui.Component {
	return []ui.Component{p.title, p.detail, p.actions}
}
func (p *workspaceDeletePrompt) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	p.title.Layout(ctx, ui.Rect{W: r.W, H: min(1, r.H)})
	h := min(r.H, p.actions.HeightAt(ctx, r.W, r.H))
	p.detail.Layout(ctx, ui.Rect{Y: min(2, r.H), W: r.W, H: max(0, r.H-3-h)})
	// A destructive action must not be reachable when its label cannot fit.
	p.actions.SetEnabled("delete", p.deleteReady && !p.busy && r.W >= rendering.VisibleWidth("[ Delete workspace ]  [ Cancel ]"))
	p.actions.Layout(ctx, ui.Rect{Y: r.H - h, W: r.W, H: h})
}
func (p *workspaceDeletePrompt) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.IsKey() {
		if event.Key.Code == tea.KeyEsc {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "cancel"}}
		}
		// Let the native read-only area own scrolling/selection when focused;
		// action-bar focus keeps normal safe-default confirmation behavior.
		return ui.EventResult{}
	}
	return ui.EventResult{}
}
func (p *workspaceDeletePrompt) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if p.busy {
		return ui.EventResult{Handled: true}
	}
	switch action.ID {
	case "delete", "undo", "review", "check", "cancel", "each", "skip":
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return workspaceDeleteIntent{target: p, action: action.ID} }}
	}
	return ui.EventResult{Handled: true}
}
func (p *workspaceDeletePrompt) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: "Delete workspace"}
}

func workspaceDeleteErrorText(err error) string {
	if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok {
		return fault.Message
	}
	return err.Error()
}

func (m *App) openWorkspaceDelete(entry launcher.WorkspaceEntry, remaining ...launcher.WorkspaceEntry) {
	p := newWorkspaceDeletePrompt(m.Theme, m.launcher.screen, m.workspaces.switchGen.Load())
	p.entries = append([]launcher.WorkspaceEntry{entry}, remaining...)
	w, h := min(80, max(24, m.width-4)), min(18, max(5, m.height-4))
	frame := ui.NewWindowFrameWidget(m.Theme, "workspace-delete/frame", ui.FrameDialog, "Delete workspace", p, nil, false, w, h)
	frame.Frame().SetBorderAccent(ui.ColorError)
	frame.Host().Focus(p.actions.ID())
	fw := wm.NewFloatingWindow(string(ui.OverlayWorkspaceDelete), "", frame, w, h, wm.WithDecoration(true), wm.WithMovable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	policy := ui.ModalDialogPolicy()
	policy.Decorated = true
	policy.Movable = true
	m.overlayHost.Open(ui.OverlayWorkspaceDelete, fw, policy, func() {
		if p.cancel != nil {
			p.cancel()
		}
	})
	m.prepareWorkspaceDelete(p)
}

func (m *App) prepareWorkspaceDelete(p *workspaceDeletePrompt) {
	if p.cancel != nil {
		p.cancel()
	}
	owner := m.ws
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	p.cancel = cancel
	p.review = nil
	entries := p.entries
	p.set("Checking workspace use…", "Preparing a preview.", "Your project files will not be deleted.")
	p.buttons(ui.ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
	m.runDetachedAsyncCmd(func() tea.Msg {
		defer cancel()
		result := workspaceDeletePreviewMsg{target: p}
		for _, entry := range entries {
			plan, err := owner.PreviewWorkspaceDeletion(ctx, entry.ID, entry.Path)
			if err == nil && (plan.ID != entry.ID || plan.ProjectDir != entry.Path) {
				err = errors.New("the workspace changed. Review it again")
			}
			if err != nil {
				plan = projectstore.Deletion{ID: entry.ID, ProjectDir: entry.Path, Name: entry.Name}
			}
			result.rows = append(result.rows, workspaceReviewItem{plan, err})
		}
		return result
	})
}
func (m *App) workspaceDeleteWindow(p *workspaceDeletePrompt) *ui.WindowFrameWidget {
	if p == nil || p.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	w := m.overlayHost.Window(ui.OverlayWorkspaceDelete)
	if w == nil {
		return nil
	}
	frame, ok := w.Content.(*ui.WindowFrameWidget)
	if !ok || frame.Body() != p {
		return nil
	}
	return frame
}
func (m *App) refreshWorkspaceDelete(p *workspaceDeletePrompt) {
	if frame := m.workspaceDeleteWindow(p); frame != nil {
		frame.Host().MarkLayout()
		frame.Host().Focus(p.actions.ID())
		frame.MarkContentDirty()
	}
}
func (m *App) applyWorkspaceDeletePreview(msg workspaceDeletePreviewMsg) {
	p := msg.target
	if m.workspaceDeleteWindow(p) == nil {
		return
	}
	if len(msg.rows) == 0 {
		return
	}
	p.review = ui.NewBatchReview(msg.rows)
	m.showWorkspaceReview(p)
}

func (m *App) showWorkspaceReview(p *workspaceDeletePrompt) {
	defer m.refreshWorkspaceDelete(p)
	pos, n := p.review.Position()
	back := ui.ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary}
	remove := ui.ActionBarButton{Label: "Delete workspace", Action: "delete", Enabled: true, Variant: ui.VariantDanger}
	if pos == 0 && n > 1 {
		lines := []string{fmt.Sprintf("Delete %d saved workspaces?", n), "Move sessions, settings, memories and history to recovery. Project files stay. You can undo this."}
		remove.Label = fmt.Sprintf("Delete %d", n)
		for _, row := range p.review.Approved() {
			text := fmt.Sprintf("%s (%d sessions)", row.plan.ProjectDir, row.plan.SessionCount)
			if row.err != nil || row.plan.Issue != nil {
				remove.Enabled = false
				text = row.plan.ProjectDir + " (unavailable)"
			}
			lines = append(lines, text)
		}
		if !remove.Enabled {
			lines = append(lines, "Review each workspace. Skip the ones you cannot delete.")
		}
		p.set(lines...)
		p.buttons(remove, ui.ActionBarButton{Label: "Review each", Action: "each", Enabled: true}, back)
		return
	}
	item := p.review.Current()
	p.plan = item.plan
	buttons := []ui.ActionBarButton{remove}
	title := "Delete " + item.plan.Name + "?"
	lines := []string{item.plan.ProjectDir, fmt.Sprintf("%d saved sessions, workspace settings, memory and history.", item.plan.SessionCount), "Project files will not be changed.", "Saved data moves to recovery storage; Undo is available."}
	if item.err != nil || item.plan.Issue != nil {
		title = "Workspace could not be reviewed"
		lines = []string{item.plan.ProjectDir}
		if issue := item.plan.Issue; issue != nil {
			title = issue.Title
			lines = append(lines, issue.Summary, issue.Detail, issue.Guidance)
		} else {
			lines = append(lines, workspaceDeleteErrorText(item.err))
		}
		lines = append(lines, "No saved data was deleted. Project files are unchanged.")
		buttons = []ui.ActionBarButton{{Label: "Review again", Action: "review", Enabled: true, Variant: ui.VariantPrimary}}
	}
	if n > 1 {
		title = fmt.Sprintf("%d of %d: %s", pos, n, title)
		lines = append(lines, "Crude applies your choices after the last workspace.")
		buttons = append(buttons, ui.ActionBarButton{Label: "Skip", Action: "skip", Enabled: true})
	}
	p.set(append([]string{title}, lines...)...)
	p.buttons(append(buttons, back)...)
}

func (m *App) handleWorkspaceDeleteIntent(msg workspaceDeleteIntent) tea.Cmd {
	p := msg.target
	if m.workspaceDeleteWindow(p) == nil || p.busy {
		return nil
	}
	if msg.action == "each" && p.actions.ActionEnabled("each") {
		p.review.Start()
		m.showWorkspaceReview(p)
		return nil
	}
	if msg.action == "delete" || msg.action == "skip" {
		if p.review == nil || !p.actions.ActionEnabled(msg.action) {
			return nil
		}
		if pos, _ := p.review.Position(); pos > 0 && !p.review.Decide(msg.action == "delete") {
			m.showWorkspaceReview(p)
			return nil
		}
		p.pending = p.review.Approved()
		if len(p.pending) == 0 {
			m.overlayHost.Close(ui.OverlayWorkspaceDelete)
			return nil
		}
		for _, item := range p.pending {
			if item.err != nil || item.plan.Issue != nil {
				return nil
			}
		}
		return m.runWorkspaceChange(p, false)
	}
	if msg.action == "cancel" {
		m.overlayHost.Close(ui.OverlayWorkspaceDelete)
		return nil
	}
	if msg.action == "review" && p.actions.ActionEnabled("review") {
		m.prepareWorkspaceDelete(p)
		m.refreshWorkspaceDelete(p)
		return nil
	}
	if msg.action == "check" && p.actions.ActionEnabled("check") {
		observer, ok := m.ws.(shellport.SavedWorkspaceDeletionReceipts)
		if !ok || p.receiptID == "" {
			return nil
		}
		p.busy = true
		p.actions.SetEnabled("check", false)
		p.title.SetText("Checking the original result…")
		m.refreshWorkspaceDelete(p)
		id, restored, deleted := p.receiptID, p.receiptRestore, p.deleted
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			receipt, err := observer.WorkspaceDeletionReceipt(ctx, id)
			if err != nil {
				return workspaceDeleteResultMsg{target: p, restored: restored, deleted: deleted, err: &coreclient.UncertainError{RequestID: id, Cause: err}}
			}
			method := coreprotocol.WorkspaceDelete
			if restored {
				method = coreprotocol.WorkspaceRestore
			}
			if receipt.RequestID != id || receipt.Response.ID != id || receipt.State != "completed" || receipt.Method != method {
				return workspaceDeleteResultMsg{target: p, restored: restored, deleted: deleted, err: &coreclient.UncertainError{RequestID: id, Cause: errors.New("the original operation has no confirmed result yet; no action was repeated")}}
			}
			if receipt.Response.Error != nil {
				return workspaceDeleteResultMsg{target: p, restored: restored, deleted: deleted, err: receipt.Response.Error}
			}
			var out coreprotocol.WorkspaceDeletionResult
			if err := coreprotocol.Decode(receipt.Response.Payload, &out); err != nil {
				return workspaceDeleteResultMsg{target: p, restored: restored, deleted: deleted, err: &coreclient.UncertainError{RequestID: id, Cause: err}}
			}
			if out.Warning != "" {
				err = fileio.CommittedWarning(out.Warning)
			}
			return workspaceDeleteResultMsg{target: p, restored: restored, deleted: out.Deleted, err: err}
		}
	}
	if msg.action != "undo" || !p.actions.ActionEnabled("undo") || len(p.completed) == 0 {
		return nil
	}
	p.undoAll = true
	return m.runWorkspaceChange(p, true)
}

func (m *App) runWorkspaceChange(p *workspaceDeletePrompt, restore bool) tea.Cmd {
	if restore {
		p.deleted = p.completed[len(p.completed)-1]
	} else {
		p.plan = p.pending[0].plan
		p.pending = p.pending[1:]
	}
	p.busy = true
	p.actions.SetEnabled("delete", false)
	p.actions.SetEnabled("undo", false)
	p.actions.SetEnabled("cancel", false)
	p.actions.SetEnabled("skip", false)
	p.actions.SetEnabled("each", false)
	p.title.SetText("Moving saved data to recovery…")
	if restore {
		p.title.SetText("Restoring workspace…")
	}
	m.refreshWorkspaceDelete(p)
	plan, deleted, owner := p.plan, p.deleted, m.ws
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if restore {
			return workspaceDeleteResultMsg{target: p, deleted: deleted, restored: true, err: owner.RestoreDeletedWorkspace(ctx, deleted)}
		}
		result, err := owner.DeleteSavedWorkspace(ctx, plan)
		return workspaceDeleteResultMsg{target: p, deleted: result, err: err}
	}
}
func (m *App) applyWorkspaceDeleteResult(msg workspaceDeleteResultMsg) {
	p := msg.target
	if m.workspaceDeleteWindow(p) == nil {
		return
	}
	p.busy = false
	if msg.err != nil && !fileio.WriteCommitted(msg.err) {
		p.pending = nil
		p.undoAll = false
		var uncertain *coreclient.UncertainError
		var fault *coreprotocol.Fault
		unknown := errors.As(msg.err, &uncertain) || errors.As(msg.err, &fault) && strings.HasPrefix(fault.Code, "outcome_")
		if unknown {
			p.set("Crude cannot confirm the result", "Project files were not changed.", "Do not repeat the removal. Choose Check result first.", "", "Details: "+msg.err.Error())
			if uncertain != nil {
				p.receiptID, p.receiptRestore, p.deleted = uncertain.RequestID, msg.restored, msg.deleted
			}
			_, canObserve := m.ws.(shellport.SavedWorkspaceDeletionReceipts)
			p.buttons(ui.ActionBarButton{Label: "Check result", Action: "check", Enabled: canObserve && p.receiptID != "", Variant: ui.VariantPrimary}, ui.ActionBarButton{Label: "Close", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
		} else if len(p.completed) > 0 && !msg.restored {
			p.set("Workspace deletion stopped", workspaceDeleteErrorText(msg.err), fmt.Sprintf("Crude moved %d workspaces to recovery.", len(p.completed)))
			p.buttons(ui.ActionBarButton{Label: "Undo changes", Action: "undo", Enabled: true}, ui.ActionBarButton{Label: "Close", Action: "cancel", Enabled: true})
		} else if msg.restored {
			p.set("Workspace could not be restored", workspaceDeleteErrorText(msg.err), "Recovery data was kept at:", msg.deleted.RecoveryPath, "Project files are unchanged.")
			p.buttons(ui.ActionBarButton{Label: "Close", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
		} else {
			p.set("Workspace was not deleted", workspaceDeleteErrorText(msg.err), "Review again after resolving the issue. Project files are unchanged.")
			p.buttons(ui.ActionBarButton{Label: "Review again", Action: "review", Enabled: true, Variant: ui.VariantPrimary}, ui.ActionBarButton{Label: "Close", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
		}
	} else if msg.restored {
		if len(p.completed) > 0 {
			p.completed = p.completed[:len(p.completed)-1]
		}
		if p.undoAll && len(p.completed) > 0 && msg.err == nil {
			m.runDetachedAsyncCmd(m.runWorkspaceChange(p, true))
			return
		}
		p.set("Workspace restored", msg.deleted.ProjectDir)
		if len(p.entries) > 1 {
			p.set("Restored saved workspaces", "Project files are unchanged.")
		}
		p.buttons(ui.ActionBarButton{Label: "Done", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
	} else {
		p.deleted = msg.deleted
		p.completed = append(p.completed, msg.deleted)
		// The App owns the recent-workspace catalog. Remove the committed
		// resource there as well as in Home so an unmounted Home cannot leave
		// a deleted entry in the sidebar while the asynchronous refresh runs.
		for i, info := range m.workspaces.infos {
			if info.ID == msg.deleted.ID {
				m.workspaces.infos = append(m.workspaces.infos[:i], m.workspaces.infos[i+1:]...)
				break
			}
		}
		if p.screen != nil && p.screen == m.launcher.screen {
			p.screen.RemoveWorkspace(msg.deleted.ID)
		}
		if len(p.pending) > 0 && msg.err == nil {
			m.runDetachedAsyncCmd(m.runWorkspaceChange(p, false))
			return
		}
		p.set("Workspace deleted", msg.deleted.Name, "Project files are unchanged. Saved data can be restored.", "Recovery location:", msg.deleted.RecoveryPath)
		undo := "Undo"
		if len(p.completed) > 1 {
			undo = "Undo all"
			lines := []string{fmt.Sprintf("Deleted %d saved workspaces", len(p.completed)), "Project files are unchanged. Recovery locations:"}
			for _, d := range p.completed {
				lines = append(lines, d.ProjectDir+" : "+d.RecoveryPath)
			}
			p.set(lines...)
		}
		p.buttons(ui.ActionBarButton{Label: undo, Action: "undo", Enabled: true, Variant: ui.VariantPrimary}, ui.ActionBarButton{Label: "Done", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
		if len(p.completed) == 1 {
			m.Feedback.NotifyInfo("Workspace removed. Backup: " + msg.deleted.RecoveryPath)
		}
	}
	if fileio.WriteCommitted(msg.err) {
		m.Feedback.NotifyErrorDetail("Workspace change applied. Crude could not confirm the save.", msg.err.Error())
	}
	if msg.err == nil || fileio.WriteCommitted(msg.err) {
		m.refreshLauncherAsync(m.ws.RootPath())
	}
	m.refreshWorkspaceDelete(p)
}
