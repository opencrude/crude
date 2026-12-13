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
	if err != nil || len(report.Records) != 2 {
		t.Fatalf("read did not preserve the captured model: %+v (%v)", report, err)
	}
	// Superseded evidence is one file status plus the last report, marked as
	// out of date; it is never presented as a current finding.
	if status := string(report.Records[0].Value); report.Records[0].Kind != "file_status" || !strings.Contains(status, `"status":"Out of date"`) {
		t.Fatalf("superseded file lost its status: %s", status)
	}
	if previous := string(report.Records[1].Value); report.Records[1].Kind != "previous_diagnostic" || !strings.Contains(previous, "Retained warning") || !strings.Contains(previous, `"evidence":"out_of_date"`) {
		t.Fatalf("superseded report was not kept as previous evidence: %s", previous)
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

// A reader keeps a file's last report while the panel waits for a new one,
// lists each waiting file once, and can triage a dense panel in one summary.
func TestProblemsReadKeepsPreviousReportAndSummarizes(t *testing.T) {
	screen := problems.New(nil)
	screen.SetModel(problems.Model{Checked: true, Problems: []problems.Problem{
		{Path: "/w/a.go", Line: 3, Col: 2, Severity: problems.Hint, Message: "for loop can be modernized", Source: "rangeint", Freshness: insight.FreshCurrent},
		{Path: "/w/a.go", Line: 9, Col: 1, Severity: problems.Hint, Message: "for loop can be modernized", Source: "rangeint", Freshness: insight.FreshCurrent},
		{Path: "/w/b.go", Line: 4, Col: 1, Severity: problems.Information, Message: "method \"x\" is unused", Source: "unusedfunc", Freshness: insight.FreshCurrent},
		{Path: "/w/c.go", Line: 7, Col: 5, Severity: problems.Hint, Message: "client.AddRoots is deprecated", Source: "deprecated", Freshness: insight.FreshRechecking, Note: "Rechecking"},
		{Path: "/w/c.go", Line: 7, Col: 9, Severity: problems.Hint, Message: "mcp.Root is deprecated", Source: "deprecated", Freshness: insight.FreshRechecking, Note: "Rechecking"},
	}})
	view := problemsPanelInspection{Inspection: screen.Inspect()}
	rows, err := view.collect(t.Context(), inspect.Request{View: "problems"})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, record := range rows.Records {
		kinds[record.Kind]++
		if record.Kind == "previous_diagnostic" {
			var row problemReadRow
			if json.Unmarshal(record.Value, &row) != nil || row.Path != "/w/c.go" || row.Evidence != string(insight.FreshRechecking) || row.Message == "" {
				t.Fatalf("previous report lost its evidence: %s", record.Value)
			}
		}
	}
	if kinds["diagnostic"] != 3 || kinds["file_status"] != 1 || kinds["previous_diagnostic"] != 2 {
		t.Fatalf("waiting file must appear once with its previous rows: %v", kinds)
	}

	summary, err := view.collect(t.Context(), inspect.Request{View: "summary"})
	if err != nil {
		t.Fatal(err)
	}
	var groups []problemSummaryGroup
	files := map[string]problemSummaryFile{}
	for _, record := range summary.Records {
		switch record.Kind {
		case "group":
			var group problemSummaryGroup
			_ = json.Unmarshal(record.Value, &group)
			groups = append(groups, group)
		case "file":
			var file problemSummaryFile
			_ = json.Unmarshal(record.Value, &file)
			files[file.Path] = file
		}
	}
	if len(groups) != 2 || groups[0].Source != "unusedfunc" || groups[1].Source != "rangeint" || groups[1].Count != 2 || groups[1].Files != 1 || len(groups[1].Examples) != 2 {
		t.Fatalf("summary groups: %+v", groups)
	}
	if files["/w/a.go"].Hints != 2 || files["/w/b.go"].Information != 1 || !files["/w/c.go"].OutOfDate || files["/w/c.go"].Previous != 2 {
		t.Fatalf("summary files: %+v", files)
	}
}
