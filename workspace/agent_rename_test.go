package workspace

import (
	"testing"

	"crude/agent/collaboration"
	"crude/types/setting"
)

func TestAgentRenameSurvivesColdOpen(t *testing.T) {
	setTestHome(t)
	root, home := t.TempDir(), t.TempDir()
	open := func() *Workspace {
		w := NewWorkspace(root, "history-model", "tester", setting.Settings{}, nopLogger{})
		w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
		w.SetBackendConfig(historyE2EConfig("http://127.0.0.1:1"), home)
		w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
		return w
	}
	w := open()
	defer func() { w.Close() }()
	first := w.NewAgentSession()
	if first.Error != "" {
		t.Fatal(first.Error)
	}
	old := w.AgentNameFor(first.OrchID)
	ctx := t.Context()
	_, err := w.Collaboration.RegisterAgent(ctx, collaboration.AgentRegistration{
		ID: "child", SessionID: "child", Name: "Nova sub " + old, ParentID: first.OrchID, Category: "researcher",
	})
	if err != nil {
		t.Fatal(err)
	}
	rename := func(child, previous, next string) {
		t.Helper()
		op, err := w.PrepareAgentRename(first.SessionID, child, previous, next)
		if err != nil {
			t.Fatal(err)
		}
		if err := op.Run(ctx); err != nil {
			t.Fatal(err)
		}
		w.ApplyAgentRename(op)
	}
	rename("child", "Nova sub "+old, "Ana")
	rename("", old, "Nico")
	if w.AgentNameFor(first.OrchID) != "Nico" {
		t.Fatal("live backend kept the old name")
	}
	w.Close()
	w = open()
	rename("", "Nico", "Rosa")
	metas, err := w.SessionRegistryReader()(ctx)
	if err != nil || len(metas) != 1 || metas[0].AgentName.String != "Rosa" || len(metas[0].HistoryChildren) != 1 || metas[0].HistoryChildren[0].Name != "Ana sub Rosa" {
		t.Fatalf("registry: %+v %v", metas, err)
	}
	reopened := w.OpenAgentSession(first.SessionID)
	if reopened.Error != "" || w.AgentNameFor(reopened.OrchID) != "Rosa" {
		t.Fatalf("cold open: %+v, name %q", reopened, w.AgentNameFor(reopened.OrchID))
	}
}
