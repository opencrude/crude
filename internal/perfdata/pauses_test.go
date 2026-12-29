package perfdata

import (
	"strings"
	"testing"
	"time"

	"crude/internal/metrics"
)

var pauseStart = time.Unix(1_800_000_000, 0)

func pause(series string, second int, length time.Duration, hostCPU, ownCPU float64) metrics.Event {
	return metrics.Event{At: pauseStart.Add(time.Duration(second) * time.Second), Series: series, Label: "viewmodel.TickMsg",
		Micros: length.Microseconds(), Context: &metrics.StallContext{HostCPUPercent: hostCPU, ProcessCPUPercent: ownCPU}}
}

// The Performance button was red all day, because builds of agents filled the
// CPU. A pause that Crude makes itself is red each time, however short.
func TestOnlyAFullComputerExcusesAPause(t *testing.T) {
	const ms = time.Millisecond
	quiet := func(second int, length time.Duration) metrics.Event { return pause("ui.view", second, length, 20, 8) }
	busy := func(second int, length time.Duration) metrics.Event { return pause("ui.view", second, length, 100, 8) }
	unread := quiet(1, 60*ms)
	unread.Context = nil
	for _, test := range []struct {
		name   string
		events []metrics.Event
		want   Severity
		froze  bool // Crude is the cause
		busy   bool // the computer is the cause
	}{
		{"nothing", nil, SeverityOK, false, false},
		{"one short pause", []metrics.Event{quiet(1, 34*ms)}, SeverityCrit, true, false},
		{"many pauses on a full computer", []metrics.Event{busy(1, 60*ms), busy(5, 300*ms), busy(9, 60*ms), busy(12, 900*ms)}, SeverityWarn, false, true},
		{"a very long pause on a full computer", []metrics.Event{busy(1, 1200*ms)}, SeverityCrit, true, false},
		{"Crude fills the computer", []metrics.Event{pause("ui.view", 1, 300*ms, 100, 400)}, SeverityCrit, true, false},
		{"no reading of the CPU", []metrics.Event{unread}, SeverityCrit, true, false},
		{"both causes", []metrics.Event{busy(1, 60*ms), quiet(9, 300*ms)}, SeverityCrit, true, true},
		{"blocking work", []metrics.Event{pause("ui.blocking", 1, ms, 100, 8)}, SeverityCrit, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, _ := Verdict(Attention(test.events)); got != test.want {
				t.Errorf("the footer shows %v, want %v", got, test.want)
			}
			shell := metrics.Snapshot{Taken: pauseStart, Events: test.events, Latencies: []metrics.LatencySeries{latency("ui.input", 1, 1)}}
			var froze, busy bool
			for _, f := range Diagnose(Data{Shell: shell}) {
				froze = froze || strings.HasPrefix(f.Title, "UI froze")
				busy = busy || f.Title == "Your computer is busy"
			}
			if froze != test.froze || busy != test.busy {
				t.Errorf("the dashboard shows froze=%v busy=%v, want %v %v", froze, busy, test.froze, test.busy)
			}
		})
	}
}

// Every slow reading of a full computer said that Crude was the problem.
func TestFullComputerIsTheVerdict(t *testing.T) {
	git := func(host float64) metrics.Event {
		e := pause("link.requests", 3, 4*time.Second, host, 8)
		e.Label = "files.list"
		return e
	}
	input := func(host float64) metrics.Event { return pause("ui.input", 3, 200*time.Millisecond, host, 8) }
	data := func(host float64) Data {
		return Data{Shell: metrics.Snapshot{Taken: pauseStart, UIBusyPeak: 90,
			Events: []metrics.Event{pause("ui.view", 2, 100*time.Millisecond, host, 8), input(host), git(host)},
			Latencies: []metrics.LatencySeries{latency("ui.input", 4, 200_000),
				{Meta: metrics.Meta{Name: "ui.update"}, Total: 1, Window: metrics.Summary{Count: 1, Sum: 900_000}}},
			Tables: []metrics.TableSeries{{Meta: metrics.Meta{Name: "link.requests", Warn: 100_000, Crit: 1_000_000},
				Rows: []metrics.TableRow{{Key: "files.list", Count: 1, Sum: 4_000_000, Max: 4_000_000}}}}}}
	}
	var findings []Finding
	for _, f := range Diagnose(data(99)) {
		if f.Severity >= SeverityWarn {
			findings = append(findings, f)
		}
	}
	if len(findings) < 4 {
		t.Fatalf("a full computer hid the slow readings: %+v", findings)
	}
	if sev, verdict := Verdict(findings); sev != SeverityWarn || !strings.Contains(verdict, "Your computer is busy") {
		t.Fatalf("verdict %v %q: %+v", sev, verdict, findings)
	}
	critical := 0
	for _, f := range Diagnose(data(20)) {
		if f.Severity == SeverityCrit {
			critical++
		}
	}
	// The pause, the input, the busy share and the request.
	if critical != 4 {
		t.Fatalf("a free computer shows %d of 4 critical readings", critical)
	}
}

func TestStepsOfOneSlowTurnAreOnePause(t *testing.T) {
	const ms = time.Millisecond
	d := Data{Shell: metrics.Snapshot{Taken: pauseStart, Events: []metrics.Event{pause("ui.update", 1, 60*ms, 20, 8),
		pause("ui.command.wait", 1, 70*ms, 20, 8), pause("ui.view", 1, 50*ms, 20, 8), pause("ui.view", 9, 40*ms, 20, 8)}}}
	if f := freezeFinding(d); f.Severity != SeverityCrit || f.Title != "UI froze 2× (worst 70ms)" {
		t.Fatalf("finding %+v", f)
	}
}

func TestBusyCoreNamesItsOwnComputer(t *testing.T) {
	core := metrics.Snapshot{Taken: pauseStart, Hostname: "server", Events: []metrics.Event{pause("core.actor", 1, 80*time.Millisecond, 97, 5)}}
	for shell, want := range map[string]string{"server": "Your computer is busy", "laptop": "The computer of the core is busy"} {
		if f := busyComputerFinding(Data{Shell: metrics.Snapshot{Hostname: shell}, Core: &core}, ProcessCore); f.Title != want {
			t.Errorf("shell on %s: %q, want %q", shell, f.Title, want)
		}
	}
}
