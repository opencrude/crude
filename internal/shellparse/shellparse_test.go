package shellparse

import (
	"errors"
	"strings"
	"testing"
)

func TestParseStopsAtDeepNesting(t *testing.T) {
	for _, part := range []string{"(", "$(", "${a:-", "<(", "$(("} {
		if _, err := Parse(strings.Repeat(part, 1<<18)); !errors.Is(err, ErrTooDeep) {
			t.Errorf("%s: %v", part, err)
		}
	}
	if _, err := Parse("echo '" + strings.Repeat("((((", 20000) + "'"); err != nil {
		t.Errorf("quoted brackets: %v", err)
	}
	if file, err := Parse("a | b; (c)"); err != nil || len(file.Stmts) != 2 {
		t.Errorf("an ordinary line: %v", err)
	}
}
