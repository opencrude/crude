package cleanroom

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
)

func newTestModelRelay(t *testing.T, upstream string) (*ModelRelay, map[string]string, string, string) {
	t.Helper()
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAudit(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	connection := func(id string) (*provider.Provider, error) {
		if id != "acct" {
			return nil, errors.New("no such account")
		}
		return provider.FromPreset("openai", "sk-host-secret", upstream), nil
	}
	relay, grants, err := NewModelRelay(audit, connection, []string{"acct"})
	if err != nil {
		t.Fatal(err)
	}
	relay.transport = http.DefaultTransport
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go relay.Serve(listener)
	t.Cleanup(func() {
		_ = relay.Close()
		_ = audit.Close()
	})
	return relay, grants, "http://" + listener.Addr().String(), auditPath
}

func TestModelRelayAddsHostCredentials(t *testing.T) {
	var seen *http.Request
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Clone(r.Context())
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"echo":` + string(body) + `}`))
	}))
	defer upstream.Close()
	_, grants, base, auditPath := newTestModelRelay(t, upstream.URL+"/v1")

	request, _ := http.NewRequest(http.MethodPost, base+"/r/"+grants["acct"]+"/chat/completions?stream=false", strings.NewReader(`{"model":"m"}`))
	request.Header.Set("Authorization", "Bearer guest-made-up-key")
	request.Header.Set("Cookie", "session=guest")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), `"model":"m"`) {
		t.Fatalf("status %d body %s", response.StatusCode, body)
	}
	if seen == nil {
		t.Fatal("the upstream server got no request")
	}
	if got := seen.Header.Get("Authorization"); got != "Bearer sk-host-secret" {
		t.Fatalf("Authorization = %q", got)
	}
	if seen.Header.Get("Cookie") != "" {
		t.Fatal("the guest's cookie reached the server")
	}
	if seen.URL.Path != "/v1/chat/completions" || seen.URL.RawQuery != "stream=false" {
		t.Fatalf("upstream URL = %s", seen.URL)
	}
	// The relay records a request when its answer ends.
	var data []byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if data, _ = os.ReadFile(auditPath); len(data) > 0 {
			break
		}
	}
	if !strings.Contains(string(data), `"account":"acct"`) || !strings.Contains(string(data), `"status":200`) {
		t.Fatalf("audit = %s", data)
	}
	if strings.Contains(string(data), "sk-host-secret") || strings.Contains(string(data), "guest-made-up-key") {
		t.Fatalf("the audit log holds a credential: %s", data)
	}
}

func TestModelRelayRefusesUnknownGrantsAndUncleanPaths(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a refused request reached the server: %s", r.URL)
	}))
	defer upstream.Close()
	_, grants, base, _ := newTestModelRelay(t, upstream.URL+"/v1")
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodPost, "/r/0123456789abcdef0123456789abcdef/chat/completions", http.StatusForbidden},
		{http.MethodPost, "/v1/chat/completions", http.StatusNotFound},
		{http.MethodPost, "/r/" + grants["acct"] + "/%2e%2e/%2e%2e/admin", http.StatusBadRequest},
		{http.MethodDelete, "/r/" + grants["acct"] + "/files/1", http.StatusMethodNotAllowed},
	} {
		request, _ := http.NewRequest(tc.method, base+tc.path, nil)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != tc.status {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, response.StatusCode, tc.status)
		}
	}
}

func TestModelRelayStreamsAnswers(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: second\n\n")
	}))
	defer upstream.Close()
	defer close(release)
	_, grants, base, _ := newTestModelRelay(t, upstream.URL+"/v1")
	response, err := http.Post(base+"/r/"+grants["acct"]+"/responses", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	lines := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(response.Body).ReadString('\n')
		lines <- line
	}()
	select {
	case line := <-lines:
		if line != "data: first\n" {
			t.Fatalf("first line = %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the relay held back a streamed event")
	}
}

func TestModelRelayGrantKeepsEarlierGrants(t *testing.T) {
	relay, grants, _, _ := newTestModelRelay(t, "https://example.invalid/v1")
	more, err := relay.Grant([]string{"acct", "second"})
	if err != nil {
		t.Fatal(err)
	}
	if more["acct"] != grants["acct"] || more["second"] == "" || more["second"] == more["acct"] {
		t.Fatalf("grants = %v, earlier %v", more, grants)
	}
}
