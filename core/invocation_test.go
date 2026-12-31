package core

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/workspace"
)

func newInvocationRuntime(t *testing.T) *Runtime {
	t.Helper()
	setCoreTestHome(t, t.TempDir())
	r, err := New(func(root string) (*workspace.Workspace, error) {
		w := workspace.NewWorkspace(root, "saved-model", "tester", setting.Settings{}, coreTestLogger{})
		w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
		agents := session.DefaultAgentsConfig()
		p := agents.Profiles["default"]
		p.Categories["default"] = session.CategoryConfig{AccountID: "saved", Model: "saved-model"}
		agents.Profiles["default"] = p
		w.SetBackendConfig(&session.Config{Agents: agents, Accounts: map[string]provider.Account{"saved": {ID: "saved", ProviderID: "openai", APIKey: "saved-key", Connection: provider.Template{Name: "test", ProviderURL: "http://127.0.0.1:1", APIStandard: "openai", AuthType: provider.AuthProtocol}}}}, t.TempDir())
		return w, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestInvocationTypedCoreJourney(t *testing.T) {
	r := newInvocationRuntime(t)
	defer r.Close()
	c, err := r.Connect("invocation-client")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	attach := callCore(t, c, "attach", "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()})
	var attached coreprotocol.AttachResult
	if err := coreprotocol.Decode(attach.Payload, &attached); err != nil {
		t.Fatal(err)
	}
	created := callCore(t, c, "create", attached.WorkspaceID, coreprotocol.NewSession, coreprotocol.InvocationSessionRequest{Selection: workspace.InvocationSelection{AccountID: "saved", Model: "selected-model", APIKey: "write-only-key", Instructions: "extra"}})
	var identity workspace.NewSessionResult
	if err := coreprotocol.Decode(created.Payload, &identity); err != nil {
		t.Fatal(err)
	}
	if identity.Error != "" || identity.SessionID == "" {
		t.Fatalf("admission: %+v", identity)
	}
	actor := r.workspaces[attached.WorkspaceID]
	if actor.ws.BackendSession(identity.SessionID).ModelName() != "selected-model" {
		t.Fatal("typed selector ignored")
	}
	callCore(t, c, "warm", attached.WorkspaceID, coreprotocol.OpenSession, coreprotocol.InvocationSessionRequest{SessionID: identity.SessionID})
	raw, _ := coreprotocol.Marshal(new(coreprotocol.InvocationSessionRequest{SessionID: identity.SessionID, Selection: workspace.InvocationSelection{Model: "other"}}))
	refused := c.Call(t.Context(), coreprotocol.Request{ID: "incompatible", Owner: c.Owner, WorkspaceID: attached.WorkspaceID, Method: coreprotocol.OpenSession, Payload: raw})
	if refused.Error == nil {
		t.Fatal("live selection mutated peer backend")
	}
	if actor.ws.BackendSession(identity.SessionID).ModelName() != "selected-model" {
		t.Fatal("refusal mutated session")
	}
	workspaceDir := actor.ws.WorkspaceDir
	c.Close()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(workspaceDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte("write-only-key")) {
			t.Errorf("ephemeral key persisted in %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCloseUnusedAgentRequiresExclusiveCreatorAndEmptyContext(t *testing.T) {
	r := newInvocationRuntime(t)
	t.Cleanup(func() { _ = r.Close() })
	root := t.TempDir()
	c, ws := resourceConnection(t, r, root, "creator")
	create := func(key string) workspace.NewSessionResult {
		var out workspace.NewSessionResult
		decodeResource(t, callCore(t, c, key, ws, coreprotocol.NewSession, coreprotocol.InvocationSessionRequest{}), &out)
		if out.Error != "" || out.OrchID == "" {
			t.Fatal(out)
		}
		return out
	}
	closeUnused := func(from *Connection, key, agent string, want bool) {
		var result coreprotocol.DecisionResult
		decodeResource(t, callCore(t, from, key, ws, coreprotocol.CloseUnusedAgent, coreprotocol.AgentRequest{AgentID: agent}), &result)
		if result.Accepted != want {
			t.Fatalf("%s: closed=%v, want %v", key, result.Accepted, want)
		}
	}
	used := create("context")
	backend := r.workspaces[ws].ws.BackendSession(used.SessionID)
	if err := backend.AppendWorkspaceHistoryEvent("Keep this", "Context only"); err != nil {
		t.Fatal(err)
	}
	closeUnused(c, "has-context", used.OrchID, false)
	if !backend.HasMessages() || backend.Pruned() {
		t.Fatal("automatic close discarded non-chat context")
	}
	empty := create("blank")
	closeUnused(c, "unused", empty.OrchID, true)
	shared := create("shared")
	peer, _ := resourceConnection(t, r, root, "peer")
	closeUnused(peer, "not-creator", shared.OrchID, false)
	peer.Close()
	closeUnused(c, "possible-private-draft", shared.OrchID, false)
	var view coreprotocol.WorkspaceSnapshot
	decodeResource(t, callCore(t, c, "after", ws, coreprotocol.Snapshot, coreprotocol.Empty{}), &view)
	if len(view.Sessions) != 2 {
		t.Fatalf("remaining sessions = %d, want the two protected sessions", len(view.Sessions))
	}
	for _, owner := range view.Sessions {
		if owner.ID != used.SessionID && owner.ID != shared.SessionID {
			t.Fatal("unused session still in live inventory")
		}
	}
}

func TestNewIncognitoRefusesSavedFallback(t *testing.T) {
	r := newInvocationRuntime(t)
	t.Cleanup(func() { _ = r.Close() })
	client := deliveryClient(t, r, func(coreprotocol.Open, bool) bool { return false })
	var attached coreprotocol.AttachResult
	if err := client.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}, &attached); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	ws := r.workspaces[attached.WorkspaceID].ws
	r.mu.Unlock()
	_, err := ws.WorkspaceDB.DB.Exec(`CREATE TRIGGER refuse_marker BEFORE INSERT ON workspace_metadata
		WHEN NEW.key LIKE 'incognito:%' BEGIN SELECT RAISE(FAIL, 'refused marker'); END`)
	if err != nil {
		t.Fatal(err)
	}
	var result workspace.NewSessionResult
	err = client.Call(t.Context(), attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{Incognito: true}, &result)
	if err == nil || result.SessionID != "" || len(ws.SessionsByID) != 0 {
		t.Fatalf("failed privacy request installed a saved agent: %+v, %v", result, err)
	}
}

func TestIncognitoCarrierLossSkipsReconnectGrace(t *testing.T) {
	r := newInvocationRuntime(t)
	t.Cleanup(func() { _ = r.Close() })
	r.SetSessionGrace(time.Minute)
	client := deliveryClient(t, r, func(coreprotocol.Open, bool) bool { return false })
	ctx := t.Context()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}, &attached); err != nil {
		t.Fatal(err)
	}
	create := func() string {
		var session workspace.NewSessionResult
		if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &session); err != nil || session.SessionID == "" {
			t.Fatal(err, session.Error)
		}
		return session.SessionID
	}
	normal, private := create(), create()
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.SessionIncognito, &coreprotocol.IncognitoRequest{SessionID: private, Enabled: true}, &coreprotocol.Empty{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	conn := r.clients[client.Owner().ClientID]
	a := r.workspaces[attached.WorkspaceID]
	r.mu.Unlock()
	conn.carrierMu.Lock()
	carrier := conn.carrier
	conn.carrierMu.Unlock()
	if err := carrier.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var gone, retained bool
		if err := a.inspect(ctx, func() { gone = a.ws.SessionsByID[private] == nil; retained = a.ws.SessionsByID[normal] != nil }); err != nil {
			t.Fatal(err)
		}
		if !retained {
			t.Fatal("ordinary session lost")
		}
		if gone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("private session waited for reconnect grace")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-conn.Done():
		t.Fatal("connection closed instead of retaining ordinary work")
	default:
	}
}

func TestInvocationSelectedRootOverRPC(t *testing.T) {
	r := newInvocationRuntime(t)
	t.Cleanup(func() { _ = r.Close() })
	client := deliveryClient(t, r, func(coreprotocol.Open, bool) bool { return false })
	ctx := t.Context()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}, &attached); err != nil {
		t.Fatal(err)
	}
	for _, private := range []bool{false, true} {
		var result workspace.NewSessionResult
		req := coreprotocol.InvocationSessionRequest{Selection: workspace.InvocationSelection{MainAgent: session.CategoryResearcher, AccountID: "saved", Model: "rpc-picked"}, Incognito: private}
		if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.NewSession, &req, &result); err != nil {
			t.Fatal(err)
		}
		ws := r.workspaces[attached.WorkspaceID].ws
		owner := ws.SessionsByID[result.SessionID]
		if owner == nil || owner.Incognito != private {
			t.Fatal(result)
		}
		snap := ws.BackendSession(result.SessionID).SettingsSnapshots()
		pin := snap.Overrides["root/"+session.CategoryResearcher]
		if pin.AccountID != "saved" || pin.Model != "rpc-picked" || snap.Effective.Model != pin.Model {
			t.Fatal(pin, snap.Effective.Model)
		}
	}
}
