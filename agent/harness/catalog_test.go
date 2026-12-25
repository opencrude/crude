package harness

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
)

const newerRegistry = `{"version": "2.0.0", "agents": [
 {"id": "brand-new", "name": "Brand New", "distribution": {"npx": {"package": "brand-new@1.0.0", "args": ["--acp"]}}}
]}`

func newRegistryServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(newerRegistry))
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

func TestCatalogRefreshAddsNewAgentsAndKeepsTheSnapshot(t *testing.T) {
	server, hits := newRegistryServer(t)
	catalog := &Catalog{Dir: t.TempDir(), URL: server.URL, Client: server.Client()}
	if _, ok := catalog.Registry().Lookup("brand-new"); ok {
		t.Fatal("the snapshot already has the new agent")
	}
	if err := catalog.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := catalog.Registry().Lookup("brand-new"); !ok {
		t.Fatal("the downloaded agent is missing")
	}
	if _, ok := catalog.Registry().Lookup("claude-acp"); !ok {
		t.Fatal("a snapshot agent was lost")
	}
	if err := catalog.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("downloads = %d, want 1 in one refresh interval", hits.Load())
	}
	// A new process reads the downloaded copy without the network.
	again := &Catalog{Dir: catalog.Dir, URL: server.URL, Client: server.Client()}
	if _, ok := again.Registry().Lookup("brand-new"); !ok {
		t.Fatal("the downloaded copy was not kept")
	}
}

func TestResolveDownloadsTheRegistryForAnUnknownAgent(t *testing.T) {
	server, hits := newRegistryServer(t)
	installer := &Installer{
		Catalog: &Catalog{Dir: t.TempDir(), URL: server.URL, Client: server.Client()},
		Dir:     t.TempDir(),
	}
	_, err := installer.Resolve(context.Background(), provider.AgentAddress{Registry: "brand-new"}, nil)
	if hits.Load() != 1 {
		t.Fatalf("downloads = %d, want 1", hits.Load())
	}
	if err != nil && strings.Contains(err.Error(), "has no agent") {
		t.Fatalf("the agent was not found after the download: %v", err)
	}
}
