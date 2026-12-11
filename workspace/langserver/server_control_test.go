package langserver

import (
	"path/filepath"
	"testing"

	"crude/internal/fileuri"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
)

func TestLanguageToolControlAndLiveWorkspacePriority(t *testing.T) {
	m, _, root := lifecycleManager(t)
	config := m.Settings()
	config.MaxServers = 1
	config.Languages = map[string]setting.LSPLanguage{
		"first": {Enabled: true, Command: "first-fixture", Extensions: []string{".first"}, LanguageID: "first"},
		"low":   {Enabled: true, Command: "low-fixture", Extensions: []string{".low"}, LanguageID: "low"},
		"high":  {Enabled: true, Command: "high-fixture", Extensions: []string{".high"}, LanguageID: "high"},
	}
	config.ServerPriorities = map[string]int{"low-fixture": 0, "high-fixture": 10}
	m.SetSettings(config)
	forCommand := func(command string) statuscenter.LSPServerHealth {
		for _, h := range m.ServerHealthSnapshots() {
			if h.Command == command {
				return h
			}
		}
		return statuscenter.LSPServerHealth{}
	}
	apply := func(action string, prior statuscenter.LSPServerHealth) error {
		return m.ControlServers(t.Context(), insight.LSPServerControl{WorkspaceRoot: root, Action: action,
			Targets: []insight.LSPServerTarget{{ID: prior.ID, InstanceID: prior.InstanceID}}})
	}
	first := filepath.Join(root, "fixture.first")
	editorSource(t, m, first, "source")
	awaitLSP(t, func() bool { return forCommand("first-fixture").Connected })
	initial := forCommand("first-fixture")
	if initial.WorkspaceRoot != root || initial.RootURI != fileuri.FromPath(root) || initial.InstanceID == "" {
		t.Fatalf("missing exact launch ownership: %+v", initial)
	}
	editorSource(t, m, filepath.Join(root, "fixture.low"), "source")
	editorSource(t, m, filepath.Join(root, "fixture.high"), "source")
	awaitLSP(t, func() bool {
		return forCommand("low-fixture").Status == "Waiting for slot" && forCommand("high-fixture").Status == "Waiting for slot"
	})
	config.ServerPriorities["high-fixture"], config.ServerPriorities["low-fixture"] = 0, 10
	m.SetSettings(config)
	if got := forCommand("first-fixture"); got.InstanceID != initial.InstanceID || !got.Connected {
		t.Fatalf("priority evicted current server: %+v", got)
	}
	if err := apply("stop", initial); err != nil {
		t.Fatal(err)
	}
	awaitLSP(t, func() bool {
		return forCommand("high-fixture").Connected && forCommand("first-fixture").Status == "Stopped"
	})
	m.Recheck()
	editorSource(t, m, first, "edit while stopped")
	if err := apply("restart", initial); err == nil {
		t.Fatal("a running instance's stale request acted on the stopped target")
	}
	config.MaxServers = 2
	m.SetSettings(config)
	awaitLSP(t, func() bool { return forCommand("low-fixture").Connected })
	if got := forCommand("first-fixture"); got.Connected || got.Status != "Stopped" {
		t.Fatalf("background demand resumed a stopped server: %+v", got)
	}
	if err := m.ControlServers(t.Context(), insight.LSPServerControl{WorkspaceRoot: t.TempDir(), Action: "stop", All: true}); err == nil {
		t.Fatal("foreign workspace stop was accepted")
	}
	if err := apply("start", forCommand("first-fixture")); err != nil {
		t.Fatal(err)
	}
	awaitLSP(t, func() bool { return forCommand("first-fixture").Status == "Waiting for slot" })
	if err := m.ControlServers(t.Context(), insight.LSPServerControl{WorkspaceRoot: root, Action: "stop", All: true}); err != nil {
		t.Fatal(err)
	}
	awaitLSP(t, func() bool { return statuscenter.RunningLSPCount(m.ServerHealthSnapshots()) == 0 })
}
