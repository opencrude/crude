package remotes

import (
	"net"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/remoteconn"
	"crude/tui/cell"
	"crude/tui/screens/activitylist"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// AddPhase is where adding a connection is.
type AddPhase int

const (
	// AddIdle waits for the pairing link.
	AddIdle AddPhase = iota
	// AddConnecting reaches the other computer until both screens show
	// the emoji.
	AddConnecting
	// AddComparing asks the person to compare the emoji. Only an address
	// without the pairing part needs it: a pairing link names the computer.
	AddComparing
	// AddWaiting shows the emoji and waits for the other computer's owner.
	AddWaiting
)

// The actions of the Add a connection body.
const (
	ActionPair     = "remotes.pair"
	ActionMatch    = "remotes.match"
	ActionMismatch = "remotes.mismatch"
	ActionCancel   = "remotes.cancel"
)

const (
	fieldLink     = "link"
	fieldFallback = "fallback"
	fieldHost     = "host"
)

// AddMsg is a decision in the Add a connection body.
type AddMsg struct {
	Target *AddConnection
	Action string
}

// AddConnection is the body of Add a connection. The person pastes the
// pairing link that the other computer shows. Then both screens show the same
// emoji, and the owner of that computer says so there.
type AddConnection struct {
	ui.Base
	tokens   *ui.TokenSet
	model    *ui.FormModel
	form     *ui.Form
	actions  *ui.ActionBar
	phase    AddPhase
	link     string
	fallback bool // the person allows a private file for the identity
	offer    bool // the keychain failed, so the private-file choice shows
	target   remoteconn.Connection
	status   string
	failed   bool
	host     string
	code     ui.MatchCode
	large    bool // SetLargeText
	open     bool // Details is open
	// Layout, in body coordinates.
	titleRect, codeRect, formRect, textRect, barRect ui.Rect
}

var _ activitylist.SectionBody = (*AddConnection)(nil)

// NewAddConnection builds the body with the section body ID.
func NewAddConnection(th *theme.Theme, id ui.ComponentID) *AddConnection {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	a := &AddConnection{Base: ui.NewBase(id), tokens: tokens}
	a.form = newBodyForm(ui.NewID(id, "form"), tokens)
	a.form.SetChordAction("enter", ActionPair)
	a.actions = newBodyActions(ui.NewID(id, "actions"), tokens)
	a.rebuild()
	return a
}

// newBodyForm is the Settings form dialect on the sidebar surface, with
// labels above their controls.
func newBodyForm(id ui.ComponentID, tokens *ui.TokenSet) *ui.Form {
	form := ui.NewForm(id, ui.NewFormModel(), "", "", tokens)
	form.SetSurfaceBackground(ui.ColorBg)
	form.SetFieldGap(1)
	form.SetStackBelow(1 << 16)
	form.SetHideModified(true)
	form.SetArrowExitsForm(true)
	return form
}

func newBodyActions(id ui.ComponentID, tokens *ui.TokenSet) *ui.ActionBar {
	actions := ui.NewActionBar(id, tokens)
	actions.SetAlignEnd(false)
	actions.SetWrap(true)
	actions.SetSurfaceBackground(ui.ColorBg)
	return actions
}

// SetLargeText tells whether the terminal draws text at twice the size.
func (a *AddConnection) SetLargeText(on bool) { a.large = on }

// Phase reports where adding a connection is.
func (a *AddConnection) Phase() AddPhase { return a.phase }

// Link is the pairing link as entered.
func (a *AddConnection) Link() string { return strings.TrimSpace(a.link) }

// AllowFileFallback reports whether the person allows a private file for
// the device identity.
func (a *AddConnection) AllowFileFallback() bool { return a.offer && a.fallback }

// Target is the unpaired saved connection to pair again, or zero.
func (a *AddConnection) Target() remoteconn.Connection { return a.target }

// Reset empties the body for the next connection.
func (a *AddConnection) Reset() {
	a.phase, a.link, a.fallback, a.offer, a.target = AddIdle, "", false, false, remoteconn.Connection{}
	a.status, a.failed, a.host, a.code, a.open = "", false, "", ui.MatchCode{}, false
	a.rebuild()
}

// SetTarget pairs an unpaired saved connection again, keeping its name and
// recent workspaces.
func (a *AddConnection) SetTarget(c remoteconn.Connection) {
	a.Reset()
	a.target = c
	a.link = c.URL
	a.rebuild()
}

// SetPhase moves to phase and shows status below the controls. A failed
// status is an error the person can fix and try again.
func (a *AddConnection) SetPhase(phase AddPhase, status string, failed bool) {
	a.capture()
	a.phase, a.status, a.failed = phase, status, failed
	if phase != AddComparing && phase != AddWaiting {
		a.host, a.code = "", ui.MatchCode{}
	}
	a.rebuild()
}

// OfferFileFallback shows the private-file choice, after the system
// keychain could not save the device identity.
func (a *AddConnection) OfferFileFallback() {
	a.capture()
	a.offer = true
	a.rebuild()
}

// ShowComparison shows the emoji that the other computer shows too. ask lets
// the person answer here as well as there.
func (a *AddConnection) ShowComparison(fingerprint string, emoji, names []string, ask bool) {
	a.capture()
	a.phase, a.status, a.failed = AddWaiting, "", false
	if ask {
		a.phase = AddComparing
	}
	a.host, a.code = remoteconn.DisplayFingerprint(fingerprint), ui.MatchCode{Symbols: emoji, Names: names}
	a.rebuild()
}

// ConnectionName names a new connection after the host in its address: the
// first label of a DNS name with three or more labels (laptop in
// laptop.example.ts.net), else the whole host.
func ConnectionName(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return "Remote computer"
	}
	host := u.Hostname()
	if net.ParseIP(host) != nil {
		return host
	}
	if labels := strings.Split(host, "."); len(labels) >= 3 && labels[0] != "" {
		return labels[0]
	}
	return host
}

// capture copies the values the person typed, before the form is rebuilt.
func (a *AddConnection) capture() {
	if a.model == nil {
		return
	}
	if f := a.model.Field(fieldLink); f != nil {
		a.link = f.Value.String()
	}
	if f := a.model.Field(fieldFallback); f != nil {
		a.fallback = ui.BoolFieldValue(f)
	}
	if f := a.model.Field(fieldDetails); f != nil {
		a.open = f.Expanded
	}
}

// rebuild projects the phase onto the form and the buttons.
func (a *AddConnection) rebuild() {
	busy := a.phase != AddIdle
	var fields []*ui.FieldState
	switch a.phase {
	case AddIdle, AddConnecting:
		link := ui.TextFieldState(fieldLink, "Pairing link", a.link, "")
		link.Placeholder = "https://…#pair=…"
		link.Disabled = busy
		fields = append(fields, link)
		if a.offer {
			file := ui.BoolFieldState(fieldFallback, "Use a private file", a.fallback, "")
			file.Disabled = busy
			fields = append(fields, file)
		}
	case AddComparing, AddWaiting:
		if a.host != "" {
			details := ui.SectionFieldState(fieldDetails, "Details", "")
			details.Expanded = a.open
			fields = append(fields, details, ui.ReadOnlyFieldState(fieldHost, "That computer", a.host, ""))
		}
	}
	focused := ""
	if f := a.form.HelpField(); f != nil {
		focused = f.ID
	}
	a.model = ui.NewFormModel()
	for _, f := range fields {
		a.model.AddField(f)
	}
	a.model.OnChanged(func(string) { a.capture() })
	a.form.SetForm(a.model, "", "")
	if focused != "" {
		a.form.FocusField(focused)
	}
	switch a.phase {
	case AddIdle:
		a.actions.SetButtons(ui.ActionBarButton{Label: "Pair", Action: ActionPair, Variant: ui.VariantPrimary, Enabled: true})
		if a.target.ID != "" {
			a.actions.SetButtons(ui.ActionBarButton{Label: "Pair", Action: ActionPair, Variant: ui.VariantPrimary, Enabled: true},
				ui.ActionBarButton{Label: "Cancel", Action: ActionCancel, Variant: ui.VariantSecondary, Enabled: true})
		}
	case AddComparing:
		a.actions.SetButtons(ui.ActionBarButton{Label: "They match", Action: ActionMatch, Variant: ui.VariantPrimary, Enabled: true},
			ui.ActionBarButton{Label: "They don't match", Action: ActionMismatch, Variant: ui.VariantSecondary, Enabled: true})
	default:
		a.actions.SetButtons(ui.ActionBarButton{Label: "Cancel", Action: ActionCancel, Variant: ui.VariantSecondary, Enabled: true})
	}
}

// title is the question or the state while the emoji show.
func (a *AddConnection) title() string {
	if a.code.Empty() {
		return ""
	}
	return "Does that computer show the same pictures?"
}

// text is the guidance or result below the controls.
func (a *AddConnection) text() (string, ui.SemanticColor) {
	switch {
	case a.status != "" && a.failed:
		return a.status, ui.ColorError
	case a.status != "":
		return a.status, ui.ColorMuted
	case a.phase == AddComparing:
		return "Then choose They match here and there.", ui.ColorMuted
	case a.phase == AddWaiting:
		return "Then choose They match there.", ui.ColorMuted
	case a.target.ID != "":
		return "Pair " + a.target.Name + " again. On that computer, open Remotes and choose Pair a device.", ui.ColorMuted
	}
	return "On the other computer, open Remotes → Pair a device. Copy the link here.", ui.ColorMuted
}

// blocks lists the body's parts in order, at content width w.
func (a *AddConnection) blocks(w int) []bodyBlock {
	text, _ := a.text()
	title := bodyBlock{rect: &a.titleRect, h: len(wrapped(a.title(), w))}
	code := bodyBlock{rect: &a.codeRect, h: a.picture().Rows(w)}
	form := bodyBlock{rect: &a.formRect, h: formHeight(a.form, a.model, w), form: true}
	guide := bodyBlock{rect: &a.textRect, h: len(wrapped(text, w))}
	bar := bodyBlock{rect: &a.barRect, h: a.actions.PreferredHeightAtWidth(w)}
	if a.code.Empty() {
		return []bodyBlock{title, code, form, guide, bar}
	}
	return []bodyBlock{title, code, guide, bar, form} // Details is last
}

func (a *AddConnection) picture() ui.MatchCode {
	code := a.code
	code.Large = a.large
	return code
}

// BodyHeight is the form, the guidance and the buttons with a row between them.
func (a *AddConnection) BodyHeight(width int) int { return bodyStack(a.blocks(contentWidth(width))) }

// EnterFocus starts at the link from the header, and at the buttons from
// below or while the form is busy.
func (a *AddConnection) EnterFocus(last bool) ui.ComponentID {
	if last != (a.phase == AddComparing) || a.phase == AddConnecting || a.phase == AddWaiting {
		a.actions.FocusFirst()
		return a.actions.ID()
	}
	a.form.FocusFirst()
	return a.form.ID()
}

// Children returns the link form and the button row.
func (a *AddConnection) Children() []ui.Component {
	return []ui.Component{a.form, a.actions}
}

// Measure takes the whole space that the section gives the body.
func (a *AddConnection) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}

// Layout stacks the message, the form and the buttons.
func (a *AddConnection) Layout(ctx ui.LayoutContext, r ui.Rect) {
	a.SetBounds(r)
	placeBlocks(a.blocks(contentWidth(r.W)), r.W, r.H)
	a.form.Layout(ctx, a.formRect)
	a.actions.Layout(ctx, a.barRect)
}

// Paint draws the background and the current message.
func (a *AddConnection) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := a.Bounds()
	bg := a.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	x, y := ox+r.X, oy+r.Y
	for i, line := range wrapped(a.title(), a.titleRect.W) {
		if i < a.titleRect.H {
			buf.WriteString(x+a.titleRect.X, y+a.titleRect.Y+i, line, a.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
		}
	}
	a.picture().Paint(buf, x, y, a.codeRect, a.tokens, bg)
	text, role := a.text()
	paintLines(buf, ox+r.X+a.textRect.X, oy+r.Y+a.textRect.Y, a.textRect, wrapped(text, a.textRect.W), a.tokens.Color(role), bg)
}

// SetTokens applies a theme to the body and its controls.
func (a *AddConnection) SetTokens(t *ui.TokenSet) {
	a.tokens = t
	a.form.SetTokens(t)
	a.actions.SetTokens(t)
}

func (a *AddConnection) leave(forward bool) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: activitylist.ActionLeaveBody, Payload: activitylist.LeaveBody{ID: a.ID(), Forward: forward}}}
}

// Handle makes Esc go back to the section header.
func (a *AddConnection) Handle(_ ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() && e.Key.Code == tea.KeyEsc && e.Key.Mod == 0 {
		return a.leave(false)
	}
	return ui.EventResult{}
}

// HandleAction moves focus between the form, the buttons and the header,
// and sends a pairing step to the shell as an AddMsg.
func (a *AddConnection) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	form := len(a.model.Fields()) > 0 && a.phase != AddConnecting
	below := form && !a.code.Empty() // the form is Details, after the buttons
	switch action.ID {
	case ui.ActionToggleSection:
		a.form.ToggleSection(fieldDetails)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateLayout}
	case "form.exit.forward":
		if below {
			return a.leave(true)
		}
		a.actions.FocusFirst()
		return focusTarget(a.actions.ID())
	case "form.exit.backward":
		if below {
			a.actions.FocusLast()
			return focusTarget(a.actions.ID())
		}
		return a.leave(false)
	case "form.cancel":
		// Esc in the form is back: to the section header, keeping the link.
		return a.leave(false)
	case "actionbar.exit.forward":
		if below {
			a.form.FocusFirst()
			return focusTarget(a.form.ID())
		}
		return a.leave(true)
	case "actionbar.exit.backward":
		if form && !below {
			a.form.FocusLast()
			return focusTarget(a.form.ID())
		}
		return a.leave(false)
	case "form.changed":
		a.capture()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateLayout}
	case ActionPair:
		if a.phase != AddIdle {
			return ui.EventResult{Handled: true}
		}
		a.capture()
	case ActionMatch, ActionMismatch:
		if a.phase != AddComparing {
			return ui.EventResult{Handled: true}
		}
	case ActionCancel:
	default:
		return ui.EventResult{}
	}
	id := string(action.ID)
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return AddMsg{Target: a, Action: id} }}
}

// Semantics names the body for assistive output and self-control.
func (a *AddConnection) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Add a connection"}
}
