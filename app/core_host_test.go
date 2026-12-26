package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/testhome"
)

// TestMain lets this test binary act as the crude executable: spawnCore and
// the helpers below re-execute it with core flags.
func TestMain(m *testing.M) {
	approveCoreStart = func() error { return nil } // local test binaries never ask for host privileges
	if runtime.GOOS == "windows" && len(os.Args) == 2 && os.Args[1] == detachedForegroundFixture {
		os.Exit(runDetachedForegroundFixture())
	}
	if code, ok := runRestartFixture(); ok {
		os.Exit(code)
	}
	if os.Getenv("CRUDE_APP_TEST_MAIN") == "1" {
		os.Exit(Main())
	}
	os.Exit(testhome.Run(m))
}

const detachedForegroundFixture = "--test-detached-pty-foreground"

func runDetachedForegroundFixture() int {
	// Do not install a Ctrl+C handler. The test expects the native default
	// console handler to terminate this process with STATUS_CONTROL_C_EXIT.
	if err := os.WriteFile("readiness.txt", []byte("started"), 0600); err != nil {
		return 2
	}
	if _, err := os.Stdout.WriteString("DETACHED_CONTROL_READY\r\n"); err != nil {
		return 3
	}
	if err := os.WriteFile("readiness.txt", []byte("wrote output"), 0600); err != nil {
		return 4
	}
	time.Sleep(30 * time.Second)
	_, _ = os.Stdout.WriteString("MUST_NOT_COMPLETE\r\n")
	return 0
}

// coreTestHome isolates every core path (socket, config, sessions, logs). Unix
// socket paths are length-limited, so Unix homes use the real /tmp directory.
func coreTestHome(t *testing.T) string {
	t.Helper()
	parent := "/tmp"
	if runtime.GOOS == "windows" {
		parent = ""
	} else {
		var err error
		parent, err = filepath.EvalSymlinks(parent)
		if err != nil {
			t.Fatal(err)
		}
	}
	home, err := os.MkdirTemp(parent, "crc")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// A re-executed test binary is a development build: without an explicit
	// profile it would select the development profile beside this one.
	t.Setenv("CRUDE_HOME", home)
	t.Setenv("CRUDE_APP_TEST_MAIN", "1")
	t.Cleanup(func() { removeCoreHome(t, home) })
	return home
}

// removeCoreHome stops the test's cores and deletes their home. A core keeps
// its copied executable and databases open until its process exits, a moment
// after it stops answering. A core that an autostart race launched late can
// also start after the first one stopped, and it then waits a minute for
// clients. On Windows a single stop and removal left about 100 MB behind on
// every test run, so both repeat until the home is gone.
func removeCoreHome(t *testing.T, home string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = StopCore(ctx, home, true)
		cancel()
		waitCoreGone(t, home, 15*time.Second)
		err := os.RemoveAll(home)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("the test core's home was not removed; a core process may still run: %v", err)
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func waitCoreGone(t *testing.T, home string, limit time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := CoreStatus(ctx, home)
		cancel()
		if err != nil {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func coreListenCount(t *testing.T, home string) int {
	t.Helper()
	raw, err := os.ReadFile(CoreLogPath(home))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(raw), "[CORE] listening")
}

func attach(t *testing.T, client *coreclient.Client, root string) coreprotocol.AttachResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var result coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &result); err != nil {
		t.Fatalf("attach %s: %v", root, err)
	}
	return result
}

func TestConnectCoreAutostartConvergesOnOneOwner(t *testing.T) {
	home := coreTestHome(t)
	const shells = 6
	clients := make([]*coreclient.Client, shells)
	errs := make([]error, shells)
	var wg sync.WaitGroup
	for i := range shells {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			clients[i], errs[i] = ConnectCore(ctx, home, core.NewClientID())
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("shell %d: %v", i, err)
		}
		defer func() { _ = clients[i].Close() }()
	}
	if n := coreListenCount(t, home); n != 1 {
		t.Fatalf("expected exactly one core to own the endpoint, %d listened", n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	status, err := CoreStatus(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if status.Clients != shells {
		t.Fatalf("core sees %d shells, want %d", status.Clients, shells)
	}
}

func TestSecondShellSharesWorkspaceAndSurvivesFirstShellExit(t *testing.T) {
	home := coreTestHome(t)
	root := filepath.Join(home, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	second, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	a, b := attach(t, first, root), attach(t, second, root)
	if a.WorkspaceID == "" || a.WorkspaceID != b.WorkspaceID {
		t.Fatalf("shells attached different workspaces: %q vs %q", a.WorkspaceID, b.WorkspaceID)
	}
	status, err := CoreStatus(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Workspaces) != 1 {
		t.Fatalf("one project must have one retained workspace, got %d", len(status.Workspaces))
	}

	_ = first.Close()
	var snapshot coreprotocol.WorkspaceSnapshot
	if err := second.Call(ctx, b.WorkspaceID, coreprotocol.Snapshot, &coreprotocol.Empty{}, &snapshot); err != nil {
		t.Fatalf("remaining shell lost its workspace after the first exited: %v", err)
	}
	if snapshot.ID != b.WorkspaceID {
		t.Fatalf("snapshot for %q, want %q", snapshot.ID, b.WorkspaceID)
	}
	if status, err = CoreStatus(ctx, home); err != nil || status.Clients != 1 || len(status.Workspaces) != 1 {
		t.Fatalf("after first shell exit: status=%+v err=%v", status, err)
	}
}

func TestCoreStopRefusesAttachedShellsUnlessForced(t *testing.T) {
	home := coreTestHome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	shell, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = shell.Close() }()
	root := t.TempDir()
	attach(t, shell, root)
	status, err := CoreStatus(ctx, home)
	if err != nil || status.Clients != 1 || !strings.Contains(status.WindowDetail, root) {
		t.Fatalf("missing connected folder: %+v %v", status, err)
	}
	result, err := StopCore(ctx, home, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Accepted || !strings.Contains(result.Reason, "1 Crude window is connected") || !strings.Contains(result.Reason, root) {
		t.Fatalf("stop with an attached shell must be refused: %+v", result)
	}
	if result, err = StopCore(ctx, home, true); err != nil || !result.Accepted {
		t.Fatalf("forced stop: %+v %v", result, err)
	}
	if !waitCoreGone(t, home, 15*time.Second) {
		t.Fatal("core still answering after accepted stop")
	}
}

func TestCLICoreStopWithoutReplyReportsAnUnknownResult(t *testing.T) {
	home := coreTestHome(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := DataDir(home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := listenCore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	received := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			received <- err
			return
		}
		carrier := corewire.NewMux(conn, corewire.CarrierLocal, false)
		defer carrier.Close()
		stream, err := carrier.AcceptStream(ctx)
		if err == nil {
			_, err = corewire.NewReader(stream, coreprotocol.LifecycleMaxMessage).Next()
		}
		received <- err
		// The callback saw the command. Do not send a reply.
	}()
	var stderr bytes.Buffer
	code, handled := handleCoreCommands(&stderr, CLIFlags{CoreStop: true})
	if err := <-received; err != nil {
		t.Fatalf("the stop request did not reach the core: %v", err)
	}
	first, detail, _ := strings.Cut(stderr.String(), "\n")
	if !handled || code != 1 || first != "Crude could not confirm that it stopped. Run crude --core-status before you try again." ||
		!strings.HasPrefix(detail, "Details: ") {
		t.Fatalf("stop reported a refusal or a success without evidence: code=%d stderr=%q", code, stderr.String())
	}
}

func TestIdleCoreExitsAfterGraceAndServerModeStays(t *testing.T) {
	home := coreTestHome(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	idle := exec.Command(exe, "--core", "--core-grace", "500ms")
	if err := idle.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- idle.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("idle core exit: %v", err)
		}
	case <-time.After(20 * time.Second):
		_ = idle.Process.Kill()
		t.Fatal("idle core did not exit after its grace period")
	}

	server := exec.Command(exe, "--core", "--server", "--core-grace", "200ms")
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := CoreStatus(ctx, home)
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server core never listened: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := CoreStatus(ctx, home)
	if err != nil || !status.Server {
		t.Fatalf("server core must stay up with zero shells: %+v %v", status, err)
	}
}

// The first shell starts the core; a second, simultaneous shell shares its
// workspace, and closing the first leaves the second and the core running.
func TestFirstCoreStartSharesTheWorkspaceWithASecondShell(t *testing.T) {
	home := coreTestHome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	if !first.LocalHost() {
		t.Fatal("a same-user local shell lost local host administration")
	}
	root := filepath.Join(home, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	opened := attach(t, first, root)
	second, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	if got := attach(t, second, root); got.WorkspaceID != opened.WorkspaceID {
		t.Fatal("two shells on one computer opened different workspaces")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := CoreStatus(ctx, home); err != nil || second.Err() != nil {
		t.Fatalf("the second shell lost the core when the first closed: %v, %v", err, second.Err())
	}
}

// TestStartCoreFromThisImage is a helper process: with CRUDE_TEST_START_CORE
// set to a profile, it starts that profile's core from its own executable,
// like a shell does, and quits.
func TestStartCoreFromThisImage(t *testing.T) {
	home := os.Getenv("CRUDE_TEST_START_CORE")
	if home == "" {
		return
	}
	// testhome cleared the profile for this process, and the core it starts
	// runs this executable again, which must then run Main, not the tests.
	t.Setenv("CRUDE_HOME", home)
	t.Setenv("CRUDE_APP_TEST_MAIN", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}

// startCoreFrom starts home's core from the executable exe and waits for it.
func startCoreFrom(t *testing.T, ctx context.Context, exe, home string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestStartCoreFromThisImage$", "-test.count=1")
	cmd.Env = append(os.Environ(), "CRUDE_APP_TEST_MAIN=0", "CRUDE_TEST_START_CORE="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("start the core from %s: %v: %s", exe, err, out)
	}
}
