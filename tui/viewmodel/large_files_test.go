package viewmodel

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/internal/clientstate"
	"crude/tui/filetree"
	"crude/tui/largetext"
	"crude/tui/screens/largeview"
	"crude/workspace/document"
)

func largeMarkdown() []byte {
	var b bytes.Buffer
	for i := 0; b.Len() <= document.MaxBytes+(1<<20); i++ {
		fmt.Fprintf(&b, "## Chapter %d\n\nThe text of chapter %d has **bold** words and `code`.\n\n", i, i)
	}
	return b.Bytes()
}

func largeText(app *App, s *largeview.Screen) string {
	_ = app.View()
	return screenText(app, app.mainScreenRect(s.Bounds()))
}

func largeKey(t *testing.T, app *App, msg tea.Msg) {
	t.Helper()
	_, cmd := app.Update(msg)
	runAppCommand(t, app, cmd)
}

// A Markdown file larger than the editor's limit opens in a large tab that
// edits and saves it through the core.
func TestLargeMarkdownFileOpensEditsAndSaves(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	data := largeMarkdown()
	path := filepath.Join(root, "huge.md")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{shell}
	app := shell.app
	largeKey(t, app, filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, app.drainLiveEditorCommands())
	var large *largeview.Screen
	remoteJourneyUntilWithin(t, shells, 30*time.Second, func() bool {
		large = app.activeLargeView()
		return large != nil && strings.Contains(largeText(app, large), "Chapter 0")
	})
	if app.mainHost().Focused() != large.Live().ID() || !app.softKeyboardWanted() {
		t.Fatal("the editable large file has no focused caret or touch keyboard")
	}
	text := largeText(app, large)
	if strings.Contains(text, "**bold**") {
		t.Fatalf("the large tab does not render the Markdown:\n%s", text)
	}
	if status, _, _ := app.activeHeaderContext(); !strings.HasPrefix(status, "17 MB") || strings.Contains(text, "17 MB") {
		t.Fatalf("the header must show the status %q and the tab must not repeat it:\n%s", status, text)
	}
	for _, r := range "Intro " {
		largeKey(t, app, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	largeKey(t, app, tea.PasteMsg{Content: "pasted "})
	if !large.Dirty() || !strings.Contains(largeText(app, large), "Intro pasted") {
		t.Fatalf("typing and paste did not change the large file:\n%s", largeText(app, large))
	}
	if reason := app.coreRestartBlocked(); !strings.Contains(reason, "huge.md") || !strings.Contains(reason, "not saved") {
		t.Fatalf("restart did not protect the unsaved file: %q", reason)
	}
	owner := app.ws
	runAppCommand(t, app, confirmWorkspaceSwitchTest(t, app, t.TempDir()))
	if app.ws != owner || app.workspaces.attachPending || app.activeLargeView() != large || !large.Dirty() {
		t.Fatal("a workspace switch can lose unsaved large-file edits")
	}
	app.closeWorkspaceBoundOverlays()
	largeKey(t, app, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	remoteJourneyUntilWithin(t, shells, 60*time.Second, func() bool { return !large.Dirty() && !large.Doc().Saving() })
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, append([]byte("Intro pasted "), data...)) {
		t.Fatalf("the saved file starts %q and has %d bytes", got[:min(40, len(got))], len(got))
	}
	// Closing with unsaved changes asks first.
	largeKey(t, app, tea.KeyPressMsg{Code: 'x', Text: "x"})
	tab := app.Win.ActiveTab().ID
	runAppCommand(t, app, app.closeMainTab(app.Win.ActiveIndex(), false))
	if !app.overlayHost.IsOpen(largeCloseOverlay) || app.panes.largeView(tab) == nil {
		t.Fatal("closing a large tab with unsaved changes did not ask first")
	}
	largeKey(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.activeLargeView() != large || !large.Dirty() {
		t.Fatal("cancel lost the large file")
	}
	largeKey(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	remoteJourneyUntil(t, shells, func() bool { return !large.Doc().Loading() })
	if large.Dirty() {
		t.Fatal("undo to the saved file left the tab dirty")
	}
	largeKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	remoteJourneyUntil(t, shells, func() bool {
		_, caret := large.Doc().Caret()
		return caret == int64(len(got))
	})
	largeKey(t, app, tea.KeyPressMsg{Code: tea.KeyBackspace})
	largeKey(t, app, tea.PasteMsg{Content: "Last line"})
	runAppCommand(t, app, app.closeMainTab(app.Win.ActiveIndex(), false))
	for _, key := range []rune{tea.KeyLeft, tea.KeyLeft, tea.KeyEnter} {
		largeKey(t, app, tea.KeyPressMsg{Code: key})
	}
	remoteJourneyUntil(t, shells, func() bool { return app.panes.largeView(tab) == nil })
	if saved, err := os.ReadFile(path); err != nil || !bytes.Equal(saved, append(got[:len(got)-1], "Last line"...)) {
		t.Fatalf("save and close changed other bytes: %v", err)
	}
}

func TestLargeSourceFileOpensAsNumberedCode(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	var b bytes.Buffer
	for i := 0; b.Len() <= document.MaxBytes; i++ {
		fmt.Fprintf(&b, "func f%d() { return \"# not a heading\" }\n", i)
	}
	path := filepath.Join(root, "huge.go")
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if syntax, lexer := largeSyntax(path); syntax != largetext.Plain || lexer != "Go" {
		t.Fatalf("a Go file reads as %v with the lexer %q", syntax, lexer)
	}
	shell := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{shell}
	app := shell.app
	largeKey(t, app, filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, app.drainLiveEditorCommands())
	var large *largeview.Screen
	remoteJourneyUntilWithin(t, shells, 30*time.Second, func() bool {
		large = app.activeLargeView()
		return large != nil && strings.Contains(largeText(app, large), "func f0()")
	})
	if text := largeText(app, large); !strings.Contains(text, "1 func f0() { return \"# not a heading\" }") {
		t.Fatalf("the large tab does not show numbered source:\n%s", text)
	}
}

// rangeFiles serves one file's bytes in parts.
type rangeFiles struct{ data []byte }

func (f rangeFiles) ReadFileRange(_ context.Context, in coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error) {
	end := min(len(f.data), int(in.Offset)+in.Limit)
	return coreprotocol.FileRange{Path: in.Path, Offset: in.Offset, Data: f.data[in.Offset:end], Total: int64(len(f.data)), Version: "1"}, nil
}

func (rangeFiles) SpliceFile(context.Context, coreprotocol.FileSpliceRequest) (coreprotocol.FileSpliceResult, error) {
	return coreprotocol.FileSpliceResult{}, nil
}

func TestOnlyLargeTextFilesOpenInLargeTabs(t *testing.T) {
	text := bytes.Repeat([]byte("a line of text\n"), document.MaxBytes/15+10)
	refused := &coreprotocol.Fault{Code: coreprotocol.FaultFileTooLarge, Message: "too large"}
	for _, tc := range []struct {
		name string
		data []byte
		want bool
	}{
		{"text", text, true},
		{"binary", append([]byte{0x7f, 'E', 'L', 'F', 0}, text...), false},
		{"small", text[:100], false},
	} {
		first, _, err := prepareLargeFile(context.Background(), rangeFiles{tc.data}, "/w", "/w/file.dat", refused)
		if (first != nil) != tc.want || (err == nil) != tc.want || err == refused {
			t.Errorf("%s: opens in a large tab %v, want %v: %v", tc.name, first != nil, tc.want, err)
		}
	}
	for _, prefix := range []string{"\u00e9", "界", "🎆"} {
		copy(text[largetext.PageSize-1:], prefix)
		if _, _, err := prepareLargeFile(t.Context(), rangeFiles{text}, "/w", "/w/file.dat", refused); err != nil {
			t.Fatal("split UTF-8 character:", err)
		}
	}
	text[0] = 0xff
	if first, _, err := prepareLargeFile(t.Context(), rangeFiles{text}, "/w", "/w/file.dat", refused); first != nil || err == nil || err == refused {
		t.Fatal("invalid UTF-8 was accepted or reported as a size limit")
	}
}

func TestHugeTextJumpFromTree(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "records.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	const width = 128
	line := []byte(strings.Repeat(".", width-1) + "\n")
	chunk := bytes.Repeat(line, 8192)
	for range 80 {
		if _, err := f.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	const target = 550003
	if _, err := f.WriteAt([]byte("HERE target row"), (target-1)*width); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "clients.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	runtime := remoteJourneyRuntime(t, "http://unused.invalid")
	shell := newRemoteJourneyShell(t, runtime, root)
	profile := attachViewMemoryProfile(t, store, shell, "long-file")
	m := shell.app
	largeKey(t, m, filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, m, m.drainLiveEditorCommands())
	wait := func(ready func() bool) {
		remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 15*time.Second, ready)
	}
	wait(func() bool { return m.activeLargeView() != nil })
	s := m.activeLargeView()
	_ = largeText(m, s)
	pressKeys(t, m, ctrlG())
	if m.TextPrompt == nil || !strings.Contains(frameText(m), "Go to line") {
		t.Fatal("Ctrl+G did not open the large file jump prompt")
	}
	typeDigits(t, m, "550003:6")
	pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	wait(func() bool { return strings.Contains(largeText(m, s), "550003 HERE target") })
	if a, c := s.Doc().Caret(); a != c || c != (target-1)*width+5 {
		t.Fatalf("landed at %d..%d", a, c)
	}
	pressKeys(t, m, ctrlG())
	typeDigits(t, m, "50%")
	pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	wait(func() bool { _, c := s.Doc().Caret(); return c == s.Doc().Len()/2 })
	if s.Dirty() {
		t.Fatal("navigation changed the file")
	}

	_ = largeText(m, s)
	runAppCommand(t, m, m.navigateHistory(true))
	wait(func() bool { return strings.Contains(largeText(m, s), "550003 HERE target") })
	place := s.Place()
	if place.Top == 0 || place.Caret != (target-1)*width+5 {
		t.Fatalf("wrong return place: %+v", place)
	}
	m.StopAsyncIO()
	if err := store.Release(t.Context(), profile.ClientID, profile.Epoch); err != nil {
		t.Fatal(err)
	}
	m.composer.draftClient, m.savedViews.store = nil, nil
	shell = newRemoteJourneyShell(t, runtime, root)
	m = shell.app
	attachViewMemoryProfile(t, store, shell, "long-file")
	runAppCommand(t, m, m.drainLiveEditorCommands())
	wait(func() bool {
		s = m.activeLargeView()
		return s != nil && strings.Contains(largeText(m, s), "550003 HERE target")
	})
	if got := s.Place(); got != place {
		t.Fatalf("profile restored %+v instead of %+v", got, place)
	}
	s.GoToPercent(0)
	wait(func() bool { _ = largeText(m, s); return s.Place().Top == 0 })
	place.Version = "other"
	s.Restore(place)
	if s.Doc().Loading() || s.Place().Top != 0 {
		t.Fatal("restored an anchor from another revision")
	}
}
