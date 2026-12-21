package viewmodel

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/screens/updatework"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace/projectstore"
)

// A restart to update never waits in silence. When work blocks it, this
// window lists that work with Inspect for each item, Force Update Now and
// Cancel Update. The core owns the wait and the force; the window owns its
// own unsaved files, which a restart never discards.

const updateWorkOverlay ui.OverlayID = "update-work"

// updateReviewAction opens the list again from the footer or the popover.
const updateReviewAction = "update.review"

// thisWindowGroup heads the window's own items.
const thisWindowGroup = "This window"

// updateWorkOwner is the open dialog and what each row opens.
type updateWorkOwner struct {
	screen     *updatework.Screen
	generation uint64
	blockers   map[string]coreprotocol.UpdateBlocker
}

// updateWorkTickMsg checks this window's own items again while the person
// wants a restart that this window still holds.
type updateWorkTickMsg struct{ owner *updateWorkOwner }

// updateRestartState is this window's part of a restart the person asked
// for here, or opened from the footer.
type updateRestartState struct {
	// wanted: the person asked for the restart and did not cancel it.
	wanted bool
	// requested: the core has the request; before that, this window's own
	// items hold it.
	requested bool
	// forced: the person chose Force Update Now.
	forced bool
	// hidden: the person left the list with Inspect; the footer opens it.
	hidden bool
	owner  *updateWorkOwner
}

// startUpdateRestart is Restart to update from the popover, the footer and
// the palette. A restart that already waits shows its list instead.
func (m *App) startUpdateRestart() tea.Cmd {
	status, ok := m.updateStatus()
	if !ok || status.State == coreprotocol.UpdateDevelopment {
		return nil
	}
	if status.Restart == coreprotocol.UpdateRestartWaiting {
		return m.showUpdateWork()
	}
	r := &m.updateUI.restart
	r.wanted, r.requested, r.forced, r.hidden = true, false, false, false
	if len(m.updateWindowRows()) > 0 {
		m.openUpdateWork(status)
		return m.updateWorkTick()
	}
	r.requested = true
	return m.sendUpdateAction(coreprotocol.UpdateRestartMethod)
}

// showUpdateWork opens the list of a restart that waits.
func (m *App) showUpdateWork() tea.Cmd {
	status, ok := m.updateStatus()
	if !ok || status.Restart != coreprotocol.UpdateRestartWaiting {
		return nil
	}
	r := &m.updateUI.restart
	r.wanted, r.requested, r.hidden = true, true, false
	r.forced = r.forced || status.Forced
	m.openUpdateWork(status)
	return m.updateWorkTick()
}

func (m *App) updateWorkTick() tea.Cmd {
	owner := m.updateUI.restart.owner
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return updateWorkTickMsg{owner: owner} })
}

// applyUpdateWorkTick sends a held restart when this window's own items
// end, and refreshes the open list.
func (m *App) applyUpdateWorkTick(msg updateWorkTickMsg) tea.Cmd {
	r := &m.updateUI.restart
	if msg.owner == nil || msg.owner != r.owner || !r.wanted {
		return nil
	}
	status, _ := m.updateStatus()
	if !r.requested && len(m.updateWindowRows()) == 0 {
		r.requested = true
		method := coreprotocol.UpdateRestartMethod
		if r.forced {
			method = coreprotocol.UpdateRestartForceMethod
		}
		m.refreshUpdateWork(status)
		return tea.Batch(m.sendUpdateAction(method), m.updateWorkTick())
	}
	m.refreshUpdateWork(status)
	return m.updateWorkTick()
}

// syncUpdateWork follows the core's restart: it opens the list when work
// blocks a restart this window asked for, keeps it current, and closes it
// when the restart proceeds or ends.
func (m *App) syncUpdateWork(status coreprotocol.UpdateStatus) {
	r := &m.updateUI.restart
	switch {
	case !r.wanted:
		m.closeUpdateWork()
	case status.Restart == coreprotocol.UpdateRestartNow:
		// The window closes now; its own dialog must not hold it.
		r.wanted = false
		m.closeUpdateWork()
	case status.Restart == coreprotocol.UpdateRestartWaiting:
		if r.owner == nil && !r.hidden && (len(status.Blockers) > 0 || status.Waiting != "") {
			m.openUpdateWork(status)
		}
		m.refreshUpdateWork(status)
	case r.requested:
		// The restart ended without a restart: cancelled elsewhere, or a
		// window did not close. The core's note says why.
		r.wanted = false
		m.closeUpdateWork()
		if status.Message != "" && m.Feedback != nil {
			m.Feedback.NotifyInfo(status.Message)
		}
	}
}

func (m *App) openUpdateWork(status coreprotocol.UpdateStatus) {
	if m.overlayHost == nil || m.width <= 0 || m.height <= 0 {
		return
	}
	if r := &m.updateUI.restart; r.owner != nil && m.overlayHost.IsOpen(updateWorkOverlay) {
		return
	}
	screen := updatework.New(m.Theme, updatework.State{Version: status.Latest, Checking: true})
	owner := &updateWorkOwner{screen: screen, generation: m.workspaces.switchGen.Load()}
	m.updateUI.restart.owner = owner
	m.refreshUpdateWork(status)
	w := min(88, max(1, m.width-4))
	if m.width < 60 {
		w = max(1, m.width-2)
	}
	rows := len(screen.State().Rows)
	h := min(max(1, m.height-2), max(14, min(26, rows+13)))
	frame := ui.NewWindowFrameWidget(m.Theme, "update-work/frame", ui.FrameDialog, "Restart to update", screen, nil, false, w, h)
	frame.Frame().SetIcon(ui.ConfirmPromptWarning.Icon(m.rootHost.Tokens().NerdFont()))
	frame.Frame().SetBorderAccent(ui.ColorWarning)
	host := frame.Host()
	screen.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) }, host.Focused)
	host.Focus(updatework.ActionsID)
	window := wm.NewFloatingWindow(string(updateWorkOverlay), "", frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true),
		wm.WithClosable(false), wm.WithMinSize(min(w, 36), min(h, 12)), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(window, m.width, m.height)
	policy := ui.ModalDialogPolicy()
	policy.Decorated, policy.Movable, policy.Resizable = true, true, true
	m.overlayHost.Open(updateWorkOverlay, window, policy, func() {
		if m.updateUI.restart.owner == owner {
			m.updateUI.restart.owner = nil
		}
	})
	m.forceFrame()
}

func (m *App) closeUpdateWork() {
	if m.updateUI.restart.owner == nil {
		return
	}
	m.updateUI.restart.owner = nil
	if m.overlayHost != nil && m.overlayHost.IsOpen(updateWorkOverlay) {
		m.overlayHost.Close(updateWorkOverlay)
		m.forceFrame()
	}
}

// refreshUpdateWork lists this window's items first, then the core's.
func (m *App) refreshUpdateWork(status coreprotocol.UpdateStatus) {
	r := &m.updateUI.restart
	owner := r.owner
	if owner == nil {
		return
	}
	rows := m.updateWindowRows()
	owner.blockers = make(map[string]coreprotocol.UpdateBlocker, len(status.Blockers))
	// This window's items, then this workspace's work, then the others in
	// the core's order.
	var here, others []updatework.Row
	for _, b := range status.Blockers {
		key := strings.Join([]string{b.Kind, b.Root, b.ID, b.Name}, "\x00")
		owner.blockers[key] = b
		// Headings name the workspace folder, the current one first.
		current := b.Root != "" && m.workspaceRootMatches(b.Root)
		group := "Crude"
		switch {
		case current:
			group = filepath.Base(b.Root) + " (this workspace)"
		case b.Root != "":
			group = filepath.Base(b.Root)
		}
		inspect := false
		switch b.Kind {
		case coreprotocol.UpdateBlockAgent, coreprotocol.UpdateBlockTerminal:
			inspect = b.ID != "" && b.Root != ""
		case coreprotocol.UpdateBlockWorkspace:
			inspect = b.Root != "" && !current
		}
		row := updatework.Row{Key: key, Kind: b.Kind, Group: group, Name: b.Name, Detail: b.Detail, Inspect: inspect}
		if current {
			here = append(here, row)
		} else {
			others = append(others, row)
		}
	}
	rows = append(append(rows, here...), others...)
	state := updatework.State{Version: status.Latest, Rows: rows,
		Checking: r.requested && status.Restart == coreprotocol.UpdateRestartWaiting && len(status.Blockers) == 0 && status.Waiting == ""}
	files := slices.ContainsFunc(rows, func(row updatework.Row) bool { return row.Kind == updatework.KindFile })
	switch {
	case !r.requested && files:
		state.Forcing = r.forced
		state.Note, state.Tone = "Save or close the files in this window first. Crude never discards unsaved text.", ui.ColorWarning
	case !r.requested:
		state.Forcing = r.forced
		state.Note = "This window is finishing its own work. Then Crude continues."
	case r.forced || status.Forced:
		state.Forcing = true
		state.Note, state.Tone = "Stopping the work. Crude restarts in a moment.", ui.ColorWarning
	}
	owner.screen.SetState(state)
	if window := m.overlayHost.Window(updateWorkOverlay); window != nil {
		// A note line or a new row count changes the layout, not only paint.
		if frame, ok := window.Content.(*ui.WindowFrameWidget); ok {
			frame.Host().MarkLayout()
		}
		window.MarkContentDirty()
	}
}

// updateWindowRows lists what holds this window open: unsaved files first,
// then any other operation the window is finishing.
func (m *App) updateWindowRows() []updatework.Row {
	var rows []updatework.Row
	paths := make([]string, 0, len(m.EditorState.Tabs))
	for path, tab := range m.EditorState.Tabs {
		if tab != nil && tab.Editor != nil && tab.Editor.IsOpen() && tab.Editor.Modified() {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range paths {
		ed := m.EditorState.Tabs[path].Editor
		rows = append(rows, updatework.Row{Key: "file:" + path, Kind: updatework.KindFile, Group: thisWindowGroup,
			Name: ed.BaseTitle(), Detail: "Unsaved changes. Save or close the file.", FilePath: ed.FilePath(), Inspect: true})
	}
	if len(rows) == 0 {
		if reason := m.coreRestartBlocked(); reason != "" {
			rows = append(rows, updatework.Row{Key: "window", Kind: updatework.KindThis, Group: thisWindowGroup,
				Name: "This window", Detail: strings.ToUpper(reason[:1]) + reason[1:] + "."})
		}
	}
	return rows
}

// handleUpdateWorkAction runs the person's choice in the dialog.
func (m *App) handleUpdateWorkAction(msg updatework.ActionMsg) tea.Cmd {
	r := &m.updateUI.restart
	owner := r.owner
	if owner == nil || owner.screen != msg.Screen {
		return nil
	}
	switch msg.Action {
	case updatework.ActionCancel:
		requested := r.requested
		r.wanted, r.requested, r.forced, r.hidden = false, false, false, false
		m.closeUpdateWork()
		status, _ := m.updateStatus()
		if m.Feedback != nil && status.Latest != "" {
			m.Feedback.NotifyInfo("Crude keeps this version open. It starts " + status.Latest + " the next time you open Crude.")
		}
		if requested {
			return m.sendUpdateAction(coreprotocol.UpdateRestartCancelMethod)
		}
		return nil
	case updatework.ActionForce:
		r.forced = true
		status, _ := m.updateStatus()
		m.refreshUpdateWork(status)
		if !r.requested {
			return nil // the tick sends it when this window's files are saved
		}
		return m.sendUpdateAction(coreprotocol.UpdateRestartForceMethod)
	case updatework.ActionInspect:
		return m.inspectUpdateWork(owner, msg.Row)
	}
	return nil
}

// inspectUpdateWork opens one item. The restart keeps waiting; the footer
// opens the list again.
func (m *App) inspectUpdateWork(owner *updateWorkOwner, row updatework.Row) tea.Cmd {
	r := &m.updateUI.restart
	r.hidden = true
	m.closeUpdateWork()
	if row.Kind == updatework.KindFile {
		path := strings.TrimPrefix(row.Key, "file:")
		if tab := m.EditorState.Tabs[path]; tab != nil && tab.Editor != nil && tab.Editor.IsOpen() {
			m.activateEditorTab(path)
		}
		return nil
	}
	b, ok := owner.blockers[row.Key]
	if !ok || b.Root == "" {
		return nil
	}
	var target *workspaceResourceTarget
	switch b.Kind {
	case coreprotocol.UpdateBlockAgent:
		target = &workspaceResourceTarget{kind: runningAgents, items: []projectstore.Resource{{ID: b.ID, Name: b.Name, Path: b.Root}}}
	case coreprotocol.UpdateBlockTerminal:
		target = &workspaceResourceTarget{kind: openTerminals, items: []projectstore.Resource{{ID: b.ID, Name: b.Name, Path: b.Root}}}
	}
	return m.requestWorkspaceDestination(b.Root, "", target)
}
