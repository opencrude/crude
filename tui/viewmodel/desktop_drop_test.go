package viewmodel

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"crude/core/shellport"
	"crude/internal/fileuri"
	"crude/tui/hostterm"
	"crude/tui/ui"
	"crude/workspace"
)

func BenchmarkDesktopDropInput(b *testing.B) {
	app := newFullTestApp(b)
	app.viewer.hosted = &hostterm.Terminal{}
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	app.View()
	data := base64.StdEncoding.EncodeToString(make([]byte, 3072))
	frames := make([]uv.UnknownOscEvent, 64)
	for i := range frames {
		frames[i] = uv.UnknownOscEvent(fmt.Sprintf("\x1b]72;t=r:x=1:y=1:i=123:s=196608:p=%d;%s\x1b\\", i*3072, data))
	}
	d := app.newDesktopDrop()
	d.paths = []string{"file.txt"}
	d.ctx, d.cancel = context.WithCancel(b.Context())
	d.phase = "Uploading"
	app.viewer.drop = d
	app.showDesktopDrop(d)
	defer app.cancelDesktopDrop()
	b.SetBytes(192 << 10)
	b.ReportAllocs()
	for b.Loop() {
		d.transfer = &terminalDrop{mime: 1, item: 1, id: "123", waiting: true, stream: true}
		for _, frame := range frames {
			app.Update(frame)
			app.View()
		}
		if d.transfer.size != 192<<10 {
			b.Fatal("missing data")
		}
	}
}

func TestDesktopDropReviewAndPaste(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.AddOrchestrator("drop-owner")
	app.ActiveSession = workspace.NewSession("drop-owner", t.TempDir(), nil, stubLogger{})
	app.maybeHydrateComposerDraft()
	app.Update(tea.WindowSizeMsg{Width: 54, Height: 18})
	app.setFocusInput()
	app.composer.input.SetInput("Review ")
	path := filepath.Join(t.TempDir(), "notes & 計画.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	original := `"` + path + `"`
	_, cmd := app.Update(tea.PasteMsg{Content: original})
	runAppCommand(t, app, cmd)
	if app.composer.input.Value() != "Review " || !strings.Contains(frameText(app), "Paste text") {
		t.Fatalf("no file review before changing the draft: %q\n%s", app.composer.input.Value(), frameText(app))
	}
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if got := app.composer.input.Value(); got != "Review "+original {
		t.Fatalf("literal path changed: %q", got)
	}
	_, cmd = app.Update(tea.PasteMsg{Content: fileuri.FromPath(path)})
	runAppCommand(t, app, cmd)
	app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if got := app.composer.input.Value(); got != "Review "+original || len(app.composer.input.ReferencedIDs()) != 0 {
		t.Fatalf("cancelling changed the draft: %q", got)
	}
}

func dropFrame(t *testing.T, app *App, fields, data string) string {
	t.Helper()
	_, cmd := app.Update(uv.UnknownOscEvent("\x1b]72;" + fields + ";" + data + "\x1b\\"))
	if cmd == nil {
		return ""
	}
	switch msg := cmd().(type) {
	case tea.RawMsg:
		return msg.Msg.(string)
	case interactiveFrameMsg:
		app.Update(msg)
	default:
		t.Fatalf("unexpected drop command: %T", msg)
	}
	return ""
}

func browserWindow(t *testing.T, app *App, item, start, size int, data []byte) string {
	t.Helper()
	prefix := "t=r:x=1:i=123"
	if item > 0 {
		prefix += fmt.Sprintf(":y=%d", item)
	}
	prefix += fmt.Sprintf(":s=%d:p=", size)
	var reply string
	for len(data) > 0 {
		n := min(3072, len(data))
		reply = dropFrame(t, app, prefix+fmt.Sprint(start), base64.StdEncoding.EncodeToString(data[:n]))
		start += n
		data = data[n:]
	}
	if start == size {
		return dropFrame(t, app, prefix+fmt.Sprint(start), "")
	}
	return reply
}

func chooseDropAction(t *testing.T, app *App, action dropAction) string {
	t.Helper()
	d := app.viewer.drop
	if d == nil || !slices.Contains(d.actions, action) {
		t.Fatalf("missing %q:\n%s", action, frameText(app))
	}
	for range len(d.actions) {
		fw := app.overlayHost.Window(desktopDropOverlay)
		index := ui.ConfirmButtonIndexFromID(fw.Content.(*ui.ComponentWidget).Host().Focused())
		if index >= 0 && index < len(d.actions) && d.actions[index] == action {
			_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			var reply string
			runAppCommand(t, app, cmd, func(msg tea.Msg) {
				if raw, ok := msg.(tea.RawMsg); ok {
					reply = raw.Msg.(string)
				}
			})
			return reply
		}
		app.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	}
	t.Fatalf("cannot focus %q: %s", action, frameText(app))
	return ""
}

func startBrowserDrop(t *testing.T, app *App, x, y int, manifest string) {
	t.Helper()
	if got := dropFrame(t, app, fmt.Sprintf("t=M:o=1:x=%d:y=%d:i=123", x, y), "text/uri-list"); got != "\x1b]72;t=r:x=1:p=0:i=123\x1b\\" {
		t.Fatalf("drop at %d,%d: %q\n%s", x, y, got, frameText(app))
	}
	browserWindow(t, app, 0, 0, len(manifest), []byte(manifest))
}

func TestDesktopDropRemoteTreePaneAndDraft(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "reports")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:9"), root)
	app := shell.app
	remoteJourneyCreate(t, shell)
	app.viewer.hosted = &hostterm.Terminal{}
	app.composer.input.SetInput("Review ")
	runAppCommand(t, app, app.beginClientFileTreeLoad())
	app.setActivity(activityFiles, true)
	_ = frameText(app)
	x, y := editorTreePoint(t, app, "reports")
	if got := dropFrame(t, app, "t=M:o=1:x=-1:y=0:i=123", "text/uri-list"); !strings.Contains(got, "o=0") || app.viewer.drop != nil {
		t.Fatalf("out of bounds: %q", got)
	}
	startBrowserDrop(t, app, x, y, "file:///plot%20%23.bin")
	if app.viewer.drop.directory != dir || !slices.Equal(app.viewer.drop.actions, []dropAction{dropUpload, dropCancel}) {
		t.Fatal(frameText(app))
	}
	if got := chooseDropAction(t, app, dropUpload); got != "\x1b]72;t=r:x=1:y=1:p=0:i=123\x1b\\" {
		t.Fatalf("item request: %q", got)
	}
	content := bytes.Repeat([]byte{0, 255, 1}, 131072)
	if got := browserWindow(t, app, 1, 0, len(content), content[:192<<10]); !strings.Contains(got, "p=196608") {
		t.Fatalf("no window credit: %q", got)
	}
	app.Update(TickMsg(time.Now()))
	if text := frameText(app); !strings.Contains(text, "50%") || !strings.Contains(text, "Stop") {
		t.Fatal(text)
	}
	path := filepath.Join(dir, "plot #.bin")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("partial bytes published")
	}
	browserWindow(t, app, 1, 192<<10, len(content), content[192<<10:])
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.viewer.drop == nil })
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, content) {
		t.Fatal("copy", len(got), err)
	}
	if node := app.Tree.Model.SelectedNode(); node == nil || node.Path != path || !strings.Contains(frameText(app), "plot #.bin") {
		t.Fatal("copy stayed hidden in the collapsed folder", frameText(app))
	}
	if app.composer.input.Value() != "Review " || app.Win.TabByTitle(app.editorTabTitle(path)) != nil {
		t.Fatal("tree copy affected draft or tabs")
	}
	_ = frameText(app)
	group := app.panes.layout.groups[app.Win.ActiveGroup()]
	if group.tabs.Bounds().H > 0 {
		if got := dropFrame(t, app, fmt.Sprintf("t=M:o=1:x=%d:y=%d:i=123", group.body.X+2, group.body.Y-1), "text/uri-list"); !strings.Contains(got, "o=0") || app.viewer.drop != nil {
			t.Fatalf("tab strip accepted a pane drop: %q", got)
		}
	}
	startBrowserDrop(t, app, group.input.X+2, group.input.Y, "file:///draft.txt")
	chooseDropAction(t, app, dropAttach)
	if !app.composer.input.HasPendingPastes() {
		t.Fatal("Send enabled before upload")
	}
	browserWindow(t, app, 1, 0, 5, []byte("hello"))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.viewer.drop == nil })
	ref := askComposerRef(t, app)
	if got, err := os.ReadFile(ref.FilePath); err != nil || string(got) != "hello" || ref.SourcePath != "" || app.composer.input.HasPendingPastes() {
		t.Fatalf("remote attachment: %q, %v, %+v", got, err, ref)
	}
	if _, err := os.Stat(filepath.Join(root, "draft.txt")); !os.IsNotExist(err) {
		t.Fatal("attachment copied to workspace")
	}
	_ = frameText(app)
	startBrowserDrop(t, app, group.body.X+6, group.body.Y+2, "file:///readme.txt")
	chooseDropAction(t, app, dropOpenRemote)
	browserWindow(t, app, 1, 0, 4, []byte("read"))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.viewer.drop == nil && app.EditorState.Editor != nil && app.EditorState.Editor.Value() == "read"
	})
	if app.EditorState.Editor.FilePath() != filepath.Join(root, "readme.txt") {
		t.Fatal("wrong file opened")
	}
}

func TestDesktopDropWorkspaceUploadGuard(t *testing.T) {
	root := t.TempDir()
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:9"), root)
	files := shell.app.ws.(shellport.FileImporter)
	data := bytes.Repeat([]byte("abcd"), 155000)
	path := filepath.Join(t.TempDir(), "file.bin")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var sent []int64
	got, err := files.ImportFile(t.Context(), root, "new.bin", path, nil, func(done, total int64) { sent = append(sent, done) })
	if err != nil || got != filepath.Join(root, "new.bin") || !slices.Equal(sent, []int64{0, 262144, 524288, 620000}) {
		t.Fatalf("import %s, %v, sent %v", got, err, sent)
	}
	for _, name := range []string{"new.bin", "../outside", "a/b", "a\\b", "new:stream", ".git"} {
		if _, err := files.ImportFile(t.Context(), root, name, "", []byte("bad"), nil); err == nil {
			t.Fatalf("imported %q", name)
		}
	}
	if gotData, err := os.ReadFile(got); err != nil || !bytes.Equal(gotData, data) {
		t.Fatal("collision overwrote the file")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = files.ImportFile(ctx, root, "cancelled", path, nil, func(done, total int64) {
		if done > 0 {
			cancel()
		}
	})
	if err == nil {
		t.Fatal("cancelled upload succeeded")
	}
	if _, err := os.Stat(filepath.Join(root, "cancelled")); !os.IsNotExist(err) {
		t.Fatal("partial cancelled file")
	}
	if _, err := files.ImportFile(t.Context(), root, "empty", "", []byte{}, nil); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "empty")); err != nil || info.Size() != 0 {
		t.Fatal("empty file failed", err)
	}
	_, err = files.ImportFile(t.Context(), root, "changed", path, nil, func(done, total int64) {
		if done == 0 {
			if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, len(data)), 0600); err != nil {
				t.Fatal(err)
			}
		}
	})
	if err == nil {
		t.Fatal("changed source published")
	}
	if _, err := os.Stat(filepath.Join(root, "changed")); !os.IsNotExist(err) {
		t.Fatal("changed source left a file")
	}
}

func TestDesktopDropReleaseWinsOverHover(t *testing.T) {
	app, root := treeActionsApp(t)
	app.viewer.nativeDrops = true
	x, y := editorTreePoint(t, app, "target")
	reply := dropFrame(t, app, fmt.Sprintf("t=m:o=3:x=%d:y=%d", x, y), "image/png text/uri-list")
	if !strings.Contains(reply, "o=1;text/uri-list") || !strings.Contains(frameText(app), "Copy to target") {
		t.Fatal(reply, frameText(app))
	}
	group := app.panes.layout.groups[app.Win.ActiveGroup()]
	if reply = dropFrame(t, app, fmt.Sprintf("t=M:o=1:x=%d:y=%d", group.body.X+5, group.body.Y+2), "image/png text/uri-list"); !strings.Contains(reply, "x=2") {
		t.Fatal(reply)
	}
	file := filepath.Join(root, "notes.txt")
	manifest := base64.RawStdEncoding.EncodeToString([]byte(fileuri.FromPath(file)))
	dropFrame(t, app, "t=r:x=2:m=1", manifest[:7])
	dropFrame(t, app, "m=0", manifest[7:])
	dropFrame(t, app, "t=r:x=2", "")
	if app.dragGhost().Active() || app.viewer.drop == nil || app.viewer.drop.preferred != dropOpen {
		t.Fatal(frameText(app))
	}
	chooseDropAction(t, app, dropOpen)
	if app.EditorState.Editor == nil || app.EditorState.Editor.FilePath() != file {
		t.Fatal(frameText(app))
	}
	if _, err := os.Stat(filepath.Join(root, "target", "notes.txt")); !os.IsNotExist(err) {
		t.Fatal("stale hover became destination")
	}
}

func TestDesktopDropStopAndStaleData(t *testing.T) {
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:9"), t.TempDir())
	app := shell.app
	remoteJourneyCreate(t, shell)
	app.viewer.hosted = &hostterm.Terminal{}
	app.composer.input.SetInput("untouched")
	_ = frameText(app)
	group := app.panes.layout.groups[app.Win.ActiveGroup()]
	for _, scenario := range []string{"stop", "clear", "replay", "timeout", "wrong file", "disconnect"} {
		startBrowserDrop(t, app, group.input.X+2, group.input.Y, "file:///file.txt")
		chooseDropAction(t, app, dropAttach)
		browserWindow(t, app, 1, 0, 9, []byte("abc"))
		switch scenario {
		case "stop":
			app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		case "clear":
			app.composer.input.SetInput("untouched")
			app.Update(TickMsg(time.Now()))
		case "replay":
			browserWindow(t, app, 1, 0, 9, []byte("abc"))
		case "timeout":
			app.viewer.drop.transfer.last = time.Now().Add(-time.Minute)
			app.Update(TickMsg(time.Now()))
		case "wrong file":
			browserWindow(t, app, 2, 3, 9, []byte("abc"))
		case "disconnect":
			dropFrame(t, app, "t=R:i=123", "EIO")
		}
		browserWindow(t, app, 1, 3, 9, []byte("defghi"))
		if app.viewer.drop != nil || app.composer.input.HasPendingPastes() || app.composer.input.Value() != "untouched" || len(app.RefStore().ListReferences()) != 0 {
			t.Fatalf("%s left a transfer, reference or edit", scenario)
		}
	}
}

func TestDesktopDropSSHUsesOfferedBytesOnly(t *testing.T) {
	root := t.TempDir()
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:9"), root)
	app := shell.app
	remoteJourneyCreate(t, shell)
	app.viewer.ssh, app.viewer.nativeDrops = true, true
	app.setFocusInput()
	// A bracketed local path is not a request to read the SSH host.
	_, cmd := app.Update(tea.PasteMsg{Content: "/home/alice/notes.txt"})
	runAppCommand(t, app, cmd)
	if app.viewer.drop != nil || app.composer.input.Value() != "/home/alice/notes.txt" {
		t.Fatal("SSH path treated as a local drop")
	}
	_ = frameText(app)
	g := app.panes.layout.groups[app.Win.ActiveGroup()]
	if got := dropFrame(t, app, fmt.Sprintf("t=M:o=1:x=%d:y=%d", g.input.X+2, g.input.Y), "text/uri-list"); got != "\x1b]72;t=r:x=1\x1b\\" {
		t.Fatal(got)
	}
	dropFrame(t, app, "t=r:x=1:X=1", base64.StdEncoding.EncodeToString([]byte("file:///home/alice/notes.txt\r\n")))
	dropFrame(t, app, "t=r:x=1", "")
	if got := chooseDropAction(t, app, dropAttach); got != "\x1b]72;t=r:x=1:y=1\x1b\\" {
		t.Fatal(got)
	}
	dropFrame(t, app, "t=r:x=1:y=1:m=1", "SGV")
	dropFrame(t, app, "m=0", "sbG8=")
	dropFrame(t, app, "t=r:x=1:y=1", "")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.viewer.drop == nil })
	ref := askComposerRef(t, app)
	if data, err := os.ReadFile(ref.FilePath); err != nil || string(data) != "Hello" || ref.Title != "notes.txt" || ref.SourcePath != "" {
		t.Fatal("wrong SSH payload", err, ref)
	}
}

func TestDesktopDropPlaceBatchInFolder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "inbox")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:9"), root)
	app := shell.app
	runAppCommand(t, app, app.beginClientFileTreeLoad())
	app.setActivity(activityFiles, true)
	_ = frameText(app)
	x, y := editorTreePoint(t, app, "inbox")
	var paths []string
	for i, name := range []string{"same.txt", "same.txt", "name #3.txt"} {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte(fmt.Sprint(i)), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, fileuri.FromPath(p))
	}
	_, cmd := app.Update(tea.PasteMsg{Content: strings.Join(paths, "\r\n")})
	runAppCommand(t, app, cmd)
	chooseDropAction(t, app, dropPlace)
	app.Update(tea.MouseMotionMsg{X: x, Y: y})
	if !strings.Contains(frameText(app), "inbox") {
		t.Fatal("no folder target")
	}
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	d := app.viewer.drop
	if d == nil || d.directory != dir || d.preferred != dropCopy || app.dragGhost().Active() {
		t.Fatal(frameText(app))
	}
	action := dropCopy
	if d.remote {
		action = dropUpload
	}
	chooseDropAction(t, app, action)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.viewer.drop == nil })
	if len(d.failed) != 1 || len(d.imported) != 2 {
		t.Fatalf("batch: %v, %v", d.failed, d.imported)
	}
	for name, want := range map[string]string{"same.txt": "0", "name #3.txt": "2"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != want {
			t.Fatal(name, string(data), err)
		}
	}
}

func TestDesktopDropInactivePaneAndRejectedStalePointer(t *testing.T) {
	app, first, second, left, right := paneOwnershipSessions(t)
	app.composer.input.SetInput("second unchanged")
	_ = frameText(app)
	leftInput := app.panes.layout.groups[left].input
	p := filepath.Join(t.TempDir(), "example.txt")
	if err := os.WriteFile(p, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan tea.Msg, 16)
	restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) { result <- msg })
	defer restore()
	offer := func() *desktopDrop {
		// Native grid measurement belongs to tuishot's own window. A unit
		// test must not inspect whichever desktop window has focus.
		d := app.newDesktopDrop()
		d.probing, d.probeBy, d.paths = true, time.Now().Add(time.Second), []string{p}
		app.viewer.drop = d
		app.Update(desktopPointMsg{drop: d, x: leftInput.X + 1, y: leftInput.Y, ok: true})
		if app.Win.ActiveGroup() != right || app.viewer.drop.hintPane.group != left {
			t.Fatal("probe switched tabs or missed receiving pane")
		}
		return d
	}
	old := offer()
	app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.Win.ActiveGroup() != right || app.ActiveSession != second {
		t.Fatal("cancel switched session")
	}
	offer()
	app.Update(desktopPointMsg{drop: old, x: -1, y: -1, ok: true})
	if app.viewer.drop.hintPane.group != left {
		t.Fatal("late pointer retargeted the second offer")
	}
	chooseDropAction(t, app, dropAttach)
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for app.viewer.drop != nil {
		select {
		case msg := <-result:
			app.Update(msg)
		case <-timer.C:
			t.Fatal("attachment did not finish")
		}
	}
	if app.ActiveSession != first || len(first.RefStore.ListReferences()) != 1 || len(second.RefStore.ListReferences()) != 0 {
		t.Fatal("attachment went to wrong draft")
	}
	app.focusMainGroup(right)
	if app.composer.input.Value() != "second unchanged" || app.composer.input.HasPendingPastes() {
		t.Fatal("changed the previous draft")
	}
}
