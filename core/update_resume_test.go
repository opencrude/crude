package core

import (
	"path/filepath"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/workspace"
)

func TestUpdateRestartReopensEmptySessionByIdentity(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	setCoreTestHome(t, home)
	factory := func(root string) (*workspace.Workspace, error) {
		w := workspace.NewWorkspace(root, "parent-0", "tester", setting.Settings{}, coreTestLogger{})
		defaults, cfg := inputResetConfig("http://127.0.0.1:1")
		w.SetAppDefaults(defaults)
		w.SetBackendConfig(cfg, home)
		return w, nil
	}
	open := func() (*Runtime, *Connection, string) {
		r, err := New(factory, filepath.Join(home, "receipts.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close() })
		c, err := r.Connect("update-window")
		if err != nil {
			t.Fatal(err)
		}
		c.localHost = true
		t.Cleanup(c.Close)
		var a coreprotocol.AttachResult
		res := callCore(t, c, "attach", "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root})
		if err := coreprotocol.Decode(res.Payload, &a); err != nil {
			t.Fatal(err)
		}
		return r, c, a.WorkspaceID
	}
	r, c, ws := open()
	var created workspace.NewSessionResult
	res := callCore(t, c, "new", ws, coreprotocol.NewSession, coreprotocol.InvocationSessionRequest{})
	if err := coreprotocol.Decode(res.Payload, &created); err != nil || created.SessionID == "" {
		t.Fatal(created, err)
	}
	stopped := make(chan struct{})
	r.SetLifetimePolicy(false, time.Minute, func() { close(stopped) })
	r.SetUpdateService(&fixtureUpdateService{status: coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Program: "installed-crude"}})
	callCore(t, c, "restart", "", coreprotocol.UpdateRestartMethod, &coreprotocol.Empty{})
	awaitUpdateState(t, r, coreprotocol.UpdateRestartNow)
	c.Close()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("restart did not finish")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	_, next, ws := open()
	res = callCore(t, next, "reopen", ws, coreprotocol.OpenSession, coreprotocol.InvocationSessionRequest{SessionID: created.SessionID})
	var reopened workspace.NewSessionResult
	if err := coreprotocol.Decode(res.Payload, &reopened); err != nil || reopened.SessionID != created.SessionID {
		t.Fatalf("resume = %+v, %v", reopened, err)
	}
}
