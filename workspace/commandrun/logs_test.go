package commandrun

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJobLogsRejectPathsAndPinTheDeclaredFiles(t *testing.T) {
	temp := t.TempDir()
	for _, names := range [][]string{{"../private.txt"}, {"nested/log.txt"}, {`C:\Users\someone\private.txt`}, {"other:stream"}, {"one.log", "ONE.log"}} {
		if logs, err := prepareJobLogs(temp, names); err == nil {
			logs.discardUnstarted()
			t.Fatalf("accepted file names %q", names)
		}
	}
	entries, err := os.ReadDir(temp)
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid declarations changed scratch storage: entries=%v err=%v", entries, err)
	}
	logs, err := prepareJobLogs(temp, []string{"build.log"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logs.close)
	f := logs.files["build.log"]
	if _, err := f.WriteString("old data\n"); err != nil {
		t.Fatal(err)
	}
	m := New()
	info := Info{Handle: "build", PID: 135, StartedAt: time.Now(), Status: AsyncRunning}
	m.commands[info.Handle] = &asyncCmdState{info: info, logs: logs}
	ref := info.Ref()
	if _, err := m.LogPage(ref, f.Name(), 0, 20, false); err == nil {
		t.Fatal("read an arbitrary path rather than looking up a declared name")
	}
	wrong := ref
	wrong.PID++
	if _, err := m.LogPage(wrong, "build.log", 0, 20, false); !errors.Is(err, ErrAsyncCommandReplaced) {
		t.Fatalf("stale job read: %v", err)
	}
	if err := os.Rename(f.Name(), f.Name()+".old"); err == nil {
		// If this host permits replacement of an open file, install an
		// unrelated file at the old name. The monitor must not pick it up.
		if err := os.WriteFile(f.Name(), []byte("unrelated data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	page, err := m.LogPage(ref, "build.log", 0, 20, false)
	if err != nil || page.Output != "old data\n" || page.NextByte != 9 || page.Source != "build.log" {
		t.Fatalf("log read changed file identity or cursor: %+v, %v", page, err)
	}
	if err := f.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("new"), 0); err != nil {
		t.Fatal(err)
	}
	page, err = m.LogPage(ref, "build.log", page.NextByte, 20, false)
	if err != nil || page.Output != "new" || page.SinceByte != 0 || page.NextByte != 3 {
		t.Fatalf("truncate did not restart that source: %+v, %v", page, err)
	}
	m.Cleanup(ref.Handle)
	if _, err := f.Stat(); err == nil {
		t.Fatalf("forgotten job retained its log descriptor: %v", err)
	}
}

func TestJobLogTailHasItsOwnBoundedByteCursor(t *testing.T) {
	m := New()
	root := t.TempDir()
	if err := m.SetTempDir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.CloseAndWait)
	info, err := m.Start("build", asyncActionCommand("log-tail"), root, 15, &Options{LogFiles: []string{"build.log"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(info.LogFiles) != 1 || info.LogFiles[0] != "build.log" {
		t.Fatalf("launch did not disclose its log source names: %+v", info)
	}
	state := m.commands[info.Handle]
	select {
	case <-state.done:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture did not settle")
	}
	log := filepath.Join(state.logs.dir, "build.log")
	f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString("unowned late output")
	if err := errors.Join(writeErr, f.Close()); err != nil {
		t.Fatal(err)
	}
	page, err := m.LogPage(info.Ref(), "build.log", 0, 4, true)
	if err != nil || page.Output != "TAIL" || page.SinceByte != MaxOutputChunkBytes || page.NextByte != MaxOutputChunkBytes+4 || page.HasMore {
		t.Fatalf("log tail: %+v, %v", page, err)
	}
	console, err := m.ReadOutputTail(info.Handle, 128)
	if err != nil || strings.Contains(console.Output, "TAIL") {
		t.Fatalf("log bytes changed the console stream: %+v, %v", console, err)
	}
}
