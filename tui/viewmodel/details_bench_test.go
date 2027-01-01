package viewmodel

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/types/conversation"
)

// Count a real fact requested on every refresh of the root chat. No counters
// or clock overrides in production, and no placeholder screen in the test.
type detailsProbe struct {
	shellport.Workspace
	reads int
}

func (p *detailsProbe) LoopsForAgent(id string) []conversation.Loop {
	p.reads++
	return p.Workspace.LoopsForAgent(id)
}

// The header also reads loops on every frame. Measure the provider at its
// actual tick boundary; check presentation separately against the deadline.
func (p *detailsProbe) tick(app *App, now time.Time) (int, tea.Cmd) {
	before := p.reads
	cmd := app.tickDetails(now)
	return p.reads - before, cmd
}

func denseDetailsChat(t testing.TB) (*App, *detailsProbe, string) {
	t.Helper()
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	app.AddOrchestrator("root")
	msgs := seedBudgetSession(560, 4)
	msgs = msgs[len(msgs)-500:] // keep the heavyweight tail
	for _, msg := range msgs {
		app.appendActiveMessage(msg)
	}
	app.handleTabSwitch()
	p := &detailsProbe{Workspace: app.ws}
	app.ws = p
	t.Cleanup(func() { app.ws = p.Workspace })
	app.toggleDetails(false)
	app.View()
	settleHistory(t, app)
	if p.reads == 0 || app.details.mount == nil || app.details.mount.form != detailsDock || app.details.mount.screen.Data().Subject != "agent:root" {
		t.Fatal("dense root chat not shown beside Details")
	}
	return app, p, msgs[len(msgs)-1].InternalID
}

func TestDetailsDenseChatRefreshBudget(t *testing.T) {
	app, probe, _ := denseDetailsChat(t)
	now := app.details.next
	reads := 0
	for i := range 100 {
		n, _ := probe.tick(app, now.Add(time.Duration(i)*10*time.Millisecond))
		reads += n
		next := app.details.next
		app.forceFrame()
		app.View()
		if !app.details.next.Equal(next) {
			t.Fatal("presentation refreshed an unchanged panel")
		}
	}
	if reads != 2 {
		t.Fatalf("got %d provider reads over one second, want 2", reads)
	}
	app.closeDetails()
	reads = 0
	for i := range 6 {
		n, cmd := probe.tick(app, now.Add(time.Duration(i+1)*time.Second))
		reads += n
		if cmd != nil {
			t.Fatal("closed Details scheduled a read")
		}
		app.forceFrame()
		app.View()
	}
	if reads != 0 || app.details.mount != nil || !app.details.next.IsZero() {
		t.Fatalf("closed Details still reads chat facts: %d", reads)
	}
}

// BenchmarkDetailsDenseChat presents one invalidated assistant row beside
// the panel. The due case includes a full due refresh on every iteration;
// the warm case advances the same source between refreshes.
func BenchmarkDetailsDenseChat(b *testing.B) {
	for _, mode := range []string{"closed", "open", "due"} {
		b.Run(mode, func(b *testing.B) {
			app, probe, last := denseDetailsChat(b)
			if mode == "closed" {
				app.closeDetails()
				app.View()
				settleHistory(b, app)
			}
			renderer := app.activeMessageList()
			now := app.details.next.Add(-time.Millisecond)
			reads := 0
			b.ReportAllocs()
			for b.Loop() {
				if mode != "open" {
					now = now.Add(time.Second / 2)
				}
				n, _ := probe.tick(app, now)
				reads += n
				renderer.InvalidateItem(last)
				app.forceFrame()
				app.View()
			}
			want := 0
			if mode == "due" {
				want = b.N
			}
			if reads != want {
				b.Fatalf("%d provider reads, want %d", reads, want)
			}
			b.ReportMetric(float64(reads)/float64(b.N), "reads/op")
		})
	}
}
