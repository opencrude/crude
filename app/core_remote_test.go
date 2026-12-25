package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/remoteaccess"
	"crude/core/remotelink"
	"crude/internal/network"
	"crude/workspace"
)

// remoteFreeAddress returns a loopback address that was free a moment ago.
func remoteFreeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	_ = l.Close()
	return address
}

func remoteHostSettings(t *testing.T, enabled bool) network.Settings {
	t.Helper()
	s := network.DefaultSettings()
	s.RemoteAccessEnabled = enabled
	s.RemoteListenAddress = remoteFreeAddress(t)
	return s
}

func remoteHostRuntime(t *testing.T) *core.Runtime {
	t.Helper()
	r, err := core.New(func(string) (*workspace.Workspace, error) { return nil, errors.New("unexpected workspace creation") }, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func remoteHostFixture(t *testing.T, settings network.Settings) (*coreRemote, *core.Runtime) {
	t.Helper()
	r := remoteHostRuntime(t)
	h, err := newCoreRemote(t.Context(), r, filepath.Join(t.TempDir(), "remote"), settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, r
}

func remoteHostApply(t *testing.T, h *coreRemote, settings network.Settings) {
	t.Helper()
	change, err := h.Prepare(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := change.Commit(); err != nil {
		t.Fatal(err)
	}
}

func remoteHostAddress(h *coreRemote) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return "http://" + h.web.address + "/"
}

// remotePairDevice pairs a new device through the endpoint the way a phone
// does: the owner opens the window, compares the emoji and accepts.
func remotePairDevice(t *testing.T, h *coreRemote, address, name string) *remotelink.Identity {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	identity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pairing, err := h.access.OpenPairing(ctx)
	if err != nil || !pairing.Open {
		t.Fatalf("open pairing: %+v %v", pairing, err)
	}
	shown := make(chan remotelink.SAS, 1)
	type outcome struct {
		result remotelink.ClientResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		link, result, err := coreclient.DialLink(ctx, address, remotelink.ClientConfig{
			Identity: identity, CoreFingerprint: h.access.Fingerprint(), Pair: true, DeviceName: name,
			Confirm: func(_ context.Context, sas remotelink.Comparison) (bool, error) { shown <- sas.SAS; return true, nil },
		})
		if link != nil {
			_ = link.Close()
		}
		done <- outcome{result, err}
	}()
	var request coreprotocol.RemotePairingRequest
	for revision := uint64(0); request.ID == ""; {
		view, err := h.access.Watch(ctx, revision)
		if err != nil {
			t.Fatal(err)
		}
		revision = view.Revision
		if len(view.Pairing.Requests) > 0 {
			request = view.Pairing.Requests[0]
		}
	}
	var device remotelink.SAS
	select {
	case device = <-shown:
	case <-ctx.Done():
		t.Fatal("device never showed the emoji")
	}
	if strings.Join(request.Emoji, " ") != device.Symbols() || request.Name != name || request.Fingerprint != identity.Public().Fingerprint() {
		t.Fatalf("owner and device see different requests: %+v %q", request, device.Symbols())
	}
	if err := h.access.Decide(ctx, request.ID, true); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || !got.result.Paired || got.result.DeviceID == "" {
		t.Fatalf("pairing: %+v %v", got.result, got.err)
	}
	return identity
}

func remoteHostSession(t *testing.T, h *coreRemote, address string, identity *remotelink.Identity) *coreclient.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, err := coreclient.Dial(ctx, coreclient.LinkCarrier(address, identity, h.access.Fingerprint()), core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func remoteHostStatus(t *testing.T, client *coreclient.Client) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var out coreprotocol.CoreStatus
	return client.Call(ctx, "", coreprotocol.CoreStatusMethod, &coreprotocol.Empty{}, &out)
}

func TestPairingIPPrefersLAN(t *testing.T) {
	ips := []netip.Addr{
		netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("fe80::a"),
		netip.MustParseAddr("0.0.0.0"), netip.MustParseAddr("::"),
		netip.MustParseAddr("169.254.1.1"), netip.MustParseAddr("ff02::1"),
		netip.MustParseAddr("fd00::7"), netip.MustParseAddr("203.0.113.1"),
		netip.MustParseAddr("192.168.1.12"),
	}
	if pairingIP(ips[:6], false).IsValid() || pairingIP(ips[:7], true).IsValid() {
		t.Fatal("unreachable host offered for pairing")
	}
	if pairingIP(ips[:7], false) != ips[6] || pairingIP(ips, false) != ips[8] || pairingIP(ips, true) != ips[8] {
		t.Fatal("LAN address not preferred")
	}
}

func TestWildcardPairingLinkUsesAnInterfaceIP(t *testing.T) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var available []net.IP
	for _, addr := range addrs {
		if ip, _, err := net.ParseCIDR(addr.String()); err == nil && ip.To4() != nil && ip.IsGlobalUnicast() {
			available = append(available, ip)
		}
	}
	if len(available) == 0 {
		t.Skip("no LAN interface")
	}
	config := coreprotocol.RemoteAccessConfig{ListenAddress: "0.0.0.0:7340"}
	link := publicAddress(config, "[::]:7340")
	for _, ip := range available {
		if link == "https://"+ip.String()+":7340/" {
			return
		}
	}
	t.Fatal("wildcard pairing link did not name an IPv4 interface")
}

// The address that other networks reach wins over a private bridge, such as
// Docker's on a server with a public address.
func TestPairingHostUsesTheDefaultRouteAddress(t *testing.T) {
	route := routeIP(true)
	if !route.IsValid() {
		t.Skip("no default route")
	}
	if got := pairingHost(true); got != route.String() {
		t.Fatalf("pairing host %s, default route address %s", got, route)
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		if prefix, err := netip.ParsePrefix(addr.String()); err == nil && prefix.Addr().Unmap() == route {
			return
		}
	}
	t.Fatalf("default route address %s is not on an interface", route)
}

func TestCoreRemoteDefaults(t *testing.T) {
	config, err := remoteListenerConfig(network.Settings{})
	if err != nil || config.Enabled || config.ListenAddress != "127.0.0.1:7340" || config.GracePeriod != 15*time.Minute {
		t.Fatalf("default config=%+v err=%v", config, err)
	}
	name := pairingHost(true)
	if name == "" {
		name = "0.0.0.0"
	}
	for _, c := range []struct {
		config  coreprotocol.RemoteAccessConfig
		address string
		want    string
	}{
		{coreprotocol.RemoteAccessConfig{}, "127.0.0.1:7340", "http://127.0.0.1:7340/"},
		{coreprotocol.RemoteAccessConfig{CertificateFile: "c", KeyFile: "k"}, "[::1]:7340", "https://[::1]:7340/"},
		{coreprotocol.RemoteAccessConfig{}, "0.0.0.0:7340", "https://" + net.JoinHostPort(name, "7340") + "/"},
		{coreprotocol.RemoteAccessConfig{}, "192.168.1.8:7340", "https://192.168.1.8:7340/"},
		{coreprotocol.RemoteAccessConfig{PublicURL: "https://box.example.ts.net/crude/"}, "127.0.0.1:7340", "https://box.example.ts.net/crude/"},
	} {
		if got := publicAddress(c.config, c.address); got != c.want {
			t.Errorf("publicAddress(%+v, %q) = %q, want %q", c.config, c.address, got, c.want)
		}
	}
}

func TestCoreRemoteDisabledHoldsNoSocket(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = occupied.Close() }()
	s := network.DefaultSettings()
	s.RemoteListenAddress = occupied.Addr().String()
	// Two disabled profiles that name the same busy port both start.
	for range 2 {
		h, _ := remoteHostFixture(t, s)
		if h.Err() != nil || h.web != nil {
			t.Fatalf("disabled profile: err=%v endpoint=%v", h.Err(), h.web)
		}
		view, err := h.access.View(t.Context())
		if err != nil || view.Config.Enabled || view.Config.ListenAddress != s.RemoteListenAddress || view.URL != "" {
			t.Fatalf("disabled view: %+v %v", view, err)
		}
		if _, err := h.access.OpenPairing(t.Context()); !errors.Is(err, remoteaccess.ErrDisabled) {
			t.Fatalf("disabled pairing: %v", err)
		}
	}
}

func TestCoreRemoteEnableOnBusyPortKeepsState(t *testing.T) {
	h, _ := remoteHostFixture(t, network.DefaultSettings())
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = occupied.Close() }()
	busy := network.DefaultSettings()
	busy.RemoteAccessEnabled, busy.RemoteListenAddress = true, occupied.Addr().String()
	if _, err := h.Prepare(busy); err == nil {
		t.Fatal("enable accepted a busy port")
	}
	if h.Err() == nil {
		t.Fatal("bind failure is not visible")
	}
	if view, err := h.access.View(t.Context()); err != nil || view.Config.Enabled {
		t.Fatalf("failed enable published: %+v %v", view, err)
	}
	free := remoteHostSettings(t, true)
	remoteHostApply(t, h, free)
	if h.Err() != nil {
		t.Fatal("successful enable kept the old error")
	}
	view, err := h.access.View(t.Context())
	if err != nil || !strings.HasPrefix(view.URL, "http://"+free.RemoteListenAddress+"/#pair=") || !strings.HasSuffix(view.URL, view.Fingerprint) {
		t.Fatalf("enabled view: %+v %v", view, err)
	}
}

func TestCoreRemotePairServeAndDisable(t *testing.T) {
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	address := remoteHostAddress(h)

	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/html") || !strings.Contains(response.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("page: %d %v", response.StatusCode, response.Header)
	}

	identity := remotePairDevice(t, h, address, "Phone")
	client := remoteHostSession(t, h, address, identity)
	if err := remoteHostStatus(t, client); err != nil {
		t.Fatal(err)
	}
	view, err := h.access.View(t.Context())
	if err != nil || len(view.Devices) != 1 || view.Devices[0].Name != "Phone" || view.Pairing.Open {
		t.Fatalf("after pairing: %+v %v", view, err)
	}

	// One window admits one device; an unknown device cannot open a session.
	stranger, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pair bool
		code string
	}{{false, "unknown_device"}, {true, "pairing_closed"}} {
		_, _, err := coreclient.DialLink(t.Context(), address, remotelink.ClientConfig{
			Identity: stranger, CoreFingerprint: h.access.Fingerprint(), Pair: c.pair, DeviceName: "Stranger",
			Confirm: func(context.Context, remotelink.Comparison) (bool, error) { return true, nil },
		})
		var refused *remotelink.RefusedError
		if !errors.As(err, &refused) || refused.Code != c.code {
			t.Fatalf("pair=%v: %v, want %s", c.pair, err, c.code)
		}
	}

	// A device that pins another core's identity stops before it sends anything.
	other, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := coreclient.DialLink(t.Context(), address, remotelink.ClientConfig{Identity: identity, CoreFingerprint: other.Public().Fingerprint()}); !errors.Is(err, remotelink.ErrCoreIdentity) {
		t.Fatalf("wrong pin: %v", err)
	}

	s.RemoteAccessEnabled = false
	remoteHostApply(t, h, s)
	if err := remoteHostStatus(t, client); err == nil {
		t.Fatal("disabled remote access kept a paired session")
	}
	if _, err := net.Dial("tcp", s.RemoteListenAddress); err == nil {
		t.Fatal("disabled remote access kept its socket")
	}
}

func TestCoreRemoteAddressChangeKeepsLinks(t *testing.T) {
	a := remoteHostSettings(t, true)
	a.SessionGraceSeconds = 60
	h, _ := remoteHostFixture(t, a)
	oldAddress := remoteHostAddress(h)
	identity := remotePairDevice(t, h, oldAddress, "Laptop")
	client := remoteHostSession(t, h, oldAddress, identity)
	owner := client.Owner()

	b := remoteHostSettings(t, true)
	b.SessionGraceSeconds = 60
	change, err := h.Prepare(b)
	if err != nil {
		t.Fatal(err)
	}
	if view, err := h.access.View(t.Context()); err != nil || view.Config.ListenAddress != a.RemoteListenAddress {
		t.Fatalf("Prepare published before durability: %+v %v", view, err)
	}
	if err := change.Commit(); err != nil {
		t.Fatal(err)
	}
	// The established link survives the move.
	if err := remoteHostStatus(t, client); err != nil || client.Owner() != owner {
		t.Fatalf("established link after move: %v", err)
	}
	if _, err := net.Dial("tcp", a.RemoteListenAddress); err == nil {
		t.Fatal("old address still accepts")
	}
	fresh := remoteHostSession(t, h, remoteHostAddress(h), identity)
	if err := remoteHostStatus(t, fresh); err != nil {
		t.Fatal(err)
	}
	if view, err := h.access.View(t.Context()); err != nil || view.Config.GracePeriod != time.Minute || !strings.HasPrefix(view.URL, "http://"+b.RemoteListenAddress+"/") {
		t.Fatalf("moved view: %+v %v", view, err)
	}
}

// Going from this computer to the whole network keeps the port. Nobody turns
// access off for it, the connected device stays, and a change that does not
// happen gives the port back.
func TestCoreRemoteSamePortMovesBetweenInterfaces(t *testing.T) {
	// Windows asks the person about each new program that listens on the
	// network, and go test builds a new one each time.
	if runtime.GOOS == "windows" && os.Getenv("CRUDE_TEST_NETWORK") == "" {
		t.Skip("set CRUDE_TEST_NETWORK=1 to let this test listen on the network")
	}
	local := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, local)
	address := remoteHostAddress(h)
	client := remoteHostSession(t, h, address, remotePairDevice(t, h, address, "Laptop"))
	_, port, err := net.SplitHostPort(local.RemoteListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	served := func(why string) {
		t.Helper()
		response, err := http.Get(address)
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		_ = response.Body.Close()
		if err := remoteHostStatus(t, client); err != nil || h.Err() != nil {
			t.Fatalf("%s: device %v, endpoint %v", why, err, h.Err())
		}
	}
	wide := local
	wide.RemoteListenAddress = net.JoinHostPort("0.0.0.0", port)
	change, err := h.Prepare(wide)
	if err != nil {
		t.Fatalf("the network address needs access off first: %v", err)
	}
	change.Abort()
	served("after Abort")

	broken := wide
	broken.RemoteCertificateID = strings.Repeat("AB12", 16)
	if _, err := h.Prepare(broken); err == nil {
		t.Fatal("an unknown certificate was accepted")
	}
	if response, err := http.Get(address); err != nil {
		t.Fatalf("a refused change closed the endpoint: %v", err)
	} else {
		_ = response.Body.Close()
	}

	remoteHostApply(t, h, wide)
	if err := remoteHostStatus(t, client); err != nil || h.Err() != nil {
		t.Fatalf("the move ended the device's link: %v, endpoint %v", err, h.Err())
	}
	view, err := h.access.View(t.Context())
	if err != nil || view.Config.ListenAddress != wide.RemoteListenAddress || !strings.HasPrefix(view.URL, "https://") {
		t.Fatalf("moved view: %+v %v", view, err)
	}
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatalf("the new endpoint does not listen: %v", err)
	}
	_ = conn.Close()
	remoteHostApply(t, h, local)
	served("back on this computer")
}

func TestCoreRemotePrepareAbortAndOverlap(t *testing.T) {
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	old := h.web
	same, err := h.Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	if same.newEndpoint {
		t.Fatal("unchanged address rebound")
	}
	if _, err := h.Prepare(s); err == nil {
		t.Fatal("overlapping change admitted")
	}
	if err := same.Commit(); err != nil || h.web != old {
		t.Fatalf("no-op commit replaced the endpoint: %v", err)
	}
	if err := same.Commit(); err != nil {
		t.Fatal("second commit of a finished change failed")
	}
	same.Abort()

	next := remoteHostSettings(t, true)
	change, err := h.Prepare(next)
	if err != nil {
		t.Fatal(err)
	}
	change.Abort()
	change.Abort()
	if err := change.Commit(); err == nil {
		t.Fatal("aborted change committed")
	}
	l, err := net.Listen("tcp", next.RemoteListenAddress)
	if err != nil {
		t.Fatalf("abort kept the reserved socket: %v", err)
	}
	_ = l.Close()
	if h.web != old {
		t.Fatal("abort changed the live endpoint")
	}
}

func TestCoreRemoteServeFailureAndRepair(t *testing.T) {
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	view, err := h.access.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.web.listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for view.ListenError == "" {
		if view, err = h.access.Watch(ctx, view.Revision); err != nil {
			t.Fatal(err)
		}
	}
	if h.Err() == nil || view.URL != "" {
		t.Fatalf("failed endpoint still published: %+v %v", view, h.Err())
	}
	remoteHostApply(t, h, s)
	if h.Err() != nil {
		t.Fatal("repair kept the old error")
	}
	response, err := http.Get(remoteHostAddress(h))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
}

func TestCoreRemoteCloseJoinsSockets(t *testing.T) {
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	address := remoteHostAddress(h)
	identity := remotePairDevice(t, h, address, "Phone")
	client := remoteHostSession(t, h, address, identity)
	if err := remoteHostStatus(t, client); err != nil {
		t.Fatal(err)
	}
	next := remoteHostSettings(t, true)
	pending, err := h.Prepare(next)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { _ = h.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not join the live device link")
	}
	if err := pending.Commit(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("pending commit after Close: %v", err)
	}
	if _, err := h.Prepare(s); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("prepare after Close: %v", err)
	}
	if _, _, err := coreclient.DialLink(t.Context(), address, remotelink.ClientConfig{Identity: identity, CoreFingerprint: h.access.Fingerprint()}); err == nil {
		t.Fatal("closed endpoint accepted a link")
	}
	for _, address := range []string{s.RemoteListenAddress, next.RemoteListenAddress} {
		l, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatalf("Close kept %s: %v", address, err)
		}
		_ = l.Close()
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCoreRemotePublicAddressPolicy(t *testing.T) {
	s := remoteHostSettings(t, true)
	s.RemotePublicURL = "https://box.example.ts.net/crude"
	h, _ := remoteHostFixture(t, s)
	view, err := h.access.View(t.Context())
	if err != nil || !strings.HasPrefix(view.URL, "https://box.example.ts.net/crude/#pair=") {
		t.Fatalf("public view: %+v %v", view, err)
	}
	for _, c := range []struct {
		host, path string
		status     int
		location   string
	}{
		{"evil.example", "/crude/", http.StatusMisdirectedRequest, ""},
		{"box.example.ts.net", "/crude", http.StatusMovedPermanently, "/crude/"},
		{"box.example.ts.net", "/crude/missing-file", http.StatusNotFound, ""},
		{"localhost:7340", "/link", http.StatusUpgradeRequired, ""},
		{"box.example.ts.net", "/crude/terminal", http.StatusUpgradeRequired, ""},
	} {
		request := httptest.NewRequest(http.MethodGet, "http://"+c.host+c.path, nil)
		recorder := httptest.NewRecorder()
		h.ServeHTTP(recorder, request)
		if recorder.Code != c.status || recorder.Header().Get("Location") != c.location {
			t.Errorf("%s%s: %d %q, want %d %q", c.host, c.path, recorder.Code, recorder.Header().Get("Location"), c.status, c.location)
		}
	}
	// A socket from another site's page is refused: the origin must be the
	// public address or the endpoint itself.
	header := http.Header{"Origin": {"https://evil.example"}}
	if _, _, err := websocket.Dial(t.Context(), "ws://"+s.RemoteListenAddress+"/link", &websocket.DialOptions{HTTPHeader: header}); err == nil {
		t.Fatal("cross-origin socket accepted")
	}
	header.Set("Origin", "https://box.example.ts.net")
	socket, _, err := websocket.Dial(t.Context(), "ws://"+s.RemoteListenAddress+"/link", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("public origin refused: %v", err)
	}
	_ = socket.CloseNow()
}

func remoteWriteCertificate(t *testing.T, dir, name string) (certFile, keyFile string, serial *big.Int) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err = rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile, serial
}

func TestCoreRemoteCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, serial := remoteWriteCertificate(t, dir, "first")
	s := remoteHostSettings(t, true)
	s.RemoteCertificateFile, s.RemoteKeyFile = certFile, keyFile
	h, _ := remoteHostFixture(t, s)
	view, err := h.access.View(t.Context())
	if err != nil || !strings.HasPrefix(view.URL, "https://"+s.RemoteListenAddress+"/") {
		t.Fatalf("https view: %+v %v", view, err)
	}
	served := func() *big.Int {
		t.Helper()
		conn, err := tls.Dial("tcp", s.RemoteListenAddress, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // the test reads the served certificate
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		return conn.ConnectionState().PeerCertificates[0].SerialNumber
	}
	if got := served(); got.Cmp(serial) != 0 {
		t.Fatalf("served certificate %v, want %v", got, serial)
	}

	// A renewed certificate is served without a restart; a broken renewal
	// keeps the last good certificate.
	// Keep the old file times: Windows can give a quick rewrite the same time.
	times := map[string]time.Time{}
	for _, path := range []string{certFile, keyFile} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		times[path] = info.ModTime()
	}
	_, _, renewed := remoteWriteCertificate(t, dir, "second")
	for path, at := range times {
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	source := h.policy.Load().certificate
	source.mu.Lock()
	source.checked = time.Time{}
	source.mu.Unlock()
	if got := served(); got.Cmp(renewed) != 0 {
		t.Fatalf("renewed certificate %v, want %v", got, renewed)
	}
	if err := os.WriteFile(keyFile, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	source.mu.Lock()
	source.checked = time.Time{}
	source.mu.Unlock()
	if got := served(); got.Cmp(renewed) != 0 {
		t.Fatalf("broken renewal served %v, want %v", got, renewed)
	}

	// A client that trusts the certificate reaches the page.
	if source.current().Leaf == nil {
		t.Fatal("certificate has no parsed leaf")
	}
	pool := x509.NewCertPool()
	pool.AddCert(source.current().Leaf)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	response, err := (&http.Client{Transport: transport}).Get("https://" + s.RemoteListenAddress + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	transport.CloseIdleConnections()
}

func TestCoreRemoteKeepAliveDropsSilentPeer(t *testing.T) {
	ended := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			ended <- err
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		var pinger sync.WaitGroup
		pinger.Go(func() { keepAlive(ctx, socket, 10*time.Millisecond, 100*time.Millisecond, make(chan time.Duration, 1)) })
		_, _, err = socket.Read(ctx)
		cancel()
		pinger.Wait()
		ended <- err
	}))
	defer server.Close()
	// The peer never reads, so it never answers a ping.
	socket, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = socket.CloseNow() }()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("silent peer read returned a message")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("silent peer kept its socket")
	}
}
