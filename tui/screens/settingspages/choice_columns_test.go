package settingspages

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
)

func TestAPIFormatChoiceColumns(t *testing.T) {
	_, s, h := routingAccount(t, "custom", "https://example.test", "openai", 188, 42)
	routingFocus(t, s, h, accountFieldProtocol)
	routingKey(h, tea.KeyEnter)
	text := routingPaint(h, 188, 42)
	if !s.form.Field(accountFieldProtocol).SelectOpen() {
		t.Fatal("API format did not open")
	}
	column := -1
	for _, o := range standardOptions(nil) {
		if o.Detail == "" {
			continue
		}
		ok := false
		for row := range strings.SplitSeq(text, "\n") {
			prefix, _, found := strings.Cut(row, o.Detail)
			if !found || !strings.Contains(prefix, o.Label) {
				continue
			}
			x := rendering.VisibleWidth(prefix)
			if column >= 0 && x != column {
				t.Errorf("%s description starts at %d, want %d", o.Label, x, column)
			}
			column = x
			ok = true
			break
		}
		if !ok {
			t.Errorf("missing full description %q for %s", o.Detail, o.Label)
		}
	}
	if t.Failed() {
		t.Log(text)
	}
}
