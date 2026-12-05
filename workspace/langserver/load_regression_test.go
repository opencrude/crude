package langserver

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"crude/lsp/lspclient"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
)

type loadProbeClient struct {
	lspclienttest.Stub
	mu     sync.Mutex
	opened []string
}

func (c *loadProbeClient) OpenFile(_ context.Context, path, _, _ string, _ insight.Boundary) (int, error) {
	c.mu.Lock()
	c.opened = append(c.opened, path)
	c.mu.Unlock()
	return 1, nil
}

type loadProbeRuntime struct{ client *loadProbeClient }

func (r loadProbeRuntime) NewClient(setting.LSPServerSpec, string, func() error) lspclient.Client {
	return r.client
}

func TestLSPEnabledUnusedWorkspaceDoesNotOpenSources(t *testing.T) {
	root := t.TempDir()
	createFile(t, filepath.Join(root, "go.mod"), "module example.test/load\n\ngo 1.25\n")
	for _, path := range []string{"main.go", "platform_windows.go", "third_party/dependency/module.go", "testdata/broken.go"} {
		mkdir(t, filepath.Dir(filepath.Join(root, path)))
		createFile(t, filepath.Join(root, path), "package main\n")
	}
	client := &loadProbeClient{}
	m := New(nil, loadProbeRuntime{client})
	t.Cleanup(m.Close)
	trustAnalysis(t, m, root)
	m.StartForWorkspace(root)
	time.Sleep(100 * time.Millisecond)
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.opened) != 0 {
		t.Fatalf("enabling unused LSP falsely opens %d editor documents: %v", len(client.opened), client.opened)
	}
}
