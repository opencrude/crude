package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/types/setting"
	"crude/workspace"
)

type startupTestOwner struct {
	mu        sync.Mutex
	settings  setting.Onboarding
	saves     atomic.Int32
	afterSave func()
}

func (o *startupTestOwner) StartupSnapshot(context.Context) (coreprotocol.StartupSnapshot, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return coreprotocol.StartupSnapshot{Onboarding: o.settings, ShowIntroduction: !o.settings.IntroductionCompleted}, nil
}

func (o *startupTestOwner) ReadStartupSettings(context.Context) (setting.App, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return setting.App{Onboarding: o.settings}, nil
}

func (o *startupTestOwner) SaveStartup(_ context.Context, edits []setting.Edit) (setting.Onboarding, error) {
	o.saves.Add(1)
	o.mu.Lock()
	settings := setting.App{Onboarding: o.settings}
	err := setting.ApplyEdits(&settings, edits)
	if err == nil {
		o.settings = settings.Onboarding
	}
	out := o.settings
	o.mu.Unlock()
	if o.afterSave != nil {
		o.afterSave()
	}
	return out, err
}

func newStartupTestCore(t *testing.T, owner *startupTestOwner) *core.Runtime {
	t.Helper()
	t.Setenv("CRUDE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	r, err := core.New(func(string) (*workspace.Workspace, error) {
		t.Error("startup operation constructed a workspace")
		return nil, errors.New("startup must not attach")
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetStartupOwner(owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func startupTestEdit(field string) []setting.Edit {
	return []setting.Edit{{Path: []string{"onboarding", field}, After: json.RawMessage(`true`)}}
}

func startupTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestStartupClientExplicitInspectReconnectsAfterDialAndConnectionFailure(t *testing.T) {
	owner := &startupTestOwner{}
	r := newStartupTestCore(t, owner)
	var dials atomic.Int32
	dialFailure := errors.New("selected core is unavailable")
	var serverConn net.Conn
	s := &StartupClient{ClientID: "startup-reconnect"}
	s.Dial = func(ctx context.Context, id string) (*coreclient.Client, error) {
		if dials.Add(1) == 1 {
			return nil, dialFailure
		}
		a, b := net.Pipe()
		serverConn = a
		go func() { _ = core.ServeConnection(t.Context(), r, a) }()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(b), id)
	}
	t.Cleanup(func() { _ = s.Close() })
	root := t.TempDir()
	if _, err := s.Inspect(startupTestContext(t), root); !errors.Is(err, dialFailure) || dials.Load() != 1 {
		t.Fatalf("connection error hidden or automatically retried: dials=%d err=%v", dials.Load(), err)
	}
	out, err := s.Inspect(startupTestContext(t), root)
	if err != nil || !out.ShowIntroduction || out.Root != root || dials.Load() != 2 {
		t.Fatalf("explicit retry did not reconnect: %+v dials=%d err=%v", out, dials.Load(), err)
	}
	old := s.Client
	if err := serverConn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-old.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("client did not observe transport close")
	}
	if dials.Load() != 2 {
		t.Fatal("transport loss reconnected without an explicit action")
	}
	if _, err := s.Inspect(startupTestContext(t), root); err != nil || dials.Load() != 3 || s.Client == old {
		t.Fatalf("next Inspect did not replace disconnected client: dials=%d err=%v", dials.Load(), err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil || s.Client != nil {
		t.Fatalf("Close is not idempotent: %v", err)
	}
}

func TestStartupClientUncertainSaveIsNotReplayed(t *testing.T) {
	owner := &startupTestOwner{}
	r := newStartupTestCore(t, owner)
	var dials atomic.Int32
	var mu sync.Mutex
	var serverConn net.Conn
	owner.afterSave = func() {
		mu.Lock()
		defer mu.Unlock()
		// Commit succeeds, but its acknowledgement is lost on the actual wire.
		_ = serverConn.Close()
	}
	s := &StartupClient{ClientID: "startup-uncertain"}
	s.Dial = func(ctx context.Context, id string) (*coreclient.Client, error) {
		dials.Add(1)
		a, b := net.Pipe()
		mu.Lock()
		serverConn = a
		mu.Unlock()
		go func() { _ = core.ServeConnection(t.Context(), r, a) }()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(b), id)
	}
	t.Cleanup(func() { _ = s.Close() })
	_, err := s.Save(startupTestContext(t), startupTestEdit("introduction_completed"))
	var uncertain *coreclient.UncertainError
	if !errors.As(err, &uncertain) || uncertain.RequestID == "" {
		t.Fatalf("lost acknowledgement was not surfaced as uncertain: %v", err)
	}
	if dials.Load() != 1 || owner.saves.Load() != 1 {
		t.Fatalf("uncertain mutation replayed: dials=%d saves=%d", dials.Load(), owner.saves.Load())
	}
	out, err := s.Inspect(startupTestContext(t), t.TempDir())
	if err != nil || !out.Onboarding.IntroductionCompleted || out.ShowIntroduction || dials.Load() != 2 || owner.saves.Load() != 1 {
		t.Fatalf("explicit Inspect did not recover committed state without replay: %+v dials=%d saves=%d err=%v", out, dials.Load(), owner.saves.Load(), err)
	}
}

func TestStartupBrowseRecoversWhenNavigationDiscoversSessionLoss(t *testing.T) {
	// The core disappears while the current client still looks healthy. Do not
	// wait for Client.Done before navigating: the navigation discovers the loss.
	r := newStartupTestCore(t, &startupTestOwner{})
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	reached := make(chan struct{})
	holdingCore(t, a, coreprotocol.StartupBrowse, reached, nil)
	var ids []string
	opts := Options{Root: root, ClientID: "shell", Namespace: "selected-host", Dial: func(ctx context.Context, id string) (*coreclient.Client, error) {
		ids = append(ids, id)
		if len(ids) == 1 {
			return coreclient.Dial(ctx, coreclient.SingleCarrier(b), id)
		}
		server, peer := net.Pipe()
		go func() { _ = core.ServeConnection(t.Context(), r, server) }()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(peer), id)
	}}
	ctx := startupTestContext(t)
	s, err := ConnectStartup(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go func() {
		select {
		case <-reached:
		case <-ctx.Done():
		}
		_ = a.Close()
	}()
	page, err := s.Browse(ctx, coreprotocol.StartupBrowseRequest{Path: root})
	if err != nil || page.Path != root || len(page.Entries) != 1 || page.Entries[0].Name != "project" {
		t.Fatalf("explicit browse did not return the selected folder: %+v, %v", page, err)
	}
	if len(ids) != 2 || ids[0] != opts.attachmentID() || ids[1] != ids[0] {
		t.Fatalf("expected one replacement for the selected identity, got %v", ids)
	}
}

// holdingCore speaks the session protocol and never answers the held method,
// leaving that command awaiting delivery while the others are served.
func holdingCore(t testing.TB, conn net.Conn, held string, reached chan struct{}, answer func(coreprotocol.Open, []byte) coreprotocol.Value) {
	t.Helper()
	ch := reached
	var once sync.Once
	m := corewire.NewMux(conn, corewire.CarrierLocal, false)
	t.Cleanup(func() { _ = m.Close() })
	go func() {
		control, err := m.AcceptStream(context.Background())
		if err != nil {
			return
		}
		body, err := corewire.NewReader(control, 1<<16).Next()
		if err != nil {
			return
		}
		var hello coreprotocol.Hello
		_ = coreprotocol.Decode(body, &hello)
		welcome := coreprotocol.Welcome{Owner: coreprotocol.Owner{ClientID: hello.ClientID, Epoch: 1}, SessionID: "held", Secret: "held", Schema: coreprotocol.Schema, Build: hello.Build, Grace: time.Second}
		reply, _ := coreprotocol.Marshal(&welcome)
		_ = corewire.WriteMessage(control, reply)
		go func() {
			if _, err := control.Read(make([]byte, 1)); errors.Is(err, io.EOF) {
				end, _ := coreprotocol.Marshal(&coreprotocol.SessionEnd{Reason: "closed"})
				_ = corewire.WriteMessage(control, end)
				_ = control.CloseWrite()
			}
		}()
		for {
			s, err := m.AcceptStream(context.Background())
			if err != nil {
				return
			}
			go func() {
				body, err := corewire.NewReader(s, corewire.MaxMessage).Next()
				if err != nil {
					return
				}
				var open coreprotocol.Open
				rest, err := coreprotocol.DecodePrefix(body, &open)
				if err != nil || open.Kind != coreprotocol.StreamCommand {
					<-m.Done()
					return
				}
				if open.Method == held {
					once.Do(func() { close(ch) })
					<-m.Done()
					return
				}
				out, _ := coreprotocol.Marshal(&coreprotocol.Reply{Final: true})
				value, _ := coreprotocol.Marshal(answer(open, rest))
				_ = corewire.WriteMessage(s, append(out, value...))
				_ = s.CloseWrite()
				// Consume the client's final ACK and FIN. Unread bytes keep a
				// mux slot even when both directions have sent their FIN.
				_, _ = io.Copy(io.Discard, s)
				_ = s.Close()
			}()
		}
	}()
}

func TestStartupClientPendingBrowseDoesNotSerializeInspectOrSaveAndCancels(t *testing.T) {
	var dials atomic.Int32
	dropped := make(chan struct{})
	var mu sync.Mutex
	settings := setting.Onboarding{}
	s := &StartupClient{ClientID: "startup-cancel-browse"}
	s.Dial = func(ctx context.Context, id string) (*coreclient.Client, error) {
		dials.Add(1)
		a, b := net.Pipe()
		holdingCore(t, a, coreprotocol.StartupBrowse, dropped, func(open coreprotocol.Open, payload []byte) coreprotocol.Value {
			mu.Lock()
			defer mu.Unlock()
			if open.Method == coreprotocol.StartupSave {
				var in coreprotocol.StartupSaveRequest
				_ = coreprotocol.Decode(payload, &in)
				app := setting.App{Onboarding: settings}
				_ = setting.ApplyEdits(&app, in.Edits)
				settings = app.Onboarding
				return &settings
			}
			var in coreprotocol.StartupInspectRequest
			_ = coreprotocol.Decode(payload, &in)
			return &coreprotocol.StartupSnapshot{Root: in.Root, Onboarding: settings, ShowIntroduction: !settings.IntroductionCompleted}
		})
		return coreclient.Dial(ctx, coreclient.SingleCarrier(b), id)
	}
	t.Cleanup(func() { _ = s.Close() })
	browseCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	root := t.TempDir()
	go func() {
		_, err := s.Browse(browseCtx, coreprotocol.StartupBrowseRequest{Path: root})
		result <- err
	}()
	select {
	case <-dropped:
	case <-time.After(3 * time.Second):
		t.Fatal("Browse never reached framed core")
	}
	if _, err := s.Inspect(startupTestContext(t), root); err != nil {
		t.Fatalf("pending Browse blocked independent Inspect: %v", err)
	}
	if saved, err := s.Save(startupTestContext(t), startupTestEdit("ai_setup_reminder_hidden")); err != nil || !saved.AISetupReminderHidden {
		t.Fatalf("pending Browse blocked independent Save: %+v, %v", saved, err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Browse cancellation not visible: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Browse ignored context cancellation")
	}
	out, err := s.Inspect(startupTestContext(t), root)
	if err != nil || !out.Onboarding.AISetupReminderHidden || dials.Load() != 1 {
		t.Fatalf("cancelled Browse broke independent connection/state: %+v dials=%d err=%v", out, dials.Load(), err)
	}
}
