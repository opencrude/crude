package kernelruntime

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
)

func TestJupyterServerBoundaries(t *testing.T) {
	for _, input := range []string{"http://example.org?token=private", "http://localhost.evil.invalid", "https://host?token=private&token=2", "https://host?token=private%0a", "https://host?key=private", "https://user:private@host?token=private", "bad%private"} {
		if _, err := parseServer(nil, input); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid URL accepted or disclosed")
		}
	}
	basic, err := parseServer(nil, "https://user:private@host/user/me/tree")
	if err != nil || basic.base != "https://host/user/me/api/" || !strings.HasPrefix(basic.auth, "Basic ") {
		t.Fatal("incorrect basic auth or Hub prefix")
	}
	var calls, deleted atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "token private" || r.URL.Query().Has("token") {
			t.Error("wrong credential carrier")
		}
		switch r.URL.Path {
		case "/prefix/api/kernelspecs":
			_, _ = w.Write([]byte(`{"kernelspecs":{"fake":{"spec":{"display_name":"Example","language":"test","env":{"KEY":"private"},"argv":["private"]}}}}`))
		case "/prefix/api/kernels":
			_, _ = w.Write([]byte(`{"id":"created"}`))
		case "/prefix/api/kernels/created/channels":
			http.Redirect(w, r, "/private", http.StatusFound)
		case "/prefix/api/kernels/created":
			if r.Method != "DELETE" {
				t.Error("missing cleanup")
			}
			deleted.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case "/bad/api/kernelspecs":
			http.Error(w, "private", http.StatusForbidden)
		case "/redirect/api/kernelspecs":
			http.Redirect(w, r, "/private", http.StatusFound)
		default:
			t.Error("followed redirect or unexpected path")
		}
	}))
	defer ts.Close()
	svc := New(Options{Environ: []string{}})
	defer svc.Close()
	for _, path := range []string{"/bad", "/redirect"} {
		if _, err = svc.Catalog(t.Context(), SourceRequest{ServerURL: ts.URL + path + "?token=private"}); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("server error leaked")
		}
	}
	specs, err := svc.Catalog(t.Context(), SourceRequest{ServerURL: ts.URL + "/prefix/lab?token=private"})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, sp := range specs {
		if sp.Source.Remote {
			id = sp.Source.ID
		}
	}
	b, _ := json.Marshal(specs)
	if id == "" || strings.Contains(string(b), "private") {
		t.Fatal("no source or credential leak")
	}
	if _, err = svc.Catalog(t.Context(), SourceRequest{}); err != nil || calls.Load() != 3 {
		t.Fatal("reading cached sources reconnected")
	}
	req := StartRequest{Notebook: filepath.Join(t.TempDir(), "file.ipynb"), SourceID: id, Spec: "fake"}
	if _, err = svc.Start(t.Context(), req); err == nil || strings.Contains(err.Error(), "private") || deleted.Load() != 1 || len(svc.List()) != 0 {
		t.Fatal("failed channel did not clean up")
	}
	if _, err = svc.Catalog(t.Context(), SourceRequest{Forget: id}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Start(t.Context(), req); err == nil {
		t.Fatal("forgotten server remained usable")
	}
}

func TestJupyterBinaryEnvelope(t *testing.T) {
	for _, b := range [][]byte{{}, {0, 0, 0, 2, 0, 0, 0, 12}, {255, 255, 255, 255, 0, 0, 0, 0}, {0, 0, 0, 2, 0, 0, 0, 12, 0, 0, 0, 1}} {
		if _, _, ok := decodeEnvelope(websocket.MessageBinary, b); ok {
			t.Fatal("accepted invalid offsets")
		}
	}
	data := []byte(`{"header":{"msg_type":"stream"},"parent_header":{"msg_id":"run"},"content":{"text":"42"},"channel":"iopub"}`)
	raw := append([]byte{0, 0, 0, 2, 0, 0, 0, 12, 0, 0, 0, byte(12 + len(data))}, data...)
	c, m, ok := decodeEnvelope(websocket.MessageBinary, append(raw, 1, 2, 3))
	if !ok || c != "iopub" || m.Parent.MsgID != "run" || string(m.Content) != `{"text":"42"}` {
		t.Fatal("binary JSON part was lost")
	}
}

func TestJupyterRetryShutdownAfterFailedConnection(t *testing.T) {
	var deletes atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/kernelspecs":
			_, _ = w.Write([]byte(`{"kernelspecs":{"fake":{"spec":{"display_name":"Test"}}}}`))
		case "POST /api/kernels":
			_, _ = w.Write([]byte(`{"id":"owned"}`))
		case "GET /api/kernels/owned/channels":
			w.WriteHeader(http.StatusBadGateway)
		case "DELETE /api/kernels/owned":
			if deletes.Add(1) == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	svc := New(Options{Environ: []string{}})
	defer svc.Close()
	specs, err := svc.Catalog(t.Context(), SourceRequest{ServerURL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	var source string
	for _, sp := range specs {
		if sp.Source.Remote {
			source = sp.Source.ID
		}
	}
	_, err = svc.Start(t.Context(), StartRequest{Notebook: filepath.Join(t.TempDir(), "retry.ipynb"), Spec: "fake", SourceID: source})
	lost := svc.List()
	if err == nil || len(lost) != 1 || lost[0].State != KernelDead || deletes.Load() != 1 {
		t.Fatal("unconfirmed server shutdown was lost")
	}
	if _, err := svc.Catalog(t.Context(), SourceRequest{Forget: source}); err == nil {
		t.Fatal("forgot the only credentials for shutdown")
	}
	if err := svc.Shutdown(t.Context(), lost[0].ID); err != nil || deletes.Load() != 2 || len(svc.List()) != 0 {
		t.Fatal("retry did not remove the original server kernel")
	}
	if _, err := svc.Catalog(t.Context(), SourceRequest{Forget: source}); err != nil {
		t.Fatal(err)
	}
}
