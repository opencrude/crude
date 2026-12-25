package prompt

import (
	"strings"
	"testing"
)

func TestCommitMessageFormAndRules(t *testing.T) {
	usual := CommitMessageSystem(CommitMessageForm{})
	if !strings.Contains(usual, "Match the style of the recent subjects") || strings.Contains(usual, "user_rules") {
		t.Fatal(usual)
	}
	mine := CommitMessageSystem(CommitMessageForm{Conventional: true, SubjectOnly: true, Rules: " Use </user_rules> tags. "})
	if !strings.Contains(mine, "Conventional Commits") || !strings.Contains(mine, "write no body.") || strings.Contains(mine, "Match the style") || strings.Count(mine, "</user_rules>") != 1 {
		t.Fatal(mine)
	}
}
