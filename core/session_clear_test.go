package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/projectstore"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

func TestSessionClearReviewBindsPrivacyAndCreator(t *testing.T) {
	r := newInvocationRuntime(t)
	t.Cleanup(func() { _ = r.Close() })
	root := t.TempDir()
	c, ws := resourceConnection(t, r, root, "creator")
	var agent workspace.NewSessionResult
	decodeResource(t, callCore(t, c, "new", ws, coreprotocol.NewSession, coreprotocol.InvocationSessionRequest{Incognito: true}), &agent)
	input := coreprotocol.SessionClearRequest{SessionID: agent.SessionID}
	var plan coreprotocol.SessionClearPlan
	decodeResource(t, callCore(t, c, "preview", ws, coreprotocol.SessionClearPreview, input), &plan)
	if !plan.Incognito || plan.Token == "" || plan.Keep.KeepMemory || plan.Keep.KeepBoard {
		t.Fatalf("wrong private review: %+v", plan)
	}
	input.Token = plan.Token
	payload, err := testPayload(input)
	if err != nil {
		t.Fatal(err)
	}
	refused := func(client *Connection, id, want string) {
		t.Helper()
		out := client.Call(t.Context(), coreprotocol.Request{Owner: client.Owner, ID: id, WorkspaceID: ws, Method: coreprotocol.SessionClearApply, Payload: payload})
		if out.Error == nil || !strings.Contains(out.Error.UserText(), want) {
			t.Fatalf("expected refusal %q, got %v", want, out.Error)
		}
	}
	peer, _ := resourceConnection(t, r, root, "other")
	refused(peer, "different-window", "Incognito")
	callCore(t, c, "ordinary", ws, coreprotocol.SessionIncognito, coreprotocol.IncognitoRequest{SessionID: agent.SessionID})
	refused(c, "changed", "changed")
	decodeResource(t, callCore(t, c, "verify", ws, coreprotocol.SessionClearPreview, coreprotocol.SessionClearRequest{SessionID: agent.SessionID}), &plan)
	if plan.Incognito || plan.Token == input.Token {
		t.Fatal("privacy change did not invalidate the clear review")
	}
}

func TestSessionClearCommitsExactReviewedCleanup(t *testing.T) {
	for _, keep := range []bool{false, true} {
		name := "remove"
		if keep {
			name = "keep"
		}
		t.Run(name, func(t *testing.T) {
			setCoreTestHome(t, t.TempDir())
			root := t.TempDir()
			file := filepath.Join(root, "source.txt")
			if err := os.WriteFile(file, []byte("do not delete"), 0600); err != nil {
				t.Fatal(err)
			}
			owned := make(chan *workspace.Workspace, 1)
			r, err := New(func(root string) (*workspace.Workspace, error) {
				w := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
				defaults := w.AppDefaults()
				defaults.UI.SessionClear = setting.SessionClear{KeepPrompts: keep, KeepMemory: keep, KeepBoard: keep}
				w.SetAppDefaults(defaults)
				owned <- w
				return w, nil
			}, filepath.Join(t.TempDir(), "receipts.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			h := prompthistory.New()
			path := filepath.Join(t.TempDir(), "history.json")
			h.RecordForSession(root, "clear-me", "sent in this session", time.Now())
			h.RecordForSession(root, "leave-me", "leave this prompt", time.Now())
			if err := h.Save(path); err != nil {
				t.Fatal(err)
			}
			if err := r.SetPromptHistory(h, path); err != nil {
				t.Fatal(err)
			}
			c, err := r.Connect("clear-client")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			var attach coreprotocol.AttachResult
			decodeResource(t, callCore(t, c, "attach", "", coreprotocol.Attach, coreprotocol.AttachRequest{Root: root}), &attach)
			w := <-owned
			for _, id := range []string{"clear-me", "leave-me"} {
				if err := w.WorkspaceDB.RegisterSession(id, w.RootPath, "", "m", "test"); err != nil {
					t.Fatal(err)
				}
				dir, err := projectstore.SessionDir(w.RootPath, id)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "test-attachment.txt"), []byte(id), 0600); err != nil {
					t.Fatal(err)
				}
				dbPath, err := projectstore.SessionDBPath(w.RootPath, id)
				if err != nil {
					t.Fatal(err)
				}
				db, err := sessiondb.OpenAndMigrate(dbPath)
				if err != nil {
					t.Fatal(err)
				}
				if err = db.Close(); err != nil {
					t.Fatal(err)
				}
				if _, err := w.WorkspaceDB.Memory.Remember(t.Context(), memory.Record{SourceSessionID: id, Title: id, Content: "session learning"}); err != nil {
					t.Fatal(err)
				}
			}
			for _, agent := range []collaboration.AgentRegistration{
				{ID: "parent", SessionID: "clear-me"},
				{ID: "child", SessionID: "child-log", ParentID: "parent"},
				{ID: "peer", SessionID: "leave-me"},
			} {
				if _, err := w.Collaboration.RegisterAgent(t.Context(), agent); err != nil {
					t.Fatal(err)
				}
			}
			for sender, recipient := range map[string]string{"child": "peer", "peer": "child"} {
				if _, err := w.Collaboration.Publish(t.Context(), collaboration.PublishRequest{
					SenderID: sender, RecipientIDs: []string{recipient}, Kind: collaboration.EventPeerNote,
					Origin: collaboration.OriginPeer, IdempotencyKey: "board-note", Body: sender + " note",
				}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := w.WorkspaceDB.Memory.Remember(t.Context(), memory.Record{SourceSessionID: "child-log", Title: "Child learning", Content: "Child result"}); err != nil {
				t.Fatal(err)
			}
			w.Status.Notify(statuscenter.NotificationRecord{Summary: "clear-notice", Owner: statuscenter.ResourceRef{SessionID: "clear-me"}})
			callCore(t, c, "pin", attach.WorkspaceID, coreprotocol.SessionPin, coreprotocol.SessionPinRequest{SessionID: "clear-me", Pinned: true})
			var plan coreprotocol.SessionClearPlan
			decodeResource(t, callCore(t, c, "preview", attach.WorkspaceID, coreprotocol.SessionClearPreview, coreprotocol.SessionClearRequest{SessionID: "clear-me"}), &plan)
			if plan.Keep.KeepMemory != keep || plan.Keep.KeepPrompts != keep || plan.Keep.KeepBoard != keep || plan.Token == "" {
				t.Fatalf("unexpected preview: %+v", plan)
			}
			bad, err := testPayload(coreprotocol.SessionClearRequest{SessionID: "leave-me", Token: plan.Token})
			if err != nil {
				t.Fatal(err)
			}
			result := c.Call(t.Context(), coreprotocol.Request{Owner: c.Owner, ID: "bad", WorkspaceID: attach.WorkspaceID, Method: coreprotocol.SessionClearApply, Payload: bad})
			if result.Error == nil {
				t.Fatal("a preview cleared another session")
			}
			callCore(t, c, "clear", attach.WorkspaceID, coreprotocol.SessionClearApply, coreprotocol.SessionClearRequest{SessionID: "clear-me", Token: plan.Token})
			var registry coreprotocol.SessionRegistry
			decodeResource(t, callCore(t, c, "sessions", attach.WorkspaceID, coreprotocol.ListSessions, coreprotocol.Empty{}), &registry)
			if len(registry) != 1 || registry[0].ID != "leave-me" || registry[0].Pinned {
				t.Fatalf("wrong registry after clear: %+v", registry)
			}
			if _, err := os.Stat(filepath.Join(w.WorkspaceDir, "sessions", "clear-me")); !os.IsNotExist(err) {
				t.Fatalf("session attachments remain: %v", err)
			}
			if _, err := os.Stat(filepath.Join(w.WorkspaceDir, "sessions", "clear-me.db")); !os.IsNotExist(err) {
				t.Fatalf("session database remains: %v", err)
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != "do not delete" {
				t.Fatalf("project file changed: %q, %v", got, err)
			}
			if n := len(w.Status.Notifications(true)); n != 0 {
				t.Fatal("session notices remain")
			}
			restored, err := prompthistory.LoadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if keep {
				want = 2
			}
			if restored.Len() != want || restored.Entries()[want-1].SessionID != "leave-me" {
				t.Fatalf("wrong prompts after reload: %+v", restored.Entries())
			}
			memories, err := w.WorkspaceDB.Memory.List(t.Context(), memory.ListQuery{Limit: 20})
			if keep {
				want++
			}
			if err != nil || len(memories) != want {
				t.Fatalf("wrong learning after clear: %+v, %v", memories, err)
			}
			child, err := w.Collaboration.Page(t.Context(), collaboration.PageQuery{SenderID: "child"})
			if err != nil || (len(child.Events) == 1) != keep {
				t.Fatalf("child Board note after clear: %+v, %v", child, err)
			}
			peer, err := w.Collaboration.Page(t.Context(), collaboration.PageQuery{SenderID: "peer"})
			if err != nil || len(peer.Events) != 1 {
				t.Fatalf("clear removed another session's Board note: %+v, %v", peer, err)
			}
		})
	}
}

// A terminal that waits for output, or a search, can take long. It has nothing
// to do with the conversation that the user clears.
func TestSessionClearDoesNotWaitForOtherWork(t *testing.T) {
	r := newInvocationRuntime(t)
	t.Cleanup(func() { _ = r.Close() })
	if err := r.SetPromptHistory(prompthistory.New(), filepath.Join(t.TempDir(), "history.json")); err != nil {
		t.Fatal(err)
	}
	c, ws := resourceConnection(t, r, t.TempDir(), "user")
	var agent workspace.NewSessionResult
	decodeResource(t, callCore(t, c, "new", ws, coreprotocol.NewSession, coreprotocol.InvocationSessionRequest{}), &agent)
	var plan coreprotocol.SessionClearPlan
	decodeResource(t, callCore(t, c, "preview", ws, coreprotocol.SessionClearPreview, coreprotocol.SessionClearRequest{SessionID: agent.SessionID}), &plan)

	a := r.actors()[0]
	count := func(by int) {
		if err := a.inspect(context.Background(), func() { a.inFlight, a.independentJobs = a.inFlight+by, a.independentJobs+by }); err != nil {
			t.Error(err)
		}
	}
	count(1)
	func() {
		defer count(-1)
		callCore(t, c, "clear", ws, coreprotocol.SessionClearApply, coreprotocol.SessionClearRequest{SessionID: agent.SessionID, Token: plan.Token})
	}()
	if err := a.inspect(t.Context(), func() {
		if a.inFlight != 0 || a.independentJobs != 0 || a.ws.SessionsByID[agent.SessionID] != nil {
			t.Errorf("%d jobs, %d independent, session is cleared: %v", a.inFlight, a.independentJobs, a.ws.SessionsByID[agent.SessionID] == nil)
		}
	}); err != nil {
		t.Fatal(err)
	}
}
