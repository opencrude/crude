package app

import (
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/internal/network"
	"crude/types/setting"
	"crude/types/usertext"
)

// Another program can hold the remote port. Then every network setting was
// refused, and a changed config.json lost its accounts too.
func TestBusyRemotePortKeepsOtherSettings(t *testing.T) {
	restore := setTestHome(t, t.TempDir())
	defer restore()
	before := network.Current()
	defer func() { _ = network.ConfigureDefault(before) }()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()

	file := DefaultFileConfig()
	if err := SaveFileConfig(file); err != nil {
		t.Fatal(err)
	}
	application, err := New(Opts{FC: file})
	if err != nil {
		t.Fatal(err)
	}
	application.remote, _ = remoteHostFixture(t, network.DefaultSettings())

	// The file changes outside this core: remote access and an account.
	changed := LoadFileConfig()
	remote := network.DefaultSettings()
	remote.RemoteAccessEnabled, remote.RemoteListenAddress = true, busy.Addr().String()
	changed.Network = &remote
	changed.Accounts = map[string]provider.Account{"yek": {ID: "yek", Label: "Yek", ProviderID: "openai", APIKey: "x"}}
	if err := SaveFileConfig(changed); err != nil {
		t.Fatal(err)
	}
	listenerErr, err := application.reloadFileConfiguration()
	if err != nil {
		t.Fatalf("a busy port rejected the whole file: %v", err)
	}
	if listenerErr == nil {
		t.Error("the busy port was not reported")
	}
	if application.accounts.Snapshot()["yek"].Label != "Yek" {
		t.Error("the new account was dropped")
	}

	edit := func(path, value string) error {
		_, err := application.commitCorePreferences([]setting.Edit{{Path: []string{"network", path}, After: json.RawMessage(value)}})
		return err
	}
	if err := edit("no_proxy", `"example.test"`); err != nil {
		t.Errorf("a busy port refused a proxy setting: %v", err)
	}
	if got := FileConfigToAppSettings(LoadFileConfig()).Network.NoProxy; got != "example.test" {
		t.Errorf("saved proxy exception %q", got)
	}
	if err := edit("session_grace_seconds", `1200`); err == nil {
		t.Error("a remote access change ignored the busy port")
	}
}

// Another copy of Crude, or any other program, can hold the usual port. The
// person did not choose that port and must not have to know about it: remote
// access turned on nowhere, and the page said only that it could not save.
func TestRemoteAccessTakesAFreePort(t *testing.T) {
	restore := setTestHome(t, t.TempDir())
	defer restore()
	before := network.Current()
	defer func() { _ = network.ConfigureDefault(before) }()
	usual := network.DefaultSettings().RemoteListenAddress
	busy, err := net.Listen("tcp4", usual)
	if err == nil {
		defer busy.Close()
	} else if !portInUse(err) {
		t.Fatal(err)
	}
	file := DefaultFileConfig()
	if err := SaveFileConfig(file); err != nil {
		t.Fatal(err)
	}
	application, err := New(Opts{FC: file})
	if err != nil {
		t.Fatal(err)
	}
	application.remote, _ = remoteHostFixture(t, network.DefaultSettings())
	enable := func(address string) error {
		value, _ := json.Marshal(address)
		_, err := application.commitCorePreferences([]setting.Edit{
			{Path: []string{"network", "remote_access_enabled"}, After: json.RawMessage("true")},
			{Path: []string{"network", "remote_listen_address"}, After: value},
		})
		return err
	}
	if err := enable(usual); err != nil {
		t.Fatalf("a busy port stopped remote access: %v", err)
	}
	stored := FileConfigToAppSettings(LoadFileConfig()).Network
	first, _ := strconv.Atoi(network.ListenPort(usual))
	port, _ := strconv.Atoi(network.ListenPort(stored.RemoteListenAddress))
	if !stored.RemoteAccessEnabled || port <= first || port > first+freePorts || network.WithListenPort(stored.RemoteListenAddress, network.ListenPort(usual)) != usual {
		t.Fatalf("stored %+v", stored.RemoteListenAddress)
	}
	view, err := application.remote.access.View(t.Context())
	if err != nil || !strings.Contains(view.URL, ":"+strconv.Itoa(port)+"/") {
		t.Fatalf("the pairing link does not use the port in use: %q %v", view.URL, err)
	}

	// A phone pairs at that address, and it is still the address after Crude
	// starts again, although the usual port is free by then.
	identity := remotePairDevice(t, application.remote, view.URL, "phone")
	if err := remoteHostStatus(t, remoteHostSession(t, application.remote, view.URL, identity)); err != nil {
		t.Fatalf("the paired phone cannot use Crude: %v", err)
	}
	if busy != nil {
		_ = busy.Close()
	}
	again, err := application.remote.prepareFreePort(&stored)
	if err != nil {
		t.Fatal(err)
	}
	again.Abort()
	if got, _ := strconv.Atoi(network.ListenPort(stored.RemoteListenAddress)); got != port {
		t.Fatalf("the port moved from %d to %d", port, got)
	}

	// A port that a person entered never moves. The refusal names it.
	custom, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer custom.Close()
	_, chosen, _ := net.SplitHostPort(custom.Addr().String())
	if got := usertext.Failure("Could not save the settings", enable(custom.Addr().String())); !strings.Contains(got, "Port "+chosen+" is in use by another program.") {
		t.Fatalf("the person reads %q", got)
	}
}
