package perfdash

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/metrics"
	"crude/internal/perfdata"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const gib = 1 << 30

func resourceData() Data {
	now := time.Now()
	shell := metrics.Snapshot{Taken: now, HostIdentity: "boot_id", HostBootID: "test-boot", Resources: &metrics.Resources{
		TreeComplete: true,
		System:       metrics.SystemUsage{MemoryTotal: 16 * gib, MemoryAvailable: 8 * gib, CPU: 12, CPUs: 8},
		Processes: []metrics.ProcessUsage{
			{PID: 10, CreatedMS: 100, Name: "crude", Memory: 80 << 20, CPU: 5},
			// The shell started the core, so its tree repeats the core.
			{PID: 20, CreatedMS: 200, Parent: 10, Name: "crude-core-abc123", Memory: 120 << 20, CPU: 2},
		},
	}}
	core := metrics.Snapshot{Taken: now, HostIdentity: "boot_id", HostBootID: "test-boot", Resources: &metrics.Resources{
		TreeComplete: true,
		System:       metrics.SystemUsage{MemoryTotal: 16 * gib, MemoryAvailable: 8 * gib, CPU: 12, CPUs: 8},
		Processes: []metrics.ProcessUsage{
			{PID: 20, CreatedMS: 200, Name: "crude-core-abc123", Memory: 120 << 20, CPU: 2},
			{PID: 30, CreatedMS: 300, Parent: 20, Name: "zsh", Memory: 10 << 20, CPU: 0},
			{PID: 31, CreatedMS: 310, Parent: 20, Name: "gopls", Memory: 600 << 20, CPU: 40},
		},
		Disk: &metrics.DiskUsage{Path: "/home/me/.crude", Total: 15 * gib, MeasuredAt: now,
			DeviceTotal: 1000 * gib, DeviceFree: 30 * gib,
			Parts:          []metrics.DiskPart{{Name: "Workspaces", Bytes: 13 * gib}, {Name: "Backups", Bytes: 2 * gib}},
			WorkspaceCount: 4753, WorkspaceBytes: 13 * gib, Orphaned: 4476, OrphanedBytes: 3 * gib,
			Workspaces: []metrics.WorkspaceDisk{
				{ID: "a", Project: "/home/me/crude", Bytes: 10 * gib, Sessions: 9 * gib, History: gib},
				{ID: "b", Project: "/tmp/TestOld/001", Bytes: 1 << 20, History: 1 << 20, Missing: true},
			}},
	}}
	return Data{Shell: shell, Core: &core, Fetched: now}
}

// Both processes' samples merge into one list without counting the core
// twice; started processes name who started them, largest first.
func TestResourcesMergeShellAndCore(t *testing.T) {
	views := resources(resourceData())
	if len(views) != 1 {
		t.Fatal("no resources")
	}
	view := views[0]
	var got []string
	for _, p := range view.Processes {
		got = append(got, p.Name+"/"+p.Role)
	}
	want := "crude/Shell crude-core/Core gopls/started by Core zsh/started by Core"
	if strings.Join(got, " ") != want {
		t.Fatalf("processes = %v", got)
	}
	if view.Memory != (80+120+10+600)<<20 || view.CPU != 47 {
		t.Fatalf("totals memory=%d cpu=%v", view.Memory, view.CPU)
	}
}

func TestLowDiskIsAFinding(t *testing.T) {
	findings := perfdata.ResourceFindings(perfdata.Data(resourceData()))
	if len(findings) != 1 || findings[0].Severity != SeverityWarn || findings[0].Section != SectionResources || !strings.Contains(findings[0].Detail, "30.0 GiB free of 1000.0 GiB") {
		t.Fatalf("findings = %+v", findings)
	}
}

func TestEventsExplainStackCoverage(t *testing.T) {
	d := resourceData()
	d.Shell.Events = []metrics.Event{
		{At: d.Fetched, Title: "Update", Stack: []string{"work (view.go:42)"}},
		{At: d.Fetched, Title: "Frame paint", StackNote: "The UI phase changed during stack capture."},
	}
	for _, width := range []int{44, 140} {
		screen := New(theme.DefaultDark())
		screen.SetData(d)
		screen.SetSection(SectionEvents)
		host := ui.NewHost(theme.DefaultDark(), screen)
		host.Resize(width, 18)
		buf := surface.NewCellBuffer(width, 18)
		host.Paint(buf)
		text := strings.Join(strings.Fields(paintedText(buf)), " ")
		if !strings.Contains(text, "Sample: work (view.go:42)") || !strings.Contains(text, d.Shell.Events[1].StackNote) {
			t.Fatalf("width %d: %s", width, text)
		}
	}
}

func TestDashboardUsesTheTabEdges(t *testing.T) {
	for _, width := range []int{44, 140} {
		s := New(theme.DefaultDark())
		h := ui.NewHost(theme.DefaultDark(), s)
		h.Resize(width, 12)
		h.Layout()
		if b := s.body.Bounds(); b.X != 0 || b.W != width || !s.scrollbar.Bounds().Empty() {
			t.Fatalf("idle body %v track %v at %d", b, s.scrollbar.Bounds(), width)
		}
		s.SetData(resourceData())
		s.SetSection(SectionResources)
		h.MarkLayout()
		h.Layout()
		if b, bar := s.body.Bounds(), s.scrollbar.Bounds(); b.X != 0 || b.W+bar.W != width || bar.X != b.W {
			t.Fatalf("body %v does not meet track %v at %d", b, bar, width)
		}
	}
}

func TestResourcesTabPaintsAtWideAndNarrowWidths(t *testing.T) {
	for _, width := range []int{120, 44} {
		screen := New(theme.DefaultDark())
		screen.SetData(resourceData())
		screen.SetSection(SectionResources)
		host := ui.NewHost(theme.DefaultDark(), screen)
		host.Resize(width, 40)
		buf := surface.NewCellBuffer(width, 40)
		host.Paint(buf)
		text := paintedText(buf)
		for _, want := range []string{"Crude tree memory", "Processes", "gopls", "started by Core", "Disk · ", "Largest workspaces", "folder deleted", "4,476 saved workspaces", "no longer exist"} {
			if !strings.Contains(text, want) {
				t.Fatalf("width %d lacks %q:\n%s", width, want, text)
			}
		}
		if width == 120 && (!strings.Contains(text, "600 MiB") || !strings.Contains(text, "40%") || !strings.Contains(text, "sessions 9.0 GiB")) {
			t.Fatalf("wide layout lacks values:\n%s", text)
		}
	}
}

func paintedText(buf *surface.CellBuffer) string {
	var b strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			r := buf.Get(x, y).Char
			if r == 0 {
				r = ' '
			}
			b.WriteRune(r)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// showsFigure reports whether text shows value for label: after it on its line,
// or above it in a grid.
func showsFigure(text, label, value string) bool {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		before, after, found := strings.Cut(line, label+" ")
		if !found {
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(after, " "), value) {
			return true
		}
		if column := len([]rune(before)); i > 0 && strings.HasPrefix(string([]rune(lines[i-1])[column:]), value) {
			return true
		}
	}
	return false
}

// A phone shows every figure and process in full: a list of figures, the
// diagnosis and its findings on as many lines as they need, and the context of
// a process below its name.
func TestDashboardShowsWholeTextOnAPhone(t *testing.T) {
	screen := New(theme.DefaultDark())
	screen.SetData(resourceData())
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.SetCoarsePointer(true)
	host.Resize(44, 60)
	paint := func() string {
		buf := surface.NewCellBuffer(44, 60)
		host.Paint(buf)
		return paintedText(buf)
	}
	overview := paint()
	_, verdict := Verdict(screen.Findings())
	if joined := strings.Join(strings.Fields(overview), " "); !strings.Contains(joined, verdict) || strings.Contains(overview, "…") || strings.Contains(overview, "│") {
		t.Fatalf("the overview cuts or divides its text, want %q in:\n%s", verdict, overview)
	}
	screen.SetSection(SectionResources)
	host.MarkLayout()
	if text := paint(); !strings.Contains(text, "started by Core · pid 31") || !showsFigure(text, "Crude tree memory", "810 MiB") {
		t.Fatalf("a process lost its context:\n%s", text)
	}
}

func TestResourceOwnershipInDashboardAndReport(t *testing.T) {
	for _, sample := range []string{"same boot", "different boot", "unknown boot", "incomplete tree"} {
		for _, size := range [][2]int{{160, 45}, {60, 20}, {44, 50}} {
			t.Run(fmt.Sprintf("%s/%dx%d", sample, size[0], size[1]), func(t *testing.T) {
				d := resourceData()
				// The trees have an overlapping (PID, creation time) in all cases.
				d.Shell.Hostname, d.Core.Hostname = "same-name", "same-name"
				switch sample {
				case "different boot":
					d.Core.HostBootID = "remote-boot"
				case "unknown boot":
					d.Core.HostIdentity, d.Core.HostBootID = "unknown", ""
				case "incomplete tree":
					d.Core.Resources.TreeComplete = false
				}
				screen := New(theme.DefaultDark())
				screen.SetData(d)
				host := ui.NewHost(theme.DefaultDark(), screen)
				host.Resize(size[0], size[1])
				buf := surface.NewCellBuffer(size[0], size[1])
				paint := func() string { host.Paint(buf); return paintedText(buf) }
				overview := paint()
				report := screen.Report()
				for _, reading := range []struct{ name, value string }{{"Shell memory", "80 MiB"}, {"Core memory", "120 MiB"}} {
					if !showsFigure(overview, reading.name, reading.value) || !strings.Contains(report, "| "+reading.name+" | "+reading.value+" |") {
						t.Fatalf("missing per-process %s in Overview or report", reading.name)
					}
				}
				if strings.Contains(overview, "Crude memory") || strings.Contains(report, "\n| Crude memory |") {
					t.Fatal("Overview combined the process readings")
				}
				screen.SetSection(SectionResources)
				text := paint()
				// The core tree can be below the first page at the small size.
				host.Focus(BodyID)
				host.Handle(tea.KeyPressMsg{Code: tea.KeyPgDown})
				text += paint()
				if !strings.Contains(text, "gopls") {
					t.Fatal("Resources did not list the measured child process")
				}
				coreValue := "730 MiB"
				if sample == "incomplete tree" {
					coreValue = "at least " + coreValue
				}
				for _, tree := range []struct{ owner, value string }{{"Crude", "810 MiB"}, {"Shell", "200 MiB"}, {"Core", coreValue}} {
					want := (tree.owner == "Crude") == (sample == "same boot")
					for _, marker := range []string{tree.owner + " tree memory", tree.owner + " tree CPU", "Processes · " + tree.owner} {
						if strings.Contains(text, marker) != want {
							t.Fatalf("Resources: want %q present=%v:\n%s", marker, want, text)
						}
					}
					if want && !showsFigure(text, tree.owner+" tree memory", tree.value) {
						t.Fatalf("Resources: missing %s tree total %q:\n%s", tree.owner, tree.value, text)
					}
					row := "\n| " + tree.owner + " tree memory |"
					if strings.Contains(report, row) != want || want && !strings.Contains(report, row+" "+tree.value+" |") {
						t.Fatalf("unexpected tree total for %s in report:\n%s", tree.owner, report)
					}
				}
			})
		}
	}
}

func TestDashboardAndInspectionShareFindingsAndHeadlines(t *testing.T) {
	d := resourceData()
	d.Shell.Seconds = 120
	d.Shell.Latencies = []metrics.LatencySeries{{Meta: metrics.Meta{Name: "ui.input", Warn: 10_000, Crit: 100_000}, Total: 1, Window: metrics.Summary{Count: 1, P95: 150_000, Max: 150_000}, Recent: metrics.Summary{Count: 1, P95: 150_000}}}
	// Single source compares the exact same sample consumed by inspection.
	d.Core = nil
	screen := New(theme.DefaultDark())
	screen.SetData(d)
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(120, 40)
	buf := surface.NewCellBuffer(120, 40)
	host.Paint(buf)
	text := paintedText(buf)
	result := perfdata.Analyze(d.Shell, "shell")
	if !reflect.DeepEqual(screen.Findings(), result.Findings) {
		t.Fatalf("UI findings differ from core evidence: %+v / %+v", screen.Findings(), result.Findings)
	}
	for _, want := range []string{"Input latency 150ms", "Input 150ms", "Shell memory"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing canonical reading %q:\n%s", want, text)
		}
	}
	if got := overviewTiles(d); len(got) != len(result.Headlines) {
		t.Fatalf("headlines count=%d neutral=%d", len(got), len(result.Headlines))
	} else {
		for i, tile := range got {
			h := result.Headlines[i]
			if tile.label != h.Label || tile.value != h.Value || tile.sev != h.Severity {
				t.Fatalf("headline %d differs", i)
			}
		}
	}
}

func TestUnknownCoverageIsNotPaintedAsHealthy(t *testing.T) {
	screen := New(theme.DefaultDark())
	screen.SetData(Data{Shell: metrics.Snapshot{Taken: time.Now()}})
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(100, 30)
	buf := surface.NewCellBuffer(100, 30)
	host.Paint(buf)
	text := paintedText(buf)
	if !strings.Contains(text, "Waiting for input to measure") || strings.ContainsAny(text, "?") || strings.Contains(text, "No problems found") {
		t.Fatalf("unknown evidence shown healthy:\n%s", text)
	}
}

func TestOverviewShowsEachWaitingMessageOnce(t *testing.T) {
	screen := New(theme.DefaultDark())
	snapshot := metrics.Snapshot{Taken: time.Now()}
	screen.SetData(Data{Shell: snapshot, Core: &snapshot})
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(100, 30)
	buf := surface.NewCellBuffer(100, 30)
	host.Paint(buf)
	text := paintedText(buf)
	if got := screen.body.targetAt(4, 0); got != SectionUI {
		t.Errorf("input summary opens %q, want UI", got)
	}
	for _, msg := range []string{"Waiting for input to measure", "Waiting for core work to measure"} {
		if n := strings.Count(text, msg); n != 1 {
			t.Errorf("%q appears %d times", msg, n)
		}
	}
}

func TestDashboardEmptyStatesFollowSectionAndData(t *testing.T) {
	for _, width := range []int{120, 45} {
		th := theme.DefaultDark()
		screen := New(th)
		host := ui.NewHost(th, screen)
		host.SetCoarsePointer(width == 45)
		host.Resize(width, 40)
		previous := ""
		for _, state := range []struct{ section, title, hint string }{
			{"", "Measuring memory, CPU and disk", "The first numbers come in a few seconds."},
			{SectionResources, "No resource numbers yet", "They come in a few seconds."},
			{SectionEvents, "No events", "Stalls, failures and slow calls show here."},
			{SectionUI, "No numbers yet", "Charts show here when this part of Crude does some work."},
		} {
			if state.section != "" {
				screen.SetData(Data{})
				screen.SetSection(state.section)
			}
			host.MarkLayout()
			host.Layout()
			buf := surface.NewCellBuffer(width, 40)
			host.Paint(buf)
			// Phone line-spacing marks have no text. Read only the painted graphemes.
			var words strings.Builder
			for y := range buf.Height() {
				for x := range buf.Width() {
					if content := buf.Get(x, y).Content; content != "" {
						words.WriteString(content)
					} else {
						words.WriteByte(' ')
					}
				}
				words.WriteByte(' ')
			}
			text := strings.Join(strings.Fields(words.String()), " ")
			if !strings.Contains(text, state.title) || !strings.Contains(text, state.hint) || previous != "" && strings.Contains(text, previous) {
				t.Errorf("%d %s: want %q and its hint instead of %q, got %q", width, state.section, state.title, previous, text)
			}
			previous = state.title
		}
	}
}
