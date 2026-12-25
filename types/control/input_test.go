package control

import (
	"encoding/json"
	"strings"
	"testing"
)

// Each input is one that an agent sent and that Crude refused.
func TestArrangeInputUnderstandsWhatAgentsSend(t *testing.T) {
	for _, test := range []struct{ command, input, want string }{
		{"history.transcript", `{"query":"selection handle","limit":12}`, `{"page":{"limit":12},"query":"selection handle"}`},
		{"history.transcript", `{"document":{"query":"app bar","page":{"limit":12,"max_bytes":16384}}}`, `{"page":{"limit":12,"max_bytes":16384},"query":"app bar"}`},
		{"performance.shell", `{"document":{}}`, `{}`},
		{"performance.archive.core", `{"document":{}}`, `{}`},
		{"diagnostics.sqlite", `{"path":"a.db","filter":"memory","page":{"limit":6}}`, `{"page":{"filter":"memory","limit":6},"path":"a.db"}`},
		{"diagnostics.sqlite", `{"path":"a.db","limit":3,"page":{"limit":6}}`, `{"page":{"limit":6},"path":"a.db"}`},
		{"history.prompts", `{ "mode": "recent" }`, `{ "mode": "recent" }`},
	} {
		got, err := ArrangeInput(test.command, json.RawMessage(test.input))
		if err != nil || string(got) != test.want {
			t.Errorf("%s %s = %s, %v", test.command, test.input, got, err)
		}
	}
	_, err := ArrangeInput("diagnostics.workspace", json.RawMessage(`{"open_epoch":1,"page":{"view":"problems"}}`))
	if err == nil || !strings.Contains(err.Error(), `no argument "open_epoch"`) || !strings.Contains(err.Error(), "It takes page") {
		t.Errorf("an unknown argument: %v", err)
	}
	// A command that has a document argument keeps it.
	for _, d := range commandCatalog() {
		if _, err := ArrangeInput(d.ID, json.RawMessage(`{}`)); err != nil {
			t.Errorf("%s: %v", d.ID, err)
		}
	}
}
