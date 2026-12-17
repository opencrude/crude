package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"crude/app/internal/corefiles"

	"crude/workspace/terminalruntime"

	"github.com/tinylib/msgp/msgp"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/terminalvt"
	"crude/workspace"
)

func TestCoreHandoverMatchingHelperStopsOnlyIdleOwner(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(map[bool]string{false: "idle", true: "attached"}[busy], func(t *testing.T) {
			home := coreTestHome(t)
			t.Setenv("CRUDE_HOME", home)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			client, err := ConnectCore(ctx, home, core.NewClientID())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			owner, err := readCoreOwner(home)
			if err != nil {
				t.Fatal(err)
			}
			if !busy {
				_ = client.Close()
			}
			err = handoverCore(ctx, home)
			if busy {
				if err == nil {
					t.Fatal("automatic handover stopped an attached owner")
				}
				refusal, ok := errors.AsType[*coreHandoverRefusal](err)
				if !ok || !strings.Contains(refusal.Error(), "window is connected") || strings.Contains(refusal.Error(), "exit status") {
					t.Fatalf("the window needs the actual blocker, not process diagnostics: %v", err)
				}
				current, readErr := readCoreOwner(home)
				if readErr != nil || current != owner {
					t.Fatalf("busy owner changed: %+v %v", current, readErr)
				}
				if _, err := CoreStatus(ctx, home); err != nil {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Lstat(coreOwnerPath(home)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("settled owner descriptor remains: %v", err)
				}
				if _, err := os.Stat(owner.Executable); err != nil {
					t.Fatalf("settled helper was pruned without lifecycle proof: %v", err)
				}
				if err := prepareCoreStart(ctx, home); err != nil {
					t.Fatalf("owner did not release lifetime: %v", err)
				}
			}
		})
	}
}

// Another reopening window wins the race to start a new core while this
// window is between probes of the retiring owner's lifetime lock.
func TestCoreHandoverDoesNotWaitForSuccessorToExit(t *testing.T) {
	home := coreTestHome(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	lock, err := lockCoreLifetime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	old, err := installCoreOwner(home)
	if err != nil {
		t.Fatal(err)
	}
	// Hold the lifetime through the helper's exit, independently of how
	// fast a native or race-enabled process finishes its shutdown.
	host, err := core.New(func(string) (*workspace.Workspace, error) {
		return nil, errors.New("retiring core cannot open workspaces")
	}, filepath.Join(home, "old-receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close() }()
	serving, stop := context.WithCancel(ctx)
	defer stop()
	host.SetOwnerGeneration(old.Generation)
	host.SetLifetimePolicy(false, time.Minute, stop)
	listener, err := corewire.ListenLocal(serving, DataDir(home))
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = core.Serve(serving, host, listener) }()
	defer func() { stop(); <-stopped }()
	var winner coreOwner
	err = handoverPreviousOwner(ctx, home, old, func() {
		<-stopped
		if err := errors.Join(host.Close(), removeCoreOwner(home, old.Generation), lock.Close()); err != nil {
			t.Fatal(err)
		}
		window, err := ConnectCore(ctx, home, core.NewClientID())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = window.Close() })
		winner, err = readCoreOwner(home)
		if err != nil || winner.Generation == old.Generation {
			t.Fatal("second window did not start a successor", err)
		}
	})
	if err != nil {
		t.Fatal("first window waited on the new core:", err)
	}
	if err := handoverCoreWaiting(ctx, home, nil); err != nil {
		t.Fatal("a late mismatch tried to stop the compatible successor:", err)
	}
	if current, err := readCoreOwner(home); err != nil || current != winner || winner.Generation == "" {
		t.Fatal("the first window displaced the second window's core", err)
	}
}

func TestCoreHandoverFencesIdleRetainedWorkspace(t *testing.T) {
	home := coreTestHome(t)
	t.Setenv("CRUDE_HOME", home)
	agents := session.DefaultAgentsConfig()
	profile := agents.Profiles["default"]
	profile.Categories["default"] = session.CategoryConfig{AccountID: "fixture", Model: "fixture-model"}
	agents.Profiles["default"] = profile
	if err := SaveFileConfig(FileConfig{Agents: &agents, Accounts: map[string]provider.Account{"fixture": {ID: "fixture", ProviderID: "openai", Connection: provider.Template{Name: "Fixture", ProviderURL: "http://127.0.0.1:1/v1", APIStandard: "openai", AuthType: provider.AuthNone}}}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "project")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	attached := attach(t, client, root)
	var created workspace.NewSessionResult
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &created); err != nil || created.Error != "" {
		t.Fatalf("create retained backend: %+v %v", created, err)
	}
	if created.SessionID == "" {
		t.Fatal("no backend session created")
	}
	_ = client.Close()
	owner, err := readCoreOwner(home)
	if err != nil {
		t.Fatal(err)
	}
	// Session creation legitimately schedules owned memory maintenance. Do not
	// pretend that detach alone proves the retained backend is idle.
	for {
		status, err := CoreStatus(ctx, home)
		if err != nil {
			t.Fatal(err)
		}
		if len(core.BusyWorkspaces(status)) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("retained session never became idle")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := handoverCore(ctx, home); err != nil {
		t.Fatal("idle retained workspace refused:", err)
	}
	if _, err := os.Stat(owner.Executable); err != nil {
		t.Fatal("retained owner image lost:", err)
	}
	if _, err := readCoreOwner(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old owner did not settle: %v", err)
	}
	client, err = ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	attach(t, client, root)
}

func TestCoreOwnerGenerationPreventsReplacementStop(t *testing.T) {
	home := coreTestHome(t)
	t.Setenv("CRUDE_HOME", home)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	var result coreprotocol.ShutdownResult
	err = client.Call(ctx, "", coreprotocol.CoreShutdownMethod, coreprotocol.ShutdownRequest{ExpectedOwner: strings.Repeat("0", 64)}, &result)
	if err != nil || result.Accepted {
		t.Fatalf("wrong incarnation stopped: %+v %v", result, err)
	}
	t.Setenv(expectedCoreOwnerEnv, strings.Repeat("0", 64))
	if _, err := StopCore(ctx, home, false); err == nil {
		t.Fatal("helper ignored its expected incarnation")
	}
	t.Setenv(expectedCoreOwnerEnv, "")
	if _, err := CoreStatus(ctx, home); err != nil {
		t.Fatal(err)
	}
}

func TestCoreHandoverFailurePreservesOwner(t *testing.T) {
	for _, failure := range []string{"missing", "changed", "cancelled", "timeout"} {
		t.Run(failure, func(t *testing.T) {
			home := coreTestHome(t)
			t.Setenv("CRUDE_HOME", home)
			lock, err := lockCoreLifetime(home)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = lock.Close() }()
			owner, err := installCoreOwner(home)
			if err != nil {
				t.Fatal(err)
			}
			// No process is executing this test-owned image.
			switch failure {
			case "missing":
				if err := os.Remove(owner.Executable); err != nil {
					t.Fatal(err)
				}
			case "changed":
				if err := os.WriteFile(owner.Executable, []byte("changed image"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			if failure == "cancelled" {
				cancel()
			}
			if failure == "timeout" {
				cancel()
				ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			}
			defer cancel()
			if err := handoverCore(ctx, home); err == nil {
				t.Fatal("unsafe handover succeeded")
			}
			current, err := readCoreOwner(home)
			if err != nil || current != owner {
				t.Fatalf("failed handover mutated owner: %+v %v", current, err)
			}
		})
	}
}

func TestCoreLifetimeLockProtectsShutdownAndRecoversCrashDescriptor(t *testing.T) {
	home := coreTestHome(t)
	lock, err := lockCoreLifetime(home)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := installCoreOwner(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if err := prepareCoreStart(ctx, home); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("live shutdown lifetime was treated as absent: %v", err)
	}
	if _, err := readCoreOwner(home); err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := prepareCoreStart(context.Background(), home); err != nil {
		t.Fatalf("crash-left descriptor not recovered: %v", err)
	}
	if _, err := os.Lstat(coreOwnerPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale owner remains: %v", err)
	}
	if _, err := os.Stat(owner.Executable); err != nil {
		t.Fatal(err)
	}
}

func TestConnectCoreWaitsForClosingOwner(t *testing.T) {
	home := coreTestHome(t)
	lock, err := lockCoreLifetime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	owner, err := installCoreOwner(home)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(DataDir(home), "config.json"), []byte(`{"onboarding":{"introduction_completed":true,"ai_setup_reminder_hidden":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "after-close.txt")
	const marker = "A single launch opened this file."
	if err := os.WriteFile(path, []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	term, err := terminalruntime.NewService(terminalruntime.NewManager(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer term.CloseAll()
	pane, err := term.Create(terminalruntime.CreateOptions{Command: os.Args[0], Args: []string{"--client-profile", "closing-core", "--", path}, Cols: 120, Rows: 35})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := term.Acquire(pane.ID, terminalruntime.Controller{ClientID: "test", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	changed, unsubscribe, err := term.Subscribe(pane.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	var release <-chan time.Time
	released, dismissed := false, false
	for {
		page, err := term.Rows(pane.ID, terminalvt.RowRequest{Start: -1})
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, row := range page.Grid.Cells {
			for _, cell := range row {
				text.WriteString(cell.Text)
			}
			text.WriteByte('\n')
		}
		view := text.String()
		if strings.Contains(view, "connect core:") {
			t.Fatalf("the shell exited instead of waiting:\n%s", view)
		}
		if !released && release == nil && strings.Contains(view, "Waiting for the previous Crude process to finish.") {
			// Hold the real lock beyond both the old absence deadline and
			// the former outer 30-second shell connection deadline.
			timer := time.NewTimer(31 * time.Second)
			defer timer.Stop()
			release = timer.C
		}
		if !dismissed && strings.Contains(view, "Trust this folder?") {
			if err := term.Input(lease, []byte("\x1b")); err != nil {
				t.Fatal(err)
			}
			dismissed = true
		}
		if released && strings.Contains(view, marker) && !strings.Contains(view, "Trust this folder?") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the waiting launch did not open the editor:\n%s", view)
		case <-release:
			if current, err := readCoreOwner(home); err != nil || current != owner {
				t.Fatalf("startup modified the closing owner: %+v, %v", current, err)
			}
			if err := errors.Join(removeCoreOwner(home, owner.Generation), lock.Close()); err != nil {
				t.Fatal(err)
			}
			release, released = nil, true
		case <-changed:
		}
	}
	successor, err := readCoreOwner(home)
	if err != nil || successor.Generation == owner.Generation || successor.Cohort != owner.Cohort {
		t.Fatalf("startup did not start a matching successor: %+v, %v", successor, err)
	}
	if n := coreListenCount(t, home); n != 1 {
		t.Fatalf("expected one successor core, got %d listeners", n)
	}
}

func TestConnectCoreWaitsAfterDrainRefusal(t *testing.T) {
	home := coreTestHome(t)
	lock, err := lockCoreLifetime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	owner, err := installCoreOwner(home)
	if err != nil {
		t.Fatal(err)
	}
	host, err := core.New(func(string) (*workspace.Workspace, error) {
		return nil, errors.New("the retiring core must not open workspaces")
	}, filepath.Join(home, "retiring-receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close() }()
	if !host.BeginDrain() {
		t.Fatal("could not start draining the idle fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	serving, stop := context.WithCancel(ctx)
	listener, err := corewire.ListenLocal(serving, DataDir(home))
	if err != nil {
		stop()
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = core.Serve(serving, host, listener)
	}()
	defer func() {
		stop()
		<-stopped
	}()
	if client, err := dialCore(ctx, DataDir(home), core.NewClientID()); client != nil || !isCoreDraining(err) {
		t.Fatalf("the old listener did not refuse with a drain result: %v", err)
	}

	var retirementErr error
	waited := 0
	client, err := connectCoreWaiting(ctx, home, core.NewClientID(), func() {
		waited++
		stop()
		<-stopped
		retirementErr = errors.Join(host.Close(), removeCoreOwner(home, owner.Generation), lock.Close())
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	if waited != 1 || retirementErr != nil {
		t.Fatalf("startup did not wait for one exact retirement: waited %d, %v", waited, retirementErr)
	}
	if successor, err := readCoreOwner(home); err != nil || successor.Generation == owner.Generation {
		t.Fatalf("startup did not connect to a successor: %+v, %v", successor, err)
	}
}

func TestCoreOwnerRejectsUnsafeDescriptor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode/symlink assertions; Windows ACL validated by native gate")
	}
	home := coreTestHome(t)
	lock, err := lockCoreLifetime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	owner, err := installCoreOwner(home)
	if err != nil {
		t.Fatal(err)
	}
	path := coreOwnerPath(home)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readCoreOwner(home); err == nil {
		t.Fatal("public descriptor accepted")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if _, err := readCoreOwner(home); err == nil {
		t.Fatal("symlink descriptor accepted")
	}
	if err := removeCoreOwner(home, owner.Generation); err == nil {
		t.Fatal("unsafe descriptor removed")
	}
}

func TestConnectCoreTransportFailureNeverStagesOrSpawns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix invalid-endpoint fixture")
	}
	home := coreTestHome(t)
	if err := os.MkdirAll(filepath.Join(DataDir(home), "corewire"), 0o700); err != nil {
		t.Fatal(err)
	}
	addr, err := corewire.LocalAddress(DataDir(home))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(addr, []byte("not a socket"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ConnectCore(context.Background(), home, core.NewClientID()); err == nil {
		t.Fatal("invalid endpoint accepted")
	}
	if _, err := os.Lstat(corefiles.ImageDir(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("transport failure staged executable: %v", err)
	}
	if raw, err := os.ReadFile(addr); err != nil || string(raw) != "not a socket" {
		t.Fatalf("endpoint modified: %q %v", raw, err)
	}
}

func TestConnectCoreMismatchWithoutOwnerNeverStagesOrSpawns(t *testing.T) {
	sameLayout := func(b []byte) ([]byte, error) {
		welcome := coreprotocol.Welcome{Schema: coreprotocol.Schema, Build: "other-cohort", Fault: &coreprotocol.Fault{Code: "build_mismatch", Message: "other owner"}}
		return welcome.MarshalMsg(b)
	}
	// Another build's Welcome may have a different tuple length; only its
	// frozen [Schema, Build] prefix is shared. It must still be a mismatch.
	foreignLayout := func(b []byte) ([]byte, error) {
		b = msgp.AppendArrayHeader(b, 4)
		b = msgp.AppendString(b, "older-protocol")
		b = msgp.AppendString(b, "older-cohort")
		b = msgp.AppendNil(b)
		return msgp.AppendString(b, "fields this build does not know"), nil
	}
	for name, encode := range map[string]func([]byte) ([]byte, error){"same layout": sameLayout, "foreign layout": foreignLayout} {
		t.Run(name, func(t *testing.T) { connectCoreMismatchWithoutOwner(t, encode) })
	}
}

func connectCoreMismatchWithoutOwner(t *testing.T, encode func([]byte) ([]byte, error)) {
	home := coreTestHome(t)
	if err := os.MkdirAll(DataDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listener, err := corewire.ListenLocal(ctx, DataDir(home))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		carrier := corewire.NewMux(conn, corewire.CarrierLocal, false)
		defer func() { _ = carrier.Close() }()
		stream, err := carrier.AcceptStream(ctx)
		if err != nil {
			done <- err
			return
		}
		if _, err := corewire.NewReader(stream, 64<<10).Next(); err != nil {
			done <- err
			return
		}
		message := corewire.NewMessage()
		defer message.Release()
		message.B, err = encode(message.B)
		if err == nil {
			err = message.Send(stream)
		}
		if err == nil {
			// Wait for the rejected client to close before releasing the carrier.
			_, _ = corewire.NewReader(stream, 1).Next()
		}
		done <- err
	}()
	_, err = ConnectCore(ctx, home, core.NewClientID())
	if _, ok := errors.AsType[*CoreHandoverError](err); !ok {
		t.Fatalf("mismatch did not expose safe handover failure: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(corefiles.ImageDir(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mismatch staged an executable: %v", err)
	}
}

func TestConnectCoreSameCohortDifferentImageKeepsOwner(t *testing.T) {
	home := coreTestHome(t)
	if err := os.MkdirAll(DataDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := core.New(func(string) (*workspace.Workspace, error) { return nil, errors.New("unexpected workspace") }, filepath.Join(DataDir(home), "test-receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	r.SetBuildID("different-native-image")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listener, err := corewire.ListenLocal(ctx, DataDir(home))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- core.Serve(ctx, r, listener) }()
	defer func() {
		cancel()
		_ = listener.Close()
		if cleanupErr := <-done; cleanupErr != nil {
			t.Logf("Cleanup join: %v", cleanupErr)
		}
	}()
	client, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	var status coreprotocol.CoreStatus
	if err := client.Call(ctx, "", coreprotocol.CoreStatusMethod, &coreprotocol.Empty{}, &status); err != nil || status.BuildID != "different-native-image" {
		t.Fatalf("same-cohort owner was not retained: %+v %v", status, err)
	}
	if _, err := os.Lstat(corefiles.ImageDir(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("matching cohort staged a replacement image: %v", err)
	}
}

func TestCoreHandoverRunningHelperTimeoutPreservesDescriptor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix exact-process shell fixture")
	}
	home := coreTestHome(t)
	lock, err := lockCoreLifetime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := os.MkdirAll(corefiles.ImageDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(corefiles.ImageDir(home), "crude-core-timeout")
	// exec avoids an orphan descendant when CommandContext stops this helper.
	if err := os.WriteFile(image, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(image)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := corefiles.Digest(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	owner := coreOwner{Generation: strings.Repeat("1", 64), Executable: image, Digest: digest, Cohort: "test", Schema: "test"}
	if err := publishCoreOwner(coreOwnerPath(home), owner); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := handoverCore(ctx, home); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("helper deadline not surfaced: %v", err)
	}
	current, err := readCoreOwner(home)
	if err != nil || current != owner {
		t.Fatalf("helper timeout mutated owner: %+v %v", current, err)
	}
}

func handoverCore(ctx context.Context, home string) error {
	owner, err := readCoreOwner(home)
	if err != nil {
		return err
	}
	return handoverPreviousOwner(ctx, home, owner, nil)
}

// An update restart stops the older core while the reopened window starts.
// The window can reach the old core, see another build and run the old
// image's stop helper after that core already ended. The helper then fails
// ("core stop unavailable"); the window must continue to a new core instead
// of reporting that it cannot hand over and leaving a dead screen. A helper
// that fails while the endpoint still answers stays an error.
func TestUpdateRestartHandoverAfterTheOlderCoreEnded(t *testing.T) {
	home := coreTestHome(t)
	t.Setenv("CRUDE_HOME", home)
	// The staged owner image is this test binary; run its real --core-stop.
	t.Setenv("CRUDE_APP_TEST_MAIN", "1")
	if _, err := installCoreOwner(home); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := handoverCore(ctx, home); err != nil {
		t.Fatalf("handover after the older core ended: %v", err)
	}

	listener, err := corewire.ListenLocal(ctx, DataDir(home))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	err = handoverCore(ctx, home)
	if _, ok := errors.AsType[*CoreHandoverError](err); !ok {
		t.Fatalf("a failed stop of a core that still answers was accepted: %v", err)
	}
}
