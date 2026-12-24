package workspace

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
)

func TestOpenRouterDirectoryCacheIsConnectionAndModelScoped(t *testing.T) {
	var calls atomic.Int32
	var offline atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if offline.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"data":{"endpoints":[{"tag":"studio/eu"}]}}`)
	}))
	defer server.Close()
	var ws Workspace
	account := provider.Account{ID: "test", ProviderID: "openrouter", APIKey: "test-key", Connection: provider.DefaultTemplates()["openrouter"]}
	account.Connection.ProviderURL = server.URL + "/v1"
	fetch := ws.PrepareOpenRouterDirectory(account, "lab/model")
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			got, err := fetch(t.Context())
			if err != nil || got.Stale || !slices.Contains(got.Providers, "studio/eu") {
				t.Errorf("directory = %+v, %v", got, err)
			}
		})
	}
	group.Wait()
	if calls.Load() != 1 {
		t.Fatalf("read directory %d times", calls.Load())
	}
	for key, entry := range ws.openRouter.entries {
		entry.read = time.Now().Add(-time.Hour)
		ws.openRouter.entries[key] = entry
	}
	offline.Store(true)
	account.Connection.OpenRouter = &provider.OpenRouterRouting{Default: provider.OpenRouterRule{Only: []string{"custom"}}}
	got, err := ws.PrepareOpenRouterDirectory(account, "lab/model")(t.Context())
	if err != nil || !got.Stale || !slices.Contains(got.Providers, "studio/eu") {
		t.Fatalf("missing offline suggestions = %+v, %v", got, err)
	}
	if _, err := ws.PrepareOpenRouterDirectory(account, "lab/other")(t.Context()); err == nil {
		t.Fatal("returned another model's cache")
	}
	account.APIKey = "other-key"
	if _, err := ws.PrepareOpenRouterDirectory(account, "lab/model")(t.Context()); err == nil {
		t.Fatal("returned another credential's cache")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fetch(cancelled); err != context.Canceled {
		t.Fatalf("cancelled directory returned %v", err)
	}
	offline.Store(false)
	if got, err := fetch(t.Context()); err != nil || got.Stale || calls.Load() != 5 {
		t.Fatalf("failed to refresh after recovery: %+v, %v (%d calls)", got, err, calls.Load())
	}
}

func TestOpenRouterDirectoryCancelLeavesOtherReadersUsable(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"data":[{"slug":"recovered"}]}`)
	}))
	defer server.Close()
	var ws Workspace
	account := provider.Account{ID: "test", ProviderID: "openrouter", Connection: provider.DefaultTemplates()["openrouter"]}
	account.Connection.ProviderURL = server.URL + "/v1"
	fetch := ws.PrepareOpenRouterDirectory(account, "")
	leader, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan error, 1)
	go func() {
		_, err := fetch(leader)
		stopped <- err
	}()
	select {
	case <-started:
	case err := <-stopped:
		t.Fatalf("directory never reached the server: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("directory request did not start")
	}
	other := make(chan provider.OpenRouterDirectory, 1)
	go func() {
		result, _ := fetch(t.Context())
		other <- result
	}()
	cancel()
	if err := <-stopped; err != context.Canceled {
		t.Fatalf("cancelled lookup returned %v", err)
	}
	select {
	case d := <-other:
		if !slices.Equal(d.Providers, []string{"recovered"}) || calls.Load() != 2 {
			t.Fatalf("the second reader lost its request: %+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second reader is stuck behind a cancelled request")
	}
}
