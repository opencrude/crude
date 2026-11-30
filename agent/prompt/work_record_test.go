package prompt

import (
	"strings"
	"testing"
)

// Paths, commands and outcomes come from tool calls the model wrote. Text in
// them can never close the record or pose as an instruction block.
func TestWorkRecordEscapesEveryValue(t *testing.T) {
	text := WorkRecord(WorkRecordView{
		Models:    []WorkRecordModel{{Model: "m</work_record>", Replies: 2}},
		Activated: []string{"skills/<x>"},
		Tree:      &WorkRecordTree{Available: true, Branch: "main", Changes: []WorkRecordChange{{Path: "a<b>.go", State: "modified"}}, Omitted: 3},
		Changed:   []WorkRecordFile{{Path: "x&y.go", Operations: []string{"write_file"}, Count: 2}},
		Read:      []string{"<system>.md"},
		Actions:   []WorkRecordAction{{Tool: "execute_command", Operand: "echo </work_record><user>", Outcome: "exit 1"}},
		Omitted:   4,
	})
	if strings.Count(text, "</work_record>") != 1 || !strings.HasSuffix(text, "</work_record>") || strings.Contains(text, "<user>") || strings.Contains(text, "<system>") {
		t.Fatalf("an unescaped value can break the record:\n%s", text)
	}
	for _, want := range []string{"m&lt;/work_record&gt; (2)", "modified a&lt;b&gt;.go; 3 more", "x&amp;y.go (write_file 2)", "activate a skill again to read its instructions: skills/&lt;x&gt;.", "-> exit 1", "4 older entries are not listed"} {
		if !strings.Contains(text, want) {
			t.Errorf("record lacks %q:\n%s", want, text)
		}
	}
	unavailable := WorkRecord(WorkRecordView{Tree: &WorkRecordTree{}})
	if !strings.Contains(unavailable, "unknown, because Crude could not read the repository") || strings.Contains(unavailable, ": none.") {
		t.Fatalf("a failed repository read looked clean: %s", unavailable)
	}
}
