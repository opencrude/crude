package viewmodel

import (
	"encoding/json"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/window"
	"crude/types/control"
)

// Notebook commands target an exact tab and shared document even when the
// agent chat has focus. No command falls back to the currently selected tab.
func (m *App) handleNotebookControl(msg shellport.ControlRequestMsg) (tea.Cmd, bool) {
	r := msg.Envelope.Request
	fail := func(code control.FaultCode, text string) (tea.Cmd, bool) {
		return m.failShellControl(msg, code, text), true
	}
	if m.Win == nil || m.panes.layout == nil || r.Target.ExecutionID != "" {
		return fail(control.Unavailable, "Use the notebook in its original workspace shell.")
	}
	result := control.Result{State: control.Applied}
	if r.CommandID == "notebook.list" {
		if err := decodeShellInput(r.Input, &struct{}{}); err != nil {
			return fail(control.Invalid, err.Error())
		}
		var tabs []map[string]any
		for i := 0; i < m.Win.TabCount(); i++ {
			tab, _ := m.Win.TabAt(i)
			v := m.panes.layout.views[tab.ID]
			ed := m.editorForTab(tab.ID)
			if v == nil || v.notebook == nil || ed == nil || !ed.IsOpen() {
				continue
			}
			tabs = append(tabs, map[string]any{"tab_id": tab.ID, "id": ed.DocumentState().DocumentID, "path": ed.FilePath(), "source_view": v.notebookSource})
		}
		result.Output, _ = json.Marshal(map[string]any{"notebooks": tabs})
		return m.replyShellControl(msg, result), true
	}
	var in struct {
		Tab      window.TabID `json:"tab_id"`
		Token    string       `json:"view_token"`
		Cell     string       `json:"cell"`
		Answer   *string      `json:"answer"`
		Revision *uint64      `json:"document_revision"`
	}
	if err := decodeShellInput(r.Input, &in); err != nil {
		return fail(control.Invalid, err.Error())
	}
	v, ed := m.panes.layout.views[in.Tab], m.editorForTab(in.Tab)
	if v == nil || v.notebook == nil || v.notebookSource || ed == nil || !ed.IsOpen() || m.Win.IndexOf(in.Tab) < 0 {
		return fail(control.Stale, "Open the notebook in cell view and list the tabs again.")
	}
	state := ed.DocumentState()
	nb := v.notebook
	if state.DocumentID != r.Target.ResourceID || state.DocumentID == "" || v.notebookRevision != ed.Revision() || nb.Path() != ed.FilePath() {
		return fail(control.Stale, "The notebook changed. Inspect it again.")
	}
	status := nb.RunStatus(ed.ActionToken())
	if r.CommandID == "notebook.status" {
		result.Output, _ = json.Marshal(map[string]any{"document_revision": state.Revision, "pending_edits": state.PendingEdits, "conflict": state.Conflict != nil, "view": status})
		return m.replyShellControl(msg, result), true
	}
	if in.Token != status.Token || in.Revision == nil || *in.Revision != state.Revision {
		return fail(control.Stale, "The notebook or kernel changed. Read notebook.status again.")
	}
	if r.CommandID != "notebook.select" && !m.ws.AnalysisSettings().Trusted() {
		return fail(control.Denied, "Trust the folder before using a kernel.")
	}
	if r.CommandID == "notebook.run" && (ed.ReadOnly() || state.PendingEdits != 0 || state.InFlight || state.UndoPending || state.HistoryQueued || state.Conflict != nil) {
		return fail(control.Stale, "Wait for the shared document to accept the edits first.")
	}
	if err := nb.Control(r.CommandID, in.Cell, in.Answer); err != nil {
		return fail(control.Invalid, err.Error())
	}
	if r.CommandID != "notebook.select" {
		result.State = control.Admitted
	}
	result.ResourceIDs = []string{state.DocumentID}
	result.Output, _ = json.Marshal(map[string]any{"tab_id": in.Tab, "cell": in.Cell, "document_revision": state.Revision})
	m.markNotebookChanged(nb)
	return m.replyShellControl(msg, result), true
}
