package viewmodel

import (
	"context"
	"fmt"
	"time"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace/livedoc"

	tea "charm.land/bubbletea/v2"
)

const reviewedEditOverlay ui.OverlayID = "reviewed-edit-preview"

// Rename and code actions compose the same immutable review/receipt owner.
// These are presentation labels, not behavioral modes or caller-authored edits.
type reviewedEditDialogRequest struct {
	owner                                    *editor.Editor
	revision                                 uint64
	generation                               uint64
	filePath                                 string
	preview                                  livedoc.ReviewedEditPreview
	port                                     shellport.ReviewedEdits
	title, intro, applyLabel, committedLabel string
	retire                                   func(context.Context) error
}

type reviewedEditAppliedMsg struct {
	preview    *reviewedEditDialog
	generation uint64
	result     livedoc.ReviewedEditResult
	err        error
}
type reviewedEditReleasedMsg struct {
	preview    *reviewedEditDialog
	generation uint64
	err        error
}
type reviewedEditCleanupMsg struct {
	request reviewedEditDialogRequest
	err     error
}
type reviewedEditActionMsg struct {
	preview *reviewedEditDialog
	action  string
}
type reviewedEditDialog struct {
	ui.Base
	review    *gitdiff.Review
	bar       *ui.ActionBar
	request   reviewedEditDialogRequest
	busy      bool
	attempted bool
	released  bool
	cancel    context.CancelFunc
}

func newReviewedEditDialog(th *theme.Theme, msg reviewedEditDialogRequest) *reviewedEditDialog {
	tokens := ui.NewTokenSet(th)
	p := &reviewedEditDialog{Base: ui.NewBase("reviewed-edit/body"), request: msg}
	p.review = gitdiff.NewReview("reviewed-edit/detail", tokens)
	intro := msg.intro + "\nCrude saves a Local History copy before it changes files."
	allCreated := len(msg.preview.Files) != 0
	for _, file := range msg.preview.Files {
		allCreated = allCreated && file.Created
	}
	if allCreated {
		intro = msg.intro + "\nCrude creates new files and changes no existing file."
	}
	files, err := gitdiff.PatchFiles(msg.preview.Text)
	if err != nil {
		intro += "\n\n" + msg.preview.Text // never ask about a change that is not shown
	}
	p.review.Set(intro, files)
	p.bar = ui.NewActionBar("reviewed-edit/actions", tokens, ui.ActionBarButton{Label: msg.applyLabel, Action: "apply", Enabled: true, Variant: ui.VariantPrimary}, ui.ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
	p.bar.SetCancelAction("cancel")
	p.bar.FocusLast()
	return p
}
func (p *reviewedEditDialog) Children() []ui.Component { return []ui.Component{p.review, p.bar} }
func (p *reviewedEditDialog) Measure(ctx ui.LayoutContext, c ui.Constraints) ui.Size {
	size := p.review.Measure(ctx, ui.Constraints{MaxW: c.MaxW, MaxH: max(0, c.MaxH-2)})
	return c.ClampSize(ui.Size{W: c.MaxW, H: size.H + 2})
}
func (p *reviewedEditDialog) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	p.review.Layout(ctx, ui.Rect{W: r.W, H: max(0, r.H-2)})
	p.bar.Layout(ctx, ui.Rect{Y: max(0, r.H-1), W: r.W, H: min(1, r.H)})
}
func (p *reviewedEditDialog) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}
func (p *reviewedEditDialog) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.IsKey() && event.Key.Code == tea.KeyEsc {
		return p.HandleAction(ctx, ui.Action{ID: "cancel"})
	}
	if event.IsKey() {
		switch event.Key.Code {
		case tea.KeyPgUp, tea.KeyPgDown, tea.KeyUp, tea.KeyDown, tea.KeyHome, tea.KeyEnd:
			return p.review.Scroll(ctx, event)
		case tea.KeyTab:
			return reviewFocus(p.bar.ID()) // the change gives the focus back
		}
		return p.bar.Handle(ctx, event)
	}
	return ui.EventResult{}
}
func (p *reviewedEditDialog) HandleAction(_ ui.EventContext, a ui.Action) ui.EventResult {
	if p.busy {
		return ui.EventResult{Handled: true}
	}
	switch a.ID {
	case "actionbar.exit.forward", "actionbar.exit.backward":
		return reviewFocus(p.review.FocusID())
	case "apply", "cancel", "inspect":
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return reviewedEditActionMsg{p, a.ID} }}
	}
	return ui.EventResult{}
}

// ComparisonDocuments is the change that the dialog asks about.
func (p *reviewedEditDialog) ComparisonDocuments() []*gitdiff.Document {
	return []*gitdiff.Document{p.review.Changes()}
}

// reviewFocus moves the keyboard focus inside a dialog.
func reviewFocus(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

func (p *reviewedEditDialog) SetTokens(tokens *ui.TokenSet) {
	p.review.SetTokens(tokens)
	p.bar.SetTokens(tokens)
}

func releaseReviewedEditPreview(msg reviewedEditDialogRequest) tea.Cmd {
	if msg.port == nil || msg.preview.ID == "" {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := msg.port.ReleaseReviewedEdit(ctx, msg.preview.ID, msg.preview.Digest)
		if err == nil && msg.retire != nil {
			err = msg.retire(ctx)
		}
		return reviewedEditCleanupMsg{msg, err}
	}
}

func retireReviewedEditRequest(msg reviewedEditDialogRequest) tea.Cmd {
	if msg.retire == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return reviewedEditCleanupMsg{msg, msg.retire(ctx)}
	}
}

func (m *App) showReviewedEditDialog(msg reviewedEditDialogRequest) {
	p := newReviewedEditDialog(m.Theme, msg)
	m.lsp.popup.EditPreview = p
	w, h := min(120, max(1, m.width-4)), max(1, m.height-4)
	frame := ui.NewWindowFrameWidget(m.Theme, "reviewed-edit/frame", ui.FrameDialog, msg.title, p, nil, false, w, h)
	size := frame.Frame().Measure(ui.LayoutContext{}, ui.Constraints{
		MinW: w, MaxW: w, MinH: min(10, h), MaxH: h,
	})
	w, h = size.W, size.H
	frame.Host().Focus(p.bar.ID())
	fw := wm.NewFloatingWindow(string(reviewedEditOverlay), "", frame, w, h, wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.Open(reviewedEditOverlay, fw, ui.ModalDialogPolicy(), func() {
		if p.cancel != nil {
			p.cancel()
		}
		if !p.attempted && !p.released {
			m.runDetachedAsyncCmd(releaseReviewedEditPreview(p.request))
		} else if !p.released {
			m.runDetachedAsyncCmd(retireReviewedEditRequest(p.request))
		}
		if m.lsp.popup.EditPreview == p {
			m.lsp.popup.EditPreview = nil
		}
	})
}

func (m *App) markReviewedEditDirty(p *reviewedEditDialog) {
	if p == nil || m.lsp.popup.EditPreview != p || m.overlayHost == nil {
		return
	}
	fw := m.overlayHost.Window(reviewedEditOverlay)
	if fw == nil {
		return
	}
	if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok && frame.Body() == p {
		// Replacing Apply/Cancel with Working or Check result/Close replaces
		// button children. Their bounds and control registry must be rebuilt,
		// not merely repaint the old tree with invisible new buttons.
		frame.Host().MarkLayout()
		fw.MarkContentDirty()
		m.forceFrame()
	}
}

func (m *App) handleReviewedEditAction(msg reviewedEditActionMsg) tea.Cmd {
	p := msg.preview
	if p == nil || m.lsp.popup.EditPreview != p || p.busy {
		return nil
	}
	if msg.action == "cancel" {
		if !p.attempted && p.request.port != nil {
			p.busy = true
			p.bar.SetButtons(ui.ActionBarButton{Label: "Cancelling…", Action: "cancel", Enabled: false})
			m.markReviewedEditDirty(p)
			ctx, _ := m.lspRequestContext()
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				err := p.request.port.ReleaseReviewedEdit(ctx, p.request.preview.ID, p.request.preview.Digest)
				if err == nil && p.request.retire != nil {
					err = p.request.retire(ctx)
				}
				return reviewedEditReleasedMsg{p, p.request.generation, err}
			}
		}
		m.overlayHost.Close(reviewedEditOverlay)
		return nil
	}
	r := p.request
	if r.port == nil {
		return nil
	}
	checking := msg.action == "inspect"
	if !checking && (msg.action != "apply" || p.attempted) {
		return nil
	}
	if !checking && !m.acceptsLSPDocument(r.generation, r.filePath, r.owner, r.revision) {
		m.Feedback.NotifyError("The file changed. Request a new review.")
		m.overlayHost.Close(reviewedEditOverlay)
		return nil
	}
	p.busy, p.attempted = true, true
	p.bar.SetButtons(ui.ActionBarButton{Label: "Working…", Action: "apply", Enabled: false})
	m.markReviewedEditDirty(p)
	ctx, _ := m.lspRequestContext()
	ctx, p.cancel = context.WithCancel(ctx)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var result livedoc.ReviewedEditResult
		var err error
		if checking {
			result, err = r.port.InspectReviewedEdit(ctx, r.preview.ID, r.preview.Digest)
		} else {
			result, err = r.port.ApplyReviewedEdit(ctx, r.preview.ID, r.preview.Digest)
		}
		return reviewedEditAppliedMsg{preview: p, generation: r.generation, result: result, err: err}
	}
}

func (m *App) handleReviewedEditReleased(msg reviewedEditReleasedMsg) {
	if !m.acceptsLSPGeneration(msg.generation) || m.lsp.popup.EditPreview != msg.preview {
		return
	}
	p := msg.preview
	p.busy = false
	if msg.err == nil {
		p.released = true
		m.overlayHost.Close(reviewedEditOverlay)
		return
	}
	m.logLSPFailure("reviewed-edit-cancel", msg.err)
	p.review.Set("Could not cancel the review. Choose Cancel review again. Do not apply the change.", nil)
	p.bar.SetButtons(ui.ActionBarButton{Label: "Cancel review", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
	m.markReviewedEditDirty(p)
}

func (m *App) handleReviewedEditApplied(msg reviewedEditAppliedMsg) {
	if !m.acceptsLSPGeneration(msg.generation) || m.lsp.popup.EditPreview != msg.preview {
		return
	}
	p, result := msg.preview, msg.result
	p.busy = false
	exact := result.ID == p.request.preview.ID && result.Digest == p.request.preview.Digest
	if msg.err == nil && p.confirmsCommit(result) {
		// Canonical topics, not this private receipt, publish all open editor text.
		message := p.request.committedLabel + "."
		if result.SafetySnapshotID != "" {
			message += " You can restore the files from Local History."
		}
		m.Feedback.NotifyInfo(message)
		m.overlayHost.Close(reviewedEditOverlay)
		return
	}
	m.logLSPFailure("reviewed-edit-apply", msg.err)
	if result.Error != "" || result.Detail != "" {
		m.logLSPFailure("reviewed-edit-result", fmt.Errorf("state=%s error=%s detail=%s", result.State, result.Error, result.Detail))
	}
	status := "Crude could not confirm the change. Choose Check result. Do not apply it again."
	if exact && result.State == "refused" && msg.err == nil {
		status = "Could not apply the change. No files changed. Close this review and request the change again."
		p.bar.SetButtons(ui.ActionBarButton{Label: "Close", Action: "cancel", Enabled: true})
	} else {
		p.bar.SetButtons(ui.ActionBarButton{Label: "Check result", Action: "inspect", Enabled: true, Variant: ui.VariantPrimary}, ui.ActionBarButton{Label: "Close", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
		m.Feedback.NotifyError("Crude could not confirm the change. Choose Check result. Do not apply it again.")
	}
	p.bar.FocusLast()
	p.review.Set(status, p.review.Changes().Files())
	m.markReviewedEditDirty(p)
}

func (p *reviewedEditDialog) confirmsCommit(result livedoc.ReviewedEditResult) bool {
	return result.ID == p.request.preview.ID && result.Digest == p.request.preview.Digest &&
		result.State == "committed" && result.SafetySnapshotID != "" && result.SafetyReference == result.ID
}

func (m *App) handleReviewedEditCleanup(msg reviewedEditCleanupMsg) {
	if msg.err != nil && m.acceptsLSPGeneration(msg.request.generation) {
		m.logLSPFailure("reviewed-edit-release", msg.err)
	}
}
