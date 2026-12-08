package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/screens/problems"
	"crude/types/insight"
	"crude/types/inspect"
)

func TestProblemsInspectionPreservesEvidenceAndCheckStatus(t *testing.T) {
	screen := problems.New(nil)
	screen.SetModel(problems.Model{
		Problems: []problems.Problem{
			{Path: "one.go", Line: 4, Col: 2, Message: "Retained warning", Severity: problems.Warning, Code: "rule1",
				Evidence: insight.Provisional, Freshness: insight.FreshOutOfDate, Limited: true, Note: "Out of date"},
			{Path: "two.go", Line: 8, Col: 3, Message: "Project hint", Severity: problems.Hint, Evidence: insight.Provisional},
		},
		Status: problems.Status{Text: "Project checks:", Progress: []string{"fixture: 3 unchecked"}},
	})
	snapshot := screen.Inspect()
	p := problemsPanelInspection{Inspection: snapshot, source: problemsPanelSource{
		Status: snapshot.Status.Text, ModelAt: snapshot.ModelAt, Visible: true,
	}}
	// The collection worker may not run until after Update replaces every row.
	screen.SetModel(problems.Model{Checked: true})
	report, err := p.collect(t.Context(), inspect.Request{View: "problems", Filter: "one.go"})
	if err != nil || len(report.Records) != 1 {
		t.Fatalf("read did not preserve the captured model: %+v (%v)", report, err)
	}
	if row := string(report.Records[0].Value); !strings.Contains(row, `"status":"Out of date"`) || strings.Contains(row, "Retained warning") || strings.Contains(row, "column") {
		t.Fatalf("superseded evidence was not reduced to file status: %s", row)
	}
	report, err = p.collect(t.Context(), inspect.Request{View: "problems", Filter: "two.go"})
	if err != nil || len(report.Records) != 1 || !strings.Contains(string(report.Records[0].Value), `"evidence":"unverified"`) {
		t.Fatalf("provisional evidence was presented as current: %+v (%v)", report, err)
	}
	report, err = p.collect(t.Context(), inspect.Request{View: "analysis"})
	if err != nil || len(report.Records) != 1 || string(report.Records[0].Value) != `"fixture: 3 unchecked"` ||
		!strings.Contains(string(report.Source), `"some_checks_seen":false`) {
		t.Fatalf("missing check did not remain visible: %+v (%v)", report, err)
	}
}
