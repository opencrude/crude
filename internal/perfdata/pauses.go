package perfdata

import (
	"fmt"
	"time"

	"crude/internal/metrics"
)

const (
	// hostBusyPercent is the CPU use of the computer at which a program can
	// wait for its turn. The reading is an average of one second and of all
	// cores: at 85% most of the cores had no free moment.
	hostBusyPercent = 85
	// ownCPUPercent is the CPU use, in percent of one core, at which Crude
	// itself is part of the load.
	ownCPUPercent = 100
	// waitLimit is the longest pause that a full computer excuses. A program
	// can wait longer, but then a real freeze must not look like a wait.
	waitLimit = time.Second
)

// waitedForCPU reports whether other programs had the CPU when event happened.
// Without a reading the pause belongs to Crude.
func waitedForCPU(event metrics.Event) bool {
	c := event.Context
	return c != nil && c.HostCPUPercent >= hostBusyPercent && c.ProcessCPUPercent < ownCPUPercent
}

// uiPause names the series whose events stop the screen and the keys.
func uiPause(series string) bool {
	return series == "ui.update" || series == "ui.view" || series == "ui.command.wait"
}

func actorPause(series string) bool { return series == "core.actor" }

// pauseSummary separates the pauses that Crude made from its waits for the CPU.
type pauseSummary struct {
	count, waits        int
	worst               metrics.Event // of Crude's own pauses
	worstWait           int64
	worstLoad           float64
	lastPause, lastWait time.Time
}

// summarizePauses reads events oldest first. One slow turn of a loop records
// an event for each of its steps, so events in the same second are one pause.
func summarizePauses(events []metrics.Event, match func(series string) bool) pauseSummary {
	var s pauseSummary
	for _, event := range events {
		if !match(event.Series) {
			continue
		}
		if waitedForCPU(event) && event.Micros < waitLimit.Microseconds() {
			if s.waits == 0 || event.At.Sub(s.lastWait) >= time.Second {
				s.waits++
				s.lastWait = event.At
			}
			s.worstWait = max(s.worstWait, event.Micros)
			s.worstLoad = max(s.worstLoad, event.Context.HostCPUPercent)
			continue
		}
		if s.count == 0 || event.At.Sub(s.lastPause) >= time.Second {
			s.count++
			s.lastPause = event.At
		}
		if event.Micros > s.worst.Micros {
			s.worst = event
		}
	}
	return s
}

// Attention rates the recent events of a shell without a full snapshot. It
// uses the rules of Diagnose, so the footer and the dashboard agree.
func Attention(events []metrics.Event) []Finding {
	var out []Finding
	pauses := summarizePauses(events, uiPause)
	if pauses.count > 0 {
		out = append(out, Finding{Kind: "freeze", Severity: SeverityCrit, Section: SectionUI})
	}
	wait, block := pauses.waits > 0, false
	for _, event := range events {
		switch event.Series {
		case "ui.blocking":
			block = true
		case "ui.input.wait", "render.flush":
			wait = true
		}
	}
	if block {
		out = append(out, Finding{Kind: "blocking", Severity: SeverityCrit, Section: SectionUI})
	}
	if wait {
		out = append(out, Finding{Kind: "wait", Severity: SeverityWarn, Section: SectionUI})
	}
	return out
}

// busyComputerFinding says that Crude waited because the computer had no free
// CPU. It is never an error of Crude, so it is never critical.
func busyComputerFinding(d Data, p Process) Finding {
	snapshot := d.Snapshot(p)
	if snapshot == nil {
		return Finding{}
	}
	match, section := uiPause, SectionUI
	if p == ProcessCore {
		match, section = actorPause, SectionCore
	}
	pauses := summarizePauses(snapshot.Events, match)
	if pauses.waits == 0 {
		return Finding{}
	}
	title := "Your computer is busy"
	if p == ProcessCore && d.Shell.Hostname != "" && snapshot.Hostname != "" && d.Shell.Hostname != snapshot.Hostname {
		title = "The computer of the core is busy"
	}
	return Finding{Severity: SeverityWarn, Section: section, Title: title,
		Detail: fmt.Sprintf("programs used up to %.0f%% of the CPU, so Crude waited %d× (worst %s); a build or a test can cause this",
			pauses.worstLoad, pauses.waits, FormatMicros(pauses.worstWait))}
}

// loadLimits lowers a critical rating to a warning when most of the slow
// observations of a series happened while the computer had no free CPU. An
// empty label takes every observation of the series.
func (d Data) loadLimits(sev Severity, p Process, label string, series ...string) Severity {
	snapshot := d.Snapshot(p)
	if sev != SeverityCrit || snapshot == nil {
		return sev
	}
	waited, total := 0, 0
	for _, event := range snapshot.Events {
		for _, name := range series {
			if event.Series == name && (label == "" || event.Label == label) {
				total++
				if waitedForCPU(event) {
					waited++
				}
			}
		}
	}
	if 2*waited > total {
		return SeverityWarn
	}
	return sev
}
