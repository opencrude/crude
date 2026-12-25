package memory

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	rootprompt "crude/agent/prompt"
)

func TestParseExtractionCleanJSON(t *testing.T) {
	raw := `{"memories":[{"kind":"convention","title":"Test gate","content":"Run go test.","importance":60,"paths":["pkg/a.go"]}],"summary":{"title":"Fixing parser","summary":"Fixed the parser bug in pkg/a.go.","outcome":"completed","key_files":["pkg/a.go"]}}`
	result, err := ParseExtraction(raw)
	if err != nil {
		t.Fatalf("ParseExtraction: %v", err)
	}
	if len(result.Memories) != 1 || result.Memories[0].Kind != KindConvention {
		t.Fatalf("memories = %+v", result.Memories)
	}
	if result.Summary == nil || result.Summary.Outcome != "completed" {
		t.Fatalf("summary = %+v", result.Summary)
	}
}

func TestParseExtractionToleratesFencesAndProse(t *testing.T) {
	raw := "Here is the result:\n```json\n" +
		`{"memories":[],"summary":{"title":"t","summary":"Explored the codebase.","outcome":"in-progress","key_files":[]}}` +
		"\n```\nHope this helps!"
	result, err := ParseExtraction(raw)
	if err != nil {
		t.Fatalf("ParseExtraction: %v", err)
	}
	if len(result.Memories) != 0 || result.Summary == nil {
		t.Fatalf("result = %+v", result)
	}
}

func TestParseExtractionRejectsGarbageAndClampsInvalid(t *testing.T) {
	if _, err := ParseExtraction("I could not produce JSON, sorry."); err == nil {
		t.Fatal("garbage should error")
	}
	// Invalid kind falls back to fact; blank entries dropped; >5 truncated;
	// out-of-range importance reset.
	raw := `{"memories":[
		{"kind":"nonsense","title":"A","content":"a","importance":900},
		{"kind":"fact","title":"","content":"missing title"},
		{"kind":"fact","title":"B","content":"b"},
		{"kind":"fact","title":"C","content":"c"},
		{"kind":"fact","title":"D","content":"d"},
		{"kind":"fact","title":"E","content":"e"},
		{"kind":"fact","title":"F","content":"f"}
	]}`
	result, err := ParseExtraction(raw)
	if err != nil {
		t.Fatalf("ParseExtraction: %v", err)
	}
	if len(result.Memories) != 5 {
		t.Fatalf("expected clamp to 5 valid memories, got %d", len(result.Memories))
	}
	if result.Memories[0].Kind != KindFact || result.Memories[0].Importance != DefaultImportance {
		t.Fatalf("invalid kind/importance not normalized: %+v", result.Memories[0])
	}
	if result.Summary != nil {
		t.Fatalf("summary should be nil, got %+v", result.Summary)
	}
}

func TestBuildExtractionUserAssemblesSections(t *testing.T) {
	out := rootprompt.MemoryExtractionUser(PrepareExtractionInput("prior summary", "- Title (fact)", ExtractionWindow{Transcript: "--- turn 1 ---\nUSER: hi"}))
	for _, want := range []string{"PREVIOUS SUMMARY:", "EXISTING MEMORIES", "NEW TURNS:", "turn 1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestNormalizeAndMatchQueryHelpers(t *testing.T) {
	norm := NormalizeText("Editor.moveWordLeft in tui/editor/movement.go")
	for _, want := range []string{"move", "word", "left", "movement", "editor", "movewordleft"} {
		if !strings.Contains(norm, want) {
			t.Fatalf("norm %q missing %q", norm, want)
		}
	}
	if q := BuildMatchQuery("the and of"); q != "" {
		t.Fatalf("stopword-only query should be empty, got %q", q)
	}
	q := BuildMatchQuery(`weird "quoted" term`)
	if !strings.Contains(q, `"quoted"`) || strings.Contains(q, `"""`+" OR") {
		// Every token must be individually quoted; embedded quotes doubled.
		if !strings.Contains(q, `""`) && strings.Contains(`weird "quoted" term`, `"`) {
			t.Fatalf("quotes not escaped: %q", q)
		}
	}
	entities := ExtractEntities("Fix moveWordLeft in tui/editor/movement.go and run go_test now")
	joined := strings.Join(entities, " ")
	for _, want := range []string{"moveWordLeft", "tui/editor/movement.go", "go_test"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("entities %v missing %q", entities, want)
		}
	}
}

func TestTruncateMiddleKeepsBothEndsWithinBound(t *testing.T) {
	text := "subject: " + strings.Repeat("ثبت تغییرات ", 400) + " result: committed"
	for _, limit := range []int{64, 200, 1024, 4096} {
		got := TruncateMiddle(text, limit)
		if len(got) > limit || !utf8.ValidString(got) {
			t.Fatalf("limit %d: %d bytes, valid UTF-8 %v", limit, len(got), utf8.ValidString(got))
		}
		if !strings.HasPrefix(got, "subject:") || !strings.HasSuffix(got, "result: committed") || !strings.Contains(got, "bytes omitted") {
			t.Fatalf("limit %d lost an end or the marker: %q", limit, got)
		}
	}
	if got := TruncateMiddle("short", 64); got != "short" {
		t.Fatalf("fitting text changed: %q", got)
	}
}

func TestSelectObservationsKeepsProvingEvidenceInOrder(t *testing.T) {
	observation := func(id, kind, outcome string) Observation {
		return Observation{SessionID: "s", ToolCallID: id, Kind: kind, Summary: id, Outcome: outcome, Turn: 1}
	}
	observations := []Observation{observation("human", EvidenceUser, OutcomeUnmeasured), observation("failed", EvidenceTool, OutcomeFailed),
		observation("edit", EvidenceChange, OutcomeSucceeded)}
	for index := range 30 {
		observations = append(observations, observation(fmt.Sprintf("read-%d", index), EvidenceTool, OutcomeSucceeded))
	}
	var ids []string
	for _, kept := range SelectObservations(observations, 5, 1<<20) {
		ids = append(ids, kept.ToolCallID)
	}
	if got, want := strings.Join(ids, " "), "human failed edit read-28 read-29"; got != want {
		t.Fatalf("selected %q, want %q", got, want)
	}
}

// A long turn has more failures than the limit. The repaired ones, with the edit
// and the run that worked, must reach the curator together: 264 of 674 real turns
// were at the limit, and edits lost their place to later failures.
func TestSelectObservationsKeepsARepairTogether(t *testing.T) {
	observation := func(id, kind, outcome, method string) Observation {
		return Observation{SessionID: "s", ToolCallID: id, Kind: kind, Summary: id, Outcome: outcome, Turn: 1, Method: method}
	}
	build := "execute_command cd crude && go test ./agent/memory | tail"
	observations := []Observation{observation("broken", EvidenceTool, OutcomeFailed, build),
		observation("edit", EvidenceChange, OutcomeSucceeded, "edit_file agent/memory/store.go"),
		observation("works", EvidenceTool, OutcomeSucceeded, build+" -5")}
	for index := range 30 {
		observations = append(observations, observation(fmt.Sprintf("missing-%d", index), EvidenceTool, OutcomeFailed, fmt.Sprintf("read_file nothing/%d.png", index)))
	}
	var ids []string
	for _, kept := range SelectObservations(observations, 5, 1<<20) {
		ids = append(ids, kept.ToolCallID)
	}
	if got, want := strings.Join(ids, " "), "broken edit works missing-28 missing-29"; got != want {
		t.Fatalf("selected %q, want %q", got, want)
	}
}
