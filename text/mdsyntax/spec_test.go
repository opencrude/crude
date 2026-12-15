package mdsyntax

import (
	"encoding/json"
	"os"
	"testing"
)

type specExample struct {
	Markdown string `json:"markdown"`
	HTML     string `json:"html"`
	Example  int    `json:"example"`
	Section  string `json:"section"`
}

func loadSpec(t testing.TB) []specExample {
	t.Helper()
	data, err := os.ReadFile("testdata/commonmark_spec.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples []specExample
	if err := json.Unmarshal(data, &examples); err != nil {
		t.Fatal(err)
	}
	return examples
}

// TestCommonMarkSpec checks every example of the CommonMark specification.
func TestCommonMarkSpec(t *testing.T) {
	for _, e := range loadSpec(t) {
		got := renderHTML(Parse(e.Markdown, Options{}), e.Markdown)
		if got != e.HTML {
			t.Errorf("example %d (%s)\n--- markdown\n%q\n--- want\n%q\n--- got\n%q", e.Example, e.Section, e.Markdown, e.HTML, got)
		}
	}
}
