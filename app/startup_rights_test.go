package app

import (
	"strings"
	"testing"
)

// The question names the rights and what can go wrong with them.
func TestCoreRightsQuestionNamesTheDanger(t *testing.T) {
	text := coreRights.Title + " " + coreRights.Why
	for _, term := range []string{"administrator", "root", "dangerous", "agents", "terminals"} {
		if !strings.Contains(text, term) {
			t.Errorf("the question lacks %q: %s", term, text)
		}
	}
}
