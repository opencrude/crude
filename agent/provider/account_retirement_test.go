package provider

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/internal/providersim"
)

func retirementCatalog(t *testing.T, path string) *ModelCatalog {
	t.Helper()
	c, err := OpenModelCatalog(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	UseModelCatalog(c)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func retirementClient(t *testing.T, m *AccountManager, a Account) *Client {
	t.Helper()
	p := &Provider{ID: a.ProviderID, Model: "fixture"}
	if err := a.Connection.Apply(p); err != nil {
		t.Fatal(err)
	}
	if err := m.Bind(p, a.ID); err != nil {
		t.Fatal(err)
	}
	c, err := p.Client(WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.CloseIdleConnections)
	return c
}

func TestAccountRemovalFencesDelayedStreams(t *testing.T) {
	catalog := retirementCatalog(t, filepath.Join(t.TempDir(), "catalog.db"))
	store := &catalog.limits
	sim := providersim.New(t)
	sim.Respond(func(providersim.Request) providersim.Turn { return providersim.Text("hello") })
	a := Account{ProviderID: "custom", Connection: Template{Name: "gateway", ProviderURL: sim.BaseURL(providersim.Chat), APIStandard: "openai", AuthType: AuthNone}}
	m := NewAccountManager(nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q := &ChatRequest{Model: "fixture", Messages: []ChatMessage{NewTextMessage("user", "Hi")}}
	for _, id := range []string{"one", "two"} {
		a.ID = id
		m.Replace(map[string]Account{id: a})
		c := retirementClient(t, m, a)
		if err := RecordRequestLimit("", c.connection, q.Model, LearnedConcurrency, 1, time.Hour); err != nil {
			t.Fatal(err)
		}
		open := func() *ChatStream {
			s, err := c.Stream(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		held, queued, delayed := open(), open(), open()
		t.Cleanup(func() { held.Close(); delayed.Close() })
		if _, err := held.Next(); err != nil {
			queued.Close()
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := queued.Next()
			queued.Close()
			done <- err
		}()
		for {
			store.mu.Lock()
			gate := store.gates[c.capacity]
			waiting := gate != nil && gate.users == 2
			store.mu.Unlock()
			if gate == nil {
				t.Fatal("active stream lost its capacity gate")
			}
			if waiting {
				break
			}
			if ctx.Err() != nil {
				t.Fatal("second stream did not queue")
			}
			runtime.Gosched()
		}
		m.Replace(nil)
		held.Close()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "was removed") {
				t.Errorf("anonymous waiter sent after removal: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("second stream did not finish after removal")
		}
		if err := RecordRequestLimit("", c.connection, q.Model, LearnedInput, 100, time.Hour); err != nil {
			t.Fatal(err)
		}
		m.Replace(map[string]Account{id: a})
		if err := m.Bind(c.connection, id); err != nil {
			t.Fatal(err)
		}
		if _, err := delayed.Next(); err == nil || !strings.Contains(err.Error(), "was removed") {
			t.Errorf("delayed stream followed a rebind: %v", err)
		}
		delayed.Close()
		if len(store.gates) != 0 || len(store.entries) != 0 || len(catalog.compaction.generations) != 0 {
			t.Error("retired account kept capacity, limits or a compaction generation")
		}
	}
	if got := len(sim.Requests()); got != 2 {
		t.Fatalf("got %d requests, want only the two active streams", got)
	}
}

func TestAccountLateImageRejectionAfterCatalogReopen(t *testing.T) {
	for _, action := range []string{"remove", "forget"} {
		t.Run(action, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "catalog.db")
			catalog := retirementCatalog(t, path)
			sim := providersim.New(t)
			a := Account{ID: "same", ProviderID: "custom", APIKey: "local", Connection: Template{Name: "gateway", ProviderURL: sim.BaseURL(providersim.Chat), APIStandard: "openai", AuthType: AuthBearer}}
			m := NewAccountManager(map[string]Account{a.ID: a}, nil)
			var posts atomic.Int32
			sim.Respond(func(r providersim.Request) providersim.Turn {
				n := posts.Add(1)
				if bytes.Contains(r.Raw, []byte("aW1hZ2U=")) != (action != "forget" || n != 2) {
					t.Errorf("wrong image projection on request %d", n)
				}
				if n == 1 {
					if action == "remove" {
						m.Replace(nil)
					} else if err := ForgetCompactionSupport(a.ID); err != nil {
						t.Error(err)
					}
					return providersim.HTTPError(providersim.InvalidRequest).WithFaultMessage("This model does not support images.")
				}
				return providersim.Text("ok")
			})
			call := func() error {
				c := retirementClient(t, m, a)
				q := &ChatRequest{Model: "fixture", Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{
					{Type: "text", Text: "Describe"}, {Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,aW1hZ2U="}},
				})}}
				s, err := c.Stream(t.Context(), q)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				for err == nil {
					_, err = s.Next()
				}
				return err
			}
			err := call()
			if action == "remove" {
				if err == nil || err == io.EOF || posts.Load() != 1 || len(catalog.limits.gates) != 0 {
					t.Errorf("stale retry: %v, posts=%d gates=%d", err, posts.Load(), len(catalog.limits.gates))
				}
			} else if err != io.EOF || posts.Load() != 2 {
				t.Fatalf("forget revoked the live account: %v", err)
			}
			if err := catalog.Close(); err != nil {
				t.Fatal(err)
			}
			retirementCatalog(t, path)
			m.Replace(map[string]Account{a.ID: a})
			if err := call(); err != io.EOF {
				t.Fatal(err)
			}
		})
	}
}

func TestAccountRemovalDuringInputLookup(t *testing.T) {
	catalog := retirementCatalog(t, filepath.Join(t.TempDir(), "catalog.db"))
	p := codexPlanProvider(t, codexBackendURL+"/codex")
	a := Account{ID: "saved", ProviderID: p.ID, OAuth: p.OAuth()}
	m := NewAccountManager(map[string]Account{a.ID: a}, nil)
	if err := m.Bind(p, a.ID); err != nil {
		t.Fatal(err)
	}
	called := false
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		called = true
		m.Replace(nil)
		response := `{"models":[{"slug":"fixture","input_modalities":["text"]}]}`
		return &http.Response{Request: r, StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	c, err := p.Client(WithHTTPClient(&http.Client{Transport: transport}))
	if err != nil {
		t.Fatal(err)
	}
	q := &ChatRequest{Model: "fixture", Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{
		{Type: "image_url", ImageURL: &ImageURL{URL: testPNGDataURL()}},
	})}}
	if !hasInputPart(c.compatibleRequest(t.Context(), q).Messages, "image_url") || !called ||
		len(catalog.limits.entries) != 0 || catalog.tiers.get(c.tierScope) != nil {
		t.Fatal("late listing changed model inputs, cached tiers or left a cooldown")
	}
}

func TestThresholdReceiptAccountLifetime(t *testing.T) {
	for _, action := range []string{"rename", "forget", "reconnect"} {
		t.Run(action, func(t *testing.T) {
			catalog := retirementCatalog(t, filepath.Join(t.TempDir(), "catalog.db"))
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				posts.Add(1)
				responsesText(w, "verified summary")
			}))
			defer server.Close()
			p := &Provider{ID: "custom", AccountID: "same", APIKey: "local", StandardName: "openai-responses", Model: "fixture", BaseURL: server.URL}
			req := compactFixture(p)
			a := Account{ID: p.AccountID, ProviderID: p.ID, APIKey: p.APIKey}
			m := NewAccountManager(map[string]Account{a.ID: a}, nil)
			if err := m.Bind(p, a.ID); err != nil {
				t.Fatal(err)
			}
			key, cache := p.compactionScope(p.Model), &catalog.compaction
			f, _ := cache.begin(t.Context(), key, a.ID)
			if err := cache.record(key, f, p, p.Model, supportVerified, thresholdMethod); err != nil {
				t.Fatal(err)
			}
			cache.end(key, f)
			msg := NewTextMessage("assistant", "answered")
			msg.ReplayScope, msg.ReplaySourceModel, msg.ReplayPrefixHash = p.ReplayScope(), p.Model, MessagePrefixHash(req.Messages)
			msg.ProviderItems = StampProviderItems([]Item{{Standard: "openai-responses", Type: "compaction", Data: []byte(`{"type":"compaction","id":"seal","encrypted_content":"exact"}`)}}, p, p.Model, msg.ReplayPrefixHash)
			req.Boundary = func(context.Context, ClientOption) (BoundaryReply, error) {
				return BoundaryReply{Ordinary: true, Items: msg.ProviderItems}, nil
			}
			got, err := p.NativeCheckpoint(t.Context(), req)
			if err != nil || got.Receipt == nil {
				t.Fatalf("no receipt: %+v, %v", got, err)
			}
			req.Receipt, req.Messages = got.Receipt, append(req.Messages, msg)
			switch action {
			case "rename":
				a.Label = "Renamed"
				m.Replace(map[string]Account{a.ID: a})
			case "forget":
				if err := ForgetCompactionSupport(a.ID); err != nil {
					t.Fatal(err)
				}
			case "reconnect":
				m.Replace(nil)
				m.Replace(map[string]Account{a.ID: a})
				if err := m.Bind(p, a.ID); err != nil {
					t.Fatal(err)
				}
			}
			if action != "rename" && len(cache.generations) != 0 {
				t.Error("retired receipt generation retained")
			}
			got, err = p.NativeCheckpoint(t.Context(), req)
			if action == "rename" {
				if err != nil || got.Message.ContentString() != "verified summary" || posts.Load() != 1 {
					t.Fatalf("rename broke export: %+v, %v", got, err)
				}
			} else if err != nil || !got.Changed || got.Fallback == "" || posts.Load() != 0 {
				t.Fatalf("retired receipt authorized export: %+v, %v", got, err)
			}
		})
	}
}
