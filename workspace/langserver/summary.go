package langserver

import (
	"sync"

	"crude/insight/facts"
	"crude/types/insight"
	"crude/types/setting"
)

// diagnosticSummary derives one project summary per fact generation and
// display policy. Status reads and paint never re-export the entire store
// while nothing has changed. Its lock is a leaf: nothing is called under it
// except the store.
type diagnosticSummary struct {
	mu      sync.Mutex
	detail  string
	version uint64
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

// summarize returns the summary of every batch in store under settings.
func (d *diagnosticSummary) summarize(store *facts.Store, settings setting.LSP) insight.ProjectInsights {
	d.mu.Lock()
	defer d.mu.Unlock()
	version := store.Version()
	if !d.cached || d.version != version || d.enabled != settings.Diagnostics || d.floor != settings.MinSeverity {
		d.value = insight.ProjectInsights{}
		summarizeDiagnosticFacts(&d.value, diagnosticsByPath(store), settings)
		d.version, d.enabled = version, settings.Diagnostics
		d.floor, d.cached = settings.MinSeverity, true
	}
	out := d.value
	if d.detail != "" {
		out.DiagnosticsLimited++
		out.CoverageDetail += " " + d.detail
	}
	return out
}

// diagnosticsByPath returns the diagnostics of every document, keyed by path.
func diagnosticsByPath(store *facts.Store) map[string]insight.Diagnostics {
	out := make(map[string]insight.Diagnostics)
	for _, batch := range store.All() {
		out[batch.Boundary.Source.Path] = batch
	}
	return out
}

func summarizeDiagnosticFacts(ins *insight.ProjectInsights, batches map[string]insight.Diagnostics, settings setting.LSP) {
	ins.CoverageDetail = "Observed units only; project coverage and complete build context are unknown."
	counts := make(map[string]int)
	for _, batch := range batches {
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
		// A project check reports files that are not open. Its batch is bound
		// to the producer's view of the project, not to an exact text, and it
		// still counts: that is the point of checking the project.
		if !batch.HasExactSource() && !batch.FromProjectCheck() {
			continue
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
	}
	ins.FilesTracked = len(batches)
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
