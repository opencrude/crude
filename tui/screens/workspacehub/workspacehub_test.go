package workspacehub

import (
	"strings"
	"testing"
	"time"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"

	"crude/types/statuscenter"
)

func paint(t *testing.T, component ui.Component, w, h int) string {
	t.Helper()
	host := ui.NewHost(theme.DefaultDark(), component)
	host.Resize(w, h)
	host.MarkLayout()
	host.Layout()
	return hostText(host, w, h)
}

func hostText(host *ui.Host, w, h int) string {
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	var text strings.Builder
	for y := range h {
		for x := range w {
			if c := buf.Get(x, y); c.Char != 0 {
				text.WriteRune(c.Char)
			}
		}
		text.WriteByte('\n')
	}
	return text.String()
}

func TestAgentDetailsReadableAtEveryWidth(t *testing.T) {
	now := time.Date(2026, 2, 1, 13, 30, 0, 0, time.Local)
	first := now.AddDate(-1, 0, 0).UnixNano()
	points := []projectstore.ReportPoint{{At: first, Value: 45, Limit: 100}, {At: now.UnixNano(), Value: 80, Limit: 100}}
	const model = "team/reasoning-production-model-with-an-unusually-long-identifier-v4"
	const tool = "workspace_search_across_all_registered_projects"
	d := NewAgentDetails(ui.NewTokenSet(theme.DefaultDark()))
	d.now = func() time.Time { return now }
	d.SetData(AgentDetailsData{
		Title: "Check the build output and explain the final warning", State: "needs attention", Subtitle: model,
		Read: now, CanDelete: true,
		Report: projectstore.AgentReport{
			Spend: points, Context: points, CostUSD: 80, Requests: 12000, UnknownCost: 2000,
			Prompts: 3200, Steering: 1700, ToolCalls: 4321, DatabaseBytes: 12345678, Unreadable: 2,
			Tools:  []projectstore.ToolCount{{Name: tool, Calls: 4321, Errors: 222}},
			Models: []projectstore.ModelCost{{ModelID: model, CostUSD: 80, Requests: 12000, InputTokens: 6400000}},
		},
		Facts: []DetailFact{
			{Label: "Context summary", Value: "Check the entire report including the final warning.\nSecond paragraph."},
			{Label: "Active request", Value: "部署" + model},
		},
		Usage: []DetailFact{{Value: "This agent", Heading: true}, {Label: "Last request cache", Value: "83% from cache"}},
	})
	for _, w := range []int{23, 24, 34, 40, 55, 80, 96, 124, 160} {
		th := theme.DefaultLight()
		icons := w%2 == 1 || w == 96
		th.Tree.Config.UseNerdFont = &icons
		d.SetTokens(ui.NewTokenSet(th))
		host := ui.NewHost(th, d)
		host.Resize(w, 180)
		host.Layout()
		screen := hostText(host, w, 180)
		if strings.Contains(screen, "\uf1b3") != icons {
			t.Fatalf("width %d: model icon does not match font choice", w)
		}
		flat := strings.Join(strings.Fields(screen), "")
		for _, want := range []string{"finalwarning", "needsattention", "2,000", "not", "10,000pricedrequests", "now80%of100",
			"peak80%", "Feb1,202513:30", "Feb113:30", "Failedrequests", tool, "4,321", "222failed",
			"Conversation", "12,000requests", "6.4Min", "Theirnumbersarenotshown.", "Contextsummary",
			"includingthefinalwarning.", "Secondparagraph.", "部署" + model, "Lastrequestcache", "83%fromcache"} {
			if !strings.Contains(flat, want) {
				t.Fatalf("width %d lost %q:\n%s", w, want, strings.TrimSpace(screen))
			}
		}
		if strings.Contains(screen, "…") || strings.Count(flat, model) != 3 || strings.Count(flat, "Feb1,202513:30") != 2 || strings.Count(flat, "Feb113:30") != 2 {
			t.Fatalf("width %d clipped details:\n%s", w, strings.TrimSpace(screen))
		}
	}
}

func TestAgentDetailsScrollToLastLineAfterResize(t *testing.T) {
	d := NewAgentDetails(ui.NewTokenSet(theme.DefaultDark()))
	d.SetData(AgentDetailsData{
		Title: "Review", Problem: "History unavailable. Check the connection and try again.",
		Facts:     []DetailFact{{Label: "Summary", Value: strings.Repeat("More information. ", 50) + "\nFinal decision."}},
		CanDelete: true,
	})
	host := ui.NewHost(theme.DefaultDark(), d)
	for _, w := range []int{100, 32, 60} {
		host.Resize(w, 10)
		host.MarkLayout()
		host.Layout()
		host.Focus(AgentDetailsID)
		host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
		screen := hostText(host, w, 10)
		for _, want := range []string{"Final decision.", "[ Back ]", "[ Open agent ]", "[ Delete ]"} {
			if !strings.Contains(screen, want) {
				t.Fatalf("End at %d columns: missing %q:\n%s", w, want, screen)
			}
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
		if top := hostText(host, w, 10); !strings.Contains(top, "try again.") || strings.Contains(top, "…") {
			t.Fatalf("Home at %d columns:\n%s", w, top)
		}
	}
}

func usageReport(now time.Time) projectstore.UsageReport {
	days := make([]projectstore.DayCost, projectstore.UsageReportDays)
	for i := range days {
		day := now.AddDate(0, 0, i-len(days)+1)
		days[i] = projectstore.DayCost{Day: day.Format("2006-01-02")}
	}
	days[len(days)-1] = projectstore.DayCost{Day: days[len(days)-1].Day, Requests: 40, CostUSD: 12.5}
	days[len(days)-3] = projectstore.DayCost{Day: days[len(days)-3].Day, Requests: 10, CostUSD: 2.5}
	return projectstore.UsageReport{
		Requests: 50, CostUSD: 15, UnknownCost: 2, First: now.AddDate(0, 0, -2).UnixNano(), Last: now.UnixNano(),
		Models: []projectstore.ModelCost{
			{ModelID: "claude-opus-5-5", ProviderID: "proxy", Requests: 30, InputTokens: 4_200_000, CachedTokens: 3_900_000, OutputTokens: 52_000, CostUSD: 12},
			{ModelID: "deepseek-v4.1-flash", Requests: 20, InputTokens: 900_000, OutputTokens: 31_000, CostUSD: 3},
		},
		Days:     days,
		Sessions: []projectstore.SessionCost{{SessionID: "a", Requests: 50, CostUSD: 15}},
	}
}

// Overview shows the cost of this agent, today, the last seven days and
// the workspace, a daily chart and a table by model with lined-up columns.
func TestOverviewShowsCostTilesChartAndModels(t *testing.T) {
	now := time.Now()
	overview := NewOverview(ui.NewTokenSet(theme.DefaultDark()))
	overview.now = func() time.Time { return now }
	overview.SetData(OverviewData{Report: usageReport(now), Session: SessionSpend{Cost: statuscenter.CostValue{USD: 167.11, Known: true}, Requests: 1110}, Read: now})
	screen := paint(t, overview, 140, 40)
	for _, want := range []string{"This agent", "$167.11", "1,110 requests", "Today", "$12.50", "Last 7 days", "$15.00", "This workspace", "Cost per day", "highest $12.50", "today", "By model", "claude-opus-5-5", "4.2M", "3.9M", "$12.00", "80%", "2 requests had no known price"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("Overview is missing %q:\n%s", want, screen)
		}
	}
	if !strings.ContainsAny(screen, "▁▂▃▄▅▆▇█") {
		t.Fatalf("the daily chart has no bars:\n%s", screen)
	}
	// The narrow layout keeps every number and drops columns, not models.
	narrow := paint(t, overview, 62, 40)
	for _, want := range []string{"$167.11", "claude-opus-5-5", "$12.00"} {
		if !strings.Contains(narrow, want) {
			t.Fatalf("narrow Overview is missing %q:\n%s", want, narrow)
		}
	}
}

func TestOverviewDistinguishesUnpricedAndFreeSessions(t *testing.T) {
	now := time.Now()
	overview := NewOverview(ui.NewTokenSet(theme.DefaultDark()))
	for _, test := range []struct {
		cost   statuscenter.CostValue
		want   []string
		absent []string
	}{
		{statuscenter.CostValue{}, []string{"No price", "2 requests"}, []string{"$0.00", "$?", "Cost unavailable"}},
		{statuscenter.CostValue{USD: 1.5}, []string{"≥$1.50", "have no price"}, []string{"priced"}},
		{statuscenter.CostValue{Known: true}, []string{"$0.00", "2 requests"}, []string{"$?", "No price"}},
	} {
		overview.SetData(OverviewData{
			Report: usageReport(now), Session: SessionSpend{Cost: test.cost, Requests: 2},
		})
		got := paint(t, overview, 62, 28)
		for _, want := range test.want {
			if !strings.Contains(got, want) {
				t.Fatalf("session cost should show %q:\n%s", want, got)
			}
		}
		for _, absent := range test.absent {
			if strings.Contains(got, absent) {
				t.Fatalf("session cost must not show %q:\n%s", absent, got)
			}
		}
	}
}

// A refresh keeps the totals and the reader's place: the page does not
// collapse to its loading message or jump back to its top while the core
// reads, and its heading says it is updating.
func TestOverviewRefreshKeepsTotalsAndScroll(t *testing.T) {
	now := time.Now()
	overview := NewOverview(ui.NewTokenSet(theme.DefaultDark()))
	overview.now = func() time.Time { return now }
	data := OverviewData{Report: usageReport(now), Read: now}
	overview.SetData(data)
	host := ui.NewHost(theme.DefaultDark(), overview)
	host.Resize(100, 12)
	host.MarkLayout()
	host.Layout()
	refresh := overview.refresh.Bounds()
	if refresh.Empty() || refresh.X+refresh.W != 99 || host.HitTest(98, 0) != overviewRefreshID {
		t.Fatalf("Refresh does not meet the track: %v", refresh)
	}
	for _, point := range [][2]int{{98, 0}, {10, 5}} {
		host.Handle(tea.MouseWheelMsg{X: point[0], Y: point[1], Button: tea.MouseWheelDown})
		host.Layout()
	}
	scrolled := overview.scroll.model.Offset()
	if scrolled != 6 || !overview.refresh.Bounds().Empty() {
		t.Fatalf("wheel over Refresh and the page: offset=%d button=%v", scrolled, overview.refresh.Bounds())
	}
	data.Loading = true
	overview.SetData(data)
	screen := paint(t, overview, 100, 12)
	if overview.scroll.model.Offset() != scrolled {
		t.Fatalf("a refresh moved the page from row %d to row %d", scrolled, overview.scroll.model.Offset())
	}
	if strings.Contains(screen, "Reading the cost") || !strings.ContainsAny(screen, "▁▂▃▄▅▆▇█") {
		t.Fatalf("a refresh replaced the totals with the loading message:\n%s", screen)
	}
	overview.scroll.model.ScrollTo(0)
	if top := paint(t, overview, 100, 12); !strings.Contains(top, "· updating…") {
		t.Fatalf("the heading does not say the totals are updating:\n%s", top)
	}
	overview.scroll.model.ScrollTo(scrolled)
	data.Loading = false
	overview.SetData(data)
	paint(t, overview, 100, 12)
	if overview.scroll.model.Offset() != scrolled {
		t.Fatalf("the refreshed totals moved the page from row %d to row %d", scrolled, overview.scroll.model.Offset())
	}
}

// The workspace tile counts agents, else requests, never "0 agents",
// and drops the start date before it truncates.
func TestOverviewWorkspaceTileFitsItsDetail(t *testing.T) {
	now := time.Now()
	overview := NewOverview(ui.NewTokenSet(theme.DefaultDark()))
	overview.now = func() time.Time { return now }
	report := usageReport(now)
	since := "since " + Day(time.Unix(0, report.First), now)
	overview.SetData(OverviewData{Report: report, Read: now})
	if wide := paint(t, overview, 140, 40); !strings.Contains(wide, "1 agent "+since) {
		t.Fatalf("wide workspace tile lacks its sessions and start:\n%s", wide)
	}
	if narrow := paint(t, overview, 84, 40); !strings.Contains(narrow, "1 agent") || strings.Contains(narrow, "…") {
		t.Fatalf("narrow workspace tile must drop the date, not truncate:\n%s", narrow)
	}
	report.Sessions = nil
	overview.SetData(OverviewData{Report: report, Read: now})
	if screen := paint(t, overview, 140, 40); strings.Contains(screen, "0 agents") || !strings.Contains(screen, "50 requests "+since) {
		t.Fatalf("a report without sessions counts requests:\n%s", screen)
	}
}

func TestOverviewSaysWhyTotalsAreMissing(t *testing.T) {
	overview := NewOverview(ui.NewTokenSet(theme.DefaultDark()))
	if screen := paint(t, overview, 100, 12); !strings.Contains(screen, "Reading the cost of every agent") {
		t.Fatalf("loading:\n%s", screen)
	}
	overview.SetData(OverviewData{Problem: "Crude cannot read the cost of this workspace: disk is busy"})
	if screen := paint(t, overview, 100, 12); !strings.Contains(screen, "disk is busy") || strings.Contains(screen, "$0.00") {
		t.Fatalf("a failed read must not look like zero cost:\n%s", screen)
	}
}

// Storage names what holds the space, with sizes, dates and only the
// cleanups that can run now.
func TestStorageShowsCategoriesAndCleanups(t *testing.T) {
	now := time.Now()
	storage := NewStorage(ui.NewTokenSet(theme.DefaultDark()))
	storage.now = func() time.Time { return now }
	storage.SetData(StorageData{Read: now, Report: projectstore.StorageReport{Bytes: 5 << 30, Categories: []projectstore.StorageCategory{
		{ID: projectstore.StorageSessions, Bytes: 3 << 30, Items: 72, Oldest: now.AddDate(0, -2, 0).UnixNano(), Newest: now.UnixNano()},
		{ID: projectstore.StorageSubagents, Bytes: 500 << 20, Items: 140},
		{ID: projectstore.StorageTemporary, Bytes: 226 << 20, Items: 50, Reclaimable: 200 << 20},
		{ID: projectstore.StorageHistory, Bytes: 213 << 20},
		{ID: projectstore.StorageWorktrees, Bytes: 1 << 30, Items: 2},
		{ID: projectstore.StorageIndex, Bytes: 75 << 20},
		{ID: projectstore.StorageOther},
	}}})
	screen := paint(t, storage, 140, 30)
	for _, want := range []string{"Crude keeps 5 GB for this workspace", "Agents", "3 GB", "72 agents", "Temporary files", "200 MB in closed agents can be removed", "Remove…", "Local History", "Clean up…", "Worktrees", "Remove finished…", "Workspace index", "Measure again"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("Storage is missing %q:\n%s", want, screen)
		}
	}
	if bar := strings.Split(screen, "\n")[2]; bar != strings.Repeat("█", 140) {
		t.Fatalf("the size bar does not fill its row:\n%s", screen)
	}
	result := storage.HandleAction(ui.EventContext{}, ui.Action{ID: ActionCleanup + ":" + projectstore.StorageTemporary})
	if result.Action == nil || result.Action.ID != ActionCleanup || result.Action.Payload != projectstore.StorageTemporary {
		t.Fatalf("cleanup intent = %+v", result.Action)
	}
	// While a cleanup runs, every action waits.
	data := storage.Data()
	data.Busy = projectstore.StorageTemporary
	storage.SetData(data)
	if !strings.Contains(paint(t, storage, 140, 30), "Working…") {
		t.Fatal("a running cleanup is not shown")
	}
}

func TestCompactReportsKeepActionsBesideTheTrack(t *testing.T) {
	tokens := ui.NewTokenSet(theme.DefaultDark())
	o := NewOverview(tokens)
	now := time.Now()
	o.SetData(OverviewData{Report: usageReport(now), Read: now})
	s := NewStorage(tokens)
	s.SetData(StorageData{Read: now, Report: projectstore.StorageReport{Bytes: 3 << 30, Categories: []projectstore.StorageCategory{
		{ID: projectstore.StorageTemporary, Bytes: 2 << 30, Reclaimable: 1 << 30},
		{ID: projectstore.StorageHistory, Bytes: 1 << 30},
		{ID: projectstore.StorageWorktrees, Bytes: 1 << 30},
	}}})
	narrow := strings.Join(strings.Fields(paint(t, s, 40, 24)), " ")
	if !strings.Contains(narrow, "Open agents keep 1 GB.") {
		t.Fatalf("the compact cleanup explanation is clipped: %s", narrow)
	}
	for _, w := range []int{20, 32, 40, 52, 94} {
		header := strings.Split(paint(t, o, w, 7), "\n")[:2]
		if !strings.HasPrefix(header[0], "Cost and use") || !strings.Contains(strings.Join(header, "\n"), "[ Refresh ]") {
			t.Errorf("overview heading at %d: %v", w, header)
		}
		h := ui.NewHost(theme.DefaultDark(), s)
		h.Resize(w, 7)
		h.Layout()
		s.scroll.model.ScrollTo(0)
		h.MarkLayout()
		h.Layout()
		seen := map[*ui.Button]bool{}
		for {
			buf := surface.NewCellBuffer(w, 7)
			h.Paint(buf)
			for _, b := range s.buttons() {
				r := b.Bounds()
				if r.Empty() {
					continue
				}
				if r.X+r.W != w-1 || h.HitTest(w-2, r.Y) != b.ID() || buf.Get(w-2, r.Y).Char != ']' {
					t.Fatalf("%s does not meet the track at %d: %v", b.ID(), w, r)
				}
				seen[b] = true
			}
			if s.scroll.model.Offset() == s.scroll.model.MaxOffset() {
				break
			}
			before := s.scroll.model.Offset()
			h.Handle(tea.MouseWheelMsg{X: 1, Y: 4, Button: tea.MouseWheelDown})
			h.Layout()
			if s.scroll.model.Offset() <= before {
				t.Fatal("scrolling did not advance")
			}
		}
		if len(seen) != 4 {
			t.Errorf("only %d of 4 Storage actions reachable at width %d", len(seen), w)
		}
	}
}

func TestOverviewEndSurvivesScrollbarReflow(t *testing.T) {
	now := time.Now()
	o := NewOverview(ui.NewTokenSet(theme.DefaultDark()))
	report := usageReport(now)
	report.Unreadable = 1
	o.SetData(OverviewData{Report: report, Read: now})
	h := ui.NewHost(theme.DefaultDark(), o)
	// The track changes the tile grid from four columns to two.
	h.Resize(78, 10)
	h.Layout()
	h.Focus(OverviewID)
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	h.Layout()
	buf := surface.NewCellBuffer(78, 10)
	h.Paint(buf)
	var last strings.Builder
	for x := range 77 {
		last.WriteRune(buf.Get(x, 9).Char)
	}
	if !strings.Contains(last.String(), "Crude could not read") {
		t.Fatalf("the last note is unreachable: %q", last.String())
	}
}

// A new hub shows Notices, so an entry point that does not name a page
// opens the workspace notices first.
func TestNewHubShowsNoticesByDefault(t *testing.T) {
	tokens := ui.NewTokenSet(theme.DefaultDark())
	hub := New(tokens, map[Tab]ui.Component{
		TabNotices: ui.NewButton("notices-page", "Notices page", "noop"),
		TabAgents:  ui.NewButton("agents-page", "Agents page", "noop"),
	})
	if got := hub.Active(); got != TabNotices {
		t.Fatalf("new hub shows %q, want %q", got, TabNotices)
	}
	screen := paint(t, hub, 100, 12)
	if !strings.Contains(screen, "Notices page") || strings.Contains(screen, "Agents page") || strings.Contains(screen, "Tabs page") {
		t.Fatalf("new hub does not paint the Notices page:\n%s", screen)
	}
}

func TestWorkspaceUnsavedLink(t *testing.T) {
	for width, label := range map[int]string{32: "Unsaved documents (12)", 70: "Unsaved (12)", 150: "Unsaved documents (12)"} {
		tokens := ui.NewTokenSet(theme.DefaultDark())
		hub := New(tokens, map[Tab]ui.Component{
			TabNotices: ui.NewButton("notices-page", "Notices page", "noop"),
			TabAgents:  ui.NewButton("agents-page", "Agents page", "noop"),
		})
		host := ui.NewHost(theme.DefaultDark(), hub)
		hub.SetFocusHandler(host.Focus, host.Focused)
		hub.SetDockHeaderInset(9)
		hub.SetUnsavedCount(12)
		host.Resize(width, 9)
		for _, tab := range []Tab{TabNotices, TabAgents} {
			hub.SetActive(tab)
			host.MarkLayout()
			host.Layout()
			screen := hostText(host, width, 9)
			link := hub.unsaved.Bounds()
			if !strings.Contains(screen, label) || link.Y >= hub.Page(tab).Bounds().Y ||
				(link.Y == 0 && (link.X < hub.strip.Bounds().W || link.X+link.W > width-9)) {
				t.Fatalf("misplaced link at %d columns:\n%s", width, screen)
			}
		}
		host.Focus(StripID)
		host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
		if result.Action == nil || result.Action.ID != ActionUnsaved {
			t.Fatalf("Tab and Enter did not open unsaved documents: %+v", result)
		}
		hub.SetUnsavedCount(0)
		host.MarkLayout()
		host.Layout()
		if host.Focused() != StripID || !hub.unsaved.Bounds().Empty() || strings.Contains(hostText(host, width, 9), "Unsaved") {
			t.Fatal("the hidden link retained focus or space")
		}
	}
}

// The strip switches pages and reports the shown page.
func TestHubSwitchesPagesFromItsStrip(t *testing.T) {
	tokens := ui.NewTokenSet(theme.DefaultDark())
	overview, storage := NewOverview(tokens), NewStorage(tokens)
	hub := New(tokens, map[Tab]ui.Component{TabOverview: overview, TabStorage: storage})
	hub.SetActive(TabOverview)
	screen := paint(t, hub, 140, 20)
	if strings.Contains(screen, "Tabs") || hub.Page(Tab("tabs")) != nil {
		t.Fatalf("retired page remains reachable:\n%s", screen)
	}
	for _, want := range []string{"Overview", "Agents", "Local History", "Storage", "Cost and use"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("hub is missing %q:\n%s", want, screen)
		}
	}
	result := hub.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: string(TabStorage)})
	if hub.Active() != TabStorage || result.Action == nil || result.Action.ID != ActionTab || result.Action.Payload != TabStorage {
		t.Fatalf("switch result = %+v, active %s", result.Action, hub.Active())
	}
	if screen = paint(t, hub, 140, 20); !strings.Contains(screen, "Measuring the saved data") {
		t.Fatalf("Storage page:\n%s", screen)
	}
	if narrow := paint(t, hub, 60, 20); !strings.Contains(narrow, "Storage") || !strings.Contains(narrow, "Measuring") {
		t.Fatalf("the strip or page is lost at 60 columns:\n%s", narrow)
	}
}

// Scroll the real shared strip at phone width. Every page remains reachable
// and none of the strip or page controls duplicate the rail's Errand action.
func TestWorkspaceStripNavigatesEveryPageAtPhoneWidth(t *testing.T) {
	tokens := ui.NewTokenSet(theme.DefaultDark())
	pages := map[Tab]ui.Component{}
	for _, tab := range Tabs {
		pages[tab] = ui.NewButton(ui.ComponentID(tab)+"-page", string(tab), "noop")
	}
	hub := New(tokens, pages)
	host := ui.NewHost(theme.DefaultDark(), hub)
	host.Resize(36, 12)
	host.Layout()
	host.Focus(StripID)
	for _, tab := range Tabs {
		if hub.Active() != tab {
			t.Fatalf("cannot reach %s, selected %s", tab, hub.Active())
		}
		if _, ok := host.ScreenRect("workspace-hub/errand"); ok {
			t.Fatal("duplicate Errand control")
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
		host.Layout()
	}
}

func TestStorageIconColumn(t *testing.T) {
	for _, nerd := range []bool{true, false} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		storage := NewStorage(ui.NewTokenSet(th))
		storage.SetData(StorageData{Report: projectstore.StorageReport{Bytes: 20, Categories: []projectstore.StorageCategory{
			{ID: projectstore.StorageSessions, Bytes: 10, Items: 2}, {ID: projectstore.StorageWorktrees, Bytes: 10, Items: 1},
		}}})
		text := paint(t, storage, 96, 20)
		icon := categories[projectstore.StorageSessions].icon.ForFont(nerd)
		if !strings.Contains(text, ui.IconText(icon, "Agents")) {
			t.Errorf("Storage lacks %q", ui.IconText(icon, "Agents"))
		}
		col := rendering.VisibleWidth(ui.IconText(icon, ""))
		for _, label := range []string{"Agents", "2 agents", "Worktrees"} {
			before, _, ok := strings.Cut(text, label)
			if !ok || rendering.VisibleWidth(before[strings.LastIndexByte(before, '\n')+1:]) != col {
				t.Errorf("%q not at column %d", label, col)
			}
		}
	}
}

// An amount without a price is not zero, and a workspace without requests has
// one sentence in place of empty tiles and an empty chart.
func TestOverviewNeverShowsAnUnknownCostAsZero(t *testing.T) {
	now := time.Now()
	overview := NewOverview(ui.NewTokenSet(theme.DefaultDark()))
	overview.now = func() time.Time { return now }
	report := usageReport(now)
	report.CostUSD, report.UnknownCost = 0, report.Requests
	for i := range report.Days {
		report.Days[i].CostUSD = 0
	}
	for i := range report.Models {
		report.Models[i].CostUSD = 0
	}
	overview.SetData(OverviewData{Report: report, Read: now})
	if screen := paint(t, overview, 140, 40); strings.Contains(screen, "$0.00") || !strings.Contains(screen, "No price") || strings.Contains(screen, "Share of cost") {
		t.Fatalf("a missing price reads as a cost:\n%s", screen)
	}
	report = projectstore.UsageReport{Days: report.Days}
	for i := range report.Days {
		report.Days[i].Requests = 0
	}
	overview.SetData(OverviewData{Report: report, Read: now})
	if screen := paint(t, overview, 140, 40); strings.Contains(screen, "Today") || strings.Contains(screen, "By model") || !strings.Contains(screen, "No model requests are recorded") {
		t.Fatalf("an unused workspace shows empty parts:\n%s", screen)
	}
}
