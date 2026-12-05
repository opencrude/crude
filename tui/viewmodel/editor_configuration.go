package viewmodel

import (
	tea "charm.land/bubbletea/v2"
	"context"
	"crude/core/shellport"
	"crude/text/indentation"
	"crude/tui/editor"
	"crude/types/usertext"
	"time"
)

type editorConfigRequest struct {
	owner    shellport.Workspace
	id, path string
	epoch    uint64
	cancel   context.CancelFunc
	loading  bool
	invalid  bool
	err      error
}
type editorConfigResult struct {
	editor  *editor.Editor
	request *editorConfigRequest
	path    string
	choices indentation.Choices
	err     error
}

func (m *App) editorConfigurationCommand(ed *editor.Editor) tea.Cmd {
	port, ok := m.ws.(shellport.EditorConfiguration)
	if !ok || ed == nil || !ed.IsOpen() || ed.ReadOnly() {
		return nil
	}
	ed = ed.Primary()
	id, path := ed.DocumentState().DocumentID, ed.FilePath()
	if id == "" {
		return nil
	}
	old := m.editor.configRequests[ed]
	epoch := m.workspaces.switchGen.Load()
	if old != nil {
		if old.owner != m.ws || old.id != id || old.path != path || old.epoch != epoch {
			old.invalid = true
			old.cancel()
		}
		if !old.invalid || old.loading {
			return nil
		}
		delete(m.editor.configRequests, ed)
	}
	running := 0
	for _, r := range m.editor.configRequests {
		if r.loading {
			running++
		}
	}
	if running >= 4 {
		return nil
	}

	if old != nil && old.path != path {
		_ = ed.SetProjectIndentation(indentation.Choices{})
	}
	ctx, cancel := context.WithCancel(context.Background())
	request := &editorConfigRequest{owner: m.ws, id: id, path: path, epoch: epoch, cancel: cancel, loading: true}
	if m.editor.configRequests == nil {
		m.editor.configRequests = make(map[*editor.Editor]*editorConfigRequest)
	}
	m.editor.configRequests[ed] = request
	run := m.clientIOCommand(ctx, func(parent context.Context) tea.Msg {
		defer cancel()
		ctx, stop := context.WithTimeout(parent, 10*time.Second)
		defer stop()
		path, choices, err := port.ReadEditorConfig(ctx, id)
		return editorConfigResult{ed, request, path, choices, err}
	})
	// Cancellation before command admission still retires this read's slot.
	return func() tea.Msg {
		if result := run(); result != nil {
			return result
		}
		return editorConfigResult{editor: ed, request: request, err: context.Canceled}
	}
}
func (m *App) applyEditorConfiguration(msg editorConfigResult) {
	ed, r := msg.editor, msg.request
	if r == nil || m.editor.configRequests[ed] != r {
		return
	}
	r.loading = false
	if r.invalid || r.owner != m.ws || r.epoch != m.workspaces.switchGen.Load() || !ed.IsOpen() || r.path != ed.FilePath() || r.id != ed.DocumentState().DocumentID {
		delete(m.editor.configRequests, ed)
		return
	}
	r.err = msg.err
	if msg.err != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("Could not read the EditorConfig file", usertext.Reason(msg.err), "Fix the file, then reload it from the indentation menu"), usertext.Detail(msg.err))
		return
	}
	if msg.path != r.path {
		return
	}
	if err := ed.SetProjectIndentation(msg.choices); err != nil {
		r.err = err
		m.Feedback.NotifyFailure("Could not apply the project indentation", err)
	}
	m.invalidatePreparedEditor(ed)
}
func (m *App) invalidateEditorConfiguration() {
	m.editor.configGeneration++
	for _, r := range m.editor.configRequests {
		r.invalid = true
		r.cancel()
	}
}
func (m *App) cancelEditorConfiguration() {
	m.invalidateEditorConfiguration()
	clear(m.editor.configRequests)
}

// A newly mounted document already has its project policy before its first key.
// A newer watcher event or an existing live policy wins over this prepared read.
func (m *App) installPreparedEditorConfiguration(ed *editor.Editor, file paneFilePrepared, generation uint64) {
	if !file.configRead || generation != m.editor.configGeneration || ed.FilePath() != file.configPath {
		return
	}
	ed = ed.Primary()
	if m.editor.configRequests[ed] != nil {
		return
	}
	request := &editorConfigRequest{owner: m.ws, id: ed.DocumentState().DocumentID, path: ed.FilePath(), epoch: m.workspaces.switchGen.Load(), cancel: func() {}}
	if m.editor.configRequests == nil {
		m.editor.configRequests = make(map[*editor.Editor]*editorConfigRequest)
	}
	m.editor.configRequests[ed] = request
	m.applyEditorConfiguration(editorConfigResult{editor: ed, request: request, path: file.configPath, choices: file.config, err: file.configErr})
}
