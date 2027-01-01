package perfdata

import (
	"fmt"
	"slices"
	"strings"

	"crude/internal/metrics"
)

// Severity orders findings; the verdict is the worst one.
type Severity uint8

const (
	SeverityOK Severity = iota
	SeverityUnknown
	SeverityWarn
	SeverityCrit
)

// Finding is one diagnosed condition in plain language: what is wrong, how
// bad, and which owner to look at.
type Finding struct {
	Kind     string   `json:"kind,omitempty"` // stable rule, independent of the title or measured value
	Free     int64    `json:"-"`              // bytes available for pressure alerts
	Severity Severity `json:"severity"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	// Section is the dashboard tab holding the evidence.
	Section string `json:"section"`
}

func SeverityOf(v int64, meta metrics.Meta) Severity {
	return ThresholdSeverity(float64(v), float64(meta.Warn), float64(meta.Crit))
}

// PercentileSeverity rates a latency percentile. A percentile is its
// histogram bucket's upper bound (or the observed maximum), so the true value
// is at most p: it crosses a threshold only when p is above it. Thresholds
// usually sit on bucket bounds; comparing with >= flagged every p95 in the
// bucket below a threshold (frame handoffs of 0.5 to 1 ms read as "1.0ms").
func PercentileSeverity(p int64, meta metrics.Meta) Severity {
	switch {
	case meta.Crit > 0 && p > meta.Crit:
		return SeverityCrit
	case meta.Warn > 0 && p > meta.Warn:
		return SeverityWarn
	}
	return SeverityOK
}
func ThresholdSeverity(value, warn, crit float64) Severity {
	if crit > 0 && value >= crit {
		return SeverityCrit
	}
	if warn > 0 && value >= warn {
		return SeverityWarn
	}
	return SeverityOK
}

const (
	BusyWarn = 40
	BusyCrit = 80
)

// Diagnose turns both snapshots into ranked findings. Rules read thresholds
// from series metadata, so the owner of a series defines what is unhealthy.
func Diagnose(d Data) []Finding {
	var out []Finding
	add := func(f Finding) {
		if f.Severity > SeverityOK {
			out = append(out, f)
		}
	}
	if d.CoreErr != "" {
		add(Finding{Severity: SeverityUnknown, Title: "Core metrics unavailable", Detail: d.CoreErr, Section: SectionCore})
	}
	if len(d.Processes()) == 0 {
		add(Finding{Severity: SeverityUnknown, Title: "Measurements unavailable", Detail: "no process snapshot was supplied", Section: SectionRuntime})
	}
	for _, p := range d.Processes() {
		name, section, waiting := "ui.input", SectionUI, "Waiting for input to measure"
		if p == ProcessCore {
			name, section, waiting = "core.actor", SectionCore, "Waiting for core work to measure"
		}
		if s, ok := d.Latency(p, name); !ok || s.Window.Count == 0 {
			add(Finding{Severity: SeverityUnknown, Title: waiting, Section: section})
		}
	}
	for _, p := range d.Processes() {
		add(busyComputerFinding(d, p))
	}
	add(blockingFinding(d))
	add(freezeFinding(d))
	add(inputFinding(d))
	add(busyFinding(d))
	add(latencyFinding(d, ProcessShell, "render.flush", SectionUI, "Renderer flushes are slow",
		"compare snapshot lock time and output write time; the total alone does not identify a slow terminal"))
	add(latencyFinding(d, ProcessShell, "ui.present", SectionUI, "Frame handoff waits",
		"the UI goroutine waited to hand a frame to the renderer"))
	add(actorFinding(d))
	add(gaugePeakFinding(d, ProcessCore, "core.queue", SectionCore, "Core backlog",
		"work queued for a workspace actor; agent events and requests wait behind it"))
	add(resyncFinding(d))
	for _, name := range []string{"storage.receipts"} {
		add(latencyFinding(d, ProcessCore, name, SectionServices, "Slow durable commits",
			"each core mutation writes receipts on the workspace actor; a slow disk delays everything behind it"))
	}
	add(tableFinding(d, ProcessCore, "storage.session", SectionServices, "Slow session database writes"))
	add(tableFinding(d, ProcessShell, "link.requests", SectionCore, "Slow core requests"))
	add(tableFinding(d, ProcessCore, "core.requests", SectionCore, "Slow core work"))
	add(latencyFinding(d, ProcessShell, "link.fetch", SectionCore, "Slow change fetch",
		"turning core change notices into shell updates takes long; transcripts and status lag"))
	add(tableFinding(d, ProcessCore, "lsp.requests", SectionServices, "Slow language server"))
	add(tableFinding(d, ProcessCore, "git.commands", SectionServices, "Slow Git"))
	add(tableFinding(d, ProcessCore, "git.remote", SectionServices, "Slow Git remote"))
	add(tableFinding(d, ProcessCore, "agent.first_output", SectionAgents, "Slow model responses"))
	add(noteFinding(d, metrics.GroupLSP, SectionServices))
	add(noteFinding(d, metrics.GroupAgents, SectionAgents))
	for _, p := range d.Processes() {
		add(runtimeFinding(d, p))
	}
	for _, f := range ResourceFindings(d) {
		add(f)
	}
	slices.SortStableFunc(out, func(a, b Finding) int { return int(b.Severity) - int(a.Severity) })
	return out
}

// Verdict is the overall state and a one-line summary.
func Verdict(findings []Finding) (Severity, string) {
	if len(findings) == 0 {
		return SeverityOK, "No problems found"
	}
	worst := findings[0].Severity
	title := findings[0].Title
	for _, f := range findings {
		if f.Severity > worst {
			worst = f.Severity
			title = f.Title
		}
	}
	count := 0
	for _, f := range findings {
		if f.Severity == worst {
			count++
		}
	}
	label := "Degraded"
	if worst == SeverityUnknown {
		return worst, title
	}
	if worst == SeverityCrit {
		label = "Problems found"
	}
	if count == 1 {
		return worst, label + " · " + title
	}
	return worst, fmt.Sprintf("%s · %s and %d more", label, title, len(findings)-1)
}

func blockingFinding(d Data) Finding {
	counter, ok := d.Counter(ProcessShell, "ui.blocking")
	if !ok || counter.Window == 0 {
		return Finding{}
	}
	labels := map[string]int{}
	for _, event := range d.Shell.Events {
		if event.Series == "ui.blocking" {
			labels[event.Title+" "+event.Label]++
		}
	}
	return Finding{Kind: "blocking", Severity: SeverityCrit, Section: SectionUI,
		Title:  "The UI thread waited for " + countCalls(uint64(counter.Window)),
		Detail: "input waits while they run: " + topLabels(labels, 3)}
}

func freezeFinding(d Data) Finding {
	pauses := summarizePauses(d.Shell.Events, uiPause)
	if pauses.count == 0 {
		return Finding{}
	}
	label := pauses.worst.Label
	switch pauses.worst.Series {
	case "ui.view":
		label = "frame paint after " + label
	case "ui.command.wait":
		label = "command handoff after " + label
	}
	return Finding{Kind: "freeze", Severity: SeverityCrit, Section: SectionUI,
		Title:  fmt.Sprintf("UI froze %d× (worst %s)", pauses.count, FormatMicros(pauses.worst.Micros)),
		Detail: "longest in " + ShortKey(label)}
}

func inputFinding(d Data) Finding {
	input, ok := d.Latency(ProcessShell, "ui.input")
	if !ok || input.Window.Count == 0 {
		return Finding{}
	}
	sev := d.loadLimits(PercentileSeverity(input.Window.P95, input.Meta), ProcessShell, "", "ui.input")
	if sev == SeverityOK {
		return Finding{}
	}
	detail := "Update + paint per input"
	if wait, ok := d.Latency(ProcessShell, "ui.input.wait"); ok && wait.Window.P95 >= 4_000 {
		detail = fmt.Sprintf("input queued %s (p95) behind other UI work", FormatMicros(wait.Window.P95))
	}
	if owner := topTableKey(d, ProcessShell, "ui.messages"); owner != "" {
		detail += "; top UI consumer " + owner
	}
	return Finding{Kind: "ui.input", Severity: sev, Section: SectionUI,
		Title:  "Input latency " + FormatMicros(input.Window.P95) + " (p95)",
		Detail: detail}
}

func busyFinding(d Data) Finding {
	busy, ok := metrics.UIBusy(d.Shell)
	if !ok {
		return Finding{}
	}
	peak := busy.Peak
	sev := d.loadLimits(BusySeverity(peak), ProcessShell, "", "ui.update", "ui.view")
	if sev == SeverityOK {
		return Finding{}
	}
	detail := "work on the UI goroutine delays input"
	if owner := topTableKey(d, ProcessShell, "ui.messages"); owner != "" {
		detail = "most time in " + owner
	}
	return Finding{Kind: "ui.busy", Severity: sev, Section: SectionUI,
		Title: fmt.Sprintf("UI thread busy %.0f%% at peak", peak), Detail: detail}
}

func actorFinding(d Data) Finding {
	if d.Core != nil {
		if pauses := summarizePauses(d.Core.Events, actorPause); pauses.count > 0 {
			return Finding{Kind: "core.actor", Severity: SeverityCrit, Section: SectionCore,
				Title:  fmt.Sprintf("Workspace actor stalled %d× (worst %s)", pauses.count, FormatMicros(pauses.worst.Micros)),
				Detail: "agent events and requests waited behind " + pauses.worst.Label}
		}
	}
	return latencyFinding(d, ProcessCore, "core.actor", SectionCore, "Workspace actor is slow",
		"agent events and requests wait while each step runs")
}

func resyncFinding(d Data) Finding {
	total := uint64(0)
	if c, ok := d.Counter(ProcessCore, "core.resync"); ok {
		total += c.Window
	}
	if c, ok := d.Counter(ProcessShell, "link.resync"); ok {
		total += c.Window
	}
	if total == 0 {
		return Finding{}
	}
	return Finding{Kind: "resync", Severity: SeverityWarn, Section: SectionCore,
		Title:  fmt.Sprintf("Shell reloaded workspace snapshots %d×", total),
		Detail: "the shell fell behind the core's change stream or reconnected; each reload is a burst of work"}
}

func latencyFinding(d Data, p Process, name, section, title, detail string) Finding {
	series, ok := d.Latency(p, name)
	if !ok || series.Window.Count == 0 {
		return Finding{}
	}
	sev := d.loadLimits(PercentileSeverity(series.Window.P95, series.Meta), p, "", name)
	if sev == SeverityOK {
		return Finding{}
	}
	return Finding{Kind: name, Severity: sev, Section: section,
		Title:  fmt.Sprintf("%s: %s p95, %s max", title, FormatMicros(series.Window.P95), FormatMicros(series.Window.Max)),
		Detail: detail}
}

func gaugePeakFinding(d Data, p Process, name, section, title, detail string) Finding {
	series, ok := d.Gauge(p, name)
	if !ok {
		return Finding{}
	}
	sev := SeverityOf(series.Peak, series.Meta)
	if sev == SeverityOK {
		return Finding{}
	}
	return Finding{Kind: name, Severity: sev, Section: section,
		Title: fmt.Sprintf("%s peaked at %s", title, FormatValue(float64(series.Peak), series.Meta.Unit)), Detail: detail}
}

// aloneFactor is how far above the critical limit one call alone must be. To
// open one large chat can take a little more than a second, and that is over
// when the alarm shows.
const aloneFactor = 3

// tableFinding reports the slowest key whose worst observation crossed the
// table's thresholds.
func tableFinding(d Data, p Process, name, section, title string) Finding {
	table, ok := d.Table(p, name)
	if !ok {
		return Finding{}
	}
	// A Git request takes as long as git takes, so git's own limits judge it.
	gitLimits := table.Meta
	if commands, ok := d.Table(ProcessCore, "git.commands"); ok {
		gitLimits = commands.Meta
	}
	var worst metrics.TableRow
	sev := SeverityOK
	for _, row := range DiagnosticRows(table) {
		if row.Count == 0 {
			continue
		}
		limits := table.Meta
		if strings.HasPrefix(row.Key, "git.") {
			limits = gitLimits
		}
		mean := row.Sum / int64(row.Count)
		meanSev := SeverityOf(mean, limits)
		if row.Count == 1 && mean < aloneFactor*limits.Crit {
			meanSev = min(meanSev, SeverityWarn) // no pattern: nothing for a person to act on
		}
		rowSev := max(d.loadLimits(meanSev, p, row.Key, name), min(SeverityOf(row.Max, limits), SeverityWarn))
		if rowSev > sev || rowSev == sev && rowSev > SeverityOK && row.Max > worst.Max {
			sev, worst = rowSev, row
		}
	}
	if sev == SeverityOK {
		return Finding{}
	}
	return Finding{Kind: name, Severity: sev, Section: section,
		Title: title,
		Detail: fmt.Sprintf("%s: %s, %s average, %s worst", ShortKey(worst.Key), countCalls(worst.Count),
			FormatMicros(worst.Sum/int64(max(worst.Count, 1))), FormatMicros(worst.Max))}
}

func countCalls(count uint64) string {
	if count == 1 {
		return "1 call"
	}
	return FormatCount(float64(count)) + " calls"
}

// noteFinding surfaces explicit failures (server crashes, start failures)
// recorded by an owner.
func noteFinding(d Data, group, section string) Finding {
	var labels = map[string]int{}
	sev := SeverityOK
	title := ""
	for _, event := range d.Events() {
		if event.Group != group || event.Series != "" {
			continue
		}
		eventSev := SeverityWarn
		if event.Severity == "crit" {
			eventSev = SeverityCrit
		}
		if eventSev > sev {
			sev, title = eventSev, event.Title
		}
		labels[event.Title+": "+event.Label]++
	}
	if sev == SeverityOK {
		return Finding{}
	}
	// The title says it once.
	for label, count := range labels {
		if short, ok := strings.CutPrefix(label, title+": "); ok && short != "" {
			delete(labels, label)
			labels[short] += count
		}
	}
	return Finding{Kind: group, Severity: sev, Section: section, Title: title, Detail: topLabels(labels, 2)}
}

func runtimeFinding(d Data, p Process) Finding {
	if cpu, ok := d.Gauge(p, "runtime.cpu"); ok {
		recent := LastSet(cpu)
		if sev := SeverityOf(recent, cpu.Meta); sev > SeverityOK {
			return Finding{Kind: "runtime.cpu", Severity: sev, Section: SectionRuntime,
				Title:  fmt.Sprintf("%s CPU at %d%%", p.Label(), recent),
				Detail: "see which series grew at the same time on the other tabs"}
		}
	}
	if pause, ok := d.Gauge(p, "runtime.gc.pause"); ok {
		if sev := SeverityOf(pause.Peak, pause.Meta); sev > SeverityOK {
			return Finding{Severity: SeverityWarn, Section: SectionRuntime,
				Title:  fmt.Sprintf("%s GC pause up to %s", p.Label(), FormatMicros(pause.Peak)),
				Detail: "allocation churn; every pause also stalls that process's work"}
		}
	}
	if goroutines, ok := d.Gauge(p, "runtime.goroutines"); ok {
		first, last := goroutines.WindowFirst, goroutines.WindowLast
		if first > 0 && last-first > 500 && last > 2*first {
			return Finding{Severity: SeverityWarn, Section: SectionRuntime,
				Title:  fmt.Sprintf("%s goroutines grew %d → %d", p.Label(), first, last),
				Detail: "steady growth without matching work suggests a leak"}
		}
	}
	return Finding{}
}

func FirstSet(series metrics.GaugeSeries) int64 {
	for _, p := range series.Points {
		if p.Set {
			return p.Last
		}
	}
	return 0
}

func LastSet(series metrics.GaugeSeries) int64 {
	for _, v := range slices.Backward(series.Points) {
		if v.Set {
			return v.Last
		}
	}
	return series.Current
}

func topTableKey(d Data, p Process, name string) string {
	table, ok := d.Table(p, name)
	if !ok || len(table.Rows) == 0 {
		return ""
	}
	row := table.Rows[0]
	return fmt.Sprintf("%s (%.0f%%)", ShortKey(row.Key), TableShare(table, row)*100)
}

func topLabels(labels map[string]int, n int) string {
	type entry struct {
		label string
		count int
	}
	entries := make([]entry, 0, len(labels))
	for label, count := range labels {
		entries = append(entries, entry{strings.TrimSpace(label), count})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if a.count != b.count {
			return b.count - a.count
		}
		return strings.Compare(a.label, b.label)
	})
	parts := make([]string, 0, n)
	for i, e := range entries {
		if i == n {
			parts = append(parts, fmt.Sprintf("+%d more", len(entries)-n))
			break
		}
		if e.count > 1 {
			parts = append(parts, fmt.Sprintf("%s ×%d", e.label, e.count))
		} else {
			parts = append(parts, e.label)
		}
	}
	return strings.Join(parts, ", ")
}

// BusySeverity is shared by the headline and window finding.
func BusySeverity(percent float64) Severity {
	if percent >= BusyCrit {
		return SeverityCrit
	}
	if percent >= BusyWarn {
		return SeverityWarn
	}
	return SeverityOK
}
