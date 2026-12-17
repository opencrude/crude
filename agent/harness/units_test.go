package harness

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
)

func TestSnapshotHasEveryAgentPreset(t *testing.T) {
	registry := Snapshot()
	if len(registry.IDs()) < 40 {
		t.Fatalf("registry snapshot has %d agents", len(registry.IDs()))
	}
	for _, preset := range provider.PresetList() {
		if preset.StandardID != provider.AgentProtocolID || preset.ID == provider.CustomAgentTemplateID {
			continue
		}
		address, err := provider.ParseAgentAddress(preset.BaseURL)
		if err != nil {
			t.Fatalf("preset %s: %v", preset.ID, err)
		}
		agent, ok := registry.Lookup(address.Registry)
		if !ok {
			t.Fatalf("preset %s names %q, which the registry does not have", preset.ID, address.Registry)
		}
		if len(agent.Distribution.Binary) == 0 && len(agent.Distribution.Packages) == 0 {
			t.Fatalf("preset %s has no way to start", preset.ID)
		}
	}
}

func TestPlatformKeyMatchesTheRegistryNames(t *testing.T) {
	for _, test := range []struct {
		goos, goarch string
		musl         bool
		want         string
	}{
		{"linux", "amd64", false, "linux-x86_64"},
		{"linux", "arm64", true, "linux-aarch64-musl"},
		{"darwin", "arm64", false, "darwin-aarch64"},
		{"windows", "amd64", true, "windows-x86_64"},
	} {
		if got := platformKey(test.goos, test.goarch, test.musl); got != test.want {
			t.Fatalf("platformKey(%s, %s, %v) = %q, want %q", test.goos, test.goarch, test.musl, got, test.want)
		}
	}
}

func TestAgentAddressRoundTrip(t *testing.T) {
	// An absolute path on this system: C:\... on Windows, /... elsewhere.
	program := filepath.Join(t.TempDir(), "agent")
	address := provider.AgentAddress{Command: program, Args: []string{"--acp", "x y"}, Env: map[string]string{"B": "2", "A": "1=1"}}
	text := address.String()
	for range 20 {
		if address.String() != text {
			t.Fatal("an address does not always give the same text")
		}
	}
	back, err := provider.ParseAgentAddress(text)
	if err != nil {
		t.Fatal(err)
	}
	if back.Command != address.Command || strings.Join(back.Args, "|") != "--acp|x y" || back.Env["A"] != "1=1" || back.Env["B"] != "2" {
		t.Fatalf("round trip: %+v", back)
	}
	for _, bad := range []string{"", "http://x", "acp:", "acp:Bad Name", "acp:claude-acp?path=x", "acp:command", "acp:command?path=rel/agent", "acp:command?path=a&env=novalue", "acp:command?path=a&other=1"} {
		if _, err := provider.ParseAgentAddress(bad); err == nil {
			t.Fatalf("address %q was accepted", bad)
		}
	}
}

func TestUnpackRefusesMembersOutsideTheFolder(t *testing.T) {
	var archive bytes.Buffer
	zipper := gzip.NewWriter(&archive)
	writer := tar.NewWriter(zipper)
	body := []byte("bad")
	if err := writer.WriteHeader(&tar.Header{Name: "../escape", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zipper.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "agent")
	if err := unpack(dir, "agent.tar.gz", "./agent", archive.Bytes()); err == nil {
		t.Fatal("an archive member outside the folder was unpacked")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape")); err == nil {
		t.Fatal("the escaping member was written")
	}
}

func TestPromptBlocksSendOnlyWhatTheAgentDoesNotHold(t *testing.T) {
	messages := []provider.ChatMessage{
		{Role: "user", Content: provider.TextContent("first"), InternalID: "u1", Origin: provider.OriginHuman},
		{Role: "assistant", Content: provider.TextContent("answer"), InternalID: "a1"},
		{Role: "user", Content: provider.TextContent("second"), InternalID: "u2", Origin: provider.OriginHuman},
	}
	text := func(blocks []acp.ContentBlock) string {
		var out []string
		for _, block := range blocks {
			out = append(out, blockText(block))
		}
		return strings.Join(out, "\n")
	}
	delta := text(promptBlocks(messages, 2, false, acp.PromptCapabilities{}))
	if delta != "second" {
		t.Fatalf("delta prompt %q", delta)
	}
	fresh := text(promptBlocks(messages, 0, true, acp.PromptCapabilities{}))
	if !strings.Contains(fresh, "first") || !strings.Contains(fresh, "answer") || !strings.HasSuffix(fresh, "second") {
		t.Fatalf("fresh prompt %q", fresh)
	}
	gap := text(promptBlocks(messages, 1, false, acp.PromptCapabilities{}))
	if strings.Contains(gap, "first") || !strings.Contains(gap, "answer") || !strings.HasSuffix(gap, "second") {
		t.Fatalf("prompt with unseen messages %q", gap)
	}
	if got := text(promptBlocks(messages[:2], 2, false, acp.PromptCapabilities{})); got != "Continue." {
		t.Fatalf("prompt with no new input %q", got)
	}
}

func TestLineChangesCountsAddedAndRemovedLines(t *testing.T) {
	added, removed := lineChanges("a\nb\nc\n", "a\nx\nc\ny\n")
	if added != 2 || removed != 1 {
		t.Fatalf("added %d removed %d", added, removed)
	}
	if added, removed := lineChanges("", "one\n"); added != 1 || removed != 0 {
		t.Fatalf("new file: added %d removed %d", added, removed)
	}
}

func TestBindingsPersistAndPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	bindings := &Bindings{Path: path}
	if err := bindings.Put("s", "root", Binding{Agent: "acp:x", Session: "one", Cwd: "/w", Synced: "m1"}); err != nil {
		t.Fatal(err)
	}
	again := &Bindings{Path: path}
	got, ok := again.Get("s", "root", "acp:x")
	if !ok || got.Session != "one" || got.Synced != "m1" {
		t.Fatalf("binding after reload %+v %v", got, ok)
	}
	if err := again.DeleteSession("s"); err != nil {
		t.Fatal(err)
	}
	if _, ok := (&Bindings{Path: path}).Get("s", "root", "acp:x"); ok {
		t.Fatal("DeleteSession kept the binding")
	}
}
