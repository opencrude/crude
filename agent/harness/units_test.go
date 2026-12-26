package harness

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/prompt"
	"crude/agent/provider"
)

func TestPagedReadReportsFailureOnlyWithinRequestedLines(t *testing.T) {
	source := func() io.Reader {
		return io.MultiReader(strings.NewReader("one\ntw"), iotest.ErrReader(io.ErrUnexpectedEOF))
	}
	if text, err := readLines("note.txt", source(), nil, new(uint32(1))); err != nil || text != "one\n" {
		t.Fatalf("complete page = %q, %v", text, err)
	}
	if text, err := readLines("note.txt", source(), new(uint32(2)), nil); text != "" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("incomplete page = %q, %v", text, err)
	}
}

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
	file, err := os.Create(filepath.Join(t.TempDir(), "download"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write(archive.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := unpack(dir, "agent.tar.gz", "./agent", file); err == nil {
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
	delta := text(promptBlocks(messages, 2, false, acp.PromptCapabilities{}, promptHistory{}))
	if delta != "second" {
		t.Fatalf("delta prompt %q", delta)
	}
	fresh := text(promptBlocks(messages, 0, true, acp.PromptCapabilities{}, promptHistory{}))
	if !strings.Contains(fresh, "first") || !strings.Contains(fresh, "answer") || !strings.HasSuffix(fresh, "second") {
		t.Fatalf("fresh prompt %q", fresh)
	}
	gap := text(promptBlocks(messages, 1, false, acp.PromptCapabilities{}, promptHistory{}))
	if strings.Contains(gap, "first") || !strings.Contains(gap, "answer") || !strings.HasSuffix(gap, "second") {
		t.Fatalf("prompt with unseen messages %q", gap)
	}
	if got := text(promptBlocks(messages[:2], 2, false, acp.PromptCapabilities{}, promptHistory{})); got != "Continue." {
		t.Fatalf("prompt with no new input %q", got)
	}
}

// A turn with nothing to tell keeps an empty note. The agent does not get it.
func TestEmptyContextIsNotSent(t *testing.T) {
	note := func(text string) provider.ChatMessage {
		message := provider.NewTextMessage("user", prompt.TurnContext(text))
		message.Origin = provider.OriginRuntimeContext
		return message
	}
	input := provider.ChatMessage{Role: "user", Content: provider.TextContent("hello"), Origin: provider.OriginHuman}
	for _, from := range []int{0, 1} {
		messages := []provider.ChatMessage{note(""), {Role: "assistant", Content: provider.TextContent("hi")}, input, note("")}
		var out []string
		for _, block := range promptBlocks(messages, from, from == 0, acp.PromptCapabilities{}, promptHistory{}) {
			out = append(out, blockText(block))
		}
		if text := strings.Join(out, "\n"); strings.Contains(text, "turn_context") || !strings.Contains(text, "hello") {
			t.Errorf("from %d: %s", from, text)
		}
	}
	if blocks := promptBlocks([]provider.ChatMessage{input, note("plan")}, 0, true, acp.PromptCapabilities{}, promptHistory{}); len(blocks) != 2 {
		t.Errorf("a note with text was lost: %+v", blocks)
	}
}

// The conversation that an agent did not see goes whole: a long tool result
// and long tool input are not cut, images go as images, and only a reported
// window that the conversation does not fit makes the prompt link to the
// complete text.
func TestPromptHistoryIsComplete(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nimage")
	big := strings.Repeat("x", 65530) + "THEEND"
	messages := []provider.ChatMessage{
		{Role: "user", Content: provider.PartsContent([]provider.ContentPart{{Type: "text", Text: "look"}, {Type: "image", MimeType: "image/png", Data: png}}), InternalID: "u1", Origin: provider.OriginHuman},
		{Role: "assistant", InternalID: "a1", ToolCalls: []provider.ToolCall{{ID: "c1", Function: provider.FunctionCall{Name: "run", Arguments: `{"command":"` + strings.Repeat("y", 5000) + `END"}`}}}},
		{Role: "tool", ToolCallID: "c1", Content: provider.TextContent(big), InternalID: "t1"},
		{Role: "user", Content: provider.TextContent("next"), InternalID: "u2", Origin: provider.OriginHuman},
	}
	blocks := promptBlocks(messages, 0, true, acp.PromptCapabilities{Image: true}, promptHistory{})
	whole := ""
	images := 0
	for _, block := range blocks {
		whole += blockText(block)
		if block.Image != nil {
			images++
		}
	}
	if !strings.Contains(whole, big) || !strings.Contains(whole, "yEND") || images != 1 {
		t.Fatalf("history was cut or lost its image: %d bytes, image blocks %d", len(whole), images)
	}
	var spilled string
	small := promptBlocks(messages, 0, true, acp.PromptCapabilities{}, promptHistory{window: 1000, spill: func(text string) (string, error) {
		spilled = text
		return "/data/conversation.md", nil
	}})
	if !strings.Contains(spilled, big) {
		t.Fatal("the saved conversation is not complete")
	}
	link := false
	for _, block := range small {
		link = link || (block.ResourceLink != nil && block.ResourceLink.Uri == "file:///data/conversation.md")
	}
	if !link || !strings.Contains(blockText(small[0]), "/data/conversation.md") {
		t.Fatalf("a conversation larger than the window has no link to its complete text: %+v", small)
	}
	if text := blockText(small[0]); len(text) > 1000*bytesPerToken {
		t.Fatalf("the inline part is %d bytes, more than the window", len(text))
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
