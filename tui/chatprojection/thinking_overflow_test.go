package chatprojection

import (
	"strings"
	"testing"
)

func TestThinkingPreviewMeasuresOnlyTheCurrentBlock(t *testing.T) {
	history := strings.Repeat("Older update\n\n", 40)
	content := history + "Current short update"
	if ThinkingExceedsPreview(content, len(history), 100) {
		t.Fatal("earlier updates pushed a short current block out of the strip")
	}
	content = strings.Repeat("A current update\n", 8)
	if !ThinkingExceedsPreview(content, 0, 100) {
		t.Fatal("a long single block stayed in the strip")
	}
}
