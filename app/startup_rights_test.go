package app

import (
	"strings"
	"testing"
)

func TestCoreRightsDecision(t *testing.T) {
	for _, s := range []string{"", "\n", "n\n", "yes", "yes please\n", "yes\n"} {
		var out strings.Builder
		if got := confirmCoreRights(strings.NewReader(s), &out); got != (s == "yes\n") {
			t.Errorf("%q continued = %v", s, got)
		}
		for _, term := range []string{"administrator", "root", "dangerous", "agents", "terminals"} {
			if !strings.Contains(out.String(), term) {
				t.Errorf("warning lacks %q: %s", term, out.String())
			}
		}
	}
}
