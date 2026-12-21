package viewmodel

import (
	"context"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/window"
)

// WindowTarget is a request to show one resource on the same local core.
// A handoff carries neither document contents nor the private composer draft.
type WindowTarget struct {
	Root, File, Agent string
	Anchor, Caret     int
	FileOnly          bool
}

type windowHandoff struct {
	owner  paneMenuOwner
	target WindowTarget
}

type windowHandoffMsg struct {
	handoff *windowHandoff
	err     error
}

// ConfigureDesktopWindows binds the application launcher and, in a new
// window, the one acknowledgement due after its requested view is active.
func (m *App) ConfigureDesktopWindows(launch func(context.Context, WindowTarget) error, target WindowTarget, ready func() error) {
	m.viewer.launch, m.viewer.incoming, m.viewer.ready = launch, target, ready
	m.viewer.arriveBy = time.Now().Add(30 * time.Second)
}

func (m *App) windowTarget(id window.TabID, file string) WindowTarget {
	if m.viewer.launch == nil || m.viewer.ssh || m.viewer.hosted != nil || !m.localFileHost() {
		return WindowTarget{}
	}
	t := WindowTarget{Root: m.ws.RootPath(), File: file, FileOnly: m.fileOnly()}
	if id != 0 {
		tab := m.Win.TabByID(id)
		if tab == nil || tab.Pinned || !tab.Closable || tab.State != window.TabReady {
			return WindowTarget{}
		}
		switch {
		case m.isAgentTabTitle(tab.Title):
			t.Agent = m.agentIDFromTabTitle(tab.Title)
			if t.Agent == "" || t.Agent != m.activeAgentTabID() || m.composer.input.Value() != "" || m.composer.input.HasPendingPastes() || len(m.composer.input.ReferencedIDs()) != 0 {
				return WindowTarget{}
			}
			return t
		case namedFileTab(*tab) && !isAttachmentWindowPath(tab.Resource.ID):
			t.File = tab.Resource.ID
			if ed := m.editorForTab(id); ed != nil {
				if ed.Modified() || !ed.FileExists() {
					return WindowTarget{}
				}
				t.Anchor, t.Caret = ed.CaretOffsets()
			}
		default:
			return WindowTarget{}
		}
	}
	if !filepath.IsAbs(t.File) {
		return WindowTarget{}
	}
	return t
}

// The header is a reachable release target even where a terminal clamps
// mouse reports to its grid. The rest of the chrome is not a drop zone.
func (m *App) windowDropAt(x, y int) bool {
	return m.focusedPopup() == nil && !m.phoneChrome() && (x < 0 || x >= m.width || y < 0 || y >= m.height || y == 0 && m.panes.paneAt(x, y) == nil && (m.windowManager == nil || m.windowManager.WindowAt(x, y) == nil))
}

func (m *App) windowIntent(id window.TabID, path string) string {
	if m.windowTarget(id, path).Root != "" {
		return "Open in desktop window"
	}
	return "Open in window"
}

func (m *App) detachToWindow(id window.TabID, path string) tea.Cmd {
	target := m.windowTarget(id, path)
	if target.Root == "" {
		if id != 0 {
			m.openTabInWindow(id)
			return nil
		}
		return m.openFileInWindow(path)
	}
	if m.viewer.handoff != nil {
		m.Feedback.NotifyInfo("Wait for the other window to open.")
		return nil
	}
	h := &windowHandoff{owner: m.paneOwner(id, m.Win.ActiveGroup()), target: target}
	m.viewer.handoff = h
	launch := m.viewer.launch
	m.Feedback.NotifyInfo("Opening a desktop window…")
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return windowHandoffMsg{h, launch(ctx, target)}
	})
}

func (m *App) finishDesktopWindow(msg windowHandoffMsg) tea.Cmd {
	h := msg.handoff
	if h == nil || h != m.viewer.handoff {
		return nil
	}
	m.viewer.handoff = nil
	if !h.owner.valid(m) {
		return nil
	}
	if msg.err != nil {
		m.Feedback.NotifyErrorDetail("Crude could not confirm the new window. Check it before you try again.", msg.err.Error())
		return nil
	}
	m.Feedback.NotifyInfo("Opened in a desktop window.")
	id := h.owner.tab
	if id == 0 || m.Win.ActiveTab() == nil || m.Win.ActiveTab().ID != id || m.windowTarget(id, "") != h.target {
		return nil
	}
	// A handoff is never abandonment, even for an unused agent.
	if h.target.Agent != "" {
		m.minimizeAgent(h.target.Agent)
		m.handleTabSwitch()
		m.showLauncherIfEmpty()
		return nil
	}
	return m.handleAgentTabClose(m.Win.IndexOf(id))
}

func (m *App) acceptDesktopWindow() tea.Cmd {
	v := &m.viewer
	if v.ready == nil {
		return nil
	}
	t := v.incoming
	if time.Now().After(v.arriveBy) || m.ws.RootPath() != t.Root || !m.localFileHost() {
		v.ready = nil
		return nil
	}
	if t.Agent != "" {
		if m.ws.AgentMgr().Node(t.Agent) == nil {
			return nil
		}
		if m.activeAgentTabID() != t.Agent {
			m.restoreAgent(t.Agent)
			return nil
		}
	} else {
		tab := m.Win.ActiveTab()
		if tab == nil || tab.Resource.Kind != window.ResourceDocument || tab.Resource.ID != t.File {
			return nil
		}
		if ed := m.editorForTab(tab.ID); ed != nil {
			if !ed.IsOpen() || !ed.FileExists() {
				return nil
			}
			ed.SelectOffsets(t.Anchor, t.Caret)
			ed.ScrollToCursor()
		}
	}
	ready := v.ready
	v.ready = nil
	return m.clientIOCommand(context.Background(), func(context.Context) tea.Msg { _ = ready(); return nil })
}
