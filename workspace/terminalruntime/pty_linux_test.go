package terminalruntime

import (
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestTerminalCloseRetiresReaderWithInheritedPTY(t *testing.T) {
	m := NewManager(t.TempDir())
	defer m.CloseAll()
	sink := &terminalTestSink{events: make(chan struct{}, 1)}
	m.SetEventSink(sink)
	info, err := m.Create(CreateOptions{
		Command: "/bin/sh", Args: []string{"-c", `read line; printf ready; read more`},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Keep the slave open after the owned process exits.
	held, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/1", info.PID), os.O_WRONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if err := m.Resize(info.ID, 60, 20); err != nil {
		t.Fatal(err)
	}
	if err := m.Write(info.ID, []byte("go\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sink.events:
	case <-time.After(5 * time.Second):
		t.Fatal("terminal did not read input")
	}
	m.mu.Lock()
	done := m.items[info.ID].readDone
	m.mu.Unlock()
	m.Close(info.ID)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("closed terminal still has a reader blocked on the inherited PTY")
	}
}
