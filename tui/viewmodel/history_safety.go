package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace/livedoc"
	"crude/workspace/localhistory"
)

const historySafetyConfirmOverlay ui.OverlayID = "history-safety-confirm"

type historySafetyView struct {
	owner      shellport.Workspace
	port       shellport.HistorySafety
	generation uint64
	screen     *historyscreen.SafetyScreen
	page       livedoc.HistorySafetyPage
	detail     bool
	sequence   uint64
	cancel     context.CancelFunc
	confirm    *historySafetyConsent
}

type historySafetyConsent struct {
	view    *historySafetyView
	detail  livedoc.HistorySafetyDetail
	request livedoc.HistorySafetyChangeRequest
}

type historySafetyReadMsg struct {
	view     *historySafetyView
	sequence uint64
	kind     string
	page     livedoc.HistorySafetyPage
	detail   livedoc.HistorySafetyDetail
	plan     localhistory.RestorePlan
	err      error
}

type historySafetyOperation struct {
	owner      shellport.Workspace
	port       shellport.HistorySafety
	generation uint64
	request    livedoc.HistorySafetyChangeRequest
	busy       bool
	requestID  string
	cancel     context.CancelFunc
	run        tea.Cmd
}

type historySafetyResultMsg struct {
	operation *historySafetyOperation
	result    livedoc.HistorySafetyChangeResult
	err       error
}

func (m *App) historySafetyVisible(v *historySafetyView) bool {
	if v == nil || m.history.safety != v || v.owner != m.ws || v.generation != m.workspaces.switchGen.Load() ||
		m.asyncIOStopped.Load() || m.overlayHost == nil {
		return false
	}
	fw := m.overlayHost.Window(ui.OverlayLocalHistory)
	if fw == nil {
		return false
	}
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	return ok && frame.Body() == v.screen
}

func (m *App) mountHistoryBody(body ui.Component) {
	if m.overlayHost == nil {
		return
	}
	fw := m.overlayHost.Window(ui.OverlayLocalHistory)
	if fw == nil {
		return
	}
	width, height := fw.Size()
	title := "Kept for review"
	if _, restore := body.(*historyscreen.Screen); restore {
		title = "Restore preview"
	}
	frame := ui.NewWindowFrameWidget(m.Theme, ui.NewID(ui.RootID, "local-history-frame"),
		m.windowRole(), title, body, nil, true, width, height)
	fw.Title = title
	frame.SetMarkContentDirty(fw.MarkContentDirty)
	fw.SetContent(frame)
	m.presentPhoneSheet(fw)
	m.forceFrame()
}

func (m *App) closeHistorySafetyView() {
	if v := m.history.safety; v != nil {
		v.sequence++
		if v.cancel != nil {
			v.cancel()
		}
		if m.overlayHost != nil {
			m.overlayHost.Close(historySafetyConfirmOverlay)
		}
	}
	m.history.safety = nil
}

func (m *App) openHistorySafety() tea.Cmd {
	port, ok := m.ws.(shellport.HistorySafety)
	if !ok || m.history.screen == nil || m.history.operation != nil {
		return nil
	}
	m.closeHistorySafetyView()
	v := &historySafetyView{owner: m.ws, port: port, generation: m.workspaces.switchGen.Load(), screen: historyscreen.NewSafety(m.Theme)}
	m.history.safety = v
	m.mountHistoryBody(v.screen)
	if op := m.history.safetyOperation; op != nil && op.owner == m.ws && op.generation == v.generation {
		v.screen.SetPending(op.requestID, op.busy)
		m.markHistorySafetyDirty()
		return nil
	}
	return m.historySafetyRead(v, "page", "")
}

func (m *App) markHistorySafetyDirty() {
	if m.overlayHost != nil {
		if fw := m.overlayHost.Window(ui.OverlayLocalHistory); fw != nil {
			if framed, ok := fw.Content.(*ui.WindowFrameWidget); ok && framed.ComponentWidget != nil {
				framed.Host().MarkLayout()
			}
			fw.MarkContentDirty()
		}
	}
	m.forceFrame()
}

func (m *App) historySafetyRead(v *historySafetyView, kind, key string) tea.Cmd {
	if !m.historySafetyVisible(v) || m.history.safetyOperation != nil {
		return nil
	}
	if v.cancel != nil {
		v.cancel()
	}
	v.sequence++
	sequence := v.sequence
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	v.cancel = cancel
	v.screen.SetLoading("Reading the review…")
	m.markHistorySafetyDirty()
	// All owners/options are captured before leaving Update. The existing
	// client-I/O owner cancels and joins reads at workspace switch/shutdown.
	port, store := v.port, v.owner.LocalHistory()
	options := historySnapshotOptions(v.owner.LoadAppSettings().LocalHistory)
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		msg := historySafetyReadMsg{view: v, sequence: sequence, kind: kind}
		switch kind {
		case "page":
			msg.page, msg.err = port.ListHistorySafety(ctx, livedoc.HistorySafetyListRequest{Cursor: key, Limit: 100})
		case "inspect":
			msg.detail, msg.err = port.InspectHistorySafety(ctx, key)
		case "restore":
			if store == nil {
				msg.err = errors.New("local history is unavailable")
			} else {
				msg.plan, msg.err = store.PlanRestore(ctx, key, options)
			}
		}
		return msg
	})
}

func (m *App) applyHistorySafetyRead(msg historySafetyReadMsg) tea.Cmd {
	v := msg.view
	if !m.historySafetyVisible(v) || msg.sequence != v.sequence {
		return nil
	}
	v.cancel = nil
	var uncertain *coreclient.UncertainError
	knownCleanup := errors.As(msg.err, &uncertain) && uncertain.ResultKnown
	if msg.err != nil && !knownCleanup {
		v.screen.SetError("Could not read the review protection.")
		m.Feedback.NotifyFailure("Could not read the review protection", msg.err)
	} else {
		switch msg.kind {
		case "page":
			v.page, v.detail = msg.page, false
			v.screen.SetPage(msg.page)
		case "inspect":
			v.detail = true
			v.screen.SetDetail(msg.detail)
		case "restore":
			m.closeHistorySafetyView()
			m.history.screen.Begin(historyscreen.PreviewRequest{SnapshotID: msg.plan.TargetSnapshotID, Heading: "Restore the files to this kept copy?"})
			m.mountHistoryBody(m.history.screen)
			m.deliverRestoreState(historyscreen.PlanMsg{Plan: msg.plan, Generation: m.history.screen.Request().Generation}, false)
		}
		if knownCleanup && m.ws.Logger() != nil {
			m.ws.Logger().Warn("HISTORY", "safety_read_cleanup", "error", msg.err)
		}
	}
	m.markHistorySafetyDirty()
	return nil
}

func (m *App) handleHistorySafetyAction(action *ui.Action) tea.Cmd {
	if action == nil {
		return nil
	}
	if action.ID == historyscreen.ActionSafetyOpen {
		return m.openHistorySafety()
	}
	v := m.history.safety
	if !m.historySafetyVisible(v) || v.confirm != nil {
		return nil
	}
	key, _ := action.Payload.(string)
	switch action.ID {
	case historyscreen.ActionSafetyInspect:
		return m.historySafetyRead(v, "inspect", key)
	case historyscreen.ActionSafetyNext:
		return m.historySafetyRead(v, "page", key)
	case historyscreen.ActionSafetyRefresh:
		return m.historySafetyRead(v, "page", "")
	case historyscreen.ActionSafetyRestore:
		return m.historySafetyRead(v, "restore", key)
	case historyscreen.ActionSafetyBack:
		if m.history.safetyOperation == nil && v.detail {
			v.sequence++
			if v.cancel != nil {
				v.cancel()
				v.cancel = nil
			}
			v.detail = false
			v.screen.SetPage(v.page)
			m.markHistorySafetyDirty()
		} else {
			// The list is the first view of this dialog: Back closes it.
			m.closeHistorySafetyView()
			m.overlayHost.Close(ui.OverlayLocalHistory)
		}
	case historyscreen.ActionSafetyRelease, historyscreen.ActionSafetyReprotect:
		m.confirmHistorySafety(action.ID == historyscreen.ActionSafetyRelease)
	case historyscreen.ActionSafetyCheck:
		return m.historySafetyCheck(key)
	}
	return nil
}

func (m *App) confirmHistorySafety(release bool) {
	v := m.history.safety
	if !m.historySafetyVisible(v) || m.history.safetyOperation != nil || v.confirm != nil {
		return
	}
	detail, ok := v.screen.SelectedDetail()
	if !ok || detail.InspectionDigest == "" || release && !detail.CanRelease || !release && !detail.CanReprotect {
		v.screen.SetBusy(false)
		return
	}
	action, title, label, severity := "reprotect", "Keep safety protected", "Keep protected again", ui.ConfirmPromptQuestion
	explanation := "Keep this snapshot when Crude removes older copies. This does not restore any files."
	if release {
		action, title, label, severity = "release", "Release safety protection", "Release protection", ui.ConfirmPromptDanger
		explanation = "Crude can remove this snapshot when it clears older copies. You can protect it again only while it exists."
	}
	consent := &historySafetyConsent{view: v, detail: detail, request: livedoc.HistorySafetyChangeRequest{
		Reference: detail.Reference, SnapshotID: detail.SnapshotID, OperationID: detail.Preview.ID,
		OperationDigest: detail.Preview.Digest, ExpectedRevision: detail.Revision,
		InspectionDigest: detail.InspectionDigest, Action: action,
	}}
	v.confirm = consent
	v.screen.SetBusy(true)
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: title, Question: label + "?", Severity: severity,
		Detail: fmt.Sprintf("Reference: %s\nSnapshot: %s\nOriginal outcome: %s\n%s",
			detail.Reference, detail.SnapshotID, detail.OriginalState, explanation),
		Width: min(76, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: label, ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	w, h := frame.Measure(m.width, m.height)
	w, h = min(w, max(1, m.width)), min(h, max(1, m.height))
	fw := wm.NewFloatingWindow(string(historySafetyConfirmOverlay), "", frame, w, h,
		wm.WithMovable(true), wm.WithResizable(false), wm.WithClosable(false), wm.WithModal(true),
		wm.WithFocusable(true), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.RegisterContentHandler(historySafetyConfirmOverlay, func(_ *ui.OverlayHost, win *wm.FloatingWindow, x, y int, _ tea.Msg) tea.Cmd {
		if choice := confirmFrameButtonAt(win, x, y); choice >= 0 {
			return m.resolveHistorySafetyConsent(choice == 0)
		}
		return nil
	})
	m.overlayHost.RegisterHoverHandler(historySafetyConfirmOverlay, func(_ *ui.OverlayHost, win *wm.FloatingWindow, x, y int, _ tea.MouseButton) {
		if widget, ok := win.Content.(*ui.ComponentWidget); ok {
			ui.SetConfirmHover(widget, confirmFrameButtonAt(win, x, y))
		}
	})
	policy := ui.ModalDialogPolicy()
	policy.Movable = true
	m.overlayHost.Open(historySafetyConfirmOverlay, fw, policy, func() {
		if v.confirm == consent {
			v.confirm = nil
			v.screen.SetBusy(false)
			m.markHistorySafetyDirty()
		}
	})
	m.forceFrame()
}

func (m *App) resolveHistorySafetyConsent(approve bool) tea.Cmd {
	v := m.history.safety
	if !m.historySafetyVisible(v) || v.confirm == nil {
		return nil
	}
	consent := v.confirm
	current, ok := v.screen.SelectedDetail()
	top := m.overlayHost.Top()
	valid := ok && current.Reference == consent.detail.Reference && current.InspectionDigest == consent.detail.InspectionDigest &&
		top != nil && top.ID == historySafetyConfirmOverlay && consent.view == v
	m.overlayHost.Close(historySafetyConfirmOverlay)
	if !approve || !valid || m.history.safetyOperation != nil {
		return nil
	}
	op := &historySafetyOperation{owner: v.owner, port: v.port, generation: v.generation,
		request: consent.request, busy: true}
	m.history.safetyOperation = op
	v.screen.SetPending("", true)
	m.markHistorySafetyDirty()
	return m.historySafetyCommand(op, func(ctx context.Context) historySafetyResultMsg {
		result, err := op.port.ChangeHistorySafetyProtection(ctx, op.request)
		return historySafetyResultMsg{operation: op, result: result, err: err}
	})
}

func (m *App) handleHistorySafetyConfirmInput(msg tea.Msg) (bool, tea.Cmd) {
	v := m.history.safety
	if v == nil || v.confirm == nil || m.overlayHost == nil {
		return false, nil
	}
	top := m.overlayHost.Top()
	if top == nil || top.ID != historySafetyConfirmOverlay {
		return false, nil
	}
	widget, ok := top.Window.Content.(*ui.ComponentWidget)
	if !ok {
		return true, m.resolveHistorySafetyConsent(false)
	}
	switch key := msg.(type) {
	case tea.KeyPressMsg:
		m.forceFrame()
		switch key.Code {
		case tea.KeyEsc:
			return true, m.resolveHistorySafetyConsent(false)
		case tea.KeyEnter:
			return true, m.resolveHistorySafetyConsent(ui.ConfirmButtonIndexFromID(widget.Host().Focused()) == 0)
		case tea.KeyLeft, tea.KeyUp:
			ui.MoveConfirmFocus(widget, -1, 2)
		case tea.KeyRight, tea.KeyDown, tea.KeyTab:
			delta := 1
			if key.Code == tea.KeyTab && key.Mod.Contains(tea.ModShift) {
				delta = -1
			}
			ui.MoveConfirmFocus(widget, delta, 2)
		}
		return true, nil
	case tea.PasteMsg, tea.MouseWheelMsg:
		return true, nil
	}
	return false, nil
}

func (m *App) historySafetyCommand(op *historySafetyOperation, work func(context.Context) historySafetyResultMsg) tea.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	op.cancel = cancel
	var once sync.Once
	var result historySafetyResultMsg
	op.run = func() tea.Msg { once.Do(func() { defer cancel(); result = work(ctx) }); return result }
	return op.run
}

func (m *App) historySafetyCheck(id string) tea.Cmd {
	op := m.history.safetyOperation
	if op == nil || op.busy || id == "" || op.requestID != id || op.owner != m.ws ||
		op.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	op.busy = true
	if m.historySafetyVisible(m.history.safety) {
		m.history.safety.screen.SetPending(op.requestID, true)
		m.markHistorySafetyDirty()
	}
	return m.historySafetyCommand(op, func(ctx context.Context) historySafetyResultMsg {
		msg := historySafetyResultMsg{operation: op}
		receipt, err := op.port.HistorySafetyReceipt(ctx, id)
		if err != nil {
			msg.err = err
			return msg
		}
		if receipt.RequestID != id || receipt.Method != coreprotocol.HistorySafetyChange || receipt.State != "completed" {
			msg.err = errors.New("original safety disposition is not a confirmed completed receipt; do not repeat")
			return msg
		}
		var out coreprotocol.HistorySafetyReply
		if receipt.Response.Error != nil {
			msg.err = receipt.Response.Error
		} else if msg.err = coreprotocol.Decode(receipt.Response.Payload, &out); msg.err == nil {
			msg.result = out.Result
			if msg.result.State == "unconfirmed" {
				// A matching append-only event is positive metadata commitment
				// evidence. Absence of one is never a no-effect verdict.
				detail, readErr := op.port.InspectHistorySafety(ctx, op.request.Reference)
				if readErr == nil && detail.LastEvent != nil && detail.LastEvent.Change.RequestID == id {
					msg.result.State, msg.result.Event, msg.result.Error = "committed", *detail.LastEvent, ""
				}
			}
		}
		return msg
	})
}

func (m *App) applyHistorySafetyResult(msg historySafetyResultMsg) tea.Cmd {
	op := msg.operation
	if op == nil || m.history.safetyOperation != op || op.owner != m.ws || op.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	op.busy = false
	result := msg.result
	exact := result.Reference == op.request.Reference && result.SnapshotID == op.request.SnapshotID && result.RequestID != "" &&
		(op.requestID == "" || result.RequestID == op.requestID)
	committed := confirmsHistorySafetyCommit(op, result)
	var uncertain *coreclient.UncertainError
	if committed || exact && result.State == "refused" {
		m.history.safetyOperation = nil
		visible := m.historySafetyVisible(m.history.safety)
		if !committed {
			m.Feedback.NotifyErrorDetail("Crude did not change protection. Review the current protection before you confirm again.", result.Error)
		} else if !visible {
			if op.request.Action == "release" {
				m.Feedback.NotifyInfo("Snapshot protection released.")
			} else {
				m.Feedback.NotifyInfo("Snapshot protection restored.")
			}
		}
		if msg.err != nil && m.ws.Logger() != nil {
			m.ws.Logger().Warn("HISTORY", "safety_change_cleanup", "request", result.RequestID, "error", msg.err)
		}
		if visible {
			return m.historySafetyRead(m.history.safety, "inspect", op.request.Reference)
		}
		return nil
	}
	unknownOutcome := errors.As(msg.err, &uncertain)
	switch {
	case unknownOutcome:
		if op.requestID == "" {
			op.requestID = uncertain.RequestID
		}
	case exact && result.State == "unconfirmed":
		op.requestID = result.RequestID
	}
	diagnostic := result.Error
	if msg.err != nil {
		diagnostic = msg.err.Error()
	}
	visible := m.historySafetyVisible(m.history.safety)
	if unknownOutcome || op.requestID != "" {
		// Notices retain the failure as history. Only the live reader can
		// offer a check, so a resolved notice never advertises a stale action.
		m.Feedback.NotifyErrorDetail("Crude could not confirm a snapshot protection change.", diagnostic)
		if visible {
			m.history.safety.screen.SetPending(op.requestID, false)
		}
	} else {
		m.history.safetyOperation = nil
		const review = "Crude could not confirm the change. Review the current protection before you confirm again."
		m.Feedback.NotifyErrorDetail(review, diagnostic)
		if visible {
			m.history.safety.screen.SetError(review)
		}
	}
	if visible {
		m.markHistorySafetyDirty()
	}
	return nil
}

func confirmsHistorySafetyCommit(op *historySafetyOperation, result livedoc.HistorySafetyChangeResult) bool {
	return op != nil && result.Reference == op.request.Reference && result.SnapshotID == op.request.SnapshotID &&
		result.RequestID != "" && (op.requestID == "" || result.RequestID == op.requestID) &&
		result.State == "committed" && !result.SnapshotDeleted && result.Event.ID != "" &&
		result.Event.Reference == op.request.Reference && result.Event.SnapshotID == op.request.SnapshotID &&
		result.Event.Action == op.request.Action && result.Event.Revision == op.request.ExpectedRevision+1 &&
		result.Event.Change.Reference == op.request.Reference && result.Event.Change.SnapshotID == op.request.SnapshotID &&
		result.Event.Change.Action == op.request.Action && result.Event.Change.ExpectedRevision == op.request.ExpectedRevision &&
		result.Event.Change.RequestID == result.RequestID && result.Event.Change.Evidence.OperationID == op.request.OperationID &&
		result.Event.Change.Evidence.OperationDigest == op.request.OperationDigest
}

// StopAsyncIO calls this only after the program loop has stopped. Observe the
// original once-guarded mutation to completion, never start a replacement.
func (m *App) stopHistorySafetyOperation() {
	m.closeHistorySafetyView()
	if op := m.history.safetyOperation; op != nil && op.cancel != nil {
		op.cancel()
		if op.run != nil {
			op.run()
		}
	}
}
