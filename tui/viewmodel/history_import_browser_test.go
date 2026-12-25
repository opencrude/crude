package viewmodel

import (
	"context"
	"crypto/sha256"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"time"

	"crude/agent/sessiondb"
	"crude/core/shellport"
)

// sourceSums returns a checksum of every file under root.
func sourceSums(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	sums := map[string][32]byte{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		sums[path] = sha256.Sum256(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return sums
}

// /import in a connected window lists another agent's sessions from its
// files, shows one whole, saves it only after the preview, opens it with
// its source marked in the session list, and leaves the agent's files as
// they were.
func TestHistoryImportBrowserPreviewsThenImports(t *testing.T) {
	home := t.TempDir()
	if err := os.CopyFS(home, os.DirFS(filepath.Join("..", "..", "agent", "sessionimport", "testdata", "codex", "home"))); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	before := sourceSums(t, filepath.Join(home, ".codex"))
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	shell := newRemoteJourneyShell(t, runtime, root)
	m := shell.app

	listed := m.OpenHistoryImportBrowser()().(historyImportMsg)
	if listed.err != nil {
		t.Fatal(listed.err)
	}
	_, _ = m.handleHistoryImportMessage(listed)
	p := listed.p
	if len(p.entries) != 0 {
		t.Fatalf("this folder lists %d sessions of another folder", len(p.entries))
	}
	// Import before a preview does nothing.
	if _, cmd := m.handleHistoryImportMessage(historyImportMsg{p: p, action: "import"}); cmd != nil {
		t.Fatal("import ran before a preview")
	}
	_, cmd := m.handleHistoryImportMessage(historyImportMsg{p: p, action: "scope"})
	_, _ = m.handleHistoryImportMessage(cmd())
	if len(p.entries) == 0 || p.entries[0].Source != "codex" {
		t.Fatalf("all folders: %+v problems %+v", p.entries, p.problems)
	}
	var biggest int
	for i, entry := range p.entries {
		if entry.Size > p.entries[biggest].Size {
			biggest = i
		}
	}
	_, cmd = m.handleHistoryImportMessage(historyImportMsg{p: p, action: "preview", entry: p.entries[biggest]})
	previewed := cmd().(historyImportMsg)
	if previewed.err != nil {
		t.Fatal(previewed.err)
	}
	_, _ = m.handleHistoryImportMessage(previewed)
	text := p.detail.Value()
	for _, want := range []string{"From Codex", "THEEND", "image", "Result of"} {
		if !strings.Contains(text, want) {
			t.Fatalf("preview lacks %q:\n%.2000s", want, text)
		}
	}
	if p.continueWith != nil {
		t.Fatal("a session of another folder offers to continue in its agent here")
	}
	_, cmd = m.handleHistoryImportMessage(historyImportMsg{p: p, action: "import"})
	if cmd == nil {
		t.Fatal("import after the preview did not start")
	}
	ready := cmd().(remoteSessionReadyMsg)
	if ready.result == nil || ready.result.Error != "" || !ready.readOnly {
		t.Fatalf("import: %+v", ready.result)
	}
	m.Update(ready)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return m.AgentView.ActiveID() == ready.result.OrchID })

	// The session list marks the session with its source and finds it by
	// that agent's name.
	var row sessiondb.SessionMeta
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		list, _ := m.ws.WorkspaceDB().ListSessions()
		for _, meta := range list {
			if meta.ID == ready.result.SessionID && meta.ImportedFrom == "Codex" {
				row = meta
				return true
			}
		}
		return false
	})
	item := previousAgentItem(row, time.Now(), false)
	if !strings.Contains(item.SearchText, "Codex") || !strings.Contains(item.LabelSuffix, "from Codex") {
		t.Fatalf("session list row %+v", item)
	}
	// A second preview finds the import.
	again, err := shell.app.ws.(shellport.HistoryImport).HistoryRead(context.Background(), p.entries[biggest])
	if err != nil || again.Imported != ready.result.SessionID || again.Changed {
		t.Fatalf("second preview %+v %v", again.Imported, err)
	}
	if after := sourceSums(t, filepath.Join(home, ".codex")); len(after) != len(before) {
		t.Fatalf("the agent's files changed: %d files, were %d", len(after), len(before))
	} else {
		for path, sum := range before {
			if after[path] != sum {
				t.Fatalf("%s changed", path)
			}
		}
	}
}
