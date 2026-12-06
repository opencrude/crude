package main

import (
	"slices"
	"testing"
)

func TestNoticeTextChecksWhatTheUserReadsFirst(t *testing.T) {
	findings, err := checkSource("tui/screen.go", `
package screen
func show(err error) {
	feedback.NotifyError("Could not save: " + err.Error())
	feedback.NotifyErrorDetail("Could not save the file.", err.Error())
	feedback.NotifyFailure("Could not save the file.", err)
	message.SetNotice(usertext.Join("Could not save.", "Review the error above."))
	panel.SetErrorText("Review the error above.")
	_ = statuscenter.OperationIssue{
		Title: "Could not open the folder",
		Summary: "Publication pending",
		Detail: err.Error(),
		Guidance: "Enter the path again.",
	}
}
`)
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, f := range findings {
		if f.rule != "text" {
			rules = append(rules, f.rule)
		}
	}
	want := []string{"raw-error", "filler(review the error above)", "filler(review the error above)", "internal-word(publication)"}
	if !slices.Equal(rules, want) {
		t.Fatalf("findings = %v, want %v", rules, want)
	}
}

func TestInventoryIncludesTextThatNeedsSourceReview(t *testing.T) {
	findings, err := checkSource("tui/screen.go", `
package screen
func show(summary string) {
	panel.SetNotice(summary)
	panel.SetNotice("")
}
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].rule != "computed" || findings[0].line != 4 || findings[0].text != "summary" {
		t.Fatalf("want one unresolved producer, not an empty notice: %+v", findings)
	}
}

func TestInventoryIncludesDisplayPathsWithoutGradingDiagnosticData(t *testing.T) {
	tests := []struct{ path, expression string }{
		{"tui/reader.go", `reader.SetText(err.Error())`},
		{"tui/dialog.go", `_ = ui.ActionBarButton{Label: "Copy draft text"}`},
		{"app/cli.go", `fmt.Fprintln(os.Stderr, err.Error())`},
		{"core/requests.go", `_ = rpccall.Fault(request, "unavailable", err.Error())`},
	}
	for _, tt := range tests {
		findings, err := checkSource(tt.path, "package product\nfunc show() { "+tt.expression+" }")
		if err != nil {
			t.Fatal(err)
		}
		if len(findings) != 1 || findings[0].rule != "display" {
			t.Errorf("%s: want one display candidate for review, got %v", tt.path, findings)
		}
	}
}
