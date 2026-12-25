package backgroundjobs

import (
	"strings"
	"testing"
	"time"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/command"
)

func TestBackgroundJobsUsesAvailableWidthForHandle(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for _, width := range []int{120, 160} {
		screen := New(theme.DefaultDark())
		screen.SetJobs([]Job{{
			Handle: "workspace-test-suite-long-handle", Command: "go test ./...", Status: "running", StartedAt: now.Add(-time.Minute),
		}}, now)
		host := ui.NewHost(theme.DefaultDark(), screen)
		host.Resize(width, 8)
		buffer := surface.NewCellBuffer(width, 8)
		host.Paint(buffer)
		painted := bufferText(buffer)
		for _, text := range []string{"[workspace-test-suite-long-handle]", "go test ./..."} {
			if !strings.Contains(painted, text) {
				t.Errorf("width=%d truncates %q despite spare space:\n%s", width, text, painted)
			}
		}
	}
}

func TestBackgroundJobsUsesWholeSecondHumanDurations(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		duration time.Duration
		want     string
	}{
		{250 * time.Millisecond, "<1s"},
		{5*time.Second + 950*time.Millisecond, "5s"},
		{2*time.Minute + 5*time.Second, "2m 05s"},
		{time.Hour + 3*time.Minute + 9*time.Second, "1h 03m 09s"},
		{25*time.Hour + 3*time.Minute + 9*time.Second, "25h 03m 09s"},
	} {
		screen := New(theme.DefaultDark())
		screen.SetJobs([]Job{{Handle: "build", Command: "true", Status: "completed", Duration: test.duration, EndedAt: now}}, now)
		host := ui.NewHost(theme.DefaultDark(), screen)
		host.Resize(120, 8)
		buffer := surface.NewCellBuffer(120, 8)
		host.Paint(buffer)
		if painted := bufferText(buffer); !strings.Contains(painted, test.want) {
			t.Errorf("duration=%s missing %q:\n%s", test.duration, test.want, painted)
		}
	}
}

// The reported deck: a job laid out at 0s kept a TIME column for "0s", so a
// minute later the row showed "4m …" beside empty space.
func TestRunningTimeStaysWholeAsItGrows(t *testing.T) {
	start := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for _, width := range []int{68, 80, 120, 160} {
		s := New(theme.DefaultDark())
		s.SetJobs([]Job{{Handle: "ifevariants", Command: `bash "$CRUDE_TEMP_DIR/blank/variants.sh"`, Status: "running", StartedAt: start}}, start)
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(width, 6)
		stop := -1
		for _, step := range []struct {
			age  time.Duration
			want string
		}{
			{0, "0s"}, {59 * time.Second, "59s"}, {time.Minute, "1m 00s"}, {4*time.Minute + 3*time.Second, "4m 03s"},
			{59*time.Minute + 59*time.Second, "59m 59s"}, {time.Hour, "1h 00m 00s"}, {26 * time.Hour, "26h 00m 00s"},
		} {
			s.Refresh(start.Add(step.age))
			if s.TimeOutgrown() {
				host.MarkLayout()
			}
			buf := surface.NewCellBuffer(width, 6)
			host.Paint(buf)
			lines := strings.Split(bufferText(buf), "\n")
			row := lines[s.rowStart]
			if !strings.Contains(row, step.want) {
				t.Fatalf("width=%d age=%s: the time is not whole:\n%s\n%s", width, step.age, lines[0], row)
			}
			if s.TimeOutgrown() {
				t.Fatalf("width=%d age=%s: a new layout did not fit the time", width, step.age)
			}
			if step.age < time.Hour {
				if stop >= 0 && s.columns.terminateX != stop {
					t.Fatalf("width=%d age=%s: Stop moved from %d to %d", width, step.age, stop, s.columns.terminateX)
				}
				stop = s.columns.terminateX
			}
		}
	}
}

// A long job name gives up its cells before the time does.
func TestLongJobNameShortensBeforeTime(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for width := 40; width <= 100; width++ {
		s := New(theme.DefaultDark())
		s.SetJobs([]Job{{Handle: "ifevariants", Command: `bash "$CRUDE_TEMP_DIR/blank/variants.sh"`, Status: "running", StartedAt: now.Add(-243 * time.Second)}}, now)
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(width, 6)
		buf := surface.NewCellBuffer(width, 6)
		host.Paint(buf)
		if c := s.columns; c.durationW == 0 && c.commandW-jobShort >= ui.TableMinGap+len("4m 03s") {
			t.Fatalf("width=%d: the time was dropped while the job name kept %d cells:\n%s", width, c.commandW, bufferText(buf))
		}
		if row := strings.Split(bufferText(buf), "\n")[s.rowStart]; s.columns.durationW > 0 && !strings.Contains(row, "4m 03s") {
			t.Fatalf("width=%d: the time was cut: %s", width, row)
		}
	}
}

func TestMixedJobsLeadWithWorkAndKeepControlsAligned(t *testing.T) {
	now := time.Now()
	for _, width := range []int{68, 80, 120, 160} {
		s := New(theme.DefaultDark())
		s.SetJobs([]Job{{Handle: "tests", Command: "go test ./...", Status: "running", StartedAt: now}, {TaskID: "mcp", Handle: "auto-1", Command: "Desktop tools", Status: "running", Progress: command.Progress{Phase: "Connecting"}, StartedAt: now.Add(time.Second)}, {TaskID: "skill", Handle: "auto-2", Command: "Review guide", Status: "running", Progress: command.Progress{Phase: "Downloading skill", Current: 37, Total: 100}, StartedAt: now.Add(2 * time.Second)}, {Handle: "previous", Command: "go vet", Status: "failed", Error: "exit status 1", EndedAt: now, StartedAt: now.Add(3 * time.Second)}}, now)
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(width, 10)
		buf := surface.NewCellBuffer(width, 10)
		host.Paint(buf)
		lines := strings.Split(bufferText(buf), "\n")
		header := lines[0]
		if !strings.Contains(header, "JOB") || strings.Index(header, "STATUS") <= strings.Index(header, "JOB") || strings.Contains(header, "COMMAND") || strings.Contains(header, "PID") || strings.Contains(header, "EXIT") {
			t.Fatal(header)
		}
		for i, want := range []string{"go test ./...", "Desktop tools", "Review guide", "go vet"} {
			row := lines[i+2]
			if !strings.Contains(row, want) || rendering.VisibleWidth(strings.SplitN(row, "Output", 2)[0]) != rendering.VisibleWidth(strings.SplitN(lines[2], "Output", 2)[0]) {
				t.Fatalf("%d: %s", width, row)
			}
		}
		if !strings.Contains(lines[4], "37%") || strings.Contains(lines[3], "%") || strings.Contains(lines[5], "Stop") {
			t.Fatalf("%d: %s", width, bufferText(buf))
		}
	}
}

// The reported deck: a failed activation whose short name kept a wide JOB
// column while the error that explains it was cut after 34 cells. Widths are
// decided from every visible row together, so each column has one position
// for the whole table, the error gets what it needs and the name takes all
// that is left.
func TestColumnsShareWidthAcrossAllVisibleRows(t *testing.T) {
	now := time.Now()
	failure := "server exited before it answered: Error: Missing command.\nserver stderr (tail):\nInstalled 84 packages\nError: Missing command."
	jobs := []Job{
		{Handle: "tests", Command: "go test ./...", Status: "running", StartedAt: now.Add(-time.Minute)},
		{TaskID: "mcp", Handle: "auto-2", Command: "Fixture server", Status: "running", Progress: command.Progress{Phase: "Connecting"}, StartedAt: now.Add(-30 * time.Second)},
		{TaskID: "use", Handle: "auto-1", Command: "Windows computer use", Status: "failed", Error: failure, StartedAt: now.Add(-44 * time.Second), EndedAt: now, Duration: 44 * time.Second},
	}
	for _, width := range []int{80, 134, 160} {
		s := New(theme.DefaultDark())
		s.SetJobs(jobs, now)
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(width, 9)
		buf := surface.NewCellBuffer(width, 9)
		host.Paint(buf)
		lines := strings.Split(bufferText(buf), "\n")
		header := lines[0]
		statusAt := strings.Index(header, "STATUS")
		jobAt := strings.Index(header, "JOB")
		// The name column takes the spare width, and only that: the error keeps
		// what it needs, and the table ends at the right margin.
		if room := statusAt - jobAt - ui.TableMinGap; room < rendering.VisibleWidth("Windows computer use") {
			t.Fatalf("%d: JOB has %d cells:\n%s", width, room, strings.Join(lines[:7], "\n"))
		}
		if end := rendering.VisibleWidth(strings.TrimRight(lines[2], " ")); end != width-min(2, 1+width/100) {
			t.Fatalf("%d: the table ends at %d:\n%s", width, end, strings.Join(lines[:7], "\n"))
		}
		// Rows are ordered by start time.
		for row, name := range []string{"go test ./...", "Windows computer use", "Fixture server"} {
			line := []rune(lines[2+row])
			if !strings.HasPrefix(strings.TrimSpace(string(line[jobAt:])), name) {
				t.Fatalf("%d: %q does not start under JOB: %s", width, name, string(line))
			}
			if status, want := line[statusAt], []rune{'●', ui.FirstRune(ui.ErrorIcon.ForFont(s.tokens.NerdFont()), 'x'), '◜'}[row]; status != want {
				t.Fatalf("%d: status of %q does not start under STATUS with %c: %s", width, name, want, string(line))
			}
		}
		failed := lines[3]
		if !strings.Contains(failed, ui.ErrorIcon.ForFont(s.tokens.NerdFont())+" Failed · Server exited") || strings.Contains(failed, "stderr") {
			t.Fatalf("%d: the failure summary is not its first line: %s", width, failed)
		}
		if width >= 134 && !strings.Contains(failed, "Server exited before it answered: Error: Missing command.") {
			t.Fatalf("%d: the error was cut although the row has room: %s", width, failed)
		}
		column := func(line string) int { return rendering.VisibleWidth(strings.SplitN(line, "Output", 2)[0]) }
		for _, line := range lines[3:5] {
			if column(line) != column(lines[2]) {
				t.Fatalf("%d: Output is not aligned:\n%s", width, strings.Join(lines[2:5], "\n"))
			}
		}
	}
}

// The reported deck: one short command in a wide window. The table used the
// left two thirds, and in a narrow window its buttons touched the edge.
func TestJobColumnTakesTheSpareWidth(t *testing.T) {
	now := time.Now()
	for width := 60; width <= 220; width++ {
		s := New(theme.DefaultDark())
		s.SetJobs([]Job{{Handle: "ab3", Command: "bash run.sh", Status: "running", StartedAt: now.Add(-13 * time.Second)}}, now)
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(width, 5)
		buf := surface.NewCellBuffer(width, 5)
		host.Paint(buf)
		margin := 1
		if width >= 100 {
			margin = 2
		}
		c := s.columns
		if end := c.terminateX + c.terminateW; end != width-margin {
			t.Fatalf("width=%d: Stop ends at %d:\n%s", width, end, bufferText(buf))
		}
		if width >= 110 && c.commandW < width-70 {
			t.Fatalf("width=%d: the job column has %d cells:\n%s", width, c.commandW, bufferText(buf))
		}
	}
}
