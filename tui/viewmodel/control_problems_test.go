package viewmodel

import (
	"encoding/json"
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
				Evidence: insight.Provisional, Limited: true, Note: "Out of date"},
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
	report, err := p.collect(t.Context(), inspect.Request{View: "problems", Filter: "RULE1"})
	if err != nil || len(report.Records) != 1 {
		t.Fatalf("read did not preserve the captured model: %+v (%v)", report, err)
	}
	var row problemReadRow
	if err := json.Unmarshal(report.Records[0].Value, &row); err != nil {
		t.Fatal(err)
	}
	if row.Path != "one.go" || row.Line != 4 || row.Column != 2 || row.Evidence != "out_of_date" ||
		row.Code != "rule1" || !row.Limited || row.Severity != "warning" {
		t.Fatalf("old or limited evidence lost its qualification: %+v", row)
	}
	report, err = p.collect(t.Context(), inspect.Request{View: "problems", Filter: "two.go"})
	if err != nil || len(report.Records) != 1 || !strings.Contains(string(report.Records[0].Value), `"evidence":"provisional"`) {
		t.Fatalf("provisional evidence was presented as current: %+v (%v)", report, err)
	}
	report, err = p.collect(t.Context(), inspect.Request{View: "analysis"})
	if err != nil || len(report.Records) != 1 || string(report.Records[0].Value) != `"fixture: 3 unchecked"` ||
		!strings.Contains(string(report.Source), `"some_checks_seen":false`) {
		t.Fatalf("missing check did not remain visible: %+v (%v)", report, err)
	}
}
