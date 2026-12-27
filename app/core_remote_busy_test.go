package app

import (
	"encoding/json"
	"net"
	"testing"

	"crude/agent/provider"
	"crude/internal/network"
	"crude/types/setting"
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
