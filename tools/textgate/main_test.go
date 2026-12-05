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
	want := []string{"raw-error", "filler(review the error above)", "internal-word(publication)"}
	if !slices.Equal(rules, want) {
		t.Fatalf("findings = %v, want %v", rules, want)
	}
}
