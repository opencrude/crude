package backgroundjobs

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func phoneJobs(t *testing.T, jobs []Job, now time.Time, height int) (*Screen, *ui.Host, func() []string) {
	t.Helper()
	screen := NewWorkspace(theme.DefaultDark())
	screen.SetJobs(jobs, now)
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.SetCoarsePointer(true)
	host.Resize(41, height)
	host.Layout()
	return screen, host, func() []string {
		host.MarkLayout()
		host.Layout()
		buffer := surface.NewCellBuffer(41, height)
		host.Paint(buffer)
		lines := make([]string, height)
		for y := range lines {
			var line strings.Builder
			for x := range 41 {
				line.WriteString(string(max(' ', buffer.Get(x, y).Char)))
			}
			lines[y] = line.String()
		}
		return lines
	}
}

// A phone shows a job as a touch row: a tap anywhere on it opens the output,
// Stop has its own target at the end, a long press opens the menu, and the
// list follows the finger by whole rows.
func TestPhoneJobsAreTouchRows(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var jobs []Job
	for i, name := range []string{"go test ./...", "tail -f server.go", "make release", "npm run watch"} {
		jobs = append(jobs, Job{SessionID: "s", OwnerName: "Bo", Handle: name, Command: name, Status: "running", StartedAt: now.Add(time.Duration(i-60) * time.Second)})
	}
	jobs[2].Status, jobs[2].Error, jobs[2].EndedAt, jobs[2].Duration = "failed", "exit status 2", now, 4*time.Second
	screen, host, lines := phoneJobs(t, jobs, now, 2*phonePitch+1)
	text := strings.Join(lines(), "\n")
	for _, want := range []string{"go test ./...", "Running · Bo · 1m", "tail -f server.go"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the list misses %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "make release") {
		t.Fatalf("a cut row shows:\n%s", text)
	}
	press := func(x, y int, button tea.MouseButton) ui.EventResult {
		result := host.Handle(tea.MouseClickMsg{Button: button, X: x, Y: y})
		if release := host.Handle(tea.MouseReleaseMsg{Button: button, X: x, Y: y}); result.Action == nil {
			result = release
		}
		return result
	}
	for y := phonePitch; y < 2*phonePitch; y++ {
		result := press(10, y, tea.MouseLeft)
		if request, ok := result.Action.Payload.(OutputRequest); !ok || request.Job.Command != "tail -f server.go" {
			t.Fatalf("a tap on row %d asked for %+v", y, result.Action)
		}
	}
	if request, ok := press(39, 2, tea.MouseLeft).Action.Payload.(TerminateRequest); !ok || request.Job.Command != "go test ./..." {
		t.Fatal("the button at the end of the first row does not stop its job")
	}
	if request, ok := press(10, 1, tea.MouseRight).Action.Payload.(MenuRequest); !ok || request.Job.Command != "go test ./..." {
		t.Fatal("a long press opened no menu")
	}
	screen.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventMouseWheel, Finger: true, MouseWheel: tea.MouseWheelMsg{Button: tea.MouseWheelDown}})
	if screen.first != 0 {
		t.Fatal("one row of the finger moved the list by a whole job")
	}
	for range 4 * phonePitch {
		screen.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventMouseWheel, Finger: true, MouseWheel: tea.MouseWheelMsg{Button: tea.MouseWheelDown}})
	}
	text = strings.Join(lines(), "\n")
	if !strings.Contains(text, "Failed · Exit status 2 · Bo · 4s") || !strings.Contains(text, "npm run watch") || strings.Contains(text, "tail -f") {
		t.Fatalf("the end of the list:\n%s", text)
	}
	if result := press(39, 2, tea.MouseLeft); result.Action == nil || result.Action.ID != ActionOutput {
		t.Fatal("a job that ended still has Stop")
	}
}

func TestPhoneJobsEmptyPageSaysWhatComesHere(t *testing.T) {
	_, _, lines := phoneJobs(t, nil, time.Now(), 20)
	if text := strings.Join(lines(), "\n"); !strings.Contains(text, noJobs.Title) || !strings.Contains(text, "Commands that agents leave") {
		t.Fatalf("the empty page:\n%s", text)
	}
}
