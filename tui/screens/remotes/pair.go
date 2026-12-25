package remotes

import (
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/remotelink"
	"crude/internal/network"
	"crude/internal/qrcode"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/activitylist"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// The actions of Pair a device. Accept and refuse carry the request ID after
// their prefix.
const (
	ActionHostPair     = "remotes.host.pair"
	ActionHostNext     = "remotes.host.next"
	ActionHostStop     = "remotes.host.stop"
	ActionHostDone     = "remotes.host.done"
	ActionHostCopy     = "remotes.host.copy"
	ActionHostSettings = "remotes.host.settings"
	ActionHostRetry    = "remotes.host.retry"
	ActionHostAllow    = "remotes.host.allow"
	ActionHostHere     = "remotes.host.here"
	ActionHostAccept   = "remotes.host.accept/"
	ActionHostRefuse   = "remotes.host.refuse/"
)

// PairMsg is a decision in Pair a device.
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
	// Notice is why the last operation failed.
	Notice string
	Failed bool
	View   coreprotocol.RemoteAccessView
}

// Listening reports whether the host has a usable pairing address.
func (s PairState) Listening() bool {
	return s.Loaded && s.View.Config.Enabled && s.View.URL != "" && s.View.ListenError == ""
}

// Comparable reports a request whose code can be compared. Without its code a
// device can only be refused.
func Comparable(req coreprotocol.RemotePairingRequest) bool {
	return len(req.Emoji) == remotelink.SASLength
}

// PairDevice lets another computer or a phone pair with this computer. It has
// one thing to do at a time: scan the code, then answer one question. What
// only an expert compares, such as identities and the certificate, is in
// Details, closed. Settings shows it as a page and Remotes as a section.
type PairDevice struct {
	ui.Base
	tokens  *ui.TokenSet
	state   PairState
	seconds int
	model   *ui.FormModel
	form    *ui.Form // Details
	open    bool     // Details is open
	qr      *ui.FormField
	qrLink  string
	grid    int // the width of the last code, kept while the window is open
	request string
	// accepted is the request that the owner accepted. The host registers it
	// when the device answers too; then it is in the device list.
	accepted coreprotocol.RemotePairingRequest
	refused  bool // the owner refused the last request of this window
	here     bool // the owner wants a link that only this computer can open
	actions  *ui.ActionBar
	decide   func(ctx ui.EventContext, action, request string) ui.EventResult
	page     bool             // a page of its own (SetPage)
	large    bool             // the terminal draws pictures at twice the size
	asked    time.Time        // when the question on screen appeared
	clockNow func() time.Time // time.Now, but in a test
	// Layout, in body coordinates.
	titleRect, codeRect, textRect, tipsRect, clockRect, qrRect, formRect, barRect ui.Rect
}

var _ activitylist.SectionBody = (*PairDevice)(nil)

// NewPairDevice builds the screen with its component ID.
func NewPairDevice(th *theme.Theme, id ui.ComponentID) *PairDevice {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	p := &PairDevice{Base: ui.NewBase(id), tokens: tokens, clockNow: time.Now}
	p.decide = func(_ ui.EventContext, action, request string) ui.EventResult {
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return PairMsg{Target: p, Action: action, Request: request} }}
	}
	p.form = newBodyForm(ui.NewID(id, "form"), tokens)
	p.actions = newBodyActions(ui.NewID(id, "actions"), tokens)
	p.rebuild()
	return p
}

// SetPage makes the screen a page of its own: the keyboard goes around inside
// it, Esc belongs to the page's owner, and decide carries out the decisions
// instead of a PairMsg.
func (p *PairDevice) SetPage(decide func(ctx ui.EventContext, action, request string) ui.EventResult) {
	p.page, p.decide = true, decide
}

// SetLargeText tells whether the terminal draws text at twice the size.
func (p *PairDevice) SetLargeText(on bool) { p.large = on }

// State is the state on screen.
func (p *PairDevice) State() PairState { return p.state }

// RequestID identifies the device whose code is on screen.
func (p *PairDevice) RequestID() string { return p.request }

// SetState shows the host's remote access. It reports a new question so the
// owner can move the keyboard off the previous buttons with EnterFocus.
func (p *PairDevice) SetState(state PairState, now time.Time) bool {
	if state.View.Pairing.Open && !p.state.View.Pairing.Open {
		// A new window starts from the beginning.
		p.accepted, p.refused = coreprotocol.RemotePairingRequest{}, false
	}
	if !state.View.Pairing.Open && !state.Busy {
		p.here = false
	}
	before := p.request
	p.state = state
	p.Tick(now)
	p.rebuild()
	if p.request == "" || p.request == before {
		return false
	}
	p.asked = now
	return true
}

// Clear forgets how the last pairing ended.
func (p *PairDevice) Clear() {
	p.accepted, p.refused, p.here = coreprotocol.RemotePairingRequest{}, false, false
	p.rebuild()
}

// Tick advances the countdown on the shell's clock. It reports whether the
// displayed second changed.
func (p *PairDevice) Tick(now time.Time) bool {
	seconds := 0
	if p.Counting() {
		seconds = max(0, int((p.state.View.Pairing.ExpiresAt.Sub(now)+time.Second-1)/time.Second))
	}
	changed := seconds != p.seconds
	p.seconds = seconds
	return changed
}

// Counting reports whether a pairing window is open, so the shell keeps its
// clock.
func (p *PairDevice) Counting() bool { return p.state.Listening() && p.state.View.Pairing.Open }

// Link is the pairing link on screen, with the host pin.
func (p *PairDevice) Link() string {
	if p.stage() == stageScan && p.seconds > 0 {
		return p.state.View.URL
	}
	return ""
}

// HeaderDetail keeps the countdown visible in the section header when the
// code and its buttons use every row of the body.
func (p *PairDevice) HeaderDetail() string {
	if p.stage() == stageScan && p.clockRect.Empty() {
		return fmt.Sprintf("%d:%02d left", p.seconds/60, p.seconds%60)
	}
	return ""
}

// settleTime is how long a new question takes no answer. Its buttons appear
// where the ones of the scan code were, so a click or a key that was on its
// way to those must not admit or refuse a device.
const settleTime = 700 * time.Millisecond

// pairStage is what the person can do now.
type pairStage int

const (
	stageBlocked   pairStage = iota // the host cannot pair now
	stageAllow                      // no other device can reach the host yet
	stageStarting                   // a window opens or closes
	stageScan                       // a device can scan the code
	stageCompare                    // a device asks
	stageFinishing                  // the owner accepted; the device must answer
	stagePaired
	stageEnded // the window closed
)

func (p *PairDevice) stage() pairStage {
	s, v := p.state, p.state.View
	switch {
	case !s.Local, !s.Loaded && !s.Busy, s.Failed && !v.Pairing.Open:
		return stageBlocked
	case s.Loaded && !v.Config.Enabled && !s.Busy:
		return stageAllow
	case s.Loaded && !s.Listening() && !s.Busy:
		return stageBlocked
	case p.accepted.ID != "" && slices.ContainsFunc(v.Devices, func(d coreprotocol.RemoteDevice) bool {
		return d.Fingerprint == p.accepted.Fingerprint && d.RevokedAt.IsZero() && !d.CreatedAt.Before(p.accepted.ExpiresAt.Add(-pairingWindow))
	}):
		return stagePaired
	case !v.Pairing.Open && s.Busy:
		return stageStarting
	case !v.Pairing.Open:
		return stageEnded
	case len(v.Pairing.Requests) > 0:
		return stageCompare
	case p.accepted.ID != "":
		return stageFinishing
	case p.loopback() && !p.here && s.Busy:
		return stageStarting
	case p.loopback() && !p.here:
		return stageAllow
	}
	return stageScan
}

// pairingWindow bounds how long before its end a window opened, so a device
// that was paired before does not count as the one that asks now.
const pairingWindow = 10 * time.Minute

// current is the request on screen. One shows at a time: another device's
// code never stands between a code and its buttons.
func (p *PairDevice) current() coreprotocol.RemotePairingRequest {
	requests := p.state.View.Pairing.Requests
	for _, req := range requests {
		if req.ID == p.request {
			return req
		}
	}
	if len(requests) > 0 {
		return requests[0]
	}
	return coreprotocol.RemotePairingRequest{}
}

func (p *PairDevice) code() ui.MatchCode {
	if p.stage() != stageCompare {
		return ui.MatchCode{}
	}
	req := p.current()
	return ui.MatchCode{Symbols: req.Emoji, Names: req.EmojiNames, Large: p.large}
}

// loopback reports a listener that only this computer can reach.
func (p *PairDevice) loopback() bool {
	name, ip := p.address()
	return ip.IsLoopback() || strings.EqualFold(name, "localhost")
}

// nearby reports an address that only devices on the same network can reach.
func (p *PairDevice) nearby() bool {
	_, ip := p.address()
	return ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func (p *PairDevice) address() (string, net.IP) {
	u, err := url.Parse(p.state.View.URL)
	if err != nil {
		return "", nil
	}
	return u.Hostname(), net.ParseIP(u.Hostname())
}

// ownCertificate reports an address with Crude's own certificate, which a
// browser does not know and warns about once.
func (p *PairDevice) ownCertificate() bool {
	c := p.state.View.Config
	return p.state.View.CertificateSHA256 != "" && c.PublicURL == "" && c.CertificateID == "" && c.CertificateFile == ""
}

// words are the title and the text for the stage on screen. qr tells whether
// the code fits on screen.
func (p *PairDevice) words(qr bool) (title, text string, role ui.SemanticColor) {
	s, v := p.state, p.state.View
	switch p.stage() {
	case stageBlocked:
		switch {
		case !s.Local:
			return "Pair on the other computer", "Only the computer that runs Crude can add devices. Switch to Local there.", ui.ColorFg
		case s.Notice != "":
			return "Pairing did not start", s.Notice, ui.ColorError
		case !s.Loaded:
			return "", "Crude could not read remote access. Try again.", ui.ColorFg
		case v.ListenError != "":
			return "Remote access cannot start", v.ListenError, ui.ColorError
		}
		return "Remote access is starting…", "", ui.ColorFg
	case stageAllow:
		return "Let other devices connect?", "Devices on your network can then find this computer. Only the ones that you pair can use Crude on it.", ui.ColorFg
	case stageStarting:
		return "Getting a code…", "", ui.ColorFg
	case stageCompare:
		title = "Pair " + p.current().Name + "?"
		if !Comparable(p.current()) {
			return title, "This device sent no code to compare. Do not pair it.", ui.ColorFg
		}
		return title, "Does the other screen show the same pictures?", ui.ColorFg
	case stageFinishing:
		return "One moment…", "If the other screen asks, choose They match there.", ui.ColorFg
	case stagePaired:
		return p.accepted.Name + " is paired", "It can use Crude on this computer now. You can remove it in Paired devices.", ui.ColorSuccess
	case stageEnded:
		if p.accepted.ID != "" {
			return "Not paired", "The other device stopped. Get a new code to try again.", ui.ColorFg
		}
		return "The code expired", "Get a new code to pair a device.", ui.ColorFg
	}
	title, text = "Scan this with your phone", "Or open the link on another computer."
	switch {
	case p.loopback():
		title, text = "Open the link to pair", "Only this computer can open this link."
	case !qr:
		title, text = "Open the link on the other device", "A larger window shows a code to scan."
	}
	if p.refused {
		text = "That device was not paired. " + text
	}
	return title, text, ui.ColorFg
}

// tip is a short fact that a person needs only when something does not work,
// with an icon that says what it is about.
type tip struct {
	icon ui.ActionIcon
	text string
}

const tipIndent = 3

func (p *PairDevice) tips() []tip {
	var tips []tip
	if p.stage() != stageScan || p.loopback() {
		return nil
	}
	if p.nearby() {
		tips = append(tips, tip{ui.ActionIcon{Text: "-", Nerd: "\U000f05a9"}, "Use the same network on both"})
	}
	if p.ownCertificate() {
		tips = append(tips, tip{ui.ActionIcon{Text: "-", Nerd: "\uf132"}, "Warning? Choose Advanced, then go on"})
	}
	return tips
}

// tipLines are the tips at a width, each with its icon on its first line.
func (p *PairDevice) tipLines(width int) (lines []tip) {
	for _, t := range p.tips() {
		for i, line := range wrapped(t.text, width-tipIndent) {
			if i > 0 {
				t.icon = ui.ActionIcon{}
			}
			lines = append(lines, tip{t.icon, line})
		}
	}
	return lines
}

// failure is why the last answer or window change did not work while the
// window stays open. It takes the place of the text.
func (p *PairDevice) failure() string {
	if p.state.Failed && p.state.View.Pairing.Open {
		return p.state.Notice
	}
	return ""
}

// message is the text below the title.
func (p *PairDevice) message(qr bool) (string, ui.SemanticColor) {
	if text := p.failure(); text != "" {
		return text, ui.ColorError
	}
	_, text, _ := p.words(qr)
	return text, ui.ColorMuted
}

// Clock is the countdown in words.
func (p *PairDevice) Clock() string {
	if p.seconds == 0 {
		return "The code expired"
	}
	return ui.ActionIcon{Nerd: "\uf017"}.Prefix(p.tokens.NerdFont(), fmt.Sprintf("Code expires in %d:%02d", p.seconds/60, p.seconds%60))
}

// lateSeconds is when the countdown shows during the question too. Before
// that it would only hurry the person who compares.
const lateSeconds = 60

func (p *PairDevice) showClock() bool {
	return p.stage() == stageScan || p.stage() == stageCompare && p.seconds <= lateSeconds
}

// rebuild projects the state onto the code, the buttons and Details.
func (p *PairDevice) rebuild() {
	s, v, stage := p.state, p.state.View, p.stage()
	if stage != stageCompare {
		p.request = ""
	}
	var facts []*ui.FieldState
	fact := func(id, label, value string) {
		if value != "" {
			facts = append(facts, ui.ReadOnlyFieldState(id, label, value, ""))
		}
	}
	var buttons []ui.ActionBarButton
	button := func(label, action string, variant ui.ButtonVariant) {
		buttons = append(buttons, ui.ActionBarButton{Label: label, Action: action, Variant: variant, Enabled: !s.Busy})
	}
	link := ""
	switch stage {
	case stageBlocked:
		switch {
		case !s.Local:
		case s.Failed, !s.Loaded:
			button("Try again", ActionHostRetry, ui.VariantPrimary)
		case v.ListenError != "":
			button("Open Remote access", ActionHostSettings, ui.VariantPrimary)
		}
	case stageAllow:
		button("Allow", ActionHostAllow, ui.VariantPrimary)
		if v.Config.Enabled {
			button("Only this computer", ActionHostHere, ui.VariantSecondary)
		}
	case stageScan:
		link = v.URL
		fact("link", "Link", v.URL)
		fact("host", "This computer", remoteconn.DisplayHostIdentity(v.Fingerprint))
		if v.CertificateSHA256 != "" {
			fact("certificate", "Certificate SHA-256", remoteconn.DisplayFingerprint(v.CertificateSHA256))
		}
	case stageCompare:
		req := p.current()
		p.request = req.ID
		buttons = append(buttons,
			ui.ActionBarButton{ID: ui.NewID(p.actions.ID(), "accept/"+req.ID), Label: "They match", Action: ActionHostAccept + req.ID, Variant: ui.VariantPrimary, Enabled: !s.Busy && Comparable(req)},
			ui.ActionBarButton{ID: ui.NewID(p.actions.ID(), "refuse/"+req.ID), Label: "They don't match", Action: ActionHostRefuse + req.ID, Variant: ui.VariantSecondary, Enabled: !s.Busy})
		if len(v.Pairing.Requests) > 1 {
			button("Next device", ActionHostNext, ui.VariantSecondary)
		}
		// One set of pictures is on screen, the one to compare.
		fact("device", "That device", remoteconn.DisplayFingerprint(req.Fingerprint))
		fact("host", "This computer", remoteconn.DisplayFingerprint(v.Fingerprint))
	case stageFinishing:
		button("Cancel", ActionHostStop, ui.VariantSecondary)
	case stagePaired:
		button("Done", ActionHostDone, ui.VariantPrimary)
		button("Pair another", ActionHostPair, ui.VariantSecondary)
	case stageEnded:
		button("New code", ActionHostPair, ui.VariantPrimary)
	}
	if link != p.qrLink {
		p.qrLink, p.qr = link, nil
		if link != "" && !p.loopback() { // a camera is on another device
			if code, err := qrcode.EncodeCompact(link); err == nil {
				p.qr = ui.NewFormField(ui.NewID(p.ID(), "qr"), ui.QRFieldState("qr", code), p.tokens)
				p.qr.SetSurfaceBackground(ui.ColorBg)
				p.grid = p.qr.FieldState().Width
			}
		}
	}
	if !p.Counting() {
		p.grid = 0
	}
	if f := p.detailsHeader(); f != nil {
		p.open = f.Expanded
	}
	focused := ""
	if f := p.form.HelpField(); f != nil {
		focused = f.ID
	}
	p.model = ui.NewFormModel()
	if len(facts) > 0 {
		header := ui.SectionFieldState(fieldDetails, "Details", "")
		header.Expanded = p.open
		for _, f := range append([]*ui.FieldState{header}, facts...) {
			p.model.AddField(f)
		}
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

func (p *PairDevice) detailsHeader() *ui.FieldState {
	if p.model == nil {
		return nil
	}
	return p.model.Field(fieldDetails)
}

func (p *PairDevice) linkActions(scan bool) {
	if !scan && p.actions.FocusedAction() == ui.ActionQRColors {
		p.actions.FocusFirst()
	}
	enabled := !p.state.Busy
	buttons := []ui.ActionBarButton{
		{Label: "Copy link", Action: ActionHostCopy, Variant: ui.VariantPrimary, Enabled: enabled},
		{Label: "Cancel", Action: ActionHostStop, Variant: ui.VariantSecondary, Enabled: enabled},
	}
	if scan && p.qr != nil {
		if toggle, ok := p.qr.QRColorButton(); ok {
			buttons = append(buttons, toggle)
		}
	}
	p.actions.SetButtons(buttons...)
}

// GridWidth is the exact width of the scan code, including its quiet zone.
func (p *PairDevice) GridWidth() int { return p.grid }

// WantedWidth is the width that shows the scan code and then the pictures as
// tiles, or 0. It stays while the window is open, so that a sidebar which grew
// for the code does not jump when a device asks.
func (p *PairDevice) WantedWidth() int {
	if p.grid == 0 {
		return 0
	}
	return max(p.grid, ui.MatchCodeWidth(remotelink.SASLength)) + bodyInset + 1
}

const (
	besideWidth = 36 // the least columns of words beside the code
	wordsWidth  = 60 // the most columns of a line that reads well
	besideGap   = 3
)

// beside reports whether the code stands beside the words, in a wide place.
func (p *PairDevice) beside(width, height int) bool {
	return p.qr != nil && width >= p.grid+besideGap+besideWidth && p.qr.FieldState().Rows <= height
}

// columns is the width of the words.
func (p *PairDevice) columns(width, height int) int {
	if p.beside(width, height) {
		width -= p.grid + besideGap
	}
	return min(width, wordsWidth)
}

// blocks are the parts in one column, from the top. The scan code already has
// a quiet zone around it and is never cut. Where the rows do not hold
// everything, Details goes first, then the tips, the text, the countdown (its
// section header shows it, HeaderDetail) and the title; the code and the
// buttons stay.
func (p *PairDevice) blocks(width, height int) []bodyBlock {
	columns := p.columns(width, height)
	w := contentWidth(columns)
	qr, bar := 0, p.actions.PreferredHeightAtWidth(w)
	if p.qr != nil && !p.beside(width, height) && p.grid <= width && p.qr.FieldState().Rows+bar <= height {
		qr = p.qr.FieldState().Rows
	}
	words, _, _ := p.words(qr > 0 || p.beside(width, height))
	message, _ := p.message(qr > 0 || p.beside(width, height))
	title := &bodyBlock{rect: &p.titleRect, h: len(wrapped(words, w))}
	text := &bodyBlock{rect: &p.textRect, h: len(wrapped(message, w))}
	code := &bodyBlock{rect: &p.codeRect, h: p.code().Rows(w)}
	scan := &bodyBlock{rect: &p.qrRect, h: qr}
	tips := &bodyBlock{rect: &p.tipsRect, h: len(p.tipLines(w))}
	clock := &bodyBlock{rect: &p.clockRect}
	details := &bodyBlock{rect: &p.formRect, h: formHeight(p.form, p.model, w), form: true, section: true}
	if p.showClock() {
		clock.h = 1
	}
	all := []*bodyBlock{title, text, code, scan, tips, clock, {rect: &p.barRect, h: bar}, details}
	if p.qr != nil {
		all = []*bodyBlock{title, scan, text, tips, clock, all[6], details, code}
	}
	used := 0
	for _, b := range all {
		used += b.h
	}
	for _, b := range []*bodyBlock{details, tips, text, clock, title} {
		if used <= height {
			break
		}
		if b == details && qr == 0 {
			continue // it scrolls
		}
		used -= b.h
		b.h = 0
	}
	blocks := make([]bodyBlock, len(all))
	for i, b := range all {
		blocks[i] = *b
	}
	return blocks
}

func wrapped(text string, width int) []string {
	if text == "" {
		return nil
	}
	return rendering.WrapText(text, max(1, width))
}

// BodyHeight requests space for the complete code.
func (p *PairDevice) BodyHeight(width int) int { return 1 + bodyStack(p.blocks(width, 1<<16)) }

// EnterFocus starts at the buttons from the header, and at Details from
// below. A question starts on no control: the person has to choose an answer,
// and an Enter meant for something else cannot give one.
func (p *PairDevice) EnterFocus(last bool) ui.ComponentID {
	if p.stage() == stageCompare {
		return p.ID()
	}
	if last && len(p.model.Fields()) > 0 && !p.formRect.Empty() {
		p.form.FocusLast()
		return p.form.ID()
	}
	p.actions.FocusFirst()
	return p.actions.ID()
}

// Children returns the buttons, Details and the scan code when it shows.
func (p *PairDevice) Children() []ui.Component {
	children := []ui.Component{p.actions, p.form}
	if p.qr != nil && !p.qrRect.Empty() {
		children = append(children, p.qr)
	}
	return children
}

// Measure takes the whole space that its place gives it.
func (p *PairDevice) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}

// Layout stacks the words, the code, the buttons and Details, with the scan
// code beside them in a wide place.
func (p *PairDevice) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	if p.qr != nil {
		_, dark := p.qr.QRColorButton()
		show := dark && p.grid <= r.W && p.qr.FieldState().Rows < r.H
		if show != p.actions.ActionEnabled(ui.ActionQRColors) {
			p.linkActions(show)
		}
		// An extra button can wrap. Do not let the optional switch displace
		// the very code it modifies.
		if show && !p.beside(r.W, r.H) && p.qr.FieldState().Rows+p.actions.HeightAt(ctx, contentWidth(p.columns(r.W, r.H)), r.H) > r.H {
			p.linkActions(false)
		}
	}
	columns := p.columns(r.W, r.H)
	if p.page {
		placeBlocks(p.blocks(r.W, r.H), columns, r.H)
	} else {
		placeAfterTitle(p.blocks(r.W, r.H), columns, r.H)
	}
	switch {
	case p.qr == nil:
		p.qrRect = ui.Rect{}
	case p.beside(r.W, r.H):
		p.qrRect = ui.Rect{X: columns + besideGap, W: p.grid, H: p.qr.FieldState().Rows}
	default:
		p.qrRect.X, p.qrRect.W = min(bodyInset, max(0, r.W-p.grid)), p.grid
	}
	if p.qr != nil {
		p.qr.Layout(ctx, p.qrRect)
	}
	p.form.Layout(ctx, p.formRect)
	p.actions.Layout(ctx, p.barRect)
}

// Paint draws the background, the words, the code and the countdown.
func (p *PairDevice) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := p.Bounds()
	bg := p.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	x, y := ox+r.X, oy+r.Y
	title, _, role := p.words(!p.qrRect.Empty())
	text, ink := p.message(!p.qrRect.Empty())
	for i, line := range wrapped(title, p.titleRect.W) {
		if i < p.titleRect.H {
			buf.WriteString(x+p.titleRect.X, y+p.titleRect.Y+i, line, p.tokens.Color(role), bg, cell.AttrBold)
		}
	}
	p.code().Paint(buf, x, y, p.codeRect, p.tokens, bg)
	paintLines(buf, x+p.textRect.X, y+p.textRect.Y, p.textRect, wrapped(text, p.textRect.W), p.tokens.Color(ink), bg)
	for i, t := range p.tipLines(p.tipsRect.W) {
		if i < p.tipsRect.H {
			left, row := x+p.tipsRect.X, y+p.tipsRect.Y+i
			buf.WriteString(left, row, t.icon.ForFont(p.tokens.NerdFont()), p.tokens.Color(ui.ColorAccent2), bg, 0)
			buf.WriteString(left+tipIndent, row, t.text, p.tokens.Color(ui.ColorMuted), bg, 0)
		}
	}
	if !p.clockRect.Empty() {
		buf.WriteString(x+p.clockRect.X, y+p.clockRect.Y, rendering.TruncateVisual(p.Clock(), p.clockRect.W, "…"), p.tokens.CountdownInk(p.seconds), bg, 0)
	}
}

// SetTokens applies a theme to the screen and its controls.
func (p *PairDevice) SetTokens(t *ui.TokenSet) {
	p.tokens = t
	p.form.SetTokens(t)
	p.actions.SetTokens(t)
	if p.qr != nil {
		p.qr.SetTokens(t)
	}
}

// leave moves the keyboard out of the screen, or around to its other end in
// a page.
func (p *PairDevice) leave(forward bool) ui.EventResult {
	if p.page {
		if !forward && !p.formRect.Empty() && len(p.model.Fields()) > 0 {
			p.form.FocusLast()
			return focusTarget(p.form.ID())
		}
		if !forward {
			p.actions.FocusLast()
			return focusTarget(p.actions.ID())
		}
		p.actions.FocusFirst()
		return focusTarget(p.actions.ID())
	}
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: activitylist.ActionLeaveBody, Payload: activitylist.LeaveBody{ID: p.ID(), Forward: forward}}}
}

// Handle moves the keyboard from a question to its answers, and makes Esc go
// back.
func (p *PairDevice) Handle(_ ui.EventContext, e ui.Event) ui.EventResult {
	if !e.IsKey() {
		return ui.EventResult{}
	}
	switch key := e.Key; {
	case key.Code == tea.KeyEsc && key.Mod == 0 && !p.page, key.Code == tea.KeyUp && !p.page, key.Code == tea.KeyTab && key.Mod == tea.ModShift:
		return p.leave(false)
	case key.Code == tea.KeyTab, key.Code == tea.KeyDown, key.Code == tea.KeyLeft, key.Code == tea.KeyRight:
		p.actions.FocusFirst()
		return focusTarget(p.actions.ID())
	}
	return ui.EventResult{}
}

// HandleAction moves the focus between the buttons and Details and gives a
// decision to the owner of the screen.
func (p *PairDevice) HandleAction(ctx ui.EventContext, action ui.Action) ui.EventResult {
	id := string(action.ID)
	details := !p.formRect.Empty()
	switch id {
	case ui.ActionQRColors:
		return p.qr.ToggleQRColors(p.actions)
	case ui.ActionToggleSection:
		p.form.ToggleSection(fieldDetails)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "form.exit.forward":
		return p.leave(true)
	case "form.exit.backward":
		p.actions.FocusLast()
		return focusTarget(p.actions.ID())
	case "form.cancel":
		if p.page {
			return ui.EventResult{}
		}
		return p.leave(false)
	case "actionbar.exit.forward":
		if details {
			p.form.FocusFirst()
			return focusTarget(p.form.ID())
		}
		return p.leave(true)
	case "actionbar.exit.backward":
		return p.leave(false)
	case ActionHostHere:
		p.here = true
		p.rebuild()
		p.actions.FocusFirst()
		result := focusTarget(p.actions.ID())
		result.Invalidate |= ui.InvalidateLayout
		return result
	case ActionHostNext:
		requests := p.state.View.Pairing.Requests
		if i := slices.IndexFunc(requests, func(r coreprotocol.RemotePairingRequest) bool { return r.ID == p.request }); i >= 0 {
			p.request = requests[(i+1)%len(requests)].ID
			p.asked = p.clockNow()
			p.rebuild()
		}
		result := focusTarget(p.EnterFocus(false))
		result.Invalidate |= ui.InvalidateLayout
		return result
	}
	for _, prefix := range []string{ActionHostAccept, ActionHostRefuse} {
		if request, ok := strings.CutPrefix(id, prefix); ok {
			if request != p.request || p.stage() != stageCompare || p.seconds == 0 || p.clockNow().Sub(p.asked) < settleTime {
				return ui.EventResult{Handled: true}
			}
			return p.answer(ctx, prefix)
		}
	}
	switch id {
	case ActionHostPair, ActionHostStop, ActionHostDone, ActionHostCopy, ActionHostSettings, ActionHostRetry, ActionHostAllow:
		return p.decide(ctx, id, "")
	}
	return ui.EventResult{}
}

// NetworkAddress is where the host must listen so that other devices reach
// it: the address in its settings, but the best LAN instead of loopback. A
// public address already leads to the loopback listener.
func NetworkAddress(c coreprotocol.RemoteAccessConfig) string {
	host, port, err := net.SplitHostPort(c.ListenAddress)
	scope, family := network.ListenHost(host)
	if err != nil || c.PublicURL != "" || !net.ParseIP(scope).IsLoopback() && !strings.EqualFold(scope, "localhost") {
		return c.ListenAddress
	}
	// The default loopback opens the best available LAN.
	if family == network.IPv4 {
		family = ""
	}
	return net.JoinHostPort(network.FamilyHost(network.AutomaticHost, family), port)
}

// answer gives the owner's answer for the device on screen.
func (p *PairDevice) answer(ctx ui.EventContext, action string) ui.EventResult {
	req := p.current()
	if action == ActionHostAccept {
		if !Comparable(req) {
			return ui.EventResult{Handled: true}
		}
		p.accepted, p.refused = req, false
	} else {
		p.refused = true
	}
	return p.decide(ctx, action, req.ID)
}

// Semantics names the screen for assistive output and self-control.
func (p *PairDevice) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Pair a device"}
}
