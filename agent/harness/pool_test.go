package harness

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/provider"
)

func TestPoolCloseStopsAStartThatRuns(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "agent.log")
	values := url.Values{"path": {self}, "env": {fakeAgentEnv + "=1", fakeLogEnv + "=" + logPath, fakeSlowInitEnv + "=1"}}
	address, err := (&provider.Provider{StandardName: provider.AgentProtocolID, BaseURL: "acp:command?" + values.Encode()}).AgentAddress()
	if err != nil {
		t.Fatal(err)
	}
	h := New(filepath.Join(dir, "agents"))
	defer h.Close()

	type result struct {
		proc *process
		err  error
	}
	got := make(chan result, 1)
	go func() {
		proc, err := h.Pool.get(t.Context(), launch{address: address, key: address.String()}, nil)
		got <- result{proc, err}
	}()
	deadline := time.Now().Add(20 * time.Second)
	for len(logValues(t, logPath, "initialize")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the agent did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}

	closed := make(chan struct{})
	go func() {
		h.Pool.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close waited for a start that it should cancel")
	}
	start := <-got
	if start.err == nil || start.proc != nil {
		t.Fatalf("a start that raced Close returned %v, %v", start.proc, start.err)
	}
	h.Pool.mu.Lock()
	kept := len(h.Pool.procs)
	h.Pool.mu.Unlock()
	if kept != 0 {
		t.Fatalf("%d programs were published after Close", kept)
	}
	if _, err := h.Pool.get(t.Context(), launch{address: address, key: address.String()}, nil); !errors.Is(err, errPoolClosed) {
		t.Fatalf("a start after Close: %v", err)
	}
}
