package remotes

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/internal/qrcode"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/activitylist"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// The actions of the Pair a device body. Accept and refuse carry the
// request ID after their prefix.
const (
	ActionHostPair     = "remotes.host.pair"
	ActionHostNext     = "remotes.host.next"
	ActionHostStop     = "remotes.host.stop"
	ActionHostCopy     = "remotes.host.copy"
	ActionHostSettings = "remotes.host.settings"
	ActionHostRetry    = "remotes.host.retry"
	ActionHostAccept   = "remotes.host.accept/"
	ActionHostRefuse   = "remotes.host.refuse/"
)

// PairMsg is a decision in the Pair a device body.
type PairMsg struct {
	Target  *PairDevice
	Action  string
	Request string
}

// PairState is the host's remote access as the shell knows it.
type PairState struct {
	// Local is true when this shell is attached to the core on this
	// computer. Only the host's own screen can admit devices.
	Local  bool
	Loaded bool
	Busy   bool
	// Notice is the result of the last operation, or why it failed.
	Notice string
	Failed bool
	View   coreprotocol.RemoteAccessView
}

// Listening reports whether the host has a usable pairing address.
func (s PairState) Listening() bool {
	return s.Loaded && s.View.Config.Enabled && s.View.URL != "" && s.View.ListenError == ""
}

// PairDevice is the body of Pair a device: it lets another computer or a
// phone pair with this computer, from a link or a QR code.
type PairDevice struct {
	ui.Base
	tokens  *ui.TokenSet
	state   PairState
	seconds int
	model   *ui.FormModel
	form    *ui.Form
	qr      *ui.FormField
	qrLink  string
	request string
	actions *ui.ActionBar
	// Layout, in body coordinates.
	clockRect, textRect, qrRect, formRect, barRect ui.Rect
}

var _ activitylist.SectionBody = (*PairDevice)(nil)

// NewPairDevice builds the body with the section body ID.
func NewPairDevice(th *theme.Theme, id ui.ComponentID) *PairDevice {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	p := &PairDevice{Base: ui.NewBase(id), tokens: tokens}
	p.form = newBodyForm(ui.NewID(id, "form"), tokens)
	p.actions = newBodyActions(ui.NewID(id, "actions"), tokens)
	p.rebuild()
	return p
}

// State is the state on screen.
func (p *PairDevice) State() PairState { return p.state }

// RequestID identifies the device whose proof is on screen.
func (p *PairDevice) RequestID() string { return p.request }

// ComparisonFocus puts the keyboard on the facts, never on Accept.
func (p *PairDevice) ComparisonFocus() ui.ComponentID { p.form.FocusFirst(); return p.form.ID() }

// SetState shows the host's remote access.
func (p *PairDevice) SetState(state PairState, now time.Time) {
	p.state = state
	p.Tick(now)
	p.rebuild()
}

// Tick advances the countdown on the shell's clock. It reports whether the
// displayed second changed.
func (p *PairDevice) Tick(now time.Time) bool {
	seconds := 0
	if v := p.state.View; p.state.Listening() && v.Pairing.Open {
		seconds = max(0, int((v.Pairing.ExpiresAt.Sub(now)+time.Second-1)/time.Second))
	}
	changed := seconds != p.seconds
	p.seconds = seconds
	return changed
}

// Counting reports whether a countdown shows, so the shell keeps its clock.
func (p *PairDevice) Counting() bool { return p.state.Listening() && p.state.View.Pairing.Open }

// Link is the pairing link on screen, with the host pin.
func (p *PairDevice) Link() string {
	if p.state.Listening() && p.state.View.Pairing.Open {
		return p.state.View.URL
	}
	return ""
}

// HeaderDetail keeps the countdown visible when the complete grid and
// actions use every row of the body.
func (p *PairDevice) HeaderDetail() string {
	if p.Counting() && p.clockRect.Empty() {
		return fmt.Sprintf("%d:%02d left", p.seconds/60, p.seconds%60)
	}
	return ""
}

func (p *PairDevice) clock() string {
	if p.seconds == 0 {
		return "Pairing expired"
	}
	return ui.ActionIcon{Nerd: "\uf017"}.Prefix(p.tokens.NerdFont(), fmt.Sprintf("Pairing closes in %d:%02d", p.seconds/60, p.seconds%60))
}

// loopback reports a listener that only this computer can reach.
func (p *PairDevice) loopback() bool {
	u, err := url.Parse(p.state.View.URL)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")
}

// text is the guidance or result for the state on screen. qr tells whether
// the code fits on screen.
func (p *PairDevice) text(qr bool) (string, ui.SemanticColor) {
	s, v := p.state, p.state.View
	switch {
	case !s.Local:
		return "Only the computer that runs Crude can pair devices. Switch to Local on that computer.", ui.ColorMuted
	case s.Notice != "" && s.Failed:
		return s.Notice, ui.ColorError
	case s.Busy && !v.Pairing.Open && s.Notice != "":
		return s.Notice, ui.ColorMuted
	case !s.Loaded && s.Busy:
		return "Loading remote access…", ui.ColorMuted
	case !s.Loaded:
		return "Crude could not read remote access. Try again.", ui.ColorMuted
	case !v.Config.Enabled:
		return "Turn on remote access to pair a device.", ui.ColorMuted
	case v.ListenError != "":
		return "Remote access is not listening. " + v.ListenError, ui.ColorError
	case v.URL == "":
		return "Remote access is starting…", ui.ColorMuted
	case v.Pairing.Open && len(v.Pairing.Requests) > 0:
		return "Accept only if all seven emoji match in order.", ui.ColorMuted
	case v.Pairing.Open && p.loopback():
		return "Only this computer can use this link. Check Remote access.", ui.ColorWarning
	case v.Pairing.Open && qr:
		return "Scan the code or copy the link.", ui.ColorMuted
	case v.Pairing.Open:
		if p.qr != nil {
			return "Copy the link or enlarge the window to scan.", ui.ColorMuted
		}
		return "Copy the link to the other device.", ui.ColorMuted
	case s.Notice != "":
		return s.Notice, ui.ColorSuccess
	case p.loopback():
		return "Only this computer can reach remote access now. To pair another device, choose All interfaces in Remote access, or use an HTTPS proxy.", ui.ColorWarning
	}
	return "Pairing ended. Start again to pair another device.", ui.ColorMuted
}

// rebuild projects the state onto the form, the code and the buttons.
func (p *PairDevice) rebuild() {
	s, v := p.state, p.state.View
	if len(v.Pairing.Requests) == 0 {
		p.request = ""
	}
	var fields []*ui.FieldState
	var buttons []ui.ActionBarButton
	link := ""
	button := func(label, action string, variant ui.ButtonVariant) {
		buttons = append(buttons, ui.ActionBarButton{Label: label, Action: action, Variant: variant, Enabled: !s.Busy})
	}
	switch {
	case !s.Local:
	case !s.Loaded && !s.Busy:
		button("Try again", ActionHostRetry, ui.VariantPrimary)
	case !s.Loaded:
	case !v.Config.Enabled || v.ListenError != "":
		button("Open Remote access", ActionHostSettings, ui.VariantPrimary)
	case v.URL == "":
	case v.Pairing.Open && len(v.Pairing.Requests) > 0:
		// Show one request at a time. Never place another device's code
		// between the visible proof and its decision buttons.
		req := v.Pairing.Requests[0]
		for _, candidate := range v.Pairing.Requests {
			if candidate.ID == p.request {
				req = candidate
				break
			}
		}
		p.request = req.ID
		fields = append(fields, ui.ReadOnlyFieldState("device/"+req.ID, "Device", req.Name, ""), pairingCode("code/"+req.ID, req.Emoji, req.EmojiNames))
		if v.Fingerprint != "" {
			fields = append(fields, ui.ReadOnlyFieldState("host", "Host identity", remoteconn.DisplayHostIdentity(v.Fingerprint), ""))
		}
		buttons = append(buttons,
			ui.ActionBarButton{ID: ui.NewID(p.actions.ID(), "accept/"+req.ID), Label: "Accept", Action: ActionHostAccept + req.ID, Variant: ui.VariantPrimary, Enabled: !s.Busy && len(req.Emoji) == 7},
			ui.ActionBarButton{ID: ui.NewID(p.actions.ID(), "refuse/"+req.ID), Label: "Refuse", Action: ActionHostRefuse + req.ID, Variant: ui.VariantDanger, Enabled: !s.Busy})
		if len(v.Pairing.Requests) > 1 {
			button("Next device", ActionHostNext, ui.VariantSecondary)
		}
	case v.Pairing.Open:
		link = v.URL
		fields = append(fields, ui.ReadOnlyFieldState("link", "Pairing link", v.URL, ""))
	default:
		if !s.Busy {
			button("Start again", ActionHostPair, ui.VariantPrimary)
		}
		if p.loopback() {
			button("Open Remote access", ActionHostSettings, ui.VariantSecondary)
		}
	}
	if link != p.qrLink {
		p.qrLink, p.qr = link, nil
		if link != "" {
			if code, err := qrcode.EncodeCompact(link); err == nil {
				p.qr = ui.NewFormField(ui.NewID(p.ID(), "qr"), ui.QRFieldState("qr", code), p.tokens)
				p.qr.SetSurfaceBackground(ui.ColorBg)
			}
		}
	}
	focused := ""
	if f := p.form.HelpField(); f != nil {
		focused = f.ID
	}
	p.model = ui.NewFormModel()
	for _, f := range fields {
		p.model.AddField(f)
	}
	p.form.SetForm(p.model, "", "")
	if focused != "" {
		p.form.FocusField(focused)
	}
	if link != "" {
		p.linkActions(!p.qrRect.Empty())
	} else {
		p.actions.SetButtons(buttons...)
	}
}

func (p *PairDevice) linkActions(scan bool) {
	if !scan && p.actions.FocusedAction() == ui.ActionQRColors {
		p.actions.FocusFirst()
	}
	buttons := []ui.ActionBarButton{
		{Label: "Copy link", Action: ActionHostCopy, Variant: ui.VariantPrimary, Enabled: !p.state.Busy},
		{Label: "Stop", Action: ActionHostStop, Variant: ui.VariantSecondary, Enabled: !p.state.Busy},
	}
	if p.loopback() {
		buttons = append(buttons, ui.ActionBarButton{Label: "Remote access", Action: ActionHostSettings, Variant: ui.VariantSecondary, Enabled: !p.state.Busy})
	}
	if toggle, ok := p.qr.QRColorButton(); scan && ok {
		buttons = append(buttons, toggle)
	}
	p.actions.SetButtons(buttons...)
}

// GridWidth is the exact width of the code, including its quiet zone.
func (p *PairDevice) GridWidth() int {
	if p.qr == nil {
		return 0
	}
	return p.qr.FieldState().Width
}

// The grid already includes a quiet zone. Use the full panel, not the
// narrower text column. Never mount a partial code. In a short panel keep
// the actions below the code and move the countdown to the header.
func (p *PairDevice) blocks(width, height int) []bodyBlock {
	w := contentWidth(width)
	bar := p.actions.PreferredHeightAtWidth(w)
	form := formHeight(p.form, p.model, w)
	clock, qr := 0, 0
	if p.Counting() {
		clock = 1
	}
	if p.qr != nil && p.GridWidth() <= width && p.qr.FieldState().Rows+bar <= height {
		qr = p.qr.FieldState().Rows
	}
	text, _ := p.text(qr > 0)
	lines := len(rendering.WrapText(text, w))
	if qr > 0 && height < qr+bar+form+clock+lines {
		lines = 0
	}
	if qr > 0 && height < qr+bar+form+clock {
		form = 0
	}
	if height < qr+bar+form+clock+lines {
		clock = 0
	}
	return []bodyBlock{
		{rect: &p.clockRect, h: clock},
		{rect: &p.textRect, h: lines},
		{rect: &p.qrRect, h: qr},
		{rect: &p.formRect, h: form, form: true},
		{rect: &p.barRect, h: bar},
	}
}

// BodyHeight requests space for the complete code and selectable link.
func (p *PairDevice) BodyHeight(width int) int {
	blocks := p.blocks(width, 1<<16)
	// The scan grid includes its own vertical quiet zone. Do not displace
	// the connection list for redundant space around it.
	if p.qr != nil && p.GridWidth() <= width {
		rows := 2 // one row before the link and one before its actions
		for _, block := range blocks {
			rows += block.h
		}
		return rows
	}
	return bodyStack(blocks)
}

// EnterFocus starts at the first value from the header, and at the
// buttons from below.
func (p *PairDevice) EnterFocus(last bool) ui.ComponentID {
	if last || len(p.model.Fields()) == 0 || p.formRect.Empty() {
		p.actions.FocusFirst()
		return p.actions.ID()
	}
	p.form.FocusFirst()
	return p.form.ID()
}

// Children returns the link form, the button row and the QR code when shown.
func (p *PairDevice) Children() []ui.Component {
	children := []ui.Component{p.form, p.actions}
	if p.qr != nil && !p.qrRect.Empty() {
		children = append(children, p.qr)
	}
	return children
}

// Measure takes the whole space that the section gives the body.
func (p *PairDevice) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}

// Layout stacks the timer, the message, the QR code, the form and the buttons.
func (p *PairDevice) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	if p.qr != nil {
		_, dark := p.qr.QRColorButton()
		show := dark && p.GridWidth() <= r.W && p.qr.FieldState().Rows < r.H
		if show != p.actions.ActionEnabled(ui.ActionQRColors) {
			p.linkActions(show)
		}
		// An extra button can wrap on a loopback host. Do not let the
		// optional switch displace the very code it modifies.
		if show && p.qr.FieldState().Rows+p.actions.PreferredHeightAtWidth(contentWidth(r.W)) > r.H {
			p.linkActions(false)
		}
	}
	placeBlocks(p.blocks(r.W, r.H), r.W, r.H)
	if p.qr != nil {
		p.qrRect.X, p.qrRect.W = 0, r.W
		p.qr.Layout(ctx, p.qrRect)
	}
	p.form.Layout(ctx, p.formRect)
	p.actions.Layout(ctx, p.barRect)
}

// Paint draws the background, the timer and the current message.
func (p *PairDevice) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := p.Bounds()
	bg := p.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	x, y := ox+r.X, oy+r.Y
	if !p.clockRect.Empty() {
		buf.WriteString(x+p.clockRect.X, y+p.clockRect.Y, rendering.TruncateVisual(p.clock(), p.clockRect.W, "…"), p.tokens.CountdownInk(p.seconds), bg, cell.AttrBold)
	}
	text, role := p.text(!p.qrRect.Empty())
	paintLines(buf, x+p.textRect.X, y+p.textRect.Y, p.textRect, rendering.WrapText(text, max(1, p.textRect.W)), p.tokens.Color(role), bg)
}

// SetTokens applies a theme to the body and its controls.
func (p *PairDevice) SetTokens(t *ui.TokenSet) {
	p.tokens = t
	p.form.SetTokens(t)
	p.actions.SetTokens(t)
	if p.qr != nil {
		p.qr.SetTokens(t)
	}
}

func (p *PairDevice) leave(forward bool) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: activitylist.ActionLeaveBody, Payload: activitylist.LeaveBody{ID: p.ID(), Forward: forward}}}
}

// Handle makes Esc go back to the section header.
func (p *PairDevice) Handle(_ ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() && e.Key.Code == tea.KeyEsc && e.Key.Mod == 0 {
		return p.leave(false)
	}
	return ui.EventResult{}
}

// HandleAction moves focus between the form, the buttons and the header,
// and sends a pairing decision to the shell as a PairMsg.
func (p *PairDevice) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	id := string(action.ID)
	switch {
	case id == ui.ActionQRColors:
		return p.qr.ToggleQRColors(p.actions)
	case id == "form.exit.forward":
		p.actions.FocusFirst()
		return focusTarget(p.actions.ID())
	case id == "form.exit.backward", id == "form.cancel":
		return p.leave(false)
	case id == "actionbar.exit.forward":
		return p.leave(true)
	case id == "actionbar.exit.backward":
		if !p.formRect.Empty() {
			p.form.FocusLast()
			return focusTarget(p.form.ID())
		}
		return p.leave(false)
	case id == ActionHostNext:
		requests := p.state.View.Pairing.Requests
		for i, req := range requests {
			if req.ID == p.request {
				p.request = requests[(i+1)%len(requests)].ID
				p.rebuild()
				break
			}
		}
		result := focusTarget(p.ComparisonFocus())
		result.Invalidate |= ui.InvalidateLayout
		return result
	case strings.HasPrefix(id, ActionHostAccept), strings.HasPrefix(id, ActionHostRefuse):
		action := ActionHostAccept
		request, refused := strings.CutPrefix(id, ActionHostRefuse)
		if refused {
			action = ActionHostRefuse
		} else {
			request = strings.TrimPrefix(id, ActionHostAccept)
		}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return PairMsg{Target: p, Action: action, Request: request} }}
	case id == ActionHostPair, id == ActionHostStop, id == ActionHostCopy, id == ActionHostSettings, id == ActionHostRetry:
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return PairMsg{Target: p, Action: id} }}
	}
	return ui.EventResult{}
}

// Semantics names the body for assistive output and self-control.
func (p *PairDevice) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Pair a device"}
}
