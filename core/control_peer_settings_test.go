package core

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/collaboration"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
)

func TestPeerSettingsDoNotMatchNestedKeys(t *testing.T) {
	for _, path := range []string{"overrides.default.skill_modes.Model", "value.Agents.Categories.default.skill_modes.account_id", "value.Agents.Categories..Provider", "overrides.Provider"} {
		if peerConnectionField(path) {
			t.Errorf("not a role connection field: %s", path)
		}
	}
}

func TestControlPeerSessionSettings(t *testing.T) {
	fixture := controlExecutionFixture(t)
	ws := fixture.ws
	peer := ws.Sessions[0]
	backend := ws.BackendSession(peer.SessionID)
	s := backend.SettingsSnapshots().Effective
	s.SessionOverrides = map[string]setting.Category{"default": {Model: "session-model", ThinkingEffort: "high"}}
	if _, err := backend.SaveSettingsSnapshot(s); err != nil {
		t.Fatal(err)
	}
	r, err := New(func(string) (*workspace.Workspace, error) { return ws, nil }, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	ctx := t.Context()
	client := controlWireClient(t, r, "peer-settings")
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: ws.RootPath}, &attached); err != nil {
		t.Fatal(err)
	}
	agent, err := ws.Collaboration.RegisterAgent(ctx, collaboration.AgentRegistration{ID: "reader", Name: "Reader", SessionID: "reader-session", OwnerInstance: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := ws.Collaboration.StartRun(ctx, collaboration.StartRunRequest{AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	a := r.actors()[0]
	gateway := &actorControlRuntime{actor: a}
	req := control.Request{ID: "peer-read", CommandID: "settings.get", Caller: control.Caller{Kind: control.AgentCaller, AgentID: agent.ID, RunID: run.ID},
		Target: control.Target{SessionID: peer.SessionID}, Input: json.RawMessage(`{"scope":"session","path":"agents.Categories.default.model"}`)}
	if d, err := gateway.Resolve(ctx, req); err != nil || d.Effect != control.Read {
		t.Fatal("cannot inspect peer model", err)
	}
	for _, path := range []string{"agents.Categories.default.model", "value.Model", ""} {
		req.Input = controlJSON(map[string]string{"scope": "session", "path": path})
		result, err := gateway.Execute(ctx, req)
		data := string(result.Output)
		if err != nil || result.Fault != nil || !strings.Contains(data, "session-model") || !strings.Contains(data, peer.SessionID) {
			t.Fatalf("path %q lost peer identity/model: %v %v %s", path, err, result.Fault, data)
		}
		for _, private := range []string{"secret", "example.invalid", "Instructions", "ProviderURL", "APIKey", "environment"} {
			if strings.Contains(data, private) {
				t.Fatalf("peer projection exposed %s", private)
			}
		}
	}
	for _, command := range []string{"settings.set", "settings.reset", "settings.fields", "history.transcript", "diagnostics.sqlite", "composer.inspect"} {
		other := req
		other.CommandID = command
		if _, err := gateway.Resolve(ctx, other); err == nil {
			t.Fatalf("cross-session admission widened to %s", command)
		}
	}
	stale := req
	stale.Caller.RunID = "stale"
	if _, err := gateway.Resolve(ctx, stale); err == nil {
		t.Fatal("stale caller admitted")
	}
	if err := a.inspect(ctx, func() { peer.Incognito = true }); err != nil {
		t.Fatal(err)
	}
	if _, err := gateway.Resolve(ctx, req); err == nil {
		t.Fatal("private session admitted")
	}
}
