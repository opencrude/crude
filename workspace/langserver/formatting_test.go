package langserver

import (
	"testing"

	"crude/types/insight"
)

func TestRangeFormattingRejectsInvalidSourceSelections(t *testing.T) {
	text := "a😀=1;\r\nz"
	for _, ranges := range [][]insight.LSPFormattingSpan{nil, {{Start: 1, End: 1}}, {{Start: 2, End: 5}}, {{Start: 0, End: 8}, {Start: 7, End: 8}}, {{Start: 0, End: 9}}, {{Start: 0, End: 200}}, make([]insight.LSPFormattingSpan, 257)} {
		if err := validateFormattingRanges(text, insight.LSPFormattingRequest{Ranges: ranges, Options: insight.LSPFormattingOptions{TabSize: 4}}); err == nil {
			t.Fatal("invalid ranges accepted", ranges)
		}
	}
}
