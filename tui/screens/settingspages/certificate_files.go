package settingspages

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace/pathbrowse"
)

const pickCertificatePrefix = "settings.certificate.pick/"

// CertificateFileMsg binds one single-file choice to its original settings draft.
type CertificateFileMsg struct {
	Target      *Model
	Title, Path string
	category    int
	field       string
	generation  uint64
	draft       *certificateFiles
}

// String keeps the path and settings draft out of logs.
func (CertificateFileMsg) String() string { return "[certificate file choice]" }

// GoString applies the same redaction to Go-syntax formatting.
func (v CertificateFileMsg) GoString() string { return v.String() }

type certificateFiles struct{ certificate, key string }

func certificateFileField(id, label, path string) *ui.FieldState {
	v := ui.StringValue(path)
	f := &ui.FieldState{ID: id, Label: label, Type: ui.FieldNav, Target: pickCertificatePrefix + id, Value: v, Initial: v}
	describeFile(f)
	return f
}

func describeFile(f *ui.FieldState) {
	path := f.Value.String()
	_, name := pathbrowse.SplitHostPath(path)
	f.Columns = []string{mapDefault(name, "Choose file…")}
	f.Description = mapDefault(path, "Choose a PEM file on this computer.")
}

func (s *WorkspaceSettingsSurface) certificateFileChoice(id string) ui.EventResult {
	m := s.model
	msg := CertificateFileMsg{Target: m, category: m.selected, field: id, generation: m.remoteAccess.generation}
	if m.selected == catNetworkRemoteAccess {
		msg.draft = s.remote.files
	}
	if !s.AcceptsCertificateFile(msg) {
		return ui.EventResult{Handled: true}
	}
	f := m.fieldAt(m.selected, id)
	msg.Title = "Choose " + strings.ToLower(f.Label)
	msg.Path = f.Value.String()
	if msg.draft != nil {
		msg.Path = msg.draft.certificate
		if id == fieldRemoteKey {
			msg.Path = mapDefault(msg.draft.key, msg.Path)
		}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

// AcceptsCertificateFile prevents picker results crossing page, scope or owner changes.
func (s *WorkspaceSettingsSurface) AcceptsCertificateFile(msg CertificateFileMsg) bool {
	m := s.model
	if m == nil || m != msg.Target || m.selected != msg.category || m.Scope() != setting.ScopeApplication || m.locked() || m.remoteAccess.generation != msg.generation {
		return false
	}
	f := m.fieldAt(msg.category, msg.field)
	if f == nil || f.ReadOnly || f.Target != pickCertificatePrefix+msg.field {
		return false
	}
	switch msg.category {
	case catNetworkRemoteAccess:
		return m.remoteAccess.localHost && s.remoteTab() == "https" && msg.draft != nil && msg.draft == s.remote.files
	case catNetworkCertificates:
		return msg.field == fieldNetworkCAFile || msg.field == fieldNetworkClientCertificateFile || msg.field == fieldNetworkClientKeyFile
	}
	return false
}

// ApplyCertificateFile never opens or attaches the selected file. The HTTPS
// pair remains a private draft until both files are chosen and applied together.
func (s *WorkspaceSettingsSurface) ApplyCertificateFile(msg CertificateFileMsg, path string) {
	if !s.AcceptsCertificateFile(msg) || path == "" {
		return
	}
	if msg.draft != nil {
		if msg.field == fieldRemoteCertificate {
			msg.draft.certificate = path
		} else {
			msg.draft.key = path
		}
	} else {
		form := s.model.categories[msg.category].Form
		form.SetValue(msg.field, ui.StringValue(path))
		describeFile(form.Field(msg.field))
	}
	s.refreshForm()
	s.FocusField(msg.field)
}

func (s *WorkspaceSettingsSurface) useCertificate(id, cert, key string) {
	m := s.model
	if !s.remoteAdmin() || m.locked() || m.remoteAccess.busy {
		return
	}
	// Publish one edit; no save may observe a key without its certificate.
	for field, value := range map[string]string{fieldRemoteCertificateID: id, fieldRemoteCertificate: cert, fieldRemoteKey: key} {
		f := m.fieldAt(catNetworkRemoteAccess, field)
		f.Value = ui.StringValue(value)
		f.Dirty = !f.Value.Equal(f.Initial)
		f.Validate()
	}
	m.changed(false)
}

// Keep removal reachable without editing a path or resetting unrelated trust.
func (s *WorkspaceSettingsSurface) certificatePage(form *ui.FormModel) *ui.FormModel {
	if s.model.Scope() != setting.ScopeApplication {
		return form
	}
	var fields []*ui.FieldState
	for _, field := range form.Fields() {
		fields = append(fields, field)
		switch field.ID {
		case fieldNetworkCAFile:
			if !field.Value.IsEmpty() {
				fields = append(fields, ui.ActionFieldState("clear-ca", "Clear custom CA", "settings.certificate.clear-ca", "Keep only system trust."))
			}
		case fieldNetworkClientCertificateHost:
			if !form.Field(fieldNetworkClientCertificateFile).Value.IsEmpty() || !form.Field(fieldNetworkClientKeyFile).Value.IsEmpty() {
				fields = append(fields, ui.ActionFieldState("clear-client", "Clear client identity", "settings.certificate.clear-client", "Stop sending this certificate. Keep the files."))
			}
		}
	}
	return form.View(fields...)
}

func (s *WorkspaceSettingsSurface) clearCertificateFiles(client bool) ui.EventResult {
	m := s.model
	if m == nil || m.selected != catNetworkCertificates || m.Scope() != setting.ScopeApplication || m.locked() {
		return ui.EventResult{Handled: true}
	}
	ids := []string{fieldNetworkCAFile}
	if client {
		ids = []string{fieldNetworkClientCertificateFile, fieldNetworkClientKeyFile, fieldNetworkClientCertificateHost}
	}
	for _, id := range ids {
		f := m.fieldAt(m.selected, id)
		f.Value = ui.StringValue("")
		f.Dirty = !f.Value.Equal(f.Initial)
		if f.Type == ui.FieldNav {
			describeFile(f)
		}
		f.Validate()
	}
	m.changed(false)
	s.refreshForm()
	s.FocusField(ids[0])
	return remoteChanged(nil)
}
