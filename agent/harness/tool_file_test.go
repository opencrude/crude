package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/provider"
)

// Cline uses no tool server that a client sends, only the ones in its settings
// file. Each session gets a program and a file of its own, so that no session
// works with the tools of another one.
func TestProgramThatReadsItsToolServersFromAFile(t *testing.T) {
	address, err := provider.ParseAgentAddress("acp:cline")
	if err != nil {
		t.Fatal(err)
	}
	setup, err := provider.OwnAgentSetup(address)
	if err != nil {
		t.Fatal(err)
	}
	if setup.ToolFile == nil {
		t.Fatal("Cline has no tool file")
	}
	want := launch{address: address, setup: setup, toolsIn: t.TempDir(), key: "cline"}
	first, second := want.forSession("session-1", "root"), want.forSession("session-2", "root")
	if first.key == second.key || first.key != want.forSession("session-1", "root").key {
		t.Fatalf("keys %q and %q", first.key, second.key)
	}
	paths := map[string]bool{}
	for i, l := range []launch{first, second} {
		var command Command
		if err := l.prepare(&command); err != nil {
			t.Fatal(err)
		}
		url := []string{"http://127.0.0.1:1/one", "http://127.0.0.1:1/two"}[i]
		if err := command.writeToolFile(url); err != nil {
			t.Fatal(err)
		}
		path := ""
		for _, pair := range command.Env {
			name, value, _ := strings.Cut(pair, "=")
			if name == setup.ToolFile.Env {
				path = value
			}
			if name == setup.ToolFile.Env || name == setup.ToolFile.Private[0] {
				if paths[value] || filepath.Dir(value) != command.ToolDir {
					t.Errorf("%s = %s", name, value)
				}
				paths[value] = true
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var file struct {
			Servers map[string]struct {
				URL string `json:"url"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(data, &file); err != nil || file.Servers["crude"].URL != url {
			t.Fatalf("file %s: %v", data, err)
		}
	}
	plain := launch{address: address, key: "other"}
	if plain.forSession("session-1", "root").key != "other" {
		t.Error("a program that takes tool servers from Crude is not shared")
	}
}
