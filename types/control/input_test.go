package control

import (
	"encoding/json"
	"strings"
	"testing"
)

// An agent names a worktree or an operation once.
func TestNameResourceTakesItFromEitherPlace(t *testing.T) {
	for _, test := range []struct{ command, input, target, want, resource string }{
		{"execution.review", `{"id":"a"}`, "", `{"id":"a"}`, "a"},
		{"execution.review", `{}`, "a", `{"id":"a"}`, "a"},
		{"execution.undo", `{"operation_id":"op"}`, "", `{"operation_id":"op"}`, "op"},
		{"execution.review", `{"id":"a"}`, "b", `{"id":"a"}`, "b"}, // the command refuses this
		{"execution.list", `{}`, "", `{}`, ""},
	} {
		got, resource := NameResource(test.command, json.RawMessage(test.input), test.target)
		if string(got) != test.want || resource != test.resource {
			t.Errorf("%s %s to %q = %s to %q", test.command, test.input, test.target, got, resource)
		}
		if d, _ := Lookup(test.command); d.NeedsTarget() {
			t.Errorf("%s asks for a target although the arguments name it", test.command)
		}
	}
}

// Each input is one that an agent sent and that Crude refused.
func TestArrangeInputUnderstandsWhatAgentsSend(t *testing.T) {
	for _, test := range []struct{ command, input, want string }{
		{"history.transcript", `{"query":"selection handle","limit":12}`, `{"page":{"limit":12},"query":"selection handle"}`},
		{"history.transcript", `{"document":{"query":"app bar","page":{"limit":12,"max_bytes":16384}}}`, `{"page":{"limit":12,"max_bytes":16384},"query":"app bar"}`},
		{"performance.shell", `{"document":{}}`, `{}`},
		{"performance.archive.core", `{"document":{}}`, `{}`},
		{"diagnostics.sqlite", `{"path":"a.db","filter":"memory","page":{"limit":6}}`, `{"page":{"filter":"memory","limit":6},"path":"a.db"}`},
		{"diagnostics.sqlite", `{"path":"a.db","limit":3,"page":{"limit":6}}`, `{"page":{"limit":6},"path":"a.db"}`},
		{"execution.inspect", `{"execution_id":"ab12"}`, `{"id":"ab12"}`},
		{"execution.review", `{"context_id":"ab12","discard":true}`, `{"discard":true,"id":"ab12"}`},
		{"performance.core", `{"page":{"points":20,"limit":5}}`, `{"page":{"limit":5},"points":20}`},
		{"history.prompts", `{ "mode": "recent" }`, `{ "mode": "recent" }`},
	} {
		got, _, err := ArrangeInput(test.command, json.RawMessage(test.input))
		if err != nil || string(got) != test.want {
			t.Errorf("%s %s = %s, %v", test.command, test.input, got, err)
		}
	}
	_, _, err := ArrangeInput("diagnostics.workspace", json.RawMessage(`{"open_epoch":1,"page":{"view":"problems"}}`))
	if err == nil || !strings.Contains(err.Error(), `no argument "open_epoch"`) || !strings.Contains(err.Error(), "It takes page") {
		t.Errorf("an unknown argument: %v", err)
	}
	// A command that has a document argument keeps it.
	for _, d := range commandCatalog() {
		if _, _, err := ArrangeInput(d.ID, json.RawMessage(`{}`)); err != nil {
			t.Errorf("%s: %v", d.ID, err)
		}
	}
}

func TestArrangeReadLimits(t *testing.T) {
	for _, tc := range []struct{ id, raw, want string }{
		{"performance.shell", `{"page":{"points":120,"limit":1000,"max_bytes":100000},"seconds":600}`, `{"page":{"limit":64,"max_bytes":49152},"points":60,"seconds":300}`},
		{"performance.archive.shell", `{"hours":9999}`, `{"hours":2160}`},
		{"terminal.rows", `{"count":400,"start":-1}`, `{"count":128,"start":-1}`},
		{"execution.list", `{"limit":200}`, `{"limit":128}`},
		{"execution.list", `{"limit":9999999999999999999999}`, `{"limit":128}`},
		{"terminal.wait", `{"timeout_ms":99999}`, `{"timeout_ms":60000}`},
		{"settings.fields", `{"limit":1000}`, `{"limit":128}`},
		{"code_tools.inventory", `{"limit":1500,"offset":1234}`, `{"limit":1000,"offset":1234}`},
		{"history.timeline", `{"limit":3000}`, `{"limit":1000}`},
		{"diagnostics.workspace", `{"limit":256}`, `{"page":{"limit":64}}`},
		{"performance.core", `{"points":60}`, `{"points":60}`},
		{"execution.list", `{"limit":null}`, `{"limit":null}`},
		{"performance.core", `{"points":null,"page":{"limit":null}}`, `{"points":null,"page":{"limit":null}}`},
		{"diagnostics.sqlite", `{"params":[{"limit":200}]}`, `{"params":[{"limit":200}]}`},
		{"pane.resize", `{"delta":2000}`, `{"delta":2000}`},
	} {
		got, limits, err := ArrangeInput(tc.id, json.RawMessage(tc.raw))
		if (tc.raw != tc.want) != (len(limits) != 0) {
			t.Errorf("%s applied limits %v", tc.id, limits)
		}
		if tc.id == "performance.shell" && (limits["points"] != 60 || limits["seconds"] != 300 || limits["page.limit"] != 64 || limits["page.max_bytes"] != 49152) {
			t.Errorf("wrong limits %v", limits)
		}
		if err != nil || string(got) != tc.want {
			t.Errorf("%s got %s (%v), want %s", tc.id, got, err, tc.want)
		}
	}
	for _, value := range []string{`-1`, `false`, `1.5`, `"120"`} {
		if _, _, err := ArrangeInput("performance.core", json.RawMessage(`{"page":{"points":`+value+`}}`)); err == nil {
			t.Errorf("accepted points %s", value)
		}
	}
}
