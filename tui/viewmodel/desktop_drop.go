package viewmodel

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/dropgrid"
	"crude/tui/input"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/pathbrowse"
	"crude/workspace/promptrefs"
)

const desktopDropOverlay ui.OverlayID = "desktop-drop"

func (m *App) desktopCommand(cmd tea.Cmd) tea.Cmd {
	if m.viewer.dropReply == "" {
		return cmd
	}
	reply := m.viewer.dropReply
	m.viewer.dropReply = ""
	return tea.Batch(tea.Raw(reply), cmd)
}

type dropAction string

const (
	dropPaste      dropAction = "Paste text"
	dropOpen       dropAction = "Open"
	dropAttach     dropAction = "Attach"
	dropCopy       dropAction = "Copy"
	dropUpload     dropAction = "Upload"
	dropOpenRemote dropAction = "Upload and open"
	dropNext       dropAction = "Next"
	dropPlace      dropAction = "Place…"
	dropCancel     dropAction = "Cancel"
	dropStop       dropAction = "Stop"
)

// A desktop gesture has exactly one destination, even across a reconnect,
// a focus change or a new question from the same agent. Only Update owns it.
// A worker sees a request snapshot and publishes byte counters atomically.
type desktopDrop struct {
	generation  uint64
	group       window.GroupID
	tab         window.TabID
	target      composerTarget
	epoch       uint64
	store       promptrefs.SessionStore
	paths       []string
	directory   string
	operation   dropAction
	preferred   dropAction
	placing     bool
	probing     bool
	probeBy     time.Time
	hint        dropAction
	hintPane    paneMenuOwner
	hintLabel   string
	imported    []string
	pageSize    int
	paste       func() tea.Cmd
	remote      bool
	transfer    *terminalDrop
	actions     []dropAction
	rows        []string
	page        int
	index       int
	pending     input.PasteAttachmentEvent
	ctx         context.Context
	cancel      context.CancelFunc
	sent, total atomic.Int64
	phase       string
	painted     string
	failed      []string
}

func (m *App) newDesktopDrop() *desktopDrop {
	d := &desktopDrop{generation: m.workspaces.switchGen.Load(), group: m.Win.ActiveGroup(), target: m.focusedDraft(), remote: !m.localFileHost(), directory: m.ws.RootPath()}
	if tab := m.Win.ActiveTab(); tab != nil {
		d.tab = tab.ID
	}
	if m.composerCurrent(d.target) {
		d.store = d.target.store()
		d.epoch = d.target.model.DraftEpoch()
	}
	return d
}

func (d *desktopDrop) current(m *App) bool {
	if m.viewer.drop != d || d.generation != m.workspaces.switchGen.Load() || m.Win.ActiveGroup() != d.group || m.asyncIOStopped.Load() {
		return false
	}
	var tabID window.TabID
	if tab := m.Win.ActiveTab(); tab != nil {
		tabID = tab.ID
	}
	if tabID != d.tab {
		return false
	}
	if d.store == nil {
		return true
	}
	return m.composerCurrent(d.target) && d.target.store() == d.store && d.target.model.DraftEpoch() == d.epoch
}

// Path-only terminals (Windows Terminal, Finder and Linux terminal pastes)
// do not identify a drop. Never stat, read or upload before the user chooses.
// A browser's or SSH user's path is not a path on the shell machine.
func (m *App) offerDesktopPaths(msg tea.PasteMsg) bool {
	if m.viewer.hosted != nil || m.viewer.ssh || m.viewer.drop != nil || m.Win == nil || m.overlayHost == nil || len(msg.Content) == 0 || len(msg.Content) > maxDropList || m.terminalOwnsKeys() {
		return false
	}
	if (m.focusedPopup() != nil || m.sessionDeckCapturesInput()) && m.focusedDraft().prompt == nil {
		return false
	}
	focus := m.focusTarget()
	if focus == FocusInput && (m.activeSettingsPage() != nil || m.activeLargeView() != nil) {
		return false
	}
	if focus != FocusEditor && focus != FocusInput && focus != FocusNone && focus != FocusTabBar && focus != FocusLauncher && focus != FocusTree && m.focusedDraft().prompt == nil {
		return false
	}
	paths := desktopPaths(msg.Content, runtime.GOOS == "windows")
	if len(paths) == 0 {
		return false
	}
	// A bare slash command, including an unknown one, is not a drop.
	if len(paths) == 1 && strings.HasPrefix(msg.Content, "/") && !strings.Contains(msg.Content[1:], "/") && filepath.Ext(msg.Content) == "" {
		return false
	}
	d := m.newDesktopDrop()
	d.paths = paths
	if focus == FocusTree && m.Tree != nil && m.Tree.Model != nil {
		if node := m.Tree.Model.SelectedNode(); node != nil {
			d.directory = desktopDirectory(node.Path, node.IsDir)
		}
	}
	if d.remote && !d.canImport(m) && d.store == nil {
		return false
	}
	ed := m.EditorState.Editor
	d.paste = func() tea.Cmd {
		if m.focusTarget() != focus || focus == FocusEditor && m.EditorState.Editor != ed || d.target.prompt != nil && m.focusedDraft().model != d.target.model {
			return nil
		}
		_, cmd := m.dispatchPasteMsg(msg)
		return cmd
	}
	m.viewer.drop = d
	if m.viewer.measureDropGrid && d.target.prompt == nil {
		d.probing = true
		d.probeBy = time.Now().Add(300 * time.Millisecond)
		w, h := m.width, m.height
		m.runDetachedAsyncCmd(func() tea.Msg {
			x, y, ok := dropgrid.Point(w, h)
			return desktopPointMsg{drop: d, x: x, y: y, ok: ok}
		})
		return true
	}
	m.reviewDesktopDrop(d)
	return true
}

type desktopPointMsg struct {
	drop *desktopDrop
	x, y int
	ok   bool
}

// A sampled cell is a hint, not proof that this was a drag. Retain the
// original paste owner and show every possible action before doing I/O.
func (m *App) applyDesktopPoint(msg desktopPointMsg) {
	d := msg.drop
	if !d.probing || !d.current(m) {
		return
	}
	d.probing = false
	if msg.ok && time.Now().Before(d.probeBy) {
		dest := m.desktopDestinationAt(msg.x, msg.y)
		if dest.dir != "" && d.canImport(m) {
			d.directory = dest.dir
		}
		d.hint = dest.action
		if dest.group != 0 && dest.group != d.group {
			var tabID window.TabID
			d.hintLabel = "Empty pane"
			if tab := m.Win.GroupActiveTab(dest.group); tab != nil {
				tabID = tab.ID
				d.hintLabel = tab.DisplayTitle
				if d.hintLabel == "" {
					d.hintLabel = tab.Title
				}
			}
			d.hintPane = m.paneOwner(tabID, dest.group)
		}
	}
	m.reviewDesktopDrop(d)
}

// With a path-only terminal the person can point at the destination instead
// of relying on the focused pane. The selecting click is never forwarded.
func (m *App) placeDesktopDrop(msg tea.Msg) bool {
	d := m.viewer.drop
	if d == nil {
		return false
	}
	if d.probing {
		switch msg.(type) {
		case tea.BlurMsg, tea.WindowSizeMsg, tea.MouseClickMsg, tea.KeyPressMsg, tea.PasteMsg:
			m.applyDesktopPoint(desktopPointMsg{drop: d})
		}
	}
	if !d.placing {
		return false
	}
	if !d.current(m) {
		m.cancelDesktopDrop()
		return false
	}
	switch e := msg.(type) {
	case tea.KeyPressMsg, tea.BlurMsg:
		m.cancelDesktopDrop()
		return true
	case tea.MouseClickMsg:
		if e.Button != tea.MouseLeft {
			m.cancelDesktopDrop()
			return true
		}
		dest := m.desktopDestinationAt(e.X, e.Y)
		next := m.positionedDrop(dest, e.X, e.Y)
		if !next.acceptsDestination(m) {
			m.cancelDesktopDrop()
			m.Feedback.NotifyInfo("Drop on a file pane, a folder or a draft.")
			return true
		}
		next.paths = d.paths
		m.viewer.offerGhost = ui.DragGhost{}
		m.viewer.drop = next
		m.reviewDesktopDrop(next)
		return true
	case tea.MouseMotionMsg:
		dest := m.desktopDestinationAt(e.X, e.Y)
		m.previewDesktopDrop(e.X, e.Y, dest, dest.action != "")
		return true
	case tea.PasteMsg, tea.MouseReleaseMsg, tea.MouseWheelMsg:
		return true
	}
	return false
}

func desktopDirectory(name string, isDir bool) string {
	if isDir {
		return name
	}
	dir, _ := pathbrowse.SplitHostPath(name)
	return dir
}

func (d *desktopDrop) canImport(m *App) bool {
	_, ok := m.ws.(shellport.FileImporter)
	return ok && d.directory != "" && !m.fileOnly() && d.target.prompt == nil
}

func (d *desktopDrop) acceptsDestination(m *App) bool {
	if d == nil {
		return false
	}
	switch d.preferred {
	case dropAttach:
		return d.store != nil
	case dropCopy:
		return d.canImport(m)
	case dropOpen:
		return !d.remote || d.canImport(m)
	}
	return false
}

func (m *App) reviewDesktopDrop(d *desktopDrop) {
	d.rows = nil
	width := min(78, max(36, m.width-4))
	labels := ui.FileLabels{Tokens: m.rootHost.Tokens()}
	if d.hintPane.win != nil {
		d.rows = append(d.rows, rendering.HardWrap("Pane: "+rendering.SanitizeForTerminal(d.hintLabel), width-8)...)
	}
	for i, p := range d.paths {
		prefix := ""
		if len(d.paths) > 1 {
			prefix = fmt.Sprintf("%d. ", i+1)
		}
		if d.transfer != nil && d.transfer.id != "" {
			p = strings.TrimPrefix(p, "/")
		}
		// Keep the name and icon together, even when the source directory
		// wraps. Browser offers have names only, never local directories.
		if pathbrowse.LiteralPath(p) != "" {
			dir, name := pathbrowse.SplitHostPath(p)
			d.rows = append(d.rows, rendering.HardWrap(prefix+labels.File(name), width-8)...)
			d.rows = append(d.rows, rendering.HardWrap("From: "+dir, width-8)...)
		} else {
			d.rows = append(d.rows, rendering.HardWrap(prefix+labels.File(p), width-8)...)
		}
	}
	if d.canImport(m) && d.preferred != dropAttach && (d.preferred != dropOpen || d.remote) {
		dir := d.directory
		if dir == m.ws.RootPath() {
			dir = "Workspace root"
		} else if rel, ok := pathbrowse.Descendant(m.ws.RootPath(), dir); ok {
			dir = "Workspace / " + rel
		}
		verb := "Copy to: "
		if d.remote {
			verb = "Upload to: "
		}
		d.rows = append(d.rows, rendering.HardWrap(verb+rendering.SanitizeForTerminal(dir), width-8)...)
	}
	d.page = 0
	m.showDesktopDrop(d)
	// Files chosen in the device's own chooser attach at once: choosing
	// them was the decision (pickDeviceFiles). The transfer shows as usual.
	if picked := m.viewer.picked; !picked.IsZero() && time.Since(picked) < pickedFilesWindow && d.remote && d.preferred == dropAttach {
		m.viewer.picked = time.Time{}
		if i := slices.Index(d.actions, dropAttach); i >= 0 {
			m.runDetachedAsyncCmd(m.chooseDesktopDrop(i))
		}
	}
}

// pickedFilesWindow is how long the person may take in the device's file
// chooser for the chosen files to attach without a review.
const pickedFilesWindow = 5 * time.Minute

func (m *App) showDesktopDrop(d *desktopDrop) {
	width := min(78, max(36, m.width-4))
	spec := ui.ConfirmFrameSpec{Width: width, Title: "Desktop files"}
	if d.cancel != nil || len(d.paths) == 0 {
		d.actions = []dropAction{dropStop}
		spec.Title = "File transfer"
		spec.Question = "Reading file names…"
		if len(d.paths) > 0 {
			spec.Question = fmt.Sprintf("%s %d of %d", d.phase, d.index+1, len(d.paths))
			label := ui.FileLabels{Tokens: m.rootHost.Tokens()}.File(filepath.Base(d.paths[d.index]))
			spec.DetailRows = []string{rendering.TruncateMiddleVisual(label, width-8, "…")}
			done, total := d.sent.Load(), d.total.Load()
			if total > 0 {
				spec.DetailRows = append(spec.DetailRows, fmt.Sprintf("%d%% · %s of %s", done*100/total, rendering.FormatBytes(done), rendering.FormatBytes(total)))
			} else if done > 0 {
				spec.DetailRows = append(spec.DetailRows, rendering.FormatBytes(done))
			}
			bar := ui.NewProgressBar("desktop-transfer/progress", nil)
			bar.SetMeasurement(done, total)
			bar.SetFrame(m.SpinFrame)
			spec.Progress = bar
			d.painted = d.progressKey()
		}
	} else {
		spec.Question = "Choose a file action."
		if len(d.paths) > 1 {
			spec.Question = fmt.Sprintf("Use all %d files?", len(d.paths))
		}
		if d.remote {
			spec.Title = "Remote files"
		}
		if d.target.prompt != nil {
			spec.Title = "Files for this answer"
			if d.remote {
				spec.Title = "Upload to remote answer"
			}
		}
		d.actions = nil
		if d.paste != nil {
			d.actions = append(d.actions, dropPaste)
		}
		intent := d.preferred
		if intent == "" {
			intent = d.hint
		}
		if len(d.paths) == 1 {
			switch intent {
			case dropCopy:
				spec.Question = "Copy to this folder?"
				if d.remote {
					spec.Question = "Upload to this folder?"
				}
			case dropAttach:
				spec.Question = "Attach to this draft?"
			case dropOpen:
				spec.Question = "Open in this pane?"
				if d.remote {
					spec.Question = "Upload and open here?"
				}
			}
		}
		if (d.store != nil || d.hintPane.win != nil && d.hint == dropAttach) && (d.preferred == "" || d.preferred == dropAttach) {
			d.actions = append(d.actions, dropAttach)
			if d.preferred == dropAttach && d.remote {
				spec.Question = "Upload to this draft?"
			}
		}
		if d.target.prompt == nil && (d.preferred == "" || d.preferred == dropOpen) {
			if !d.remote {
				d.actions = append(d.actions, dropOpen)
			} else if d.canImport(m) {
				d.actions = append(d.actions, dropOpenRemote)
			}
		}
		if d.canImport(m) && (d.preferred == "" || d.preferred == dropCopy) {
			if d.remote {
				d.actions = append(d.actions, dropUpload)
			} else {
				d.actions = append(d.actions, dropCopy)
			}
		}
		if d.paste != nil && d.target.prompt == nil {
			d.actions = append(d.actions, dropPlace)
		}
		count := max(1, min(9, m.height-8-(len(d.actions)+2)/2))
		d.pageSize = count
		if len(d.rows) > count {
			d.actions = append(d.actions, dropNext)
			spec.Title += fmt.Sprintf(" · %d/%d", d.page/count+1, (len(d.rows)+count-1)/count)
		}
		spec.DetailRows = d.rows[d.page:min(d.page+count, len(d.rows))]
		if d.paste == nil {
			spec.FocusedIndex = len(d.actions)
		}
		d.actions = append(d.actions, dropCancel)
	}
	for _, a := range d.actions {
		id := ui.ConfirmActionCompare
		switch a {
		case dropCancel, dropStop:
			id = ui.ConfirmActionNo
		case dropAttach, dropUpload, dropCopy, dropOpenRemote, dropOpen:
			if d.paste == nil || a == d.hint || a == dropUpload && d.hint == dropCopy || a == dropOpenRemote && d.hint == dropOpen {
				id = ui.ConfirmActionYes
			}
		}
		spec.Buttons = append(spec.Buttons, ui.ConfirmButtonSpec{Label: string(a), ActionID: id})
	}
	frame := ui.BuildConfirmFrame(m.Theme, spec)
	if m.overlayHost.IsOpen(desktopDropOverlay) {
		wasReading := ui.ConfirmButtonCount(m.overlayHost.Window(desktopDropOverlay).Content.(*ui.ComponentWidget)) == 1
		m.refreshConfirmModal(desktopDropOverlay, frame)
		if len(d.actions) == 1 {
			ui.SetConfirmFocus(frame, 0)
		} else if wasReading {
			ui.SetConfirmFocus(frame, spec.FocusedIndex)
		}
		return
	}
	m.openConfirmModal(desktopDropOverlay, frame, m.chooseDesktopDrop, func() {
		if !d.placing {
			m.releaseDesktopDrop(d)
		}
	})
}

func (m *App) chooseDesktopDrop(index int) tea.Cmd {
	d := m.viewer.drop
	if d == nil || index < 0 || index >= len(d.actions) {
		return nil
	}
	if !d.current(m) {
		m.overlayHost.Close(desktopDropOverlay)
		return nil
	}
	action := d.actions[index]
	// A path paste must not change panes merely because the mouse rested
	// elsewhere. Activate the exact previewed tab only for the chosen action.
	if target := d.hintPane; target.win != nil && (action == d.hint || action == dropOpenRemote && d.hint == dropOpen) {
		var tabID window.TabID
		if tab := m.Win.GroupActiveTab(target.group); tab != nil {
			tabID = tab.ID
		}
		if !target.valid(m) || tabID != target.tab {
			m.failDesktopDrop("The receiving pane changed. Drop the files again.")
			return nil
		}
		m.focusMainGroup(target.group)
		if m.Win.ActiveGroup() != target.group {
			m.failDesktopDrop("The pane is unavailable. Drop the files again.")
			return nil
		}
		d.group, d.tab = target.group, target.tab
		d.target, d.store = composerTarget{}, nil
		if action == dropAttach {
			d.target = m.sessionDraft()
			d.store = d.target.store()
			d.epoch = d.target.model.DraftEpoch()
			if d.store == nil || !m.composerCurrent(d.target) || d.target.model.HasPendingPastes() {
				m.failDesktopDrop("The draft is not ready. Drop the files again.")
				return nil
			}
		}
	}
	switch action {
	case dropPlace:
		d.placing = true
		m.overlayHost.Close(desktopDropOverlay)
		m.Feedback.NotifyInfo("Click a folder, a pane or a draft. Esc cancels.")
		m.forceFrame()
	case dropNext:
		d.page += d.pageSize
		if d.page >= len(d.rows) {
			d.page = 0
		}
		m.showDesktopDrop(d)
	case dropPaste:
		m.overlayHost.Close(desktopDropOverlay)
		return d.paste()
	case dropOpen:
		d.ctx, d.cancel = context.WithCancel(context.Background())
		d.phase = "Checking"
		m.showDesktopDrop(d)
		return m.inspectDroppedFiles(d)
	case dropCopy, dropUpload, dropOpenRemote:
		d.operation = d.actions[index]
		d.ctx, d.cancel = context.WithCancel(context.Background())
		return m.nextDroppedFile(d)
	case dropAttach:
		d.operation = dropAttach
		if d.target.model.HasPendingPastes() {
			m.Feedback.NotifyInfo("Wait for the previous attachment to finish.")
			return nil
		}
		d.target.model.SetReferenceStore(d.store)
		d.pending = d.target.model.BeginAttachment()
		d.epoch = d.pending.Epoch
		d.ctx, d.cancel = context.WithCancel(context.Background())
		return m.nextDroppedFile(d)
	default:
		m.overlayHost.Close(desktopDropOverlay)
	}
	return nil
}

func (m *App) releaseDesktopDrop(d *desktopDrop) {
	if m.viewer.drop != d {
		return
	}
	m.viewer.drop = nil
	if d.cancel != nil {
		d.cancel()
	}
	if d.pending.ID != 0 && m.composerLive(d.target) && d.store == d.target.store() {
		d.target.model.CompletePaste(d.pending)
	}
	if d.transfer != nil {
		m.viewer.dropReply = d.transfer.finish(d.index == len(d.paths) && len(d.paths) > 0 && len(d.failed) == 0)
	}
	m.forceFrame()
}

func (m *App) cancelDesktopDrop() {
	if d := m.viewer.drop; d != nil {
		m.overlayHost.Close(desktopDropOverlay)
		m.releaseDesktopDrop(d)
	}
	m.viewer.offerMIME = ""
	m.viewer.offerGhost = ui.DragGhost{}
}

func (d *desktopDrop) progressKey() string {
	return fmt.Sprintf("%s:%d:%d:%d", d.phase, d.index, d.sent.Load(), d.total.Load())
}

func (m *App) tickDesktopDrop(now time.Time) {
	d := m.viewer.drop
	if d == nil {
		return
	}
	if !d.current(m) {
		m.cancelDesktopDrop()
		return
	}
	if d.probing && now.After(d.probeBy) {
		m.applyDesktopPoint(desktopPointMsg{drop: d})
	}
	if t := d.transfer; t != nil && t.waiting && now.Sub(t.last) > 30*time.Second {
		m.failDesktopDrop("The transfer stopped. Drop the files again.")
		return
	}
	if d.cancel != nil && d.progressKey() != d.painted {
		m.showDesktopDrop(d)
	}
}

func (m *App) failDesktopDrop(message string) {
	m.cancelDesktopDrop()
	m.Feedback.NotifyError(message)
}
