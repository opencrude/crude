package app

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"crude/internal/network"
	"crude/types/setting"
)

func TestCoreRemoteMultipleListeners(t *testing.T) {
	restore := setTestHome(t, t.TempDir())
	defer restore()
	before := network.Current()
	defer func() { _ = network.ConfigureDefault(before) }()
	file := DefaultFileConfig()
	if err := SaveFileConfig(file); err != nil {
		t.Fatal(err)
	}
	application, err := New(Opts{FC: file})
	if err != nil {
		t.Fatal(err)
	}
	settings := remoteHostSettings(t, true)
	first := settings.RemoteListenAddress
	_, port, _ := net.SplitHostPort(first)
	second := net.JoinHostPort("127.0.0.2", port)
	third := net.JoinHostPort("127.0.0.3", port)
	settings.RemoteListenAddress = first + ", " + second
	h, _ := remoteHostFixture(t, network.DefaultSettings())
	application.remote = h
	save := func(raw string) error {
		address, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		_, err = application.commitCorePreferences([]setting.Edit{{Path: []string{"network", "remote_access_enabled"}, After: json.RawMessage(`true`)}, {Path: []string{"network", "remote_listen_address"}, After: address}})
		return err
	}
	if err = save(settings.RemoteListenAddress); err != nil {
		t.Fatal(err)
	}
	check := func(h *coreRemote, primary string) {
		t.Helper()
		view, err := h.access.View(t.Context())
		if err != nil || !strings.HasPrefix(view.URL, "https://"+primary+"/#pair=") {
			t.Fatalf("wrong pairing URL %q: %v", view.URL, err)
		}
		if len(view.AdditionalURLs) != 1 || view.AdditionalURLs[0] == "https://"+primary+"/" {
			t.Fatalf("missing second address: %v", view.AdditionalURLs)
		}
		leaf := h.policy.Load().certificate.current().Leaf
		roots := x509.NewCertPool()
		roots.AddCert(leaf)
		for _, addr := range []string{first, second} {
			conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
			if err != nil {
				t.Fatalf("TLS on %s: %v", addr, err)
			}
			_ = conn.Close()
		}
		if conn, err := net.Dial("tcp", third); err == nil {
			conn.Close()
			t.Fatal("unselected address served")
		}
	}
	check(h, first)
	link := "https://" + second + "/"
	device := remotePairDevice(t, h, link, "Phone")
	client := remoteHostSession(t, h, link, device)
	occupied, err := net.Listen("tcp", third)
	if err != nil {
		t.Fatal(err)
	}
	attempt := settings
	attempt.RemoteListenAddress = first + ", 127.0.0.4:" + port + ", " + third
	if err = save(attempt.RemoteListenAddress); err == nil {
		t.Fatal("accepted an occupied interface")
	}
	_ = occupied.Close()
	if got := FileConfigToAppSettings(LoadFileConfig()).Network.RemoteListenAddress; got != settings.RemoteListenAddress {
		t.Fatalf("failed change persisted: %q", got)
	}
	if conn, err := net.Dial("tcp", "127.0.0.4:"+port); err == nil {
		conn.Close()
		t.Fatal("failed change leaked a socket")
	}
	check(h, first)
	attempt.RemoteListenAddress = second + ", " + third
	change, err := h.Prepare(attempt)
	if err != nil {
		t.Fatal(err)
	}
	change.Abort()
	check(h, first)
	settings.RemoteListenAddress = second + ", " + first
	if err = save(settings.RemoteListenAddress); err != nil {
		t.Fatal(err)
	}
	check(h, second)
	if err = remoteHostStatus(t, client); err != nil {
		t.Fatal(err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	saved := FileConfigToAppSettings(LoadFileConfig()).Network
	if saved.RemoteListenAddress != settings.RemoteListenAddress {
		t.Fatal(saved.RemoteListenAddress)
	}
	restarted, _ := remoteHostFixture(t, saved)
	check(restarted, second)
	saved.RemoteListenAddress = first
	remoteHostApply(t, restarted, saved)
	if conn, err := net.Dial("tcp", second); err == nil {
		conn.Close()
		t.Fatal("removed interface still served")
	}
}

func TestCoreRemoteFollowsSelectedAdapter(t *testing.T) {
	settings := remoteHostSettings(t, false)
	h, _ := remoteHostFixture(t, settings)
	_, port, _ := net.SplitHostPort(settings.RemoteListenAddress)
	settings.RemoteAccessEnabled = true
	settings.RemoteListenAddress = network.InterfaceHost("Wi-Fi") + ":" + port
	config, err := remoteListenerConfig(settings)
	if err != nil {
		t.Fatal(err)
	}
	first := []network.RemoteInterface{{Name: "Wi-Fi", Address: "127.0.0.1"}}
	h.mu.Lock()
	change, err := h.prepareLocked(config, first)
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err = change.Commit(); err != nil {
		t.Fatal(err)
	}
	updated := []network.RemoteInterface{{Name: "Work VPN", Address: "127.0.0.3", Tunnel: true}, {Name: "Wi-Fi", Address: "127.0.0.2"}}
	h.refreshInterfaces(h.generation, updated)
	check := func(want string) {
		t.Helper()
		for _, ip := range []string{"127.0.0.1", "127.0.0.2", "127.0.0.3"} {
			conn, err := net.Dial("tcp", net.JoinHostPort(ip, port))
			if conn != nil {
				conn.Close()
			}
			if (err == nil) != (ip == want) {
				t.Fatalf("expected only %q, dial %s: %v", want, ip, err)
			}
		}
	}
	check("127.0.0.2")
	h.refreshInterfaces(h.generation, updated[:1])
	check("")
	h.refreshInterfaces(h.generation, updated)
	check("127.0.0.2")
	oldGeneration := h.generation
	settings.RemoteAccessEnabled = false
	remoteHostApply(t, h, settings)
	h.refreshInterfaces(oldGeneration, first)
	check("")
}
