package settingspages

import (
	"crypto/x509"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/internal/network"
	"crude/text/textsearch"
	"crude/tui/rendering"
	"crude/tui/screens/remotes"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/setting"
)

// remoteCatalog shares one list/detail interaction between paired devices and
// server identities. The draft always belongs to the original Settings form.
type remoteCatalog struct {
	tabs            *ui.Tabs
	search          *remoteSearch
	table           *ui.Table
	scroll          *ui.ScrollbarControl
	actions         *ui.ActionBar
	detail          string
	files           *certificateFiles
	summary, notice string
	preview         ui.Rect
	pair            *remotes.PairDevice
}

type remoteSearch struct{ *ui.FilterField }

func (f *remoteSearch) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() {
		switch e.Key.Code {
		case tea.KeyDown, tea.KeyEnter, tea.KeyTab:
			action := "settings.remote.rows"
			if e.Key.Mod.Contains(tea.ModShift) {
				action = "settings.remote.tabs"
			}
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: action}}
		}
	}
	return f.FilterField.Handle(ctx, e)
}

func (s *WorkspaceSettingsSurface) initRemoteCatalog() {
	t := s.tokens
	r := &s.remote
	r.tabs = ui.NewTabs(s.controlID("settings/remote/tabs"), t)
	r.setTab("access", false)
	r.search = &remoteSearch{ui.NewFilterField(s.controlID("settings/remote/search"), t)}
	r.search.SetPrompt(ui.SearchGlyphEnd(t))
	r.search.SetPromptPlacement(ui.PromptEnd)
	r.search.OnChanged(func(string) { r.table.ResetResults(); s.refreshRemoteRows() })
	r.table = ui.NewTable(s.controlID("settings/remote/table"), t)
	r.table.SetActivateAction("settings.remote.details")
	r.table.SetRowActions(rowMenuAction)
	r.table.SetShowHeader(true)
	r.table.SetColumnGap(2)
	r.scroll = ui.NewScrollbarControl(s.controlID("settings/remote/scroll"), r.table.Scroll(), t)
	r.actions = ui.NewActionBar(s.controlID("settings/remote/actions"), t)
	r.actions.SetAlignEnd(false)
	r.actions.SetWrap(true)
	r.actions.SetExitActions("settings.remote.tabs", "settings.remote.rows")
	onPage(r.tabs, r.table, r.scroll, r.actions)
	s.initPairing()
}

func (r *remoteCatalog) setTab(id string, narrow bool) {
	label := "Paired devices"
	if narrow {
		label = "Devices"
	}
	r.tabs.SetItems([]ui.TabItem{{ID: "access", Label: "Access"}, {ID: "devices", Label: label}, {ID: "https", Label: "HTTPS"}}, id)
}

func (s *WorkspaceSettingsSurface) remoteAdmin() bool {
	return s.model != nil && s.model.selected == catNetworkRemoteAccess && s.model.Scope() == setting.ScopeApplication && s.model.remoteAccess.localHost && s.model.remoteAccess.admin != nil
}

func (s *WorkspaceSettingsSurface) remoteTab() string {
	if !s.remoteAdmin() {
		return ""
	}
	return s.remote.tabs.ActiveID()
}

func (s *WorkspaceSettingsSurface) remoteList() bool {
	tab := s.remoteTab()
	return (tab == "devices" || tab == "https") && s.remote.detail == "" && s.remote.files == nil
}

func (s *WorkspaceSettingsSurface) remoteDetail() bool {
	return s.remoteAdmin() && (s.remote.detail != "" || s.remote.files != nil)
}

func (s *WorkspaceSettingsSurface) switchRemoteTab(id string, enter bool) ui.EventResult {
	r := &s.remote
	if id != "devices" && id != "https" && id != "access" {
		return ui.EventResult{Handled: true}
	}
	r.detail = ""
	r.files = nil
	r.table.Marks().Clear()
	r.search.SetValue("")
	r.table.ResetResults()
	r.setTab(id, s.phone())
	var cmd tea.Cmd
	if id == "https" && !s.model.remoteAccess.scanned {
		cmd = s.model.scanCertificates()
	}
	s.refreshForm()
	if enter {
		s.FocusForm()
	} else {
		s.focusID(r.tabs.ID())
	}
	return remoteChanged(cmd)
}

func remoteChanged(cmd tea.Cmd) ui.EventResult {
	return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
}

func remoteDate(t time.Time) string {
	if t.IsZero() {
		return "Never"
	}
	return t.Local().Format("2006-01-02 15:04")
}

func (s *WorkspaceSettingsSurface) certificateProblem(c coreprotocol.RemoteCertificate) string {
	if c.Problem != "" {
		return c.Problem
	}
	if !c.Expires.After(time.Now()) {
		return "Expired. Choose a renewed certificate."
	}
	address := s.model.value(catNetworkRemoteAccess, fieldRemotePublicURL)
	var hosts []string
	if address != "" {
		if u, err := url.Parse(address); err == nil && u.Hostname() != "" {
			hosts = append(hosts, u.Hostname())
		}
	} else {
		view := s.model.remoteAccess.view
		binds, _ := network.ResolveListen(s.model.value(catNetworkRemoteAccess, fieldRemoteListen), view.Interfaces)
		for _, bind := range binds {
			host, _, _ := net.SplitHostPort(bind)
			if net.ParseIP(host).IsUnspecified() {
				host = network.PairingHost(view.Interfaces, network.AddressFamily(host))
			}
			if host != "" {
				hosts = append(hosts, host)
			}
		}
		if len(hosts) == 0 {
			if u, err := url.Parse(view.URL); err == nil && u.Hostname() != "" {
				hosts = append(hosts, u.Hostname())
			}
		}
	}
	var cert x509.Certificate
	for _, name := range c.Names {
		if ip := net.ParseIP(name); ip != nil {
			cert.IPAddresses = append(cert.IPAddresses, ip)
		} else {
			cert.DNSNames = append(cert.DNSNames, name)
		}
	}
	for _, host := range hosts {
		if cert.VerifyHostname(host) != nil {
			return "Does not cover " + host + ". Check the public address on Access."
		}
	}

	return ""
}

func (s *WorkspaceSettingsSurface) refreshRemoteRows() {
	r := &s.remote
	state := &s.model.remoteAccess
	match := textsearch.CompileFilter(r.search.Value())
	var rows []ui.TableRow
	add := func(id string, values ...string) {
		if !match.MatchRow(values...) {
			return
		}
		row := ui.TableRow{ID: id}
		for i, value := range values {
			role := ui.ColorMuted
			if i == 0 {
				role = ui.ColorFg
			}
			row.Cells = append(row.Cells, ui.TableCell{Text: value, Role: role})
		}
		rows = append(rows, row)
	}
	details := ui.ActionBarButton{Label: "Details", Action: "settings.remote.details", Enabled: true, Variant: ui.VariantPrimary}
	refresh := ui.ActionBarButton{Label: "Refresh", Action: "settings.remote.reload", Enabled: !state.busy}
	r.notice = state.notice
	if s.remoteTab() == "https" {
		refresh.Enabled = state.scanning == nil
		r.search.SetPlaceholder("Search certificates or hosts")
		r.notice = state.certificates.Notice
		if state.scanning != nil {
			r.notice = "Reading certificates…"
		}
		current := s.model.value(catNetworkRemoteAccess, fieldRemoteCertificateID)
		r.summary = "Automatic"
		if s.model.value(catNetworkRemoteAccess, fieldRemoteCertificate) != "" {
			r.summary = "PEM files"
		} else if current != "" {
			r.summary = "System certificate · " + current[:min(12, len(current))]
		} else if s.model.value(catNetworkRemoteAccess, fieldRemotePublicURL) != "" {
			r.summary = "Reverse proxy"
		}
		for _, c := range state.certificates.Items {
			status := "Available"
			if p := s.certificateProblem(c); p != "" {
				status, _, _ = strings.Cut(p, ". ")
				if strings.HasPrefix(p, "Does not cover ") {
					status = "Wrong host"
				}
			}
			if c.ID == current {
				r.summary = c.Name + " · " + c.Store
				if status == "Available" {
					status = "Selected"
				}
			}
			add(c.ID, c.Name, c.Expires.Local().Format(time.DateOnly), c.Store, c.Issuer, status, strings.Join(c.Names, ", "), c.Algorithm, c.ID)
			if len(rows) > 0 && rows[len(rows)-1].ID == c.ID && status != "Available" {
				role := ui.ColorWarning
				if status == "Selected" {
					role = ui.ColorAccent
				}
				rows[len(rows)-1].Cells[4].Role = role
			}
		}
		details.Enabled = len(rows) > 0
		r.actions.SetButtons(details, ui.ActionBarButton{Label: "PEM files…", Action: "settings.remote.files", Enabled: !state.busy}, ui.ActionBarButton{Label: "Automatic", Action: "settings.remote.automatic", Enabled: !state.busy && (current != "" || s.model.value(catNetworkRemoteAccess, fieldRemoteCertificate) != "")}, refresh)
	} else {
		r.summary = ""
		r.search.SetPlaceholder("Search paired devices")
		if state.loaded {
			for _, d := range state.view.Devices {
				if d.RevokedAt.IsZero() {
					add(d.ID, d.Name, remoteDate(d.LastSeen), remoteDate(d.CreatedAt), remoteconn.DisplayFingerprint(d.Fingerprint))
				}
			}
		}
		details.Enabled = len(rows) > 0
		r.actions.SetButtons(details, refresh, ui.ActionBarButton{Label: "Remove…", Action: "settings.remote.remove", Enabled: len(rows) > 0 && !state.busy, Variant: ui.VariantDanger})
	}
	r.table.SetRows(rows)
}

func accessFields(form *ui.FormModel) []*ui.FieldState {
	return slices.DeleteFunc(slices.Clone(form.Fields()), func(f *ui.FieldState) bool {
		return f.ID == fieldRemoteCertificateID || f.ID == fieldRemoteCertificate || f.ID == fieldRemoteKey
	})
}

func (s *WorkspaceSettingsSurface) remoteContent(form *ui.FormModel) *ui.FormModel {
	r := &s.remote
	if s.remoteTab() == "access" {
		return s.accessContent(form)
	}
	r.actions.SetExitActions("settings.remote.tabs", "settings.remote.rows")
	if s.remoteTab() == "" {
		return form.View(accessFields(form)...)
	}
	back := ui.ActionBarButton{Label: "Back to list", Action: "settings.remote.back", Enabled: true}
	if r.files != nil {
		back.Label = "Cancel"
		r.actions.SetButtons(ui.ActionBarButton{Label: "Use files", Action: "settings.remote.use-files", Variant: ui.VariantPrimary, Enabled: r.files.certificate != "" && r.files.key != "" && !s.model.remoteAccess.busy}, back)
		return formModel(certificateFileField(fieldRemoteCertificate, "Certificate file", r.files.certificate), certificateFileField(fieldRemoteKey, "Private key", r.files.key))
	}
	if r.detail != "" {
		var fields []*ui.FieldState
		fact := func(id, label, value string) { fields = append(fields, ui.ReadOnlyFieldState(id, label, value, "")) }
		if s.remoteTab() == "https" {
			for _, c := range s.model.remoteAccess.certificates.Items {
				if c.ID == r.detail {
					fact("name", "Certificate", c.Name)
					fact("names", "Valid for", strings.Join(c.Names, ", "))
					fact("issuer", "Issued by", c.Issuer)
					fact("store", "Store", c.Store)
					fact("expires", "Expires", remoteDate(c.Expires))
					fact("from", "Valid from", remoteDate(c.ValidFrom))
					fact("key", "Key", c.Algorithm)
					fact("digest", "SHA-256", remoteconn.DisplayFingerprint(c.ID))
					if p := s.certificateProblem(c); p != "" {
						fact("problem", "Unavailable", p)
						r.actions.SetButtons(back)
					} else {
						r.actions.SetButtons(ui.ActionBarButton{Label: "Use certificate", Action: "settings.remote.use/" + c.ID, Variant: ui.VariantPrimary, Enabled: !s.model.remoteAccess.busy}, back)
					}
				}
			}
		} else if s.model.remoteAccess.loaded {
			for _, d := range s.model.remoteAccess.view.Devices {
				if d.ID == r.detail && d.RevokedAt.IsZero() {
					fact("device", "Device", d.Name)
					fact("last", "Last seen", remoteDate(d.LastSeen))
					fact("paired", "Paired", remoteDate(d.CreatedAt))
					fact("identity", "Device identity", remoteconn.DisplayFingerprint(d.Fingerprint))
					r.actions.SetButtons(back, ui.ActionBarButton{Label: "Remove device…", Action: remoteRevokePrefix + d.ID, Variant: ui.VariantDanger, Enabled: !s.model.remoteAccess.busy})
				}
			}
		}
		if len(fields) > 0 {
			return formModel(fields...)
		}
		r.detail = ""
	}
	s.refreshRemoteRows()
	return nil
}

func (s *WorkspaceSettingsSurface) layoutRemoteList(ctx ui.LayoutContext, rect ui.Rect) {
	r := &s.remote
	w := rect.W
	y := rect.Y
	end := y + rect.H
	cols := []ui.TableColumn{{ID: "name", Label: "Device"}, {ID: "last", Label: "Last seen"}, {ID: "paired", Label: "Paired"}, {ID: "identity", Label: "Identity"}}
	thresholds := []int{0, 42, 63, 101}
	if s.remoteTab() == "https" {
		cols = []ui.TableColumn{{ID: "name", Label: "Certificate"}, {ID: "expires", Label: "Expires"}, {ID: "store", Label: "Store"}, {ID: "issuer", Label: "Issuer"}, {ID: "status", Label: "Status"}}
		thresholds = []int{0, 30, 46, 66, 85}
		y += 1
	}
	for len(cols) > 1 && w < thresholds[len(cols)-1] {
		cols = cols[:len(cols)-1]
	}
	if !slices.Equal(cols, r.table.Columns()) {
		r.table.SetColumns(cols)
	}
	r.search.Layout(ctx, ui.Rect{X: rect.X, Y: y, W: w, H: 1})
	y++
	if rect.H >= 14 {
		y++
	}
	barH := min(max(1, end-y-2), r.actions.PreferredHeightAtWidth(w))
	end -= barH
	r.actions.SetEnabled("settings.remote.remove", len(r.table.Rows()) > 0 && !s.model.remoteAccess.busy)
	r.actions.Layout(ctx, ui.Rect{X: rect.X, Y: end, W: w, H: barH})
	end -= footerGap
	previewH := min(len(s.remotePreviewLines()), max(0, end-y-3))
	if rect.H < 14 {
		previewH = min(previewH, 2)
	}
	end -= previewH
	r.preview = ui.Rect{X: rect.X, Y: end, W: w, H: previewH}
	tableW, h := w, max(0, end-y)
	scroll := ui.Rect{}
	if r.scroll.NeededForViewport(max(1, h-1)) {
		tableW = max(1, w-2)
		scroll = ui.Rect{X: rect.X + w - 1, Y: y, W: 1, H: h}
	}
	r.table.Layout(ctx, ui.Rect{X: rect.X, Y: y, W: tableW, H: h})
	r.scroll.Layout(ctx, scroll)
}

func (s *WorkspaceSettingsSurface) paintRemoteList(buf *surface.CellBuffer, ox, oy int) {
	r := &s.remote
	box := r.table.Bounds()
	bg := s.tokens.Color(pageSurface)
	write := func(y int, line string, role ui.SemanticColor) {
		buf.WriteString(ox+box.X, oy+y, rendering.TruncateVisual(line, r.preview.W, "…"), s.tokens.Color(role), bg, 0)
	}
	certs := s.remoteTab() == "https"
	if certs {
		write(r.search.Bounds().Y-1, "HTTPS: "+r.summary, ui.ColorAccent)
	}
	if _, ok := r.table.Selected(); !ok {
		title, body := "No paired devices", "Open Access to pair a device."
		if certs {
			title, body = "No system certificates", "Use Automatic or choose PEM files."
		}
		if r.search.Value() != "" {
			title, body = "No matches", "Clear the search or try another name."
		}
		if r.notice != "" {
			title, body = r.notice, ""
		}
		for i, line := range rendering.WordWrap(title+"\n"+body, box.W) {
			if i >= box.H-1 {
				break
			}
			write(box.Y+i+1, line, ui.ColorMuted)
		}
		return
	}
	for i, line := range s.remotePreviewLines() {
		if i >= r.preview.H {
			break
		}
		write(r.preview.Y+i, line, ui.ColorMuted)
	}
}

func (s *WorkspaceSettingsSurface) remotePreviewLines() []string {
	r := &s.remote
	row, ok := r.table.Selected()
	if !ok {
		return nil
	}
	var lines []string
	if r.notice != "" {
		lines = append(lines, r.notice)
	}
	cells := row.Cells
	switch {
	case s.remoteTab() == "https":
		lines = append(lines, cells[4].Text+" · "+cells[5].Text, cells[3].Text+" · "+cells[6].Text+" · "+cells[2].Text)
	case len(r.table.Columns()) < 3:
		lines = append(lines, "Last seen  "+cells[1].Text, "Paired     "+cells[2].Text)
	case len(r.table.Columns()) < 4:
		lines = append(lines, "Device identity  "+cells[3].Text)
	}
	return lines
}

func (s *WorkspaceSettingsSurface) remoteCatalogAction(action ui.Action) ui.EventResult {
	r := &s.remote
	m := s.model
	if !s.remoteAdmin() {
		return remoteChanged(nil)
	}
	id := string(action.ID)
	selected, _ := r.table.Selected()
	row, ok := action.Payload.(ui.TableRow)
	if !ok {
		row = selected
	}
	switch {
	case id == "settings.remote.rows":
		if s.remoteDetail() {
			s.form.FocusLast()
			s.FocusForm()
		} else {
			s.focusID(r.table.ID())
		}
		return remoteChanged(nil)
	case id == "settings.remote.tabs":
		s.focusID(r.tabs.ID())
		return remoteChanged(nil)
	case id == "settings.remote.reload":
		if s.remoteTab() == "devices" {
			return s.handleRemoteAccessAction(ui.Action{ID: "settings.remote.refresh"})
		}
		cmd := m.scanCertificates()
		s.refreshForm()
		return remoteChanged(cmd)
	case id == "settings.remote.remove" && s.remoteList() && s.remoteTab() == "devices" && !m.remoteAccess.busy:
		rows := r.table.MarkedRows()
		if len(rows) == 0 && selected.ID != "" {
			rows = []ui.TableRow{selected}
		}
		return s.reviewDeviceRows(rows)
	case id == "settings.remote.back":
		if s.pairingPage() {
			return s.leavePairing(remoteChanged(nil))
		}
		r.detail = ""
		r.files = nil
	case id == "settings.remote.details" && s.remoteList() && row.ID != "":
		r.detail = row.ID
	case s.remoteTab() == "https" && !m.remoteAccess.busy:
		switch {
		case id == "settings.remote.files":
			r.files = &certificateFiles{certificate: m.value(catNetworkRemoteAccess, fieldRemoteCertificate), key: m.value(catNetworkRemoteAccess, fieldRemoteKey)}
		case id == "settings.remote.use-files" && r.files != nil && r.files.certificate != "" && r.files.key != "":
			s.useCertificate("", r.files.certificate, r.files.key)
			r.files = nil
		case id == "settings.remote.automatic":
			s.useCertificate("", "", "")
		case r.detail != "" && id == "settings.remote.use/"+r.detail:
			for _, c := range m.remoteAccess.certificates.Items {
				if c.ID == r.detail && s.certificateProblem(c) == "" {
					s.useCertificate(c.ID, "", "")
					r.detail = ""
					break
				}
			}
		}
	}
	s.refreshForm()
	if s.remoteList() {
		s.focusID(r.table.ID())
	} else {
		s.form.FocusFirst()
		s.FocusForm()
	}
	return remoteChanged(nil)
}
