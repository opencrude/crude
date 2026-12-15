// Package remotes supplies the shared native connection editor. Persistence and
// connection attempts belong to the client manager, never to this component.
package remotes

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/usertext"
)

const FormID ui.ComponentID = "remotes/form"
const ActionsID ui.ComponentID = "remotes/actions"

type ActionMsg struct {
	Target *ConnectionEditor
	Action string
}

type ConnectionEditor struct {
	ui.Base
	Model              *ui.FormModel
	Form               *ui.Form
	Actions            *ui.ActionBar
	status             *ui.TextArea
	scrollbar          *ui.ScrollbarControl
	tokens             *ui.TokenSet
	headerRect         ui.Rect
	helpRect           ui.Rect
	statusText         string
	connection         remoteconn.Connection
	values             map[string]string
	fallback           bool
	sshHosts           []string
	pairing            []string
	open, busy, remove bool
}

func NewConnection(th *theme.Theme, c remoteconn.Connection, open bool) *ConnectionEditor {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &ConnectionEditor{Base: ui.NewBase("remotes/editor"), Model: ui.NewFormModel(), connection: c, open: open, tokens: tokens}
	if c.Kind == "" {
		c.Kind = remoteconn.KindSSH
	}
	port := ""
	if c.Port != 0 {
		port = strconv.Itoa(c.Port)
	}
	s.values = map[string]string{"name": c.Name, "kind": c.Kind, "host": c.Host, "port": port, "user": c.User, "identity": c.IdentityFile, "url": c.URL}
	if c.Kind == remoteconn.KindWeb && c.URL != "" && c.Fingerprint != "" {
		s.values["url"] = c.URL + "#pair=" + c.Fingerprint
	}
	if open {
		s.Model.AddField(&ui.FieldState{ID: "root", Label: "Workspace path", Description: "Enter the full workspace path on the remote computer.", Type: ui.FieldText, Value: ui.StringValue(""), Initial: ui.StringValue("")})
	} else {
		s.Model = s.fields()
	}
	s.Form = ui.NewForm(FormID, s.Model, "", "", tokens)
	s.Form.SetFieldGap(1)
	s.Form.SetHideDescriptions(true)
	s.scrollbar = ui.NewScrollbarControl("remotes/form-scroll", s.Form.Scroll(), tokens)
	s.scrollbar.SetSurfaceBackground(ui.ColorPopupBg)
	s.scrollbar.SetPointerTargetSize(1)
	s.Form.SetArrowExitsForm(true)
	s.status = ui.NewTextArea("remotes/status", tokens, true)
	s.status.SetReadOnly(true)
	s.status.SetLinks(true)
	if open {
		s.SetStatus("Enter the folder path on the remote computer.")
	} else if c.NeedsPairing() {
		s.SetStatus("Pair this device again: paste the address from the host's Remote access settings, then choose Pair & save.")
	}
	s.Actions = ui.NewActionBar(ActionsID, tokens)
	s.Actions.SetShowRule(true)
	s.Actions.SetCancelAction("cancel")
	s.buttons()
	return s
}

// fields builds the form for the selected connection type. Values typed
// for the other type are kept, so switching back restores them.
func (s *ConnectionEditor) fields() *ui.FormModel {
	model := ui.NewFormModel()
	add := func(id, label, description string, kind ui.FieldType) *ui.FieldState {
		value := s.values[id]
		initial := value
		f := &ui.FieldState{ID: id, Label: label, Description: description, Type: kind, Value: ui.StringValue(value), Initial: ui.StringValue(initial)}
		model.AddField(f)
		return f
	}
	add("name", "Name", "Choose a name for this connection on this client.", ui.FieldText)
	model.AddField(ui.SegmentedFieldState("kind", "Connection type", []ui.FormOption{{ID: remoteconn.KindSSH, Label: "SSH"}, {ID: remoteconn.KindWeb, Label: "Web"}}, s.values["kind"], "SSH uses your system SSH configuration; Web connects to the host's HTTPS address with an end-to-end encrypted link."))
	if s.values["kind"] == remoteconn.KindWeb {
		url := add("url", "Web address", "Paste the full pairing link from Remote access on the host.", ui.FieldText)
		url.Placeholder = "https://laptop.example.ts.net"
		model.AddField(&ui.FieldState{ID: "security", Label: "Device identity", Type: ui.FieldSeparator})
		model.AddField(ui.BoolFieldState("fallback", "Identity file", s.fallback, "Allow a private 0600 file for this device's identity only if the system keychain is unavailable."))
	} else {
		if len(s.sshHosts) > 0 {
			f := &ui.FieldState{ID: "ssh-config", Label: "Saved SSH host", Description: "Choose an alias from your system SSH configuration, or enter the host manually.", Type: ui.FieldSelect, Value: ui.StringValue(""), Options: []ui.FormOption{{ID: "", Label: "Enter host manually"}}}
			for _, host := range s.sshHosts {
				f.Options = append(f.Options, ui.FormOption{ID: host, Label: host})
			}
			model.AddField(f)
		}
		add("host", "Host or alias", "Enter a host name, IP address or SSH alias; SSH verifies known hosts strictly.", ui.FieldText).Placeholder = "example.com"
		add("port", "Port", "Leave blank to use your SSH configuration.", ui.FieldText).Numeric = true
		add("user", "SSH user", "Leave blank to use your SSH configuration.", ui.FieldText)
		add("identity", "SSH identity file", "Optional private-key path for SSH. No password is stored.", ui.FieldText)
	}
	model.OnChanged(func(id string) {
		s.capture()
		switch id {
		case "kind":
			s.relayout()
		case "ssh-config":
			if host := s.values["ssh-config"]; host != "" {
				s.values["host"] = host
				s.Model.SetValue("host", ui.StringValue(host))
				s.Form.SetForm(s.Model, "", "")
			}
		}
	})
	return model
}

// capture copies the form's values, so a rebuilt form keeps them.
func (s *ConnectionEditor) capture() {
	for _, f := range s.Model.Fields() {
		switch f.ID {
		case "fallback":
			s.fallback = ui.BoolFieldValue(f)
		case "security", "root":
		default:
			s.values[f.ID] = f.Value.String()
		}
	}
}

func (s *ConnectionEditor) relayout() {
	focused := ""
	if f := s.Form.HelpField(); f != nil {
		focused = f.ID
	}
	s.Model = s.fields()
	s.Form.SetForm(s.Model, "", "")
	if focused != "" {
		s.Form.FocusField(focused)
	}
	s.buttons()
}

// SetSSHHosts offers hosts from the SSH configuration as choices for a
// new SSH entry. An editor that opens an entry ignores them.
func (s *ConnectionEditor) SetSSHHosts(hosts []string) {
	if len(hosts) == 0 || s.open {
		return
	}
	s.capture()
	s.sshHosts = hosts
	s.relayout()
}

func (s *ConnectionEditor) buttons() {
	primary := "Test & save"
	action := "save"
	if s.open {
		primary = "Open workspace"
		action = "open"
	}
	if s.remove {
		s.Actions.SetButtons(ui.ActionBarButton{Label: "Remove from this client", Action: "remove", Enabled: !s.busy, Variant: ui.VariantDanger}, ui.ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
		s.Actions.FocusLast()
		return
	}
	if s.pairing != nil {
		s.Actions.SetButtons(ui.ActionBarButton{Label: "They match", Action: "match", Enabled: !s.busy, Variant: ui.VariantPrimary}, ui.ActionBarButton{Label: "They don't match", Action: "mismatch", Enabled: !s.busy, Variant: ui.VariantDanger}, ui.ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
		s.Actions.FocusLast()
		return
	}
	if !s.open && s.values["kind"] == remoteconn.KindWeb && s.needsPairing() {
		primary, action = "Pair & save", "pair"
	}
	buttons := []ui.ActionBarButton{{Label: primary, Action: action, Enabled: !s.busy, Variant: ui.VariantPrimary}}
	if !s.open {
		buttons = append(buttons, ui.ActionBarButton{Label: "Test", Action: "test", Enabled: !s.busy, Variant: ui.VariantSecondary})
	}
	buttons = append(buttons, ui.ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
	s.Actions.SetButtons(buttons...)
}
func (s *ConnectionEditor) ConfirmRemove() {
	s.remove = true
	s.SetStatus("Remove the saved connection and its device credential from this client? This does not revoke the device on the host. You can add and pair it again later.")
	s.buttons()
}
func (s *ConnectionEditor) SetBusy(b bool) {
	s.busy = b
	for _, f := range s.Model.Fields() {
		f.Disabled = b || s.pairing != nil
	}
	s.Form.SetForm(s.Model, "", "")
	s.buttons()
}
func (s *ConnectionEditor) SetStatus(text string) {
	s.statusText = text
	s.status.SetValue(text)
}
func (s *ConnectionEditor) Root() string { return s.Model.Field("root").Value.String() }
func (s *ConnectionEditor) SetRoot(root string) {
	s.Model.SetValue("root", ui.StringValue(root))
	s.Form.SetForm(s.Model, "", "")
}

// needsPairing reports whether Save must pair: the saved connection has no
// paired core, or the address or its pin now names another core.
func (s *ConnectionEditor) needsPairing() bool {
	address, pin, err := remoteconn.ParseWebAddress(s.values["url"])
	saved := s.connection
	return err != nil || saved.Kind != remoteconn.KindWeb || saved.NeedsPairing() || saved.URL != address || (pin != "" && pin != saved.Fingerprint)
}

// Draft is the connection as entered. A web connection keeps its paired core
// only while the address still names that core; otherwise its fingerprint is
// empty and Save must pair.
func (s *ConnectionEditor) Draft() (shellport.RemoteConnectionDraft, error) {
	s.capture()
	c := s.connection
	v := func(id string) string { return strings.TrimSpace(s.values[id]) }
	c.Name, c.Kind = v("name"), v("kind")
	c.Host, c.User, c.IdentityFile, c.Port, c.URL, c.Fingerprint = "", "", "", 0, "", ""
	pin := ""
	if c.Kind == remoteconn.KindWeb {
		address, fingerprint, err := remoteconn.ParseWebAddress(v("url"))
		if err != nil {
			return shellport.RemoteConnectionDraft{}, err
		}
		c.URL, pin = address, fingerprint
		if !s.needsPairing() {
			c.Fingerprint = s.connection.Fingerprint
		}
	} else {
		c.Host, c.User, c.IdentityFile = v("host"), v("user"), v("identity")
		if port := v("port"); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil {
				return shellport.RemoteConnectionDraft{}, usertext.InputError("Enter a port number from 1 to 65535.")
			}
			c.Port = n
		}
	}
	if err := c.Validate(); err != nil {
		return shellport.RemoteConnectionDraft{}, err
	}
	return shellport.RemoteConnectionDraft{Connection: c, Pin: pin, AllowFileFallback: s.fallback}, nil
}

// ShowPairing asks the person to compare the emoji with the host's screen.
func (s *ConnectionEditor) ShowPairing(fingerprint string, emoji, names []string) {
	s.pairing = emoji
	s.SetStatus("Host identity\n" + remoteconn.DisplayHostIdentity(fingerprint) + "\n\nPairing code\n" + strings.Join(emoji, "  ") + "\n" + strings.Join(names, " · "))
	s.SetBusy(false)
}

// EndPairing returns to the form after a pairing ends.
func (s *ConnectionEditor) EndPairing() {
	s.pairing = nil
	s.SetBusy(s.busy)
}

// Pairing reports whether the emoji question is on screen.
func (s *ConnectionEditor) Pairing() bool { return s.pairing != nil }

func (s *ConnectionEditor) Children() []ui.Component {
	children := []ui.Component{s.status, s.Actions}
	if !s.remove && !s.Pairing() {
		children = append(children, s.Form)
		if s.scrollbar.Needed() {
			children = append(children, s.scrollbar)
		}
	}
	return children
}
func (s *ConnectionEditor) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}
func (s *ConnectionEditor) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	// Footer decisions survive short grids. The shared settings rhythm is a
	// three-row header, scrollable body, field-help row, then rule + decisions.
	footerH := min(2, max(0, r.H))
	if s.Pairing() {
		footerH = min(max(0, r.H-4), s.Actions.PreferredHeightAtWidth(r.W))
	}
	bodyEnd := max(0, r.H-footerH)
	headerH := min(3, bodyEnd)
	s.headerRect = ui.Rect{W: r.W, H: headerH}
	helpH := min(1, max(0, bodyEnd-headerH))
	statusH := 0
	if s.statusText != "" {
		statusH = min(3, max(0, bodyEnd-headerH-helpH-1))
	}
	formH := max(0, bodyEnd-headerH-helpH-statusH)
	if s.remove || s.Pairing() {
		helpH = 0
		statusH = max(0, bodyEnd-headerH)
		formH = 0
	}
	formW := r.W
	s.Form.Layout(ctx, ui.Rect{Y: headerH, W: formW, H: formH})
	if s.scrollbar.Needed() {
		formW = max(0, r.W-1)
		s.Form.Layout(ctx, ui.Rect{Y: headerH, W: formW, H: formH})
	}
	s.scrollbar.Layout(ctx, ui.Rect{X: formW, Y: headerH, W: min(1, max(0, r.W-formW)), H: formH})
	s.status.Layout(ctx, ui.Rect{Y: headerH + formH, W: r.W, H: statusH})
	s.helpRect = ui.Rect{Y: bodyEnd - helpH, W: r.W, H: helpH}
	s.Actions.SetShowRule(footerH > 1)
	s.Actions.Layout(ctx, ui.Rect{Y: bodyEnd, W: r.W, H: footerH})
}
func (s *ConnectionEditor) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	bg := s.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	x, y := ox+r.X, oy+r.Y
	title, subtitle := "Connection details", "Save tests this exact connection before storing it on this client."
	if s.pairing != nil {
		title, subtitle = "Compare the emoji", "Check all seven emoji in the pairing code."
	}
	if s.open {
		title, subtitle = "Workspace destination", "Open a workspace on the selected computer."
	}
	if s.remove {
		title, subtitle = "Remove connection", "The host and its workspaces are not deleted."
	}
	if s.headerRect.H > 0 {
		buf.WriteString(x, y, rendering.TruncateVisual(title, r.W, "…"), s.tokens.Color(ui.ColorAccent), bg, cell.AttrBold)
	}
	if s.headerRect.H > 1 {
		buf.WriteString(x, y+1, rendering.TruncateVisual(subtitle, r.W, "…"), s.tokens.Color(ui.ColorMuted), bg, 0)
	}
	if field := s.Form.HelpField(); field != nil && !s.helpRect.Empty() {
		text, ink := field.Description, ui.ColorMuted
		if len(field.Errors) > 0 {
			text, ink = strings.Join(field.Errors, " · "), ui.ColorError
		}
		text = strings.Join(strings.Fields(text), " ")
		buf.WriteString(x+s.helpRect.X, y+s.helpRect.Y, rendering.TruncateVisual(text, s.helpRect.W, "…"), s.tokens.Color(ink), bg, 0)
	}
}
func (s *ConnectionEditor) SetTokens(t *ui.TokenSet) {
	s.tokens = t
	s.Form.SetTokens(t)
	s.scrollbar.SetTokens(t)
	s.status.SetTokens(t)
	s.Actions.SetTokens(t)
}
func (s *ConnectionEditor) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() && e.Key.Code == tea.KeyEsc {
		return s.HandleAction(ctx, ui.Action{ID: "cancel"})
	}
	return ui.EventResult{}
}
func (s *ConnectionEditor) HandleAction(_ ui.EventContext, a ui.Action) ui.EventResult {
	focus := func(id ui.ComponentID) ui.EventResult {
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	switch a.ID {
	case "form.exit.forward", "form.exit.backward":
		s.Actions.FocusLast()
		return focus(ActionsID)
	case "actionbar.exit.forward", "actionbar.exit.backward":
		if s.remove || s.Pairing() {
			return focus(ActionsID)
		}
		s.Form.FocusFirst()
		return focus(FormID)
	case "form.cancel":
		a.ID = "cancel"
	case "form.changed":
		s.capture()
		s.buttons()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateLayout}
	}
	if a.ID == "cancel" || (!s.busy && (a.ID == "save" || a.ID == "pair" || a.ID == "test" || a.ID == "open" || a.ID == "remove" || a.ID == "match" || a.ID == "mismatch")) {
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Target: s, Action: a.ID} }}
	}
	return ui.EventResult{}
}
func (s *ConnectionEditor) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: "Remote connection"}
}
