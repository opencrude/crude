package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
)

func TestOpenRouterDirectoryUsesExactRouteAndAuth(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Studio") != "fixture" || r.URL.Query().Get("team") != "demo" {
			t.Error("directory changed the account transport")
		}
		switch r.URL.Path {
		case "/proxy/v1/providers":
			fmt.Fprint(w, `{"data":[{"slug":"zulu"},{"slug":"a-new-host"},{"slug":"zulu"},{"slug":"bad\nid"}]}`)
		case "/proxy/v1/models/lab/chat:nitro/endpoints":
			fmt.Fprint(w, `{"data":{"id":"lab/chat","endpoints":[
				{"tag":"zulu/fp8/us","status":-2,"quantization":"fp8","uptime_last_5m":99.8,"pricing":{"prompt":"0.000002","completion":0,"input_cache_read":"0","input_cache_write":"0.000003"}},
				{"tag":"zulu/fp8","status":0,"uptime_last_5m":0,"pricing":{"prompt":"-1","completion":null}},
				{"provider_name":"Not a tag"}]}}`)
		case "/proxy/v1/models/lab/moved/endpoints":
			http.Redirect(w, r, "/wrong", http.StatusFound)
		default:
			t.Errorf("unexpected directory path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	p := FromPreset("openrouter", "fixture", server.URL+"/proxy/v1?team=demo")
	p.authType, p.authHeader = AuthCustomHeader, "X-Studio"
	got, err := p.FetchOpenRouterDirectory(t.Context(), "")
	if err != nil || !slices.Equal(got.Providers, []string{"a-new-host", "zulu"}) {
		t.Fatalf("directory = %+v, %v", got, err)
	}
	got, err = p.FetchOpenRouterDirectory(t.Context(), "lab/chat:nitro")
	if err != nil || !slices.Equal(got.Providers, []string{"zulu", "zulu/fp8", "zulu/fp8/us"}) || len(got.Endpoints) != 2 {
		t.Fatalf("model directory = %+v, %v", got, err)
	}
	first, second := got.Endpoints[0], got.Endpoints[1]
	if first.Tag != "zulu/fp8/us" || first.Quantization != "fp8" || *first.Status != -2 || *first.Uptime != 99.8 ||
		*first.Input != 2e-6 || *first.Output != 0 || *first.CacheRead != 0 || *first.CacheWrite != 3e-6 ||
		second.Input != nil || second.Output != nil || second.CacheRead != nil || *second.Uptime != 0 {
		t.Fatalf("wrong endpoint metadata: %+v", got.Endpoints)
	}
	for _, invalid := range []string{"lab/moved", "../billing", "lab/../billing", "lab/%2e%2e", "lab/name?other", "lab/."} {
		if _, err := p.FetchOpenRouterDirectory(t.Context(), invalid); err == nil {
			t.Fatalf("accepted unsafe or redirected lookup %q", invalid)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("unexpected requests: %d", calls.Load())
	}
}

func TestOpenRouterDirectoryDoesNotMisattributeListings(t *testing.T) {
	for _, raw := range []string{`<html>`, `{}`, `{"data":{}}`, `{"data":{"id":"other/model","endpoints":[]}}`, `{"data":{"endpoints":[{"provider_name":"Unknown"}]}}`} {
		if _, err := decodeOpenRouterDirectory([]byte(raw), "lab/chat"); err == nil {
			t.Fatalf("accepted invalid directory %s", raw)
		}
	}
	if d, err := decodeOpenRouterDirectory([]byte(`{"data":{"endpoints":[]}}`), "lab/chat"); err != nil || len(d.Providers) != 0 {
		t.Fatalf("empty directory = %+v, %v", d, err)
	}
}
