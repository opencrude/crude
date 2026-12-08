package langserver

import (
	"sync"

	"crude/insight/facts"
	"crude/types/insight"
	"crude/types/setting"
)

// diagnosticSummary derives one project summary per export revision and
// display policy. Status reads and paint never walk every result while
// nothing has changed. Its lock is a leaf: nothing is called under it.
type diagnosticSummary struct {
	mu      sync.Mutex
	detail  string
	cursor  insight.DiagnosticCursor
	enabled bool
	floor   string
	cached  bool
	value   insight.ProjectInsights
}

// note keeps why the store dropped a report, for the coverage detail.
func (d *diagnosticSummary) note(detail string) {
	d.mu.Lock()
	d.detail = detail
	d.mu.Unlock()
}

// summarize returns the summary of the exported results under settings. It
// reads the export of the manager, so it counts what the Problems panel
// counts: an old result is not a finding.
func (d *diagnosticSummary) summarize(log *facts.PathLog, settings setting.LSP) insight.ProjectInsights {
	d.mu.Lock()
	defer d.mu.Unlock()
	cursor := log.Cursor()
	if !d.cached || d.cursor != cursor || d.enabled != settings.Diagnostics || d.floor != settings.MinSeverity {
		d.value = insight.ProjectInsights{}
		summarizeDiagnosticFacts(&d.value, log, settings)
		d.cursor, d.enabled = cursor, settings.Diagnostics
		d.floor, d.cached = settings.MinSeverity, true
	}
	out := d.value
	if d.detail != "" {
		out.DiagnosticsLimited++
		out.CoverageDetail += " " + d.detail
	}
	return out
}

func summarizeDiagnosticFacts(ins *insight.ProjectInsights, log *facts.PathLog, settings setting.LSP) {
	ins.CoverageDetail = "Observed units only; project coverage and complete build context are unknown."
	counts := make(map[string]int)
	log.Range(func(_ string, batch *insight.Diagnostics) {
		if batch.Outside {
			return // not a file of this project
		}
		ins.FilesTracked++
		if batch.ID != "" {
			ins.DiagnosticsObserved++
		}
		switch batch.State {
		case insight.Stale:
			ins.DiagnosticsStale++
		case insight.Limited:
			ins.DiagnosticsLimited++
		case insight.Provisional:
			ins.DiagnosticsUnverified++
		}
		if batch.Freshness == insight.FreshRechecking {
			ins.DiagnosticsRechecking++
		}
		// Do not count unverified results, earlier inputs or the server's
		// setup among confirmed findings.
		if !batch.Counted() {
			return
		}
		affected := false
		for _, d := range batch.Diagnostics {
			if !settings.Diagnostics || !settings.SeverityAtLeast(d.Severity) {
				continue
			}
			affected = true
			switch d.Severity {
			case insight.DiagError:
				ins.Errors++
			case insight.DiagWarning:
				ins.Warnings++
			case insight.DiagInfo:
				ins.Info++
			default:
				ins.Hints++
			}
			counts[d.Message]++
		}
		if affected {
			ins.FilesAffected++
		}
	})
	top := 0
	for message, count := range counts {
		if count > top || count == top && message < ins.TopIssue {
			top, ins.TopIssue = count, message
		}
	}
	if ins.DiagnosticsObserved == 0 {
		ins.CoverageDetail = "No diagnostic publication observed; project cleanliness is unverified."
	}
}
