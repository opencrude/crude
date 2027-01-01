package viewmodel

import (
	"strings"
	"time"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/voicelink"
	"crude/workspace/agentstate"
)

// liveMotion checks only the documents mounted in visible pane groups.
// Inactive tabs can finish a render without keeping the shell clock fast.
func (m *App) liveMotion(repaint bool) bool {
	p := m.panes.layout
	if p == nil || m.terminals.blurred {
		return false
	}
	active := false
	for id, g := range p.groups {
		if g.view == nil || g.body.Empty() {
			continue
		}
		var live interface {
			ID() ui.ComponentID
			NeedsFrame() bool
		}
		if md := g.view.markdown; md != nil && !md.PreviewRect().Empty() {
			if md.Live() != nil {
				live = md.Live()
			}
		} else if g.view.pdf != nil {
			live = g.view.pdf
		} else if large := g.view.large; large != nil {
			live = large.Live()
		} else if nb := g.view.notebook; nb != nil && !g.view.notebookSource {
			live = nb
		} else if g.view.chat != nil && !g.chat.Empty() {
			live = g.view.chat
		}
		if live == nil || !live.NeedsFrame() {
			continue
		}
		if !repaint {
			return true
		}
		active = true
		if pw := p.windows[id]; pw != nil {
			pw.frame.MarkContentDirty()
		} else if m.rootHost != nil {
			m.rootHost.MarkSubtreePaint(live.ID())
		}
	}
	return active
}

// One shell clock, with a slower cadence for a discrete glyph than for
// continuous motion. A download snapshot never resets the arc's phase.
func (m *App) nextTickDelay(now time.Time) time.Duration {
	if m.wantsFastTick() {
		return 16 * time.Millisecond
	}
	if m.workspacePageShown(workspacehub.TabJobs) && m.sessions.projections.jobs.NeedsActivityArc() {
		return ui.ActivityArcDelay(int(now.UnixMilli()))
	}
	if m.panes.layout != nil {
		for _, group := range m.panes.layout.groups {
			if group.view == nil || group.deck.Empty() || group.view.deck == nil {
				continue
			}
			deck := group.view.deck.projection
			if deck == nil || deck.backgroundJobs == nil || !deck.backgroundJobs.NeedsActivityArc() {
				continue
			}
			if panel := deck.deck.Active(); panel != nil && panel.Content == deck.backgroundJobs {
				return ui.ActivityArcDelay(int(now.UnixMilli()))
			}
		}
	}
	if m.headerScreen != nil && m.headerScreen.LevelMoves(m.SpinFrame) {
		return 33 * time.Millisecond
	}
	delay := agentstate.IdleTickInterval
	if m.voice.activity == voicelink.ActivityConverse {
		delay = voiceFrame // the wave
	}
	if m.perf.blink || m.headerScreen != nil && m.headerScreen.NeedsAnimation() ||
		!m.compactShell() && m.activity.bar != nil && m.activity.bar.NeedsAnimation() {
		phase := time.Duration(ui.ActivityBlinkPhaseMillis) * time.Millisecond
		delay = min(delay, phase-time.Duration(now.UnixMilli()%ui.ActivityBlinkPhaseMillis)*time.Millisecond)
	}
	// A title under the pointer walks one column at a time.
	if !m.terminals.blurred {
		if m.activity.list != nil && m.sidebarHostVisible() {
			if wait, walks := m.activity.list.NextStep(int(now.UnixMilli())); walks {
				delay = min(delay, wait)
			}
		}
		if m.git.panel != nil && m.gitPanelOpen() {
			if wait, walks := m.git.panel.NextStep(int(now.UnixMilli())); walks {
				delay = min(delay, wait)
			}
		}
	}
	return delay
}

// invalidateClockContent keeps the ordinary idle presentation opportunities,
// but a composer's caret is not a mutation of the neighbouring transcript.
// These known screen subtrees own their backgrounds; arbitrary focused controls
// retain the conservative containing-region invalidation contract.
func (m *App) invalidateClockContent(now time.Time) {
	m.tickRemoteHost(now)
	if m.perf.blink && m.footerScreen != nil {
		m.rootHost.MarkComponentPaint(m.footerScreen.ID())
	}
	if m.workspacePageShown(workspacehub.TabJobs) && m.sessions.projections.jobs.RunningCount() > 0 {
		// Pane windows repaint in syncPaneWindows. The dock and main
		// tabs use the root Host's retained surface.
		m.rootHost.MarkComponentPaint(m.sessions.projections.jobs.ID())
	}
	if m.git.panel != nil && m.gitPanelOpen() {
		if _, walks := m.git.panel.NextStep(int(now.UnixMilli())); walks {
			m.rootHost.MarkSubtreePaint(gitpanel.ScreenID)
		}
	}
	for _, body := range m.settings.pages {
		if !body.TickPairing(now) && !body.NeedsAnimation() {
			continue
		}
		tab := m.settingsTabOf(body)
		if tab != nil && m.Win.GroupActiveTab(tab.Group) != tab {
			continue
		}
		m.rootHost.MarkComponentPaint(body.ID())
		if tab != nil && m.panes.layout != nil {
			if window := m.panes.layout.windows[tab.Group]; window != nil {
				window.fw.MarkContentDirty()
			}
		}
	}
	focused := m.rootHost.Focused()
	if m.anyAgentAnimating() || m.panes.layout.tabsAnimating() || m.subPaneProjections.AnyMaterializing() || m.find.chatFindPending() {
		// Active tab icons, loading and reveal progress can live outside chat.
		m.rootHost.MarkComponentPaint(m.shell.mainPanes.ID())
	}
	if m.panes.layout != nil {
		for _, group := range m.panes.layout.groups {
			if group.view != nil && !group.deck.Empty() {
				// Decks can contain elapsed command clocks and nested controls.
				// Their existing containing-region owner remains conservative.
				m.rootHost.MarkComponentPaint(group.view.deck.ID())
			}
		}
		for _, group := range m.panes.layout.groups {
			view := group.view
			if view == nil {
				continue
			}
			if view.input != nil && focused == view.input.ID() {
				m.rootHost.MarkSubtreePaint(focused)
				return
			}
			if view.editor != nil && focused == view.editor.ID() {
				m.rootHost.MarkSubtreePaint(focused)
				return
			}
			if view.chat != nil && (focused == view.chat.ID() || strings.HasPrefix(string(focused), string(view.chat.ID())+"/")) {
				// configurePaneChat publishes authoritative row-clock generations.
				return
			}
		}
	}
	m.rootHost.MarkComponentPaint(focused)
}
