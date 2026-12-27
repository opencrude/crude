package terminalruntime

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"crude/internal/terminalvt"
	"crude/types/setting"
)

// shellExitService starts a real interactive shell that waits for text.
func shellExitService(t *testing.T) (*Service, *terminalTestSink, Lease) {
	t.Helper()
	shell := setting.Terminal{Shell: setting.TerminalShellCustom, Command: "cmd.exe", Args: []string{"/d", "/q", "/k", "echo READY"}, LoginShell: "off"}
	if runtime.GOOS != "windows" {
		sh, err := exec.LookPath("sh")
		if err != nil {
			t.Skip("sh is required")
		}
		shell.Command, shell.Args = sh, []string{"-c", "echo READY; exec sh -i"}
	}
	s, sink := testTerminalService(t)
	s.manager.SetSettings(shell)
	info, err := s.Create(CreateOptions{Cols: 60, Rows: 8})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.Acquire(info.ID, Controller{ClientID: "window", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		p, err := s.Rows(info.ID, terminalvt.RowRequest{Start: -1})
		if err == nil && strings.Contains(terminalText(p), "READY") {
			return s, sink, lease
		}
		if time.Now().After(deadline) {
			t.Fatalf("the shell never started: %q, %v", terminalText(p), err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitShellExit(t *testing.T, sink *terminalTestSink, id string) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		sink.mu.Lock()
		messages := append([]any(nil), sink.msgs...)
		sink.mu.Unlock()
		for _, msg := range messages {
			if exit, ok := msg.(ExitedMsg); ok && exit.ID == id {
				return
			}
		}
		select {
		case <-sink.events:
		case <-deadline.C:
			t.Fatal("the shell did not end")
		}
	}
}

// The reported defect: typing exit left a dead terminal that needed the close
// button. A failed last command gives the shell a failure code; it must not
// matter. A wait that an agent began earlier still learns about the exit.
func TestTerminalClosesWhenAPersonEndsItsShell(t *testing.T) {
	for _, text := range []string{"exit", "exit 3"} {
		t.Run(text, func(t *testing.T) {
			s, sink, lease := shellExitService(t)
			id := lease.TerminalID
			type result struct {
				event OutputEvent
				err   error
			}
			waited := make(chan result, 1)
			go func() {
				event, err := s.WaitOutput(t.Context(), Controller{ClientID: "agent:reader", Epoch: 1}, OutputWait{IDs: []string{id}, Exit: true, TimeoutMS: 10000})
				waited <- result{event, err}
			}()
			for {
				s.mu.Lock()
				waiting := s.outputWaiters == 1 && len(s.items[id].watchers) == 1
				s.mu.Unlock()
				if waiting {
					break
				}
				time.Sleep(time.Millisecond)
			}
			// Type it: a shell with bracketed paste does not run pasted text.
			keys := make([]terminalvt.Key, 0, len(text)+1)
			for _, r := range text {
				keys = append(keys, terminalvt.Key{Code: r, Text: string(r)})
			}
			for i, key := range append(keys, terminalvt.Key{Code: terminalvt.KeyEnter}) {
				if err := s.ApplyInput("window", uint64(i+1), uint64(i), Input{Lease: lease, Kind: "key", Key: key}); err != nil {
					t.Fatal(err)
				}
			}
			waitShellExit(t, sink, id)
			if info, kept := s.manager.Get(id); kept {
				t.Fatalf("the terminal stayed open after its shell ended: %+v", info)
			}
			if got := <-waited; got.err != nil || got.event.Kind != "exit" {
				t.Fatalf("the earlier wait lost the exit: %+v %v", got.event, got.err)
			}
		})
	}
}

// Nobody closes a terminal that still has something to read: an agent ended
// its shell, or the shell ended without any typed text.
func TestTerminalStaysWhenNoPersonEndedItsShell(t *testing.T) {
	t.Run("agent", func(t *testing.T) {
		s, sink, lease := shellExitService(t)
		if err := s.ApplyInput("window", 1, 0, Input{Lease: lease, Kind: "key", Key: terminalvt.Key{Code: terminalvt.KeyEnter}}); err != nil {
			t.Fatal(err)
		}
		agent, err := s.TakeOver(lease.TerminalID, Controller{ClientID: "agent:runner", Epoch: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.InputSequence(agent, []Input{{Kind: "text", Data: []byte("exit\r")}}); err != nil {
			t.Fatal(err)
		}
		waitShellExit(t, sink, lease.TerminalID)
		if info, kept := s.manager.Get(lease.TerminalID); !kept || info.Alive {
			t.Fatalf("the agent lost the result of its shell: %+v, kept %v", info, kept)
		}
	})
	t.Run("untouched", func(t *testing.T) {
		s, sink := testTerminalService(t)
		shell := setting.Terminal{Shell: setting.TerminalShellCustom, Command: "cmd.exe", Args: []string{"/d", "/c", "echo BROKEN PROFILE"}, LoginShell: "off"}
		if runtime.GOOS != "windows" {
			shell.Command, shell.Args = "/bin/sh", []string{"-c", "echo BROKEN PROFILE"}
		}
		s.manager.SetSettings(shell)
		info, err := s.Create(CreateOptions{Cols: 60, Rows: 8})
		if err != nil {
			t.Fatal(err)
		}
		waitShellExit(t, sink, info.ID)
		p, err := s.Rows(info.ID, terminalvt.RowRequest{Start: -1})
		if err != nil || !strings.Contains(terminalText(p), "BROKEN PROFILE") {
			t.Fatalf("a shell that failed to start hid the reason: %q %v", terminalText(p), err)
		}
	})
}
