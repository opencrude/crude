package viewmodel

import (
	"context"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/internal/buildinfo"
	"crude/internal/metrics"
	"crude/internal/perfdata"
	"crude/tui/screens/perfdash"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

// The shell owns acknowledgments and temporary mutes. Neither is saved.
type perfAlert struct {
	until          time.Time
	free           int64
	seen, critical bool
}

type perfState struct {
	screen          *perfdash.Screen
	generation      uint64
	inFlight        bool
	requestedAt     time.Time
	health, recent  []perfdata.Finding
	alerts          map[string]perfAlert
	blink, open     bool
	attention       perfdata.Severity
	attentionSecond int64
	attentionSeq    uint64
}

type perfSnapshotMsg struct {
	owner        shellport.Workspace
	generation   uint64
	workspaceGen uint64
	data         perfdash.Data
	healthOnly   bool
}

const perfRefreshInterval = time.Second

// perfDashboard returns the screen, mounting it in the dock when needed.
func (m *App) perfDashboard() *perfdash.Screen {
	if m.perf.screen == nil {
		m.perf.screen = perfdash.New(m.Theme)
		m.perf.screen.SetAlertState(func(kind string) time.Time { return m.perf.alerts[kind].until }, func() ui.ComponentID {
			if host := m.hostOf(perfdash.ScreenID); host != nil {
				return host.Focused()
			}
			return ui.RootID
		})
	}
	if m.terminals.dock != nil && m.terminals.dock.Panel(termdock.PanelPerformance) != m.perf.screen {
		m.terminals.dock.SetPanel(termdock.PanelPerformance, m.perf.screen)
	}
	return m.perf.screen
}

// togglePerformancePanel shows or hides the dashboard wherever it is placed.
func (m *App) togglePerformancePanel() tea.Cmd {
	if m.terminals.dock == nil {
		return nil
	}
	m.perfDashboard()
	m.toggleWorkspacePanel(termdock.PanelPerformance)
	return m.requestPerfSnapshot(true)
}

// Hidden panels need the host readings, not a file walk or a process tree.
func (m *App) requestPerfSnapshot(force bool) tea.Cmd {
	screen := m.perf.screen
	open := screen != nil && m.panelShown(termdock.PanelPerformance)
	now := time.Now()
	if open != m.perf.open {
		m.perf.rate(now, open)
	}
	if open && screen.Paused() || !open && force {
		return nil
	}
	interval := perfRefreshInterval
	query := metrics.Query{HealthOnly: true, Seconds: 60, Points: 1} // small, for a phone on a slow network
	if open {
		query = screen.Query()
	} else {
		interval = 30 * time.Second
	}
	if !force && (m.perf.inFlight || now.Sub(m.perf.requestedAt) < interval) {
		return nil
	}
	m.perf.generation++
	m.perf.inFlight, m.perf.requestedAt = true, now
	owner, generation, workspaceGen := m.ws, m.perf.generation, m.workspaces.switchGen.Load()
	source, _ := owner.(shellport.MetricsSource)
	return func() tea.Msg {
		data := perfdash.Data{Shell: metrics.Take(query)}
		if source != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			core, err := source.CoreMetrics(ctx, query)
			cancel()
			if err != nil {
				data.CoreErr = err.Error()
			} else {
				data.Core = &core
			}
		}
		data.Fetched = time.Now()
		return perfSnapshotMsg{owner: owner, generation: generation, workspaceGen: workspaceGen, data: data, healthOnly: query.HealthOnly}
	}
}

func (m *App) applyPerfSnapshot(msg perfSnapshotMsg) {
	if msg.generation != m.perf.generation {
		return
	}
	m.perf.inFlight = false
	if msg.owner != m.ws || msg.workspaceGen != m.workspaces.switchGen.Load() {
		m.perf.requestedAt = time.Time{}
		return
	}
	var findings []perfdata.Finding
	if !msg.healthOnly && m.perf.screen != nil {
		m.perf.screen.SetData(msg.data)
		findings = m.perf.screen.Findings()
	} else {
		findings = perfdash.Diagnose(msg.data)
	}
	if msg.data.CoreErr == "" {
		m.perf.health = findings
	}
	m.perf.rate(time.Now(), m.panelShown(termdock.PanelPerformance))
}

// handlePerfAction routes dashboard actions that need the shell.
func (m *App) handlePerfAction(action ui.Action) (tea.Cmd, bool) {
	if kind, ok := strings.CutPrefix(action.ID, perfdash.ActionMute); ok && m.perf.screen != nil {
		m.perf.toggleMute(kind, time.Now(), m.panelShown(termdock.PanelPerformance))
		return nil, true
	}
	switch action.ID {
	case perfdash.ActionRefresh:
		return m.requestPerfSnapshot(true), true
	case perfdash.ActionSave:
		live, _ := action.Payload.(*perfdata.Data)
		return m.savePerformanceReport(live), true
	}
	return nil, false
}

// perfReportSavedMsg reports a saved performance report file.
type perfReportSavedMsg struct {
	owner        shellport.Workspace
	workspaceGen uint64
	path         string
	err          error
}

// savePerformanceReport writes one Markdown report off the UI goroutine: the
// panel's live window and this computer's saved history of both processes.
func (m *App) savePerformanceReport(live *perfdata.Data) tea.Cmd {
	owner, workspaceGen := m.ws, m.workspaces.switchGen.Load()
	return m.clientIOCommand(context.Background(), func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		msg := perfReportSavedMsg{owner: owner, workspaceGen: workspaceGen}
		home, err := buildinfo.Home()
		if err != nil {
			msg.err = err
			return msg
		}
		report := perfdata.Report{Created: time.Now(), Host: perfdata.CurrentHost(os.Getenv), Live: live}
		perfdata.ReadReportHistory(ctx, perfdata.ArchivePath(home), &report)
		if err := parent.Err(); err != nil {
			msg.err = err
			return msg
		}
		msg.path, msg.err = perfdata.SaveReport(perfdata.ReportsDir(home), report)
		return msg
	})
}

// applyPerfReportSaved copies the report's path, so it can be attached to a
// message, and opens the report when this computer can read it.
func (m *App) applyPerfReportSaved(msg perfReportSavedMsg) tea.Cmd {
	if msg.owner != m.ws || msg.workspaceGen != m.workspaces.switchGen.Load() || m.Feedback == nil {
		return nil
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not save the performance report", msg.err)
		return nil
	}
	m.Feedback.NotifyInfo("Performance report saved: " + msg.path)
	commands := []tea.Cmd{m.clipboardCopyCommand(msg.path)}
	if host, ok := m.ws.(shellport.LocalHostAuthority); !ok || host.LocalHost() {
		if open, err := m.openEditorTab(msg.path); err == nil {
			commands = append(commands, open)
		}
	}
	return tea.Batch(commands...)
}

// Check the shell event ring once per second, independently of the slower health read.
func (m *App) syncPerfAttention(now time.Time) {
	p := &m.perf
	if p.attentionSecond == now.Unix() {
		return
	}
	p.attentionSecond = now.Unix()
	if seq := metrics.EventSequence(); seq != p.attentionSeq || len(p.recent) > 0 {
		p.attentionSeq = seq
		p.recent = perfdata.Attention(metrics.EventsSince(now.Add(-time.Minute)))
	}
	p.rate(now, m.panelShown(termdock.PanelPerformance))
}

func (p *perfState) toggleMute(kind string, now time.Time, open bool) {
	if !p.alerts[kind].until.IsZero() {
		p.alerts[kind] = perfAlert{} // unacknowledged, even if the panel is still open
	} else {
		for _, f := range p.screen.Findings() {
			if f.Kind == kind && f.Severity == perfdata.SeverityCrit && kind != "" {
				if p.alerts == nil {
					p.alerts = make(map[string]perfAlert)
				}
				p.alerts[kind] = perfAlert{until: now.Add(time.Hour), free: f.Free}
				break
			}
		}
	}
	p.rate(now, open)
	p.screen.RefreshAlerts()
}

// rate keeps one episode per rule. Reading one alarm does not acknowledge
// the next one, and closing an already read panel cannot restart its blink.
func (p *perfState) rate(now time.Time, open bool) {
	changed := false
	for kind, a := range p.alerts {
		a.critical = false
		if !a.until.IsZero() && !now.Before(a.until) {
			a, changed = perfAlert{}, true
		}
		p.alerts[kind] = a
	}
	p.attention, p.blink = perfdata.SeverityOK, false
	for _, list := range [][]perfdata.Finding{p.health, p.recent} {
		for _, f := range list {
			level := f.Severity
			if level < perfdata.SeverityWarn {
				continue
			}
			switch f.Section {
			case perfdata.SectionAgents, perfdata.SectionServices, perfdata.SectionRuntime:
				level--
			}
			if level < perfdata.SeverityWarn {
				continue
			}
			a, known := p.alerts[f.Kind]
			if !a.until.IsZero() {
				if a.free <= 0 || f.Free > a.free/2 {
					continue
				}
				a, changed = perfAlert{}, true
			}
			p.attention = max(p.attention, level)
			if level == perfdata.SeverityCrit {
				a.critical = true
				a.seen = a.seen || open && (!p.open || !known)
				if p.alerts == nil {
					p.alerts = make(map[string]perfAlert)
				}
				p.alerts[f.Kind] = a
				p.blink = p.blink || !open && !a.seen
			}
		}
	}
	for kind, a := range p.alerts {
		if !a.critical && a.until.IsZero() {
			delete(p.alerts, kind)
		}
	}
	if changed && p.screen != nil {
		p.screen.RefreshAlerts()
	}
	p.open = open
}

func (m *App) performanceDrawerAlert() bool {
	return m.perf.attention == perfdata.SeverityCrit && (!m.perf.blink || ui.BlinkOn(m.SpinFrame))
}

// performanceFooterSegment is the app dashboard's permanent footer control.
// Recent stalls change its severity, never whether it is available.
func (m *App) performanceFooterSegment(active string) shellfooter.Segment {
	segment := shellfooter.Segment{Text: "Performance", FillRole: ui.ColorMuted, Pill: true,
		Active: active == termdock.PanelPerformance, Action: "performance", Priority: 0}
	switch m.perf.attention {
	case perfdash.SeverityCrit:
		segment.FillRole, segment.Attention, segment.Priority = ui.ColorError, true, 1
		segment.Blink = m.perf.blink && !segment.Active
	case perfdash.SeverityWarn:
		segment.FillRole, segment.Attention, segment.Priority = ui.ColorWarning, true, 1
	}
	return segment
}
