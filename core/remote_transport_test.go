package core

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/core/remoteaccess"
	"crude/core/remotelink"
	"crude/internal/buildinfo"
	"crude/types/setting"
	"crude/workspace"
)

// remoteJourney is a core with its local socket and a web endpoint that
// serves device links, as the application's remote access endpoint does.
type remoteJourney struct {
	r        *Runtime
	access   *remoteaccess.Authority
	localDir string
	url      string
	clock    atomic.Int64
	created  atomic.Int32
}

func remoteJourneyFixture(t *testing.T) *remoteJourney {
	t.Helper()
	f := &remoteJourney{}
	f.clock.Store(time.Now().UnixNano())
	r, err := New(func(root string) (*workspace.Workspace, error) {
		f.created.Add(1)
		return workspace.NewWorkspace(root, "", "remote-test", setting.Settings{}, coreTestLogger{}), nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(func() { _ = r.Close() })
	if r.buildID() != buildinfo.ExecutableID() {
		t.Fatal("runtime default build identity differs from the running SDK image")
	}
	access, err := remoteaccess.Open(remotePrivateTestDir(t), remoteaccess.Options{Config: remoteTestConfig(), Now: func() time.Time { return time.Unix(0, f.clock.Load()) }})
	if err != nil {
		t.Fatal(err)
	}
	f.access = access
	if err := r.SetRemoteAccess(access); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	// Use the actual ownership-checked local endpoint, not a network socket
	// relabelled as local. A short path is required by sockaddr_un.
	dir, err := os.MkdirTemp("", "crude-remote-")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	f.localDir = dir
	l, err := corewire.ListenLocal(ctx, dir)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { _ = Serve(ctx, r, l) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		socket, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		wg.Add(1)
		defer wg.Done()
		_ = ServeLink(ctx, r, remotelink.WebSocket(socket))
		_ = socket.CloseNow()
	}))
	f.url = server.URL
	access.Publish(server.URL+"/", nil)
	t.Cleanup(func() {
		cancel()
		_ = l.Close()
		server.Close()
		wg.Wait()
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return f
}

func (f *remoteJourney) localDial(ctx context.Context) (corewire.Conn, error) {
	c, err := corewire.DialLocal(ctx, f.localDir)
	if err != nil {
		return nil, err
	}
	return corewire.NewMux(c, corewire.CarrierLocal, true), nil
}

// dial is the carrier of a paired device: a new end-to-end link each time.
func (f *remoteJourney) dial(identity *remotelink.Identity) coreclient.Dialer {
	return coreclient.LinkCarrier(f.url, identity, f.access.Fingerprint())
}

// pair runs one pairing the way the owner and a device do it, and returns
// the device's identity and its id on the host.
func (f *remoteJourney) pair(t *testing.T, admin *coreclient.Client, name string, accept bool) (*remotelink.Identity, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	identity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.OpenRemotePairing(ctx); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		result remotelink.ClientResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		link, result, err := coreclient.DialLink(ctx, f.url, remotelink.ClientConfig{
			Identity: identity, CoreFingerprint: f.access.Fingerprint(), Pair: true, DeviceName: name,
			Confirm: func(context.Context, remotelink.Comparison) (bool, error) { return true, nil },
		})
		if link != nil {
			_ = link.Close()
		}
		done <- outcome{result, err}
	}()
	for revision := uint64(0); ; {
		view, err := admin.WatchRemoteAccess(ctx, revision)
		if err != nil {
			t.Fatal(err)
		}
		revision = view.Revision
		if len(view.Pairing.Requests) > 0 {
			if err := admin.DecideRemotePairing(ctx, view.Pairing.Requests[0].ID, accept); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	got := <-done
	return identity, got.result.DeviceID, got.err
}

func remoteClient(t *testing.T, dial coreclient.Dialer, id string) *coreclient.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, err := coreclient.Dial(ctx, dial, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func remoteFault(t *testing.T, err error, code string) {
	t.Helper()
	var f *coreprotocol.Fault
	if !errors.As(err, &f) || f == nil || f.Code != code {
		t.Fatalf("want fault %s, got %v", code, err)
	}
}

func remoteRefused(t *testing.T, err error, code string) {
	t.Helper()
	var refused *remotelink.RefusedError
	if !errors.As(err, &refused) || refused.Code != code {
		t.Fatalf("want refusal %s, got %v", code, err)
	}
}

func remoteHello(t *testing.T, conn corewire.Conn, hello coreprotocol.Hello) (coreprotocol.Welcome, corewire.Stream) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, err := conn.OpenStream(ctx, corewire.ClassControl)
	if err != nil {
		t.Fatal(err)
	}
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	encoded, err := coreprotocol.Marshal(&hello)
	if err != nil {
		t.Fatal(err)
	}
	if err := corewire.WriteMessage(s, encoded); err != nil {
		t.Fatal(err)
	}
	body, err := corewire.NewReader(s, 64<<10).Next()
	if err != nil {
		t.Fatal(err)
	}
	var welcome coreprotocol.Welcome
	if err := coreprotocol.Decode(body, &welcome); err != nil {
		t.Fatal(err)
	}
	if welcome.Fault != nil {
		_ = s.CloseWrite()
	}
	return welcome, s
}

func TestRemoteTransportPairResumeRevokeJourney(t *testing.T) {
	f := remoteJourneyFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	admin := remoteClient(t, f.localDial, "host-admin")

	// The owner's no, a closed window and an expired window admit nothing.
	// A refused request leaves the window open for the owner's own device.
	if _, _, err := f.pair(t, admin, "Refused", false); err == nil {
		t.Fatal("refused device paired")
	} else {
		remoteRefused(t, err, remotelink.CodePairingRefused)
	}
	if view, err := admin.RemoteAccess(ctx); err != nil || !view.Pairing.Open || len(view.Devices) != 0 {
		t.Fatalf("after a refusal: %+v %v", view, err)
	}
	if err := admin.CloseRemotePairing(ctx); err != nil {
		t.Fatal(err)
	}
	stranger, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pairConfig := remotelink.ClientConfig{Identity: stranger, CoreFingerprint: f.access.Fingerprint(), Pair: true, DeviceName: "Stranger",
		Confirm: func(context.Context, remotelink.Comparison) (bool, error) { return true, nil }}
	if _, _, err := coreclient.DialLink(ctx, f.url, pairConfig); err == nil {
		t.Fatal("paired with the window closed")
	} else {
		remoteRefused(t, err, remotelink.CodePairingClosed)
	}
	window, err := admin.OpenRemotePairing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Store(window.ExpiresAt.UnixNano())
	if _, _, err := coreclient.DialLink(ctx, f.url, pairConfig); err == nil {
		t.Fatal("paired after the window expired")
	} else {
		remoteRefused(t, err, remotelink.CodePairingClosed)
	}
	f.clock.Store(time.Now().UnixNano())

	identity, deviceID, err := f.pair(t, admin, "Laptop", true)
	if err != nil {
		t.Fatal(err)
	}
	if f.r.ClientCount() != 1 || f.created.Load() != 0 {
		t.Fatal("pairing admitted a session or workspace")
	}
	view, err := admin.RemoteAccess(ctx)
	if err != nil || len(view.Devices) != 1 || view.Devices[0].ID != deviceID || view.Devices[0].Name != "Laptop" || view.Pairing.Open {
		t.Fatalf("host device view after pairing: %+v %v", view, err)
	}

	dial := f.dial(identity)
	var latestMu sync.Mutex
	var latest corewire.Conn
	links := make(chan struct{}, 4)
	tracked := func(ctx context.Context) (corewire.Conn, error) {
		c, e := dial(ctx)
		if e == nil {
			latestMu.Lock()
			latest = c
			latestMu.Unlock()
			links <- struct{}{}
		}
		return c, e
	}
	client := remoteClient(t, tracked, "paired-client")
	<-links
	if client.LocalHost() {
		t.Fatal("a device link became the local host")
	}
	root := t.TempDir()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	owner := client.Owner()
	for _, operation := range []func() error{
		func() error { _, e := client.RemoteAccess(ctx); return e },
		func() error { _, e := client.RemoteCertificates(ctx); return e },
		func() error { _, e := client.OpenRemotePairing(ctx); return e },
		func() error { return client.DecideRemotePairing(ctx, "any", true) },
		func() error { return client.RevokeRemoteDevice(ctx, deviceID) },
	} {
		remoteFault(t, operation(), "forbidden")
	}
	latestMu.Lock()
	lost := latest
	latestMu.Unlock()
	_ = lost.Close()
	select {
	case <-links:
	case <-ctx.Done():
		t.Fatal("client did not replace carrier")
	}
	var snapshot coreprotocol.WorkspaceSnapshot
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.Snapshot, &coreprotocol.Empty{}, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Root != root || client.Owner() != owner || f.created.Load() != 1 {
		t.Fatal("resume replaced principal, owner, or attachment")
	}
	if view, err := admin.RemoteAccess(ctx); err != nil || view.Devices[0].LastSeen.IsZero() {
		t.Fatalf("link did not record the device: %+v %v", view, err)
	}

	// Retain a second session of the device without a carrier. Revocation
	// must end it as well as the active link.
	detached, err := dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	retained, _ := remoteHello(t, detached, coreprotocol.Hello{Schema: coreprotocol.Schema, Build: buildinfo.ProtocolBuild, ClientID: "revoked-resume"})
	if retained.Fault != nil {
		t.Fatal(retained.Fault)
	}
	_ = detached.Close()
	// Another paired device cannot resume it either.
	other, _, err := f.pair(t, admin, "Phone", true)
	if err != nil {
		t.Fatal(err)
	}
	otherLink, err := f.dial(other)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer otherLink.Close()
	stolen, _ := remoteHello(t, otherLink, coreprotocol.Hello{Schema: coreprotocol.Schema, Build: buildinfo.ProtocolBuild, ClientID: "revoked-resume", Resume: &coreprotocol.SessionResume{SessionID: retained.SessionID, Secret: retained.Secret}})
	remoteFault(t, stolen.Fault, "unauthorized")

	if err := admin.RevokeRemoteDevice(ctx, deviceID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-client.Done():
	case <-ctx.Done():
		t.Fatal("revocation did not end active client")
	}
	if _, err := coreclient.Dial(ctx, dial, "revoked-new"); err == nil {
		t.Fatal("revoked device reconnected")
	} else {
		remoteRefused(t, err, remotelink.CodeUnknownDevice)
	}
	// The retained session ended with the device: the other device's resume
	// now finds nothing to resume.
	otherLink, err = f.dial(other)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer otherLink.Close()
	gone, _ := remoteHello(t, otherLink, coreprotocol.Hello{Schema: coreprotocol.Schema, Build: buildinfo.ProtocolBuild, ClientID: "revoked-resume", Resume: &coreprotocol.SessionResume{SessionID: retained.SessionID, Secret: retained.Secret}})
	remoteFault(t, gone.Fault, "session_gone")
}

func TestRemoteTransportRejectsNetworkAuthorityClaims(t *testing.T) {
	f := remoteJourneyFixture(t)
	ctx := t.Context()
	admin := remoteClient(t, f.localDial, "host-admin")
	identity, deviceID, err := f.pair(t, admin, "Laptop", true)
	if err != nil {
		t.Fatal(err)
	}
	adminConn, err := f.localDial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer adminConn.Close()
	welcome, _ := remoteHello(t, adminConn, coreprotocol.Hello{Schema: coreprotocol.Schema, Build: buildinfo.ProtocolBuild, ClientID: "local-resume"})
	if welcome.Fault != nil {
		t.Fatal(welcome.Fault)
	}
	for _, c := range []struct {
		name  string
		hello coreprotocol.Hello
	}{
		{"local session over a link", coreprotocol.Hello{ClientID: "local-resume", Resume: &coreprotocol.SessionResume{SessionID: welcome.SessionID, Secret: welcome.Secret}}},
		{"SSH claim", coreprotocol.Hello{ClientID: "ssh-spoof", SSHRelay: true}},
		{"device claim", coreprotocol.Hello{ClientID: "device-spoof", Device: deviceID}},
	} {
		link, err := f.dial(identity)(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c.hello.Schema, c.hello.Build = coreprotocol.Schema, buildinfo.ProtocolBuild
		refused, _ := remoteHello(t, link, c.hello)
		if refused.Fault == nil || refused.Fault.Code != "unauthorized" {
			t.Fatalf("%s: %+v", c.name, refused.Fault)
		}
		_ = link.Close()
	}
	// A custom authenticator must not turn an empty/default principal into
	// authenticated network authority, even when it forgets to return an error.
	a, b := net.Pipe()
	server := corewire.NewMux(b, corewire.CarrierWeb, false)
	done := make(chan error, 1)
	go func() {
		done <- ServeCarrier(ctx, f.r, server, func(context.Context, coreprotocol.Hello) (remoteaccess.Principal, error) {
			return remoteaccess.Principal{}, nil
		})
	}()
	c := corewire.NewMux(a, corewire.CarrierWeb, true)
	defer c.Close()
	empty, _ := remoteHello(t, c, coreprotocol.Hello{Schema: coreprotocol.Schema, Build: buildinfo.ProtocolBuild, ClientID: "empty-principal"})
	remoteFault(t, empty.Fault, "unauthorized")
	_ = c.Close()
	select {
	case cleanupErr := <-done:
		if cleanupErr != nil {
			t.Logf("Connection cleanup: %v", cleanupErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refused custom-auth carrier did not join")
	}
}

// A browser shell's process connects on the local socket and narrows its
// session to the paired device that opened it. The session has the device's
// authority, never the host owner's, and ends when the device is revoked.
func TestRemoteTransportLocalDeviceNarrowing(t *testing.T) {
	f := remoteJourneyFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	admin := remoteClient(t, f.localDial, "host-admin")
	_, deviceID, err := f.pair(t, admin, "Phone", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coreclient.DialDevice(ctx, f.localDial, "unknown-device", "not-a-device"); err == nil {
		t.Fatal("unknown device narrowed a local session")
	} else {
		remoteFault(t, err, "unauthorized")
	}
	shell, err := coreclient.DialDevice(ctx, f.localDial, "browser-shell", deviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	if shell.LocalHost() {
		t.Fatal("a narrowed session kept host authority")
	}
	remoteFault(t, func() error { _, e := shell.RemoteAccess(ctx); return e }(), "forbidden")
	var status coreprotocol.CoreStatus
	if err := shell.Call(ctx, "", coreprotocol.CoreStatusMethod, &coreprotocol.Empty{}, &status); err != nil {
		t.Fatal(err)
	}
	if err := admin.RevokeRemoteDevice(ctx, deviceID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-shell.Done():
	case <-ctx.Done():
		t.Fatal("revocation did not end the narrowed session")
	}
}

func TestRemoteTransportBuildMismatchIsExplicit(t *testing.T) {
	f := remoteJourneyFixture(t)
	admin := remoteClient(t, f.localDial, "host-admin")
	identity, _, err := f.pair(t, admin, "Laptop", true)
	if err != nil {
		t.Fatal(err)
	}
	link, err := f.dial(identity)(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	welcome, _ := remoteHello(t, link, coreprotocol.Hello{Schema: coreprotocol.Schema, Build: strings.Repeat("0", 64), ClientID: "mismatched-build"})
	remoteFault(t, welcome.Fault, "build_mismatch")
	if f.r.ClientCount() != 1 {
		t.Fatal("build mismatch created a session")
	}
}

func TestRemoteSSHRelayCompressedRPC(t *testing.T) {
	f := remoteJourneyFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	local, err := f.localDial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	incoming := corewire.NewMux(b, corewire.CarrierSSH, false)
	ssh := corewire.NewMux(a, corewire.CarrierSSH, true)
	relayDone := make(chan error, 1)
	go func() { relayDone <- coreclient.RelaySSH(ctx, incoming, local) }()
	client := remoteClient(t, func(context.Context) (corewire.Conn, error) { return ssh, nil }, "verified-ssh")
	// SSH proves the account, not the person at the host's screen: it cannot
	// open pairing or list devices.
	if _, err := client.OpenRemotePairing(ctx); err == nil {
		t.Fatal("SSH became local admin")
	} else {
		remoteFault(t, err, "forbidden")
	}
	// A valid large typed request and response traverse independent compressed
	// SSH and uncompressed local mux links, not raw bytes copied between muxes.
	root := t.TempDir()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	var large coreprotocol.StartupSnapshot
	path := filepath.Join(root, strings.Repeat("x", 12<<10))
	if err := client.Call(ctx, "", coreprotocol.StartupInspect, &coreprotocol.StartupInspectRequest{Root: path}, &large); err != nil {
		t.Fatal(err)
	}
	if large.Root != path || large.PathError == "" {
		t.Fatal("large compressed RPC changed content or local error status")
	}
	var status coreprotocol.CoreStatus
	if err := client.Call(ctx, "", coreprotocol.CoreStatusMethod, &coreprotocol.Empty{}, &status); err != nil {
		t.Fatal(err)
	}
	// Administrative status intentionally excludes the querying session.
	if status.BuildID != buildinfo.ExecutableID() || status.Clients != 0 || len(status.Workspaces) != 1 || status.Workspaces[0].ID != attached.WorkspaceID {
		t.Fatalf("local core status lost through relay: %+v; expected build %s", status, buildinfo.ExecutableID())
	}
	cancel()
	select {
	case err := <-relayDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("relay cancellation failed to join active streams")
	}
}

func remotePrivateTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func remoteTestConfig() coreprotocol.RemoteAccessConfig {
	return coreprotocol.RemoteAccessConfig{Enabled: true, ListenAddress: "127.0.0.1:7340"}
}
