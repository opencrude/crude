package commandrun

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A real Windows-owned job writes through Bash inside WSL. The Windows reader
// must see the guest's bytes through the declared job file without using the
// guest filesystem or treating guest output as a request to open a path.
func TestJobLogFollowsWSLWriter(t *testing.T) {
	if os.Getenv("CRUDE_TEST_WSL_JOB_LOGS") != "1" {
		t.Skip("requires an installed WSL distribution")
	}
	wsl, err := exec.LookPath("wsl.exe")
	if err != nil {
		t.Fatal(err)
	}
	m := New()
	root := t.TempDir()
	if err := m.SetTempDir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.CloseAndWait)
	shared := strings.Trim(os.Getenv("WSLENV")+":CRUDE_JOB_LOG_DIR/p", ":")
	info, err := m.Start("wsl", "Write a WSL build log", root, 40, &Options{
		DirectArgv:  []string{wsl, "--exec", "/bin/bash", "-c", `printf 'WSL build output\n' > "$CRUDE_JOB_LOG_DIR/build.log"`},
		Environment: append(os.Environ(), "WSLENV="+shared),
		LogFiles:    []string{"build.log"},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-m.commands[info.Handle].done:
	case <-time.After(35 * time.Second):
		t.Fatal("WSL log fixture did not settle")
	}
	completed, _ := m.Check(info.Handle)
	if completed.Status != AsyncCompleted {
		page, _ := m.ReadOutputTail(info.Handle, 2048)
		t.Fatalf("WSL job failed: %+v console=%q", completed, page.Output)
	}
	page, err := m.LogPage(info.Ref(), "build.log", 0, 100, false)
	if err != nil || page.Output != "WSL build output\n" {
		t.Fatalf("WSL file output: %+v, %v", page, err)
	}
}
