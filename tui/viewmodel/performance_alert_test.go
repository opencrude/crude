package viewmodel

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/internal/metrics"
	"crude/internal/perfdata"
	"crude/tui/screens/perfdash"
	"crude/tui/ui"
	"crude/workspace/projectstore"
)

type healthWorkspace struct{ shellport.Workspace }

func (w *healthWorkspace) CoreMetrics(ctx context.Context, q metrics.Query) (metrics.Snapshot, error) {
	s, e := metrics.TakeContext(ctx, q)
	if e == nil && s.Resources != nil && s.Resources.Disk != nil {
		s.Resources.Disk.DeviceFree = 9 << 30
		s.Resources.Disk.DeviceTotal = 952 << 30
	}
	return s, e
}

func TestHiddenPerformanceChecksTheDevice(t *testing.T) {
	app := newFullTestApp(t)
	owner := app.ws
	app.ws = &healthWorkspace{owner}
	defer func() { app.ws = owner }()
	metrics.SetDiskSource(projectstore.NewUsageSampler(t.TempDir()).Usage)
	defer metrics.SetDiskSource(nil)
	cmd := app.requestPerfSnapshot(false)
	if cmd == nil {
		t.Fatal("a hidden panel never checks the disk")
	}
	msg := cmd().(perfSnapshotMsg)
	if msg.data.Core == nil || msg.data.Core.Resources == nil {
		t.Fatalf("no core reading: %s", msg.data.CoreErr)
	}
	r := msg.data.Core.Resources
	if r.Disk == nil || r.Disk.Measuring || !r.Disk.MeasuredAt.IsZero() || len(r.Processes) != 0 {
		t.Fatalf("background health read walked saved files or processes: %+v", r)
	}
	app.applyPerfSnapshot(msg)
	app.syncPerfAttention(time.Now())
	if got := app.performanceFooterSegment(""); got.FillRole != ui.ColorError || !got.Attention || !got.Blink || app.perf.screen != nil {
		t.Fatalf("hidden disk alert: %+v", got)
	}
	failed := msg
	failed.data = perfdash.Data{CoreErr: "offline"}
	app.applyPerfSnapshot(failed)
	if !app.performanceFooterSegment("").Blink {
		t.Fatal("a failed health check cleared the disk alarm")
	}
	if app.requestPerfSnapshot(false) != nil {
		t.Fatal("ran a second health query immediately")
	}
	app.perf.requestedAt = time.Now().Add(-31 * time.Second)
	if app.requestPerfSnapshot(false) == nil {
		t.Fatal("did not refresh health after 30 seconds")
	}
}

func pressureData(free, available int64) perfdash.Data {
	now := time.Now()
	return perfdash.Data{Core: &metrics.Snapshot{Taken: now, Resources: &metrics.Resources{System: metrics.SystemUsage{CPU: 10, CPUs: 4, MemoryTotal: 100 << 30, MemoryAvailable: available}, Disk: &metrics.DiskUsage{DeviceFree: free, DeviceTotal: 952 << 30}}}, Fetched: now}
}

func TestPerformanceAlertLifecycle(t *testing.T) {
	m := newFullTestApp(t)
	s := m.perfDashboard()
	now := time.Now()
	p := &m.perf
	install := func(free, available int64) {
		s.SetData(pressureData(free<<30, available<<30))
		p.health = s.Findings()
		p.rate(now, false)
	}
	check := func(stage string, want perfdata.Severity, blink bool) {
		t.Helper()
		seg := m.performanceFooterSegment("")
		if p.attention != want || seg.Blink != blink {
			t.Fatalf("%s got %d %+v", stage, p.attention, seg)
		}
	}
	install(8, 50)
	check("initial", perfdata.SeverityCrit, true)
	p.rate(now, true)
	check("open", perfdata.SeverityCrit, false)
	p.rate(now, false)
	check("read", perfdata.SeverityCrit, false)
	install(8, 3)
	check("second kind", perfdata.SeverityCrit, true)
	p.rate(now, true)
	p.rate(now, false)
	install(60, 3)
	check("memory still read", perfdata.SeverityCrit, false)
	install(8, 3)
	check("disk returns while memory still critical", perfdata.SeverityCrit, true)
	install(60, 50)
	install(8, 50)
	check("new episode", perfdata.SeverityCrit, true)
	p.toggleMute("disk", now, false)
	check("muted", perfdata.SeverityOK, false)
	if s.Findings()[0].Severity != perfdata.SeverityCrit || !strings.Contains(s.Report(), "Disk almost full") {
		t.Fatal("mute changed the evidence")
	}
	install(8, 3)
	check("new memory alarm", perfdata.SeverityCrit, true)
	p.toggleMute("memory", now, false)
	check("both quiet", perfdata.SeverityOK, false)
	install(8, 1)
	check("memory halved", perfdata.SeverityCrit, true)
	install(5, 50)
	check("disk not halved", perfdata.SeverityOK, false)
	install(4, 50)
	check("disk halved", perfdata.SeverityCrit, true)
	p.toggleMute("disk", now, false)
	p.rate(now.Add(59*time.Minute), false)
	check("before expiry", perfdata.SeverityOK, false)
	p.rate(now.Add(time.Hour), false)
	check("expired", perfdata.SeverityCrit, true)
	p.rate(now, true)
	p.toggleMute("disk", now, true)
	p.toggleMute("disk", now, true)
	check("unmuted in panel", perfdata.SeverityCrit, false)
	p.rate(now, false)
	check("manual unmute", perfdata.SeverityCrit, true)
	for _, section := range []string{perfdata.SectionServices, perfdata.SectionAgents, perfdata.SectionRuntime} {
		p.health = []perfdata.Finding{{Kind: "slow", Section: section, Severity: perfdata.SeverityCrit}}
		p.rate(now, false)
		check(section, perfdata.SeverityWarn, false)
	}
	p.recent = perfdata.Attention([]metrics.Event{{Series: "ui.view", Micros: 45000}, {Series: "ui.blocking"}})
	p.rate(now, false)
	check("recent", perfdata.SeverityCrit, true)
	p.alerts["freeze"] = perfAlert{until: now.Add(time.Hour)}
	p.rate(now, false)
	check("blocking still critical", perfdata.SeverityCrit, true)
	p.alerts["blocking"] = perfAlert{until: now.Add(time.Hour)}
	p.rate(now, false)
	check("both muted", perfdata.SeverityWarn, false)
}

func TestMountedMuteAndPhoneMenu(t *testing.T) {
	for _, phone := range []bool{false, true} {
		app := newFullTestApp(t)
		app.ApplyThemePreset("midnight")
		w := 132
		if phone {
			w = 44
			hostOnBrowser(t, app)
		}
		app.Update(tea.WindowSizeMsg{Width: w, Height: 42})
		if phone {
			useFinger(t, app, true)
		}
		_ = app.togglePerformancePanel()
		app.setTermDockHeight(23)
		data := pressureData(8<<30, 50<<30)
		app.applyPerfSnapshot(perfSnapshotMsg{owner: app.ws, workspaceGen: app.workspaces.switchGen.Load(), generation: app.perf.generation, data: data})
		app.paintShellFrame()
		h := app.rootHost
		id := ui.NewID(perfdash.BodyID, "mute-disk-0")
		box, ok := h.ScreenRect(id)
		if !ok || box.H < 1 || phone && box.H < ui.PhoneTargetRows {
			t.Fatalf("phone %t: no mute target %+v\n%s", phone, box, bufferPlain(app.mainSurf.Buffer()))
		}
		if name := h.Component(id).Semantics().Label; name != "Mute for 1 hour" {
			t.Fatal(name)
		}
		if phone {
			_, menu := app.phonePageMenu()
			if len(menu) < 4 || menu[3].Action != perfdash.ActionMute+"disk" {
				t.Fatalf("phone menu %+v", menu)
			}
			rowJourneyClick(t, app, box.X+1, box.Y+1, tea.MouseLeft)
		} else {
			h.Focus(perfdash.BodyID)
			rowJourneyKey(t, app, tea.KeyTab)
			if h.Focused() != id {
				t.Fatalf("focus=%v", h.Focused())
			}
			rowJourneyKey(t, app, tea.KeyEnter)
		}
		app.paintShellFrame()
		text := bufferPlain(app.mainSurf.Buffer())
		if !strings.Contains(text, "Unmute") || !strings.Contains(text, "Muted until") || !strings.Contains(text, "Disk almost full") {
			t.Fatalf("phone %t: visible evidence lost:\n%s", phone, text)
		}
		if phone {
			_, menu := app.phonePageMenu()
			if !strings.HasPrefix(menu[3].Label, "Unmute:") {
				t.Fatalf("wrong phone command: %+v", menu)
			}
			if _, ok := app.handlePerfAction(ui.Action{ID: menu[3].Action}); !ok {
				t.Fatal("unmute lost")
			}
		} else {
			at, ok := h.ScreenRect(id)
			if !ok {
				t.Fatal("lost Unmute")
			}
			rowJourneyClick(t, app, at.X+2, at.Y, tea.MouseLeft)
		}
		_ = app.togglePerformancePanel()
		if !app.performanceFooterSegment("").Blink {
			t.Fatal("unmute did not rearm the alert")
		}
	}
}

func TestNewPerformanceBlinkUpdatesOpenDrawer(t *testing.T) {
	m := newFullTestApp(t)
	m.registerOverlayHandlers()
	hostOnBrowser(t, m)
	m.Update(tea.WindowSizeMsg{Width: 44, Height: 30})
	useFinger(t, m, true)
	m.perf.health = perfdash.Diagnose(pressureData(8<<30, 50<<30))
	m.perf.rate(time.Now(), false)
	m.SpinFrame = 0
	m.openNavigationDrawer()
	settleDrawer(t, m)
	drawerRow(t, m, "Performance")
	for _, frame := range []int{0, ui.ActivityBlinkPhaseMillis, ui.ActivityBlinkCycleMillis} {
		m.SpinFrame = frame
		m.invalidateClockContent(time.Now())
		m.View()
		found := false
		for _, section := range m.drawer.screen.Projection().Sections {
			for _, item := range section.Items {
				if item.ID == "footer:performance" {
					found = true
					if item.Alert != ui.BlinkOn(frame) {
						t.Fatalf("stale alert on open drawer: phase %d, alert %t", frame, item.Alert)
					}
				}
			}
		}
		if !found {
			t.Fatal("Performance missing")
		}
	}
}

func TestNewPerformanceCompactMenuKeepsCriticalBlink(t *testing.T) {
	m := newFullTestApp(t)
	m.Update(tea.WindowSizeMsg{Width: 46, Height: 23})
	m.perf.health = perfdash.Diagnose(pressureData(8<<30, 50<<30))
	m.perf.rate(time.Now(), false)
	_, right := m.compactFooter(m.footerStatusSegments())
	for _, item := range right {
		if item.Action == "footer-more" && item.Blink && item.Attention && item.FillRole == ui.ColorError {
			return
		}
	}
	t.Fatalf("critical alarm hidden in More: %+v", right)
}
