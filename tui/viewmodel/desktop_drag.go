package viewmodel

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/fileuri"
	"crude/tui/dropgrid"
	"crude/tui/window"
	"crude/workspace/fileio"
)

// An outgoing drag starts only after the tree or strip has captured the
// press and crossed its own threshold. No desktop request can select a path.
type outgoingDrag struct {
	owner    paneMenuOwner
	path     string
	ctx      context.Context
	cancel   context.CancelFunc
	boundary dropgrid.Boundary
	taken    bool
	tear     bool
}

type dragCrossedMsg struct{ drag *outgoingDrag }
type dragFinishedMsg struct {
	drag *outgoingDrag
	tear bool
	uri  string
	err  error
}

func (m *App) stopOutgoing() {
	if d := m.viewer.outgoing; d != nil {
		d.cancel()
		m.viewer.outgoing = nil
	}
	m.viewer.exportPress, m.viewer.kittyOffer = nil, false
}

func (m *App) outgoingInput(msg tea.Msg) bool {
	v := &m.viewer
	switch e := msg.(type) {
	case tea.MouseClickMsg:
		m.stopOutgoing()
		// Ctrl+click belongs to row selection, including in the file tree.
		if e.Button == tea.MouseLeft && e.Mod == tea.ModAlt && v.hosted == nil && !v.ssh {
			v.exportPress = &e
		}
	case tea.KeyPressMsg:
		if e.Code == tea.KeyEsc {
			taken := v.outgoing != nil && v.outgoing.taken
			m.stopOutgoing()
			return taken
		}
	case tea.WindowSizeMsg, tea.BlurMsg:
		m.stopOutgoing()
	case tea.MouseReleaseMsg:
		if d := v.outgoing; d != nil && d.taken {
			// The desktop now owns release. A terminal may also report
			// it at its last in-bounds cell; never perform both drops.
			return true
		}
		m.stopOutgoing()
	}
	return false
}

func (m *App) followOutgoing() tea.Cmd {
	v := &m.viewer
	if v.outgoing != nil || v.drop != nil || v.hosted != nil || v.ssh || m.focusedPopup() != nil ||
		!v.measureDropGrid && !v.kittyOffer || !m.localFileHost() {
		return nil
	}
	var id window.TabID
	var path string
	if state, ok := m.tree.screen.DragState(); ok && !state.IsDir {
		path = state.Source
	} else if p := m.panes.layout; p != nil && p.drag != nil && m.panes.dragActive() {
		id = p.drag.owner.tab
		if !p.drag.valid(m, id) {
			return nil
		}
		if t := m.Win.TabByID(id); t != nil && namedFileTab(*t) && !isAttachmentWindowPath(t.Resource.ID) {
			path = t.Resource.ID
		}
	} else {
		return nil
	}
	tear := id != 0 && v.exportPress == nil
	if !tear && !filepath.IsAbs(path) {
		return nil
	}
	d := &outgoingDrag{owner: m.paneOwner(id, m.Win.ActiveGroup()), path: path, tear: tear}
	d.ctx, d.cancel = context.WithTimeout(context.Background(), time.Minute)
	v.outgoing = d
	if v.exportPress != nil {
		return m.takeOutgoing(d)
	}
	return m.clientIOCommand(d.ctx, func(ctx context.Context) tea.Msg {
		if d.boundary.Watch(ctx, false) {
			return dragCrossedMsg{d}
		}
		return dragFinishedMsg{drag: d}
	})
}

func (m *App) takeOutgoing(d *outgoingDrag) tea.Cmd {
	if m.viewer.outgoing != d || d.taken || !d.owner.valid(m) || d.ctx.Err() != nil || !m.localFileHost() || m.focusedPopup() != nil {
		return nil
	}
	if d.owner.tab == 0 {
		state, ok := m.tree.screen.DragState()
		if !ok || state.Source != d.path || state.IsDir {
			return nil
		}
		m.tree.screen.CancelDrag()
	} else if p := m.panes.layout; p == nil || !p.drag.valid(m, d.owner.tab) || !m.panes.dragActive() {
		return nil
	}
	m.cancelMainPaneDrag()
	m.forceFrame()
	d.taken = true
	kitty := m.viewer.kittyOffer
	if !d.tear && d.owner.tab != 0 {
		if ed := m.editorForTab(d.owner.tab); ed != nil && ed.Modified() {
			m.stopOutgoing()
			m.Feedback.NotifyInfo("Save the file before you drag a copy.")
			return nil
		}
	}
	return m.clientIOCommand(d.ctx, func(ctx context.Context) tea.Msg {
		msg := dragFinishedMsg{drag: d}
		if d.tear {
			msg.tear = d.boundary.Watch(ctx, true)
			return msg
		}
		info, err := os.Lstat(d.path)
		switch {
		case err != nil:
			msg.err = err
		case !info.Mode().IsRegular():
			msg.err = errors.New("choose a regular file")
		case fileio.CheckDirectoryNoSymlinks(filepath.Dir(d.path)) != nil:
			msg.err = errors.New("choose a folder without links")
		case kitty:
			msg.uri = fileuri.FromPath(d.path)
		default:
			msg.err = d.boundary.Offer(ctx, d.path)
		}
		return msg
	})
}

func (m *App) finishOutgoing(msg dragFinishedMsg) tea.Cmd {
	d := msg.drag
	if d == nil || m.viewer.outgoing != d {
		return nil
	}
	defer m.stopOutgoing()
	if !d.owner.valid(m) || !m.localFileHost() || d.ctx.Err() != nil {
		return nil
	}
	if msg.err != nil {
		m.Feedback.NotifyErrorDetail("Cannot drag this file. Check the file and try again.", msg.err.Error())
		return nil
	}
	if msg.tear && d.tear && m.Win.ActiveTab() != nil && m.Win.ActiveTab().ID == d.owner.tab && m.focusedPopup() == nil {
		return m.detachToWindow(d.owner.tab, "")
	}
	if msg.uri != "" && m.viewer.kittyOffer {
		return tea.Raw(kittyFileOffer(msg.uri))
	}
	return nil
}

func (m *App) kittyDragRequest(meta map[string]string) tea.Cmd {
	v := &m.viewer
	press := v.exportPress
	x, ex := strconv.Atoi(meta["x"])
	y, ey := strconv.Atoi(meta["y"])
	// Kitty reports the drag start (after its movement threshold), not
	// necessarily the press cell. The Alt+left capture and active tree/tab
	// drag own the file identity. Never resolve a path from the OSC position.
	if !v.nativeDrops || v.ssh || v.hosted != nil || press == nil || ex != nil || ey != nil || x < 0 || y < 0 || x >= m.width || y >= m.height {
		return nil
	}
	v.kittyOffer = true
	return m.followOutgoing()
}

// Pre-send a single URI (not file bytes). In the source half of OSC 72
// MIME indexes start at zero. End the data before starting the drag.
func kittyFileOffer(uri string) string {
	var out strings.Builder
	out.WriteString(dropPrefix + "t=o:o=1;text/uri-list" + dropEnd)
	data := base64.StdEncoding.EncodeToString([]byte(uri + "\r\n"))
	for len(data) > 0 {
		n := min(4096, len(data))
		out.WriteString(dropPrefix + "t=p:x=0:m=1;")
		out.WriteString(data[:n])
		out.WriteString(dropEnd)
		data = data[n:]
	}
	out.WriteString(dropPrefix + "t=p:x=0:m=0;" + dropEnd + dropPrefix + "t=P:x=-1" + dropEnd)
	return out.String()
}
