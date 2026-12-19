package settingspages

import (
	"fmt"
	"strings"
	"time"

	"crude/internal/qrcode"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// The host owns the deadline. The page retains only the displayed second
// and the fixed grid for the exact link currently on screen.
type pairingLayout struct {
	link    string
	qr      *ui.FormField
	clock   ui.Rect
	seconds int
}

const pairDetail = "pair"

func (s *WorkspaceSettingsSurface) pairingPage() bool {
	return s.remoteTab() == "access" && s.remote.detail == pairDetail
}

// TickPairing advances the countdown on the shell's ordinary clock. It does
// not need a fast animation tick, a network read or a new form every second.
func (s *WorkspaceSettingsSurface) TickPairing(now time.Time) bool {
	if s.remoteTab() != "access" {
		return false
	}
	state := &s.model.remoteAccess
	if !state.listening() || !state.view.Pairing.Open {
		return false
	}
	left := state.view.Pairing.ExpiresAt.Sub(now)
	seconds := max(0, int((left+time.Second-1)/time.Second))
	p := &s.remote.pairing
	changed := p.seconds != seconds
	p.seconds = seconds
	return changed && s.finder == nil
}

func (s *WorkspaceSettingsSurface) pairingTime() string {
	n := s.remote.pairing.seconds
	if n == 0 {
		return "Pairing expired"
	}
	return fmt.Sprintf("Pairing closes in %d:%02d", n/60, n%60)
}

func (s *WorkspaceSettingsSurface) accessContent(form *ui.FormModel) *ui.FormModel {
	r := &s.remote
	state := &s.model.remoteAccess
	v := state.view
	r.actions.SetExitActions("actionbar.exit.forward", "actionbar.exit.backward")
	if !state.listening() || !v.Pairing.Open && !state.busy {
		r.detail = ""
	}
	s.TickPairing(time.Now())
	stop := s.stopPairingButton()
	if s.pairingPage() {
		if len(v.Pairing.Requests) != 0 {
			r.pairing.link, r.pairing.qr = "", nil
			r.actions.SetButtons(stop)
			return s.pairingRequests(form)
		}
		if !v.Pairing.Open {
			r.pairing.link, r.pairing.qr = "", nil
			s.pairingLinkActions()
			return formModel()
		}
		link := s.pairingLink(form, v.URL)
		s.pairingLinkActions()
		return link
	}

	r.pairing.link, r.pairing.qr = "", nil
	pair := ui.ActionBarButton{Label: "Pair a device", Action: "settings.remote.pair", Variant: ui.VariantPrimary, Enabled: !state.busy}
	switch {
	case !state.loaded && !state.busy:
		r.actions.SetButtons(ui.ActionBarButton{Label: "Refresh", Action: "settings.remote.refresh", Enabled: true})
	case !state.listening():
		r.actions.SetButtons()
	case v.Pairing.Open:
		pair.Label = "Resume pairing"
		if len(v.Pairing.Requests) > 0 {
			pair.Label = "Review request"
		}
		r.actions.SetButtons(pair, stop)
	default:
		r.actions.SetButtons(pair)
	}
	return form.View(accessFields(form)...)
}

func (s *WorkspaceSettingsSurface) stopPairingButton() ui.ActionBarButton {
	return ui.ActionBarButton{Label: "Stop pairing", Action: "settings.remote.stop-pairing", Enabled: !s.model.remoteAccess.busy, Variant: ui.VariantSecondary}
}

func (s *WorkspaceSettingsSurface) pairingLinkActions() {
	state := &s.model.remoteAccess
	buttons := []ui.ActionBarButton{
		{Label: "Copy link", Action: "settings.remote.copy-link", Variant: ui.VariantPrimary, Enabled: !state.busy && state.view.Pairing.Open},
		s.stopPairingButton(),
	}
	qr := s.remote.pairing.qr
	if toggle, ok := qr.QRColorButton(); ok && !qr.Bounds().Empty() {
		buttons = append(buttons, toggle)
	} else if s.remote.actions.FocusedAction() == ui.ActionQRColors {
		s.remote.actions.FocusFirst()
	}
	s.remote.actions.SetButtons(buttons...)
}

func (s *WorkspaceSettingsSurface) pairingLink(form *ui.FormModel, link string) *ui.FormModel {
	p := &s.remote.pairing
	if p.link != link {
		p.link, p.qr = link, nil
		if code, err := qrcode.EncodeCompact(link); err == nil {
			p.qr = ui.NewFormField(s.controlID("settings/remote/qr"), ui.QRFieldState("remote-qr", code), s.tokens)
			onPage(p.qr)
		}
	}
	fields := []*ui.FieldState{ui.ReadOnlyFieldState("remote-pair-link", "Pairing link", link, "")}
	if host := form.Field("remote-fingerprint"); host != nil {
		fields = append(fields, host)
	}
	if cert := form.Field("remote-tls-pin"); cert != nil {
		check := *cert
		check.DescriptionImportant = true
		fields = append(fields, &check)
	}
	return formModel(fields...)
}

// Keep each decision with its own code, even when two devices ask at once.
func (s *WorkspaceSettingsSurface) pairingRequests(form *ui.FormModel) *ui.FormModel {
	state := &s.model.remoteAccess
	var fields []*ui.FieldState
	for i, req := range state.view.Pairing.Requests {
		fields = append(fields, ui.ReadOnlyFieldState("remote-request/"+req.ID, "Device", req.Name, ""))
		if host := form.Field("remote-fingerprint"); i == 0 && host != nil {
			fields = append(fields, host)
		}
		code := ui.ReadOnlyFieldState("remote-emoji/"+req.ID, "Pairing code", strings.Join(req.Emoji, " "), strings.Join(req.EmojiNames, " · "))
		code.DescriptionImportant = true
		accept := ui.ActionFieldState(remoteAcceptPrefix+req.ID, "Accept if all 7 match", remoteAcceptPrefix+req.ID, "This device will have access to your workspaces.")
		accept.Disabled = state.busy || len(req.Emoji) != 7
		refuse := ui.ActionFieldState(remoteRefusePrefix+req.ID, "Refuse device", remoteRefusePrefix+req.ID, "Reject this request.")
		refuse.Disabled, refuse.Variant = state.busy, ui.VariantSecondary
		fields = append(fields, code, accept, refuse)
	}
	return formModel(fields...)
}

// A QR code is not a scrollable field. Give it a complete column beside the
// facts, or a complete row below them on a tall, narrow screen. Otherwise the
// full selectable link and Copy link still work.
func (s *WorkspaceSettingsSurface) layoutPairing(ctx ui.LayoutContext, body ui.Rect, barY int) ui.Rect {
	p := &s.remote.pairing
	p.clock = ui.Rect{}
	if !s.model.remoteAccess.view.Pairing.Open {
		return body
	}
	// On the shortest comparison screens the timer shares the last row
	// with Stop, leaving both decisions beside their code.
	if len(s.model.remoteAccess.view.Pairing.Requests) > 0 && body.H < 15 {
		const compactWidth = 9 // "4:59 left"
		if body.W >= s.remote.actions.Measure(ctx, ui.Loose(body.W, 1)).W+compactWidth+1 {
			p.clock = ui.Rect{X: body.X + body.W - compactWidth, Y: barY, W: compactWidth, H: 1}
		}
		return body
	}
	top := body.Y
	gap := 1
	if body.H >= 16 {
		gap++
	}
	body.Y += gap
	body.H = max(0, body.H-gap)
	if p.qr != nil {
		footerWidth := body.W
		q := p.qr.FieldState()
		rect := ui.Rect{}
		switch {
		case body.W >= q.Width+34 && body.H+gap >= q.Rows:
			// Leave at least 32 columns of facts and a two-cell gutter.
			// Cap the column at one complete grouped SHA-256 plus insets.
			body.W = min(82, body.W-q.Width-2)
			rect = ui.Rect{X: body.X + body.W + 2, Y: top, W: q.Width, H: q.Rows}
		case body.W >= q.Width && body.H > q.Rows:
			h := s.form.PreferredHeightAtWidth(body.W, body.H)
			if h+1+q.Rows <= body.H {
				rect = ui.Rect{X: body.X, Y: body.Y + h + 1, W: body.W, H: q.Rows}
				body.H = h
			}
		}
		p.qr.Layout(ctx, rect)
		_, dark := p.qr.QRColorButton()
		if (dark && !rect.Empty()) != s.remote.actions.ActionEnabled(ui.ActionQRColors) {
			s.pairingLinkActions()
		}
		// Keep the footer height independent of whether the code fits;
		// otherwise the last row can switch between the code and the bar.
		stop := s.stopPairingButton()
		bar := s.remote.actions
		bar.SetLabel(stop.Action, stop.Label)
		if dark && !rect.Empty() && bar.PreferredHeightAtWidth(footerWidth) > bar.PreferredHeight() {
			bar.SetLabel(stop.Action, "Stop")
		}
	}
	indent := s.tokens.FormIndent()
	p.clock = ui.Rect{X: body.X + indent, Y: top, W: max(0, body.W-indent), H: 1}
	return body
}

func (s *WorkspaceSettingsSurface) paintPairing(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	p := &s.remote.pairing
	if p.clock.Empty() {
		return
	}
	text := s.pairingTime()
	if rendering.VisibleWidth(text) > p.clock.W {
		text = fmt.Sprintf("%d:%02d left", p.seconds/60, p.seconds%60)
	}
	buf.WriteString(ox+p.clock.X, oy+p.clock.Y, rendering.TruncateVisual(text, p.clock.W, "…"), s.tokens.CountdownInk(p.seconds), bg, cell.AttrBold)
}
